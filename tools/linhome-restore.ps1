# Linhome filesystem restore: put a verified snapshot back into a home directory.
#
# Safety contract:
#   * the snapshot manifest and every file hash are verified first;
#   * a complete copy is staged and re-hashed before the target is touched;
#   * the current target is snapshotted ('pre-restore') before any swap;
#   * the target is renamed aside, never deleted first;
#   * after the swap every file at the target is verified against the manifest,
#     and the previous target is put back if verification fails.
#
# Exit codes: 0 success, 1 runtime/storage failure or cancelled restore,
# 2 invalid input, 3 verification failure, 4 refused by a safety rule.
#
# Windows PowerShell 5.1 compatible. No external executables or DPAPI.
[CmdletBinding(SupportsShouldProcess = $true, ConfirmImpact = 'High')]
param(
  # Snapshot to restore. Defaults to serie.json's lastKnownGood.
  [Parameter(Position = 0)]
  [string]$SnapshotId,

  # Directory that holds snapshots. Defaults to <repo>\snapshots\linhome-recovery.
  [string]$SnapshotsDir,

  # Directory to replace. Defaults to the snapshot manifest's sourcePath.
  [string]$Target,

  # New staging directory. Must be on the target's volume. Defaults to a
  # unique .linhome-restore-staging-* directory beside the target.
  [string]$StagingDir,

  # List snapshots and exit.
  [switch]$List,

  # Perform the destructive swap without an interactive confirmation.
  [switch]$Force
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'

$script:RepoRoot = Split-Path -Parent $PSScriptRoot
$script:ExitRuntime = 1
$script:ExitUsage = 2
$script:ExitVerification = 3
$script:ExitRefusal = 4
$script:CreatedStaging = $false
$script:StagingPath = $null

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
  Write-Output ('linhome-restore: ' + $Message)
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

function Get-VolumeRoot {
  param([string]$Path)
  return [System.IO.Path]::GetPathRoot([System.IO.Path]::GetFullPath($Path))
}

function Assert-SnapshotId {
  param([string]$Id)
  if ($Id -notmatch '^[A-Za-z0-9][A-Za-z0-9._-]{0,99}$') {
    Fail $script:ExitUsage ('invalid snapshot id (use 1-100 characters A-Z a-z 0-9 . _ -): ' + $Id)
  }
}

function Assert-SafeRelativePath {
  param([string]$Path)
  if ([string]::IsNullOrWhiteSpace($Path)) {
    Fail $script:ExitVerification 'snapshot manifest contains an empty path'
  }
  if ($Path -match '^[\\/]' -or $Path -match '^[A-Za-z]:' -or $Path.Contains(':')) {
    Fail $script:ExitVerification ('snapshot manifest contains an unsafe path: ' + $Path)
  }
  foreach ($segment in ($Path -split '[\\/]')) {
    if ($segment -eq '' -or $segment -eq '.' -or $segment -eq '..') {
      Fail $script:ExitVerification ('snapshot manifest contains an unsafe path: ' + $Path)
    }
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
  try {
    $serie = Read-Utf8 $Path | ConvertFrom-Json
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

function Get-DirectoryMismatches {
  param($Manifest, [string]$Root)
  $mismatches = New-Object 'System.Collections.Generic.List[string]'
  $expected = @{}
  $fileEntries = @($Manifest.files)
  $directoryEntries = @($Manifest.directories)

  foreach ($entry in $fileEntries) {
    $relative = [string]$entry.path
    Assert-SafeRelativePath $relative
    $expected[$relative] = $true
    $path = Join-Path $Root ($relative -replace '/', '\')
    if (-not (Test-Path -LiteralPath $path -PathType Leaf)) {
      $mismatches.Add('missing file: ' + $relative)
      continue
    }
    try {
      $hash = (Get-FileHash -LiteralPath $path -Algorithm SHA256 -ErrorAction Stop).Hash.ToLowerInvariant()
    } catch {
      $mismatches.Add('unreadable file: ' + $relative)
      continue
    }
    if ($hash -ne ([string]$entry.sha256).ToLowerInvariant()) {
      $mismatches.Add('hash differs: ' + $relative)
    }
    $length = (Get-Item -LiteralPath $path -Force -ErrorAction Stop).Length
    if ([int64]$length -ne [int64]$entry.size) {
      $mismatches.Add('size differs: ' + $relative)
    }
  }

  $actualFiles = @(Get-ChildItem -LiteralPath $Root -Recurse -Force -File -ErrorAction Stop)
  foreach ($file in $actualFiles) {
    $relative = $file.FullName.Substring($Root.Length).TrimStart('\', '/') -replace '\\', '/'
    if (-not $expected.ContainsKey($relative)) {
      $mismatches.Add('unexpected file: ' + $relative)
    }
  }

  foreach ($entry in $directoryEntries) {
    $relative = [string]$entry
    Assert-SafeRelativePath $relative
    $path = Join-Path $Root ($relative -replace '/', '\')
    if (-not (Test-Path -LiteralPath $path -PathType Container)) {
      $mismatches.Add('missing directory: ' + $relative)
    }
  }

  if ([int]$Manifest.fileCount -ne $actualFiles.Count) {
    $mismatches.Add('file count differs: expected ' + $Manifest.fileCount + ', found ' + $actualFiles.Count)
  }
  $actualBytes = [int64]0
  foreach ($file in $actualFiles) { $actualBytes += [int64]$file.Length }
  if ([int64]$Manifest.totalBytes -ne $actualBytes) {
    $mismatches.Add('byte count differs: expected ' + $Manifest.totalBytes + ', found ' + $actualBytes)
  }
  return $mismatches.ToArray()
}

function Get-ManifestForSnapshot {
  param([string]$SnapshotsRoot, [string]$Id)
  Assert-SnapshotId $Id
  $snapshotPath = Join-Path $SnapshotsRoot $Id
  if (-not (Test-Path -LiteralPath $snapshotPath -PathType Container)) {
    Fail $script:ExitRefusal ('snapshot not found: ' + $Id + ' (run with -List to see available snapshots)')
  }
  $manifestPath = Join-Path $snapshotPath 'manifest.json'
  $manifestHashPath = Join-Path $snapshotPath 'manifest.sha256'
  if (-not (Test-Path -LiteralPath $manifestPath -PathType Leaf)) {
    Fail $script:ExitVerification ('snapshot is incomplete (no manifest.json): ' + $Id)
  }
  if (-not (Test-Path -LiteralPath $manifestHashPath -PathType Leaf)) {
    Fail $script:ExitVerification ('snapshot is incomplete (no manifest.sha256): ' + $Id)
  }
  $recordedHash = Read-Utf8 $manifestHashPath
  if ($recordedHash -notmatch '^([0-9a-fA-F]{64})') {
    Fail $script:ExitVerification ('manifest.sha256 is malformed for snapshot: ' + $Id)
  }
  $recorded = $matches[1].ToLowerInvariant()
  $actual = (Get-FileHash -LiteralPath $manifestPath -Algorithm SHA256 -ErrorAction Stop).Hash.ToLowerInvariant()
  if ($actual -ne $recorded) {
    Fail $script:ExitVerification ('manifest hash mismatch for snapshot ' + $Id + ': the manifest was modified after the backup')
  }

  try {
    $manifest = Read-Utf8 $manifestPath | ConvertFrom-Json
  } catch {
    Fail $script:ExitVerification ('manifest.json is not valid JSON for snapshot ' + $Id + ': ' + $_.Exception.Message)
  }
  if ($null -eq $manifest -or $null -eq $manifest.PSObject.Properties['formatVersion'] -or [int]$manifest.formatVersion -ne 1) {
    Fail $script:ExitVerification ('unsupported manifest format for snapshot: ' + $Id)
  }
  if ([string]$manifest.snapshotId -ne $Id) {
    Fail $script:ExitVerification ('manifest snapshotId does not match directory name: ' + $Id)
  }
  if (-not [System.IO.Path]::IsPathRooted([string]$manifest.sourcePath)) {
    Fail $script:ExitVerification ('manifest sourcePath is not an absolute path: ' + [string]$manifest.sourcePath)
  }
  if (@($manifest.files).Count -ne [int]$manifest.fileCount) {
    Fail $script:ExitVerification ('manifest fileCount does not match its file list: ' + $Id)
  }

  $snapshotHome = Join-Path $snapshotPath 'home'
  if (-not (Test-Path -LiteralPath $snapshotHome -PathType Container)) {
    Fail $script:ExitVerification ('snapshot is incomplete (no home directory): ' + $Id)
  }
  $mismatches = @(Get-DirectoryMismatches $manifest $snapshotHome)
  if ($mismatches.Count -gt 0) {
    $first = ($mismatches | Select-Object -First 5) -join '; '
    Fail $script:ExitVerification ('snapshot verification failed for ' + $Id + ': ' + $first)
  }
  return [pscustomobject]@{
    Id = $Id
    Path = $snapshotPath
    Home = $snapshotHome
    Manifest = $manifest
  }
}

function Expand-SnapshotToStaging {
  param($Manifest, [string]$SnapshotHome, [string]$StagingPath)
  New-Item -ItemType Directory -Path $StagingPath -Force -ErrorAction Stop | Out-Null
  foreach ($directory in @($Manifest.directories)) {
    $destination = Join-Path $StagingPath (([string]$directory) -replace '/', '\')
    New-Item -ItemType Directory -Path $destination -Force -ErrorAction Stop | Out-Null
  }
  foreach ($entry in @($Manifest.files)) {
    $relative = [string]$entry.path
    $source = Join-Path $SnapshotHome ($relative -replace '/', '\')
    $destination = Join-Path $StagingPath ($relative -replace '/', '\')
    $parent = Split-Path -Parent $destination
    if (-not (Test-Path -LiteralPath $parent -PathType Container)) {
      New-Item -ItemType Directory -Path $parent -Force -ErrorAction Stop | Out-Null
    }
    Copy-Item -LiteralPath $source -Destination $destination -Force -ErrorAction Stop
    $timestampText = [string]$entry.lastWriteTimeUtc
    if (-not [string]::IsNullOrWhiteSpace($timestampText)) {
      try {
        $timestamp = [DateTime]::Parse($timestampText, [System.Globalization.CultureInfo]::InvariantCulture, [System.Globalization.DateTimeStyles]::RoundtripKind)
        [System.IO.File]::SetLastWriteTimeUtc($destination, $timestamp)
      } catch {
        # Timestamps are metadata; a parse failure does not affect content hashes.
      }
    }
  }
}

function Invoke-List {
  $snapshotsPath = if ($SnapshotsDir) { $SnapshotsDir } else { Join-Path $script:RepoRoot 'snapshots\linhome-recovery' }
  $snapshotsFull = Get-NormalizedPath $snapshotsPath 'snapshots'
  if (-not (Test-Path -LiteralPath $snapshotsFull -PathType Container)) {
    Write-Info ('no snapshots directory at ' + $snapshotsFull)
    return
  }
  $seriePath = Join-Path $snapshotsFull 'serie.json'
  $lastKnownGood = $null
  if (Test-Path -LiteralPath $seriePath -PathType Leaf) {
    try {
      $serie = Read-Serie $seriePath
      $lastKnownGood = [string]$serie.lastKnownGood
    } catch {
      Write-Info ('WARNING: serie.json is unreadable: ' + $_.Exception.Message)
    }
  }
  $snapshotDirectories = @(Get-ChildItem -LiteralPath $snapshotsFull -Force -Directory -ErrorAction Stop |
    Where-Object { -not $_.Name.StartsWith('_') } |
    Sort-Object -Property Name -Descending)
  if ($snapshotDirectories.Count -eq 0) {
    Write-Info ('no snapshots found in ' + $snapshotsFull)
    return
  }
  foreach ($directory in $snapshotDirectories) {
    $label = '?'
    $createdAt = '?'
    $fileCount = '?'
    $totalBytes = '?'
    $status = 'valid'
    try {
      $manifest = Read-Utf8 (Join-Path $directory.FullName 'manifest.json') | ConvertFrom-Json
      $label = [string]$manifest.label
      $createdAt = [string]$manifest.createdAt
      $fileCount = [string]$manifest.fileCount
      $totalBytes = [string]$manifest.totalBytes
      if ($directory.Name -eq $lastKnownGood) {
        $status = 'LAST-KNOWN-GOOD'
      } elseif ($label -eq 'pre-restore') {
        $status = 'pre-restore'
      }
    } catch {
      $status = 'INCOMPLETE/INVALID'
    }
    Write-Output ('{0}  label={1}  created={2}  files={3}  bytes={4}  {5}' -f $directory.Name, $label, $createdAt, $fileCount, $totalBytes, $status)
  }
  if ($lastKnownGood) {
    Write-Info ('lastKnownGood: ' + $lastKnownGood)
  } else {
    Write-Info 'lastKnownGood: (not recorded)'
  }
}

function Invoke-Restore {
  param([bool]$PlanOnly)
  $snapshotsPath = if ($SnapshotsDir) { $SnapshotsDir } else { Join-Path $script:RepoRoot 'snapshots\linhome-recovery' }
  $snapshotsFull = Get-NormalizedPath $snapshotsPath 'snapshots'

  if ([string]::IsNullOrWhiteSpace($SnapshotId)) {
    $serie = Read-Serie (Join-Path $snapshotsFull 'serie.json')
    $defaultId = [string]$serie.lastKnownGood
    if ([string]::IsNullOrWhiteSpace($defaultId)) {
      Fail $script:ExitUsage 'no snapshot id was given and serie.json has no lastKnownGood; run with -List'
    }
    $SnapshotId = $defaultId
  }
  $snapshot = Get-ManifestForSnapshot $snapshotsFull $SnapshotId
  $manifest = $snapshot.Manifest

  if ($Target) {
    if (-not [System.IO.Path]::IsPathRooted($Target)) {
      Fail $script:ExitUsage ('target must be an absolute path: ' + $Target)
    }
    $targetFull = Get-NormalizedPath $Target 'target'
  } else {
    $targetFull = Get-NormalizedPath ([string]$manifest.sourcePath) 'target'
  }

  $targetTrimmed = $targetFull.TrimEnd('\', '/')
  $volumeRoot = ([System.IO.Path]::GetPathRoot($targetFull)).TrimEnd('\', '/')
  if ($targetTrimmed.Equals($volumeRoot, [System.StringComparison]::OrdinalIgnoreCase)) {
    Fail $script:ExitUsage ('refusing to restore over a volume root: ' + $targetFull)
  }
  if (Test-IsWithin $targetFull $snapshotsFull) {
    Fail $script:ExitUsage ('refusing to restore inside the snapshots directory: ' + $targetFull)
  }
  if (Test-IsWithin $snapshotsFull $targetFull) {
    Fail $script:ExitUsage ('refusing to restore over a directory that contains the snapshots store: ' + $targetFull)
  }
  if (Test-Path -LiteralPath $targetFull) {
    if (-not (Test-Path -LiteralPath $targetFull -PathType Container)) {
      Fail $script:ExitUsage ('target exists but is not a directory: ' + $targetFull)
    }
    $targetItem = Get-Item -LiteralPath $targetFull -Force -ErrorAction Stop
    if (($targetItem.Attributes -band [System.IO.FileAttributes]::ReparsePoint) -ne 0) {
      Fail $script:ExitUsage ('target is a reparse point; refusing to swap it: ' + $targetFull)
    }
  }

  $targetParent = Split-Path -Parent $targetFull
  if ([string]::IsNullOrWhiteSpace($targetParent)) {
    Fail $script:ExitUsage ('target has no parent directory: ' + $targetFull)
  }
  $stagingFull = $null
  if ($StagingDir) {
    if (-not [System.IO.Path]::IsPathRooted($StagingDir)) {
      Fail $script:ExitUsage ('staging directory must be an absolute path: ' + $StagingDir)
    }
    $stagingFull = Get-NormalizedPath $StagingDir 'staging'
    if (Test-Path -LiteralPath $stagingFull) {
      Fail $script:ExitUsage ('staging path already exists; refusing to reuse it: ' + $stagingFull)
    }
  } else {
    $stagingFull = Join-Path $targetParent ('.linhome-restore-staging-' + $SnapshotId + '-' + [guid]::NewGuid().ToString('N').Substring(0, 8))
  }
  if (Test-IsWithin $stagingFull $targetFull) {
    Fail $script:ExitUsage ('staging directory must not be inside the target: ' + $stagingFull)
  }
  if (Test-IsWithin $targetFull $stagingFull) {
    Fail $script:ExitUsage ('target must not be inside the staging directory: ' + $stagingFull)
  }
  $stagingVolume = Get-VolumeRoot $stagingFull
  if (-not $stagingVolume.Equals((Get-VolumeRoot $targetFull), [System.StringComparison]::OrdinalIgnoreCase)) {
    Fail $script:ExitUsage ('staging directory must be on the same volume as the target (target ' + (Get-VolumeRoot $targetFull) + ', staging ' + $stagingVolume + ')')
  }

  if ($PlanOnly) {
    $targetAction = if (Test-Path -LiteralPath $targetFull -PathType Container) { 'replace' } else { 'create' }
    Write-Info ('WhatIf: snapshot ''' + $SnapshotId + ''' verified: ' + $manifest.fileCount + ' files, ' + $manifest.totalBytes + ' bytes')
    Write-Info ('WhatIf: would ' + $targetAction + ' target ' + $targetFull)
    Write-Info ('WhatIf: would stage a verified copy at ' + $stagingFull + ' and re-hash every file')
    Write-Info ('WhatIf: would create a pre-restore snapshot in ' + $snapshotsFull + ' before the swap')
    Write-Info 'WhatIf: would rename the target aside, move staging into place, verify it, then delete the old copy'
    Write-Info 'WhatIf: no changes were made; use -Force (or confirm) to perform the restore'
    return
  }

  $preRestoreId = $null
  try {
    if (-not (Test-Path -LiteralPath $targetParent -PathType Container)) {
      New-Item -ItemType Directory -Path $targetParent -Force -ErrorAction Stop | Out-Null
    }
    New-Item -ItemType Directory -Path $stagingFull -ErrorAction Stop | Out-Null
    $script:CreatedStaging = $true
    $script:StagingPath = $stagingFull
    Expand-SnapshotToStaging $manifest $snapshot.Home $stagingFull
    $stagingMismatches = @(Get-DirectoryMismatches $manifest $stagingFull)
    if ($stagingMismatches.Count -gt 0) {
      $first = ($stagingMismatches | Select-Object -First 5) -join '; '
      Fail $script:ExitVerification ('staged copy verification failed: ' + $first)
    }
    Write-Info ('staged copy verified: ' + $manifest.fileCount + ' files, ' + $manifest.totalBytes + ' bytes')

    if (-not $Force) {
      $action = 'Replace target contents with verified snapshot ''' + $SnapshotId + ''' (' + $manifest.fileCount + ' files)'
      if (-not $PSCmdlet.ShouldProcess($targetFull, $action)) {
        Fail $script:ExitRuntime 'restore cancelled by the user; target unchanged'
      }
    }

    $targetExisted = Test-Path -LiteralPath $targetFull -PathType Container
    if ($targetExisted) {
      $preRestoreId = 'pre-restore-' + [DateTime]::UtcNow.ToString('yyyyMMdd-HHmmss-fff') + '-' + [guid]::NewGuid().ToString('N').Substring(0, 8)
      $backupScript = Join-Path $PSScriptRoot 'linhome-backup.ps1'
      if (-not (Test-Path -LiteralPath $backupScript -PathType Leaf)) {
        Fail $script:ExitRuntime ('pre-restore backup script is missing: ' + $backupScript)
      }
      $backupOutput = & $backupScript -Source $targetFull -SnapshotsDir $snapshotsFull -Label 'pre-restore' -SnapshotId $preRestoreId 2>&1
      $backupExitCode = $LASTEXITCODE
      if ($backupExitCode -ne 0) {
        foreach ($line in $backupOutput) {
          Write-Info ('pre-restore backup: ' + $line.ToString())
        }
        Fail $script:ExitRuntime ('pre-restore snapshot failed with exit code ' + $backupExitCode + '; target unchanged')
      }
      Write-Info ('pre-restore snapshot created: ' + $preRestoreId)
    } else {
      Write-Info 'target does not exist; no pre-restore snapshot is needed'
    }

    $oldPath = $null
    if ($targetExisted) {
      $oldPath = $targetFull + '.linhome-old-' + [guid]::NewGuid().ToString('N').Substring(0, 8)
      if (Test-Path -LiteralPath $oldPath) {
        Fail $script:ExitRuntime ('refusing to reuse existing old-target path: ' + $oldPath)
      }
      try {
        Move-Item -LiteralPath $targetFull -Destination $oldPath -ErrorAction Stop
      } catch {
        Fail $script:ExitRuntime ('could not move the current target aside (' + $_.Exception.Message + '); target unchanged')
      }
    }

    try {
      Move-Item -LiteralPath $stagingFull -Destination $targetFull -ErrorAction Stop
      $script:CreatedStaging = $false
    } catch {
      $moveMessage = $_.Exception.Message
      if (Test-Path -LiteralPath $targetFull) {
        Remove-Item -LiteralPath $targetFull -Recurse -Force -ErrorAction SilentlyContinue
      }
      if ($oldPath -and (Test-Path -LiteralPath $oldPath)) {
        try {
          Move-Item -LiteralPath $oldPath -Destination $targetFull -ErrorAction Stop
        } catch {
          Fail $script:ExitRuntime ('swap failed and rollback failed; the previous target remains at ' + $oldPath + ': ' + $_.Exception.Message)
        }
      }
      Fail $script:ExitRuntime ('could not move the verified staging copy into place (' + $moveMessage + '); previous target restored')
    }

    $postMismatches = @(Get-DirectoryMismatches $manifest $targetFull)
    if ($postMismatches.Count -gt 0) {
      $first = ($postMismatches | Select-Object -First 5) -join '; '
      try {
        Remove-Item -LiteralPath $targetFull -Recurse -Force -ErrorAction Stop
        if ($oldPath -and (Test-Path -LiteralPath $oldPath)) {
          Move-Item -LiteralPath $oldPath -Destination $targetFull -ErrorAction Stop
        }
      } catch {
        $remaining = if ($oldPath) { $oldPath } else { '(none)' }
        Fail $script:ExitVerification ('post-restore verification failed (' + $first + ') and rollback failed; previous content remains at ' + $remaining + ': ' + $_.Exception.Message)
      }
      Fail $script:ExitVerification ('post-restore verification failed; previous target restored: ' + $first)
    }
    Write-Info ('restored target verified: ' + $manifest.fileCount + ' files, ' + $manifest.totalBytes + ' bytes')

    if ($oldPath -and (Test-Path -LiteralPath $oldPath)) {
      try {
        Remove-Item -LiteralPath $oldPath -Recurse -Force -ErrorAction Stop
      } catch {
        Write-Info ('restored target is verified, but the previous copy could not be deleted; it remains at ' + $oldPath + ': ' + $_.Exception.Message)
      }
    }

    try {
      $seriePath = Join-Path $snapshotsFull 'serie.json'
      $serie = Read-Serie $seriePath
      $now = [DateTime]::UtcNow.ToString('o')
      $serie.lastKnownGood = $SnapshotId
      $serie.updatedAt = $now
      $lastRestore = [pscustomobject]@{
        snapshotId = $SnapshotId
        target = $targetFull
        restoredAt = $now
        preRestoreSnapshotId = $preRestoreId
      }
      $serie | Add-Member -NotePropertyName lastRestore -NotePropertyValue $lastRestore -Force
      Write-Serie $seriePath $serie
    } catch {
      Fail $script:ExitRuntime ('files were restored and verified, but serie.json could not be updated: ' + $_.Exception.Message)
    }

    Write-Info ('restore complete: ''' + $SnapshotId + ''' -> ' + $targetFull + ' (' + $manifest.fileCount + ' files, ' + $manifest.totalBytes + ' bytes; all hashes verified)')
    if ($preRestoreId) {
      Write-Info ('pre-restore snapshot: ' + $preRestoreId)
    }
  } finally {
    if ($script:CreatedStaging -and $script:StagingPath -and (Test-Path -LiteralPath $script:StagingPath)) {
      try {
        Remove-Item -LiteralPath $script:StagingPath -Recurse -Force -ErrorAction Stop
        Write-Info ('removed staging directory: ' + $script:StagingPath)
      } catch {
        Write-Info ('WARNING: could not remove staging directory ' + $script:StagingPath + ': ' + $_.Exception.Message)
      }
    }
  }
}

$exitCode = 0
$planOnly = [bool]$WhatIfPreference
if ($planOnly) {
  # Windows PowerShell 5.1 leaks -WhatIf into Get-FileHash's internal path
  # resolution ("Retrieve the value for property 'ProviderPath'"), which then
  # returns no Hash. Keep the intent in $planOnly and validate normally.
  $WhatIfPreference = $false
}
try {
  if ($List) {
    Invoke-List
  } else {
    Invoke-Restore -PlanOnly $planOnly
  }
} catch {
  $exitCode = Get-LinhomeExitCode $_
  [Console]::Error.WriteLine('linhome-restore: ' + $_.Exception.Message)
}
exit $exitCode
