# Stop only the llama-server process recorded by Start-LocalRuntime.ps1.
#
# The PID record is re-validated before any kill: the process must be alive, its
# command line must name llama-server and the recorded model path, and its start
# time must match the record within five seconds. A stale record (process
# already gone) is reported, not treated as a live server.
#
# Exit codes: 0 stopped or already stopped, 1 runtime failure, 2 usage,
# 3 record not found, 4 safety refusal.

[CmdletBinding()]
param(
    [string]$PidFile = '',
    [string]$RunRoot = '',
    [switch]$Json
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'

. (Join-Path $PSScriptRoot 'LocalRuntimeCommon.ps1')

try {
  if ([string]::IsNullOrWhiteSpace($RunRoot)) {
    $RunRoot = Join-Path (Get-LocalRuntimeCacheRoot) 'run'
  }

  if ([string]::IsNullOrWhiteSpace($PidFile)) {
    $latest = Join-Path $RunRoot 'latest.json'
    if (-not (Test-Path -LiteralPath $latest)) {
      throw ('local-runtime: no PID record found at {0}; pass -PidFile' -f $latest)
    }
    $PidFile = $latest
  }
  $PidFile = [System.IO.Path]::GetFullPath($PidFile)
  if (-not (Test-Path -LiteralPath $PidFile)) {
    throw ('local-runtime: PID record does not exist: {0}' -f $PidFile)
  }
  $record = [System.IO.File]::ReadAllText($PidFile) | ConvertFrom-Json

  $result = Stop-LocalRuntimeOwnedProcess -Record $record
  $port = [int](Get-LocalRuntimeProperty -Object $record -Name 'port' -Default 0)
  $portFree = $true
  if ($port -gt 0) {
    $portFree = Test-LocalRuntimePortFree -Port $port
  }

  if ($result.Stopped) {
    $latest = Join-Path $RunRoot 'latest.json'
    if (Test-Path -LiteralPath $latest) {
      try {
        $latestRecord = [System.IO.File]::ReadAllText($latest) | ConvertFrom-Json
        if ([int](Get-LocalRuntimeProperty -Object $latestRecord -Name 'pid' -Default 0) -eq $result.Pid) {
          Remove-Item -LiteralPath $latest -Force
        }
      } catch {
        # A malformed latest record is not a reason to fail a completed stop.
      }
    }
  }

  if ($Json) {
    Write-LocalRuntimeJson -Object ([pscustomobject]@{
      pid        = $result.Pid
      stopped    = $result.Stopped
      reason     = $result.Reason
      port       = $port
      portFree   = $portFree
      recordPath = $PidFile
    })
  } else {
    Write-Host ('PID        : {0}' -f $result.Pid)
    Write-Host ('REASON     : {0}' -f $result.Reason)
    Write-Host ('PORT       : {0} ({1})' -f $port, $(if ($portFree) { 'free' } else { 'still bound' }))
    Write-Host ('RESULT     : {0}' -f $(if ($result.Stopped) { 'STOPPED' } else { 'ALREADY-STOPPED' }))
  }
  exit 0
} catch {
  $message = $_.Exception.Message
  Write-Error ('local-runtime stop: {0}' -f $message) -ErrorAction Continue
  switch -Regex ($message) {
    'refusing|live home' { exit 4 }
    'no PID record|does not exist|no PID' { exit 3 }
    default { exit 1 }
  }
}
