# Stop only the external test subjects the bench itself started.
#
# A subject is identified by a PID file written by New-TestHome.ps1 or
# Invoke-ModelProbes.ps1. Before any kill this script re-checks the live process:
# the PID must still exist, its start time must match the recorded one, its command
# line must contain the recorded marker token, and neither the record nor the
# command line may name the live Harness home. A process that fails any check is
# reported and left running. There is no flag that bypasses these checks.
#
# Exit codes: 0 stopped (or already gone), 1 usage or I/O failure, 2 a target was
# refused as unsafe to kill.

[CmdletBinding()]
param(
  # One or more PID files. Accepts a directory that contains *.pid.json files.
  [string[]]$PidFile,

  # Scan this run directory with -All.
  [string]$RunDir,

  # Stop every *.pid.json file under -RunDir. Each record is still validated.
  [switch]$All,

  # Seconds to wait for each process tree to disappear.
  [int]$TimeoutSeconds = 15,

  # Validate and print what would be stopped, without stopping anything.
  [switch]$DryRun,

  # Keep the PID files after a successful stop (default removes them).
  [switch]$KeepPidFile
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'

. (Join-Path $PSScriptRoot 'BenchCommon.ps1')

$script:ExitOk = 0
$script:ExitFailure = 1
$script:ExitRefusal = 2

function Write-Line {
  param([string]$Text)
  Write-Output $Text
}

function ConvertFrom-BenchIsoTime {
  param([string]$Value)
  if ([string]::IsNullOrWhiteSpace($Value)) { return $null }
  try {
    $parsed = [DateTime]::Parse($Value, [System.Globalization.CultureInfo]::InvariantCulture,
      [System.Globalization.DateTimeStyles]::RoundtripKind)
    return $parsed.ToUniversalTime()
  } catch {
    return $null
  }
}

# Validate one PID record against the live process it names.
# Returns @{ Safe = bool; Reason = string; Record = object; ProcessInfo = object; Action = 'stop'|'gone' }
function Get-StopTarget {
  param([string]$Path)
  $target = [ordered]@{
    Path = $Path
    Safe = $false
    Action = 'refuse'
    Reason = ''
    Record = $null
    ProcessInfo = $null
  }
  if (-not (Test-Path -LiteralPath $Path -PathType Leaf)) {
    $target.Reason = 'PID file does not exist'
    return [pscustomobject]$target
  }
  try {
    $record = Read-BenchJsonFile $Path
  } catch {
    $target.Reason = 'PID file is not readable JSON: ' + $_.Exception.Message
    return [pscustomobject]$target
  }
  $target.Record = $record
  $kind = Get-BenchProperty $record 'kind'
  $version = Get-BenchProperty $record 'schemaVersion' 0
  if ($kind -ne $script:BenchPidKind -or [int]$version -ne $script:BenchSchemaVersion) {
    $target.Reason = 'not a bench subject PID record (kind/schema mismatch)'
    return [pscustomobject]$target
  }
  $testHome = [string](Get-BenchProperty $record 'testHome')
  if (-not [string]::IsNullOrWhiteSpace($testHome)) {
    try {
      [void](Assert-BenchIsolatedPath $testHome 'recorded test home')
    } catch {
      $target.Reason = 'refusing a record that names a live Harness root: ' + $_.Exception.Message
      return [pscustomobject]$target
    }
  }
  $marker = [string](Get-BenchProperty $record 'markerToken')
  if ([string]::IsNullOrWhiteSpace($marker)) {
    $target.Reason = 'record carries no command-line marker token'
    return [pscustomobject]$target
  }
  $pidValue = Get-BenchProperty $record 'pid'
  if ($null -eq $pidValue) {
    $target.Reason = 'record carries no pid'
    return [pscustomobject]$target
  }
  $processId = 0
  if (-not [int]::TryParse([string]$pidValue, [ref]$processId) -or $processId -le 4) {
    $target.Reason = 'record carries an invalid pid'
    return [pscustomobject]$target
  }
  $info = Get-BenchProcessInfo -ProcessId $processId
  $target.ProcessInfo = $info
  if (-not $info.exists) {
    $target.Safe = $true
    $target.Action = 'gone'
    $target.Reason = 'process is already gone'
    return [pscustomobject]$target
  }
  if ([string]::IsNullOrWhiteSpace($info.commandLine)) {
    $target.Reason = 'live process command line is unreadable; cannot prove it is a bench subject'
    return [pscustomobject]$target
  }
  $recordedStart = ConvertFrom-BenchIsoTime ([string](Get-BenchProperty $record 'processStartTimeUtc'))
  $liveStart = ConvertFrom-BenchIsoTime ([string]$info.creationDateUtc)
  if ($null -eq $recordedStart -or $null -eq $liveStart) {
    $target.Reason = 'cannot compare the recorded and live process start times'
    return [pscustomobject]$target
  }
  if ([math]::Abs(($liveStart - $recordedStart).TotalSeconds) -gt 3) {
    $target.Reason = 'pid was reused by another process (start time differs)'
    return [pscustomobject]$target
  }
  if ($info.commandLine.IndexOf($marker, [System.StringComparison]::OrdinalIgnoreCase) -lt 0) {
    $target.Reason = 'live process command line does not contain the recorded marker token'
    return [pscustomobject]$target
  }
  $liveHome = Get-BenchLiveDshHome
  if ($info.commandLine.IndexOf($liveHome, [System.StringComparison]::OrdinalIgnoreCase) -ge 0) {
    $target.Reason = 'live process command line names the live Harness home'
    return [pscustomobject]$target
  }
  $target.Safe = $true
  $target.Action = 'stop'
  return [pscustomobject]$target
}

# --- main -------------------------------------------------------------------

$pidPaths = New-Object System.Collections.Generic.List[string]
if ($null -ne $PidFile) {
  foreach ($candidate in $PidFile) {
    if ([string]::IsNullOrWhiteSpace($candidate)) { continue }
    if (Test-Path -LiteralPath $candidate -PathType Container) {
      $found = @(Get-ChildItem -LiteralPath $candidate -Filter '*.pid.json' -File -ErrorAction SilentlyContinue)
      if ($found.Count -eq 0) {
        [Console]::Error.WriteLine('bench-stop: no *.pid.json files under "' + $candidate + '"')
        exit $script:ExitFailure
      }
      foreach ($file in $found) { if (-not $pidPaths.Contains($file.FullName)) { $pidPaths.Add($file.FullName) } }
    } else {
      if (-not $pidPaths.Contains([System.IO.Path]::GetFullPath($candidate))) {
        $pidPaths.Add([System.IO.Path]::GetFullPath($candidate))
      }
    }
  }
}
if ($All -or -not [string]::IsNullOrWhiteSpace($RunDir)) {
  $scanDir = $RunDir
  if ([string]::IsNullOrWhiteSpace($scanDir)) {
    [Console]::Error.WriteLine('bench-stop: -All requires -RunDir')
    exit $script:ExitFailure
  }
  if (-not (Test-Path -LiteralPath $scanDir -PathType Container)) {
    [Console]::Error.WriteLine('bench-stop: run directory not found: ' + $scanDir)
    exit $script:ExitFailure
  }
  $found = @(Get-ChildItem -LiteralPath $scanDir -Filter '*.pid.json' -File -ErrorAction SilentlyContinue)
  foreach ($file in $found) { if (-not $pidPaths.Contains($file.FullName)) { $pidPaths.Add($file.FullName) } }
}
if ($pidPaths.Count -eq 0) {
  Write-Line 'bench-stop: nothing to stop'
  exit $script:ExitOk
}

$refused = 0
$stopped = 0
$gone = 0
$failed = 0
foreach ($path in $pidPaths) {
  $target = Get-StopTarget -Path $path
  $subjectLabel = 'record ' + (Split-Path -Leaf $path)
  if ($null -ne $target.Record) {
    $subjectId = Get-BenchProperty $target.Record 'subjectId'
    if (-not [string]::IsNullOrWhiteSpace([string]$subjectId)) { $subjectLabel = [string]$subjectId }
  }
  if (-not $target.Safe) {
    $refused += 1
    Write-Output ('REFUSED ' + $subjectLabel + ' [' + $path + ']: ' + $target.Reason)
    continue
  }
  if ($target.Action -eq 'gone') {
    $gone += 1
    Write-Output ('GONE    ' + $subjectLabel + ' pid=' + $target.ProcessInfo.processId + ' (already exited)')
    if (-not $DryRun -and -not $KeepPidFile) {
      Remove-Item -LiteralPath $path -Force -ErrorAction SilentlyContinue
    }
    continue
  }
  if ($DryRun) {
    $stopped += 1
    Write-Output ('WOULD STOP ' + $subjectLabel + ' pid=' + $target.ProcessInfo.processId)
    continue
  }
  $ok = Stop-BenchProcessTree -ProcessId ([int]$target.ProcessInfo.processId) -TimeoutSeconds $TimeoutSeconds
  if ($ok) {
    $stopped += 1
    Write-Output ('STOPPED ' + $subjectLabel + ' pid=' + $target.ProcessInfo.processId)
    if (-not $KeepPidFile) {
      Remove-Item -LiteralPath $path -Force -ErrorAction SilentlyContinue
    }
  } else {
    $failed += 1
    [Console]::Error.WriteLine('bench-stop: process ' + $target.ProcessInfo.processId +
      ' did not exit within ' + $TimeoutSeconds + ' seconds')
  }
}

if ($failed -gt 0) { exit $script:ExitFailure }
if ($refused -gt 0) {
  [Console]::Error.WriteLine('bench-stop: refused ' + $refused + ' record(s); those processes were left running')
  exit $script:ExitRefusal
}
exit $script:ExitOk
