# Linhome filesystem backup: create a verified, timestamped restore point.
#
# The snapshot is a plain directory (no archive, no external tools) so every
# file can be re-hashed before and after a restore:
#
#   <SnapshotsDir>/
#     serie.json                     last-known-good marker and snapshot chain
#     <snapshotId>/
#       manifest.json                source path, counts, SHA256 per file
#       manifest.sha256              SHA256 of manifest.json bytes
#       home/                        the copied home tree
#
# Exit codes: 0 success, 1 runtime/storage failure, 2 invalid input,
# 3 verification failure, 4 refused by a safety rule.
#
# Windows PowerShell 5.1 compatible. Uses only Get-FileHash, Copy-Item and
# built-in .NET types; no DPAPI, no external executables.
[CmdletBinding()]
param(
  # Home directory to snapshot. Defaults to $env:DSH_HOME, else <repo>\home.
  [string]$Source,

  # Directory that holds snapshots. Defaults to <repo>\snapshots\linhome-recovery.
  [string]$SnapshotsDir,

  # Human-readable purpose recorded in the manifest, e.g. pre-compaction.
  [string]$Label = 'manual',

  # Explicit snapshot id. Defaults to <UTC timestamp>-<label slug>.
  [string]$SnapshotId,

  # Rotate snapshots after success: keep this many newest non-protected
  # snapshots. 0 disables rotation. The newest snapshot and every
  # 'pre-restore' snapshot are never deleted by rotation.
  [int]$Keep = 0,

  # Report what would be written; do not create snapshots or touch serie.json.
  [switch]$DryRun
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'

$script:RepoRoot = Split-Path -Parent $PSScriptRoot
$script:ExitRuntime = 1
$script:ExitUsage = 2
$script:ExitVerification = 3
$script:ExitRefusal = 4
$script:CreatedSnapshotPath = $null
$script:SnapshotVerified = $false

function Fail {
  param([int]$Code, [string]$Message)
  $exception = New-Object System.InvalidOperationException($Message)
  $exception.Data['LinhomeExitCode'] = $Code
  throw $exception
}

function Get-LinhomeExitCode {
  param([System.Management.Automation.ErrorRecord]$ErrorRecord)
  $code = $script:ExitRuntime
  if ($null -ne $ErrorRecord.Exception.Data -and $ErrorRecord.Exception.Data.Contains('LinhomeExitCode')) {
    $code = [int]$ErrorRecord.Exception.Data['LinhomeExitCode']
  }
  return $code
}

function Write-Info {
  param([string]$Message)
  Write-Output ('linhome-backup: ' + $Message)
}

function Write-WarningLine {
  param([string]$Message)
  Write-Output ('linhome-backup: WARNING: ' + $Message)
}

function Read-Utf8 {
  param([string]$Path)
  return [System.IO.File]::ReadAllText($Path, (New-Object System.Text.UTF8Encoding($false)))
}

function Write-Utf8 {
  param([string]$Path, [string]$Content)
  [System.IO.File]::WriteAllText($Path, $Content, (New-Object System.Text.UTF8Encoding($false)))
}

function Get-NormalizedPath {
  param([string]$Path, [string]$Name)
  if ([string]::IsNullOrWhiteSpace($Path)) {
    Fail $script:ExitUsage ($Name + ' path is empty')
  }
  try {
    return [System.IO.Path]::GetFullPath($Path)
  } catch {
    Fail $script:ExitUsage ($Name + ' path is invalid: ' + $Path)
  }
}

function Test-IsWithin {
  param([string]$Child, [string]$Parent)
  $childFull = $Child.TrimEnd('\', '/')
  $parentFull = $Parent.TrimEnd('\', '/')
  if ($childFull.Equals($parentFull, [System.StringComparison]::OrdinalIgnoreCase)) {
    return $true
  }
  return $childFull.StartsWith($parentFull + [System.IO.Path]::DirectorySeparatorChar, [System.StringComparison]::OrdinalIgnoreCase)
}

function Assert-SnapshotId {
  param([string]$Id)
  if ($Id -notmatch '^[A-Za-z0-9][A-Za-z0-9._-]{0,99}$') {
    Fail $script:ExitUsage ('invalid snapshot id (use 1-100 characters A-Z a-z 0-9 . _ -): ' + $Id)
  }
}

function Get-LabelSlug {
  param([string]$LabelText)
  if ([string]::IsNullOrWhiteSpace($LabelText)) { return 'snapshot' }
  $slug = [regex]::Replace($LabelText.Trim().ToLowerInvariant(), '[^a-z0-9._-]+', '-')
  $slug = $slug.Trim('-', '.')
  if ([string]::IsNullOrEmpty($slug)) { $slug = 'snapshot' }
  if ($slug.Length -gt 40) {
    $slug = $slug.Substring(0, 40).TrimEnd('-', '.')
  }
  return $slug
}

function Get-SourceTree {
  param([string]$Root)
  $files = New-Object 'System.Collections.Generic.List[object]'
  $directories = New-Object 'System.Collections.Generic.List[string]'
  $skipped = New-Object 'System.Collections.Generic.List[string]'
  $pending = New-Object 'System.Collections.Generic.Stack[string]'
  $pending.Push($Root)
  while ($pending.Count -gt 0) {
    $current = $pending.Pop()
    $children = @(Get-ChildItem -LiteralPath $current -Force -ErrorAction Stop)
    foreach ($child in $children) {
      $relative = $child.FullName.Substring($Root.Length).TrimStart('\', '/') -replace '\\', '/'
      if (($child.Attributes -band [System.IO.FileAttributes]::ReparsePoint) -ne 0) {
        $skipped.Add($relative)
        continue
      }
      if ($child.PSIsContainer) {
        $directories.Add($relative)
        $pending.Push($child.FullName)
      } else {
        $files.Add([pscustomobject]@{
          FullName = $child.FullName
          RelativePath = $relative
          Size = [int64]$child.Length
          LastWriteTimeUtc = $child.LastWriteTimeUtc
        })
      }
    }
  }
  $sortedFiles = @($files | Sort-Object -Property RelativePath -CaseSensitive)
  $sortedDirectories = @($directories | Sort-Object -CaseSensitive)
  $sortedSkipped = @($skipped | Sort-Object -CaseSensitive)
  return [pscustomobject]@{
    Files = $sortedFiles
    Directories = $sortedDirectories
    SkippedReparsePoints = $sortedSkipped
  }
}

function New-Serie {
  return [pscustomobject]@{
    formatVersion = 1
    lastKnownGood = $null
    updatedAt = $null
    snapshots = @()
  }
}

function Read-Serie {
  param([string]$Path)
  if (-not (Test-Path -LiteralPath $Path -PathType Leaf)) {
    return New-Serie
  }
  $text = Read-Utf8 $Path
  try {
    $serie = $text | ConvertFrom-Json
  } catch {
    Fail $script:ExitRuntime ('serie.json is not valid JSON: ' + $Path + ' (' + $_.Exception.Message + ')')
  }
  if ($null -eq $serie -or $null -eq $serie.PSObject.Properties['formatVersion'] -or [int]$serie.formatVersion -ne 1) {
    Fail $script:ExitRuntime ('serie.json has an unsupported format: ' + $Path)
  }
  return $serie
}

function Write-Serie {
  param([string]$Path, $Serie)
  $json = ($Serie | ConvertTo-Json -Depth 8) + "`n"
  $temporary = $Path + '.tmp-' + [guid]::NewGuid().ToString('N')
  try {
    Write-Utf8 $temporary $json
    Move-Item -LiteralPath $temporary -Destination $Path -Force -ErrorAction Stop
  } finally {
    if (Test-Path -LiteralPath $temporary) {
      Remove-Item -LiteralPath $temporary -Force -ErrorAction SilentlyContinue
    }
  }
}

function Remove-SnapshotDirectory {
  param([string]$SnapshotsRoot, [string]$Id)
  Assert-SnapshotId $Id
  $snapshotPath = [System.IO.Path]::GetFullPath((Join-Path $SnapshotsRoot $Id))
  if (-not (Test-IsWithin $snapshotPath $SnapshotsRoot)) {
    Fail $script:ExitRefusal ('refusing to delete outside the snapshots directory: ' + $snapshotPath)
  }
  if ($snapshotPath.TrimEnd('\', '/').Equals($SnapshotsRoot.TrimEnd('\', '/'), [System.StringComparison]::OrdinalIgnoreCase)) {
    Fail $script:ExitRefusal 'refusing to delete the snapshots directory itself'
  }
  if (Test-Path -LiteralPath $snapshotPath) {
    Remove-Item -LiteralPath $snapshotPath -Recurse -Force -ErrorAction Stop
  }
}

function Invoke-Rotation {
  param([string]$SnapshotsRoot, $Serie, [string]$CurrentId, [int]$KeepCount, [bool]$PlanOnly)
  # Functions must not write status lines to their output stream: callers assign
  # this function's result, so messages travel inside the result object.
  $messages = New-Object 'System.Collections.Generic.List[string]'
  $entries = @($Serie.snapshots)
  $candidates = @($entries |
    Where-Object { $_.snapshotId -ne $CurrentId -and $_.label -ne 'pre-restore' } |
    Sort-Object -Property createdAt -Descending)
  # KeepCount counts the whole store, and the current snapshot is always kept,
  # so at most KeepCount - 1 other snapshots may survive.
  $allowedCandidates = [Math]::Max(0, $KeepCount - 1)
  if ($candidates.Count -le $allowedCandidates) {
    return [pscustomobject]@{ Serie = $Serie; Pruned = @(); Messages = $messages.ToArray() }
  }
  $toPrune = @($candidates | Select-Object -Skip $allowedCandidates)
  $pruned = New-Object 'System.Collections.Generic.List[object]'
  $keptEntries = New-Object 'System.Collections.Generic.List[object]'
  foreach ($entry in $entries) {
    $isPruneTarget = $false
    foreach ($candidate in $toPrune) {
      if ($entry.snapshotId -eq $candidate.snapshotId) {
        $isPruneTarget = $true
        break
      }
    }
    if (-not $isPruneTarget) {
      $keptEntries.Add($entry)
      continue
    }
    if ($PlanOnly) {
      $pruned.Add($entry)
      $messages.Add('DryRun: would rotate out snapshot ' + $entry.snapshotId)
      continue
    }
    try {
      Remove-SnapshotDirectory $SnapshotsRoot $entry.snapshotId
      $pruned.Add($entry)
      $messages.Add('rotated out snapshot ' + $entry.snapshotId)
    } catch {
      $messages.Add('WARNING: could not rotate out snapshot ' + $entry.snapshotId + ': ' + $_.Exception.Message)
      $keptEntries.Add($entry)
    }
  }
  $result = [pscustomobject]@{ formatVersion = $Serie.formatVersion; lastKnownGood = $Serie.lastKnownGood; updatedAt = $Serie.updatedAt; snapshots = $keptEntries.ToArray() }
  return [pscustomobject]@{ Serie = $result; Pruned = $pruned.ToArray(); Messages = $messages.ToArray() }
}

function Invoke-Backup {
  $sourcePath = if ($Source) { $Source } elseif ($env:DSH_HOME) { $env:DSH_HOME } else { Join-Path $script:RepoRoot 'home' }
  $snapshotsPath = if ($SnapshotsDir) { $SnapshotsDir } else { Join-Path $script:RepoRoot 'snapshots\linhome-recovery' }
  $sourceFull = Get-NormalizedPath $sourcePath 'source'
  $snapshotsFull = Get-NormalizedPath $snapshotsPath 'snapshots'

  if (-not (Test-Path -LiteralPath $sourceFull -PathType Container)) {
    Fail $script:ExitUsage ('source home directory does not exist: ' + $sourceFull)
  }
  if (Test-Path -LiteralPath $snapshotsFull -PathType Leaf) {
    Fail $script:ExitUsage ('snapshots path is a file, not a directory: ' + $snapshotsFull)
  }
  if (Test-IsWithin $snapshotsFull $sourceFull) {
    Fail $script:ExitUsage ('snapshots directory must not be inside the source home: ' + $snapshotsFull)
  }
  if (Test-IsWithin $sourceFull $snapshotsFull) {
    Fail $script:ExitUsage ('source home must not be inside the snapshots directory: ' + $sourceFull)
  }
  if ([string]::IsNullOrWhiteSpace($Label)) { $Label = 'manual' }
  if ($Label.Length -gt 120) {
    Fail $script:ExitUsage 'label must be at most 120 characters'
  }
  if ($Keep -lt 0) {
    Fail $script:ExitUsage '-Keep must be zero or a positive number'
  }

  $createdAt = [DateTime]::UtcNow.ToString('o')
  if (-not [string]::IsNullOrWhiteSpace($SnapshotId)) {
    Assert-SnapshotId $SnapshotId
    $id = $SnapshotId
  } else {
    $id = [DateTime]::UtcNow.ToString('yyyyMMdd-HHmmss-fff') + '-' + (Get-LabelSlug $Label)
  }
  $snapshotPath = Join-Path $snapshotsFull $id
  $seriePath = Join-Path $snapshotsFull 'serie.json'

  $tree = Get-SourceTree $sourceFull
  $totalBytes = [int64]0
  foreach ($file in $tree.Files) { $totalBytes += $file.Size }

  if (Test-Path -LiteralPath $snapshotPath) {
    Fail $script:ExitRefusal ('snapshot id already exists; refusing to overwrite: ' + $snapshotPath)
  }

  if ($DryRun) {
    Write-Info ('DryRun: would create snapshot ''' + $id + ''' at ' + $snapshotPath)
    Write-Info ('DryRun: source ' + $sourceFull + ' has ' + $tree.Files.Count + ' files (' + $totalBytes + ' bytes), ' + $tree.Directories.Count + ' directories')
    if ($tree.SkippedReparsePoints.Count -gt 0) {
      Write-Info ('DryRun: would skip ' + $tree.SkippedReparsePoints.Count + ' reparse point(s)')
    }
    Write-Info 'DryRun: would copy, re-hash every file, then write manifest.json and manifest.sha256'
    Write-Info ('DryRun: would set serie.json lastKnownGood to ''' + $id + '''')
    if ($Keep -gt 0) {
      $planSerie = Read-Serie $seriePath
      $rotation = Invoke-Rotation $snapshotsFull $planSerie $id $Keep $true
      foreach ($message in $rotation.Messages) { Write-Info $message }
    }
    Write-Info 'DryRun: no files were written'
    return
  }

  if (-not (Test-Path -LiteralPath $snapshotsFull -PathType Container)) {
    New-Item -ItemType Directory -Path $snapshotsFull -Force | Out-Null
  }

  $entries = New-Object 'System.Collections.Generic.List[object]'
  $copiedBytes = [int64]0
  try {
    New-Item -ItemType Directory -Path $snapshotPath -ErrorAction Stop | Out-Null
    $script:CreatedSnapshotPath = $snapshotPath
    Write-Utf8 (Join-Path $snapshotPath 'incomplete.marker') ("incomplete snapshot started at " + $createdAt + "`n")
    $snapshotHome = Join-Path $snapshotPath 'home'
    New-Item -ItemType Directory -Path $snapshotHome -ErrorAction Stop | Out-Null

    foreach ($directory in $tree.Directories) {
      $destination = Join-Path $snapshotHome ($directory -replace '/', '\')
      New-Item -ItemType Directory -Path $destination -Force -ErrorAction Stop | Out-Null
      if (-not (Test-Path -LiteralPath $destination -PathType Container)) {
        Fail $script:ExitVerification ('could not create snapshot directory: ' + $directory)
      }
    }

    foreach ($file in $tree.Files) {
      $sourceHash = (Get-FileHash -LiteralPath $file.FullName -Algorithm SHA256 -ErrorAction Stop).Hash.ToLowerInvariant()
      $destination = Join-Path $snapshotHome ($file.RelativePath -replace '/', '\')
      $destinationParent = Split-Path -Parent $destination
      if (-not (Test-Path -LiteralPath $destinationParent -PathType Container)) {
        New-Item -ItemType Directory -Path $destinationParent -Force -ErrorAction Stop | Out-Null
      }
      Copy-Item -LiteralPath $file.FullName -Destination $destination -Force -ErrorAction Stop
      [System.IO.File]::SetLastWriteTimeUtc($destination, $file.LastWriteTimeUtc)
      $destinationItem = Get-Item -LiteralPath $destination -Force -ErrorAction Stop
      $destinationHash = (Get-FileHash -LiteralPath $destination -Algorithm SHA256 -ErrorAction Stop).Hash.ToLowerInvariant()
      if ($destinationHash -ne $sourceHash) {
        Fail $script:ExitVerification ('copied file hash mismatch: ' + $file.RelativePath)
      }
      if ([int64]$destinationItem.Length -ne $file.Size) {
        Fail $script:ExitVerification ('copied file size mismatch: ' + $file.RelativePath)
      }
      $entries.Add([ordered]@{
        path = $file.RelativePath
        size = $file.Size
        sha256 = $sourceHash
        lastWriteTimeUtc = $file.LastWriteTimeUtc.ToString('o')
      })
      $copiedBytes += $file.Size
    }

    $copiedFiles = @(Get-ChildItem -LiteralPath $snapshotHome -Recurse -Force -File -ErrorAction Stop)
    if ($copiedFiles.Count -ne $entries.Count) {
      Fail $script:ExitVerification ('snapshot file count mismatch: expected ' + $entries.Count + ', found ' + $copiedFiles.Count)
    }
    if ($copiedBytes -ne $totalBytes) {
      Fail $script:ExitVerification ('snapshot byte count mismatch: expected ' + $totalBytes + ', found ' + $copiedBytes)
    }

    $manifest = [ordered]@{
      formatVersion = 1
      snapshotId = $id
      label = $Label
      createdAt = $createdAt
      sourcePath = $sourceFull
      snapshotHome = 'home'
      fileCount = $entries.Count
      totalBytes = $totalBytes
      directoryCount = $tree.Directories.Count
      files = $entries.ToArray()
      directories = $tree.Directories
      skippedReparsePoints = $tree.SkippedReparsePoints
      tool = [ordered]@{ name = 'linhome-backup'; version = 1 }
    }
    $manifestJson = ($manifest | ConvertTo-Json -Depth 8) + "`n"
    $manifestPath = Join-Path $snapshotPath 'manifest.json'
    $manifestTemporary = $manifestPath + '.tmp'
    Write-Utf8 $manifestTemporary $manifestJson
    $manifestHash = (Get-FileHash -LiteralPath $manifestTemporary -Algorithm SHA256 -ErrorAction Stop).Hash.ToLowerInvariant()
    $hashTemporary = (Join-Path $snapshotPath 'manifest.sha256') + '.tmp'
    Write-Utf8 $hashTemporary ($manifestHash + '  manifest.json' + "`n")
    Move-Item -LiteralPath $manifestTemporary -Destination $manifestPath -Force -ErrorAction Stop
    Move-Item -LiteralPath $hashTemporary -Destination (Join-Path $snapshotPath 'manifest.sha256') -Force -ErrorAction Stop
    Remove-Item -LiteralPath (Join-Path $snapshotPath 'incomplete.marker') -Force -ErrorAction Stop
    $script:SnapshotVerified = $true

    $serie = Read-Serie $seriePath
    $serieEntry = [ordered]@{
      snapshotId = $id
      label = $Label
      createdAt = $createdAt
      sourcePath = $sourceFull
      fileCount = $entries.Count
      totalBytes = $totalBytes
      status = 'good'
    }
    $serie.lastKnownGood = $id
    $serie.updatedAt = $createdAt
    $serie.snapshots = @(@($serie.snapshots) + [pscustomobject]$serieEntry)
    Write-Serie $seriePath $serie

    if ($Keep -gt 0) {
      $serie = Read-Serie $seriePath
      $rotation = Invoke-Rotation $snapshotsFull $serie $id $Keep $false
      foreach ($message in $rotation.Messages) { Write-Info $message }
      if ($rotation.Pruned.Count -gt 0) {
        Write-Serie $seriePath $rotation.Serie
      }
    }
  } catch {
    if ($script:CreatedSnapshotPath -and -not $script:SnapshotVerified -and (Test-Path -LiteralPath $script:CreatedSnapshotPath)) {
      try {
        Remove-Item -LiteralPath $script:CreatedSnapshotPath -Recurse -Force -ErrorAction Stop
      } catch {
        Write-WarningLine ('could not remove incomplete snapshot: ' + $script:CreatedSnapshotPath)
      }
    }
    throw
  }

  Write-Info ('snapshot ''' + $id + ''' verified: ' + $entries.Count + ' files, ' + $totalBytes + ' bytes at ' + $snapshotPath)
  Write-Info ('lastKnownGood is now ''' + $id + ''' in ' + $seriePath)
}

$exitCode = 0
try {
  Invoke-Backup
} catch {
  $exitCode = Get-LinhomeExitCode $_
  [Console]::Error.WriteLine('linhome-backup: ' + $_.Exception.Message)
}
exit $exitCode
