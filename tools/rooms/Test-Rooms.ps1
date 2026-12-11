# Self-contained offline test for the Linhome three-room tooling under tools\rooms.
#
# The suite runs on Windows PowerShell 5.1, creates only unique temporary
# directories, and never reads or writes the real %USERPROFILE%\.dsh: USERPROFILE,
# DSH_HOME, DSH_AGENTS_HOME, and the DSH session variables are redirected to a
# throwaway "live home" inside the test tree for every child process. That fake
# live home carries a sentinel credentials file, a session file, and a journal so
# the isolation checks can prove no room copied it and no room wrote it.
#
# Coverage:
#   * New-Room layout, marker, seeded home/clinic/workshop rooms, distinct homes
#     and ports, and every isolation refusal (home under a room, live home as a
#     base, unmarked directories, existing rooms);
#   * Start-Room dry run: separate DSH_HOME/profile/agents/workspace/port, the
#     inherited DSH_*/LINHOME_* scrub, and workshop credential sanitization;
#   * Stop-Room: valid record kills only that process, forged records are refused,
#     a running room cannot be started twice, and a shared-home record is refused;
#   * Reset-Room: refuses home, requires -Force, wipes and recreates disposable
#     rooms, and is the validated kill switch for a running clinic/workshop room;
#   * Repair-Home: explicit paths only, backup/list/diagnose, restore refused
#     without -HomeStopped or while the room server runs, and a restore drill that
#     verifies the file after the swap;
#   * a real dsh web start/stop in the workshop room (skipped with
#     -SkipServerStart or when the checkout is not built);
#   * the fake live home is byte-identical at the end, and no room tree contains
#     the live secret.
#
# Exit codes: 0 all checks passed, 1 at least one check failed.

