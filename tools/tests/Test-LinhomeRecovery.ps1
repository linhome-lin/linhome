# Self-contained functional test for Linhome's filesystem backup/restore tooling.
#
# Runs on Windows PowerShell 5.1, creates only unique temporary directories, and
# never reads or writes the live DSH home. Each scenario runs the production
# scripts in a fresh powershell.exe process, so exit codes are the real CLI
# contract rather than an in-process approximation.
[CmdletBinding()]
param(
  # Parent directory for the throwaway test tree. Defaults to the OS temp dir.
  [string]$TestRoot
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'

$script:ToolsDir = Split-Path -Parent $PSScriptRoot
$script:BackupScript = Join-Path $script:ToolsDir 'linhome-backup.ps1'
$script:RestoreScript = Join-Path $script:ToolsDir 'linhome-restore.ps1'
$script:PowerShell = (Get-Command powershell.exe -ErrorAction Stop).Source
$script:Checks = 0
$script:Failures = 0
$script:EmptySha256 = 'e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855'

function Add-Check {
  param([bool]$Passed, [string]$Name)
  $script:Checks++
  if ($Passed) {
    Write-Host ('  PASS  ' + $Name)
  } else {
    $script:Failures++
    Write-Host ('  FAIL  ' + $Name) -ForegroundColor Red
  }
}

function Assert-Equal {
  param($Expected, $Actual, [string]$Name)
  $passed = $Expected -eq $Actual
  Add-Check $passed $Name
  if (-not $passed) {
    Write-Host ('        expected: [' + $Expected + ']') -ForegroundColor DarkYellow
    Write-Host ('        actual:   [' + $Actual + ']') -ForegroundColor DarkYellow
  }
}

function Assert-True {
  param([bool]$Condition, [string]$Name)
  Add-Check $Condition $Name
}

function Assert-Match {
  param([string]$Text, [string]$Pattern, [string]$Name)
  $passed = $Text -match $Pattern
  Add-Check $passed $Name
  if (-not $passed) {
    Write-Host ('        pattern: ' + $Pattern) -ForegroundColor DarkYellow
  }
}

function Assert-MapEqual {
  param([hashtable]$Expected, [hashtable]$Actual, [string]$Name)
  $differences = New-Object 'System.Collections.Generic.List[string]'
  foreach ($key in $Expected.Keys) {
    if (-not $Actual.ContainsKey($key)) {
      $differences.Add('missing file: ' + $key)
    } elseif ($Actual[$key] -ne $Expected[$key]) {
      $differences.Add('hash differs: ' + $key)
    }
  }
  foreach ($key in $Actual.Keys) {
    if (-not $Expected.ContainsKey($key)) {
      $differences.Add('unexpected file: ' + $key)
    }
  }
  Add-Check ($differences.Count -eq 0) $Name
  if ($differences.Count -gt 0) {
    foreach ($difference in $differences) {
      Write-Host ('        ' + $difference) -ForegroundColor DarkYellow
    }
  }
}

function Invoke-Tool {
  param([string]$Script, [string[]]$Arguments)
  if (-not (Test-Path -LiteralPath $Script)) {
    return [pscustomobject]@{ ExitCode = 127; Output = 'missing script: ' + $Script }
  }
  # A child powershell.exe writing to stderr yields ErrorRecords under 2>&1;
  # with the caller's ErrorActionPreference=Stop that would abort the test
  # instead of returning the child's exit code. Capture with Continue locally.
  $previousPreference = $ErrorActionPreference
  $output = $null
  $exitCode = 125
  try {
    $ErrorActionPreference = 'Continue'
    $output = & $script:PowerShell -NoProfile -ExecutionPolicy Bypass -File $Script @Arguments 2>&1
    $exitCode = $LASTEXITCODE
  } finally {
    $ErrorActionPreference = $previousPreference
  }
  $text = ($output | ForEach-Object { $_.ToString() }) -join "`n"
  return [pscustomobject]@{ ExitCode = $exitCode; Output = $text }
}

function Read-Utf8 {
  param([string]$Path)
  return [System.IO.File]::ReadAllText($Path, (New-Object System.Text.UTF8Encoding($false)))
}

function Read-Json {
  param([string]$Path)
  return (Read-Utf8 $Path | ConvertFrom-Json)
}

function Write-TestFile {
  param([string]$Root, [string]$RelativePath, [string]$Content)
  $path = Join-Path $Root ($RelativePath -replace '/', '\')
  $parent = Split-Path -Parent $path
  if (-not (Test-Path -LiteralPath $parent)) {
    New-Item -ItemType Directory -Path $parent -Force | Out-Null
  }
  [System.IO.File]::WriteAllText($path, $Content, (New-Object System.Text.UTF8Encoding($false)))
  return $path
}

function Get-HashMap {
  param([string]$Root)
  $map = @{}
  $items = Get-ChildItem -LiteralPath $Root -Recurse -Force -File -ErrorAction Stop
  foreach ($item in $items) {
    $relative = $item.FullName.Substring($Root.Length).TrimStart('\', '/') -replace '\\', '/'
    $map[$relative] = (Get-FileHash -LiteralPath $item.FullName -Algorithm SHA256).Hash.ToLowerInvariant()
  }
  return $map
}

function Get-SourceFileCount {
  param([string]$Root)
  return @(Get-ChildItem -LiteralPath $Root -Recurse -Force -File -ErrorAction Stop).Count
}

function Get-SourceByteCount {
  param([string]$Root)
  $measure = Get-ChildItem -LiteralPath $Root -Recurse -Force -File -ErrorAction Stop |
    Measure-Object -Property Length -Sum
  if ($null -eq $measure.Sum) { return 0 }
  return [int64]$measure.Sum
}

function New-TestHome {
  param([string]$Root)
  New-Item -ItemType Directory -Path $Root -Force | Out-Null
  Write-TestFile $Root 'note.txt' "root note v1`nsecond line`n" | Out-Null
  Write-TestFile $Root 'nested/deep/nested.txt' 'nested content' | Out-Null
  Write-TestFile $Root 'sessions/fake-session.jsonl' '{"type":"session","seq":1}' + "`n" + '{"type":"message","seq":2}' + "`n" | Out-Null
  Write-TestFile $Root '.hidden/config.json' '{"hidden":true}' | Out-Null
  # Keep this test script pure ASCII: Windows PowerShell 5.1 reads a BOM-less
  # .ps1 as ANSI, so a literal non-ASCII filename would change meaning per host.
  $unicodeName = 'unicode-' + [char]0x0444 + [char]0x0430 + [char]0x0439 + [char]0x043B + '.txt'
  Write-TestFile $Root $unicodeName 'unicode content' | Out-Null
  New-Item -ItemType Directory -Path (Join-Path $Root 'empty-dir') -Force | Out-Null
  [System.IO.File]::WriteAllBytes((Join-Path $Root 'zero.bin'), [byte[]]@())
}

function Invoke-Case {
  param([string]$Name, [scriptblock]$Body)
  Write-Host ''
  Write-Host ('== ' + $Name + ' ==')
  try {
    & $Body
  } catch {
    $script:Failures++
    Write-Host ('  FAIL  case threw: ' + $_.Exception.Message) -ForegroundColor Red
    if ($_.ScriptStackTrace) {
      Write-Host ('        ' + $_.ScriptStackTrace) -ForegroundColor DarkYellow
    }
  }
}

function Assert-ScriptsParse {
  foreach ($scriptPath in @($script:BackupScript, $script:RestoreScript)) {
    $exists = Test-Path -LiteralPath $scriptPath
    Add-Check $exists ('script exists: ' + (Split-Path -Leaf $scriptPath))
    if ($exists) {
      try {
        [void][scriptblock]::Create((Read-Utf8 $scriptPath))
        Add-Check $true ('script parses: ' + (Split-Path -Leaf $scriptPath))
      } catch {
        Add-Check $false ('script parses: ' + (Split-Path -Leaf $scriptPath) + ' (' + $_.Exception.Message + ')')
      }
    }
  }
}

$baseRoot = if ($TestRoot) { $TestRoot } else { [System.IO.Path]::GetTempPath() }
$tempRoot = Join-Path $baseRoot ('linhome-recovery-test-' + [guid]::NewGuid().ToString('N'))
New-Item -ItemType Directory -Path $tempRoot -Force | Out-Null
$resultCode = 1

try {
  Write-Host ('Linhome recovery test root: ' + $tempRoot)
  Assert-ScriptsParse

  Invoke-Case 'T1: backup creates a verified snapshot with a complete manifest' {
    $case = Join-Path $tempRoot 't1'
    $homeDir = Join-Path $case 'home'
    $snapshots = Join-Path $case 'snapshots'
    New-Item -ItemType Directory -Path $case -Force | Out-Null
    New-TestHome $homeDir
    $originalMap = Get-HashMap $homeDir
    $sourceCount = Get-SourceFileCount $homeDir
    $sourceBytes = Get-SourceByteCount $homeDir

    $result = Invoke-Tool $script:BackupScript @('-Source', $homeDir, '-SnapshotsDir', $snapshots, '-Label', 'pre-compaction', '-SnapshotId', 'snap-pre-compaction')
    Assert-Equal 0 $result.ExitCode 'T1 backup exits 0'
    if ($result.ExitCode -ne 0) { Write-Host $result.Output; return }

    $snapshotDir = Join-Path $snapshots 'snap-pre-compaction'
    Assert-True (Test-Path -LiteralPath $snapshotDir) 'T1 snapshot directory exists'
    $manifestPath = Join-Path $snapshotDir 'manifest.json'
    $hashPath = Join-Path $snapshotDir 'manifest.sha256'
    Assert-True (Test-Path -LiteralPath $manifestPath) 'T1 manifest.json exists'
    Assert-True (Test-Path -LiteralPath $hashPath) 'T1 manifest.sha256 exists'

    $manifest = Read-Json $manifestPath
    Assert-Equal 1 $manifest.formatVersion 'T1 manifest formatVersion is 1'
    Assert-Equal 'snap-pre-compaction' $manifest.snapshotId 'T1 manifest snapshotId'
    Assert-Equal 'pre-compaction' $manifest.label 'T1 manifest label'
    Assert-Equal ([System.IO.Path]::GetFullPath($homeDir)) $manifest.sourcePath 'T1 manifest sourcePath'
    Assert-Equal $sourceCount $manifest.fileCount 'T1 manifest fileCount'
    Assert-Equal $sourceBytes $manifest.totalBytes 'T1 manifest totalBytes'
    Assert-Equal $sourceCount @($manifest.files).Count 'T1 manifest files length'

    $zeroEntry = @($manifest.files) | Where-Object { $_.path -eq 'zero.bin' }
    Assert-Equal 1 @($zeroEntry).Count 'T1 zero-byte file recorded'
    if (@($zeroEntry).Count -eq 1) {
      Assert-Equal 0 $zeroEntry.size 'T1 zero-byte file size is 0'
      Assert-Equal $script:EmptySha256 $zeroEntry.sha256 'T1 zero-byte file SHA256'
    }
    Assert-True (@($manifest.directories) -contains 'empty-dir') 'T1 empty directory recorded'

    $manifestHashesMatch = $true
    foreach ($fileEntry in @($manifest.files)) {
      if ($originalMap[$fileEntry.path] -ne $fileEntry.sha256) { $manifestHashesMatch = $false }
    }
    Assert-True $manifestHashesMatch 'T1 every manifest hash matches the source'

    $snapshotMap = Get-HashMap (Join-Path $snapshotDir 'home')
    Assert-MapEqual $originalMap $snapshotMap 'T1 snapshot copy matches source hashes'

    $manifestHashLine = (Read-Utf8 $hashPath).Trim()
    $expectedManifestHash = (Get-FileHash -LiteralPath $manifestPath -Algorithm SHA256).Hash.ToLowerInvariant()
    Assert-Equal $expectedManifestHash $manifestHashLine.Substring(0, 64) 'T1 manifest.sha256 matches manifest bytes'

    $serie = Read-Json (Join-Path $snapshots 'serie.json')
    Assert-Equal 'snap-pre-compaction' $serie.lastKnownGood 'T1 serie lastKnownGood is the new snapshot'
    Assert-Equal 1 @($serie.snapshots).Count 'T1 serie records one snapshot'
  }

  Invoke-Case 'T2: backup refuses to overwrite an existing snapshot id' {
    $case = Join-Path $tempRoot 't1'
    $homeDir = Join-Path $case 'home'
    $snapshots = Join-Path $case 'snapshots'
    $snapshotDir = Join-Path $snapshots 'snap-pre-compaction'
    $seriePath = Join-Path $snapshots 'serie.json'
    $manifestBefore = (Get-FileHash -LiteralPath (Join-Path $snapshotDir 'manifest.json') -Algorithm SHA256).Hash
    $serieBefore = (Get-FileHash -LiteralPath $seriePath -Algorithm SHA256).Hash

    $result = Invoke-Tool $script:BackupScript @('-Source', $homeDir, '-SnapshotsDir', $snapshots, '-Label', 'again', '-SnapshotId', 'snap-pre-compaction')
    Assert-Equal 4 $result.ExitCode 'T2 overwrite refused with exit 4'
    Assert-Match $result.Output '(?i)exists|already|refus' 'T2 refusal names the conflict'
    if ($result.ExitCode -ne 4) { Write-Host $result.Output }

    $manifestAfter = (Get-FileHash -LiteralPath (Join-Path $snapshotDir 'manifest.json') -Algorithm SHA256).Hash
    $serieAfter = (Get-FileHash -LiteralPath $seriePath -Algorithm SHA256).Hash
    Assert-Equal $manifestBefore $manifestAfter 'T2 refused backup left manifest unchanged'
    Assert-Equal $serieBefore $serieAfter 'T2 refused backup left serie unchanged'
    Assert-Equal 1 @(Get-ChildItem -LiteralPath $snapshots -Force -Directory).Count 'T2 still one snapshot directory'
  }

  Invoke-Case 'T3: -DryRun reports a plan without writing anything' {
    $case = Join-Path $tempRoot 't1'
    $homeDir = Join-Path $case 'home'
    $snapshots = Join-Path $case 'snapshots'
    $seriePath = Join-Path $snapshots 'serie.json'
    $serieBefore = (Get-FileHash -LiteralPath $seriePath -Algorithm SHA256).Hash

    $result = Invoke-Tool $script:BackupScript @('-Source', $homeDir, '-SnapshotsDir', $snapshots, '-Label', 'dry', '-SnapshotId', 'snap-dry', '-DryRun')
    Assert-Equal 0 $result.ExitCode 'T3 dry run exits 0'
    Assert-Match $result.Output '(?i)dry.?run|would' 'T3 dry run reports what it would do'
    Assert-True (-not (Test-Path -LiteralPath (Join-Path $snapshots 'snap-dry'))) 'T3 dry run created no snapshot'
    $serieAfter = (Get-FileHash -LiteralPath $seriePath -Algorithm SHA256).Hash
    Assert-Equal $serieBefore $serieAfter 'T3 dry run left serie unchanged'
  }

  Invoke-Case 'T4: defaults resolve a generated id and $env:DSH_HOME as source' {
    $case = Join-Path $tempRoot 't4'
    $homeDir = Join-Path $case 'home'
    $snapshots = Join-Path $case 'snapshots-default'
    New-Item -ItemType Directory -Path $case -Force | Out-Null
    New-TestHome $homeDir

    $savedDshHome = $env:DSH_HOME
    try {
      $env:DSH_HOME = $homeDir
      $result = Invoke-Tool $script:BackupScript @('-SnapshotsDir', $snapshots, '-Label', 'pre-migration')
    } finally {
      if ($null -eq $savedDshHome) {
        Remove-Item Env:DSH_HOME -ErrorAction SilentlyContinue
      } else {
        $env:DSH_HOME = $savedDshHome
      }
    }
    Assert-Equal 0 $result.ExitCode 'T4 backup with default source id exits 0'
    if ($result.ExitCode -ne 0) { Write-Host $result.Output; return }
    $directories = @(Get-ChildItem -LiteralPath $snapshots -Force -Directory)
    Assert-Equal 1 $directories.Count 'T4 created exactly one snapshot directory'
    Assert-Match $directories[0].Name '^\d{8}-\d{6}-\d{3}-pre-migration$' 'T4 default id is timestamp plus label'
    $manifest = Read-Json (Join-Path $directories[0].FullName 'manifest.json')
    Assert-Equal ([System.IO.Path]::GetFullPath($homeDir)) $manifest.sourcePath 'T4 default source came from DSH_HOME'

    $defaultPlan = Invoke-Tool $script:BackupScript @('-Source', $homeDir, '-Label', 'path-check', '-DryRun')
    Assert-Equal 0 $defaultPlan.ExitCode 'T4 default snapshots path resolves for dry run'
    Assert-Match $defaultPlan.Output 'linhome-recovery' 'T4 default snapshots directory is snapshots\linhome-recovery'
  }

  Invoke-Case 'T5: restore repairs corruption and keeps a pre-restore snapshot' {
    $case = Join-Path $tempRoot 't1'
    $homeDir = Join-Path $case 'home'
    $snapshots = Join-Path $case 'snapshots'
    $originalMap = Get-HashMap $homeDir
    $corruptedContent = 'CORRUPTED CONTENT'

    Write-TestFile $homeDir 'note.txt' $corruptedContent | Out-Null
    Remove-Item -LiteralPath (Join-Path $homeDir 'sessions/fake-session.jsonl') -Force
    Remove-Item -LiteralPath (Join-Path $homeDir 'zero.bin') -Force
    Remove-Item -LiteralPath (Join-Path $homeDir 'empty-dir') -Recurse -Force
    Write-TestFile $homeDir 'rogue.txt' 'not in the snapshot' | Out-Null

    $result = Invoke-Tool $script:RestoreScript @('-SnapshotsDir', $snapshots, '-SnapshotId', 'snap-pre-compaction', '-Target', $homeDir, '-Force')
    Assert-Equal 0 $result.ExitCode 'T5 restore exits 0'
    if ($result.ExitCode -ne 0) { Write-Host $result.Output; return }
    Assert-Match $result.Output '(?i)verified|restor' 'T5 restore reports verification'

    $restoredMap = Get-HashMap $homeDir
    Assert-MapEqual $originalMap $restoredMap 'T5 restored home matches the snapshot hashes'
    Assert-True (Test-Path -LiteralPath (Join-Path $homeDir 'empty-dir') -PathType Container) 'T5 empty directory restored'
    Assert-True (-not (Test-Path -LiteralPath (Join-Path $homeDir 'rogue.txt'))) 'T5 rogue file removed by swap'

    $serie = Read-Json (Join-Path $snapshots 'serie.json')
    $preRestore = @($serie.snapshots) | Where-Object { $_.label -eq 'pre-restore' } |
      Sort-Object -Property createdAt -Descending | Select-Object -First 1
    Assert-True ($null -ne $preRestore) 'T5 automatic pre-restore snapshot recorded'
    if ($null -ne $preRestore) {
      $preSnapshotDir = Join-Path $snapshots $preRestore.snapshotId
      Assert-True (Test-Path -LiteralPath $preSnapshotDir) 'T5 pre-restore snapshot directory exists'
      $preManifest = Read-Json (Join-Path $preSnapshotDir 'manifest.json')
      Assert-Equal ([System.IO.Path]::GetFullPath($homeDir)) $preManifest.sourcePath 'T5 pre-restore snapshot captured the target'
      Assert-Equal $corruptedContent (Read-Utf8 (Join-Path $preSnapshotDir 'home\note.txt')) 'T5 pre-restore snapshot holds the corrupted state'
      Assert-True (-not (Test-Path -LiteralPath (Join-Path $preSnapshotDir 'home\zero.bin'))) 'T5 pre-restore snapshot reflects deleted files'
    }
    Assert-Equal 'snap-pre-compaction' $serie.lastKnownGood 'T5 lastKnownGood points at the restored snapshot'
    $leftoverStaging = @(Get-ChildItem -LiteralPath $case -Force -Directory -ErrorAction SilentlyContinue |
      Where-Object { $_.Name -like '.linhome-restore-staging-*' })
    Assert-Equal 0 $leftoverStaging.Count 'T5 no staging directory left behind'
  }

  Invoke-Case 'T6: restore refuses a tampered snapshot and never touches the target' {
    $case = Join-Path $tempRoot 't1'
    $homeDir = Join-Path $case 'home'
    $snapshots = Join-Path $case 'snapshots'
    $targetMap = Get-HashMap $homeDir

    $tamperBackup = Invoke-Tool $script:BackupScript @('-Source', $homeDir, '-SnapshotsDir', $snapshots, '-Label', 'tamper-file', '-SnapshotId', 'snap-tamper')
    Assert-Equal 0 $tamperBackup.ExitCode 'T6 second backup exits 0'
    $tamperNote = Join-Path $snapshots 'snap-tamper\home\note.txt'
    $bytes = [System.IO.File]::ReadAllBytes($tamperNote)
    $bytes[0] = $bytes[0] -bxor 0xFF
    [System.IO.File]::WriteAllBytes($tamperNote, $bytes)

    $result = Invoke-Tool $script:RestoreScript @('-SnapshotsDir', $snapshots, '-SnapshotId', 'snap-tamper', '-Target', $homeDir, '-Force')
    Assert-Equal 3 $result.ExitCode 'T6 tampered snapshot refused with exit 3'
    Assert-Match $result.Output '(?i)hash|verif|tamper' 'T6 verification failure is explained'
    $afterMap = Get-HashMap $homeDir
    Assert-MapEqual $targetMap $afterMap 'T6 target untouched after verification failure'

    $manifestBackup = Invoke-Tool $script:BackupScript @('-Source', $homeDir, '-SnapshotsDir', $snapshots, '-Label', 'tamper-manifest', '-SnapshotId', 'snap-manifest')
    Assert-Equal 0 $manifestBackup.ExitCode 'T6 third backup exits 0'
    $manifestPath = Join-Path $snapshots 'snap-manifest\manifest.json'
    $manifestText = Read-Utf8 $manifestPath
    $tamperedText = [regex]::Replace($manifestText, '"fileCount":\s*\d+', '"fileCount": 999')
    Assert-True ($tamperedText -ne $manifestText) 'T6 manifest text altered for the test'
    [System.IO.File]::WriteAllText($manifestPath, $tamperedText, (New-Object System.Text.UTF8Encoding($false)))

    $manifestResult = Invoke-Tool $script:RestoreScript @('-SnapshotsDir', $snapshots, '-SnapshotId', 'snap-manifest', '-Target', $homeDir, '-Force')
    Assert-Equal 3 $manifestResult.ExitCode 'T6 tampered manifest refused with exit 3'
    Assert-Match $manifestResult.Output '(?i)manifest|hash|verif' 'T6 manifest failure is explained'
    $afterManifestMap = Get-HashMap $homeDir
    Assert-MapEqual $targetMap $afterManifestMap 'T6 target untouched after manifest failure'
  }

  Invoke-Case 'T7: -WhatIf previews a restore without changing the target' {
    $case = Join-Path $tempRoot 't1'
    $homeDir = Join-Path $case 'home'
    $snapshots = Join-Path $case 'snapshots'
    $whatIfContent = 'WHATIF STATE'
    Write-TestFile $homeDir 'note.txt' $whatIfContent | Out-Null
    $beforeMap = Get-HashMap $homeDir
    $serie = Read-Json (Join-Path $snapshots 'serie.json')
    $lastKnownGoodBefore = $serie.lastKnownGood

    $result = Invoke-Tool $script:RestoreScript @('-SnapshotsDir', $snapshots, '-SnapshotId', 'snap-pre-compaction', '-Target', $homeDir, '-WhatIf')
    Assert-Equal 0 $result.ExitCode 'T7 WhatIf exits 0'
    Assert-Match $result.Output '(?i)what.?if|would' 'T7 WhatIf reports the plan'
    $afterMap = Get-HashMap $homeDir
    Assert-MapEqual $beforeMap $afterMap 'T7 WhatIf left the target untouched'
    Assert-Equal $whatIfContent (Read-Utf8 (Join-Path $homeDir 'note.txt')) 'T7 WhatIf left corrupted content in place'
    $serieAfter = Read-Json (Join-Path $snapshots 'serie.json')
    Assert-Equal $lastKnownGoodBefore $serieAfter.lastKnownGood 'T7 WhatIf left lastKnownGood unchanged'
    $leftover = @(Get-ChildItem -LiteralPath $case -Force -Directory -ErrorAction SilentlyContinue |
      Where-Object { $_.Name -like '.linhome-restore-staging-*' })
    Assert-Equal 0 $leftover.Count 'T7 WhatIf created no staging directory'

    $cleanup = Invoke-Tool $script:RestoreScript @('-SnapshotsDir', $snapshots, '-SnapshotId', 'snap-pre-compaction', '-Target', $homeDir, '-Force')
    Assert-Equal 0 $cleanup.ExitCode 'T7 cleanup restore exits 0'
  }

  Invoke-Case 'T8: restore -List shows snapshots and the last known good marker' {
    $case = Join-Path $tempRoot 't1'
    $snapshots = Join-Path $case 'snapshots'
    $result = Invoke-Tool $script:RestoreScript @('-SnapshotsDir', $snapshots, '-List')
    Assert-Equal 0 $result.ExitCode 'T8 list exits 0'
    Assert-Match $result.Output 'snap-pre-compaction' 'T8 list includes the baseline snapshot'
    Assert-Match $result.Output 'pre-restore' 'T8 list includes a pre-restore snapshot'
    Assert-Match $result.Output 'snap-tamper' 'T8 list includes later snapshots'
  }

  Invoke-Case 'T9: restore refuses an unknown snapshot without touching the target' {
    $case = Join-Path $tempRoot 't1'
    $homeDir = Join-Path $case 'home'
    $snapshots = Join-Path $case 'snapshots'
    $targetMap = Get-HashMap $homeDir
    $result = Invoke-Tool $script:RestoreScript @('-SnapshotsDir', $snapshots, '-SnapshotId', 'does-not-exist', '-Target', $homeDir, '-Force')
    Assert-Equal 4 $result.ExitCode 'T9 unknown snapshot refused with exit 4'
    Assert-Match $result.Output '(?i)not found|missing|unknown|no snapshot' 'T9 refusal explains the missing snapshot'
    $afterMap = Get-HashMap $homeDir
    Assert-MapEqual $targetMap $afterMap 'T9 target untouched'
  }

  Invoke-Case 'T10: -Keep rotates old snapshots while protecting the last known good' {
    $case = Join-Path $tempRoot 't10'
    $homeDir = Join-Path $case 'home'
    $snapshots = Join-Path $case 'snapshots'
    New-Item -ItemType Directory -Path $case -Force | Out-Null
    New-TestHome $homeDir

    foreach ($id in @('snap-keep-1', 'snap-keep-2', 'snap-keep-3')) {
      $result = Invoke-Tool $script:BackupScript @('-Source', $homeDir, '-SnapshotsDir', $snapshots, '-Label', 'manual', '-SnapshotId', $id, '-Keep', '2')
      Assert-Equal 0 $result.ExitCode ('T10 backup ' + $id + ' exits 0')
    }
    Assert-True (-not (Test-Path -LiteralPath (Join-Path $snapshots 'snap-keep-1'))) 'T10 oldest snapshot pruned'
    Assert-True (Test-Path -LiteralPath (Join-Path $snapshots 'snap-keep-2')) 'T10 second snapshot kept'
    Assert-True (Test-Path -LiteralPath (Join-Path $snapshots 'snap-keep-3')) 'T10 newest snapshot kept'
    $serie = Read-Json (Join-Path $snapshots 'serie.json')
    Assert-Equal 'snap-keep-3' $serie.lastKnownGood 'T10 lastKnownGood stays the newest snapshot'
    Assert-Equal 2 @($serie.snapshots).Count 'T10 serie pruned with the directories'
  }

  Invoke-Case 'T11: backup rejects a missing source with a usage error' {
    $case = Join-Path $tempRoot 't11'
    New-Item -ItemType Directory -Path $case -Force | Out-Null
    $snapshots = Join-Path $case 'snapshots'
    $result = Invoke-Tool $script:BackupScript @('-Source', (Join-Path $case 'missing-home'), '-SnapshotsDir', $snapshots, '-SnapshotId', 'snap-missing')
    Assert-Equal 2 $result.ExitCode 'T11 missing source exits 2'
    Assert-Match $result.Output '(?i)source|not found|does not exist|missing' 'T11 error names the source'
    Assert-True (-not (Test-Path -LiteralPath (Join-Path $snapshots 'snap-missing'))) 'T11 no snapshot was created'
  }

  Invoke-Case 'T12: restore rejects a target inside the snapshots store' {
    $case = Join-Path $tempRoot 't1'
    $snapshots = Join-Path $case 'snapshots'
    $unsafeTarget = Join-Path $snapshots 'evil-target'
    $result = Invoke-Tool $script:RestoreScript @('-SnapshotsDir', $snapshots, '-SnapshotId', 'snap-pre-compaction', '-Target', $unsafeTarget, '-Force')
    Assert-Equal 2 $result.ExitCode 'T12 unsafe target exits 2'
    Assert-Match $result.Output '(?i)unsafe|inside|snapshot' 'T12 unsafe target is explained'
    Assert-True (-not (Test-Path -LiteralPath $unsafeTarget)) 'T12 unsafe target was not created'
  }

  Write-Host ''
  Write-Host ('Checks: ' + $script:Checks + '; failures: ' + $script:Failures)
  if ($script:Failures -eq 0 -and $script:Checks -gt 0) {
    $resultCode = 0
    Write-Host 'ALL RECOVERY TESTS PASSED' -ForegroundColor Green
  } else {
    Write-Host 'RECOVERY TESTS FAILED' -ForegroundColor Red
  }
} finally {
  if ($tempRoot -and (Test-Path -LiteralPath $tempRoot)) {
    $tempFull = [System.IO.Path]::GetFullPath($tempRoot)
    $tempBase = [System.IO.Path]::GetFullPath([System.IO.Path]::GetTempPath())
    if ($tempFull.StartsWith($tempBase, [System.StringComparison]::OrdinalIgnoreCase)) {
      Remove-Item -LiteralPath $tempFull -Recurse -Force -ErrorAction SilentlyContinue
    }
  }
}

exit $resultCode
