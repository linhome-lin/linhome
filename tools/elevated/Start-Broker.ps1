# Linhome elevated broker host: a narrow, fixed-operation SYSTEM helper.
#
# Runs as SYSTEM from the LinhomeElevatedBroker scheduled task installed by
# Install-Broker.ps1. It creates the named pipe \\.\pipe\LinhomeElevated with a
# DACL that admits only the SIDs named in policy.allowedCallers plus SYSTEM,
# accepts one JSON job per connection, verifies the connecting process token SID,
# validates the job against the administrator-owned policy, executes exactly one
# fixed implementation, appends audit lines, and returns one JSON response.
#
# It is intentionally not a general remote-execution surface: the operation
# allowlist, argument validators and fixed implementations in BrokerCommon.ps1
# are the entire job vocabulary.
#
# Usage as administrator (normally the scheduled task does this):
#   powershell.exe -NoProfile -NonInteractive -ExecutionPolicy Bypass `
#     -File tools\elevated\Start-Broker.ps1 -PolicyPath <policy.json>
#
# -DevelopmentMode is for Test-Broker.ps1 only: it refuses to run as SYSTEM,
# skips the policy/install-directory ACL checks, and the client must opt in with
# -AllowNonSystemServer before it will talk to a non-SYSTEM pipe owner.
#
# Windows PowerShell 5.1. This file stays ASCII so 5.1 reads it without a BOM.
#
# Exit codes: 0 clean exit, 1 runtime failure, 2 usage error, 3 refused
# (unsafe environment, policy missing/invalid, pipe already in use).

