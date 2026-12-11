# Explicit-path repair helper for a Harness home, used by the clinic room.
#
# The clinic room never writes the live home by default: its own DSH_HOME is the
# clinic room home and the repair targets below are explicit arguments. This
# wrapper adds the clinic's safety rules on top of tools\linhome-backup.ps1 and
# tools\linhome-restore.ps1:
#
#   * -Home and -SnapshotsDir are always spelled out by the caller; there is no
#     ambient default derived from the environment.
#   * a backup refuses while the target's room server is running;
#   * a restore requires -HomeStopped, refuses while the room server is running,
#     and refuses an unknown snapshot id; the restore script takes its own
#     'pre-restore' snapshot and verifies the result before exiting 0.
#
# The wrapper never prints or copies credential values; it only reports whether a
# credentials file exists. The snapshots it writes with -Backup are plaintext
# copies of the home: keep the store private.
#
# Exit codes: 0 success, 1 runtime or verification failure, 2 usage, 3 refused by
# a safety rule, 4 prerequisite missing (paths or snapshot store absent).

[CmdletBinding()]
param(
  # The home to read, back up, or restore. Always explicit; no default.
  [Alias('Home')]
  [string]$HomeDir,

  # Snapshot store to read or write. Always explicit; no default.
  [string]$SnapshotsDir,

  # Report the target's shape: counts, top-level entries, profile/session/
  # credentials presence, room and running state. Writes nothing.
  [switch]$Diagnose,

  # List snapshots in -SnapshotsDir. Writes nothing.
  [switch]$List,

  # Create a verified snapshot of -Home in -SnapshotsDir.
  [switch]$Backup,

  # Restore this explicit snapshot id into -Home. Requires -HomeStopped.
  [string]$Restore,

  # Operator attestation that the target home is stopped. Required by -Restore.
  [switch]$HomeStopped,

  # Label recorded in a -Backup snapshot manifest.
  [string]$Label = 'manual',

  # Keep at most this many newest non-protected snapshots after -Backup (0 keeps all).
  [int]$Keep = 0,

  # Print the resolved plan without writing anything.
  [switch]$DryRun,

  # Print this help and exit.
  [switch]$Help
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'

. (Join-Path $PSScriptRoot 'RoomCommon.ps1')

$script:RepairName = 'Repair-Home.ps1'

function Get-PowerShellExecutable {
  $found = Get-Command -Name 'powershell.exe' -CommandType Application -ErrorAction SilentlyContinue |
    Select-Object -First 1
  if ($null -ne $found) { return $found.Source }
  $fallback = Join-Path $PSHOME 'powershell.exe'
  if (Test-Path -LiteralPath $fallback -PathType Leaf) { return $fallback }
  throw (New-RoomFailure $script:RoomExitPrerequisite 'powershell.exe not found')
}

function Get-RecoveryScriptPath {
  param([string]$Name)
  $path = Join-Path (Get-RoomsRepoRoot) ('tools\' + $Name)
  if (-not (Test-Path -LiteralPath $path -PathType Leaf)) {
    throw (New-RoomFailure $script:RoomExitPrerequisite ('recovery script not found: ' + $path))
  }
  return $path
}

# Run one recovery script with an explicit-path argument list. DSH_HOME and
# DSH_PROFILE_DIR are cleared for the child so no recovery default can resolve to
# the live home even if an argument is missing.
function Invoke-RecoveryChild {
  param([string]$ScriptPath, [string[]]$Arguments)
  $powershell = Get-PowerShellExecutable
  $saved = @{}
  foreach ($name in @('DSH_HOME', 'DSH_PROFILE_DIR')) {
    $saved[$name] = [Environment]::GetEnvironmentVariable($name, 'Process')
    [Environment]::SetEnvironmentVariable($name, $null, 'Process')
  }
  try {
    # Out-Host keeps the child's transcript visible without polluting the
    # function's return value with output objects.
    & $powershell -NoProfile -ExecutionPolicy Bypass -File $ScriptPath @Arguments 2>&1 | Out-Host
    $childExit = [int]$LASTEXITCODE
    return $childExit
  } finally {
    foreach ($name in $saved.Keys) {
      [Environment]::SetEnvironmentVariable($name, $saved[$name], 'Process')
    }
  }
}

function ConvertTo-RepairExitCode {
  param([int]$ChildExit)
  switch ($ChildExit) {
    0 { return $script:RoomExitOk }
    2 { return $script:RoomExitUsage }
    4 { return $script:RoomExitRefusal }
    default { return $script:RoomExitRuntime }
  }
}

# Describe the room context of a home: is it a room home, and is that room's
# server currently running?
function Get-RepairRoomState {
  param([string]$HomePath)
  $state = [pscustomobject]@{
    IsRoomHome = $false
    Room = $null
    Running = $false
    ProcessId = $null
    IsLiveHome = $false
    ContextInvalid = $false
    Detail = ''
  }
  $state.IsLiveHome = (Test-RoomPathEqual $HomePath (Get-RoomsLiveDshHome))
  $parent = Split-Path -Parent $HomePath
  if ([string]::IsNullOrWhiteSpace($parent)) { return $state }
  $markerPath = Join-Path $parent $script:RoomMarkerFileName
  if (-not (Test-Path -LiteralPath $markerPath -PathType Leaf)) { return $state }
  try {
    $marker = Read-RoomJsonFile $markerPath
    $roomName = [string](Get-RoomProperty $marker 'room')
    $baseRoot = [string](Get-RoomProperty $marker 'baseRoot')
    if ([string]::IsNullOrWhiteSpace($roomName) -or [string]::IsNullOrWhiteSpace($baseRoot)) {
      $state.ContextInvalid = $true
      $state.Detail = 'room marker is incomplete: ' + $markerPath
      return $state
    }
    $layout = Get-RoomLayout -Root $baseRoot -Room $roomName
    if (-not (Test-RoomPathEqual $layout.Home $HomePath)) {
      $state.ContextInvalid = $true
      $state.Detail = 'room marker names another home: ' + $markerPath
      return $state
    }
    [void](Read-RoomMarker $layout)
    $state.IsRoomHome = $true
    $state.Room = $roomName
    $pidTarget = Get-RoomPidTarget $layout
    if ($pidTarget.State -eq 'running') {
      $state.Running = $true
      $state.ProcessId = $pidTarget.ProcessInfo.processId
      $state.Detail = 'room "' + $roomName + '" server is running (pid ' + $state.ProcessId + ')'
    } elseif ($pidTarget.State -eq 'invalid') {
      # The run state cannot be proven from an invalid record; fail closed.
      $state.ContextInvalid = $true
      $state.Detail = 'room "' + $roomName + '" has an invalid PID record: ' + $pidTarget.Reason
    } elseif ($pidTarget.State -eq 'gone') {
      $state.Detail = 'room "' + $roomName + '" PID record is stale (process is gone)'
    }
  } catch {
    $state.IsRoomHome = $false
    $state.ContextInvalid = $true
    $state.Detail = 'room context is unreadable: ' + $_.Exception.Message
  }
  return $state
}

function Write-RepairPlanLine {
  param([string]$Text)
  Write-Output ('  ' + $Text)
}

# --- main -------------------------------------------------------------------

$resultCode = $script:RoomExitOk
try {
  if ($Help.IsPresent) {
    Write-Output 'linhome-rooms Repair-Home.ps1: explicit-path backup, restore, and diagnostics for one home'
    Write-Output ''
    Write-Output 'Usage:'
    Write-Output '  Repair-Home.ps1 -Home <dir> -SnapshotsDir <dir> -Diagnose'
    Write-Output '  Repair-Home.ps1 -Home <dir> -SnapshotsDir <dir> -List'
    Write-Output '  Repair-Home.ps1 -Home <dir> -SnapshotsDir <dir> -Backup [-Label <text>] [-Keep <n>]'
    Write-Output '  Repair-Home.ps1 -Home <dir> -SnapshotsDir <dir> -Restore <id> -HomeStopped'
    Write-Output ''
    Write-Output 'Options:'
    Write-Output '  -Home <dir>          The home to read, back up, or restore. Required; no default.'
    Write-Output '  -SnapshotsDir <dir>  Snapshot store. Required for -List/-Backup/-Restore;'
    Write-Output '                       optional for -Diagnose. Never inside -Home.'
    Write-Output '  -Diagnose            Report shape and room/running state. Writes nothing.'
    Write-Output '  -List                List snapshots in -SnapshotsDir.'
    Write-Output '  -Backup              Create a verified snapshot. Refused while the room runs.'
    Write-Output '  -Restore <id>        Restore an explicit snapshot id. Requires -HomeStopped'
    Write-Output '                       and a stopped target; takes a pre-restore snapshot.'
    Write-Output '  -HomeStopped         Operator attestation that the target home is stopped.'
    Write-Output '  -Label <text>        Label recorded in a backup manifest (default manual).'
    Write-Output '  -Keep <n>            Keep at most this many newest snapshots after a backup.'
    Write-Output '  -DryRun              Print the resolved plan without running the script.'
    Write-Output '  -Help                Print this help and exit.'
    Write-Output ''
    Write-Output 'Exit codes: 0 success, 1 runtime or verification failure, 2 usage,'
    Write-Output '            3 refused by a safety rule, 4 prerequisite missing.'
    Write-Output ''
    Write-Output 'Clinics never inherit the live home; every target here is explicit. The'
    Write-Output 'snapshots are plaintext copies of the home, so keep the store private.'
    exit $script:RoomExitOk
  }

  $modes = 0
  if ($Diagnose.IsPresent) { $modes++ }
  if ($List.IsPresent) { $modes++ }
  if ($Backup.IsPresent) { $modes++ }
  if (-not [string]::IsNullOrWhiteSpace($Restore)) { $modes++ }
  if ($modes -eq 0) {
    throw (New-RoomFailure $script:RoomExitUsage ('one mode is required: -Diagnose, -List, -Backup, or ' +
      '-Restore <snapshot-id>'))
  }
  if ($modes -gt 1) {
    throw (New-RoomFailure $script:RoomExitUsage 'only one mode may be requested at a time')
  }
  if ([string]::IsNullOrWhiteSpace($HomeDir)) {
    throw (New-RoomFailure $script:RoomExitUsage '-Home <dir> is required; there is no default target')
  }
  $homePath = Resolve-RoomPath $HomeDir 'home'
  if (-not (Test-Path -LiteralPath $homePath -PathType Container)) {
    throw (New-RoomFailure $script:RoomExitPrerequisite ('home directory not found: ' + $homePath))
  }
  $volumeRoot = [System.IO.Path]::GetPathRoot($homePath)
  if ($homePath.Length -le $volumeRoot.Length) {
    throw (New-RoomFailure $script:RoomExitRefusal 'refusing to repair a volume root as a home: ' + $homePath)
  }

  $needsSnapshots = $List.IsPresent -or $Backup.IsPresent -or (-not [string]::IsNullOrWhiteSpace($Restore))
  $snapshotsPath = $null
  if ($needsSnapshots -and [string]::IsNullOrWhiteSpace($SnapshotsDir)) {
    throw (New-RoomFailure $script:RoomExitUsage '-SnapshotsDir <dir> is required for -List, -Backup, and -Restore')
  }
  if (-not [string]::IsNullOrWhiteSpace($SnapshotsDir)) {
    $snapshotsPath = Resolve-RoomPath $SnapshotsDir 'snapshot store'
    if ((Test-RoomPathEqual $snapshotsPath $homePath) -or (Test-RoomPathWithin $snapshotsPath $homePath)) {
      throw (New-RoomFailure $script:RoomExitRefusal ('refusing a snapshot store inside the home: ' + $snapshotsPath))
    }
    if (Test-RoomPathWithin $homePath $snapshotsPath) {
      throw (New-RoomFailure $script:RoomExitRefusal ('refusing a home inside the snapshot store: ' + $homePath))
    }
  }
  if ($Keep -lt 0 -or $Keep -gt 1000) {
    throw (New-RoomFailure $script:RoomExitUsage '-Keep must be between 0 and 1000')
  }
  if (-not [string]::IsNullOrWhiteSpace($Label) -and $Label.Length -gt 120) {
    throw (New-RoomFailure $script:RoomExitUsage '-Label must be 120 characters or fewer')
  }

  $roomState = Get-RepairRoomState -HomePath $homePath
  $liveNote = ''
  if ($roomState.IsLiveHome) {
    $liveNote = 'the target is the live Harness home; stop the running application before a restore'
  } elseif ($roomState.IsRoomHome) {
    $liveNote = 'the target is the home of room "' + $roomState.Room + '"'
  } else {
    $liveNote = 'the target is not a managed room home'
  }

  if ($Diagnose.IsPresent) {
    $files = @(Get-ChildItem -LiteralPath $homePath -Recurse -Force -ErrorAction SilentlyContinue -File)
    $bytes = [int64]0
    foreach ($file in $files) { $bytes += [int64]$file.Length }
    Write-RoomLine ('linhome-rooms: repair diagnostics for ' + $homePath)
    Write-RoomLine ('  files:            ' + $files.Count + ' (' + $bytes + ' bytes)')
    Write-RoomLine ('  room context:     ' + $liveNote)
    if (-not [string]::IsNullOrWhiteSpace($roomState.Detail)) {
      Write-RoomLine ('  room state:       ' + $roomState.Detail)
    }
    $topLevel = @(Get-ChildItem -LiteralPath $homePath -Force -ErrorAction SilentlyContinue |
      Sort-Object -Property Name | ForEach-Object { $_.Name })
    Write-RoomLine ('  top level:        ' + ($topLevel -join ', '))
    $facts = [ordered]@{
      'profiles directory' = (Test-Path -LiteralPath (Join-Path $homePath 'profiles') -PathType Container)
      'sessions directory' = (Test-Path -LiteralPath (Join-Path $homePath 'sessions') -PathType Container)
      'credentials file' = (Test-Path -LiteralPath (Join-Path $homePath '.credentials.yaml') -PathType Leaf)
      'home instruction file' = (Test-Path -LiteralPath (Join-Path $homePath 'AGENTS.md') -PathType Leaf)
      'profile patch at home root' = (Test-Path -LiteralPath (Join-Path $homePath 'cordis.patch.yml') -PathType Leaf)
    }
    foreach ($name in $facts.Keys) {
      $value = if ($facts[$name]) { 'present' } else { 'absent' }
      Write-RoomLine ('  ' + $name + ': ' + $value)
    }
    if (-not [string]::IsNullOrWhiteSpace($snapshotsPath)) {
      if (Test-Path -LiteralPath (Join-Path $snapshotsPath 'serie.json') -PathType Leaf) {
        Write-RoomLine ('  snapshot store:   ' + $snapshotsPath + ' (serie.json present)')
      } elseif (Test-Path -LiteralPath $snapshotsPath -PathType Container) {
        Write-RoomLine ('  snapshot store:   ' + $snapshotsPath + ' (no serie.json)')
      } else {
        Write-RoomLine ('  snapshot store:   ' + $snapshotsPath + ' (does not exist yet)')
      }
    }
    Write-RoomLine '  writes:           none'
    exit $script:RoomExitOk
  }

  if ($List.IsPresent) {
    if (-not (Test-Path -LiteralPath $snapshotsPath -PathType Container)) {
      throw (New-RoomFailure $script:RoomExitPrerequisite ('snapshot store not found: ' + $snapshotsPath))
    }
    $restoreScript = Get-RecoveryScriptPath 'linhome-restore.ps1'
    $childExit = Invoke-RecoveryChild -ScriptPath $restoreScript -Arguments @(
      '-List', '-SnapshotsDir', $snapshotsPath)
    $mapped = ConvertTo-RepairExitCode $childExit
    if ($mapped -ne $script:RoomExitOk) {
      throw (New-RoomFailure $mapped ('snapshot listing failed (linhome-restore.ps1 exit ' + $childExit + ')'))
    }
    exit $script:RoomExitOk
  }

  if ($Backup.IsPresent) {
    if ($roomState.Running) {
      throw (New-RoomFailure $script:RoomExitRefusal ('refusing to back up a home whose room server is running (' +
        $roomState.Detail + '); stop it first so the copy is not torn'))
    }
    if ($roomState.ContextInvalid) {
      throw (New-RoomFailure $script:RoomExitRefusal ('refusing to back up: the room context cannot be validated (' +
        $roomState.Detail + '); stop the room and repair or remove its marker first'))
    }
    $backupScript = Get-RecoveryScriptPath 'linhome-backup.ps1'
    $arguments = @('-Source', $homePath, '-SnapshotsDir', $snapshotsPath, '-Label', $Label)
    if ($Keep -gt 0) { $arguments += @('-Keep', [string]$Keep) }
    if ($DryRun.IsPresent) { $arguments += '-DryRun' }
    if ($roomState.IsLiveHome) {
      Write-RoomLine 'linhome-rooms: warning: the target is the live Harness home; run the backup while DSH is idle'
    }
    $childExit = Invoke-RecoveryChild -ScriptPath $backupScript -Arguments $arguments
    $mapped = ConvertTo-RepairExitCode $childExit
    if ($mapped -ne $script:RoomExitOk) {
      throw (New-RoomFailure $mapped ('backup failed (linhome-backup.ps1 exit ' + $childExit + ')'))
    }
    if (-not $DryRun.IsPresent) {
      Write-RoomLine ('linhome-rooms: BACKUP OK ' + $homePath + ' -> ' + $snapshotsPath)
    }
    exit $script:RoomExitOk
  }

  # Restore mode.
  if ([string]::IsNullOrWhiteSpace($Restore) -or $Restore -notmatch '^[A-Za-z0-9][A-Za-z0-9._-]{0,99}$') {
    throw (New-RoomFailure $script:RoomExitUsage ('-Restore needs an explicit snapshot id (1-100 characters ' +
      'A-Z a-z 0-9 . _ -)'))
  }
  if (-not $HomeStopped.IsPresent) {
    throw (New-RoomFailure $script:RoomExitRefusal ('refusing to restore into a home without -HomeStopped: stop the ' +
      'target home first (DSH must not be serving it), then rerun with -HomeStopped'))
  }
  if ($roomState.Running) {
    throw (New-RoomFailure $script:RoomExitRefusal ('refusing to restore while the room server is running (' +
      $roomState.Detail + '); stop it with Stop-Room.ps1 first'))
  }
  if ($roomState.ContextInvalid) {
    throw (New-RoomFailure $script:RoomExitRefusal ('refusing to restore: the room context cannot be validated (' +
      $roomState.Detail + '); stop the room and repair or remove its marker first'))
  }
  if ($roomState.IsLiveHome -and $homePath.Equals((Get-RoomsLiveDshHome), [System.StringComparison]::OrdinalIgnoreCase)) {
    Write-RoomLine 'linhome-rooms: warning: restoring the live Harness home; the application must be stopped first'
  }
  if (-not (Test-Path -LiteralPath $snapshotsPath -PathType Container)) {
    throw (New-RoomFailure $script:RoomExitPrerequisite ('snapshot store not found: ' + $snapshotsPath))
  }
  $snapshotDir = Join-Path $snapshotsPath $Restore
  if (-not (Test-Path -LiteralPath (Join-Path $snapshotDir 'manifest.json') -PathType Leaf)) {
    throw (New-RoomFailure $script:RoomExitRefusal ('unknown snapshot "' + $Restore + '"; run -List to see the ' +
      'snapshots in ' + $snapshotsPath))
  }
  $restoreScript = Get-RecoveryScriptPath 'linhome-restore.ps1'
  if ($DryRun.IsPresent) {
    Write-RoomLine 'linhome-rooms: DRY RUN; restore plan only'
    Write-RoomLine ('  home:             ' + $homePath)
    Write-RoomLine ('  snapshot:         ' + $Restore + ' (' + $snapshotDir + ')')
    Write-RoomLine ('  snapshot store:   ' + $snapshotsPath)
    Write-RoomLine '  stopped:          operator attests the home is stopped (-HomeStopped)'
    Write-RoomLine '  command:          linhome-restore.ps1 -SnapshotId <id> -SnapshotsDir <store> -Target <home> -Force'
    exit $script:RoomExitOk
  }
  Write-RoomLine ('linhome-rooms: restoring snapshot "' + $Restore + '" into ' + $homePath)
  $childExit = Invoke-RecoveryChild -ScriptPath $restoreScript -Arguments @(
    '-SnapshotId', $Restore, '-SnapshotsDir', $snapshotsPath, '-Target', $homePath, '-Force')
  $mapped = ConvertTo-RepairExitCode $childExit
  if ($mapped -ne $script:RoomExitOk) {
    if ($childExit -eq 3) {
      throw (New-RoomFailure $script:RoomExitRuntime ('restore verification failed (linhome-restore.ps1 exit 3); ' +
        'the restore script rolls back its own swap and the target is either untouched or the previous copy'))
    }
    throw (New-RoomFailure $mapped ('restore failed (linhome-restore.ps1 exit ' + $childExit + ')'))
  }
  Write-RoomLine ('linhome-rooms: RESTORED ' + $homePath + ' from ' + $Restore)
  Write-RoomLine '  restart the home before using it; the running server was never repaired in place'
} catch {
  Write-RoomError ('repair-home: ' + $_.Exception.Message)
  $resultCode = Get-RoomExitCode $_
}

exit $resultCode