[CmdletBinding()]
param(
  # Parent directory for the throwaway test tree. Defaults to the OS temp dir.
  [string]$TestRoot,

  # Readiness deadline for the real web start, in seconds.
  [int]$StartupTimeoutSeconds = 90,

  # Skip the real dsh web start/stop case (the offline checks still run).
  [switch]$SkipServerStart,

  # Keep the throwaway test tree for inspection instead of removing it.
  [switch]$KeepTemps
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'

$script:RoomsDir = $PSScriptRoot
$script:RepoRoot = Split-Path -Parent (Split-Path -Parent $PSScriptRoot)
$script:PowerShell = (Get-Command powershell.exe -ErrorAction Stop).Source
$script:GitIgnore = Join-Path $script:RepoRoot '.gitignore'
$script:Checks = 0
$script:Failures = 0
$script:Skips = 0
$script:TrackedProcesses = New-Object 'System.Collections.Generic.List[System.Diagnostics.Process]'

. (Join-Path $PSScriptRoot 'RoomCommon.ps1')

# --- test harness helpers ---------------------------------------------------

function Add-Check {
  param([bool]$Passed, [string]$Name)
  $script:Checks++
  if ($Passed) {
    Write-Host ('  PASS  ' + $Name)
  } else {
    $script:Failures++
    Write-Host ('  FAIL  ' + $Name) -ForegroundColor Red
  }
}

function Add-Skip {
  param([string]$Name, [string]$Reason)
  $script:Skips++
  Write-Host ('  SKIP  ' + $Name + ' (' + $Reason + ')') -ForegroundColor DarkYellow
}

function Assert-Equal {
  param($Expected, $Actual, [string]$Name)
  $passed = ($Expected -eq $Actual)
  Add-Check $passed $Name
  if (-not $passed) {
    Write-Host ('        expected: [' + $Expected + ']') -ForegroundColor DarkYellow
    Write-Host ('        actual:   [' + $Actual + ']') -ForegroundColor DarkYellow
  }
}

function Assert-True {
  param([bool]$Condition, [string]$Name)
  Add-Check $Condition $Name
}

function Assert-Match {
  param([string]$Text, [string]$Pattern, [string]$Name)
  $passed = $Text -match $Pattern
  Add-Check $passed $Name
  if (-not $passed) {
    Write-Host ('        pattern: ' + $Pattern) -ForegroundColor DarkYellow
    Write-Host ('        text:    ' + ($Text -replace "`r?`n", ' | ')) -ForegroundColor DarkYellow
  }
}

function Assert-NotMatch {
  param([string]$Text, [string]$Pattern, [string]$Name)
  $passed = -not ($Text -match $Pattern)
  Add-Check $passed $Name
  if (-not $passed) {
    Write-Host ('        unexpected pattern: ' + $Pattern) -ForegroundColor DarkYellow
  }
}

function Assert-PathExists {
  param([string]$Path, [string]$Name, [switch]$Directory)
  $kind = if ($Directory.IsPresent) { 'Container' } else { 'Leaf' }
  Assert-True (Test-Path -LiteralPath $Path -PathType $kind) $Name
}

function Assert-PathMissing {
  param([string]$Path, [string]$Name)
  Assert-True (-not (Test-Path -LiteralPath $Path)) $Name
}

function Read-TestTextFile {
  param([string]$Path)
  if (-not (Test-Path -LiteralPath $Path -PathType Leaf)) { return '' }
  $attempt = 0
  while ($attempt -lt 5) {
    try {
      $stream = [System.IO.File]::Open($Path, [System.IO.FileMode]::Open,
        [System.IO.FileAccess]::Read, ([System.IO.FileShare]::ReadWrite -bor [System.IO.FileShare]::Delete))
      try {
        $reader = New-Object System.IO.StreamReader($stream)
        return $reader.ReadToEnd()
      } finally {
        $reader.Dispose()
        $stream.Dispose()
      }
    } catch [System.IO.IOException] {
      $attempt++
      Start-Sleep -Milliseconds 200
    }
  }
  return ''
}

function Write-TestFile {
  param([string]$Path, [string]$Content)
  $parent = Split-Path -Parent $Path
  if (-not [string]::IsNullOrWhiteSpace($parent) -and -not (Test-Path -LiteralPath $parent)) {
    New-Item -ItemType Directory -Path $parent -Force | Out-Null
  }
  [System.IO.File]::WriteAllText($Path, $Content, (New-Object System.Text.UTF8Encoding($false)))
}

function Read-TestJson {
  param([string]$Path)
  return (Read-TestTextFile $Path | ConvertFrom-Json)
}

function Get-TreeMap {
  param([string]$Root)
  $map = [pscustomobject]@{
    Files = @{}
    Dirs = @()
  }
  if (-not (Test-Path -LiteralPath $Root -PathType Container)) { return $map }
  $rootFull = [System.IO.Path]::GetFullPath($Root).TrimEnd('\', '/')
  $directories = New-Object 'System.Collections.Generic.List[string]'
  foreach ($directory in @(Get-ChildItem -LiteralPath $rootFull -Recurse -Force -Directory -ErrorAction SilentlyContinue)) {
    $relative = $directory.FullName.Substring($rootFull.Length).TrimStart('\', '/') -replace '\\', '/'
    $directories.Add($relative)
  }
  $map.Dirs = @($directories | Sort-Object)
  foreach ($file in @(Get-ChildItem -LiteralPath $rootFull -Recurse -Force -File -ErrorAction SilentlyContinue)) {
    $relative = $file.FullName.Substring($rootFull.Length).TrimStart('\', '/') -replace '\\', '/'
    $map.Files[$relative] = (Get-FileHash -LiteralPath $file.FullName -Algorithm SHA256).Hash.ToLowerInvariant()
  }
  return $map
}

function Assert-TreeUnchanged {
  param($Before, $After, [string]$Name)
  $differences = New-Object 'System.Collections.Generic.List[string]'
  foreach ($key in $Before.Files.Keys) {
    if (-not $After.Files.ContainsKey($key)) {
      $differences.Add('missing file: ' + $key)
    } elseif ($Before.Files[$key] -ne $After.Files[$key]) {
      $differences.Add('changed file: ' + $key)
    }
  }
  foreach ($key in $After.Files.Keys) {
    if (-not $Before.Files.ContainsKey($key)) { $differences.Add('added file: ' + $key) }
  }
  $beforeDirs = ($Before.Dirs -join '|')
  $afterDirs = ($After.Dirs -join '|')
  if ($beforeDirs -ne $afterDirs) { $differences.Add('directory set changed') }
  Add-Check ($differences.Count -eq 0) $Name
  if ($differences.Count -gt 0) {
    foreach ($difference in $differences) { Write-Host ('        ' + $difference) -ForegroundColor DarkYellow }
  }
}

# Return the first file under Root whose text contains Needle, or $null.
function Find-LeakedText {
  param([string]$Root, [string]$Needle)
  if (-not (Test-Path -LiteralPath $Root -PathType Container)) { return $null }
  foreach ($file in @(Get-ChildItem -LiteralPath $Root -Recurse -Force -File -ErrorAction SilentlyContinue)) {
    if ($file.Length -gt 2MB) { continue }
    try {
      $text = [System.IO.File]::ReadAllText($file.FullName)
    } catch {
      continue
    }
    if ($text.IndexOf($Needle, [System.StringComparison]::Ordinal) -ge 0) { return $file.FullName }
  }
  return $null
}

function ConvertTo-TestArgumentLine {
  param([string[]]$Arguments)
  $parts = New-Object 'System.Collections.Generic.List[string]'
  foreach ($argument in $Arguments) {
    $parts.Add((Quote-RoomArgument ([string]$argument)))
  }
  return ($parts -join ' ')
}

# Run one room tool as a real child powershell.exe process and capture its
# stdout, stderr, and exit code.
#
# The child is wrapped in cmd.exe with file redirection (not PowerShell pipes):
# a detached room server inherits its launcher's standard handles on Windows
# PowerShell 5.1, so a Start-Process -Redirect* or a captured pipeline would wait
# for the server to exit. Here only the cmd.exe wrapper is awaited, and it waits
# only for the room tool, not for the detached server.
function Invoke-RoomTool {
  param(
    [string]$Script,
    [string[]]$Arguments = @()
  )
  if (-not (Test-Path -LiteralPath $Script -PathType Leaf)) {
    return [pscustomobject]@{ ExitCode = 127; StdOut = ''; StdErr = 'missing script: ' + $Script }
  }
  $stdoutPath = Join-Path $script:TempRoot ('tool-out-' + [guid]::NewGuid().ToString('N') + '.log')
  $stderrPath = Join-Path $script:TempRoot ('tool-err-' + [guid]::NewGuid().ToString('N') + '.log')
  $innerCommand = (Quote-RoomArgument $script:PowerShell) + ' -NoProfile -ExecutionPolicy Bypass -File ' +
    (Quote-RoomArgument $Script)
  $extra = ConvertTo-TestArgumentLine $Arguments
  if (-not [string]::IsNullOrEmpty($extra)) { $innerCommand = $innerCommand + ' ' + $extra }
  $innerCommand = $innerCommand + ' 1> ' + (Quote-RoomArgument $stdoutPath) + ' 2> ' +
    (Quote-RoomArgument $stderrPath)
  $startInfo = New-Object System.Diagnostics.ProcessStartInfo
  $startInfo.FileName = $env:ComSpec
  $startInfo.Arguments = '/d /s /c "' + $innerCommand + '"'
  $startInfo.UseShellExecute = $false
  $startInfo.CreateNoWindow = $true
  $process = New-Object System.Diagnostics.Process
  $process.StartInfo = $startInfo
  [void]$process.Start()
  $completed = $process.WaitForExit(300000)
  if (-not $completed) {
    $taskkill = Join-Path $env:SystemRoot 'System32\taskkill.exe'
    Start-Process -FilePath $taskkill -ArgumentList @('/PID', [string]$process.Id, '/T', '/F') `
      -Wait -WindowStyle Hidden -ErrorAction SilentlyContinue | Out-Null
    throw ('room tool did not exit within 300 seconds: ' + $Script)
  }
  $exitCode = [int]$process.ExitCode
  $stdout = Read-TestTextFile $stdoutPath
  $stderr = Read-TestTextFile $stderrPath
  Remove-Item -LiteralPath $stdoutPath -Force -ErrorAction SilentlyContinue
  Remove-Item -LiteralPath $stderrPath -Force -ErrorAction SilentlyContinue
  return [pscustomobject]@{ ExitCode = $exitCode; StdOut = $stdout; StdErr = $stderr }
}

function New-TestBase {
  param([string]$Name)
  $path = Join-Path $script:TempRoot ('bases\' + $Name)
  New-Item -ItemType Directory -Path $path -Force | Out-Null
  return $path
}

function Start-DummyProcess {
  param([string]$MarkerToken)
  $arguments = @('-NoProfile', '-ExecutionPolicy', 'Bypass', '-File', $script:SleepHelperPath)
  if (-not [string]::IsNullOrEmpty($MarkerToken)) { $arguments += $MarkerToken }
  $process = Start-Process -FilePath $script:PowerShell -ArgumentList (ConvertTo-TestArgumentLine $arguments) `
    -PassThru -WindowStyle Hidden
  $script:TrackedProcesses.Add($process) | Out-Null
  return $process
}

function Wait-ProcessGone {
  param([int]$ProcessId, [int]$TimeoutSeconds = 10)
  $deadline = (Get-Date).AddSeconds($TimeoutSeconds)
  while ((Get-Date) -lt $deadline) {
    if ($null -eq (Get-Process -Id $ProcessId -ErrorAction SilentlyContinue)) { return $true }
    Start-Sleep -Milliseconds 150
  }
  return ($null -eq (Get-Process -Id $ProcessId -ErrorAction SilentlyContinue))
}

function Wait-PortOpen {
  param([int]$PortNumber, [int]$TimeoutSeconds = 15)
  $deadline = (Get-Date).AddSeconds($TimeoutSeconds)
  while ((Get-Date) -lt $deadline) {
    if (Test-RoomPortOpen -PortNumber $PortNumber) { return $true }
    Start-Sleep -Milliseconds 250
  }
  return (Test-RoomPortOpen -PortNumber $PortNumber)
}

function Wait-PortClosed {
  param([int]$PortNumber, [int]$TimeoutSeconds = 15)
  $deadline = (Get-Date).AddSeconds($TimeoutSeconds)
  while ((Get-Date) -lt $deadline) {
    if (-not (Test-RoomPortOpen -PortNumber $PortNumber)) { return $true }
    Start-Sleep -Milliseconds 250
  }
  return (-not (Test-RoomPortOpen -PortNumber $PortNumber))
}

function Get-FreeTcpPort {
  $listener = New-Object System.Net.Sockets.TcpListener([System.Net.IPAddress]::Loopback, 0)
  $listener.Start()
  try {
    return ([System.Net.IPEndPoint]$listener.LocalEndpoint).Port
  } finally {
    $listener.Stop()
  }
}

function Get-HttpStatus {
  param([string]$Url)
  try {
    $response = Invoke-WebRequest -Uri $Url -UseBasicParsing -TimeoutSec 5
    return [int]$response.StatusCode
  } catch {
    $response = $_.Exception.Response
    if ($null -ne $response) { return [int]$response.StatusCode }
    return -1
  }
}

function Get-NodeProcessesForPort {
  param([int]$PortNumber)
  $found = New-Object 'System.Collections.Generic.List[object]'
  foreach ($candidate in @(Get-CimInstance Win32_Process -Filter "Name = 'node.exe'" -ErrorAction SilentlyContinue)) {
    if ([string]::IsNullOrEmpty($candidate.CommandLine)) { continue }
    if ($candidate.CommandLine -like ('*--port ' + $PortNumber + '*')) { $found.Add($candidate) }
  }
  return $found.ToArray()
}

function Add-PidRecordForProcess {
  param($Layout, [System.Diagnostics.Process]$Process, [int]$Port)
  $record = New-RoomPidRecord -Layout $Layout -ProcessId $Process.Id -Port $Port
  Write-RoomPidFile -Layout $Layout -Record $record
  return $record
}

# Write a structurally valid record for a process whose command line does not
# carry the room marker; Stop-Room.ps1 must refuse it.
function Write-ForgedPidRecord {
  param($Layout, [System.Diagnostics.Process]$Process, [string]$MarkerToken)
  $info = Get-RoomProcessInfo -ProcessId $Process.Id
  $record = [ordered]@{
    schemaVersion = 1
    kind = 'linhome-room-server'
    room = $Layout.Room
    roomRoot = $Layout.RoomRoot
    home = $Layout.Home
    pid = $Process.Id
    port = 61112
    startedAtUtc = [DateTime]::UtcNow.ToString('o')
    processStartTimeUtc = $info.creationDateUtc
    markerToken = $(if ([string]::IsNullOrEmpty($MarkerToken)) { $Layout.RoomRoot } else { $MarkerToken })
  }
  Write-RoomJsonFile $Layout.PidPath $record
}

function Invoke-Case {
  param([string]$Name, [scriptblock]$Body)
  Write-Host ''
  Write-Host ('== ' + $Name + ' ==')
  try {
    & $Body
  } catch {
    $script:Failures++
    Write-Host ('  FAIL  case threw: ' + $_.Exception.Message) -ForegroundColor Red
    if ($_.ScriptStackTrace) { Write-Host ('        ' + $_.ScriptStackTrace) -ForegroundColor DarkYellow }
  }
}

# --- environment setup ------------------------------------------------------

$baseTemp = if ([string]::IsNullOrWhiteSpace($TestRoot)) { [System.IO.Path]::GetTempPath() } else { $TestRoot }
$script:TempRoot = Join-Path $baseTemp ('linhome-rooms-test-' + [guid]::NewGuid().ToString('N'))
New-Item -ItemType Directory -Path $script:TempRoot -Force | Out-Null

$script:SavedEnvironment = @{}
$script:EnvironmentNames = @(
  'USERPROFILE', 'DSH_HOME', 'DSH_PROFILE_DIR', 'DSH_AGENTS_HOME', 'DSH_SESSION_ID',
  'DSH_SHELL', 'DSH_PROFILE', 'DSH_WEB_URL', 'LINHOME_NODE', 'ZCODE_API_KEY', 'DEEPSEEK_API_KEY'
)
foreach ($name in $script:EnvironmentNames) {
  $script:SavedEnvironment[$name] = [Environment]::GetEnvironmentVariable($name, 'Process')
}

$script:LiveSecret = 'live-secret-' + [guid]::NewGuid().ToString('N')
$script:WorkshopSecret = 'workshop-secret-' + [guid]::NewGuid().ToString('N')
$script:LiveSessionSentinel = 'live-session-sentinel-' + [guid]::NewGuid().ToString('N')
$script:FakeProfile = Join-Path $script:TempRoot 'fake-user'
$script:FakeLiveHome = Join-Path $script:FakeProfile '.dsh'
$script:FakeAgentsHome = Join-Path $script:FakeProfile '.agents'
$script:SleepHelperPath = Join-Path $script:TempRoot 'sleep-helper.ps1'
$script:InitialLiveMap = $null
$script:ActiveServer = $null
$script:ActivePort = 0
$script:ResultCode = 1

function Set-UpFakeLiveHome {
  New-Item -ItemType Directory -Path $script:FakeLiveHome -Force | Out-Null
  New-Item -ItemType Directory -Path $script:FakeAgentsHome -Force | Out-Null
  Write-TestFile (Join-Path $script:FakeLiveHome '.credentials.yaml') (
    "# fake live credentials for the rooms test`napiKey: " + $script:LiveSecret + "`n")
  Write-TestFile (Join-Path $script:FakeLiveHome 'AGENTS.md') (
    "# fake live home instructions`n`nThis file must never appear in a room. " + $script:LiveSecret + "`n")
  Write-TestFile (Join-Path $script:FakeLiveHome 'sessions\2026-01-live.jsonl') (
    '{"type":"user","text":"' + $script:LiveSecret + '"}' + "`n")
  Write-TestFile (Join-Path $script:FakeLiveHome 'journal\live-journal.md') (
    '# live journal' + "`n" + $script:LiveSecret + "`n")
  Write-TestFile (Join-Path $script:FakeLiveHome 'profiles\web\cordis.patch.yml') (
    '# fake live profile patch' + "`n[]`n")
  Write-TestFile (Join-Path $script:FakeAgentsHome 'AGENTS.md') (
    '# fake live shared agents' + "`n" + $script:LiveSecret + "`n")
  Write-TestFile $script:SleepHelperPath ("Start-Sleep -Seconds 300" + "`n")
}

function Set-FakeLiveEnvironment {
  $env:USERPROFILE = $script:FakeProfile
  $env:DSH_HOME = $script:FakeLiveHome
  $env:DSH_PROFILE_DIR = Join-Path $script:FakeLiveHome 'profiles\web'
  $env:DSH_AGENTS_HOME = $script:FakeAgentsHome
  $env:DSH_SESSION_ID = $script:LiveSessionSentinel
  $env:DSH_PROFILE = 'desktop'
  $env:DSH_SHELL = '1'
  Remove-Item Env:\DSH_WEB_URL -ErrorAction SilentlyContinue
  $env:ZCODE_API_KEY = $script:WorkshopSecret
  $env:DEEPSEEK_API_KEY = $script:WorkshopSecret
  $node = Get-Command -Name 'node.exe' -CommandType Application -ErrorAction SilentlyContinue |
    Select-Object -First 1
  if ($null -ne $node) { $env:LINHOME_NODE = $node.Source }
}

function Restore-SavedEnvironment {
  foreach ($name in $script:EnvironmentNames) {
    $value = $script:SavedEnvironment[$name]
    if ($null -eq $value) {
      Remove-Item -LiteralPath ('Env:\' + $name) -ErrorAction SilentlyContinue
    } else {
      Set-Item -LiteralPath ('Env:\' + $name) -Value $value
    }
  }
}

function Stop-TrackedProcesses {
  foreach ($process in $script:TrackedProcesses) {
    if ($null -eq $process) { continue }
    try {
      if (-not $process.HasExited) { Stop-Process -Id $process.Id -Force -ErrorAction SilentlyContinue }
    } catch [System.InvalidOperationException] {
      # The process already exited.
    }
  }
}

# --- main -------------------------------------------------------------------

try {
  Write-Host ('Linhome rooms test root: ' + $script:TempRoot)
  Set-UpFakeLiveHome
  Set-FakeLiveEnvironment
  $script:InitialLiveMap = Get-TreeMap $script:FakeLiveHome
  $initialAgentsMap = Get-TreeMap $script:FakeAgentsHome

  Invoke-Case 'T0: script surface and command-line validation' {
    foreach ($scriptName in @('RoomCommon.ps1', 'New-Room.ps1', 'Start-Room.ps1', 'Stop-Room.ps1',
        'Reset-Room.ps1', 'Repair-Home.ps1', 'Test-Rooms.ps1')) {
      $path = Join-Path $script:RoomsDir $scriptName
      Assert-PathExists $path ('T0 ' + $scriptName + ' exists')
      $tokens = $null
      $errors = $null
      [void][System.Management.Automation.Language.Parser]::ParseFile($path, [ref]$tokens, [ref]$errors)
      Assert-Equal 0 $errors.Count ('T0 ' + $scriptName + ' parses')
    }
    Assert-True ((Test-Path -LiteralPath $script:GitIgnore -PathType Leaf)) 'T0 .gitignore exists'
    $gitIgnoreLines = @(Get-Content -LiteralPath $script:GitIgnore -ErrorAction SilentlyContinue)
    Assert-True ($gitIgnoreLines -contains '/rooms/') 'T0 .gitignore ignores the generated rooms directory'

    foreach ($pair in @(
        @{ Script = 'New-Room.ps1'; Room = 'home' },
        @{ Script = 'Start-Room.ps1'; Room = 'home' },
        @{ Script = 'Stop-Room.ps1'; Room = 'home' },
        @{ Script = 'Reset-Room.ps1'; Room = 'workshop' },
        @{ Script = 'Repair-Home.ps1'; Room = $null }
      )) {
      $helpScript = Join-Path $script:RoomsDir $pair.Script
      $result = Invoke-RoomTool -Script $helpScript -Arguments @('-Help')
      Assert-Equal 0 $result.ExitCode ('T0 ' + $pair.Script + ' -Help exits 0')
      Assert-Match $result.StdOut 'Usage:' ('T0 ' + $pair.Script + ' -Help prints usage')
    }

    $emptyBase = New-TestBase 't0-empty'
    $bad = Invoke-RoomTool -Script (Join-Path $script:RoomsDir 'New-Room.ps1') -Arguments @(
      '-Room', 'guest', '-Root', $emptyBase)
    Assert-Equal 2 $bad.ExitCode 'T0 unknown room exits 2'
    Assert-Match $bad.StdErr 'unknown room' 'T0 unknown room is reported'
    $missing = Invoke-RoomTool -Script (Join-Path $script:RoomsDir 'New-Room.ps1') -Arguments @('-Root', $emptyBase)
    Assert-Equal 2 $missing.ExitCode 'T0 missing -Room exits 2'
    $badPort = Invoke-RoomTool -Script (Join-Path $script:RoomsDir 'New-Room.ps1') -Arguments @(
      '-Room', 'workshop', '-Root', $emptyBase, '-Port', '80')
    Assert-Equal 2 $badPort.ExitCode 'T0 system port exits 2'
    $badPortText = Invoke-RoomTool -Script (Join-Path $script:RoomsDir 'New-Room.ps1') -Arguments @(
      '-Room', 'workshop', '-Root', $emptyBase, '-Port', 'not-a-port')
    Assert-Equal 2 $badPortText.ExitCode 'T0 non-numeric port exits 2'
    $unsafeRoot = Join-Path $script:TempRoot 'bad&base'
    $unsafe = Invoke-RoomTool -Script (Join-Path $script:RoomsDir 'New-Room.ps1') -Arguments @(
      '-Room', 'workshop', '-Root', $unsafeRoot)
    Assert-Equal 2 $unsafe.ExitCode 'T0 shell-unsafe root exits 2'
    Assert-PathMissing $unsafeRoot 'T0 shell-unsafe root created nothing'

    $resetHome = Invoke-RoomTool -Script (Join-Path $script:RoomsDir 'Reset-Room.ps1') -Arguments @(
      '-Room', 'home', '-Root', $emptyBase, '-Force')
    Assert-Equal 3 $resetHome.ExitCode 'T0 Reset-Room refuses home'
    Assert-Match $resetHome.StdErr 'refuses the home room' 'T0 Reset-Room explains the home refusal'

    $startMissing = Invoke-RoomTool -Script (Join-Path $script:RoomsDir 'Start-Room.ps1') -Arguments @(
      '-Room', 'clinic', '-Root', $emptyBase)
    Assert-Equal 4 $startMissing.ExitCode 'T0 Start-Room on a missing room exits 4'
    $stopMissing = Invoke-RoomTool -Script (Join-Path $script:RoomsDir 'Stop-Room.ps1') -Arguments @(
      '-Room', 'clinic', '-Root', $emptyBase)
    Assert-Equal 4 $stopMissing.ExitCode 'T0 Stop-Room on a missing room exits 4'
    $resetMissing = Invoke-RoomTool -Script (Join-Path $script:RoomsDir 'Reset-Room.ps1') -Arguments @(
      '-Room', 'clinic', '-Root', $emptyBase, '-Force')
    Assert-Equal 4 $resetMissing.ExitCode 'T0 Reset-Room on a missing room exits 4'

    $repairNoMode = Invoke-RoomTool -Script (Join-Path $script:RoomsDir 'Repair-Home.ps1') -Arguments @(
      '-Home', (Join-Path $script:TempRoot 'nowhere'), '-SnapshotsDir', (Join-Path $script:TempRoot 'snap'))
    Assert-Equal 2 $repairNoMode.ExitCode 'T0 Repair-Home without a mode exits 2'
    Assert-Match $repairNoMode.StdErr 'one mode is required' 'T0 Repair-Home reports the missing mode'
    $repairNoHome = Invoke-RoomTool -Script (Join-Path $script:RoomsDir 'Repair-Home.ps1') -Arguments @('-Diagnose')
    Assert-Equal 2 $repairNoHome.ExitCode 'T0 Repair-Home without -Home exits 2'
    Assert-Match $repairNoHome.StdErr '-Home' 'T0 Repair-Home requires an explicit home'

    $dryDefault = Invoke-RoomTool -Script (Join-Path $script:RoomsDir 'New-Room.ps1') -Arguments @(
      '-Room', 'workshop', '-DryRun')
    Assert-Equal 0 $dryDefault.ExitCode 'T0 default-root dry run exits 0'
    $repoRooms = Join-Path $script:RepoRoot 'rooms'
    Assert-Match $dryDefault.StdOut ([regex]::Escape($repoRooms)) 'T0 default root is the checkout'
    Assert-PathMissing (Join-Path $repoRooms 'workshop') 'T0 default-root dry run created no room'
  }

  $layoutA = $null
  Invoke-Case 'T1: New-Room creates three isolated rooms with distinct homes and ports' {
    $baseA = New-TestBase 't1'
    $script:BaseA = $baseA
    foreach ($roomName in @('home', 'clinic', 'workshop')) {
      $result = Invoke-RoomTool -Script (Join-Path $script:RoomsDir 'New-Room.ps1') -Arguments @(
        '-Room', $roomName, '-Root', $baseA)
      Assert-Equal 0 $result.ExitCode ('T1 New-Room ' + $roomName + ' exits 0')
      Assert-Match $result.StdOut ('created ' + $roomName + ' room at') ('T1 New-Room ' + $roomName + ' reports the room')
      Assert-Match $result.StdOut 'Start-Room\.ps1' ('T1 New-Room ' + $roomName + ' prints the start command')
    }
    $layoutHome = Get-RoomLayout -Root $baseA -Room 'home'
    $layoutClinic = Get-RoomLayout -Root $baseA -Room 'clinic'
    $layoutWorkshop = Get-RoomLayout -Root $baseA -Room 'workshop'
    $script:LayoutHomeA = $layoutHome
    $script:LayoutClinicA = $layoutClinic
    $script:LayoutWorkshopA = $layoutWorkshop
    $layoutA = @($layoutHome, $layoutClinic, $layoutWorkshop)

    foreach ($layout in $layoutA) {
      Assert-PathExists $layout.RoomRoot ('T1 ' + $layout.Room + ' room root exists') -Directory
      Assert-PathExists $layout.MarkerPath ('T1 ' + $layout.Room + ' marker exists')
      Assert-PathExists $layout.Home ('T1 ' + $layout.Room + ' home exists') -Directory
      Assert-PathExists $layout.Work ('T1 ' + $layout.Room + ' workspace exists') -Directory
      Assert-PathExists $layout.AgentsHome ('T1 ' + $layout.Room + ' agents root exists') -Directory
      $marker = Read-TestJson $layout.MarkerPath
      Assert-Equal 'linhome-room' ([string]$marker.kind) ('T1 ' + $layout.Room + ' marker kind')
      Assert-Equal 1 ([int]$marker.schemaVersion) ('T1 ' + $layout.Room + ' marker schema')
      Assert-Equal $layout.Room ([string]$marker.room) ('T1 ' + $layout.Room + ' marker room')
      Assert-True ((Test-RoomPathEqual ([string]$marker.home) $layout.Home)) ('T1 ' + $layout.Room + ' marker home is the room home')
      Assert-Equal $false ([bool]$marker.copiesLiveHome) ('T1 ' + $layout.Room + ' marker never copies the live home')
      Assert-Equal $false ([bool]$marker.liveHomeWritable) ('T1 ' + $layout.Room + ' marker never writes the live home')
    }
    Assert-Match (Read-TestTextFile $layoutHome.MarkerPath) '"permissionMode":\s*"danger-full-access"' 'T1 home permission is danger-full-access'
    Assert-Match (Read-TestTextFile $layoutClinic.MarkerPath) '"permissionMode":\s*"workspace-write"' 'T1 clinic permission is workspace-write'
    Assert-Match (Read-TestTextFile $layoutWorkshop.MarkerPath) '"permissionMode":\s*"workspace-write"' 'T1 workshop permission is workspace-write'

    $homes = @($layoutHome.Home, $layoutClinic.Home, $layoutWorkshop.Home | ForEach-Object { $_.ToLowerInvariant() } | Sort-Object -Unique)
    Assert-Equal 3 $homes.Count 'T1 the three rooms have distinct DSH homes'
    $ports = @(63700, 63701, 63702)
    Assert-Equal 63700 ([int](Read-TestJson $layoutHome.MarkerPath).port) 'T1 home default port'
    Assert-Equal 63701 ([int](Read-TestJson $layoutClinic.MarkerPath).port) 'T1 clinic default port'
    Assert-Equal 63702 ([int](Read-TestJson $layoutWorkshop.MarkerPath).port) 'T1 workshop default port'
    Assert-Equal 3 (@($ports | Sort-Object -Unique).Count) 'T1 the three rooms have distinct ports'

    Assert-PathExists (Join-Path $layoutHome.Home 'AGENTS.md') 'T1 home room seeds an instruction file'
    Assert-Match (Read-TestTextFile (Join-Path $layoutHome.Home 'AGENTS.md')) 'Linhome constitution' 'T1 home instruction file is the constitution'
    Assert-PathExists (Join-Path $layoutHome.Home 'anchors\identity.txt') 'T1 home room seeds anchors'
    Assert-PathExists (Join-Path $layoutHome.Home 'anchors\state.txt') 'T1 home room seeds a state note'
    Assert-PathExists (Join-Path $layoutHome.Home 'journal\README.txt') 'T1 home room seeds the journal area'
    Assert-PathExists (Join-Path $layoutClinic.RoomRoot 'REPAIR.txt') 'T1 clinic room seeds a repair runbook'
    Assert-Match (Read-TestTextFile (Join-Path $layoutClinic.RoomRoot 'REPAIR.txt')) 'Repair-Home\.ps1' 'T1 clinic runbook names the repair wrapper'
    Assert-PathExists (Join-Path $layoutClinic.Work 'snapshots') 'T1 clinic room has a snapshot store' -Directory
    Assert-PathExists (Join-Path $layoutWorkshop.RoomRoot 'README.txt') 'T1 workshop room has a disposable notice'
    Assert-Match (Read-TestTextFile (Join-Path $layoutWorkshop.RoomRoot 'README.txt')) '(?i)disposable' 'T1 workshop notice says disposable'

    foreach ($layout in @($layoutClinic, $layoutWorkshop)) {
      Assert-PathMissing (Join-Path $layout.Home '.credentials.yaml') ('T1 ' + $layout.Room + ' home has no copied credentials')
      Assert-PathMissing (Join-Path $layout.Home 'sessions') ('T1 ' + $layout.Room + ' home has no copied sessions')
      Assert-PathMissing (Join-Path $layout.Home 'journal') ('T1 ' + $layout.Room + ' home has no journal copy')
      Assert-PathMissing (Join-Path $layout.Home 'AGENTS.md') ('T1 ' + $layout.Room + ' home has no copied home instructions')
    }
    $leak = Find-LeakedText -Root $baseA -Needle $script:LiveSecret
    Assert-True ($null -eq $leak) ('T1 no room file contains the live secret' + $(if ($null -eq $leak) { '' } else { ': ' + $leak }))
    Assert-TreeUnchanged -Before $script:InitialLiveMap -After (Get-TreeMap $script:FakeLiveHome) -Name 'T1 fake live home is unchanged by room creation'

    $again = Invoke-RoomTool -Script (Join-Path $script:RoomsDir 'New-Room.ps1') -Arguments @(
      '-Room', 'clinic', '-Root', $baseA)
    Assert-Equal 3 $again.ExitCode 'T1 re-creating an existing room is refused'
    Assert-Match $again.StdErr 'already exists' 'T1 existing-room refusal is reported'

    $homeUnderClinic = Invoke-RoomTool -Script (Join-Path $script:RoomsDir 'New-Room.ps1') -Arguments @(
      '-Room', 'home', '-Root', $layoutClinic.RoomRoot)
    Assert-Equal 3 $homeUnderClinic.ExitCode 'T1 home refuses to live under a room'
    Assert-Match $homeUnderClinic.StdErr 'refuses to live under a room' 'T1 home-under-room refusal is explicit'
    Assert-PathMissing (Join-Path $layoutClinic.RoomRoot 'rooms') 'T1 home-under-room refusal created nothing'

    $liveBase = Invoke-RoomTool -Script (Join-Path $script:RoomsDir 'New-Room.ps1') -Arguments @(
      '-Room', 'clinic', '-Root', $script:FakeLiveHome)
    Assert-Equal 3 $liveBase.ExitCode 'T1 a live home is refused as a room base'
    $liveNested = Invoke-RoomTool -Script (Join-Path $script:RoomsDir 'New-Room.ps1') -Arguments @(
      '-Room', 'workshop', '-Root', (Join-Path $script:FakeLiveHome 'sub'))
    Assert-Equal 3 $liveNested.ExitCode 'T1 a path inside the live home is refused'
    Assert-TreeUnchanged -Before $script:InitialLiveMap -After (Get-TreeMap $script:FakeLiveHome) -Name 'T1 live-home refusals wrote nothing'

    $unmarkedBase = New-TestBase 't1-unmarked'
    $unmarkedRoom = Join-Path $unmarkedBase 'rooms\workshop'
    New-Item -ItemType Directory -Path $unmarkedRoom -Force | Out-Null
    Write-TestFile (Join-Path $unmarkedRoom 'mine.txt') 'not a room'
    $unmarked = Invoke-RoomTool -Script (Join-Path $script:RoomsDir 'New-Room.ps1') -Arguments @(
      '-Room', 'workshop', '-Root', $unmarkedBase)
    Assert-Equal 3 $unmarked.ExitCode 'T1 an unmarked directory is refused'
    Assert-Match $unmarked.StdErr 'unmarked' 'T1 unmarked-directory refusal is reported'
    Assert-Equal 'not a room' (Read-TestTextFile (Join-Path $unmarkedRoom 'mine.txt')) 'T1 unmarked directory is untouched'
  }

  Invoke-Case 'T2: Start-Room dry runs isolate the environment' {
    $layoutHome = $script:LayoutHomeA
    $layoutClinic = $script:LayoutClinicA
    $layoutWorkshop = $script:LayoutWorkshopA
    $before = Get-TreeMap $script:BaseA

    $clinicPort = Get-FreeTcpPort
    $clinicDry = Invoke-RoomTool -Script (Join-Path $script:RoomsDir 'Start-Room.ps1') -Arguments @(
      '-Room', 'clinic', '-Root', $script:BaseA, '-DryRun', '-Port', [string]$clinicPort)
    Assert-Equal 0 $clinicDry.ExitCode 'T2 clinic dry run exits 0'
    Assert-Match $clinicDry.StdOut 'DRY RUN' 'T2 clinic dry run announces itself'
    Assert-Match $clinicDry.StdOut ([regex]::Escape($layoutClinic.Home)) 'T2 clinic dry run resolves the clinic home'
    Assert-Match $clinicDry.StdOut ([regex]::Escape($layoutClinic.ProfileDir)) 'T2 clinic dry run resolves the clinic profile'
    Assert-Match $clinicDry.StdOut ([regex]::Escape($layoutClinic.AgentsHome)) 'T2 clinic dry run resolves the clinic agents root'
    Assert-Match $clinicDry.StdOut 'workspace-write' 'T2 clinic dry run carries workspace-write'
    Assert-Match $clinicDry.StdOut 'recovery\.patch\.yml' 'T2 clinic dry run selects the recovery preset patch'
    Assert-NotMatch $clinicDry.StdOut ([regex]::Escape($script:FakeLiveHome)) 'T2 clinic dry run never resolves the live home'
    Assert-NotMatch $clinicDry.StdOut ([regex]::Escape($script:LiveSessionSentinel)) 'T2 clinic dry run never prints the inherited session id'

    $homePort = Get-FreeTcpPort
    $homeDry = Invoke-RoomTool -Script (Join-Path $script:RoomsDir 'Start-Room.ps1') -Arguments @(
      '-Room', 'home', '-Root', $script:BaseA, '-DryRun', '-Port', [string]$homePort)
    Assert-Equal 0 $homeDry.ExitCode 'T2 home dry run exits 0'
    Assert-Match $homeDry.StdOut ([regex]::Escape($layoutHome.Home)) 'T2 home dry run resolves the home room home'
    Assert-Match $homeDry.StdOut 'danger-full-access' 'T2 home dry run carries danger-full-access'
    Assert-NotMatch $homeDry.StdOut ([regex]::Escape($script:FakeLiveHome)) 'T2 home dry run never resolves the live home'

    $workshopPort = Get-FreeTcpPort
    $workshopDry = Invoke-RoomTool -Script (Join-Path $script:RoomsDir 'Start-Room.ps1') -Arguments @(
      '-Room', 'workshop', '-Root', $script:BaseA, '-DryRun', '-Port', [string]$workshopPort)
    Assert-Equal 0 $workshopDry.ExitCode 'T2 workshop dry run exits 0'
    Assert-Match $workshopDry.StdOut 'DSH_\*/LINHOME_\*' 'T2 workshop dry run reports the harness-variable scrub'
    Assert-Match $workshopDry.StdOut 'ZCODE_API_KEY' 'T2 workshop dry run names the dropped credential variable'
    Assert-Match $workshopDry.StdOut 'DEEPSEEK_API_KEY' 'T2 workshop dry run names the second dropped credential variable'
    Assert-NotMatch $workshopDry.StdOut ([regex]::Escape($script:WorkshopSecret)) 'T2 workshop dry run never prints a credential value'
    Assert-Match $workshopDry.StdOut 'workspace-write' 'T2 workshop dry run carries workspace-write'
    Assert-Match $workshopDry.StdOut ([regex]::Escape($layoutWorkshop.Work)) 'T2 workshop dry run resolves the workshop workspace'

    $allowPort = Get-FreeTcpPort
    $allowed = Invoke-RoomTool -Script (Join-Path $script:RoomsDir 'Start-Room.ps1') -Arguments @(
      '-Room', 'workshop', '-Root', $script:BaseA, '-DryRun', '-Port', [string]$allowPort, '-AllowEnv', 'ZCODE_API_KEY')
    Assert-Equal 0 $allowed.ExitCode 'T2 -AllowEnv dry run exits 0'
    Assert-Match $allowed.StdOut 'allow-list:.*ZCODE_API_KEY' 'T2 -AllowEnv names the explicit pass-through'
    Assert-NotMatch $allowed.StdOut ([regex]::Escape($script:WorkshopSecret)) 'T2 -AllowEnv dry run never prints the value'
    $badAllowPort = Get-FreeTcpPort
    $badAllow = Invoke-RoomTool -Script (Join-Path $script:RoomsDir 'Start-Room.ps1') -Arguments @(
      '-Room', 'clinic', '-Root', $script:BaseA, '-DryRun', '-Port', [string]$badAllowPort, '-AllowEnv', 'DSH_SESSION_ID')
    Assert-Equal 2 $badAllow.ExitCode 'T2 -AllowEnv refuses a Harness variable'

    Assert-TreeUnchanged -Before $before -After (Get-TreeMap $script:BaseA) -Name 'T2 dry runs wrote nothing into the rooms'
  }

  Invoke-Case 'T3: Start-Room refusals and marker validation' {
    $layoutWorkshop = $script:LayoutWorkshopA
    $listener = New-Object System.Net.Sockets.TcpListener([System.Net.IPAddress]::Loopback, 0)
    $listener.Start()
    try {
      $busyPort = ([System.Net.IPEndPoint]$listener.LocalEndpoint).Port
      $busy = Invoke-RoomTool -Script (Join-Path $script:RoomsDir 'Start-Room.ps1') -Arguments @(
        '-Room', 'workshop', '-Root', $script:BaseA, '-Port', [string]$busyPort)
      Assert-Equal 4 $busy.ExitCode 'T3 a busy port is refused with exit 4'
      Assert-Match $busy.StdErr 'already in use' 'T3 busy-port refusal is reported'
      Assert-PathMissing $layoutWorkshop.PidPath 'T3 busy-port refusal leaves no PID file'
    } finally {
      $listener.Stop()
    }

    $forgedBase = New-TestBase 't3-forged'
    $forgedBaseLayout = Get-RoomLayout -Root $forgedBase -Room 'clinic'
    $created = Invoke-RoomTool -Script (Join-Path $script:RoomsDir 'New-Room.ps1') -Arguments @(
      '-Room', 'clinic', '-Root', $forgedBase)
    Assert-Equal 0 $created.ExitCode 'T3 forged-marker setup room created'
    $marker = Read-TestJson $forgedBaseLayout.MarkerPath
    $marker | Add-Member -NotePropertyName home -NotePropertyValue $script:FakeLiveHome -Force
    Write-RoomJsonFile $forgedBaseLayout.MarkerPath $marker
    $forgedStart = Invoke-RoomTool -Script (Join-Path $script:RoomsDir 'Start-Room.ps1') -Arguments @(
      '-Room', 'clinic', '-Root', $forgedBase)
    Assert-Equal 3 $forgedStart.ExitCode 'T3 a marker that names another home is refused'
    Assert-Match $forgedStart.StdErr 'another home' 'T3 forged-marker refusal is reported'

    $permissionBase = New-TestBase 't3-permission'
    $permissionLayout = Get-RoomLayout -Root $permissionBase -Room 'clinic'
    $created = Invoke-RoomTool -Script (Join-Path $script:RoomsDir 'New-Room.ps1') -Arguments @(
      '-Room', 'clinic', '-Root', $permissionBase)
    Assert-Equal 0 $created.ExitCode 'T3 permission-tamper setup room created'
    $marker = Read-TestJson $permissionLayout.MarkerPath
    $marker | Add-Member -NotePropertyName permissionMode -NotePropertyValue 'danger-full-access' -Force
    Write-RoomJsonFile $permissionLayout.MarkerPath $marker
    $permissionStart = Invoke-RoomTool -Script (Join-Path $script:RoomsDir 'Start-Room.ps1') -Arguments @(
      '-Room', 'clinic', '-Root', $permissionBase)
    Assert-Equal 3 $permissionStart.ExitCode 'T3 a marker that raises the permission mode is refused'
    Assert-Match $permissionStart.StdErr 'permission mode' 'T3 permission-tamper refusal is reported'

    $unmarkedBase = New-TestBase 't3-unmarked'
    New-Item -ItemType Directory -Path (Join-Path $unmarkedBase 'rooms\workshop') -Force | Out-Null
    $unmarked = Invoke-RoomTool -Script (Join-Path $script:RoomsDir 'Start-Room.ps1') -Arguments @(
      '-Room', 'workshop', '-Root', $unmarkedBase)
    Assert-Equal 3 $unmarked.ExitCode 'T3 Start-Room refuses an unmarked room directory'
    Assert-Match $unmarked.StdErr 'unmarked' 'T3 Start-Room unmarked refusal is reported'

    # The two intentionally tampered rooms must not survive into the final marker
    # sweep; nothing else references them.
    Remove-Item -LiteralPath $forgedBase -Recurse -Force -ErrorAction SilentlyContinue
    Remove-Item -LiteralPath $permissionBase -Recurse -Force -ErrorAction SilentlyContinue
    Assert-PathMissing $forgedBaseLayout.RoomRoot 'T3 the tampered marker room was removed'

    Assert-TreeUnchanged -Before $script:InitialLiveMap -After (Get-TreeMap $script:FakeLiveHome) -Name 'T3 start refusals left the fake live home untouched'
  }

  Invoke-Case 'T4: Stop-Room kills only its own validated PID and refuses forged records' {
    $baseK = New-TestBase 't4-kill'
    $created = Invoke-RoomTool -Script (Join-Path $script:RoomsDir 'New-Room.ps1') -Arguments @(
      '-Room', 'workshop', '-Root', $baseK)
    Assert-Equal 0 $created.ExitCode 'T4 workshop room created'
    $layout = Get-RoomLayout -Root $baseK -Room 'workshop'

    $subject = Start-DummyProcess -MarkerToken $layout.RoomRoot
    $control = Start-DummyProcess -MarkerToken $null
    Start-Sleep -Milliseconds 700
    [void](Add-PidRecordForProcess -Layout $layout -Process $subject -Port 61111)
    Assert-PathExists $layout.PidPath 'T4 a valid PID record was written'

    $dry = Invoke-RoomTool -Script (Join-Path $script:RoomsDir 'Stop-Room.ps1') -Arguments @(
      '-Room', 'workshop', '-Root', $baseK, '-DryRun')
    Assert-Equal 0 $dry.ExitCode 'T4 Stop-Room -DryRun exits 0'
    Assert-Match $dry.StdOut 'WOULD STOP' 'T4 Stop-Room -DryRun reports the target'
    Assert-True ($null -ne (Get-Process -Id $subject.Id -ErrorAction SilentlyContinue)) 'T4 -DryRun left the process running'
    Assert-PathExists $layout.PidPath 'T4 -DryRun kept the PID file'

    $token = Read-TestJson $layout.PidPath
    Assert-Equal 'linhome-room-server' ([string]$token.kind) 'T4 PID record kind'
    Assert-True ((Test-RoomPathEqual ([string]$token.home) $layout.Home)) 'T4 PID record names the room home'

    $stopped = Invoke-RoomTool -Script (Join-Path $script:RoomsDir 'Stop-Room.ps1') -Arguments @(
      '-Room', 'workshop', '-Root', $baseK)
    Assert-Equal 0 $stopped.ExitCode 'T4 Stop-Room on a valid record exits 0'
    Assert-Match $stopped.StdOut 'STOPPED room=workshop' 'T4 Stop-Room reports the stopped room'
    Assert-True (Wait-ProcessGone -ProcessId $subject.Id -TimeoutSeconds 10) 'T4 the recorded process is gone'
    Assert-True ($null -ne (Get-Process -Id $control.Id -ErrorAction SilentlyContinue)) 'T4 an unrelated process is untouched'
    Assert-PathMissing $layout.PidPath 'T4 the PID file is removed after a stop'

    $control2 = Start-DummyProcess -MarkerToken $null
    Start-Sleep -Milliseconds 700
    Write-ForgedPidRecord -Layout $layout -Process $control2
    $forged = Invoke-RoomTool -Script (Join-Path $script:RoomsDir 'Stop-Room.ps1') -Arguments @(
      '-Room', 'workshop', '-Root', $baseK)
    Assert-Equal 3 $forged.ExitCode 'T4 Stop-Room refuses a forged PID record'
    Assert-Match $forged.StdErr 'not a valid record' 'T4 forged-record refusal is reported'
    Assert-True ($null -ne (Get-Process -Id $control2.Id -ErrorAction SilentlyContinue)) 'T4 a refused record kills nothing'
    Assert-PathExists $layout.PidPath 'T4 a refused record is left in place'
    Remove-Item -LiteralPath $layout.PidPath -Force -ErrorAction SilentlyContinue
    Stop-Process -Id $control2.Id -Force -ErrorAction SilentlyContinue

    $notRunning = Invoke-RoomTool -Script (Join-Path $script:RoomsDir 'Stop-Room.ps1') -Arguments @(
      '-Room', 'workshop', '-Root', $baseK)
    Assert-Equal 0 $notRunning.ExitCode 'T4 Stop-Room with no PID file exits 0'
    Assert-Match $notRunning.StdOut 'not running' 'T4 Stop-Room reports there is nothing to stop'

    $subject2 = Start-DummyProcess -MarkerToken $layout.RoomRoot
    Start-Sleep -Milliseconds 700
    [void](Add-PidRecordForProcess -Layout $layout -Process $subject2 -Port 61113)
    $secondStart = Invoke-RoomTool -Script (Join-Path $script:RoomsDir 'Start-Room.ps1') -Arguments @(
      '-Room', 'workshop', '-Root', $baseK)
    Assert-Equal 3 $secondStart.ExitCode 'T4 a running room cannot be started twice'
    Assert-Match $secondStart.StdErr 'already running' 'T4 double-start refusal is reported'
    Assert-True ($null -ne (Get-Process -Id $subject2.Id -ErrorAction SilentlyContinue)) 'T4 double-start refusal killed nothing'

    $reset = Invoke-RoomTool -Script (Join-Path $script:RoomsDir 'Reset-Room.ps1') -Arguments @(
      '-Room', 'workshop', '-Root', $baseK, '-Force')
    Assert-Equal 0 $reset.ExitCode 'T4 Reset-Room -Force is the validated kill switch'
    Assert-True (Wait-ProcessGone -ProcessId $subject2.Id -TimeoutSeconds 10) 'T4 the reset stopped the recorded process'
    Assert-PathExists $layout.MarkerPath 'T4 the reset recreated the room marker'
    Assert-PathExists $layout.Home 'T4 the reset recreated the room home' -Directory
    Assert-PathMissing $layout.PidPath 'T4 the reset removed the stale PID file'
    Assert-True ($null -ne (Get-Process -Id $control.Id -ErrorAction SilentlyContinue)) 'T4 the kill switch touched no other process'
    Stop-Process -Id $control.Id -Force -ErrorAction SilentlyContinue
    Assert-True (Wait-ProcessGone -ProcessId $control.Id -TimeoutSeconds 5) 'T4 the final control process was cleaned up'
  }

  Invoke-Case 'T5: Reset-Room refuses home, requires -Force, wipes and recreates' {
    $baseR = New-TestBase 't5-reset'
    foreach ($roomName in @('home', 'clinic', 'workshop')) {
      $created = Invoke-RoomTool -Script (Join-Path $script:RoomsDir 'New-Room.ps1') -Arguments @(
        '-Room', $roomName, '-Root', $baseR)
      Assert-Equal 0 $created.ExitCode ('T5 ' + $roomName + ' room created')
    }
    $layoutHome = Get-RoomLayout -Root $baseR -Room 'home'
    $layoutClinic = Get-RoomLayout -Root $baseR -Room 'clinic'
    $layoutWorkshop = Get-RoomLayout -Root $baseR -Room 'workshop'
    Write-TestFile (Join-Path $layoutHome.RoomRoot 'home-sentinel.txt') 'keep me'
    Write-TestFile (Join-Path $layoutWorkshop.Work 'workshop-sentinel.txt') 'wipe me'
    Write-TestFile (Join-Path $layoutClinic.Work 'clinic-sentinel.txt') 'wipe me too'

    $homeReset = Invoke-RoomTool -Script (Join-Path $script:RoomsDir 'Reset-Room.ps1') -Arguments @(
      '-Room', 'home', '-Root', $baseR, '-Force')
    Assert-Equal 3 $homeReset.ExitCode 'T5 Reset-Room refuses home even with -Force'
    Assert-PathExists (Join-Path $layoutHome.RoomRoot 'home-sentinel.txt') 'T5 the home room tree is untouched'

    $noForce = Invoke-RoomTool -Script (Join-Path $script:RoomsDir 'Reset-Room.ps1') -Arguments @(
      '-Room', 'workshop', '-Root', $baseR)
    Assert-Equal 3 $noForce.ExitCode 'T5 Reset-Room without -Force is refused'
    Assert-Match $noForce.StdErr 'pass -Force' 'T5 the missing -Force refusal is explicit'
    Assert-PathExists (Join-Path $layoutWorkshop.Work 'workshop-sentinel.txt') 'T5 the refused reset wiped nothing'

    $resetDry = Invoke-RoomTool -Script (Join-Path $script:RoomsDir 'Reset-Room.ps1') -Arguments @(
      '-Room', 'workshop', '-Root', $baseR, '-DryRun')
    Assert-Equal 0 $resetDry.ExitCode 'T5 Reset-Room -DryRun exits 0'
    Assert-Match $resetDry.StdOut 'requires -Force' 'T5 the dry run names the -Force requirement'
    Assert-PathExists (Join-Path $layoutWorkshop.Work 'workshop-sentinel.txt') 'T5 the reset dry run wiped nothing'

    $clinicReset = Invoke-RoomTool -Script (Join-Path $script:RoomsDir 'Reset-Room.ps1') -Arguments @(
      '-Room', 'clinic', '-Root', $baseR, '-Force')
    Assert-Equal 0 $clinicReset.ExitCode 'T5 Reset-Room clinic -Force exits 0'
    Assert-Match $clinicReset.StdOut 'RESET room=clinic' 'T5 the clinic reset is reported'
    Assert-PathMissing (Join-Path $layoutClinic.Work 'clinic-sentinel.txt') 'T5 the clinic reset wiped the room tree'
    Assert-PathExists $layoutClinic.MarkerPath 'T5 the clinic reset recreated the marker'
    Assert-Equal 63701 ([int](Read-TestJson $layoutClinic.MarkerPath).port) 'T5 the clinic reset kept the recorded port'
    Assert-PathExists (Join-Path $layoutClinic.RoomRoot 'REPAIR.txt') 'T5 the clinic reset recreated the repair runbook'

    $workshopReset = Invoke-RoomTool -Script (Join-Path $script:RoomsDir 'Reset-Room.ps1') -Arguments @(
      '-Room', 'workshop', '-Root', $baseR, '-Force')
    Assert-Equal 0 $workshopReset.ExitCode 'T5 Reset-Room workshop -Force exits 0'
    Assert-PathMissing (Join-Path $layoutWorkshop.Work 'workshop-sentinel.txt') 'T5 the workshop reset wiped the room tree'
    Assert-PathExists $layoutWorkshop.MarkerPath 'T5 the workshop reset recreated the marker'
    Assert-PathExists (Join-Path $layoutWorkshop.RoomRoot 'README.txt') 'T5 the workshop reset recreated the disposable notice'

    $unmarkedBase = New-TestBase 't5-unmarked'
    New-Item -ItemType Directory -Path (Join-Path $unmarkedBase 'rooms\clinic') -Force | Out-Null
    $unmarked = Invoke-RoomTool -Script (Join-Path $script:RoomsDir 'Reset-Room.ps1') -Arguments @(
      '-Room', 'clinic', '-Root', $unmarkedBase, '-Force')
    Assert-Equal 3 $unmarked.ExitCode 'T5 Reset-Room refuses an unmarked directory'
  }

  Invoke-Case 'T6: Repair-Home uses explicit paths only and repairs after a snapshot' {
    $baseH = New-TestBase 't6-repair'
    foreach ($roomName in @('home', 'clinic')) {
      $created = Invoke-RoomTool -Script (Join-Path $script:RoomsDir 'New-Room.ps1') -Arguments @(
        '-Room', $roomName, '-Root', $baseH)
      Assert-Equal 0 $created.ExitCode ('T6 ' + $roomName + ' room created')
    }
    $layoutHome = Get-RoomLayout -Root $baseH -Room 'home'
    $layoutClinic = Get-RoomLayout -Root $baseH -Room 'clinic'
    $snapshotStore = Join-Path $layoutClinic.Work 'snapshots'
    $hostHome = Join-Path $script:TempRoot 'repair-host\home'
    Write-TestFile (Join-Path $hostHome 'profile.txt') 'profile-value'
    Write-TestFile (Join-Path $hostHome 'sessions\s1.jsonl') '{"x":1}'
    Write-TestFile (Join-Path $hostHome '.credentials.yaml') 'secret: host-only'
    Write-TestFile (Join-Path $hostHome 'profiles\web\cordis.patch.yml') "[]`n"
    $hostBefore = Get-TreeMap $hostHome

    $noSnapshots = Invoke-RoomTool -Script (Join-Path $script:RoomsDir 'Repair-Home.ps1') -Arguments @(
      '-Home', $hostHome, '-Backup')
    Assert-Equal 2 $noSnapshots.ExitCode 'T6 backup without -SnapshotsDir exits 2'
    Assert-Match $noSnapshots.StdErr '-SnapshotsDir' 'T6 the explicit snapshot-store requirement is reported'

    $diagnose = Invoke-RoomTool -Script (Join-Path $script:RoomsDir 'Repair-Home.ps1') -Arguments @(
      '-Home', $hostHome, '-SnapshotsDir', $snapshotStore, '-Diagnose')
    Assert-Equal 0 $diagnose.ExitCode 'T6 diagnose exits 0'
    Assert-Match $diagnose.StdOut 'files:' 'T6 diagnose reports the file count'
    Assert-Match $diagnose.StdOut 'credentials file:\s+present' 'T6 diagnose reports credentials presence without contents'
    Assert-NotMatch $diagnose.StdOut 'host-only' 'T6 diagnose never prints credential values'
    Assert-TreeUnchanged -Before $hostBefore -After (Get-TreeMap $hostHome) -Name 'T6 diagnose wrote nothing'

    $backup = Invoke-RoomTool -Script (Join-Path $script:RoomsDir 'Repair-Home.ps1') -Arguments @(
      '-Home', $hostHome, '-SnapshotsDir', $snapshotStore, '-Backup', '-Label', 't6-test')
    Assert-Equal 0 $backup.ExitCode 'T6 backup exits 0'
    Assert-Match $backup.StdOut 'BACKUP OK' 'T6 backup is reported'
    Assert-PathExists (Join-Path $snapshotStore 'serie.json') 'T6 backup wrote a snapshot chain'
    Assert-TreeUnchanged -Before $hostBefore -After (Get-TreeMap $hostHome) -Name 'T6 a backup leaves the source home unchanged'
    $serie = Read-TestJson (Join-Path $snapshotStore 'serie.json')
    $snapshotId = [string]$serie.lastKnownGood
    Assert-Match $snapshotId '^[A-Za-z0-9][A-Za-z0-9._-]+$' 'T6 the backup recorded a snapshot id'
    $snapshotCount = @($serie.snapshots).Count

    $backupDry = Invoke-RoomTool -Script (Join-Path $script:RoomsDir 'Repair-Home.ps1') -Arguments @(
      '-Home', $hostHome, '-SnapshotsDir', $snapshotStore, '-Backup', '-DryRun')
    Assert-Equal 0 $backupDry.ExitCode 'T6 backup -DryRun exits 0'
    $serieAfterDry = Read-TestJson (Join-Path $snapshotStore 'serie.json')
    Assert-Equal $snapshotCount (@($serieAfterDry.snapshots).Count) 'T6 backup -DryRun created no snapshot'

    $list = Invoke-RoomTool -Script (Join-Path $script:RoomsDir 'Repair-Home.ps1') -Arguments @(
      '-Home', $hostHome, '-SnapshotsDir', $snapshotStore, '-List')
    Assert-Equal 0 $list.ExitCode 'T6 list exits 0'
    Assert-Match $list.StdOut ([regex]::Escape($snapshotId)) 'T6 list shows the recorded snapshot'

    $restoreOpen = Invoke-RoomTool -Script (Join-Path $script:RoomsDir 'Repair-Home.ps1') -Arguments @(
      '-Home', $hostHome, '-SnapshotsDir', $snapshotStore, '-Restore', $snapshotId)
    Assert-Equal 3 $restoreOpen.ExitCode 'T6 a restore without -HomeStopped is refused'
    Assert-Match $restoreOpen.StdErr '-HomeStopped' 'T6 the -HomeStopped requirement is reported'
    Assert-TreeUnchanged -Before $hostBefore -After (Get-TreeMap $hostHome) -Name 'T6 the refused restore wrote nothing'

    $restoreUnknown = Invoke-RoomTool -Script (Join-Path $script:RoomsDir 'Repair-Home.ps1') -Arguments @(
      '-Home', $hostHome, '-SnapshotsDir', $snapshotStore, '-Restore', 'no-such-snapshot', '-HomeStopped')
    Assert-Equal 3 $restoreUnknown.ExitCode 'T6 an unknown snapshot id is refused'

    $insideStore = Invoke-RoomTool -Script (Join-Path $script:RoomsDir 'Repair-Home.ps1') -Arguments @(
      '-Home', $hostHome, '-SnapshotsDir', (Join-Path $hostHome 'snapshots'), '-Backup')
    Assert-Equal 3 $insideStore.ExitCode 'T6 a snapshot store inside the home is refused'

    Remove-Item -LiteralPath (Join-Path $hostHome 'profile.txt') -Force
    $restore = Invoke-RoomTool -Script (Join-Path $script:RoomsDir 'Repair-Home.ps1') -Arguments @(
      '-Home', $hostHome, '-SnapshotsDir', $snapshotStore, '-Restore', $snapshotId, '-HomeStopped')
    Assert-Equal 0 $restore.ExitCode 'T6 a stopped home restores with an explicit snapshot'
    Assert-Match $restore.StdOut 'RESTORED' 'T6 the restore is reported'
    Assert-Equal 'profile-value' (Read-TestTextFile (Join-Path $hostHome 'profile.txt')) 'T6 the restored file has the snapshot content'
    $serieAfterRestore = Read-TestJson (Join-Path $snapshotStore 'serie.json')
    Assert-True (@($serieAfterRestore.snapshots).Count -ge ($snapshotCount + 1)) 'T6 the restore wrote a pre-restore snapshot'
    $restoreLabels = @($serieAfterRestore.snapshots | ForEach-Object { [string]$_.label })
    Assert-True ($restoreLabels -contains 'pre-restore') 'T6 the pre-restore snapshot is labelled'

    $runningHome = Start-DummyProcess -MarkerToken $layoutHome.RoomRoot
    Start-Sleep -Milliseconds 700
    [void](Add-PidRecordForProcess -Layout $layoutHome -Process $runningHome -Port 61114)
    $backupRunning = Invoke-RoomTool -Script (Join-Path $script:RoomsDir 'Repair-Home.ps1') -Arguments @(
      '-Home', $layoutHome.Home, '-SnapshotsDir', $snapshotStore, '-Backup')
    Assert-Equal 3 $backupRunning.ExitCode 'T6 a backup of a running room home is refused'
    Assert-Match $backupRunning.StdErr 'running' 'T6 the running-home backup refusal is reported'
    $restoreRunning = Invoke-RoomTool -Script (Join-Path $script:RoomsDir 'Repair-Home.ps1') -Arguments @(
      '-Home', $layoutHome.Home, '-SnapshotsDir', $snapshotStore, '-Restore', $snapshotId, '-HomeStopped')
    Assert-Equal 3 $restoreRunning.ExitCode 'T6 a restore over a running room home is refused'
    Assert-True ($null -ne (Get-Process -Id $runningHome.Id -ErrorAction SilentlyContinue)) 'T6 the refused repair left the running room alone'
    Remove-Item -LiteralPath $layoutHome.PidPath -Force -ErrorAction SilentlyContinue
    Stop-Process -Id $runningHome.Id -Force -ErrorAction SilentlyContinue

    $liveDiagnose = Invoke-RoomTool -Script (Join-Path $script:RoomsDir 'Repair-Home.ps1') -Arguments @(
      '-Home', $script:FakeLiveHome, '-Diagnose')
    Assert-Equal 0 $liveDiagnose.ExitCode 'T6 diagnose of the live home is read-only and allowed'
    Assert-Match $liveDiagnose.StdOut 'live Harness home' 'T6 diagnose identifies the live Harness home'
    Assert-TreeUnchanged -Before $script:InitialLiveMap -After (Get-TreeMap $script:FakeLiveHome) -Name 'T6 diagnose of the fake live home wrote nothing'
  }

  Invoke-Case 'T7: a real room server starts on its own home and stops cleanly' {
    $layout = $null
    try {
      $baseS = New-TestBase 't7-server'
      $created = Invoke-RoomTool -Script (Join-Path $script:RoomsDir 'New-Room.ps1') -Arguments @(
        '-Room', 'workshop', '-Root', $baseS)
      Assert-Equal 0 $created.ExitCode 'T7 workshop room created'
      $layout = Get-RoomLayout -Root $baseS -Room 'workshop'
      if ($SkipServerStart.IsPresent) {
        Add-Skip 'T7 real dsh web start/stop' '-SkipServerStart was passed'
      } else {
        $cliEntry = Join-Path $script:RepoRoot 'apps\cli\lib\bin.js'
        if (-not (Test-Path -LiteralPath $cliEntry -PathType Leaf)) {
          Add-Skip 'T7 real dsh web start/stop' 'checkout is not built (apps\cli\lib\bin.js missing)'
        } else {
          $liveBefore = Get-TreeMap $script:FakeLiveHome
          $homeBefore = Get-TreeMap $layout.Home
          $port = Get-FreeTcpPort
          $script:ActivePort = $port
          $start = Invoke-RoomTool -Script (Join-Path $script:RoomsDir 'Start-Room.ps1') -Arguments @(
            '-Room', 'workshop', '-Root', $baseS, '-Port', [string]$port,
            '-StartupTimeoutSeconds', [string]$StartupTimeoutSeconds)
          Assert-Equal 0 $start.ExitCode 'T7 Start-Room starts a real server'
          Assert-Match $start.StdOut 'STARTED room=workshop' 'T7 the start is reported'
          Assert-Match $start.StdOut ('127\.0\.0\.1:' + $port) 'T7 the printed URL uses the requested port'
          Assert-PathExists $layout.PidPath 'T7 a PID file was written'
          Assert-True (Wait-PortOpen -PortNumber $port -TimeoutSeconds 10) 'T7 the server port answers'
          Assert-Equal 401 (Get-HttpStatus ('http://127.0.0.1:' + $port + '/')) 'T7 GET / answers with the auth fence'

          $record = Read-TestJson $layout.PidPath
          Assert-Equal 'linhome-room-server' ([string]$record.kind) 'T7 the PID record has the room-server kind'
          Assert-Equal 'workshop' ([string]$record.room) 'T7 the PID record names the room'
          Assert-True ((Test-RoomPathEqual ([string]$record.home) $layout.Home)) 'T7 the PID record names the room home'
          Assert-Equal $port ([int]$record.port) 'T7 the PID record names the live port'
          $valid = Test-RoomPidRecord -Record $record -Layout $layout
          Assert-Equal 'running' ([string]$valid.State) 'T7 the PID record validates against the live process'

          $profileRoot = Join-Path $layout.Home 'profiles\web'
          Assert-PathExists (Join-Path $profileRoot 'cordis.yml') 'T7 the room home gained the web profile root config'
          Assert-PathExists (Join-Path $profileRoot 'cordis.patch.yml') 'T7 the room home gained the web profile patch layer'
          Assert-PathExists (Join-Path $layout.Home 'storages\workspace.json') 'T7 the room home gained the workspace record'
          $credentialsText = Read-TestTextFile (Join-Path $layout.Home '.credentials.yaml')
          Assert-True ($credentialsText.Length -ge 0) 'T7 the room home owns its credentials file'
          Assert-True ($credentialsText.IndexOf($script:LiveSecret, [System.StringComparison]::Ordinal) -lt 0) 'T7 the room credentials file does not contain the live secret'
          Assert-True ((Find-LeakedText -Root $layout.Home -Needle $script:LiveSecret) -eq $null) 'T7 nothing in the room home contains the live secret'
          Assert-TreeUnchanged -Before $liveBefore -After (Get-TreeMap $script:FakeLiveHome) -Name 'T7 the server wrote nothing into the fake live home'
          Assert-True ((Find-LeakedText -Root $layout.Home -Needle $script:WorkshopSecret) -eq $null) 'T7 the workshop env credential was not written to the room home'

          $serverLog = ''
          $logDeadline = (Get-Date).AddSeconds(10)
          while ((Get-Date) -lt $logDeadline) {
            $serverLog = Read-TestTextFile $layout.ServerLogPath
            if ($serverLog -match 'dsh web: http://127\.0\.0\.1:') { break }
            Start-Sleep -Milliseconds 250
          }
          Assert-Match $serverLog 'dsh web: http://127\.0\.0\.1:' 'T7 the server log captures the web URL'
          Assert-Match $serverLog 'Start-Room\.ps1 room=workshop' 'T7 the server log records the room start header'
          Assert-Match (Read-TestTextFile $layout.RoomLogPath) 'start' 'T7 the room log records the start'

          $second = Invoke-RoomTool -Script (Join-Path $script:RoomsDir 'Start-Room.ps1') -Arguments @(
            '-Room', 'workshop', '-Root', $baseS, '-Port', [string]$port)
          Assert-Equal 3 $second.ExitCode 'T7 the running room refuses a second start'
          Assert-Match $second.StdErr 'already running' 'T7 the double-start refusal is reported'

          $stop = Invoke-RoomTool -Script (Join-Path $script:RoomsDir 'Stop-Room.ps1') -Arguments @(
            '-Room', 'workshop', '-Root', $baseS)
          Assert-Equal 0 $stop.ExitCode 'T7 Stop-Room stops the real server'
          Assert-Match $stop.StdOut 'STOPPED room=workshop' 'T7 the stop is reported'
          Assert-True (Wait-PortClosed -PortNumber $port -TimeoutSeconds 20) 'T7 the port is closed after the stop'
          Assert-PathMissing $layout.PidPath 'T7 the PID file is removed after the stop'
          Start-Sleep -Milliseconds 500
          Assert-Equal 0 (@(Get-NodeProcessesForPort -PortNumber $port).Count) 'T7 no server process is left behind'
          Assert-Match (Read-TestTextFile $layout.RoomLogPath) 'stopped' 'T7 the room log records the stop'
          Assert-TreeUnchanged -Before $liveBefore -After (Get-TreeMap $script:FakeLiveHome) -Name 'T7 the stop wrote nothing into the fake live home'
          Assert-True ((Get-TreeMap $layout.Home).Files.Count -gt $homeBefore.Files.Count) 'T7 the server wrote its own home'
          $script:ActivePort = 0
          $script:ActiveServer = $null
        }
      }
    } finally {
      if ($null -ne $layout -and (Test-Path -LiteralPath $layout.PidPath -PathType Leaf)) {
        try {
          [void](Invoke-RoomTool -Script (Join-Path $script:RoomsDir 'Stop-Room.ps1') -Arguments @(
            '-Room', 'workshop', '-Root', (Split-Path -Parent (Split-Path -Parent $layout.RoomRoot))))
        } catch {
          Write-Host ('  FAIL  T7 cleanup stop threw: ' + $_.Exception.Message) -ForegroundColor Red
        }
      }
      $script:ActivePort = 0
    }
  }

  Invoke-Case 'T8: final isolation invariants' {
    Assert-TreeUnchanged -Before $script:InitialLiveMap -After (Get-TreeMap $script:FakeLiveHome) -Name 'T8 the fake live home is byte-identical at the end'
    Assert-TreeUnchanged -Before $initialAgentsMap -After (Get-TreeMap $script:FakeAgentsHome) -Name 'T8 the fake shared agents root is byte-identical at the end'
    $leaks = New-Object 'System.Collections.Generic.List[string]'
    foreach ($directory in @(Get-ChildItem -LiteralPath $script:TempRoot -Directory -Force -ErrorAction SilentlyContinue)) {
      if ($directory.Name -eq 'fake-user') { continue }
      $leak = Find-LeakedText -Root $directory.FullName -Needle $script:LiveSecret
      if ($null -ne $leak) { $leaks.Add($leak) }
    }
    Add-Check ($leaks.Count -eq 0) 'T8 no room, snapshot, or log file contains the live secret'
    foreach ($leak in $leaks) { Write-Host ('        leaked: ' + $leak) -ForegroundColor DarkYellow }

    $roomMarkers = @(Get-ChildItem -LiteralPath $script:TempRoot -Recurse -Force -File -Filter 'room.json' -ErrorAction SilentlyContinue)
    Assert-True ($roomMarkers.Count -ge 5) 'T8 the suite created several room markers'
    $badMarkers = 0
    foreach ($roomMarker in $roomMarkers) {
      $roomRoot = Split-Path -Parent $roomMarker.FullName
      $roomsRoot = Split-Path -Parent $roomRoot
      $root = Split-Path -Parent $roomsRoot
      $marker = Read-TestJson $roomMarker.FullName
      try {
        $layout = Get-RoomLayout -Root $root -Room ([string]$marker.room)
        [void](Read-RoomMarker $layout)
      } catch {
        $badMarkers++
        Write-Host ('        unreadable marker: ' + $roomMarker.FullName + ' (' + $_.Exception.Message + ')') -ForegroundColor DarkYellow
      }
    }
    Assert-Equal 0 $badMarkers 'T8 every generated room marker validates against its layout'
    Assert-Equal 0 (@($script:TrackedProcesses | Where-Object { $null -ne $_ -and -not $_.HasExited }).Count) 'T8 every dummy test process has exited'
  }

  Write-Host ''
  Write-Host ('Checks: ' + $script:Checks + '; failures: ' + $script:Failures + '; skips: ' + $script:Skips)
  if ($script:Failures -eq 0 -and $script:Checks -gt 0) {
    $script:ResultCode = 0
    Write-Host 'ALL ROOM TESTS PASSED' -ForegroundColor Green
  } else {
    Write-Host 'ROOM TESTS FAILED' -ForegroundColor Red
  }
} catch {
  $script:Failures++
  Write-Host ('FATAL: ' + $_.Exception.Message) -ForegroundColor Red
  if ($_.ScriptStackTrace) { Write-Host $_.ScriptStackTrace -ForegroundColor DarkYellow }
} finally {
  # Stop anything a failed case left behind before restoring the environment.
  if ($script:ActivePort -gt 0) {
    foreach ($process in @(Get-NodeProcessesForPort -PortNumber $script:ActivePort)) {
      Start-Process -FilePath 'taskkill.exe' -ArgumentList @('/PID', [string]$process.ProcessId, '/T', '/F') `
        -Wait -WindowStyle Hidden -ErrorAction SilentlyContinue | Out-Null
    }
  }
  Stop-TrackedProcesses
  Restore-SavedEnvironment
  if (-not $KeepTemps.IsPresent -and (Test-Path -LiteralPath $script:TempRoot)) {
    $tempFull = [System.IO.Path]::GetFullPath($script:TempRoot)
    $tempBase = [System.IO.Path]::GetFullPath($baseTemp)
    if ($tempFull.StartsWith($tempBase, [System.StringComparison]::OrdinalIgnoreCase)) {
      Remove-Item -LiteralPath $tempFull -Recurse -Force -ErrorAction SilentlyContinue
    }
  } elseif ($KeepTemps.IsPresent) {
    Write-Host ('Kept test tree: ' + $script:TempRoot)
  }
}

exit $script:ResultCode
