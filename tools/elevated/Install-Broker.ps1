# Linhome elevated broker installer (administrator only).
#
# Idempotent installer for the narrow SYSTEM broker:
#   * creates C:\ProgramData\Linhome\elevated with an administrator-only ACL
#     (SYSTEM and Administrators full control; inheritance removed);
#   * copies Start-Broker.ps1 and BrokerCommon.ps1 there so the normal user
#     cannot modify the code that will run as SYSTEM;
#   * creates or preserves the policy file, including the allowed caller SIDs;
#   * registers the LinhomeElevatedBroker scheduled task (SYSTEM, at startup);
#   * starts it once and reports whether the pipe is listening.
#
# Run it from an elevated prompt. It prints every step before doing it. With
# -DryRun/-WhatIf it prints the plan and changes nothing, even without admin
# rights. -Uninstall reverses everything; the audit log is preserved unless
# -PurgeAudit is passed.
#
# It refuses to touch the live DSH profile: no path outside
# C:\ProgramData\Linhome\elevated (or the -ProgramDataRoot override) is modified.
#
# Windows PowerShell 5.1. This file stays ASCII so 5.1 reads it without a BOM.
#
# Exit codes: 0 success or dry run, 1 runtime failure, 2 usage error, 3 refused
# (requires an elevated administrator, or an unsafe/invalid policy state).

