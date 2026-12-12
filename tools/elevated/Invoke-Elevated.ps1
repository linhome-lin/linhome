# Linhome elevated broker client for the normal (unprivileged) user.
#
# Builds one JSON job, connects to \\.\pipe\LinhomeElevated, verifies that the
# pipe owner is SYSTEM (a same-user squatter process cannot own a SYSTEM pipe
# object), sends the job, prints the JSON result and exits with a stable code.
#
# The client never elevates itself and never falls back to UAC. If the broker is
# absent it refuses with instructions; if the broker rejects the operation it
# prints the allowlist reason and exits 4.
#
# Examples:
#   .\Invoke-Elevated.ps1 -Operation ReadAudit -Arguments @{ tail = 20 }
#   .\Invoke-Elevated.ps1 -Operation RestartService -Arguments @{ name = 'Spooler' }
#   .\Invoke-Elevated.ps1 -Operation SetPowerSetting -Arguments @{ setting = 'sleep-ac'; value = 30 }
#   .\Invoke-Elevated.ps1 -Operation FormatVolume -Arguments @{ letter = 'E'; fileSystem = 'exFAT'; confirm = 'FORMAT E:' } -DryRun
#   $pw = Read-Host -AsSecureString 'VeraCrypt password'
#   .\Invoke-Elevated.ps1 -Operation MountVeraCrypt -Arguments @{ slot = 'vault' } -VeraCryptPassword $pw
#
# Windows PowerShell 5.1. This file stays ASCII so 5.1 reads it without a BOM.
#
# Exit codes: 0 success, 1 runtime/protocol failure, 2 usage error, 3 refused
# (broker absent or server identity mismatch), 4 denied by the broker allowlist,
# 5 the allowed operation failed.

