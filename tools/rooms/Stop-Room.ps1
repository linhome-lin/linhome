# Stop one room server by its validated PID file.
#
# Only a process that the room's own PID record names may be stopped. Before any
# kill this script re-checks the live process: the PID must still exist, its start
# time must match the recorded one, its command line must contain the recorded room
# marker token, and the record and command line must not name the live Harness
# home. A record that fails any check is reported and left running; there is no
# flag that bypasses these checks.
#
# For the disposable clinic and workshop rooms the kill switch is Reset-Room.ps1,
# which stops the same validated process and then wipes the room tree.
#
# Exit codes: 0 stopped (or nothing was running), 1 runtime failure, 2 usage,
# 3 refused by a safety rule, 4 prerequisite missing.

[CmdletBinding()]
param(
  # Room to stop: home, clinic, or workshop.
  [string]$Room,

  # Base directory of the room layout. Defaults to this checkout.
  [string]$Root,

  # Seconds to wait for the process tree to disappear.
  [int]$TimeoutSeconds = 15,

  # Validate and print what would be stopped without stopping anything.
  [switch]$DryRun,

  # Print this help and exit.
  [switch]$Help
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'

. (Join-Path $PSScriptRoot 'RoomCommon.ps1')

$script:StopRoomName = 'Stop-Room.ps1'

function Wait-RoomPortClosed {
  param([int]$PortNumber, [int]$Timeout)
  $deadline = (Get-Date).AddSeconds($Timeout)
  while ((Get-Date) -lt $deadline) {
    if (-not (Test-RoomPortOpen -PortNumber $PortNumber)) { return $true }
    Start-Sleep -Milliseconds 250
  }
  return (-not (Test-RoomPortOpen -PortNumber $PortNumber))
}

# --- main -------------------------------------------------------------------

$resultCode = $script:RoomExitOk
try {
  if ($Help.IsPresent) {
    Write-RoomsUsage -ScriptName $script:StopRoomName `
      -Synopsis 'stop one room server through its validated PID record' `
      -Options @(
        '-Room <name>            Room to stop: home, clinic, or workshop (required).',
        '-Root <base>            Base directory of the room layout. Defaults to this checkout.',
        '-TimeoutSeconds <n>     Seconds to wait for the process tree (default 15).',
        '-DryRun                 Validate and print what would be stopped, without stopping.',
        '-Help                   Print this help and exit.'
      ) `
      -Examples @(
        'Stop-Room.ps1 -Room home',
        'Stop-Room.ps1 -Room workshop -DryRun',
        'Stop-Room.ps1 -Room clinic -Root D:\Linhome-spaces'
      )
    exit $script:RoomExitOk
  }

  $definition = Get-RoomDefinition $Room
  $layout = Get-RoomLayout -Root $Root -Room $definition.Name
  Assert-RoomBaseLocation $layout
  Assert-RoomTargetLocation $layout
  [void](Read-RoomMarker $layout)

  if ($TimeoutSeconds -lt 3 -or $TimeoutSeconds -gt 300) {
    throw (New-RoomFailure $script:RoomExitUsage '-TimeoutSeconds must be between 3 and 300')
  }

  $pidTarget = Get-RoomPidTarget $layout
  switch ($pidTarget.State) {
    'none' {
      Write-RoomLine ('linhome-rooms: room "' + $definition.Name + '" is not running (no PID file)')
      exit $script:RoomExitOk
    }
    'gone' {
      if (-not $DryRun.IsPresent) { Remove-RoomPidFile $layout }
      Write-RoomLine ('linhome-rooms: room "' + $definition.Name +
        '" is not running (recorded process is already gone); stale PID file cleaned up')
      exit $script:RoomExitOk
    }
    'invalid' {
      throw (New-RoomFailure $script:RoomExitRefusal ('refusing to stop anything: the PID file "' + $layout.PidPath +
        '" is not a valid record (' + $pidTarget.Reason + '). It is left untouched; inspect it by hand.'))
    }
  }

  $processId = [int]$pidTarget.ProcessInfo.processId
  $portNumber = 0
  [void][int]::TryParse([string](Get-RoomProperty $pidTarget.Record 'port' 0), [ref]$portNumber)
  if ($DryRun.IsPresent) {
    Write-RoomLine ('linhome-rooms: WOULD STOP room=' + $definition.Name + ' pid=' + $processId +
      ' (' + $layout.RoomRoot + ')')
    exit $script:RoomExitOk
  }

  Write-RoomLog -Layout $layout -Message ('stopping (pid ' + $processId + ')')
  $stopped = Stop-RoomProcessTree -ProcessId $processId -TimeoutSeconds $TimeoutSeconds
  if (-not $stopped) {
    Write-RoomLog -Layout $layout -Message ('stop failed: process ' + $processId + ' did not exit')
    throw (New-RoomFailure $script:RoomExitRuntime ('process ' + $processId + ' did not exit within ' +
      $TimeoutSeconds + ' seconds; the PID file is kept for a retry'))
  }
  Remove-RoomPidFile $layout
  Write-RoomLog -Layout $layout -Message 'stopped'
  Write-RoomLine ('linhome-rooms: STOPPED room=' + $definition.Name + ' pid=' + $processId)
  if ($portNumber -ge 1024) {
    if (Wait-RoomPortClosed -PortNumber $portNumber -Timeout $TimeoutSeconds) {
      Write-RoomLine ('  port ' + $portNumber + ' is closed')
    } else {
      [Console]::Error.WriteLine('linhome-rooms: warning: port ' + $portNumber + ' is still open after the stop')
    }
  }
} catch {
  Write-RoomError ('stop-room: ' + $_.Exception.Message)
  $resultCode = Get-RoomExitCode $_
}

exit $resultCode
