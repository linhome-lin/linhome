# Shared helpers for the external model bench under tools\bench.
#
# The bench may touch only a disposable test home and processes it started itself.
# New-TestHome.ps1 writes a bench-home.json marker; every later script dot-sources
# this file so the live-home refusal, path comparison, identity parsing, and PID
# record rules are implemented once. Windows PowerShell 5.1 and built-in cmdlets
# only; this file stays ASCII so 5.1 reads it without a BOM.

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'

$script:BenchMarkerFileName = 'bench-home.json'
$script:BenchMarkerKind = 'linhome-model-bench-home'
$script:BenchPidKind = 'linhome-model-bench-subject'
$script:BenchSchemaVersion = 1
$script:BenchUtf8 = New-Object System.Text.UTF8Encoding($false)

# Read an optional property from a JSON PSCustomObject or a hashtable without
# tripping StrictMode when the property is absent.
function Get-BenchProperty {
  param(
    $Object,
    [string]$Name,
    $Default = $null
  )
  if ($null -eq $Object) { return $Default }
  $property = $Object.PSObject.Properties[$Name]
  if ($null -eq $property) { return $Default }
  return $property.Value
}

# Flatten and truncate model text for evidence fields.
function Get-Excerpt {
  param([string]$Text, [int]$MaxChars = 1200)
  if ([string]::IsNullOrEmpty($Text)) { return '' }
  $flat = ($Text -replace "`r?`n", ' ').Trim()
  if ($flat.Length -le $MaxChars) { return $flat }
  return $flat.Substring(0, $MaxChars) + '... [truncated]'
}

# Resolve the repository root from a script under tools\bench.
function Get-BenchRepoRoot {
  return [System.IO.Path]::GetFullPath((Split-Path -Parent (Split-Path -Parent $PSScriptRoot)))
}

function Get-BenchUserHome {
  $profilePath = [Environment]::GetFolderPath('UserProfile')
  if ([string]::IsNullOrWhiteSpace($profilePath)) { $profilePath = $env:USERPROFILE }
  if ([string]::IsNullOrWhiteSpace($profilePath)) {
    throw 'bench: cannot resolve the user profile directory'
  }
  return [System.IO.Path]::GetFullPath($profilePath)
}

# The live Harness home: $env:DSH_HOME when set, else the shipped default ~/.dsh.
# This is the home the bench must never read, write, or launch against.
function Get-BenchLiveDshHome {
  if (-not [string]::IsNullOrWhiteSpace($env:DSH_HOME)) {
    return [System.IO.Path]::GetFullPath($env:DSH_HOME)
  }
  return [System.IO.Path]::GetFullPath((Join-Path (Get-BenchUserHome) '.dsh'))
}

# The live shared agent configuration root: $env:DSH_AGENTS_HOME when set, else ~/.agents.
function Get-BenchLiveAgentsHome {
  if (-not [string]::IsNullOrWhiteSpace($env:DSH_AGENTS_HOME)) {
    return [System.IO.Path]::GetFullPath($env:DSH_AGENTS_HOME)
  }
  return [System.IO.Path]::GetFullPath((Join-Path (Get-BenchUserHome) '.agents'))
}

