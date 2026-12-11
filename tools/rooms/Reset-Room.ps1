# Wipe and recreate the disposable clinic or workshop room.
#
# Reset-Room.ps1 is the kill switch for the disposable rooms: it stops the room
# through its validated PID record, deletes the whole room tree, and recreates a
# fresh room with New-Room.ps1. It refuses the home room unconditionally: the
# line's home is repaired, never discarded. A real reset requires -Force.
#
# The delete is limited to <base>\rooms\<room> after the room marker and every
# generated path have been validated; a room tree that contains a reparse point
# is refused rather than followed.
#
# Exit codes: 0 reset (or a dry run that would succeed), 1 runtime failure,
# 2 usage, 3 refused by a safety rule, 4 prerequisite missing.

[CmdletBinding()]
param(
  # Room to reset: clinic or workshop. The home room is always refused.
  [string]$Room,

  # Base directory of the room layout. Defaults to this checkout.
  [string]$Root,

  # Actually perform the wipe and recreate. Without it the reset is refused.
  [switch]$Force,

  # Port for the recreated room. 0 (default) keeps the port recorded in the marker.
  [string]$Port = '0',

  # Seconds to wait for the stopped process tree.
  [int]$TimeoutSeconds = 20,

  # Print the plan without stopping, deleting, or recreating anything.
  [switch]$DryRun,

  # Print this help and exit.
  [switch]$Help
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'

. (Join-Path $PSScriptRoot 'RoomCommon.ps1')

$script:ResetRoomName = 'Reset-Room.ps1'

# A room tree must not contain junctions or symlinks: a recursive delete must
# never follow a link out of the room.
function Assert-RoomTreeHasNoReparsePoints {
  param($Layout)
  $items = @(Get-ChildItem -LiteralPath $Layout.RoomRoot -Recurse -Force -ErrorAction SilentlyContinue |
    Where-Object { ($_.Attributes -band [System.IO.FileAttributes]::ReparsePoint) -ne 0 })
  if ($items.Count -gt 0) {
    throw (New-RoomFailure $script:RoomExitRefusal ('refusing to reset "' + $Layout.RoomRoot +
      '": its tree contains a reparse point (' + $items[0].FullName + '). Remove the link by hand first.'))
  }
}

function Get-PowerShellExecutable {
  $found = Get-Command -Name 'powershell.exe' -CommandType Application -ErrorAction SilentlyContinue |
    Select-Object -First 1
  if ($null -ne $found) { return $found.Source }
  $fallback = Join-Path $PSHOME 'powershell.exe'
  if (Test-Path -LiteralPath $fallback -PathType Leaf) { return $fallback }
  throw (New-RoomFailure $script:RoomExitPrerequisite 'powershell.exe not found')
}

# --- main -------------------------------------------------------------------

$resultCode = $script:RoomExitOk
try {
  if ($Help.IsPresent) {
    Write-RoomsUsage -ScriptName $script:ResetRoomName `
      -Synopsis 'wipe and recreate the disposable clinic or workshop room' `
      -Options @(
        '-Room <name>            Room to reset: clinic or workshop. home is always refused.',
        '-Root <base>            Base directory of the room layout. Defaults to this checkout.',
        '-Force                  Actually stop, wipe, and recreate the room.',
        '-Port <n>               Port for the recreated room; 0 keeps the recorded port.',
        '-TimeoutSeconds <n>     Seconds to wait for the stopped process tree (default 20).',
        '-DryRun                 Print the plan without changing anything.',
        '-Help                   Print this help and exit.'
      ) `
      -Examples @(
        'Reset-Room.ps1 -Room workshop -Force',
        'Reset-Room.ps1 -Room clinic -Force -Root D:\Linhome-spaces',
        'Reset-Room.ps1 -Room workshop -DryRun'
      )
    exit $script:RoomExitOk
  }

  $definition = Get-RoomDefinition $Room
  if ($definition.Name -eq 'home') {
    throw (New-RoomFailure $script:RoomExitRefusal ('Reset-Room.ps1 refuses the home room: the line''s home is ' +
      'repaired, never discarded. Use Stop-Room.ps1 to stop it and Repair-Home.ps1 to repair it.'))
  }
  if (-not $definition.ResetAllowed) {
    throw (New-RoomFailure $script:RoomExitRefusal ('room "' + $definition.Name + '" is not disposable; reset is refused'))
  }

  $layout = Get-RoomLayout -Root $Root -Room $definition.Name
  Assert-RoomBaseLocation $layout
  Assert-RoomTargetLocation $layout
  $marker = Read-RoomMarker $layout
  if ($TimeoutSeconds -lt 3 -or $TimeoutSeconds -gt 300) {
    throw (New-RoomFailure $script:RoomExitUsage '-TimeoutSeconds must be between 3 and 300')
  }

  $portNumber = 0
  if (-not [int]::TryParse($Port, [ref]$portNumber) -or $portNumber -lt 0 -or $portNumber -gt 65535) {
    throw (New-RoomFailure $script:RoomExitUsage ('-Port must be an integer between 0 and 65535, got "' + $Port + '"'))
  }
  if ($portNumber -eq 0) { $portNumber = [int](Get-RoomProperty $marker 'port') }
  if ($portNumber -lt 1024) {
    throw (New-RoomFailure $script:RoomExitUsage ('-Port must be 1024-65535, got ' + $portNumber))
  }

  $pidTarget = Get-RoomPidTarget $layout
  if ($pidTarget.State -eq 'invalid') {
    throw (New-RoomFailure $script:RoomExitRefusal ('refusing to reset: the room PID file "' + $layout.PidPath +
      '" is not a valid record (' + $pidTarget.Reason + '). Stop the room by hand first.'))
  }

  if (-not $Force.IsPresent -and -not $DryRun.IsPresent) {
    $runningNote = ''
    if ($pidTarget.State -eq 'running') {
      $runningNote = ' The room is running (pid ' + $pidTarget.ProcessInfo.processId +
        '); -Force would stop it through its validated PID record first.'
    }
    throw (New-RoomFailure $script:RoomExitRefusal ('refusing to wipe room "' + $definition.Name + '" at ' +
      $layout.RoomRoot + ': pass -Force to delete the whole room tree and recreate it.' + $runningNote))
  }

  if ($DryRun.IsPresent) {
    Write-RoomLine ('linhome-rooms: DRY RUN; room "' + $definition.Name + '" would be reset')
    Write-RoomLine ('  room root:        ' + $layout.RoomRoot)
    Write-RoomLine ('  delete:           ' + $layout.RoomRoot + ' (the whole room tree)')
    Write-RoomLine ('  recreate:         DSH_HOME ' + $layout.Home + ', port ' + $portNumber)
    if ($pidTarget.State -eq 'running') {
      Write-RoomLine ('  stop first:       pid ' + $pidTarget.ProcessInfo.processId +
        ' through its validated PID record')
    } else {
      Write-RoomLine '  stop first:       nothing is running'
    }
    Write-RoomLine '  a real reset requires -Force'
    exit $script:RoomExitOk
  }

  Assert-RoomTreeHasNoReparsePoints $layout

  if ($pidTarget.State -eq 'running') {
    $processId = [int]$pidTarget.ProcessInfo.processId
    Write-RoomLog -Layout $layout -Message ('reset: stopping pid ' + $processId)
    $stopped = Stop-RoomProcessTree -ProcessId $processId -TimeoutSeconds $TimeoutSeconds
    if (-not $stopped) {
      throw (New-RoomFailure $script:RoomExitRuntime ('process ' + $processId + ' did not exit within ' +
        $TimeoutSeconds + ' seconds; the room was not wiped'))
    }
  }
  Remove-RoomPidFile $layout

  try {
    Remove-Item -LiteralPath $layout.RoomRoot -Recurse -Force -ErrorAction Stop
  } catch {
    throw (New-RoomFailure $script:RoomExitRuntime ('could not delete the room tree "' + $layout.RoomRoot + '": ' +
      $_.Exception.Message))
  }
  if (Test-Path -LiteralPath $layout.RoomRoot) {
    throw (New-RoomFailure $script:RoomExitRuntime ('the room tree still exists after deletion: ' + $layout.RoomRoot))
  }

  $newRoomScript = Join-Path $PSScriptRoot 'New-Room.ps1'
  $powershell = Get-PowerShellExecutable
  $newRoomArguments = @('-Room', $definition.Name, '-Root', $layout.Root, '-Port', [string]$portNumber)
  Write-RoomLine ('linhome-rooms: wiped room "' + $definition.Name + '"; recreating ' + $layout.RoomRoot)
  & $powershell -NoProfile -ExecutionPolicy Bypass -File $newRoomScript @newRoomArguments
  $childExit = $LASTEXITCODE
  if ($childExit -ne 0) {
    throw (New-RoomFailure ([int]$childExit) ('room "' + $definition.Name +
      '" was wiped but New-Room.ps1 failed to recreate it (exit ' + $childExit + '); run New-Room.ps1 by hand'))
  }
  Write-RoomLine ('linhome-rooms: RESET room=' + $definition.Name + ' port=' + $portNumber)
} catch {
  Write-RoomError ('reset-room: ' + $_.Exception.Message)
  $resultCode = Get-RoomExitCode $_
}

exit $resultCode
