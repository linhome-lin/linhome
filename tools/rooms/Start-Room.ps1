# Start one room's server with that room's own DSH home, profile, workspace, and port.
#
# The server runs detached behind a cmd.exe wrapper so its output goes to
# <room>\run\server.log and the caller returns as soon as the port answers. The
# wrapper's PID is recorded in <room>\run\room.pid.json together with the room
# root as a command-line marker; Stop-Room.ps1 re-validates that marker before it
# stops anything. A room's environment never inherits DSH_* or LINHOME_*
# variables, and the workshop room additionally drops credential-shaped
# variables. Only one instance may serve a room home at a time.
#
# Exit codes: 0 started (or a dry run that would start), 1 runtime failure,
# 2 usage, 3 refused by a safety rule, 4 prerequisite missing or port in use.

[CmdletBinding()]
param(
  # Room to start: home, clinic, or workshop.
  [string]$Room,

  # Base directory of the room layout. Defaults to this checkout.
  [string]$Root,

  # TCP port override. 0 (default) uses the port recorded in the room marker.
  [string]$Port = '0',

  # Readiness deadline for the server port, in seconds.
  [int]$StartupTimeoutSeconds = 90,

  # Environment variables to pass through to the room server by name, even when
  # the room sanitizes credentials (workshop). Values come from this process.
  [string[]]$AllowEnv,

  # Print the resolved plan without starting anything.
  [switch]$DryRun,

  # Print this help and exit.
  [switch]$Help
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'

. (Join-Path $PSScriptRoot 'RoomCommon.ps1')

$script:StartRoomName = 'Start-Room.ps1'

function Get-ServerLogTail {
  param($Layout, [int]$MaxChars = 4000)
  $text = Read-RoomSharedTextFile $Layout.ServerLogPath
  if ([string]::IsNullOrEmpty($text)) { return '' }
  if ($text.Length -le $MaxChars) { return $text }
  return $text.Substring($text.Length - $MaxChars)
}

function Write-ServerLogTail {
  param($Layout, [int]$MaxChars = 4000)
  $tail = Get-ServerLogTail -Layout $Layout -MaxChars $MaxChars
  if ([string]::IsNullOrWhiteSpace($tail)) { return }
  [Console]::Error.WriteLine('  last lines of ' + $Layout.ServerLogPath + ':')
  foreach ($line in ($tail -split "`r?`n")) {
    if ($line.Length -gt 0) { [Console]::Error.WriteLine('    ' + $line) }
  }
}

function Write-EnvironmentSummary {
  param($Environment)
  $dropped = @($Environment.HarnessNamesRemoved).Count + @($Environment.CredentialNamesRemoved).Count
  Write-RoomLine ('  inherited env:    ' + $dropped + ' variable(s) dropped; DSH_*/LINHOME_* are never inherited')
  if (@($Environment.CredentialNamesRemoved).Count -gt 0) {
    Write-RoomLine ('  credentials:      dropped ' + (@($Environment.CredentialNamesRemoved) -join ', ') +
      ' (values are not passed; use -AllowEnv to pass one explicitly)')
  }
  if (@($Environment.AllowNames).Count -gt 0) {
    Write-RoomLine ('  allow-list:       passed through by -AllowEnv: ' + (@($Environment.AllowNames) -join ', '))
  }
}

function Wait-RoomServer {
  param(
    [System.Diagnostics.Process]$Process,
    [int]$PortNumber,
    [int]$TimeoutSeconds
  )
  $state = [pscustomobject]@{ Ready = $false; ExitedEarly = $false }
  $deadline = (Get-Date).AddSeconds($TimeoutSeconds)
  while ((Get-Date) -lt $deadline) {
    try {
      $state.ExitedEarly = $Process.HasExited
    } catch [System.InvalidOperationException] {
      $state.ExitedEarly = $true
    }
    if ($state.ExitedEarly) { break }
    if (Test-RoomPortOpen -PortNumber $PortNumber) {
      $state.Ready = $true
      break
    }
    Start-Sleep -Milliseconds 250
  }
  return $state
}

function Get-TokenUrl {
  param($Layout, [int]$PortNumber, [int]$TimeoutSeconds = 8)
  $pattern = 'http://127\.0\.0\.1:' + $PortNumber + '/\?token=[A-Za-z0-9._~+/=-]+'
  $deadline = (Get-Date).AddSeconds($TimeoutSeconds)
  while ((Get-Date) -lt $deadline) {
    $text = Read-RoomSharedTextFile $Layout.ServerLogPath
    if (-not [string]::IsNullOrEmpty($text)) {
      $match = [regex]::Match($text, $pattern)
      if ($match.Success) { return $match.Value }
    }
    Start-Sleep -Milliseconds 250
  }
  return $null
}

# --- main -------------------------------------------------------------------

$resultCode = $script:RoomExitOk
try {
  if ($Help.IsPresent) {
    Write-RoomsUsage -ScriptName $script:StartRoomName `
      -Synopsis 'start one room server with its own DSH home, profile, and port' `
      -Options @(
        '-Room <name>       Room to start: home, clinic, or workshop (required).',
        '-Root <base>       Base directory of the room layout. Defaults to this checkout.',
        '-Port <n>          Port override; 0 (default) uses the port recorded in the marker.',
        '-StartupTimeoutSeconds <n>  Readiness deadline in seconds (default 90).',
        '-AllowEnv <names>  Pass named environment variables through to the server,',
        '                   including when the workshop room sanitizes credentials.',
        '-DryRun            Print the resolved plan without starting anything.',
        '-Help              Print this help and exit.'
      ) `
      -Examples @(
        'Start-Room.ps1 -Room home',
        'Start-Room.ps1 -Room clinic -Root D:\Linhome-spaces',
        'Start-Room.ps1 -Room workshop -DryRun'
      )
    exit $script:RoomExitOk
  }

  $definition = Get-RoomDefinition $Room
  $layout = Get-RoomLayout -Root $Root -Room $definition.Name
  Assert-RoomBaseLocation $layout
  Assert-RoomTargetLocation $layout
  $marker = Read-RoomMarker $layout

  $portNumber = 0
  if (-not [int]::TryParse($Port, [ref]$portNumber) -or $portNumber -lt 0 -or $portNumber -gt 65535) {
    throw (New-RoomFailure $script:RoomExitUsage ('-Port must be an integer between 0 and 65535, got "' + $Port + '"'))
  }
  if ($portNumber -eq 0) { $portNumber = [int](Get-RoomProperty $marker 'port') }
  if ($portNumber -lt 1024) {
    throw (New-RoomFailure $script:RoomExitUsage ('-Port must be 1024-65535, got ' + $portNumber))
  }
  if ($StartupTimeoutSeconds -lt 5 -or $StartupTimeoutSeconds -gt 900) {
    throw (New-RoomFailure $script:RoomExitUsage '-StartupTimeoutSeconds must be between 5 and 900')
  }

  $pidTarget = Get-RoomPidTarget $layout
  if ($pidTarget.State -eq 'running') {
    throw (New-RoomFailure $script:RoomExitRefusal ('room "' + $definition.Name + '" is already running (pid ' +
      $pidTarget.ProcessInfo.processId + '); no two live instances may serve one room home. Stop it first.'))
  }
  if ($pidTarget.State -eq 'invalid') {
    throw (New-RoomFailure $script:RoomExitRefusal ('refusing to start: the existing PID file "' + $layout.PidPath +
      '" is not a valid record (' + $pidTarget.Reason + '). Inspect it by hand; it is left untouched.'))
  }
  Assert-NoOtherLiveRoomForHome $layout

  $plan = New-RoomLaunchPlan -Layout $layout -Port $portNumber -AllowEnv $AllowEnv

  if ($DryRun.IsPresent) {
    Write-RoomLine 'linhome-rooms: DRY RUN; nothing will be written or started'
    Write-RoomLine ('  room:             ' + $definition.Name + ' (' + $definition.Description + ')')
    Write-RoomLine ('  DSH_HOME:         ' + $layout.Home)
    Write-RoomLine ('  DSH_PROFILE_DIR:  ' + $layout.ProfileDir)
    Write-RoomLine ('  DSH_AGENTS_HOME:  ' + $layout.AgentsHome)
    Write-RoomLine ('  workspace:        ' + $layout.Work)
    Write-RoomLine ('  permission mode:  ' + $definition.PermissionMode)
    Write-RoomLine ('  port:             ' + $portNumber)
    Write-RoomLine ('  marker:           ' + $layout.MarkerPath)
    Write-RoomLine ('  server log:       ' + $layout.ServerLogPath)
    Write-EnvironmentSummary $plan.Environment
    Write-RoomLine ('  node:             ' + $plan.Node.Path + ' (' + $plan.Node.Source + ', ' + $plan.Node.Version + ')')
    Write-RoomLine ('  CLI entry:        ' + $plan.Cli.Entry + ' (' + $plan.Cli.Kind + ')')
    if ($definition.RecoveryPatch -and ($plan.Arguments -contains '--patch')) {
      Write-RoomLine '  recovery patch:   selected; new tasks default to the recovery preset'
    }
    Write-RoomLine ('  command:          ' + $plan.DisplayCommand)
    if ($pidTarget.State -eq 'gone') {
      Write-RoomLine ('  stale PID file:   ' + $layout.PidPath + ' (process is gone; a real run removes it)')
    }
    if (Test-RoomPortAvailable $portNumber) {
      Write-RoomLine ('  port:             ' + $portNumber + ' is free')
    } else {
      Write-RoomLine ('  port:             ' + $portNumber + ' is busy; a real run would refuse with exit ' +
        $script:RoomExitPrerequisite)
      exit $script:RoomExitPrerequisite
    }
    exit $script:RoomExitOk
  }

  if (-not (Test-RoomPortAvailable $portNumber)) {
    throw (New-RoomFailure $script:RoomExitPrerequisite ('port ' + $portNumber +
      ' is already in use on 127.0.0.1; refusing to start room "' + $definition.Name + '"'))
  }
  New-RoomDirectory $layout.Run

  $lockPath = Join-Path $layout.Run 'start.lock'
  $lockStream = $null
  $serverProcess = $null
  $pidWritten = $false
  try {
    try {
      $lockStream = [System.IO.File]::Open($lockPath, [System.IO.FileMode]::CreateNew,
        [System.IO.FileAccess]::Write, [System.IO.FileShare]::None)
    } catch [System.IO.IOException] {
      $stale = $false
      if (Test-Path -LiteralPath $lockPath -PathType Leaf) {
        $age = (Get-Date) - (Get-Item -LiteralPath $lockPath -Force).LastWriteTime
        if ($age.TotalSeconds -gt 120) { $stale = $true }
      }
      if ($stale) {
        Remove-Item -LiteralPath $lockPath -Force -ErrorAction SilentlyContinue
        $lockStream = [System.IO.File]::Open($lockPath, [System.IO.FileMode]::CreateNew,
          [System.IO.FileAccess]::Write, [System.IO.FileShare]::None)
      } else {
        throw (New-RoomFailure $script:RoomExitRefusal ('another Start-Room.ps1 is already starting room "' +
          $definition.Name + '" (lock file ' + $lockPath + ')'))
      }
    }
    $lockText = [System.Text.Encoding]::ASCII.GetBytes(
      ([DateTime]::UtcNow.ToString('o') + ' pid=' + $PID + [Environment]::NewLine))
    $lockStream.Write($lockText, 0, $lockText.Length)
    $lockStream.Flush()

    $pidTarget = Get-RoomPidTarget $layout
    if ($pidTarget.State -eq 'running') {
      throw (New-RoomFailure $script:RoomExitRefusal ('room "' + $definition.Name + '" is already running (pid ' +
        $pidTarget.ProcessInfo.processId + ')'))
    }
    if ($pidTarget.State -eq 'invalid') {
      throw (New-RoomFailure $script:RoomExitRefusal ('refusing to start: the existing PID file is not a valid record (' +
        $pidTarget.Reason + ')'))
    }
    if ($pidTarget.State -eq 'gone') {
      Remove-RoomPidFile $layout
    }

    Write-RoomLog -Layout $layout -Message ('starting room (port ' + $portNumber + ', permission ' +
      $definition.PermissionMode + ')')
    $header = [Environment]::NewLine + '===== ' + [DateTime]::UtcNow.ToString('o') + ' Start-Room.ps1 room=' +
      $definition.Name + ' port=' + $portNumber + ' =====' + [Environment]::NewLine
    [System.IO.File]::AppendAllText($layout.ServerLogPath, $header, $script:RoomUtf8)

    $plan = New-RoomLaunchPlan -Layout $layout -Port $portNumber -AllowEnv $AllowEnv
    $serverProcess = Start-RoomDetachedProcess $plan
    $waitState = Wait-RoomServer -Process $serverProcess -PortNumber $portNumber -TimeoutSeconds $StartupTimeoutSeconds
    if ($waitState.ExitedEarly) {
      throw (New-RoomFailure $script:RoomExitRuntime ('the room server exited before the port answered; room "' +
        $definition.Name + '" did not start'))
    }
    if (-not $waitState.Ready) {
      throw (New-RoomFailure $script:RoomExitRuntime ('the room server did not answer on 127.0.0.1:' + $portNumber +
        ' within ' + $StartupTimeoutSeconds + ' seconds'))
    }

    $record = New-RoomPidRecord -Layout $layout -ProcessId $serverProcess.Id -Port $portNumber
    Write-RoomPidFile -Layout $layout -Record $record
    $pidWritten = $true
    Write-RoomLog -Layout $layout -Message ('started (pid ' + $serverProcess.Id + ', port ' + $portNumber + ')')

    $tokenUrl = Get-TokenUrl -Layout $layout -PortNumber $portNumber
    Write-RoomLine ('linhome-rooms: STARTED room=' + $definition.Name + ' pid=' + $serverProcess.Id +
      ' port=' + $portNumber)
    Write-RoomLine ('  url (auth fence): http://127.0.0.1:' + $portNumber + '/')
    if ($null -ne $tokenUrl) {
      Write-RoomLine ('  token url:        ' + $tokenUrl)
    } else {
      Write-RoomLine ('  token url:        printed in ' + $layout.ServerLogPath)
    }
    Write-RoomLine ('  DSH_HOME:         ' + $layout.Home)
    Write-RoomLine ('  log:              ' + $layout.ServerLogPath)
    Write-RoomLine ('  stop:             powershell.exe -NoProfile -ExecutionPolicy Bypass -File ' +
      (ConvertTo-RoomPowerShellLiteral (Join-Path $PSScriptRoot 'Stop-Room.ps1')) + ' -Room ' + $definition.Name)
  } catch {
    if ($null -ne $serverProcess) {
      Stop-RoomProcessTree -ProcessId $serverProcess.Id -TimeoutSeconds 10 | Out-Null
    }
    if ($pidWritten) { Remove-RoomPidFile $layout }
    Write-RoomLog -Layout $layout -Message ('start failed: ' + $_.Exception.Message)
    if ($null -ne $serverProcess) { Write-ServerLogTail -Layout $layout }
    throw
  } finally {
    if ($null -ne $lockStream) {
      try { $lockStream.Dispose() } catch { }
      Remove-Item -LiteralPath $lockPath -Force -ErrorAction SilentlyContinue
    }
  }
} catch {
  Write-RoomError ('start-room: ' + $_.Exception.Message)
  $resultCode = Get-RoomExitCode $_
}

exit $resultCode