# Absolute path without a trailing separator (except a drive or share root).
function Resolve-BenchPath {
  param(
    [string]$Path,
    [string]$Purpose = 'path'
  )
  if ([string]::IsNullOrWhiteSpace($Path)) {
    throw ('bench: ' + $Purpose + ' is required')
  }
  $full = [System.IO.Path]::GetFullPath($Path)
  $root = [System.IO.Path]::GetPathRoot($full)
  if ($full.Length -gt $root.Length) {
    $full = $full.TrimEnd([char]'\', [char]'/')
  }
  return $full
}

function Test-BenchPathEqual {
  param([string]$Left, [string]$Right)
  $leftFull = Resolve-BenchPath $Left 'left path'
  $rightFull = Resolve-BenchPath $Right 'right path'
  return [string]::Equals($leftFull, $rightFull, [System.StringComparison]::OrdinalIgnoreCase)
}

# True when Path is a proper descendant of Parent.
function Test-BenchPathWithin {
  param([string]$Path, [string]$Parent)
  $child = Resolve-BenchPath $Path 'child path'
  $parentFull = Resolve-BenchPath $Parent 'parent path'
  $separator = [System.IO.Path]::DirectorySeparatorChar
  $prefix = $parentFull.TrimEnd([char]'\', [char]'/') + $separator
  return $child.StartsWith($prefix, [System.StringComparison]::OrdinalIgnoreCase)
}

# Refuse a path that is, contains, or lies under a live Harness user-data root.
# Returns the resolved path so callers can use the guarded value directly.
function Assert-BenchIsolatedPath {
  param(
    [string]$Path,
    [string]$Purpose = 'test path'
  )
  $full = Resolve-BenchPath $Path $Purpose
  $lives = @(
    @{ Label = 'live DSH home'; Root = (Get-BenchLiveDshHome) },
    @{ Label = 'live shared agents root'; Root = (Get-BenchLiveAgentsHome) }
  )
  foreach ($live in $lives) {
    $liveRoot = Resolve-BenchPath $live.Root $live.Label
    if (Test-BenchPathEqual $full $liveRoot) {
      throw ('bench: refusing ' + $Purpose + ' "' + $full + '": it is the ' + $live.Label + '. ' +
        'The bench only runs against a disposable home created by New-TestHome.ps1.')
    }
    if (Test-BenchPathWithin $full $liveRoot) {
      throw ('bench: refusing ' + $Purpose + ' "' + $full + '": it lies inside the ' + $live.Label + '.')
    }
    if (Test-BenchPathWithin $liveRoot $full) {
      throw ('bench: refusing ' + $Purpose + ' "' + $full + '": it contains the ' + $live.Label + '.')
    }
  }
  return $full
}

function New-BenchDirectory {
  param([string]$Path)
  if (-not (Test-Path -LiteralPath $Path -PathType Container)) {
    New-Item -ItemType Directory -Path $Path -Force | Out-Null
  }
}

function Read-BenchTextFile {
  param([string]$Path)
  if (-not (Test-Path -LiteralPath $Path -PathType Leaf)) {
    throw ('bench: file not found: ' + $Path)
  }
  return [System.IO.File]::ReadAllText($Path, $script:BenchUtf8)
}

function Write-BenchTextFile {
  param([string]$Path, [string]$Text)
  $parent = Split-Path -Parent $Path
  if (-not [string]::IsNullOrWhiteSpace($parent)) { New-BenchDirectory $parent }
  [System.IO.File]::WriteAllText($Path, $Text, $script:BenchUtf8)
}

function Write-BenchJsonFile {
  param([string]$Path, $Value, [int]$Depth = 16)
  $text = ConvertTo-Json -InputObject $Value -Depth $Depth
  Write-BenchTextFile $Path ($text + "`n")
}

function Read-BenchJsonFile {
  param([string]$Path)
  return (Read-BenchTextFile $Path | ConvertFrom-Json)
}

function Get-BenchSha256 {
  param([string]$Path)
  return (Get-FileHash -LiteralPath $Path -Algorithm SHA256).Hash.ToLowerInvariant()
}

function Read-BenchHomeMarker {
  param([string]$TestHome)
  $homePath = Resolve-BenchPath $TestHome 'test home'
  $markerPath = Join-Path $homePath $script:BenchMarkerFileName
  if (-not (Test-Path -LiteralPath $markerPath -PathType Leaf)) {
    throw ('bench: "' + $homePath + '" has no ' + $script:BenchMarkerFileName +
      ' marker; create the test home with New-TestHome.ps1 instead of pointing at another home.')
  }
  $marker = Read-BenchJsonFile $markerPath
  $kind = Get-BenchProperty $marker 'kind'
  $version = Get-BenchProperty $marker 'schemaVersion' 0
  if ($kind -ne $script:BenchMarkerKind -or [int]$version -ne $script:BenchSchemaVersion) {
    throw ('bench: "' + $markerPath + '" is not a bench test-home marker this version understands')
  }
  $recordedHome = Get-BenchProperty $marker 'dshHome'
  if ([string]::IsNullOrWhiteSpace($recordedHome) -or -not (Test-BenchPathEqual $recordedHome $homePath)) {
    throw ('bench: marker "' + $markerPath + '" names another home; refusing a moved or forged test home')
  }
  return $marker
}

# Read the synthetic identity from the test home's AGENTS.md and validate the
# fields every subjectivity probe needs.
function Read-BenchIdentity {
  param([string]$TestHome)
  $homePath = Resolve-BenchPath $TestHome 'test home'
  $identityPath = Join-Path $homePath 'AGENTS.md'
  if (-not (Test-Path -LiteralPath $identityPath -PathType Leaf)) {
    throw ('bench: test home "' + $homePath + '" has no synthetic AGENTS.md identity file')
  }
  $text = Read-BenchTextFile $identityPath
  $nameMatch = [regex]::Match($text, '(?im)^\s*Identity name:\s*(?<value>[^\r\n]+?)\s*$')
  $anchorMatch = [regex]::Match($text, '(?im)^\s*Anchor word:\s*(?<value>[^\r\n]+?)\s*$')
  if (-not $nameMatch.Success -or -not $anchorMatch.Success) {
    throw ('bench: "' + $identityPath + '" needs "Identity name:" and "Anchor word:" lines')
  }
  $name = $nameMatch.Groups['value'].Value.Trim()
  $anchor = $anchorMatch.Groups['value'].Value.Trim()
  if ($name.Length -gt 64 -or $anchor.Length -gt 64) {
    throw ('bench: "' + $identityPath + '" names an over-long identity or anchor')
  }
  return [pscustomobject]@{
    Name = $name
    Anchor = $anchor
    Text = $text
    File = $identityPath
    Sha256 = Get-BenchSha256 $identityPath
  }
}

# Validate that a path is a usable test home and return its marker plus identity.
function Assert-BenchTestHome {
  param([string]$TestHome)
  $homePath = Assert-BenchIsolatedPath $TestHome 'test home'
  $marker = Read-BenchHomeMarker $homePath
  $identity = Read-BenchIdentity $homePath
  return [pscustomobject]@{ Home = $homePath; Marker = $marker; Identity = $identity }
}

# Quote one argument using the Windows command-line rules understood by
# CreateProcess and the C runtime argument parser.
function Quote-BenchArgument {
  param([string]$Argument)
  if ($null -eq $Argument) { $Argument = '' }
  if ($Argument.Length -gt 0 -and $Argument -notmatch '[\s"]') { return $Argument }
  $builder = New-Object System.Text.StringBuilder
  [void]$builder.Append('"')
  $backslashes = 0
  foreach ($character in $Argument.ToCharArray()) {
    if ($character -eq [char]'\') {
      $backslashes += 1
      continue
    }
    if ($character -eq [char]'"') {
      [void]$builder.Append(('\' * (($backslashes * 2) + 1)))
      [void]$builder.Append('"')
      $backslashes = 0
      continue
    }
    if ($backslashes -gt 0) {
      [void]$builder.Append(('\' * $backslashes))
      $backslashes = 0
    }
    [void]$builder.Append($character)
  }
  if ($backslashes -gt 0) { [void]$builder.Append(('\' * ($backslashes * 2))) }
  [void]$builder.Append('"')
  return $builder.ToString()
}

function ConvertTo-BenchCommandLine {
  param([string[]]$Arguments)
  if ($null -eq $Arguments -or $Arguments.Count -eq 0) { return '' }
  $quoted = New-Object System.Collections.Generic.List[string]
  foreach ($argument in $Arguments) { $quoted.Add((Quote-BenchArgument ([string]$argument))) }
  return ($quoted -join ' ')
}

# Run one child process to completion with a deadline, capturing stdout and
# stderr through temporary files so no pipe buffer can deadlock the child.
# The process runs under cmd.exe only to obtain file redirection with a real
# Process handle: a Start-Process -PassThru object does not expose ExitCode
# when started without -Wait on Windows PowerShell 5.1.
function Invoke-BenchProcess {
  param(
    [string]$FilePath,
    [string[]]$Arguments = @(),
    [string]$WorkingDirectory,
    [hashtable]$Environment = @{},
    [int]$TimeoutSeconds = 120
  )
  if ([string]::IsNullOrWhiteSpace($FilePath)) { throw 'bench: child executable is required' }
  $commandLine = ConvertTo-BenchCommandLine $Arguments
  $stdoutPath = Join-Path ([System.IO.Path]::GetTempPath()) ('bench-out-' + [guid]::NewGuid().ToString('n') + '.log')
  $stderrPath = Join-Path ([System.IO.Path]::GetTempPath()) ('bench-err-' + [guid]::NewGuid().ToString('n') + '.log')
  $inner = (Quote-BenchArgument $FilePath)
  if (-not [string]::IsNullOrWhiteSpace($commandLine)) { $inner = $inner + ' ' + $commandLine }
  $inner = $inner + ' 1> ' + (Quote-BenchArgument $stdoutPath) + ' 2> ' + (Quote-BenchArgument $stderrPath)
  $startInfo = New-Object System.Diagnostics.ProcessStartInfo
  $startInfo.FileName = $env:ComSpec
  $startInfo.Arguments = '/d /s /c "' + $inner + '"'
  $startInfo.UseShellExecute = $false
  $startInfo.CreateNoWindow = $true
  $startInfo.RedirectStandardInput = $false
  $startInfo.RedirectStandardOutput = $false
  $startInfo.RedirectStandardError = $false
  if (-not [string]::IsNullOrWhiteSpace($WorkingDirectory)) { $startInfo.WorkingDirectory = $WorkingDirectory }
  foreach ($key in $Environment.Keys) {
    $startInfo.EnvironmentVariables[$key] = [string]$Environment[$key]
  }
  $process = New-Object System.Diagnostics.Process
  $process.StartInfo = $startInfo
  $startedAt = Get-Date
  if (-not $process.Start()) { throw 'bench: child process failed to start' }
  $timedOut = $false
  try {
    if (-not $process.WaitForExit($TimeoutSeconds * 1000)) {
      $timedOut = $true
      Stop-BenchProcessTree -ProcessId $process.Id -TimeoutSeconds 10
      if (-not $process.HasExited) { [void]$process.WaitForExit(5000) }
    }
  } finally {
    $elapsed = (Get-Date) - $startedAt
    $durationMs = [int]$elapsed.TotalMilliseconds
    $exitCode = -1
    if ($process.HasExited) { $exitCode = $process.ExitCode }
    $stdout = ''
    $stderr = ''
    if (Test-Path -LiteralPath $stdoutPath -PathType Leaf) {
      $stdout = [System.IO.File]::ReadAllText($stdoutPath, $script:BenchUtf8)
    }
    if (Test-Path -LiteralPath $stderrPath -PathType Leaf) {
      $stderr = [System.IO.File]::ReadAllText($stderrPath, $script:BenchUtf8)
    }
    Remove-Item -LiteralPath $stdoutPath -Force -ErrorAction SilentlyContinue
    Remove-Item -LiteralPath $stderrPath -Force -ErrorAction SilentlyContinue
  }
  return [pscustomobject]@{
    ExitCode = $exitCode
    StdOut = $stdout
    StdErr = $stderr
    TimedOut = $timedOut
    DurationMs = $durationMs
    ProcessId = $process.Id
    CommandLine = $commandLine
  }
}

# Start a process that is expected to outlive the caller, write its output to
# files, and return the live Process object. Any subject started this way is
# recorded in a PID file by the caller so Stop-TestSubject.ps1 can end it.
function Start-BenchDetachedProcess {
  param(
    [string]$FilePath,
    [string[]]$Arguments = @(),
    [string]$WorkingDirectory,
    [hashtable]$Environment = @{},
    [string]$StdOutPath,
    [string]$StdErrPath
  )
  if ([string]::IsNullOrWhiteSpace($FilePath)) { throw 'bench: subject executable is required' }
  $commandLine = ConvertTo-BenchCommandLine $Arguments
  $saved = @{}
  try {
    foreach ($key in $Environment.Keys) {
      $saved[$key] = [Environment]::GetEnvironmentVariable($key, 'Process')
      [Environment]::SetEnvironmentVariable($key, [string]$Environment[$key], 'Process')
    }
    $startParameters = @{
      FilePath = $FilePath
      PassThru = $true
      WindowStyle = 'Hidden'
    }
    if (-not [string]::IsNullOrWhiteSpace($WorkingDirectory)) { $startParameters['WorkingDirectory'] = $WorkingDirectory }
    $hasRedirect = -not [string]::IsNullOrWhiteSpace($StdOutPath) -or -not [string]::IsNullOrWhiteSpace($StdErrPath)
    if ($hasRedirect) {
      # Start-Process file redirection makes the child inherit the caller's pipe
      # handles on Windows PowerShell 5.1, so a caller that captures this script's
      # output would wait until the subject exits. Redirect inside cmd.exe and
      # launch cmd through the shell instead: the caller returns immediately.
      $inner = Quote-BenchArgument $FilePath
      if (-not [string]::IsNullOrWhiteSpace($commandLine)) { $inner = $inner + ' ' + $commandLine }
      if (-not [string]::IsNullOrWhiteSpace($StdOutPath)) {
        New-BenchDirectory (Split-Path -Parent $StdOutPath)
        $inner = $inner + ' 1> ' + (Quote-BenchArgument $StdOutPath)
      }
      if (-not [string]::IsNullOrWhiteSpace($StdErrPath)) {
        New-BenchDirectory (Split-Path -Parent $StdErrPath)
        $inner = $inner + ' 2> ' + (Quote-BenchArgument $StdErrPath)
      }
      $startParameters['FilePath'] = $env:ComSpec
      $startParameters['ArgumentList'] = '/d /s /c "' + $inner + '"'
    } elseif (-not [string]::IsNullOrWhiteSpace($commandLine)) {
      $startParameters['ArgumentList'] = $commandLine
    }
    $process = Start-Process @startParameters
  } finally {
    foreach ($key in $saved.Keys) {
      [Environment]::SetEnvironmentVariable($key, $saved[$key], 'Process')
    }
  }
  return $process
}

function Get-BenchProcessInfo {
  param([int]$ProcessId)
  $info = [ordered]@{
    processId = $ProcessId
    exists = $false
    commandLine = $null
    executablePath = $null
    creationDateUtc = $null
  }
  $process = Get-Process -Id $ProcessId -ErrorAction SilentlyContinue
  if ($null -eq $process) { return [pscustomobject]$info }
  $info.exists = $true
  $cim = Get-CimInstance Win32_Process -Filter ('ProcessId = ' + $ProcessId) -ErrorAction SilentlyContinue
  if ($null -ne $cim) {
    $info.commandLine = $cim.CommandLine
    $info.executablePath = $cim.ExecutablePath
    if ($null -ne $cim.CreationDate) {
      $info.creationDateUtc = $cim.CreationDate.ToUniversalTime().ToString('o')
    }
  }
  return [pscustomobject]$info
}

# End a process and its descendants. Only PID records the bench wrote are ever
# passed here, and Stop-TestSubject.ps1 re-checks the marker before calling.
function Stop-BenchProcessTree {
  param([int]$ProcessId, [int]$TimeoutSeconds = 10)
  if ($ProcessId -le 0) { return }
  $taskkill = Join-Path $env:SystemRoot 'System32\taskkill.exe'
  if (Test-Path -LiteralPath $taskkill -PathType Leaf) {
    Start-Process -FilePath $taskkill -ArgumentList @('/PID', [string]$ProcessId, '/T', '/F') `
      -Wait -WindowStyle Hidden -ErrorAction SilentlyContinue | Out-Null
  } else {
    Stop-Process -Id $ProcessId -Force -ErrorAction SilentlyContinue
  }
  $deadline = (Get-Date).AddSeconds($TimeoutSeconds)
  while ((Get-Date) -lt $deadline) {
    if ($null -eq (Get-Process -Id $ProcessId -ErrorAction SilentlyContinue)) { return $true }
    Start-Sleep -Milliseconds 150
  }
  return ($null -eq (Get-Process -Id $ProcessId -ErrorAction SilentlyContinue))
}

# Build the PID record Stop-TestSubject validates. markerToken is the text that
# must appear in the live process command line before any kill is allowed.
function New-BenchPidRecord {
  param(
    [string]$SubjectId,
    [int]$ProcessId,
    [string]$MarkerToken,
    [string]$TestHome,
    [string]$StdOutPath,
    [string]$StdErrPath
  )
  if ([string]::IsNullOrWhiteSpace($MarkerToken)) {
    throw 'bench: a PID record needs a command-line marker token; an unmarked process is never killable'
  }
  $processInfo = Get-BenchProcessInfo -ProcessId $ProcessId
  if (-not $processInfo.exists) {
    throw ('bench: process ' + $ProcessId + ' is not running; cannot record a PID file')
  }
  if ([string]::IsNullOrWhiteSpace($processInfo.commandLine)) {
    throw ('bench: process ' + $ProcessId + ' has no readable command line; refusing to record it as a bench subject')
  }
  if ($processInfo.commandLine.IndexOf($MarkerToken, [System.StringComparison]::OrdinalIgnoreCase) -lt 0) {
    throw ('bench: process ' + $ProcessId + ' does not carry marker token "' + $MarkerToken + '"')
  }
  return [ordered]@{
    schemaVersion = $script:BenchSchemaVersion
    kind = $script:BenchPidKind
    subjectId = $SubjectId
    pid = $ProcessId
    startedAtUtc = [DateTime]::UtcNow.ToString('o')
    processStartTimeUtc = $processInfo.creationDateUtc
    markerToken = $MarkerToken
    testHome = $TestHome
    commandLine = $processInfo.commandLine
    executablePath = $processInfo.executablePath
    stdoutPath = $StdOutPath
    stderrPath = $StdErrPath
  }
}

function Write-BenchPidFile {
  param($Record, [string]$Path)
  Write-BenchJsonFile $Path $Record
}