[CmdletBinding()]
param(
  # Reverse the installation.
  [switch]$Uninstall,

  # Print the plan and change nothing.
  [switch]$DryRun,

  # Alias for -DryRun.
  [switch]$WhatIf,

  # Allowed caller accounts/SIDs. Default: the account running this installer.
  # When the installer is elevated from the normal user's desktop (UAC), the
  # default is that normal user. If you install from a separate admin account,
  # pass the normal account explicitly, for example -AllowedUser 'DMSHL6\shema'.
  [string[]]$AllowedUser,

  # Services the broker may restart, for example -AllowedService 'Spooler','Fax'.
  [string[]]$AllowedService,

  # Drive letters the broker may format (still requires an explicit confirm
  # token from the client), for example -FormatLetter 'E','F'.
  [string[]]$FormatLetter,

  # File systems allowed for FormatVolume.
  [string[]]$AllowedFileSystem = @('NTFS', 'exFAT'),

  # VeraCrypt executable path; enables the VeraCrypt operations when set.
  [string]$VeraCryptExe,

  # Fixed VeraCrypt slots. Each entry: @{ id='vault'; container='D:\v.hc'; letter='V'; keyfile='' }.
  [hashtable[]]$VeraCryptSlot,

  # Installed layout root. Override only for tests.
  [string]$ProgramDataRoot = (Join-Path $env:ProgramData 'Linhome\elevated'),

  # Scheduled task name. Override only for tests.
  [string]$TaskName = 'LinhomeElevatedBroker',

  # Pipe name written into the policy; must match the client.
  [string]$PipeName = 'LinhomeElevated',

  # Regenerate policy.json from the parameters above instead of preserving an
  # existing policy. Existing policy is backed up first.
  [switch]$ResetPolicy,

  # With -Uninstall, also delete the audit log.
  [switch]$PurgeAudit
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'

$script:InstallerSourceDirectory = $PSScriptRoot
. (Join-Path $PSScriptRoot 'BrokerCommon.ps1')

$script:InstallerExitCode = $script:BrokerExitRuntime
$script:InstallerDryRun = ($DryRun.IsPresent -or $WhatIf.IsPresent)
$script:InstallerPowerShell = Join-Path $env:SystemRoot 'System32\WindowsPowerShell\v1.0\powershell.exe'
$script:InstallerBrokerScript = Join-Path $ProgramDataRoot 'Start-Broker.ps1'
$script:InstallerCommonScript = Join-Path $ProgramDataRoot 'BrokerCommon.ps1'
$script:InstallerPolicyPath = Join-Path $ProgramDataRoot 'policy.json'
$script:InstallerAuditPath = Join-Path $ProgramDataRoot 'audit.jsonl'

function Write-InstallerStep {
  param([string]$Kind, [string]$Text)
  $prefix = '[' + $Kind + ']'
  Write-Host ($prefix.PadRight(8) + $Text)
}

function Test-InstallerPipeListening {
  param([string]$Name)
  return (Test-Path -LiteralPath ('\\.\pipe\' + $Name))
}

function New-InstallerPolicyObject {
  param(
    [string[]]$Callers,
    [string[]]$Services,
    [string[]]$FormatLetters,
    [string[]]$FileSystems,
    [string]$Exe,
    [hashtable[]]$Slots,
    [string]$Name
  )

  $resolvedFileSystems = @()
  foreach ($fileSystem in @($FileSystems)) {
    $canonical = Get-BrokerCanonicalFileSystem $fileSystem
    if ($null -eq $canonical) {
      throw ('usage: unsupported file system ' + $fileSystem + ' (expected NTFS, exFAT or FAT32)')
    }
    if ($resolvedFileSystems -notcontains $canonical) { $resolvedFileSystems += $canonical }
  }
  $resolvedLetters = @()
  foreach ($letter in @($FormatLetters)) {
    if ($letter -notmatch '^[A-Za-z]$') {
      throw ('usage: FormatLetter must be one drive letter: ' + $letter)
    }
    $upper = $letter.ToUpperInvariant()
    if ($resolvedLetters -notcontains $upper) { $resolvedLetters += $upper }
  }
  $resolvedServices = @()
  foreach ($service in @($Services)) {
    if ($service -notmatch '^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$') {
      throw ('usage: AllowedService must be a plain service name: ' + $service)
    }
    if ($resolvedServices -notcontains $service) { $resolvedServices += $service }
  }

  $slotTable = [ordered]@{}
  foreach ($slot in @($Slots)) {
    if ($null -eq $slot) { continue }
    $slotId = [string]$slot['id']
    $container = [string]$slot['container']
    $letter = [string]$slot['letter']
    $keyfile = ''
    if ($slot.ContainsKey('keyfile') -and $null -ne $slot['keyfile']) { $keyfile = [string]$slot['keyfile'] }
    if ($slotId -notmatch '^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$') { throw ('usage: invalid VeraCrypt slot id: ' + $slotId) }
    if (-not [System.IO.Path]::IsPathRooted($container) -or $container.StartsWith('\\')) { throw ('usage: VeraCrypt container must be an absolute local path: ' + $container) }
    if ($letter -notmatch '^[A-Za-z]$') { throw ('usage: VeraCrypt slot letter must be one drive letter: ' + $letter) }
    $slotEntry = [ordered]@{
      container = [System.IO.Path]::GetFullPath($container)
      letter    = $letter.ToUpperInvariant()
    }
    if (-not [string]::IsNullOrEmpty($keyfile)) {
      if (-not [System.IO.Path]::IsPathRooted($keyfile) -or $keyfile.StartsWith('\\')) { throw ('usage: VeraCrypt keyfile must be an absolute local path: ' + $keyfile) }
      $slotEntry['keyfile'] = [System.IO.Path]::GetFullPath($keyfile)
    }
    $slotTable[$slotId] = $slotEntry
  }

  $exePath = ''
  if (-not [string]::IsNullOrWhiteSpace($Exe)) {
    if (-not [System.IO.Path]::IsPathRooted($Exe) -or $Exe.StartsWith('\\')) {
      throw 'usage: VeraCryptExe must be an absolute local path'
    }
    $exePath = [System.IO.Path]::GetFullPath($Exe)
  }

  return [ordered]@{
    schemaVersion = $script:BrokerSchemaVersion
    pipeName      = $Name
    auditPath     = $script:InstallerAuditPath
    allowedCallers = @($Callers)
    limits        = [ordered]@{
      maxJobBytes        = $script:BrokerMaxJobBytes
      readTimeoutSeconds = $script:BrokerReadTimeoutSeconds
      maxAuditTail       = $script:BrokerMaxAuditTail
    }
    enforceAcl    = $true
    formatVolume  = [ordered]@{
      allowedLetters     = @($resolvedLetters)
      allowedFileSystems = @($resolvedFileSystems)
    }
    veraCrypt     = [ordered]@{
      exePath = $exePath
      slots   = $slotTable
    }
    power         = [ordered]@{
      allowedSettings = @('sleep-ac', 'sleep-dc', 'lid-ac', 'lid-dc')
      sleepMinutesMin = 1
      sleepMinutesMax = 180
      lidActions      = @('sleep', 'do-nothing')
    }
    services      = [ordered]@{
      allowedNames = @($resolvedServices)
    }
  }
}

function Set-InstallerProtectedDirectoryAcl {
  param([string]$Path)

  $security = New-Object System.Security.AccessControl.DirectorySecurity
  $security.SetAccessRuleProtection($true, $false)
  $inheritance = [System.Security.AccessControl.InheritanceFlags]::ContainerInherit -bor [System.Security.AccessControl.InheritanceFlags]::ObjectInherit
  $propagation = [System.Security.AccessControl.PropagationFlags]::None
  $allow = [System.Security.AccessControl.AccessControlType]::Allow
  foreach ($sidText in @($script:BrokerSystemSid, $script:BrokerAdministratorsSid)) {
    $sid = New-Object System.Security.Principal.SecurityIdentifier($sidText)
    $rule = New-Object System.Security.AccessControl.FileSystemAccessRule(
      $sid,
      [System.Security.AccessControl.FileSystemRights]::FullControl,
      $inheritance,
      $propagation,
      $allow
    )
    $security.AddAccessRule($rule)
  }
  Set-Acl -LiteralPath $Path -AclObject $security -ErrorAction Stop
}

function New-InstallerPolicyFile {
  param([hashtable]$Object, [string]$Path)

  $json = ConvertTo-Json -InputObject $Object -Depth 8
  $directory = Split-Path -Parent $Path
  if (-not (Test-Path -LiteralPath $directory)) {
    New-Item -ItemType Directory -Path $directory -Force | Out-Null
  }
  $temporary = $Path + '.new'
  [System.IO.File]::WriteAllText($temporary, $json, $script:BrokerUtf8)
  # Validate before replacing the live policy: a broken policy must never stop
  # a running broker from starting on the next boot.
  $parsed = Read-BrokerPolicy -Path $temporary
  if ($parsed.SchemaVersion -ne $script:BrokerSchemaVersion) {
    throw 'internal error: generated policy failed validation'
  }
  Move-Item -LiteralPath $temporary -Destination $Path -Force
}

function Register-InstallerScheduledTask {
  param([string]$Name, [string]$BrokerScript, [string]$PolicyPath)

  if (-not (Get-Command Register-ScheduledTask -ErrorAction SilentlyContinue)) {
    throw 'the ScheduledTasks PowerShell module is not available; register the task with schtasks.exe instead (see docs\ELEVATED-BROKER.md)'
  }
  $arguments = '-NoProfile -NonInteractive -ExecutionPolicy Bypass -WindowStyle Hidden -File "' + $BrokerScript + '" -PolicyPath "' + $PolicyPath + '"'
  $action = New-ScheduledTaskAction -Execute $script:InstallerPowerShell -Argument $arguments -WorkingDirectory (Split-Path -Parent $BrokerScript)
  $trigger = New-ScheduledTaskTrigger -AtStartup
  $principal = New-ScheduledTaskPrincipal -UserId 'NT AUTHORITY\SYSTEM' -LogonType ServiceAccount -RunLevel Highest
  $settings = New-ScheduledTaskSettingsSet -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries -ExecutionTimeLimit ([TimeSpan]::Zero) -RestartCount 3 -RestartInterval (New-TimeSpan -Minutes 1) -MultipleInstances IgnoreNew -StartWhenAvailable
  Register-ScheduledTask -TaskName $Name -Action $action -Trigger $trigger -Principal $principal -Settings $settings -Description 'Linhome elevated broker: narrow fixed-operation SYSTEM helper on the LinhomeElevated named pipe.' -Force | Out-Null
}

function Resolve-InstallerCallerSids {
  param([string[]]$Users)

  $resolved = @()
  $inputUsers = @($Users | Where-Object { -not [string]::IsNullOrWhiteSpace($_) })
  if ($inputUsers.Count -eq 0) {
    $resolved += (Get-BrokerCurrentUserSid)
  } else {
    foreach ($user in $inputUsers) {
      $sid = Resolve-BrokerSidFromIdentity $user
      if ($null -eq $sid) {
        throw ('usage: cannot resolve account or SID ' + $user)
      }
      if ($script:BrokerRiskySids -contains $sid) {
        throw ('usage: refusing broad group caller ' + $user + ' (' + $sid + '); name the normal user account')
      }
      if ($resolved -notcontains $sid) { $resolved += $sid }
    }
  }
  if ($resolved.Count -eq 0) { throw 'usage: no allowed caller SID could be resolved' }
  return @($resolved)
}

function Stop-InstallerBrokerProcesses {
  param([string]$Directory)

  $stopped = 0
  $pattern = [System.IO.Path]::GetFullPath($Directory)
  foreach ($process in @(Get-CimInstance -ClassName Win32_Process -Filter "Name='powershell.exe'" -ErrorAction SilentlyContinue)) {
    $commandLine = [string]$process.CommandLine
    if ($commandLine.IndexOf($pattern, [System.StringComparison]::OrdinalIgnoreCase) -ge 0 -and $commandLine.IndexOf('Start-Broker.ps1', [System.StringComparison]::OrdinalIgnoreCase) -ge 0) {
      Stop-Process -Id ([int]$process.ProcessId) -Force -ErrorAction SilentlyContinue
      $stopped++
    }
  }
  return $stopped
}

# --- plan -------------------------------------------------------------------

$sources = @(
  (Join-Path $script:InstallerSourceDirectory 'Start-Broker.ps1'),
  (Join-Path $script:InstallerSourceDirectory 'BrokerCommon.ps1')
)
$missingSources = @($sources | Where-Object { -not (Test-Path -LiteralPath $_ -PathType Leaf) })
$isElevated = Test-BrokerIsAdministrator

try {
  if ($ProgramDataRoot -notmatch '^[A-Za-z]:\\') {
    throw ('usage: ProgramDataRoot must be an absolute local path: ' + $ProgramDataRoot)
  }
  if ($TaskName -notmatch '^[A-Za-z0-9][A-Za-z0-9 _.-]{0,63}$') {
    throw ('usage: TaskName must be a plain task name: ' + $TaskName)
  }
  if ($PipeName -notmatch '^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$') {
    throw ('usage: PipeName must be a plain pipe name: ' + $PipeName)
  }
  if ($missingSources.Count -gt 0) {
    throw ('installer sources are missing: ' + ($missingSources -join ', '))
  }

  if ($Uninstall.IsPresent) {
    Write-Host 'Linhome elevated broker - uninstall plan'
    Write-Host ('  task:        ' + $TaskName)
    Write-Host ('  layout:      ' + $ProgramDataRoot)
    Write-Host ('  policy:      ' + $script:InstallerPolicyPath + ' (removed)')
    if ($PurgeAudit.IsPresent) {
      Write-Host ('  audit:       ' + $script:InstallerAuditPath + ' (purged)')
    } else {
      Write-Host ('  audit:       ' + $script:InstallerAuditPath + ' (preserved)')
    }
    Write-InstallerStep 'plan' 'stop the scheduled task and any running broker process'
    Write-InstallerStep 'plan' ('unregister scheduled task ' + $TaskName)
    Write-InstallerStep 'plan' ('remove installed scripts and policy from ' + $ProgramDataRoot)
    if ($PurgeAudit.IsPresent) { Write-InstallerStep 'plan' 'delete the audit log' }
    if ($script:InstallerDryRun) {
      Write-InstallerStep 'dry-run' 'no changes were made'
      exit $script:BrokerExitOk
    }
    if (-not $isElevated) {
      Write-InstallerStep 'refuse' 'uninstall requires an elevated administrator; no changes were made'
      Write-Host '  Run: Start-Process powershell -Verb RunAs -ArgumentList ''-NoProfile -ExecutionPolicy Bypass -File ''' + $PSCommandPath + ''' -Uninstall'''
      exit $script:BrokerExitRefused
    }

    $task = Get-ScheduledTask -TaskName $TaskName -ErrorAction SilentlyContinue
    if ($null -ne $task) {
      Write-InstallerStep 'do' ('stopping task ' + $TaskName)
      try { Stop-ScheduledTask -TaskName $TaskName -ErrorAction Stop } catch { }
      Start-Sleep -Seconds 1
      Write-InstallerStep 'do' ('unregistering task ' + $TaskName)
      Unregister-ScheduledTask -TaskName $TaskName -Confirm:$false -ErrorAction Stop
    } else {
      Write-InstallerStep 'skip' ('scheduled task ' + $TaskName + ' is not registered')
    }
    $stopped = Stop-InstallerBrokerProcesses -Directory $ProgramDataRoot
    Write-InstallerStep 'do' ('stopped running broker processes: ' + $stopped)

    foreach ($file in @($script:InstallerBrokerScript, $script:InstallerCommonScript, $script:InstallerPolicyPath)) {
      if (Test-Path -LiteralPath $file) {
        Remove-Item -LiteralPath $file -Force -ErrorAction Stop
        Write-InstallerStep 'do' ('removed ' + $file)
      } else {
        Write-InstallerStep 'skip' ('not present ' + $file)
      }
    }
    if ($PurgeAudit.IsPresent -and (Test-Path -LiteralPath $script:InstallerAuditPath)) {
      Remove-Item -LiteralPath $script:InstallerAuditPath -Force -ErrorAction Stop
      Write-InstallerStep 'do' ('deleted audit log ' + $script:InstallerAuditPath)
    } elseif (Test-Path -LiteralPath $script:InstallerAuditPath) {
      Write-InstallerStep 'keep' ('audit log preserved at ' + $script:InstallerAuditPath)
    }
    if (Test-Path -LiteralPath $ProgramDataRoot) {
      $remaining = @(Get-ChildItem -LiteralPath $ProgramDataRoot -Force -ErrorAction SilentlyContinue)
      if ($remaining.Count -eq 0) {
        Remove-Item -LiteralPath $ProgramDataRoot -Force -ErrorAction Stop
        Write-InstallerStep 'do' ('removed empty directory ' + $ProgramDataRoot)
      } else {
        Write-InstallerStep 'keep' ('directory kept because it still contains files: ' + $ProgramDataRoot)
      }
    }
    Write-InstallerStep 'done' 'uninstall complete'
    exit $script:BrokerExitOk
  }

  $callerSids = Resolve-InstallerCallerSids -Users $AllowedUser
  $existingPolicy = $null
  if (Test-Path -LiteralPath $script:InstallerPolicyPath) {
    try {
      $existingPolicy = Read-BrokerPolicy -Path $script:InstallerPolicyPath
    } catch {
      Write-InstallerStep 'warn' ('existing policy is invalid: ' + $_.Exception.Message)
      $existingPolicy = $null
    }
  }
  $policyNeedsWrite = ($null -eq $existingPolicy) -or $ResetPolicy.IsPresent
  $plannedPolicy = $null
  if ($policyNeedsWrite) {
    $plannedPolicy = New-InstallerPolicyObject -Callers $callerSids -Services $AllowedService -FormatLetters $FormatLetter -FileSystems $AllowedFileSystem -Exe $VeraCryptExe -Slots $VeraCryptSlot -Name $PipeName
  }

  Write-Host 'Linhome elevated broker - install plan'
  Write-Host ('  task:        ' + $TaskName + ' (SYSTEM, at startup, run level highest)')
  Write-Host ('  layout:      ' + $ProgramDataRoot)
  Write-Host ('  broker:      ' + $script:InstallerBrokerScript)
  Write-Host ('  policy:      ' + $script:InstallerPolicyPath)
  Write-Host ('  audit:       ' + $script:InstallerAuditPath)
  Write-Host ('  pipe:        \\.\pipe\' + $PipeName)
  Write-Host ('  callers:     ' + ($callerSids -join ', '))
  if ($null -ne $existingPolicy -and -not $ResetPolicy.IsPresent) {
    Write-Host '  policy:      existing valid policy will be preserved'
  } else {
    Write-Host '  policy:      will be written from installer parameters'
    Write-Host ('POLICY_JSON ' + (ConvertTo-BrokerJsonLine $plannedPolicy))
  }
  if (Test-Path -LiteralPath $ProgramDataRoot) {
    Write-Host '  layout:      exists; ACLs will be re-applied and the task re-registered (idempotent)'
  }
  Write-InstallerStep 'plan' 'require an elevated administrator'
  Write-InstallerStep 'plan' ('create ' + $ProgramDataRoot + ' with an administrator-only ACL (SYSTEM/Administrators full control, no inherited grants)')
  Write-InstallerStep 'plan' 'copy the broker code into the protected directory'
  Write-InstallerStep 'plan' ('write policy.json with allowedCallers = ' + ($callerSids -join ', '))
  Write-InstallerStep 'plan' ('register scheduled task ' + $TaskName + ' to run as NT AUTHORITY\SYSTEM at startup')
  Write-InstallerStep 'plan' 'start the task and verify the pipe is listening'

  if ($script:InstallerDryRun) {
    Write-InstallerStep 'dry-run' 'all checks passed; no changes were made'
    exit $script:BrokerExitOk
  }
  if (-not $isElevated) {
    Write-InstallerStep 'refuse' 'install requires an elevated administrator; no changes were made'
    Write-Host '  Run this in an elevated PowerShell:'
    Write-Host ('    Start-Process powershell -Verb RunAs -ArgumentList ''-NoProfile -ExecutionPolicy Bypass -File "' + $PSCommandPath + '"''')
    exit $script:BrokerExitRefused
  }

  # Real install from here on.
  if (-not (Test-Path -LiteralPath $ProgramDataRoot)) {
    New-Item -ItemType Directory -Path $ProgramDataRoot -Force | Out-Null
    Write-InstallerStep 'do' ('created ' + $ProgramDataRoot)
  } else {
    Write-InstallerStep 'do' ('directory already exists: ' + $ProgramDataRoot)
  }
  Set-InstallerProtectedDirectoryAcl -Path $ProgramDataRoot
  Write-InstallerStep 'do' ('applied administrator-only ACL to ' + $ProgramDataRoot)

  if (-not (Test-Path -LiteralPath $script:InstallerAuditPath)) {
    New-Item -ItemType File -Path $script:InstallerAuditPath -Force | Out-Null
    Set-InstallerProtectedDirectoryAcl -Path $ProgramDataRoot
    Write-InstallerStep 'do' ('created audit log ' + $script:InstallerAuditPath)
  } else {
    Write-InstallerStep 'keep' ('existing audit log ' + $script:InstallerAuditPath)
  }

  foreach ($source in $sources) {
    $target = Join-Path $ProgramDataRoot (Split-Path -Leaf $source)
    Copy-Item -LiteralPath $source -Destination $target -Force -ErrorAction Stop
    Set-InstallerProtectedDirectoryAcl -Path $ProgramDataRoot
    Write-InstallerStep 'do' ('installed ' + $target)
  }

  if (-not $policyNeedsWrite) {
    Write-InstallerStep 'keep' ('existing policy preserved: ' + $script:InstallerPolicyPath)
  } elseif (Test-Path -LiteralPath $script:InstallerPolicyPath) {
    $backup = $script:InstallerPolicyPath + '.bak-' + (Get-Date).ToString('yyyyMMddHHmmss')
    Copy-Item -LiteralPath $script:InstallerPolicyPath -Destination $backup -Force
    Write-InstallerStep 'do' ('backed up existing policy to ' + $backup)
  }
  if ($policyNeedsWrite) {
    New-InstallerPolicyFile -Object $plannedPolicy -Path $script:InstallerPolicyPath
    Set-InstallerProtectedDirectoryAcl -Path $ProgramDataRoot
    Write-InstallerStep 'do' ('wrote ' + $script:InstallerPolicyPath)
  }

  foreach ($target in @($script:InstallerPolicyPath, $script:InstallerBrokerScript, $script:InstallerCommonScript, $script:InstallerAuditPath, $ProgramDataRoot)) {
    $check = Test-BrokerSecuredPath -Path $target
    if (-not $check.Ok) {
      throw ('post-install ACL verification failed for ' + $target + ': ' + $check.Reason)
    }
  }
  Write-InstallerStep 'do' 'verified that the layout is administrator-only'

  $existingTask = Get-ScheduledTask -TaskName $TaskName -ErrorAction SilentlyContinue
  if ($null -ne $existingTask) {
    Write-InstallerStep 'do' ('re-registering existing scheduled task ' + $TaskName)
  } else {
    Write-InstallerStep 'do' ('registering scheduled task ' + $TaskName)
  }
  Register-InstallerScheduledTask -Name $TaskName -BrokerScript $script:InstallerBrokerScript -PolicyPath $script:InstallerPolicyPath
  Write-InstallerStep 'do' ('registered ' + $TaskName + ' (SYSTEM, at startup)')

  try { Stop-ScheduledTask -TaskName $TaskName -ErrorAction SilentlyContinue } catch { }
  Start-Sleep -Milliseconds 500
  Start-ScheduledTask -TaskName $TaskName -ErrorAction Stop
  Write-InstallerStep 'do' ('started ' + $TaskName)

  $listening = $false
  $deadline = (Get-Date).AddSeconds(20)
  while ((Get-Date) -lt $deadline) {
    if (Test-InstallerPipeListening -Name $PipeName) { $listening = $true; break }
    Start-Sleep -Milliseconds 500
  }
  if ($listening) {
    Write-InstallerStep 'do' ('broker is listening on \\.\pipe\' + $PipeName)
  } else {
    Write-InstallerStep 'warn' 'task started but the pipe was not observed yet; check Task Scheduler and the audit log'
  }
  $taskInfo = Get-ScheduledTaskInfo -TaskName $TaskName -ErrorAction SilentlyContinue
  if ($null -ne $taskInfo) {
    Write-Host ('  task state:  ' + (Get-ScheduledTask -TaskName $TaskName).State + '; last result: ' + $taskInfo.LastTaskResult)
  }
  Write-Host ''
  Write-Host 'Next steps:'
  Write-Host '  1. Review the policy (allowed services, volumes, VeraCrypt slots):'
  Write-Host ('     notepad.exe "' + $script:InstallerPolicyPath + '"')
  Write-Host '  2. Use the client from the normal user session:'
  Write-Host ('     powershell.exe -NoProfile -ExecutionPolicy Bypass -File "' + (Join-Path $script:InstallerSourceDirectory 'Invoke-Elevated.ps1') + '" -Operation ReadAudit')
  Write-Host '  3. Read docs\ELEVATED-BROKER.md for the threat model and residual risks.'
  Write-InstallerStep 'done' 'install complete'
  $script:InstallerExitCode = $script:BrokerExitOk
} catch {
  Write-Host ('INSTALLER ERROR: ' + $_.Exception.Message) -ForegroundColor Red
  $script:InstallerExitCode = $script:BrokerExitRuntime
}

exit $script:InstallerExitCode
