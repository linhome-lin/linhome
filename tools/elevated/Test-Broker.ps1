# Self-contained unprivileged test suite for the Linhome elevated broker.
#
# Runs on Windows PowerShell 5.1 with no administrator rights. It creates only
# unique directories under the OS temp directory and never touches
# C:\ProgramData\Linhome or the live %USERPROFILE%\.dsh profile.
#
# Coverage:
#   * policy reader: accepted shape, every rejection class, and the ACL
#     self-check that refuses a user-writable policy;
#   * job validation against the allowlist: every operation's happy path and
#     denial path, unknown/case-variant/injection operation names, wildcards,
#     system and non-fixed volumes, confirm tokens, unknown argument keys,
#     malformed JSON, oversized jobs, caller SID/PID mismatch, duplicate JSON
#     keys, and client-local shape validation;
#   * audit writer: append, JSON line shape, tail read, and password redaction;
#   * a real named-pipe broker host started as the current user in
#     -DevelopmentMode: protocol responses, malformed/oversized/timeout
#     handling, audit growth, non-SYSTEM pipe owner refusal by the client, and
#     the client's success/rejection/dry-run/broker-absent exit codes. The
#     allowlisted e2e policy uses only nonexistent volume letters, so no
#     destructive implementation can run;
#   * the installer's unprivileged behavior: dry-run plan + generated policy,
#     refusal without elevation before any change, uninstall dry-run;
#   * static checks: PowerShell 5.1 parse, ASCII sources, fixed operation list,
#     and no dynamic execution primitives in the privileged code.
#
# Not runnable here without administrator rights (reported as SKIP):
#   * installing the SYSTEM scheduled task, applying the protected ACL, and
#     running the broker as SYSTEM;
#   * a real cross-user denial of the pipe DACL (needs a second user token);
#   * actual FormatVolume/RestartService/SetPowerSetting/VeraCrypt execution.
#
# Exit codes: 0 all checks passed, 1 at least one check failed.