[CmdletBinding()]
param(
  # Canonical operation name, exactly as listed in the broker policy.
  [Parameter(Mandatory = $true, Position = 0)]
  [string]$Operation,

  # Operation arguments. Unknown keys are rejected by the broker.
  [hashtable]$Arguments = @{},

  # VeraCrypt password for MountVeraCrypt only. Prefer a SecureString prompt over
  # a command line; the password travels to the broker over the local pipe and
  # is redacted from the audit preview.
  [securestring]$VeraCryptPassword,

  # Pipe name; must match the installed policy.
  [string]$PipeName = 'LinhomeElevated',

  # Connect deadline in seconds. A missing pipe name makes Connect wait for the
  # whole timeout, so this is deliberately short: an absent broker should fail
  # fast, not hang the caller for two minutes.
  [int]$ConnectTimeoutSeconds = 5,

  # Response deadline in seconds.
  [int]$TimeoutSeconds = 120,

  # Print the planned job and exit without contacting the broker.
  [switch]$DryRun,

  # Alias for -DryRun.
  [switch]$WhatIf,

  # Print the raw JSON response instead of a compact human summary.
  [switch]$Json,

  # Test/development only: accept a non-SYSTEM pipe owner. The broker test suite
  # runs an unprivileged host, so its client calls set this. Never use it with a
  # real installed broker: it re-enables pipe-squatting by another local process.
  [switch]$AllowNonSystemServer
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'

. (Join-Path $PSScriptRoot 'BrokerCommon.ps1')

$script:ClientExitCode = $script:BrokerExitRuntime
$script:ClientDryRun = ($DryRun.IsPresent -or $WhatIf.IsPresent)

function ConvertFrom-BrokerSecureString {
  param([securestring]$Value)
  if ($null -eq $Value) { return '' }
  $pointer = [System.Runtime.InteropServices.Marshal]::SecureStringToBSTR($Value)
  try {
    return [System.Runtime.InteropServices.Marshal]::PtrToStringBSTR($pointer)
  } finally {
    [System.Runtime.InteropServices.Marshal]::ZeroFreeBSTR($pointer)
  }
}

function Get-BrokerRedactedArguments {
  param([hashtable]$Table)
  $safe = [ordered]@{}
  foreach ($name in $Table.Keys) {
    if ([string]$name -match '(?i)^(password|passphrase|secret|token|keyfile|key)$') {
      $safe[[string]$name] = '<redacted>'
    } else {
      $safe[[string]$name] = $Table[$name]
    }
  }
  return $safe
}

function Write-BrokerClientJobSummary {
  param([string]$OperationName, [hashtable]$Table)
  $safe = Get-BrokerRedactedArguments -Table $Table
  Write-Host ('Operation:  ' + $OperationName)
  Write-Host ('Arguments:  ' + (ConvertTo-BrokerJsonLine $safe))
}

function Connect-BrokerPipe {
  param([string]$Name, [int]$Timeout)
  $client = New-Object System.IO.Pipes.NamedPipeClientStream('.', $Name, [System.IO.Pipes.PipeDirection]::InOut)
  try {
    $client.Connect([int]($Timeout * 1000))
  } catch {
    $client.Dispose()
    throw
  }
  return $client
}

function Send-BrokerJob {
  param($Client, [string]$JobLine)
  $writer = New-Object System.IO.StreamWriter($Client, $script:BrokerUtf8, 4096, $true)
  $writer.AutoFlush = $true
  try {
    $writer.WriteLine($JobLine)
    $writer.Flush()
  } finally {
    try { $writer.Dispose() } catch { }
  }
}

function Receive-BrokerResponse {
  param($Client, [int]$Timeout)
  $reader = New-Object System.IO.StreamReader($Client, $script:BrokerUtf8, $false, 4096, $true)
  try {
    $readTask = $reader.ReadLineAsync()
    if (-not $readTask.Wait([int]($Timeout * 1000))) {
      throw 'the broker did not answer in time'
    }
    $line = $readTask.Result
  } finally {
    try { $reader.Dispose() } catch { }
  }
  if ($null -eq $line) { throw 'the broker closed the pipe without a response' }
  if ($script:BrokerUtf8.GetByteCount($line) -gt $script:BrokerMaxResponseBytes) {
    throw 'the broker response is larger than the client limit'
  }
  try {
    $response = ConvertFrom-Json -InputObject $line -ErrorAction Stop
  } catch {
    throw ('the broker response is not valid JSON: ' + $_.Exception.Message)
  }
  if ($null -eq $response -or $response -isnot [pscustomobject]) {
    throw 'the broker response must be a JSON object'
  }
  return $response
}

function Write-BrokerClientResponse {
  param($Response, [string]$OperationName, [bool]$AsJson)

  if ($AsJson) {
    Write-Output (ConvertTo-BrokerJsonLine $Response)
    return
  }

  $ok = [bool]$Response.ok
  $code = [string]$Response.code
  if (-not $ok) {
    Write-Host ('DENIED (' + $code + '): ' + [string]$Response.error)
    return
  }
  if ($OperationName -eq 'ReadAudit') {
    $data = $Response.data
    if ($null -ne $data -and $null -ne $data.PSObject.Properties['lines']) {
      $lines = @($data.lines)
      Write-Host ('Audit: ' + [string]$data.path + ' (last ' + [string]$data.returned + ' lines, requested ' + [string]$data.requestedTail + ')')
      foreach ($auditLine in $lines) { Write-Output ([string]$auditLine) }
    } else {
      Write-Host 'OK: ReadAudit returned no data'
    }
    return
  }
  Write-Host ('OK: ' + $OperationName + ' (request ' + [string]$Response.id + ', audit ' + [string]$Response.auditId + ')')
  $data = $Response.data
  if ($null -ne $data) {
    foreach ($property in $data.PSObject.Properties) {
      Write-Host ('  ' + $property.Name + ': ' + [string]$property.Value)
    }
  }
}

# --- main -------------------------------------------------------------------

try {
  if ($PipeName -notmatch '^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$') {
    Write-Host 'usage: PipeName must be a plain pipe name without path separators' -ForegroundColor Red
    exit $script:BrokerExitUsage
  }

  if ($null -ne $VeraCryptPassword) {
    if ($Operation -ne 'MountVeraCrypt') {
      Write-Host 'usage: -VeraCryptPassword is only valid with -Operation MountVeraCrypt' -ForegroundColor Red
      exit $script:BrokerExitUsage
    }
    if ($Arguments.ContainsKey('password')) {
      Write-Host 'usage: pass the password either in -Arguments or in -VeraCryptPassword, not both' -ForegroundColor Red
      exit $script:BrokerExitUsage
    }
    $Arguments['password'] = ConvertFrom-BrokerSecureString $VeraCryptPassword
  }

  $encrypted = [ordered]@{
    protocol  = $script:BrokerProtocolVersion
    id        = [guid]::NewGuid().ToString()
    operation = $Operation
    arguments = $Arguments
    client    = [ordered]@{
      sid            = (Get-BrokerCurrentUserSid)
      pid            = $PID
      user           = [Environment]::UserName
      machine        = [Environment]::MachineName
      requestedAtUtc = [DateTime]::UtcNow.ToString('o')
    }
  }
  $jobLine = ConvertTo-BrokerJsonLine $encrypted

  # Local shape validation uses the same validator as the broker, but without a
  # policy, so policy-membership checks happen only on the broker.
  $parsed = ConvertFrom-BrokerJobJson -Line $jobLine -MaxBytes 1048576
  if (-not $parsed.Ok) {
    Write-Host ('local validation failed: ' + $parsed.Error) -ForegroundColor Red
    exit $script:BrokerExitUsage
  }
  $localValidation = Test-BrokerJob -Job $parsed.Job -Policy $null -CallerSid $null -CallerPid 0
  if (-not $localValidation.Allowed) {
    Write-Host ('DENIED before contacting the broker (' + $localValidation.Code + '): ' + $localValidation.Error) -ForegroundColor Red
    exit $script:BrokerExitDenied
  }

  if ($script:ClientDryRun) {
    Write-Host 'DRY RUN: no broker call was made and no privileged operation will run.'
    Write-BrokerClientJobSummary -OperationName $Operation -Table $Arguments
    $display = [ordered]@{
      protocol  = $script:BrokerProtocolVersion
      operation = $Operation
      arguments = (Get-BrokerRedactedArguments -Table $Arguments)
      client    = $encrypted['client']
    }
    Write-Host 'Job the broker would receive (password redacted):'
    Write-Host (ConvertTo-BrokerJsonLine $display)
    Write-Host 'Local shape validation: PASS. The broker still enforces the policy allowlist.'
    exit $script:BrokerExitOk
  }

  try {
    $pipeClient = Connect-BrokerPipe -Name $PipeName -Timeout $ConnectTimeoutSeconds
  } catch {
    Write-Host ('ELEVATED BROKER UNAVAILABLE: cannot connect to \\.\pipe\' + $PipeName) -ForegroundColor Red
    Write-Host ('  Reason: ' + $_.Exception.Message)
    Write-Host '  The broker is not installed, not running, or busy with another job. An administrator installs it once with:'
    Write-Host '    powershell.exe -NoProfile -ExecutionPolicy Bypass -File tools\elevated\Install-Broker.ps1'
    Write-Host '  No UAC fallback was attempted and no job was sent.'
    exit $script:BrokerExitRefused
  }

  try {
    $pipeOwner = Get-BrokerPipeOwnerSid -PipeHandle $pipeClient.SafePipeHandle.DangerousGetHandle()
    if (-not $pipeOwner.Ok -or [string]::IsNullOrEmpty($pipeOwner.Sid)) {
      $pipeClient.Dispose()
      Write-Host 'REFUSING TO SEND THE JOB: the pipe owner could not be verified.' -ForegroundColor Red
      exit $script:BrokerExitRefused
    }
    if ($pipeOwner.Sid -ne $script:BrokerSystemSid) {
      if (-not $AllowNonSystemServer.IsPresent) {
        $pipeClient.Dispose()
        Write-Host ('REFUSING TO SEND THE JOB: pipe owner is ' + $pipeOwner.Sid + ', not SYSTEM.') -ForegroundColor Red
        Write-Host '  A non-SYSTEM process may be squatting on the broker pipe name.' -ForegroundColor Red
        Write-Host '  Install or restart the broker with admin rights, then retry. The test suite uses -AllowNonSystemServer.' -ForegroundColor Red
        exit $script:BrokerExitRefused
      }
      Write-Host ('WARNING: pipe owner is ' + $pipeOwner.Sid + ' (non-SYSTEM); continuing because -AllowNonSystemServer was set.') -ForegroundColor Yellow
    }
    Send-BrokerJob -Client $pipeClient -JobLine $jobLine
    $response = Receive-BrokerResponse -Client $pipeClient -Timeout $TimeoutSeconds
  } finally {
    try { $pipeClient.Dispose() } catch { }
  }

  Write-BrokerClientResponse -Response $response -OperationName $Operation -AsJson $Json.IsPresent

  if ([bool]$response.ok) {
    $script:ClientExitCode = $script:BrokerExitOk
  } elseif ([string]$response.code -eq 'execution-failed') {
    $script:ClientExitCode = $script:BrokerExitExecution
  } else {
    $script:ClientExitCode = $script:BrokerExitDenied
  }
} catch {
  Write-Host ('CLIENT ERROR: ' + $_.Exception.Message) -ForegroundColor Red
  if ($_.ScriptStackTrace) { Write-Host $_.ScriptStackTrace -ForegroundColor DarkYellow }
  $script:ClientExitCode = $script:BrokerExitRuntime
}

exit $script:ClientExitCode