[CmdletBinding()]
param(
  # Administrator-owned policy file. The scheduled task passes the fixed path.
  [string]$PolicyPath = (Join-Path $env:ProgramData 'Linhome\elevated\policy.json'),

  # Test-only mode: must not be used for an installed broker.
  [switch]$DevelopmentMode,

  # Test helper: write a JSON ready file (PID, pipe name, start time) once the
  # pipe is listening. The installer does not use this.
  [string]$ReadyFile
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'

$script:BrokerInstallDirectory = $PSScriptRoot
. (Join-Path $PSScriptRoot 'BrokerCommon.ps1')

$script:BrokerServerExitCode = $script:BrokerExitRuntime

function Write-BrokerServerLine {
  param([string]$Text)
  Write-Host ((Get-Date).ToString('yyyy-MM-ddTHH:mm:ss') + ' ' + $Text)
}

function New-BrokerPipeServer {
  param([string]$PipeName, $PipeSecurity)

  return (New-Object System.IO.Pipes.NamedPipeServerStream(
    $PipeName,
    [System.IO.Pipes.PipeDirection]::InOut,
    1,
    [System.IO.Pipes.PipeTransmissionMode]::Byte,
    [System.IO.Pipes.PipeOptions]::Asynchronous,
    65536,
    65536,
    $PipeSecurity
  ))
}

function New-BrokerPipeSecurity {
  param($Policy)

  $security = New-Object System.IO.Pipes.PipeSecurity
  $systemSid = New-Object System.Security.Principal.SecurityIdentifier($script:BrokerSystemSid)
  $systemRule = New-Object System.IO.Pipes.PipeAccessRule(
    $systemSid,
    [System.IO.Pipes.PipeAccessRights]::FullControl,
    [System.Security.AccessControl.AccessControlType]::Allow
  )
  $security.AddAccessRule($systemRule)
  foreach ($callerSid in @($Policy.AllowedCallers)) {
    $sid = New-Object System.Security.Principal.SecurityIdentifier([string]$callerSid)
    $rule = New-Object System.IO.Pipes.PipeAccessRule(
      $sid,
      [System.IO.Pipes.PipeAccessRights]::ReadWrite,
      [System.Security.AccessControl.AccessControlType]::Allow
    )
    $security.AddAccessRule($rule)
  }
  return $security
}

function Write-BrokerReadyFile {
  param([string]$Path, [string]$PipeName)

  $directory = Split-Path -Parent $Path
  if (-not [string]::IsNullOrWhiteSpace($directory) -and -not (Test-Path -LiteralPath $directory)) {
    New-Item -ItemType Directory -Path $directory -Force | Out-Null
  }
  $payload = [ordered]@{
    pid       = $PID
    pipeName  = $PipeName
    startedAtUtc = $script:BrokerStartedAtUtc
    policyPath = $script:BrokerServerPolicyPath
  }
  [System.IO.File]::WriteAllText($Path, (ConvertTo-BrokerJsonLine $payload), $script:BrokerUtf8)
}

function Get-BrokerMeasuredCaller {
  param($Pipe)

  $clientProcessId = Get-BrokerNamedPipeClientProcessId -PipeHandle $Pipe.SafePipeHandle.DangerousGetHandle()
  if (-not $clientProcessId.Ok -or $clientProcessId.ProcessId -le 0) {
    return [pscustomobject]@{ Verified = $false; Sid = $null; ProcessId = 0; User = ''; Reason = 'GetNamedPipeClientProcessId failed' }
  }
  $owner = Get-BrokerProcessOwnerSid -ProcessId $clientProcessId.ProcessId
  if (-not $owner.Ok -or [string]::IsNullOrEmpty($owner.Sid)) {
    return [pscustomobject]@{ Verified = $false; Sid = $null; ProcessId = $clientProcessId.ProcessId; User = ''; Reason = 'cannot read the client process token' }
  }
  return [pscustomobject]@{
    Verified  = $true
    Sid       = [string]$owner.Sid
    ProcessId = $clientProcessId.ProcessId
    User      = (Get-BrokerAccountNameFromSid ([string]$owner.Sid))
    Reason    = ''
  }
}

function Write-BrokerAuditSafe {
  param([string]$AuditPath, $Entry)
  try {
    Add-BrokerAuditEntry -AuditPath $AuditPath -Entry $Entry
    return $true
  } catch {
    Write-BrokerServerLine ('audit write failed: ' + $_.Exception.Message)
    return $false
  }
}

function Send-BrokerResponse {
  param($Writer, $Response)
  try {
    $line = ConvertTo-BrokerJsonLine $Response
    $Writer.WriteLine($line)
    $Writer.Flush()
    return $true
  } catch {
    return $false
  }
}

function Invoke-BrokerConnection {
  param($Pipe, $Policy, [string]$AuditPath)

  $reader = New-Object System.IO.StreamReader($Pipe, $script:BrokerUtf8)
  $writer = New-Object System.IO.StreamWriter($Pipe, $script:BrokerUtf8)
  $writer.AutoFlush = $true

  $measured = Get-BrokerMeasuredCaller -Pipe $Pipe
  $readStarted = Get-Date

  $line = $null
  $readTimedOut = $false
  try {
    $readTask = $reader.ReadLineAsync()
    $timeoutMs = [int]($Policy.Limits.ReadTimeoutSeconds * 1000)
    if (-not $readTask.Wait($timeoutMs)) {
      $readTimedOut = $true
    } else {
      $line = $readTask.Result
    }
  } catch {
    $readTimedOut = $false
    $line = $null
  }

  if ($readTimedOut) {
    $entry = New-BrokerAuditEntry -AuditId '' -RequestId '' -Operation '' -Decision 'error' -Code 'request-timeout' `
      -CallerSid ([string]$measured.Sid) -CallerUser ([string]$measured.User) -CallerPid ([int]$measured.ProcessId) `
      -Arguments $null -Result 'denied' -Detail 'client did not send a job line in time' -DurationMs ([int]((Get-Date) - $readStarted).TotalMilliseconds)
    [void](Write-BrokerAuditSafe -AuditPath $AuditPath -Entry $entry)
    [void](Send-BrokerResponse -Writer $writer -Response (New-BrokerResponse -RequestId '' -Ok $false -Operation '' -Code 'request-timeout' -Error 'client did not send a job line in time' -Data $null -AuditId ([string]$entry['auditId'])))
    return
  }

  if ($null -eq $line -or [string]::IsNullOrWhiteSpace($line)) {
    return
  }

  $parseResult = ConvertFrom-BrokerJobJson -Line $line -MaxBytes $Policy.Limits.MaxJobBytes
  $job = $parseResult.Job
  $requestId = ''
  $operation = ''
  $arguments = $null
  if ($null -ne $job) {
    $requestIdValue = Get-BrokerJsonProperty $job 'id'
    if ($requestIdValue -is [string]) { $requestId = $requestIdValue }
    $operationValue = Get-BrokerJsonProperty $job 'operation'
    if ($operationValue -is [string]) { $operation = $operationValue }
    $arguments = Get-BrokerJsonProperty $job 'arguments'
  }

  if (-not $parseResult.Ok) {
    $entry = New-BrokerAuditEntry -AuditId '' -RequestId $requestId -Operation $operation -Decision 'denied' -Code $parseResult.Code `
      -CallerSid ([string]$measured.Sid) -CallerUser ([string]$measured.User) -CallerPid ([int]$measured.ProcessId) `
      -Arguments $arguments -Result 'denied' -Detail $parseResult.Error -DurationMs ([int]((Get-Date) - $readStarted).TotalMilliseconds)
    [void](Write-BrokerAuditSafe -AuditPath $AuditPath -Entry $entry)
    [void](Send-BrokerResponse -Writer $writer -Response (New-BrokerResponse -RequestId $requestId -Ok $false -Operation $operation -Code $parseResult.Code -Error $parseResult.Error -Data $null -AuditId ([string]$entry['auditId'])))
    return
  }

  if (-not $measured.Verified) {
    $message = 'the broker could not verify the pipe client identity'
    $entry = New-BrokerAuditEntry -AuditId '' -RequestId $requestId -Operation $operation -Decision 'denied' -Code 'caller-unverifiable' `
      -CallerSid 'unverified' -CallerUser '' -CallerPid ([int]$measured.ProcessId) `
      -Arguments $arguments -Result 'denied' -Detail $message -DurationMs ([int]((Get-Date) - $readStarted).TotalMilliseconds)
    [void](Write-BrokerAuditSafe -AuditPath $AuditPath -Entry $entry)
    [void](Send-BrokerResponse -Writer $writer -Response (New-BrokerResponse -RequestId $requestId -Ok $false -Operation $operation -Code 'caller-unverifiable' -Error $message -Data $null -AuditId ([string]$entry['auditId'])))
    return
  }

  $validation = Test-BrokerJob -Job $job -Policy $Policy -CallerSid ([string]$measured.Sid) -CallerPid ([int]$measured.ProcessId)

  if (-not $validation.Allowed) {
    $entry = New-BrokerAuditEntry -AuditId '' -RequestId $requestId -Operation $operation -Decision 'denied' -Code $validation.Code `
      -CallerSid ([string]$measured.Sid) -CallerUser ([string]$measured.User) -CallerPid ([int]$measured.ProcessId) `
      -Arguments $arguments -Result 'denied' -Detail $validation.Error -DurationMs ([int]((Get-Date) - $readStarted).TotalMilliseconds)
    [void](Write-BrokerAuditSafe -AuditPath $AuditPath -Entry $entry)
    Write-BrokerServerLine ('denied ' + $operation + ' from ' + $measured.Sid + ': ' + $validation.Code)
    [void](Send-BrokerResponse -Writer $writer -Response (New-BrokerResponse -RequestId $requestId -Ok $false -Operation $operation -Code $validation.Code -Error $validation.Error -Data $null -AuditId ([string]$entry['auditId'])))
    return
  }

  # Record the allowed decision before touching the system. If the audit write
  # fails, the operation does not run: no audit entry means no execution.
  $allowedEntry = New-BrokerAuditEntry -AuditId '' -RequestId $requestId -Operation $validation.Operation -Decision 'allowed' -Code 'ok' `
    -CallerSid ([string]$measured.Sid) -CallerUser ([string]$measured.User) -CallerPid ([int]$measured.ProcessId) `
    -Arguments $validation.Arguments -Result 'pending' -Detail '' -DurationMs ([int]((Get-Date) - $readStarted).TotalMilliseconds)
  if (-not (Write-BrokerAuditSafe -AuditPath $AuditPath -Entry $allowedEntry)) {
    [void](Send-BrokerResponse -Writer $writer -Response (New-BrokerResponse -RequestId $requestId -Ok $false -Operation $validation.Operation -Code 'audit-unavailable' -Error 'the audit log is not writable; the operation was not executed' -Data $null -AuditId ''))
    return
  }

  $executionStarted = Get-Date
  $data = $null
  $executionError = ''
  try {
    $data = Invoke-BrokerOperation -Operation $validation.Operation -Arguments $validation.Arguments -Policy $Policy
  } catch {
    $executionError = $_.Exception.Message
    if ([string]::IsNullOrWhiteSpace($executionError)) { $executionError = 'operation failed' }
    if ($executionError.Length -gt 500) { $executionError = $executionError.Substring(0, 500) + '...' }
  }
  $durationMs = [int]((Get-Date) - $executionStarted).TotalMilliseconds

  $resultEntry = New-BrokerAuditEntry -AuditId ([string]$allowedEntry['auditId']) -RequestId $requestId -Operation $validation.Operation -Decision 'result' `
    -Code $(if ($executionError -eq '') { 'ok' } else { 'execution-failed' }) `
    -CallerSid ([string]$measured.Sid) -CallerUser ([string]$measured.User) -CallerPid ([int]$measured.ProcessId) `
    -Arguments $validation.Arguments -Result $(if ($executionError -eq '') { 'ok' } else { 'failed' }) -Detail $executionError -DurationMs $durationMs
  [void](Write-BrokerAuditSafe -AuditPath $AuditPath -Entry $resultEntry)

  if ($executionError -ne '') {
    [void](Send-BrokerResponse -Writer $writer -Response (New-BrokerResponse -RequestId $requestId -Ok $false -Operation $validation.Operation -Code 'execution-failed' -Error $executionError -Data $null -AuditId ([string]$allowedEntry['auditId'])))
  } else {
    [void](Send-BrokerResponse -Writer $writer -Response (New-BrokerResponse -RequestId $requestId -Ok $true -Operation $validation.Operation -Code 'ok' -Error '' -Data $data -AuditId ([string]$allowedEntry['auditId'])))
  }
}

# --- main -------------------------------------------------------------------

$script:BrokerServerPolicyPath = $PolicyPath
$policy = $null
$pipeSecurity = $null
$server = $null

try {
  if ($DevelopmentMode.IsPresent) {
    if (Test-BrokerIsSystemUser) {
      throw 'DevelopmentMode refuses to run as SYSTEM; an installed broker must use the secured mode'
    }
    Write-BrokerServerLine 'WARNING: development mode; policy and install-directory ACL checks are disabled'
  }

  $policy = Read-BrokerPolicy -Path $PolicyPath
  Write-BrokerServerLine ('policy loaded: pipe=' + $policy.PipeName + ' callers=' + (@($policy.AllowedCallers) -join ',') + ' audit=' + $policy.AuditPath)

  if (-not $DevelopmentMode.IsPresent -and $policy.EnforceAcl) {
    $policyDirectory = Split-Path -Parent $policy.Path
    foreach ($target in @($policy.Path, $policyDirectory, $script:BrokerInstallDirectory)) {
      $check = Test-BrokerSecuredPath -Path $target
      if (-not $check.Ok) {
        throw ('refusing to run: ' + $target + ' is not administrator-only (' + $check.Reason + ')')
      }
    }
    foreach ($scriptFile in @(Get-ChildItem -LiteralPath $script:BrokerInstallDirectory -Filter '*.ps1' -File -ErrorAction SilentlyContinue)) {
      $check = Test-BrokerSecuredPath -Path $scriptFile.FullName
      if (-not $check.Ok) {
        throw ('refusing to run: ' + $scriptFile.FullName + ' is not administrator-only (' + $check.Reason + ')')
      }
    }
  } elseif (-not $DevelopmentMode.IsPresent -and -not $policy.EnforceAcl) {
    Write-BrokerServerLine 'WARNING: policy sets enforceAcl=false; ACL self-checks are disabled'
  }

  $auditDirectory = Split-Path -Parent $policy.AuditPath
  if (-not [string]::IsNullOrWhiteSpace($auditDirectory) -and -not (Test-Path -LiteralPath $auditDirectory)) {
    New-Item -ItemType Directory -Path $auditDirectory -Force | Out-Null
  }
  $startEntry = New-BrokerAuditEntry -AuditId '' -RequestId '' -Operation 'Broker' -Decision 'info' -Code 'broker-start' `
    -CallerSid '' -CallerUser '' -CallerPid 0 -Arguments ([ordered]@{ pipeName = $policy.PipeName; policyPath = $policy.Path; developmentMode = $DevelopmentMode.IsPresent }) `
    -Result 'started' -Detail '' -DurationMs 0
  Add-BrokerAuditEntry -AuditPath $policy.AuditPath -Entry $startEntry

  $pipeSecurity = New-BrokerPipeSecurity -Policy $policy
  $server = New-BrokerPipeServer -PipeName $policy.PipeName -PipeSecurity $pipeSecurity
  Write-BrokerServerLine ('listening on \\.\pipe\' + $policy.PipeName + ' as ' + (Get-BrokerCurrentUserName) + ' (' + (Get-BrokerCurrentUserSid) + ')')

  if (-not [string]::IsNullOrWhiteSpace($ReadyFile)) {
    Write-BrokerReadyFile -Path $ReadyFile -PipeName $policy.PipeName
  }

  $script:BrokerServerExitCode = $script:BrokerExitOk
  while ($true) {
    $server.WaitForConnection()
    try {
      Invoke-BrokerConnection -Pipe $server -Policy $policy -AuditPath $policy.AuditPath
    } catch {
      Write-BrokerServerLine ('connection error: ' + $_.Exception.Message)
    } finally {
      try { $server.Dispose() } catch { }
    }
    $server = New-BrokerPipeServer -PipeName $policy.PipeName -PipeSecurity $pipeSecurity
  }
} catch {
  Write-BrokerServerLine ('FATAL: ' + $_.Exception.Message)
  $script:BrokerServerExitCode = $script:BrokerExitRefused
} finally {
  if ($null -ne $server) {
    try { $server.Dispose() } catch { }
  }
}

exit $script:BrokerServerExitCode