[CmdletBinding()]
param(
  # Parent directory for the throwaway test tree. Defaults to the OS temp dir.
  [string]$TestRoot,

  # Keep the throwaway test tree for inspection instead of removing it.
  [switch]$KeepTemps,

  # Skip the named-pipe host cases (offline validation still runs).
  [switch]$SkipPipeTests
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'

$script:ElevatedDirectory = $PSScriptRoot
$script:RepoRoot = Split-Path -Parent (Split-Path -Parent $PSScriptRoot)
$script:PowerShellExe = Join-Path $env:SystemRoot 'System32\WindowsPowerShell\v1.0\powershell.exe'
$script:CommonPath = Join-Path $PSScriptRoot 'BrokerCommon.ps1'
$script:StartBrokerPath = Join-Path $PSScriptRoot 'Start-Broker.ps1'
$script:ClientPath = Join-Path $PSScriptRoot 'Invoke-Elevated.ps1'
$script:InstallerPath = Join-Path $PSScriptRoot 'Install-Broker.ps1'
$script:Utf8 = New-Object System.Text.UTF8Encoding($false)

. $script:CommonPath

$script:Checks = 0
$script:Failures = 0
$script:Skips = 0
$script:TrackedProcesses = New-Object 'System.Collections.Generic.List[System.Diagnostics.Process]'
$script:TestUserSid = Get-BrokerCurrentUserSid
$script:TestUserName = Get-BrokerCurrentUserName
$script:IsElevated = Test-BrokerIsAdministrator
$script:IsSystem = Test-BrokerIsSystemUser

$baseTemp = [System.IO.Path]::GetFullPath([System.IO.Path]::GetTempPath())
if ([string]::IsNullOrWhiteSpace($TestRoot)) {
  $script:TempRoot = Join-Path $baseTemp ('linhome-elevated-tests-' + [guid]::NewGuid().ToString('N'))
} else {
  $script:TempRoot = [System.IO.Path]::GetFullPath($TestRoot)
}
New-Item -ItemType Directory -Path $script:TempRoot -Force | Out-Null
$script:BootTimeUtc = [DateTime]::UtcNow

# --- harness -----------------------------------------------------------------

function Add-Check {
  param([bool]$Passed, [string]$Name, [string]$Detail = '')
  $script:Checks++
  if ($Passed) {
    Write-Host ('  PASS  ' + $Name)
  } else {
    $script:Failures++
    Write-Host ('  FAIL  ' + $Name) -ForegroundColor Red
    if ($Detail -ne '') { Write-Host ('        ' + $Detail) -ForegroundColor DarkYellow }
  }
}

function Add-Skip {
  param([string]$Name, [string]$Reason)
  $script:Skips++
  Write-Host ('  SKIP  ' + $Name + ' (' + $Reason + ')') -ForegroundColor DarkYellow
}

function Assert-Equal {
  param($Expected, $Actual, [string]$Name)
  $passed = ([string]$Expected -eq [string]$Actual)
  Add-Check -Passed $passed -Name $Name -Detail ('expected=' + [string]$Expected + ' actual=' + [string]$Actual)
}

function Assert-True {
  param([bool]$Condition, [string]$Name, [string]$Detail = '')
  Add-Check -Passed $Condition -Name $Name -Detail $Detail
}

function Assert-Match {
  param([string]$Pattern, [string]$Text, [string]$Name)
  $passed = ($Text -match $Pattern)
  Add-Check -Passed $passed -Name $Name -Detail ('pattern=' + $Pattern + ' text=' + $Text)
}

function Write-TestSection {
  param([string]$Title)
  Write-Host ''
  Write-Host ('=== ' + $Title + ' ===')
}

function Stop-TestProcess {
  param([System.Diagnostics.Process]$Process)
  if ($null -eq $Process) { return }
  try {
    if (-not $Process.HasExited) {
      Stop-Process -Id $Process.Id -Force -ErrorAction SilentlyContinue
      [void]$Process.WaitForExit(5000)
    }
  } catch { }
}

function Stop-AllTrackedProcesses {
  foreach ($process in $script:TrackedProcesses) { Stop-TestProcess -Process $process }
}

# --- fixtures ---------------------------------------------------------------

function New-TestPolicyFile {
  param(
    [Parameter(Mandatory = $true)][string]$Path,
    [Parameter(Mandatory = $true)][string]$PipeName,
    [Parameter(Mandatory = $true)][string]$AuditPath,
    [bool]$EnforceAcl = $false,
    [string[]]$FormatLetters = @('Q', 'R'),
    [string[]]$AllowedSettings = @('lid-ac'),
    [string[]]$Services = @(),
    [int]$MaxJobBytes = 4096
  )
  $policy = [ordered]@{
    schemaVersion  = 1
    pipeName       = $PipeName
    auditPath      = $AuditPath
    allowedCallers = @($script:TestUserSid)
    limits         = [ordered]@{
      maxJobBytes        = $MaxJobBytes
      readTimeoutSeconds = 3
      maxAuditTail       = 50
    }
    enforceAcl     = $EnforceAcl
    formatVolume   = [ordered]@{
      allowedLetters     = @($FormatLetters)
      allowedFileSystems = @('NTFS', 'exFAT')
    }
    veraCrypt      = [ordered]@{
      exePath = ''
      slots   = [ordered]@{}
    }
    power          = [ordered]@{
      allowedSettings = @($AllowedSettings)
      sleepMinutesMin = 1
      sleepMinutesMax = 120
      lidActions      = @('sleep', 'do-nothing')
    }
    services       = [ordered]@{
      allowedNames = @($Services)
    }
  }
  [System.IO.File]::WriteAllText($Path, (ConvertTo-BrokerJsonLine $policy), $script:Utf8)
}

function New-TestJobObject {
  param(
    [Parameter(Mandatory = $true)][string]$Operation,
    $Arguments,
    [string]$Sid,
    [int]$JobPid,
    [int]$Protocol = $script:BrokerProtocolVersion
  )
  if ([string]::IsNullOrEmpty($Sid)) { $Sid = $script:TestUserSid }
  if ($JobPid -le 0) { $JobPid = $PID }
  if ($null -eq $Arguments) { $Arguments = [ordered]@{} }
  $job = [ordered]@{
    protocol  = $Protocol
    id        = [guid]::NewGuid().ToString()
    operation = $Operation
    arguments = $Arguments
    client    = [ordered]@{
      sid            = $Sid
      pid            = $JobPid
      user           = [Environment]::UserName
      machine        = [Environment]::MachineName
      requestedAtUtc = [DateTime]::UtcNow.ToString('o')
    }
  }
  $parsed = ConvertFrom-BrokerJobJson -Line (ConvertTo-BrokerJsonLine $job) -MaxBytes 1048576
  if (-not $parsed.Ok) { throw ('test fixture job is not valid JSON: ' + $parsed.Error) }
  return $parsed.Job
}

function New-TestJobLine {
  param(
    [Parameter(Mandatory = $true)][string]$Operation,
    $Arguments,
    [string]$Sid,
    [int]$JobPid
  )
  $job = New-TestJobObject -Operation $Operation -Arguments $Arguments -Sid $Sid -JobPid $JobPid
  return (ConvertTo-BrokerJsonLine $job)
}

function New-TestMockVolumeResolver {
  param([hashtable]$Volumes = @{})
  return {
    param([string]$DriveLetter)
    $letter = $DriveLetter.ToUpperInvariant()
    if ($Volumes.ContainsKey($letter)) { return $Volumes[$letter] }
    return [pscustomobject]@{ Letter = $letter; Exists = $false; DriveType = 0; VolumeName = ''; Size = 0; IsSystemVolume = $false; Reason = 'mock: no volume' }
  }
}

function New-MockVolume {
  param([string]$Letter, [int]$DriveType = 2, [bool]$IsSystem = $false, [bool]$Exists = $true)
  return [pscustomobject]@{
    Letter         = $Letter.ToUpperInvariant()
    Exists         = $Exists
    DriveType      = $DriveType
    VolumeName     = 'MOCK'
    Size           = [int64]1024
    IsSystemVolume = $IsSystem
    Reason         = ''
  }
}

$script:ValidationPolicy = $null
$script:ValidationResolver = $null

function Test-Case {
  param([string]$Name, $Job, [bool]$ExpectAllowed, [string]$ExpectCode)
  $result = Test-BrokerJob -Job $Job -Policy $script:ValidationPolicy -CallerSid $script:TestUserSid -CallerPid $PID -VolumeResolver $script:ValidationResolver
  $passed = ($result.Allowed -eq $ExpectAllowed)
  if ($passed -and $ExpectCode -ne '') { $passed = ($result.Code -eq $ExpectCode) }
  Add-Check -Passed $passed -Name ('T2 ' + $Name) -Detail ('allowed=' + $result.Allowed + ' code=' + $result.Code + ' error=' + $result.Error)
}

function Invoke-TestPowerShellFile {
  param(
    [Parameter(Mandatory = $true)][string[]]$Arguments,
    [int]$TimeoutSeconds = 120
  )
  $startInfo = New-Object System.Diagnostics.ProcessStartInfo
  $startInfo.FileName = $script:PowerShellExe
  $fullArguments = @('-NoProfile', '-NonInteractive', '-ExecutionPolicy', 'Bypass') + $Arguments
  $startInfo.Arguments = (($fullArguments | ForEach-Object { ConvertTo-BrokerWindowsArgument ([string]$_) }) -join ' ')
  $startInfo.UseShellExecute = $false
  $startInfo.CreateNoWindow = $true
  $startInfo.WindowStyle = [System.Diagnostics.ProcessWindowStyle]::Hidden
  $startInfo.RedirectStandardOutput = $true
  $startInfo.RedirectStandardError = $true
  $process = New-Object System.Diagnostics.Process
  $process.StartInfo = $startInfo
  [void]$process.Start()
  $stdoutTask = $process.StandardOutput.ReadToEndAsync()
  $stderrTask = $process.StandardError.ReadToEndAsync()
  $finished = $process.WaitForExit($TimeoutSeconds * 1000)
  if (-not $finished) {
    try { $process.Kill() } catch { }
    $process.Dispose()
    return [pscustomobject]@{ ExitCode = -1; StdOut = ''; StdErr = 'test harness timeout'; TimedOut = $true }
  }
  [void]$process.WaitForExit()
  $exitCode = $process.ExitCode
  $stdout = $stdoutTask.Result
  $stderr = $stderrTask.Result
  $process.Dispose()
  return [pscustomobject]@{
    ExitCode = $exitCode
    StdOut   = $stdout
    StdErr   = $stderr
    TimedOut = $false
  }
}

function Invoke-TestPowerShellCommand {
  param(
    [Parameter(Mandatory = $true)][string]$Command,
    [int]$TimeoutSeconds = 120
  )
  $encoded = [Convert]::ToBase64String([System.Text.Encoding]::Unicode.GetBytes($Command))
  return (Invoke-TestPowerShellFile -Arguments @('-EncodedCommand', $encoded) -TimeoutSeconds $TimeoutSeconds)
}

function Invoke-TestClient {
  param(
    [Parameter(Mandatory = $true)][string]$ClientArguments,
    [int]$TimeoutSeconds = 120
  )
  # A script invoked with the call operator sets $LASTEXITCODE but does not
  # terminate the host, so propagate its exit code explicitly.
  $command = '& ''' + $script:ClientPath + ''' ' + $ClientArguments + '; exit $LASTEXITCODE'
  return (Invoke-TestPowerShellCommand -Command $command -TimeoutSeconds $TimeoutSeconds)
}

# --- pipe helpers -----------------------------------------------------------

function Invoke-TestRawPipe {
  param(
    [Parameter(Mandatory = $true)][string]$PipeName,
    [string]$Line = '',
    [switch]$NoSend,
    [int]$TimeoutSeconds = 20
  )
  $client = New-Object System.IO.Pipes.NamedPipeClientStream('.', $PipeName, [System.IO.Pipes.PipeDirection]::InOut)
  $client.Connect(5000)
  $writer = New-Object System.IO.StreamWriter($client, $script:Utf8, 4096, $true)
  $writer.AutoFlush = $true
  $reader = New-Object System.IO.StreamReader($client, $script:Utf8, $false, 4096, $true)
  try {
    if (-not $NoSend.IsPresent) {
      $writer.WriteLine($Line)
      $writer.Flush()
    }
    $readTask = $reader.ReadLineAsync()
    if (-not $readTask.Wait($TimeoutSeconds * 1000)) { throw 'raw pipe read timed out' }
    return $readTask.Result
  } finally {
    try { $reader.Dispose() } catch { }
    try { $writer.Dispose() } catch { }
    try { $client.Dispose() } catch { }
  }
}

function ConvertFrom-TestResponse {
  param([string]$Raw)
  if ([string]::IsNullOrWhiteSpace($Raw)) { return $null }
  try { return (ConvertFrom-Json -InputObject $Raw -ErrorAction Stop) } catch { return $null }
}

function Start-TestBrokerHost {
  param(
    [Parameter(Mandatory = $true)][string]$PolicyPath,
    [Parameter(Mandatory = $true)][string]$ReadyFile,
    [switch]$DevelopmentMode,
    [int]$StartupTimeoutSeconds = 30
  )
  $stdout = Join-Path $script:TempRoot ('broker-stdout-' + [guid]::NewGuid().ToString('N') + '.txt')
  $stderr = Join-Path $script:TempRoot ('broker-stderr-' + [guid]::NewGuid().ToString('N') + '.txt')
  $arguments = @('-NoProfile', '-NonInteractive', '-ExecutionPolicy', 'Bypass', '-File', $script:StartBrokerPath, '-PolicyPath', $PolicyPath, '-ReadyFile', $ReadyFile)
  if ($DevelopmentMode.IsPresent) { $arguments += '-DevelopmentMode' }
  $process = Start-Process -FilePath $script:PowerShellExe -ArgumentList $arguments -PassThru -WindowStyle Hidden -RedirectStandardOutput $stdout -RedirectStandardError $stderr
  $script:TrackedProcesses.Add($process)
  $deadline = (Get-Date).AddSeconds($StartupTimeoutSeconds)
  while ((Get-Date) -lt $deadline) {
    if (Test-Path -LiteralPath $ReadyFile) { break }
    if ($process.HasExited) { break }
    Start-Sleep -Milliseconds 100
  }
  $ready = $null
  if (Test-Path -LiteralPath $ReadyFile) {
    try { $ready = ConvertFrom-Json -InputObject (Get-Content -LiteralPath $ReadyFile -Raw) -ErrorAction Stop } catch { $ready = $null }
  }
  return [pscustomobject]@{
    Process = $process
    Ready   = $ready
    StdOut  = $stdout
    StdErr  = $stderr
  }
}

function Stop-TestBrokerHost {
  param($HostInfo, [string]$PipeName)
  if ($null -eq $HostInfo) { return }
  Stop-TestProcess -Process $HostInfo.Process
  $deadline = (Get-Date).AddSeconds(10)
  while ((Get-Date) -lt $deadline) {
    if (-not (Test-Path -LiteralPath ('\\.\pipe\' + $PipeName))) { return }
    Start-Sleep -Milliseconds 200
  }
}

function Get-TestAuditLines {
  param([Parameter(Mandatory = $true)][string]$AuditPath)
  if (-not (Test-Path -LiteralPath $AuditPath)) { return @() }
  return @([System.IO.File]::ReadAllLines($AuditPath))
}

# --- T1: policy reader ------------------------------------------------------

function Invoke-TestPolicyReader {
  Write-TestSection 'T1 policy reader'
  $directory = Join-Path $script:TempRoot 'policy'
  New-Item -ItemType Directory -Path $directory -Force | Out-Null
  $validPath = Join-Path $directory 'policy.json'
  $auditPath = Join-Path $directory 'audit.jsonl'
  New-TestPolicyFile -Path $validPath -PipeName 'LinhomeElevatedTest' -AuditPath $auditPath
  $policy = Read-BrokerPolicy -Path $validPath
  Assert-Equal 1 $policy.SchemaVersion 'T1 valid policy loads with schemaVersion 1'
  Assert-Equal 'LinhomeElevatedTest' $policy.PipeName 'T1 valid policy pipe name is preserved'
  Assert-Equal $script:TestUserSid ($policy.AllowedCallers -join ',') 'T1 valid policy single allowedCaller survives the PowerShell 5.1 array quirk'
  Assert-Equal 'Q,R' ($policy.FormatAllowedLetters -join ',') 'T1 format letters are canonicalized'
  Assert-Equal 'NTFS,exFAT' ($policy.FormatAllowedFileSystems -join ',') 'T1 file systems are canonicalized'
  Assert-Equal 4096 $policy.Limits.MaxJobBytes 'T1 limits are read'
  Assert-Equal $false $policy.EnforceAcl 'T1 enforceAcl=false is read for the unprivileged fixture'
  Assert-True ($policy.Path -eq [System.IO.Path]::GetFullPath($validPath)) 'T1 policy path is absolute'

  $badPolicies = @(
    @{ Name = 'schemaVersion 2'; Json = '{"schemaVersion":2,"pipeName":"p","auditPath":"C:\\x\\a.log","allowedCallers":["S-1-5-18"]}' },
    @{ Name = 'missing allowedCallers'; Json = '{"schemaVersion":1,"pipeName":"p","auditPath":"C:\\x\\a.log"}' },
    @{ Name = 'empty allowedCallers'; Json = '{"schemaVersion":1,"pipeName":"p","auditPath":"C:\\x\\a.log","allowedCallers":[]}' },
    @{ Name = 'scalar allowedCallers'; Json = '{"schemaVersion":1,"pipeName":"p","auditPath":"C:\\x\\a.log","allowedCallers":"S-1-5-18"}' },
    @{ Name = 'broad group caller'; Json = '{"schemaVersion":1,"pipeName":"p","auditPath":"C:\\x\\a.log","allowedCallers":["S-1-1-0"]}' },
    @{ Name = 'relative auditPath'; Json = '{"schemaVersion":1,"pipeName":"p","auditPath":"relative.log","allowedCallers":["S-1-5-18"]}' },
    @{ Name = 'UNC auditPath'; Json = '{"schemaVersion":1,"pipeName":"p","auditPath":"\\\\server\\share\\a.log","allowedCallers":["S-1-5-18"]}' },
    @{ Name = 'pipeName with separator'; Json = '{"schemaVersion":1,"pipeName":"a\\b","auditPath":"C:\\x\\a.log","allowedCallers":["S-1-5-18"]}' },
    @{ Name = 'unknown top-level field'; Json = '{"schemaVersion":1,"pipeName":"p","auditPath":"C:\\x\\a.log","allowedCallers":["S-1-5-18"],"backdoor":"yes"}' },
    @{ Name = 'non-boolean enforceAcl'; Json = '{"schemaVersion":1,"pipeName":"p","auditPath":"C:\\x\\a.log","allowedCallers":["S-1-5-18"],"enforceAcl":"yes"}' },
    @{ Name = 'bad format letter'; Json = '{"schemaVersion":1,"pipeName":"p","auditPath":"C:\\x\\a.log","allowedCallers":["S-1-5-18"],"formatVolume":{"allowedLetters":["E!"]}}' },
    @{ Name = 'relative VeraCrypt container'; Json = '{"schemaVersion":1,"pipeName":"p","auditPath":"C:\\x\\a.log","allowedCallers":["S-1-5-18"],"veraCrypt":{"exePath":"C:\\vc\\VeraCrypt.exe","slots":{"v":{"container":"rel.hc","letter":"V"}}}}' },
    @{ Name = 'bad VeraCrypt letter'; Json = '{"schemaVersion":1,"pipeName":"p","auditPath":"C:\\x\\a.log","allowedCallers":["S-1-5-18"],"veraCrypt":{"exePath":"C:\\vc\\VeraCrypt.exe","slots":{"v":{"container":"C:\\x\\v.hc","letter":"VV"}}}}' },
    @{ Name = 'bad power lid action'; Json = '{"schemaVersion":1,"pipeName":"p","auditPath":"C:\\x\\a.log","allowedCallers":["S-1-5-18"],"power":{"allowedSettings":["lid-ac"],"lidActions":["explode"]}}' },
    @{ Name = 'wildcard service name'; Json = '{"schemaVersion":1,"pipeName":"p","auditPath":"C:\\x\\a.log","allowedCallers":["S-1-5-18"],"services":{"allowedNames":["*"]}}' },
    @{ Name = 'limits below floor'; Json = '{"schemaVersion":1,"pipeName":"p","auditPath":"C:\\x\\a.log","allowedCallers":["S-1-5-18"],"limits":{"maxJobBytes":100}}' },
    @{ Name = 'not an object'; Json = '[1,2,3]' },
    @{ Name = 'invalid JSON'; Json = '{not json' }
  )
  foreach ($case in $badPolicies) {
    $path = Join-Path $directory ('bad-' + [guid]::NewGuid().ToString('N') + '.json')
    [System.IO.File]::WriteAllText($path, $case.Json, $script:Utf8)
    $threw = $false
    $message = ''
    try { $null = Read-BrokerPolicy -Path $path } catch { $threw = $true; $message = $_.Exception.Message }
    Add-Check -Passed $threw -Name ('T1 rejects policy: ' + $case.Name) -Detail ('no throw for ' + $case.Json + ' (' + $message + ')')
  }

  $missing = Join-Path $directory 'does-not-exist.json'
  $missingThrew = $false
  try { $null = Read-BrokerPolicy -Path $missing } catch { $missingThrew = $true }
  Assert-True $missingThrew 'T1 rejects a missing policy file'

  # Give Everyone write access explicitly so the refusal does not depend on
  # whether the test account is a local administrator (this machine's owner may
  # legitimately be an administrator).
  $fileAcl = Get-Acl -LiteralPath $validPath
  $everyoneSid = New-Object System.Security.Principal.SecurityIdentifier($script:BrokerRiskySids[0])
  $everyoneRule = New-Object System.Security.AccessControl.FileSystemAccessRule(
    $everyoneSid,
    [System.Security.AccessControl.FileSystemRights]::Modify,
    [System.Security.AccessControl.AccessControlType]::Allow
  )
  $fileAcl.AddAccessRule($everyoneRule)
  Set-Acl -LiteralPath $validPath -AclObject $fileAcl
  $aclCheck = Test-BrokerSecuredPath -Path $validPath
  Assert-True (-not $aclCheck.Ok) 'T1 ACL self-check refuses a user-writable policy file' ($aclCheck.Reason)
  Assert-True ($aclCheck.Reason -ne '') 'T1 ACL refusal names a reason'

  $missingAcl = Test-BrokerSecuredPath -Path $missing
  Assert-True (-not $missingAcl.Ok) 'T1 ACL self-check refuses a missing path'
}

# --- T2: job validation -----------------------------------------------------

function Invoke-TestValidation {
  Write-TestSection 'T2 allowlist validation'
  $directory = Join-Path $script:TempRoot 'validation'
  New-Item -ItemType Directory -Path $directory -Force | Out-Null
  $policyPath = Join-Path $directory 'policy.json'
  $auditPath = Join-Path $directory 'audit.jsonl'
  New-TestPolicyFile -Path $policyPath -PipeName 'LinhomeElevatedTest' -AuditPath $auditPath -FormatLetters @('E', 'F', 'G', 'H') -AllowedSettings @('sleep-ac', 'lid-ac') -Services @('Spooler')
  $policy = Read-BrokerPolicy -Path $policyPath
  $volumes = @{
    'C' = (New-MockVolume -Letter 'C' -DriveType 3 -IsSystem $true)
    'E' = (New-MockVolume -Letter 'E' -DriveType 2)
    'F' = (New-MockVolume -Letter 'F' -DriveType 3)
    'G' = (New-MockVolume -Letter 'G' -DriveType 4)
    'H' = (New-MockVolume -Letter 'H' -Exists $false)
  }
  $resolver = New-TestMockVolumeResolver -Volumes $volumes
  $script:ValidationPolicy = $policy
  $script:ValidationResolver = $resolver

  Test-Case 'valid ReadAudit' (New-TestJobObject -Operation 'ReadAudit' -Arguments ([ordered]@{ tail = 5 })) $true 'ok'
  Test-Case 'valid ReadAudit without arguments' (New-TestJobObject -Operation 'ReadAudit') $true 'ok'
  Test-Case 'valid FormatVolume removable' (New-TestJobObject -Operation 'FormatVolume' -Arguments ([ordered]@{ letter = 'E'; fileSystem = 'exFAT'; confirm = 'FORMAT E:' })) $true 'ok'
  Test-Case 'valid FormatVolume fixed' (New-TestJobObject -Operation 'FormatVolume' -Arguments ([ordered]@{ letter = 'f'; fileSystem = 'ntfs'; confirm = 'FORMAT F:'; label = 'DATA' })) $true 'ok'
  Test-Case 'valid RestartService allowlisted' (New-TestJobObject -Operation 'RestartService' -Arguments ([ordered]@{ name = 'spooler' })) $true 'ok'
  Test-Case 'valid SetPowerSetting lid' (New-TestJobObject -Operation 'SetPowerSetting' -Arguments ([ordered]@{ setting = 'lid-ac'; value = 'do-nothing' })) $true 'ok'
  Test-Case 'valid SetPowerSetting sleep' (New-TestJobObject -Operation 'SetPowerSetting' -Arguments ([ordered]@{ setting = 'sleep-ac'; value = 30 })) $true 'ok'

  Test-Case 'unknown operation' (New-TestJobObject -Operation 'RunCommand' -Arguments ([ordered]@{ command = 'calc' })) $false 'denied-unknown-operation'
  Test-Case 'wildcard operation' (New-TestJobObject -Operation '*') $false 'denied-unknown-operation'
  Test-Case 'injection operation semicolon' (New-TestJobObject -Operation 'ReadAudit;Remove-Item') $false 'denied-unknown-operation'
  Test-Case 'injection operation pipeline' (New-TestJobObject -Operation 'ReadAudit|calc') $false 'denied-unknown-operation'
  Test-Case 'injection operation backtick' (New-TestJobObject -Operation 'ReadAudit`calc') $false 'denied-unknown-operation'
  Test-Case 'operation case variant' (New-TestJobObject -Operation 'readaudit') $false 'denied-unknown-operation'

  Test-Case 'system volume is denied' (New-TestJobObject -Operation 'FormatVolume' -Arguments ([ordered]@{ letter = 'C'; fileSystem = 'NTFS'; confirm = 'FORMAT C:' })) $false 'denied-volume-not-allowed'
  Test-Case 'volume outside policy is denied' (New-TestJobObject -Operation 'FormatVolume' -Arguments ([ordered]@{ letter = 'Q'; fileSystem = 'NTFS'; confirm = 'FORMAT Q:' })) $false 'denied-volume-not-allowed'
  Test-Case 'network drive is denied' (New-TestJobObject -Operation 'FormatVolume' -Arguments ([ordered]@{ letter = 'G'; fileSystem = 'NTFS'; confirm = 'FORMAT G:' })) $false 'denied-volume-not-allowed'
  Test-Case 'missing volume is denied' (New-TestJobObject -Operation 'FormatVolume' -Arguments ([ordered]@{ letter = 'H'; fileSystem = 'NTFS'; confirm = 'FORMAT H:' })) $false 'denied-volume-unavailable'
  # A policy misconfiguration that allowlists the system letter must still be
  # stopped by the volume probe.
  $misconfiguredPolicyPath = Join-Path $directory 'misconfigured-policy.json'
  New-TestPolicyFile -Path $misconfiguredPolicyPath -PipeName 'LinhomeElevatedTest' -AuditPath $auditPath -FormatLetters @('C') -AllowedSettings @('sleep-ac', 'lid-ac') -Services @('Spooler')
  $misconfiguredPolicy = Read-BrokerPolicy -Path $misconfiguredPolicyPath
  $systemVolumeResult = Test-BrokerJob -Job (New-TestJobObject -Operation 'FormatVolume' -Arguments ([ordered]@{ letter = 'C'; fileSystem = 'NTFS'; confirm = 'FORMAT C:' })) -Policy $misconfiguredPolicy -CallerSid $script:TestUserSid -CallerPid $PID -VolumeResolver $resolver
  Assert-True ((-not $systemVolumeResult.Allowed) -and $systemVolumeResult.Code -eq 'denied-system-volume') 'T2 misconfigured policy still cannot format the system volume' ('code=' + $systemVolumeResult.Code + ' error=' + $systemVolumeResult.Error)
  Test-Case 'wildcard letter is denied' (New-TestJobObject -Operation 'FormatVolume' -Arguments ([ordered]@{ letter = '*'; fileSystem = 'NTFS'; confirm = 'FORMAT *:' })) $false 'denied-invalid-arguments'
  Test-Case 'injection letter is denied' (New-TestJobObject -Operation 'FormatVolume' -Arguments ([ordered]@{ letter = 'E;calc'; fileSystem = 'NTFS'; confirm = 'FORMAT E;calc:' })) $false 'denied-invalid-arguments'
  Test-Case 'missing confirm token' (New-TestJobObject -Operation 'FormatVolume' -Arguments ([ordered]@{ letter = 'E'; fileSystem = 'NTFS' })) $false 'denied-confirm-required'
  Test-Case 'lowercase confirm token' (New-TestJobObject -Operation 'FormatVolume' -Arguments ([ordered]@{ letter = 'E'; fileSystem = 'NTFS'; confirm = 'format e:' })) $false 'denied-confirm-mismatch'
  Test-Case 'confirm token with injection' (New-TestJobObject -Operation 'FormatVolume' -Arguments ([ordered]@{ letter = 'E'; fileSystem = 'NTFS'; confirm = 'FORMAT E:; calc' })) $false 'denied-confirm-mismatch'
  Test-Case 'bad file system' (New-TestJobObject -Operation 'FormatVolume' -Arguments ([ordered]@{ letter = 'E'; fileSystem = 'reFS'; confirm = 'FORMAT E:' })) $false 'denied-invalid-arguments'
  Test-Case 'label injection' (New-TestJobObject -Operation 'FormatVolume' -Arguments ([ordered]@{ letter = 'E'; fileSystem = 'NTFS'; confirm = 'FORMAT E:'; label = 'x" & calc' })) $false 'denied-invalid-arguments'
  Test-Case 'unknown FormatVolume argument' (New-TestJobObject -Operation 'FormatVolume' -Arguments ([ordered]@{ letter = 'E'; fileSystem = 'NTFS'; confirm = 'FORMAT E:'; script = 'x' })) $false 'denied-invalid-arguments'

  Test-Case 'service not allowlisted' (New-TestJobObject -Operation 'RestartService' -Arguments ([ordered]@{ name = 'EventLog' })) $false 'denied-service-not-allowed'
  Test-Case 'service wildcard' (New-TestJobObject -Operation 'RestartService' -Arguments ([ordered]@{ name = '*' })) $false 'denied-invalid-arguments'
  Test-Case 'service injection' (New-TestJobObject -Operation 'RestartService' -Arguments ([ordered]@{ name = 'Spooler;Stop-Computer' })) $false 'denied-invalid-arguments'
  Test-Case 'service path' (New-TestJobObject -Operation 'RestartService' -Arguments ([ordered]@{ name = '..\\evil.exe' })) $false 'denied-invalid-arguments'
  Test-Case 'service unknown argument' (New-TestJobObject -Operation 'RestartService' -Arguments ([ordered]@{ name = 'Spooler'; arguments = 'x' })) $false 'denied-invalid-arguments'

  Test-Case 'power setting not allowlisted' (New-TestJobObject -Operation 'SetPowerSetting' -Arguments ([ordered]@{ setting = 'sleep-dc'; value = 10 })) $false 'denied-setting-not-allowed'
  Test-Case 'power setting injection' (New-TestJobObject -Operation 'SetPowerSetting' -Arguments ([ordered]@{ setting = 'lid-ac;calc'; value = 'sleep' })) $false 'denied-invalid-arguments'
  Test-Case 'power sleep out of range' (New-TestJobObject -Operation 'SetPowerSetting' -Arguments ([ordered]@{ setting = 'sleep-ac'; value = 9999 })) $false 'denied-invalid-arguments'
  Test-Case 'power sleep string value' (New-TestJobObject -Operation 'SetPowerSetting' -Arguments ([ordered]@{ setting = 'sleep-ac'; value = '30' })) $false 'denied-invalid-arguments'
  Test-Case 'power lid injection value' (New-TestJobObject -Operation 'SetPowerSetting' -Arguments ([ordered]@{ setting = 'lid-ac'; value = 'sleep;calc' })) $false 'denied-invalid-arguments'

  Test-Case 'VeraCrypt unknown slot' (New-TestJobObject -Operation 'MountVeraCrypt' -Arguments ([ordered]@{ slot = 'vault'; password = 'x' })) $false 'denied-slot-not-allowed'
  Test-Case 'VeraCrypt injection slot' (New-TestJobObject -Operation 'MountVeraCrypt' -Arguments ([ordered]@{ slot = '..\\..\\evil'; password = 'x' })) $false 'denied-invalid-arguments'
  Test-Case 'VeraCrypt slot wildcard' (New-TestJobObject -Operation 'MountVeraCrypt' -Arguments ([ordered]@{ slot = '*'; password = 'x' })) $false 'denied-invalid-arguments'
  Test-Case 'VeraCrypt password control characters' (New-TestJobObject -Operation 'MountVeraCrypt' -Arguments ([ordered]@{ slot = 'vault'; password = "x`ny" })) $false 'denied-invalid-arguments'
  Test-Case 'VeraCrypt missing slot argument' (New-TestJobObject -Operation 'MountVeraCrypt' -Arguments ([ordered]@{ password = 'x' })) $false 'denied-invalid-arguments'
  Test-Case 'VeraCrypt dismount unknown slot' (New-TestJobObject -Operation 'DismountVeraCrypt' -Arguments ([ordered]@{ slot = 'vault' })) $false 'denied-slot-not-allowed'

  Test-Case 'ReadAudit tail zero' (New-TestJobObject -Operation 'ReadAudit' -Arguments ([ordered]@{ tail = 0 })) $false 'denied-invalid-arguments'
  Test-Case 'ReadAudit tail negative' (New-TestJobObject -Operation 'ReadAudit' -Arguments ([ordered]@{ tail = -5 })) $false 'denied-invalid-arguments'
  Test-Case 'ReadAudit tail string' (New-TestJobObject -Operation 'ReadAudit' -Arguments ([ordered]@{ tail = '5' })) $false 'denied-invalid-arguments'
  Test-Case 'ReadAudit tail beyond limit' (New-TestJobObject -Operation 'ReadAudit' -Arguments ([ordered]@{ tail = 9999 })) $false 'denied-invalid-arguments'

  Test-Case 'protocol version 2' (New-TestJobObject -Operation 'ReadAudit' -Protocol 2) $false 'denied-invalid-job'

  $badIdJob = New-TestJobObject -Operation 'ReadAudit'
  $badIdJob.id = 'x'
  Test-Case 'short request id' $badIdJob $false 'denied-invalid-job'

  $noClientJob = New-TestJobObject -Operation 'ReadAudit'
  $noClientJob.PSObject.Properties.Remove('client')
  Test-Case 'missing client object' $noClientJob $false 'denied-invalid-job'

  $badClientSid = New-TestJobObject -Operation 'ReadAudit'
  $badClientSid.client.sid = 'not-a-sid'
  Test-Case 'invalid client SID' $badClientSid $false 'denied-invalid-job'

  $badClientPid = New-TestJobObject -Operation 'ReadAudit'
  $badClientPid.client.pid = 0
  Test-Case 'invalid client pid' $badClientPid $false 'denied-invalid-job'

  $unknownClientField = New-TestJobObject -Operation 'ReadAudit'
  $unknownClientField.client | Add-Member -NotePropertyName 'token' -NotePropertyValue 'x'
  Test-Case 'unknown client field' $unknownClientField $false 'denied-invalid-job'

  $arrayArguments = New-TestJobObject -Operation 'ReadAudit'
  $arrayArguments.arguments = @('tail')
  Test-Case 'arguments as array' $arrayArguments $false 'denied-invalid-job'

  $sidMismatch = New-TestJobObject -Operation 'ReadAudit' -Sid 'S-1-5-21-1-2-3-500'
  Test-Case 'caller SID mismatch' $sidMismatch $false 'caller-mismatch'

  $pidMismatch = New-TestJobObject -Operation 'ReadAudit' -JobPid 999999
  Test-Case 'caller PID mismatch' $pidMismatch $false 'caller-mismatch'

  $otherCallerPolicyPath = Join-Path $directory 'other-caller-policy.json'
  New-TestPolicyFile -Path $otherCallerPolicyPath -PipeName 'LinhomeElevatedTest' -AuditPath $auditPath
  $otherCallerPolicy = Read-BrokerPolicy -Path $otherCallerPolicyPath
  $otherCallerPolicy.AllowedCallers = @('S-1-5-21-9-9-9-1001')
  $callerResult = Test-BrokerJob -Job (New-TestJobObject -Operation 'ReadAudit') -Policy $otherCallerPolicy -CallerSid $script:TestUserSid -CallerPid $PID -VolumeResolver $resolver
  Assert-True ((-not $callerResult.Allowed) -and $callerResult.Code -eq 'caller-not-allowed') 'T2 caller not in policy allowedCallers is denied' ('code=' + $callerResult.Code)

  # Malformed JSON and framing.
  $parseCases = @(
    @{ Name = 'not JSON'; Line = 'not json'; Code = 'protocol-malformed' },
    @{ Name = 'empty string'; Line = ''; Code = 'protocol-malformed' },
    @{ Name = 'JSON array'; Line = '[1,2,3]'; Code = 'protocol-malformed' },
    @{ Name = 'JSON scalar'; Line = '"hello"'; Code = 'protocol-malformed' },
    @{ Name = 'JSON null'; Line = 'null'; Code = 'protocol-malformed' },
    @{ Name = 'truncated JSON'; Line = '{"protocol":1'; Code = 'protocol-malformed' },
    @{ Name = 'oversized job'; Line = ('{"x":"' + ('a' * 5000) + '"}'); Code = 'protocol-too-large' }
  )
  foreach ($case in $parseCases) {
    $parsed = ConvertFrom-BrokerJobJson -Line $case.Line -MaxBytes 4096
    Add-Check -Passed ((-not $parsed.Ok) -and $parsed.Code -eq $case.Code) -Name ('T2 parse rejects: ' + $case.Name) -Detail ('code=' + $parsed.Code + ' error=' + $parsed.Error)
  }
  $validParsed = ConvertFrom-BrokerJobJson -Line (New-TestJobLine -Operation 'ReadAudit') -MaxBytes 4096
  Assert-True $validParsed.Ok 'T2 parse accepts a valid job line'

  # Duplicate keys: PS 5.1 keeps the last value; the parsed value still faces the
  # allowlist, so a duplicate cannot smuggle an operation past validation.
  $duplicateLine = '{"protocol":1,"id":"' + [guid]::NewGuid().ToString() + '","operation":"ReadAudit","operation":"*","arguments":{},"client":{"sid":"' + $script:TestUserSid + '","pid":' + $PID + '}}'
  $duplicateParsed = ConvertFrom-BrokerJobJson -Line $duplicateLine -MaxBytes 4096
  $duplicateResult = Test-BrokerJob -Job $duplicateParsed.Job -Policy $policy -CallerSid $script:TestUserSid -CallerPid $PID -VolumeResolver $resolver
  Assert-True ((-not $duplicateResult.Allowed) -and $duplicateResult.Code -eq 'denied-unknown-operation') 'T2 duplicate JSON key cannot bypass the operation allowlist' ('code=' + $duplicateResult.Code)

  # The client's policy-less shape validation is the same validator.
  $offline = Test-BrokerJob -Job (New-TestJobObject -Operation 'RestartService' -Arguments ([ordered]@{ name = '*' })) -Policy $null -CallerSid $null -CallerPid 0
  Assert-True ((-not $offline.Allowed) -and $offline.Code -eq 'denied-invalid-arguments') 'T2 offline shape validation still rejects a wildcard service'
  $offlineOk = Test-BrokerJob -Job (New-TestJobObject -Operation 'ReadAudit' -Arguments ([ordered]@{ tail = 5 })) -Policy $null -CallerSid $null -CallerPid 0
  Assert-True $offlineOk.Allowed 'T2 offline shape validation accepts a well-formed ReadAudit'
}

# --- T3: audit --------------------------------------------------------------

function Invoke-TestAudit {
  Write-TestSection 'T3 audit writer'
  $directory = Join-Path $script:TempRoot 'audit'
  New-Item -ItemType Directory -Path $directory -Force | Out-Null
  $auditPath = Join-Path $directory 'nested\audit.jsonl'
  $entry = New-BrokerAuditEntry -AuditId '' -RequestId 'req-1' -Operation 'MountVeraCrypt' -Decision 'denied' -Code 'denied-slot-not-allowed' `
    -CallerSid $script:TestUserSid -CallerUser $script:TestUserName -CallerPid 1234 `
    -Arguments ([ordered]@{ slot = 'v'; password = 'PASSWORD-SECRET-1'; keyfile = 'KEYFILE-SECRET-9' }) -Result 'denied' -Detail 'not allowed' -DurationMs 7
  Add-BrokerAuditEntry -AuditPath $auditPath -Entry $entry
  Assert-True (Test-Path -LiteralPath $auditPath) 'T3 audit writer creates the parent directory and file'
  $lines = @(Get-TestAuditLines -AuditPath $auditPath)
  Assert-Equal 1 $lines.Count 'T3 audit writer appends one line'
  $parsed = $null
  try { $parsed = ConvertFrom-Json -InputObject $lines[0] -ErrorAction Stop } catch { $parsed = $null }
  Assert-True ($null -ne $parsed) 'T3 audit line is valid JSON'
  Assert-Equal 1 $parsed.schema 'T3 audit line carries schema 1'
  Assert-Equal 'denied-slot-not-allowed' $parsed.code 'T3 audit line carries the decision code'
  Assert-True ($null -ne $parsed.tsUtc) 'T3 audit line carries a UTC timestamp'
  Assert-True ($null -ne $parsed.auditId) 'T3 audit line carries an auditId'
  Assert-True (-not ($lines[0] -match 'PASSWORD-SECRET-1')) 'T3 audit redacts the password value'
  Assert-True (-not ($lines[0] -match 'KEYFILE-SECRET-9')) 'T3 audit redacts the keyfile value'
  Assert-True ($lines[0] -match 'redacted') 'T3 audit marks redacted values'

  $entry2 = New-BrokerAuditEntry -AuditId '' -RequestId 'req-2' -Operation 'ReadAudit' -Decision 'allowed' -Code 'ok' `
    -CallerSid $script:TestUserSid -CallerUser $script:TestUserName -CallerPid 1234 -Arguments ([ordered]@{ tail = 5 }) -Result 'ok' -Detail '' -DurationMs 2
  Add-BrokerAuditEntry -AuditPath $auditPath -Entry $entry2
  $tail = @(Get-BrokerAuditTail -AuditPath $auditPath -Tail 1)
  Assert-Equal 1 $tail.Count 'T3 audit tail returns only the requested number of lines'
  Assert-Match 'req-2' ([string]$tail[0]) 'T3 audit tail returns the newest line'
  $all = @(Get-BrokerAuditTail -AuditPath $auditPath -Tail 10)
  Assert-Equal 2 $all.Count 'T3 audit tail returns all available lines when tail is larger'
  $emptyTail = @(Get-BrokerAuditTail -AuditPath (Join-Path $directory 'missing.jsonl') -Tail 5)
  Assert-Equal 0 $emptyTail.Count 'T3 audit tail tolerates a missing audit file'

  $preview = Get-BrokerParamsPreview ([ordered]@{ password = 'PASSWORD-SECRET-1'; token = 'TOKEN-SECRET-2'; tail = 5 })
  Assert-True (-not ($preview -match 'PASSWORD-SECRET-1')) 'T3 parameter preview hides password values'
  Assert-True (-not ($preview -match 'TOKEN-SECRET-2')) 'T3 parameter preview hides token values'
  Assert-Match '"tail":5' $preview 'T3 parameter preview keeps non-sensitive values'

  $emptyPreview = Get-BrokerParamsPreview $null
  Assert-Equal '' $emptyPreview 'T3 parameter preview tolerates null arguments'
}

# --- T4: fixed helpers and static checks ------------------------------------

function Invoke-TestStatic {
  Write-TestSection 'T4 static checks'
  $scripts = @($script:CommonPath, $script:StartBrokerPath, $script:ClientPath, $script:InstallerPath)
  foreach ($scriptPath in $scripts) {
    $tokens = $null
    $errors = $null
    [void][System.Management.Automation.Language.Parser]::ParseFile($scriptPath, [ref]$tokens, [ref]$errors)
    Add-Check -Passed (@($errors).Count -eq 0) -Name ('T4 parses under Windows PowerShell: ' + (Split-Path -Leaf $scriptPath)) -Detail (@($errors | ForEach-Object { $_.Message }) -join '; ')
    $bytes = [System.IO.File]::ReadAllBytes($scriptPath)
    $nonAscii = @($bytes | Where-Object { $_ -gt 127 })
    Add-Check -Passed ($nonAscii.Count -eq 0) -Name ('T4 stays ASCII: ' + (Split-Path -Leaf $scriptPath)) -Detail ('non-ASCII bytes=' + $nonAscii.Count)
    Add-Check -Passed ($bytes.Length -ge 3 -and -not ($bytes[0] -eq 239 -and $bytes[1] -eq 187 -and $bytes[2] -eq 191)) -Name ('T4 has no UTF-8 BOM: ' + (Split-Path -Leaf $scriptPath))
  }

  $commonText = Get-Content -LiteralPath $script:CommonPath -Raw
  Assert-True (-not ($commonText -match 'Invoke-Expression')) 'T4 privileged core has no Invoke-Expression'
  Assert-True (-not ($commonText -match '(?i)\b(iex|cmd\.exe\s+/c|wscript\.exe)\b')) 'T4 privileged core has no dynamic or shell execution primitives'
  Assert-True ($script:BrokerOperationNames.Count -eq 6) 'T4 operation allowlist has exactly six fixed operations'
  Assert-Equal 'FormatVolume,MountVeraCrypt,DismountVeraCrypt,SetPowerSetting,RestartService,ReadAudit' ($script:BrokerOperationNames -join ',') 'T4 operation allowlist is the documented set'
  Assert-True ($commonText -match 'ConvertTo-BrokerWindowsArgument') 'T4 external processes are launched with fixed argument quoting'

  # The client must not spawn an elevated fallback.
  $clientText = Get-Content -LiteralPath $script:ClientPath -Raw
  Assert-True (-not ($clientText -match '(?i)(Start-Process[^\\n]*-Verb\s+RunAs|-Verb\s+RunAs)')) 'T4 client never requests UAC elevation'

  $quotingCases = @(
    @{ Value = 'abc'; Expected = 'abc' },
    @{ Value = 'a b'; Expected = '"a b"' },
    @{ Value = 'a"b'; Expected = '"a\"b"' },
    @{ Value = 'C:\x y\'; Expected = '"C:\x y\\"' },
    @{ Value = '"'; Expected = '"\""' }
  )
  foreach ($case in $quotingCases) {
    $actual = ConvertTo-BrokerWindowsArgument $case.Value
    Assert-Equal $case.Expected $actual ('T4 quotes Windows argument: ' + $case.Value)
  }

  $volumeSystem = Get-BrokerVolumeInfo -Letter 'C'
  Assert-True ([bool]$volumeSystem.IsSystemVolume) 'T4 volume probe marks the system drive as system'
}

# --- T5: named-pipe broker host (unprivileged, DevelopmentMode) -------------

function Invoke-TestPipeHost {
  Write-TestSection 'T5 named-pipe broker host (unprivileged)'
  if ($script:IsSystem) {
    Add-Skip 'named-pipe host cases' 'the development host refuses to run as SYSTEM'
    return
  }

  $directory = Join-Path $script:TempRoot 'pipe'
  New-Item -ItemType Directory -Path $directory -Force | Out-Null
  $pipeName = 'LinhomeElevatedTest-' + [guid]::NewGuid().ToString('N').Substring(0, 12)
  $policyPath = Join-Path $directory 'policy.json'
  $auditPath = Join-Path $directory 'audit.jsonl'
  $readyFile = Join-Path $directory 'ready.json'
  New-TestPolicyFile -Path $policyPath -PipeName $pipeName -AuditPath $auditPath -FormatLetters @('Q', 'R') -AllowedSettings @('lid-ac') -Services @()
  $policy = Read-BrokerPolicy -Path $policyPath
  $hostInfo = $null

  try {
    $hostInfo = Start-TestBrokerHost -PolicyPath $policyPath -ReadyFile $readyFile -DevelopmentMode
    Assert-True (-not $hostInfo.Process.HasExited) 'T5 broker host process is running'
    Assert-True ($null -ne $hostInfo.Ready) 'T5 broker host wrote the ready file'
    if ($null -ne $hostInfo.Ready) {
      Assert-Equal $pipeName ([string]$hostInfo.Ready.pipeName) 'T5 ready file names the configured pipe'
      Assert-Equal ([string]$hostInfo.Process.Id) ([string]$hostInfo.Ready.pid) 'T5 ready file carries the host PID'
    }
    Assert-True (Test-Path -LiteralPath ('\\.\pipe\' + $pipeName)) 'T5 broker pipe exists after startup'
    if ($null -eq $hostInfo.Ready) {
      $stdoutTail = Get-Content -LiteralPath $hostInfo.StdOut -Tail 40 -ErrorAction SilentlyContinue
      Write-Host ('broker stdout: ' + ($stdoutTail -join ' | ')) -ForegroundColor DarkYellow
    }

    # 1. valid request over the real pipe
    $validLine = New-TestJobLine -Operation 'ReadAudit' -Arguments ([ordered]@{ tail = 5 })
    $raw = Invoke-TestRawPipe -PipeName $pipeName -Line $validLine
    $response = ConvertFrom-TestResponse $raw
    Assert-True ($null -ne $response) 'T5 valid ReadAudit over pipe returns JSON'
    if ($null -ne $response) {
      Assert-Equal $true ([bool]$response.ok) 'T5 valid ReadAudit is allowed'
      Assert-Equal 'ReadAudit' ([string]$response.operation) 'T5 response echoes the operation'
      Assert-Equal ([string]$hostInfo.Process.Id) ([string]$response.broker.pid) 'T5 response names the broker process'
      Assert-True ($null -ne $response.auditId) 'T5 allowed response carries an auditId'
    }

    # 2. audit growth
    $linesAfterFirst = @(Get-TestAuditLines -AuditPath $auditPath)
    Assert-True ($linesAfterFirst.Count -ge 2) 'T5 audit log has the startup line and the request lines' ('lines=' + $linesAfterFirst.Count)
    $allAuditValid = $true
    foreach ($auditLine in $linesAfterFirst) {
      try { $null = ConvertFrom-Json -InputObject $auditLine -ErrorAction Stop } catch { $allAuditValid = $false }
    }
    Assert-True $allAuditValid 'T5 every audit line is valid JSON'
    Assert-True ((Get-Content -LiteralPath $auditPath -Raw) -match 'broker-start') 'T5 audit log records the broker startup'

    # 3. unknown operation over the pipe
    $unknownOpLine = New-TestJobLine -Operation 'RunCommand' -Arguments ([ordered]@{ command = 'calc' })
    $unknownResponse = ConvertFrom-TestResponse (Invoke-TestRawPipe -PipeName $pipeName -Line $unknownOpLine)
    Assert-True ($null -ne $unknownResponse -and -not [bool]$unknownResponse.ok -and $unknownResponse.code -eq 'denied-unknown-operation') 'T5 unknown operation is denied over the pipe'

    # 4. malformed JSON over the pipe
    $malformedResponse = ConvertFrom-TestResponse (Invoke-TestRawPipe -PipeName $pipeName -Line 'not json at all')
    Assert-True ($null -ne $malformedResponse -and -not [bool]$malformedResponse.ok -and $malformedResponse.code -eq 'protocol-malformed') 'T5 malformed JSON is rejected over the pipe'

    # 5. oversized job over the pipe
    $oversizedLine = '{"x":"' + ('a' * 5000) + '"}'
    $oversizedResponse = ConvertFrom-TestResponse (Invoke-TestRawPipe -PipeName $pipeName -Line $oversizedLine)
    Assert-True ($null -ne $oversizedResponse -and -not [bool]$oversizedResponse.ok -and $oversizedResponse.code -eq 'protocol-too-large') 'T5 oversized job is rejected over the pipe'

    # 6. caller identity mismatches over the pipe
    $sidMismatchLine = New-TestJobLine -Operation 'ReadAudit' -Sid 'S-1-5-21-1-2-3-500'
    $sidMismatchResponse = ConvertFrom-TestResponse (Invoke-TestRawPipe -PipeName $pipeName -Line $sidMismatchLine)
    Assert-True ($null -ne $sidMismatchResponse -and -not [bool]$sidMismatchResponse.ok -and $sidMismatchResponse.code -eq 'caller-mismatch') 'T5 caller SID mismatch is denied over the pipe'
    $pidMismatchLine = New-TestJobLine -Operation 'ReadAudit' -JobPid 999999
    $pidMismatchResponse = ConvertFrom-TestResponse (Invoke-TestRawPipe -PipeName $pipeName -Line $pidMismatchLine)
    Assert-True ($null -ne $pidMismatchResponse -and -not [bool]$pidMismatchResponse.ok -and $pidMismatchResponse.code -eq 'caller-mismatch') 'T5 caller PID mismatch is denied over the pipe'

    # 7. missing client object
    $missingClientLine = '{"protocol":1,"id":"' + [guid]::NewGuid().ToString() + '","operation":"ReadAudit","arguments":{}}'
    $missingClientResponse = ConvertFrom-TestResponse (Invoke-TestRawPipe -PipeName $pipeName -Line $missingClientLine)
    Assert-True ($null -ne $missingClientResponse -and -not [bool]$missingClientResponse.ok -and $missingClientResponse.code -eq 'denied-invalid-job') 'T5 job without client identity is denied over the pipe'

    # 8. allowlist refusals over the pipe; destructive implementations never run
    $systemVolumeLine = New-TestJobLine -Operation 'FormatVolume' -Arguments ([ordered]@{ letter = 'C'; fileSystem = 'NTFS'; confirm = 'FORMAT C:' })
    $systemVolumeResponse = ConvertFrom-TestResponse (Invoke-TestRawPipe -PipeName $pipeName -Line $systemVolumeLine)
    Assert-True ($null -ne $systemVolumeResponse -and $systemVolumeResponse.code -eq 'denied-volume-not-allowed') 'T5 FormatVolume of the system drive is denied over the pipe'
    $policyVolumeLine = New-TestJobLine -Operation 'FormatVolume' -Arguments ([ordered]@{ letter = 'Q'; fileSystem = 'NTFS'; confirm = 'FORMAT Q:' })
    $policyVolumeResponse = ConvertFrom-TestResponse (Invoke-TestRawPipe -PipeName $pipeName -Line $policyVolumeLine)
    Assert-True ($null -ne $policyVolumeResponse -and $policyVolumeResponse.code -eq 'denied-volume-unavailable') 'T5 FormatVolume of a missing allowlisted letter is denied before execution'
    $confirmLine = New-TestJobLine -Operation 'FormatVolume' -Arguments ([ordered]@{ letter = 'Q'; fileSystem = 'NTFS'; confirm = 'FORMAT Q' })
    $confirmResponse = ConvertFrom-TestResponse (Invoke-TestRawPipe -PipeName $pipeName -Line $confirmLine)
    Assert-True ($null -ne $confirmResponse -and $confirmResponse.code -eq 'denied-confirm-mismatch') 'T5 FormatVolume without the exact confirm token is denied over the pipe'
    $serviceLine = New-TestJobLine -Operation 'RestartService' -Arguments ([ordered]@{ name = 'EventLog' })
    $serviceResponse = ConvertFrom-TestResponse (Invoke-TestRawPipe -PipeName $pipeName -Line $serviceLine)
    Assert-True ($null -ne $serviceResponse -and $serviceResponse.code -eq 'denied-service-not-allowed') 'T5 non-allowlisted service restart is denied over the pipe'
    $powerLine = New-TestJobLine -Operation 'SetPowerSetting' -Arguments ([ordered]@{ setting = 'sleep-ac'; value = 10 })
    $powerResponse = ConvertFrom-TestResponse (Invoke-TestRawPipe -PipeName $pipeName -Line $powerLine)
    Assert-True ($null -ne $powerResponse -and $powerResponse.code -eq 'denied-setting-not-allowed') 'T5 non-allowlisted power setting is denied over the pipe'
    $secretValue = 'S3CRET-' + [guid]::NewGuid().ToString('N')
    $veraCryptLine = New-TestJobLine -Operation 'MountVeraCrypt' -Arguments ([ordered]@{ slot = 'vault'; password = $secretValue })
    $veraCryptResponse = ConvertFrom-TestResponse (Invoke-TestRawPipe -PipeName $pipeName -Line $veraCryptLine)
    Assert-True ($null -ne $veraCryptResponse -and $veraCryptResponse.code -eq 'denied-slot-not-allowed') 'T5 unknown VeraCrypt slot is denied over the pipe'
    $auditText = Get-Content -LiteralPath $auditPath -Raw
    Assert-True (-not ($auditText -match [regex]::Escape($secretValue))) 'T5 the pipe denial audit does not contain the VeraCrypt password'

    # 9. read timeout for a silent client
    $timeoutRaw = Invoke-TestRawPipe -PipeName $pipeName -NoSend -TimeoutSeconds 20
    $timeoutResponse = ConvertFrom-TestResponse $timeoutRaw
    Assert-True ($null -ne $timeoutResponse -and $timeoutResponse.code -eq 'request-timeout') 'T5 silent client receives a request-timeout response'
    Assert-Match 'request-timeout' (Get-Content -LiteralPath $auditPath -Raw) 'T5 request timeout is audited'

    # 10. the host survives every rejected request
    $finalRaw = Invoke-TestRawPipe -PipeName $pipeName -Line (New-TestJobLine -Operation 'ReadAudit' -Arguments ([ordered]@{ tail = 2 }))
    $finalResponse = ConvertFrom-TestResponse $finalRaw
    Assert-True ($null -ne $finalResponse -and [bool]$finalResponse.ok) 'T5 host keeps serving after malformed, oversized and denied requests'
    Assert-True (-not $hostInfo.Process.HasExited) 'T5 host process is still running at the end of the protocol cases'

    # 11. client tool against the test host
    $pipeArgument = '-PipeName "' + $pipeName + '"'
    $clientResult = Invoke-TestClient -ClientArguments ('-Operation ReadAudit -Arguments @{ tail = 3 } ' + $pipeArgument + ' -AllowNonSystemServer')
    Assert-Equal 0 $clientResult.ExitCode 'T5 client ReadAudit against the host exits 0'
    Assert-Match 'Audit:' $clientResult.StdOut 'T5 client prints the audit result'
    Assert-Match '"schema":1' $clientResult.StdOut 'T5 client prints a parsed audit line'

    $clientJson = Invoke-TestClient -ClientArguments ('-Operation ReadAudit -Arguments @{ tail = 1 } ' + $pipeArgument + ' -AllowNonSystemServer -Json')
    Assert-Equal 0 $clientJson.ExitCode 'T5 client -Json ReadAudit exits 0'
    $clientJsonLine = @(($clientJson.StdOut -split "`r?`n") | Where-Object { $_.TrimStart().StartsWith('{') } | Select-Object -First 1)
    Assert-True ($clientJsonLine.Count -eq 1) 'T5 client -Json prints one JSON object'
    if ($clientJsonLine.Count -eq 1) {
      $clientResponse = ConvertFrom-TestResponse ([string]$clientJsonLine[0])
      Assert-True ($null -ne $clientResponse -and [bool]$clientResponse.ok) 'T5 client -Json response parses and reports success'
    }

    $noSystemCheck = Invoke-TestClient -ClientArguments ('-Operation ReadAudit -Arguments @{ tail = 1 } ' + $pipeArgument)
    Assert-Equal 3 $noSystemCheck.ExitCode 'T5 client refuses a non-SYSTEM pipe owner without -AllowNonSystemServer'
    Assert-Match 'not SYSTEM|REFUSING TO SEND' ($noSystemCheck.StdOut + $noSystemCheck.StdErr) 'T5 client explains the non-SYSTEM pipe refusal'

    $injectionClient = Invoke-TestClient -ClientArguments '-Operation "ReadAudit;calc" -DryRun'
    Assert-Equal 4 $injectionClient.ExitCode 'T5 client rejects an injection operation before contacting the broker'
    Assert-Match 'DENIED before contacting the broker' $injectionClient.StdOut 'T5 client prints the local denial reason'

    $wildcardClient = Invoke-TestClient -ClientArguments '-Operation RestartService -Arguments @{ name = ''*'' } -DryRun'
    Assert-Equal 4 $wildcardClient.ExitCode 'T5 client rejects a wildcard service before contacting the broker'

    $dryRunClient = Invoke-TestClient -ClientArguments ('-Operation FormatVolume -Arguments @{ letter = ''Q''; fileSystem = ''NTFS''; confirm = ''FORMAT Q:'' } -DryRun')
    Assert-Equal 0 $dryRunClient.ExitCode 'T5 client FormatVolume dry run exits 0'
    Assert-Match 'DRY RUN' $dryRunClient.StdOut 'T5 client dry run says no broker call was made'
    Assert-Match 'FORMAT Q:' $dryRunClient.StdOut 'T5 client dry run shows the confirm token'

    $passwordClient = Invoke-TestPowerShellCommand -Command ('& ''' + $script:ClientPath + ''' -Operation MountVeraCrypt -Arguments @{ slot = ''vault''; password = ''LEAKTEST-123'' } -DryRun; exit $LASTEXITCODE')
    Assert-Equal 0 $passwordClient.ExitCode 'T5 client VeraCrypt dry run exits 0'
    Assert-True (-not ($passwordClient.StdOut -match 'LEAKTEST-123')) 'T5 client dry run does not print the VeraCrypt password'
    Assert-Match 'redacted' $passwordClient.StdOut 'T5 client dry run marks the redacted password'

    $secureStringClient = Invoke-TestPowerShellCommand -Command ('$ss = ConvertTo-SecureString ''x'' -AsPlainText -Force; & ''' + $script:ClientPath + ''' -Operation ReadAudit -VeraCryptPassword $ss; exit $LASTEXITCODE')
    Assert-Equal 2 $secureStringClient.ExitCode 'T5 client rejects -VeraCryptPassword for a non-VeraCrypt operation'

    $badPipeClient = Invoke-TestClient -ClientArguments '-Operation ReadAudit -PipeName "bad/name" -DryRun'
    Assert-Equal 2 $badPipeClient.ExitCode 'T5 client rejects an invalid pipe name'

    # 12. audit invariants after the client cases
    $auditAfterClients = @(Get-TestAuditLines -AuditPath $auditPath)
    Assert-True ($auditAfterClients.Count -gt $linesAfterFirst.Count) 'T5 client requests append audit lines'
    $deniedLines = @($auditAfterClients | Where-Object { $_ -match '"decision":"denied"' })
    Assert-True ($deniedLines.Count -ge 6) 'T5 denied requests are recorded in the audit log' ('denied=' + $deniedLines.Count)

    # 13. stop the host, then prove the client refuses a missing broker
    Stop-TestBrokerHost -HostInfo $hostInfo -PipeName $pipeName
    $hostInfo = $null
    $absentClient = Invoke-TestClient -ClientArguments ('-Operation ReadAudit ' + $pipeArgument)
    Assert-Equal 3 $absentClient.ExitCode 'T5 client exits 3 when the broker is absent'
    Assert-Match 'ELEVATED BROKER UNAVAILABLE' $absentClient.StdOut 'T5 client reports the absent broker'
    Assert-Match 'Install-Broker.ps1' $absentClient.StdOut 'T5 client names the installer'
  } finally {
    if ($null -ne $hostInfo) { Stop-TestBrokerHost -HostInfo $hostInfo -PipeName $pipeName }
  }

  # 14. a host started without DevelopmentMode refuses a user-writable policy.
  $insecurePolicyDir = Join-Path $script:TempRoot 'insecure-policy'
  New-Item -ItemType Directory -Path $insecurePolicyDir -Force | Out-Null
  $insecurePolicy = Join-Path $insecurePolicyDir 'policy.json'
  $insecureReady = Join-Path $insecurePolicyDir 'ready.json'
  New-TestPolicyFile -Path $insecurePolicy -PipeName ('LinhomeElevatedTest-' + [guid]::NewGuid().ToString('N').Substring(0, 12)) -AuditPath (Join-Path $insecurePolicyDir 'audit.jsonl') -EnforceAcl $true
  $refusal = Invoke-TestPowerShellFile -Arguments @('-File', $script:StartBrokerPath, '-PolicyPath', $insecurePolicy, '-ReadyFile', $insecureReady) -TimeoutSeconds 60
  Assert-Equal 3 $refusal.ExitCode 'T5 broker refuses to start on a user-writable policy when enforceAcl is true'
  Assert-Match 'not administrator-only' ($refusal.StdOut + $refusal.StdErr) 'T5 broker explains the ACL refusal'
  Assert-True (-not (Test-Path -LiteralPath $insecureReady)) 'T5 refused broker never creates a ready file'

  # 15. missing policy refusal
  $missingPolicy = Join-Path $script:TempRoot 'missing-policy.json'
  $missingRefusal = Invoke-TestPowerShellFile -Arguments @('-File', $script:StartBrokerPath, '-PolicyPath', $missingPolicy) -TimeoutSeconds 60
  Assert-Equal 3 $missingRefusal.ExitCode 'T5 broker refuses to start without a policy'
  Assert-Match 'policy: file not found' ($missingRefusal.StdOut + $missingRefusal.StdErr) 'T5 broker names the missing policy'
}

# --- T6: installer unprivileged behavior ------------------------------------

function Invoke-TestInstaller {
  Write-TestSection 'T6 installer (unprivileged paths)'
  $directory = Join-Path $script:TempRoot 'installer'
  New-Item -ItemType Directory -Path $directory -Force | Out-Null
  $fakeProgramData = Join-Path $directory 'programdata'
  $testTaskName = 'LinhomeElevatedBroker.Test'

  $dryRun = Invoke-TestPowerShellFile -Arguments @(
    '-File', $script:InstallerPath, '-DryRun',
    '-ProgramDataRoot', $fakeProgramData,
    '-TaskName', $testTaskName,
    '-AllowedUser', $script:TestUserSid,
    '-AllowedService', 'Spooler',
    '-FormatLetter', 'E',
    '-AllowedFileSystem', 'NTFS',
    '-VeraCryptExe', 'C:\VeraCrypt\VeraCrypt.exe'
  ) -TimeoutSeconds 120
  Assert-Equal 0 $dryRun.ExitCode 'T6 installer dry run exits 0 without admin'
  Assert-Match 'install plan' $dryRun.StdOut 'T6 installer dry run prints the plan'
  Assert-Match 'SYSTEM, at startup' $dryRun.StdOut 'T6 installer plan names the SYSTEM startup task'
  Assert-Match 'administrator-only ACL' $dryRun.StdOut 'T6 installer plan names the protected ACL'
  Assert-Match 'scheduled task LinhomeElevatedBroker.Test' $dryRun.StdOut 'T6 installer plan names the scheduled task'
  Assert-Match 'no changes were made' $dryRun.StdOut 'T6 installer dry run states that nothing changed'
  Assert-True (-not (Test-Path -LiteralPath $fakeProgramData)) 'T6 installer dry run creates no directories'
  Assert-True ($null -eq (Get-ScheduledTask -TaskName $testTaskName -ErrorAction SilentlyContinue)) 'T6 installer dry run registers no scheduled task'

  $policyLine = @(($dryRun.StdOut -split "`r?`n") | Where-Object { $_.StartsWith('POLICY_JSON ') } | Select-Object -First 1)
  Assert-True ($policyLine.Count -eq 1) 'T6 installer dry run prints the generated policy for review'
  if ($policyLine.Count -eq 1) {
    $policyJson = ([string]$policyLine[0]).Substring('POLICY_JSON '.Length)
    $generatedPolicyPath = Join-Path $directory 'generated-policy.json'
    [System.IO.File]::WriteAllText($generatedPolicyPath, $policyJson, $script:Utf8)
    $generated = $null
    try { $generated = Read-BrokerPolicy -Path $generatedPolicyPath } catch { $generated = $null }
    Assert-True ($null -ne $generated) 'T6 generated policy passes the broker policy reader'
    if ($null -ne $generated) {
      Assert-Equal $true $generated.EnforceAcl 'T6 generated policy enables the ACL self-check'
      Assert-Equal $script:TestUserSid ($generated.AllowedCallers -join ',') 'T6 generated policy allows the requested caller SID'
      Assert-Equal 'E' ($generated.FormatAllowedLetters -join ',') 'T6 generated policy allows the requested format letter'
      Assert-Equal 'Spooler' ($generated.ServiceAllowedNames -join ',') 'T6 generated policy allows the requested service'
      Assert-Match ([regex]::Escape($fakeProgramData)) $generated.AuditPath 'T6 generated policy places the audit log under the install root'
      Assert-True ($generated.VeraCryptExe -match 'VeraCrypt\.exe$') 'T6 generated policy carries the VeraCrypt executable path'
    }
  }

  $installAttempt = Invoke-TestPowerShellFile -Arguments @(
    '-File', $script:InstallerPath,
    '-ProgramDataRoot', $fakeProgramData,
    '-TaskName', $testTaskName,
    '-AllowedUser', $script:TestUserSid
  ) -TimeoutSeconds 120
  Assert-Equal 3 $installAttempt.ExitCode 'T6 installer refuses to install without administrator rights'
  Assert-Match 'requires an elevated administrator' $installAttempt.StdOut 'T6 installer explains the elevation requirement'
  Assert-True (-not (Test-Path -LiteralPath $fakeProgramData)) 'T6 refused install creates no directories'
  Assert-True ($null -eq (Get-ScheduledTask -TaskName $testTaskName -ErrorAction SilentlyContinue)) 'T6 refused install registers no scheduled task'

  $uninstallDryRun = Invoke-TestPowerShellFile -Arguments @(
    '-File', $script:InstallerPath, '-Uninstall', '-DryRun',
    '-ProgramDataRoot', $fakeProgramData,
    '-TaskName', $testTaskName
  ) -TimeoutSeconds 120
  Assert-Equal 0 $uninstallDryRun.ExitCode 'T6 uninstall dry run exits 0 without admin'
  Assert-Match 'uninstall plan' $uninstallDryRun.StdOut 'T6 uninstall dry run prints the plan'
  Assert-Match 'no changes were made' $uninstallDryRun.StdOut 'T6 uninstall dry run states that nothing changed'

  $uninstallAttempt = Invoke-TestPowerShellFile -Arguments @(
    '-File', $script:InstallerPath, '-Uninstall',
    '-ProgramDataRoot', $fakeProgramData,
    '-TaskName', $testTaskName
  ) -TimeoutSeconds 120
  Assert-Equal 3 $uninstallAttempt.ExitCode 'T6 uninstall refuses without administrator rights'
  Assert-Match 'requires an elevated administrator' $uninstallAttempt.StdOut 'T6 uninstall explains the elevation requirement'

  $badParameter = Invoke-TestPowerShellFile -Arguments @(
    '-File', $script:InstallerPath, '-DryRun',
    '-ProgramDataRoot', $fakeProgramData,
    '-FormatLetter', 'EE'
  ) -TimeoutSeconds 120
  Assert-True ($badParameter.ExitCode -ne 0) 'T6 installer rejects an invalid format letter even in dry run'
  Assert-Match 'usage:' ($badParameter.StdOut + $badParameter.StdErr) 'T6 installer names the usage error'

  if (-not $script:IsElevated) {
    Add-Skip 'real install/uninstall, ACL application and SYSTEM task start' 'requires an elevated administrator; only plans and refusals were exercised'
  }
}

# --- main -------------------------------------------------------------------

$script:ResultCode = 1
try {
  Write-Host ('Linhome elevated broker tests')
  Write-Host ('  user: ' + $script:TestUserName + ' (' + $script:TestUserSid + ')')
  Write-Host ('  elevated: ' + $script:IsElevated + '; child PowerShell: ' + $script:PowerShellExe)
  Write-Host ('  temp root: ' + $script:TempRoot)
  if ($script:IsElevated) {
    Write-Host '  NOTE: this suite is designed for a normal user session; some cases are skipped when elevated.' -ForegroundColor Yellow
  }
  if ($script:IsSystem) {
    Write-Host '  NOTE: running as SYSTEM; the named-pipe host cases are skipped.' -ForegroundColor Yellow
  }

  Invoke-TestPolicyReader
  Invoke-TestValidation
  Invoke-TestAudit
  Invoke-TestStatic
  if ($SkipPipeTests.IsPresent) {
    Add-Skip 'named-pipe host cases' 'skipped by -SkipPipeTests'
  } else {
    Invoke-TestPipeHost
  }
  Invoke-TestInstaller

  Write-Host ''
  Write-Host ('Checks: ' + $script:Checks + '; failures: ' + $script:Failures + '; skips: ' + $script:Skips)
  if ($script:Failures -eq 0 -and $script:Checks -gt 0) {
    $script:ResultCode = 0
    Write-Host 'ALL ELEVATED BROKER TESTS PASSED' -ForegroundColor Green
  } else {
    Write-Host 'ELEVATED BROKER TESTS FAILED' -ForegroundColor Red
  }
} catch {
  $script:Failures++
  Write-Host ('FATAL: ' + $_.Exception.Message) -ForegroundColor Red
  if ($_.ScriptStackTrace) { Write-Host $_.ScriptStackTrace -ForegroundColor DarkYellow }
  Write-Host ('Checks: ' + $script:Checks + '; failures: ' + $script:Failures + '; skips: ' + $script:Skips)
} finally {
  Stop-AllTrackedProcesses
  if (-not $KeepTemps.IsPresent) {
    $tempFull = [System.IO.Path]::GetFullPath($script:TempRoot)
    if ($tempFull.StartsWith($baseTemp, [System.StringComparison]::OrdinalIgnoreCase) -and (Test-Path -LiteralPath $tempFull)) {
      Remove-Item -LiteralPath $tempFull -Recurse -Force -ErrorAction SilentlyContinue
    }
  } else {
    Write-Host ('Kept test tree: ' + $script:TempRoot)
  }
}

exit $script:ResultCode
