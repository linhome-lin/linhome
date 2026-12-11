# Self-contained functional test for the portable Linhome launcher.
#
# The test copies launcher.ps1 and launcher.cmd into a unique temporary kit whose
# layout is <temp>\Linhome\tools\portable, points LINHOME_REPO_ROOT at this
# checkout, and never writes to the live DSH home. It validates -DryRun and the
# busy-port refusal, then starts the real web server on a free loopback port with
# a 60 second readiness deadline and verifies:
#   a) the alternate home gained the boot files (profiles\web, storages, ...)
#   b) http://127.0.0.1:<port>/ responds (401 auth fence) and the printed
#      token URL returns the HTML page (200)
#   c) the live %USERPROFILE%\.dsh home gained no profile or marker file
# Every started process tree is stopped, and the temp tree is removed, before the
# script exits.
[CmdletBinding()]
param(
  # Parent directory for the throwaway test tree. Defaults to the OS temp dir.
  [string]$TestRoot,

  # Readiness deadline for the real web start, in seconds.
  [int]$StartupTimeoutSeconds = 60
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'

$script:RepoRoot = Split-Path -Parent (Split-Path -Parent $PSScriptRoot)
$script:Launcher = Join-Path $script:RepoRoot 'tools\portable\launcher.ps1'
$script:LauncherCmd = Join-Path $script:RepoRoot 'tools\portable\launcher.cmd'
$script:GitIgnore = Join-Path $script:RepoRoot '.gitignore'
$script:PowerShell = (Get-Command powershell.exe -ErrorAction Stop).Source
$script:UserProfile = $env:USERPROFILE
if ([string]::IsNullOrWhiteSpace($script:UserProfile)) {
  $script:UserProfile = [Environment]::GetFolderPath('UserProfile')
}
$script:LiveHome = Join-Path $script:UserProfile '.dsh'
$script:Checks = 0
$script:Failures = 0
$script:Processes = New-Object 'System.Collections.Generic.List[System.Diagnostics.Process]'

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

function Assert-Equal {
  param($Expected, $Actual, [string]$Name)
  $passed = $Expected -eq $Actual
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

function Read-TextFile {
  param([string]$Path)
  if (-not (Test-Path -LiteralPath $Path -PathType Leaf)) { return '' }
  try {
    return [System.IO.File]::ReadAllText($Path)
  } catch [System.IO.IOException] {
    # AppendAllText briefly holds the file; retry once after the writer closes.
    Start-Sleep -Milliseconds 200
    try { return [System.IO.File]::ReadAllText($Path) } catch [System.IO.IOException] { return '' }
  }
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

function Restore-EnvironmentVariable {
  param([string]$Name, [string]$Value)
  if ($null -eq $Value) {
    Remove-Item -LiteralPath ('Env:\' + $Name) -ErrorAction SilentlyContinue
  } else {
    Set-Item -LiteralPath ('Env:\' + $Name) -Value $Value
  }
}

function Test-PortOpen {
  param([int]$Port)
  $client = New-Object System.Net.Sockets.TcpClient
  try {
    $client.Connect('127.0.0.1', $Port)
    return $true
  } catch [System.Net.Sockets.SocketException] {
    return $false
  } finally {
    $client.Dispose()
  }
}

function Wait-PortClosed {
  param([int]$Port, [int]$TimeoutSeconds = 15)
  $deadline = (Get-Date).AddSeconds($TimeoutSeconds)
  while ((Get-Date) -lt $deadline) {
    if (-not (Test-PortOpen $Port)) { return $true }
    Start-Sleep -Milliseconds 300
  }
  return -not (Test-PortOpen $Port)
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

function Get-TokenPage {
  param([string]$Url)
  try {
    $session = New-Object Microsoft.PowerShell.Commands.WebRequestSession
    $response = Invoke-WebRequest -Uri $Url -UseBasicParsing -WebSession $session -TimeoutSec 20
    $afterCookie = Invoke-WebRequest -Uri ($Url -replace '\?token=.*$', '') -UseBasicParsing -WebSession $session -TimeoutSec 20
    return [pscustomobject]@{
      Status = [int]$response.StatusCode
      Length = $response.Content.Length
      HasHtml = ($response.Content -match '<html')
      StatusWithCookie = [int]$afterCookie.StatusCode
    }
  } catch {
    return [pscustomobject]@{ Status = -1; Length = 0; HasHtml = $false; StatusWithCookie = -1 }
  }
}

function Invoke-ForegroundLauncher {
  param([string]$LauncherPath, [string[]]$Arguments = @())
  $previousPreference = $ErrorActionPreference
  $output = $null
  $exitCode = 125
  try {
    $ErrorActionPreference = 'Continue'
    $output = & $script:PowerShell -NoProfile -ExecutionPolicy Bypass -File $LauncherPath @Arguments 2>&1
    $exitCode = $LASTEXITCODE
  } finally {
    $ErrorActionPreference = $previousPreference
  }
  $text = ($output | ForEach-Object { $_.ToString() }) -join "`n"
  return [pscustomobject]@{ ExitCode = $exitCode; Output = $text }
}

function New-PortableKit {
  param([string]$Root)
  $kitRoot = Join-Path $Root 'Linhome'
  $launcherDir = Join-Path $kitRoot 'tools\portable'
  New-Item -ItemType Directory -Path $launcherDir -Force | Out-Null
  Copy-Item -LiteralPath $script:Launcher -Destination $launcherDir
  Copy-Item -LiteralPath $script:LauncherCmd -Destination $launcherDir
  return [pscustomobject]@{
    Root = $kitRoot
    Launcher = (Join-Path $launcherDir 'launcher.ps1')
    LauncherCmd = (Join-Path $launcherDir 'launcher.cmd')
    Home = (Join-Path $kitRoot 'home')
    Notes = (Join-Path $kitRoot 'notes')
    Log = (Join-Path $kitRoot 'launcher.log')
  }
}

function Start-LauncherProcess {
  param([pscustomobject]$Kit, [int]$Port)
  $stdout = Join-Path $Kit.Root 'test-launcher.stdout.log'
  $stderr = Join-Path $Kit.Root 'test-launcher.stderr.log'
  $argumentLine = '-NoProfile -ExecutionPolicy Bypass -File "{0}" -Port {1} -NoOpen' -f $Kit.Launcher, $Port
  $process = Start-Process -FilePath $script:PowerShell -ArgumentList $argumentLine -WorkingDirectory $Kit.Root -RedirectStandardOutput $stdout -RedirectStandardError $stderr -PassThru -WindowStyle Hidden
  $script:Processes.Add($process)
  return [pscustomobject]@{ Process = $process; Stdout = $stdout; Stderr = $stderr }
}

function Stop-ProcessTree {
  param([System.Diagnostics.Process]$Process)
  if ($null -eq $Process) { return }
  try { $null = $Process.HasExited } catch [System.InvalidOperationException] { return }
  if ($Process.HasExited) { return }
  try {
    Start-Process -FilePath 'taskkill.exe' -ArgumentList @('/PID', [string]$Process.Id, '/T', '/F') -Wait -WindowStyle Hidden | Out-Null
  } catch {
    # taskkill can report that the tree already exited; the exit wait below is the check.
  }
  try { [void]$Process.WaitForExit(15000) } catch [System.InvalidOperationException] { }
}

function Get-PortServerProcesses {
  param([int]$Port)
  $servers = New-Object 'System.Collections.Generic.List[object]'
  foreach ($candidate in @(Get-CimInstance Win32_Process -Filter "Name = 'node.exe'" -ErrorAction SilentlyContinue)) {
    $commandLine = $candidate.CommandLine
    if ([string]::IsNullOrEmpty($commandLine)) { continue }
    if ($commandLine -like ('*--port ' + $Port + '*') -and $commandLine -like '*apps\cli\lib\bin.js*') {
      $servers.Add($candidate)
    }
  }
  return $servers.ToArray()
}

function Clear-PortServers {
  param([int]$Port)
  foreach ($server in @(Get-PortServerProcesses $Port)) {
    Start-Process -FilePath 'taskkill.exe' -ArgumentList @('/PID', [string]$server.ProcessId, '/T', '/F') -Wait -WindowStyle Hidden -ErrorAction SilentlyContinue | Out-Null
  }
}

function Get-LiveHomeFingerprint {
  $fingerprint = [pscustomobject]@{
    Exists = (Test-Path -LiteralPath $script:LiveHome -PathType Container)
    TopLevel = @()
    Profiles = @()
    Markers = @{}
  }
  if (-not $fingerprint.Exists) { return $fingerprint }
  $fingerprint.TopLevel = @(Get-ChildItem -LiteralPath $script:LiveHome -Force -ErrorAction Stop |
    ForEach-Object { $_.Name } | Sort-Object)
  $profilesDir = Join-Path $script:LiveHome 'profiles'
  if (Test-Path -LiteralPath $profilesDir -PathType Container) {
    $fingerprint.Profiles = @(Get-ChildItem -LiteralPath $profilesDir -Recurse -Force -ErrorAction Stop |
      ForEach-Object { $_.FullName.Substring($profilesDir.Length) -replace '\\', '/' } | Sort-Object)
  }
  $markerPaths = @('.credentials.yaml', '.anonymous-user-id', 'storages\workspace.json')
  foreach ($relative in $markerPaths) {
    $path = Join-Path $script:LiveHome $relative
    if (Test-Path -LiteralPath $path -PathType Leaf) {
      $fingerprint.Markers[$relative] = (Get-FileHash -LiteralPath $path -Algorithm SHA256).Hash
    }
  }
  return $fingerprint
}

function Compare-LiveHome {
  param([pscustomobject]$Before, [pscustomobject]$After, [string]$Prefix)
  Assert-Equal $Before.Exists $After.Exists ($Prefix + ': live home presence unchanged')
  Assert-Equal (($Before.TopLevel) -join '|') (($After.TopLevel) -join '|') ($Prefix + ': live home top-level entries unchanged')
  Assert-Equal (($Before.Profiles) -join '|') (($After.Profiles) -join '|') ($Prefix + ': live home profiles tree unchanged')
  $markerNames = @($Before.Markers.Keys | Sort-Object)
  Assert-Equal ($markerNames -join '|') ((@($After.Markers.Keys | Sort-Object)) -join '|') ($Prefix + ': live home marker set unchanged')
  foreach ($name in $markerNames) {
    Assert-Equal $Before.Markers[$name] $After.Markers[$name] ($Prefix + ': live home marker unchanged: ' + $name)
  }
  Assert-True (-not (Test-Path -LiteralPath (Join-Path $script:LiveHome 'profiles\web'))) ($Prefix + ': live home gained no profiles\web')
}

function Wait-PortableServer {
  param([System.Diagnostics.Process]$Process, [pscustomobject]$Kit, [int]$Port, [int]$TimeoutSeconds)
  $state = [pscustomobject]@{
    Ready = $false
    TokenUrl = $null
    RootStatus = -1
    HomeMarker = $false
    ExitedEarly = $false
  }
  $marker = Join-Path $Kit.Home 'profiles\web\cordis.yml'
  $deadline = (Get-Date).AddSeconds($TimeoutSeconds)
  while ((Get-Date) -lt $deadline) {
    try { $state.ExitedEarly = $Process.HasExited } catch [System.InvalidOperationException] { $state.ExitedEarly = $true }
    if ($state.ExitedEarly) { break }
    if ($null -eq $state.TokenUrl) {
      $text = Read-TextFile $Kit.Log
      $pattern = 'dsh web: (http://127\.0\.0\.1:' + $Port + '/\?token=\S+)'
      if ($text -match $pattern) { $state.TokenUrl = $Matches[1] }
    }
    $state.HomeMarker = Test-Path -LiteralPath $marker
    if ($null -ne $state.TokenUrl -and $state.HomeMarker) {
      $state.RootStatus = Get-HttpStatus -Url ('http://127.0.0.1:' + $Port + '/')
      if ($state.RootStatus -eq 401) {
        $state.Ready = $true
        break
      }
    }
    Start-Sleep -Milliseconds 500
  }
  return $state
}

function Show-Diagnostics {
  param([pscustomobject]$Kit, [pscustomobject]$Started)
  if ($null -ne $Started) {
    Write-Host ('        launcher stdout: ' + (Read-TextFile $Started.Stdout)) -ForegroundColor DarkYellow
    Write-Host ('        launcher stderr: ' + (Read-TextFile $Started.Stderr)) -ForegroundColor DarkYellow
  }
  if ($null -ne $Kit) {
    $logTail = Read-TextFile $Kit.Log
    if ($logTail.Length -gt 4000) { $logTail = $logTail.Substring($logTail.Length - 4000) }
    Write-Host ('        launcher.log tail: ' + $logTail) -ForegroundColor DarkYellow
  }
}

$baseRoot = if ($TestRoot) { $TestRoot } else { [System.IO.Path]::GetTempPath() }
$tempRoot = Join-Path $baseRoot ('linhome-portable-test-' + [guid]::NewGuid().ToString('N'))
New-Item -ItemType Directory -Path $tempRoot -Force | Out-Null

$savedDshHome = $env:DSH_HOME
$savedDshProfileDir = $env:DSH_PROFILE_DIR
$savedRepoOverride = $env:LINHOME_REPO_ROOT
$resultCode = 1
$activeKit = $null
$activeStarted = $null
$activePort = 0
$liveBefore = $null

function Invoke-Case {
  param([string]$Name, [scriptblock]$Body)
  Write-Host ''
  Write-Host ('== ' + $Name + ' ==')
  try {
    & $Body
  } catch {
    $script:Failures++
    Write-Host ('  FAIL  case threw: ' + $_.Exception.Message) -ForegroundColor Red
    if ($_.ScriptStackTrace) {
      Write-Host ('        ' + $_.ScriptStackTrace) -ForegroundColor DarkYellow
    }
  }
}

try {
  Write-Host ('Linhome portable test root: ' + $tempRoot)
  Assert-True (Test-Path -LiteralPath $script:Launcher -PathType Leaf) 'launcher.ps1 exists'
  Assert-True (Test-Path -LiteralPath $script:LauncherCmd -PathType Leaf) 'launcher.cmd exists'
  try {
    [void][scriptblock]::Create((Read-TextFile $script:Launcher))
    Add-Check $true 'launcher.ps1 parses'
  } catch {
    Add-Check $false ('launcher.ps1 parses: ' + $_.Exception.Message)
  }
  $gitIgnoreLines = @(Get-Content -LiteralPath $script:GitIgnore -ErrorAction SilentlyContinue)
  Assert-True ($gitIgnoreLines -contains '/home/') '.gitignore ignores the portable home'
  Assert-True ($gitIgnoreLines -contains '/launcher.log') '.gitignore ignores launcher.log'

  # A copied kit never contains the checkout, so the checkout is named explicitly.
  $env:LINHOME_REPO_ROOT = $script:RepoRoot

  Invoke-Case 'T0: command-line validation' {
    $case = Join-Path $tempRoot 't0'
    New-Item -ItemType Directory -Path $case -Force | Out-Null
    $kit = New-PortableKit $case
    $help = Invoke-ForegroundLauncher -LauncherPath $kit.Launcher -Arguments @('-Help')
    Assert-Equal 0 $help.ExitCode 'T0 -Help exits 0'
    Assert-Match $help.Output 'Usage:' 'T0 -Help prints the usage'
    $badPort = Invoke-ForegroundLauncher -LauncherPath $kit.Launcher -Arguments @('-Port', '70000')
    Assert-Equal 2 $badPort.ExitCode 'T0 out-of-range port exits 2'
    $badPortText = Invoke-ForegroundLauncher -LauncherPath $kit.Launcher -Arguments @('-DryRun', 'not-a-port')
    Assert-Equal 2 $badPortText.ExitCode 'T0 non-numeric port exits 2'
    Assert-Match $badPortText.Output '-Port must be an integer' 'T0 non-numeric port is reported'
    $badArgument = Invoke-ForegroundLauncher -LauncherPath $kit.Launcher -Arguments @('-DryRun', '0', 'extra')
    Assert-Equal 2 $badArgument.ExitCode 'T0 unexpected argument exits 2'
    Assert-Match $badArgument.Output 'unexpected argument' 'T0 unexpected argument is reported'
    Assert-True (-not (Test-Path -LiteralPath $kit.Home)) 'T0 validation created no home'
  }

  Invoke-Case 'T1: -DryRun prints the resolved plan and writes nothing' {
    $case = Join-Path $tempRoot 't1'
    New-Item -ItemType Directory -Path $case -Force | Out-Null
    $kit = New-PortableKit $case
    $freePort = Get-FreeTcpPort
    $result = Invoke-ForegroundLauncher -LauncherPath $kit.Launcher -Arguments @('-DryRun', '-Port', [string]$freePort, '-NoOpen')
    Assert-Equal 0 $result.ExitCode 'T1 dry run exits 0'
    Assert-Match $result.Output '(?i)DRY RUN' 'T1 dry run announces the preview'
    Assert-Match $result.Output ('DSH_HOME: ' + [regex]::Escape($kit.Home)) 'T1 dry run resolves the alternate home'
    Assert-Match $result.Output ('launcher\.log: ' + [regex]::Escape($kit.Log)) 'T1 dry run resolves launcher.log in the kit'
    Assert-Match $result.Output ('port: ' + $freePort + ' is free') 'T1 dry run reports the free port'
    Assert-Match $result.Output 'CLI entry: .*\(built\)' 'T1 dry run finds the built CLI entry'
    Assert-True (-not (Test-Path -LiteralPath $kit.Home)) 'T1 dry run did not create home'
    Assert-True (-not (Test-Path -LiteralPath $kit.Notes)) 'T1 dry run did not create notes'
    Assert-True (-not (Test-Path -LiteralPath $kit.Log)) 'T1 dry run did not create launcher.log'
  }

  Invoke-Case 'T2: a busy port is refused before anything is written' {
    $case = Join-Path $tempRoot 't2'
    New-Item -ItemType Directory -Path $case -Force | Out-Null
    $kit = New-PortableKit $case
    $listener = New-Object System.Net.Sockets.TcpListener([System.Net.IPAddress]::Loopback, 0)
    $listener.Start()
    try {
      $busyPort = ([System.Net.IPEndPoint]$listener.LocalEndpoint).Port
      $dry = Invoke-ForegroundLauncher -LauncherPath $kit.Launcher -Arguments @('-DryRun', '-Port', [string]$busyPort, '-NoOpen')
      Assert-Equal 3 $dry.ExitCode 'T2 busy-port dry run exits 3'
      Assert-Match $dry.Output ('port: ' + $busyPort + ' is busy') 'T2 busy-port dry run explains the refusal'
      $real = Invoke-ForegroundLauncher -LauncherPath $kit.Launcher -Arguments @('-Port', [string]$busyPort, '-NoOpen')
      Assert-Equal 3 $real.ExitCode 'T2 busy-port real run exits 3'
      Assert-Match $real.Output '(?i)already in use|busy' 'T2 busy-port real run explains the refusal'
    } finally {
      $listener.Stop()
    }
    Assert-True (-not (Test-Path -LiteralPath $kit.Home)) 'T2 refusal did not create home'
    Assert-True (-not (Test-Path -LiteralPath $kit.Log)) 'T2 refusal did not create launcher.log'
    $t2Leftovers = @(Get-PortServerProcesses $busyPort)
    Assert-Equal 0 $t2Leftovers.Count 'T2 refusal started no server'
  }

  Invoke-Case 'T3: a real web start uses the alternate home and stops cleanly' {
    $case = Join-Path $tempRoot 't3'
    New-Item -ItemType Directory -Path $case -Force | Out-Null
    $kit = New-PortableKit $case
    $activeKit = $kit
    $liveBefore = Get-LiveHomeFingerprint
    # Deliberately point the inherited environment at the live home: the launcher
    # must override both variables for the child.
    $env:DSH_HOME = $script:LiveHome
    $env:DSH_PROFILE_DIR = Join-Path $script:LiveHome 'profiles\desktop'
    $activePort = Get-FreeTcpPort
    $started = Start-LauncherProcess -Kit $kit -Port $activePort
    $activeStarted = $started
    $state = Wait-PortableServer -Process $started.Process -Kit $kit -Port $activePort -TimeoutSeconds $StartupTimeoutSeconds
    if (-not $state.Ready) {
      Show-Diagnostics -Kit $kit -Started $started
    }
    Assert-True $state.Ready ('T3 server becomes ready within ' + $StartupTimeoutSeconds + 's')
    Assert-Equal 401 $state.RootStatus 'T3 GET / responds with the auth fence'
    Assert-True ($null -ne $state.TokenUrl) 'T3 server printed a token URL into launcher.log'
    if ($null -ne $state.TokenUrl) {
      $page = Get-TokenPage -Url $state.TokenUrl
      Assert-Equal 200 $page.Status 'T3 token URL returns the web page'
      Assert-True ($page.Length -gt 1000) 'T3 web page has content'
      Assert-True $page.HasHtml 'T3 web page is HTML'
      Assert-Equal 200 $page.StatusWithCookie 'T3 / serves the page after the auth cookie'
    }

    $profileDir = Join-Path $kit.Home 'profiles\web'
    Assert-True (Test-Path -LiteralPath $kit.Home -PathType Container) 'T3 alternate home was created'
    Assert-True (Test-Path -LiteralPath $kit.Notes -PathType Container) 'T3 notes directory was created'
    Assert-True (Test-Path -LiteralPath (Join-Path $profileDir 'package.json') -PathType Leaf) 'T3 web profile manifest exists in alternate home'
    Assert-True (Test-Path -LiteralPath (Join-Path $profileDir 'cordis.yml') -PathType Leaf) 'T3 web profile root config exists in alternate home'
    Assert-True (Test-Path -LiteralPath (Join-Path $profileDir 'cordis.patch.yml') -PathType Leaf) 'T3 web profile patch layer exists in alternate home'
    Assert-True (Test-Path -LiteralPath (Join-Path $kit.Home 'storages\workspace.json') -PathType Leaf) 'T3 workspace record exists in alternate home'
    Assert-True (Test-Path -LiteralPath (Join-Path $kit.Home '.credentials.yaml') -PathType Leaf) 'T3 credentials file exists in alternate home'
    Assert-True (Test-Path -LiteralPath $kit.Log -PathType Leaf) 'T3 launcher.log was created'
    $logText = Read-TextFile $kit.Log
    Assert-Match $logText ('DSH_HOME: ' + [regex]::Escape($kit.Home)) 'T3 launcher.log records the alternate home'
    Assert-Match $logText 'linhome-portable: launcher start' 'T3 launcher.log records the launcher start'
    Assert-Match $logText '\[server\] .*dsh web: http' 'T3 launcher.log captures server output'

    Stop-ProcessTree -Process $started.Process
    $activeStarted = $null
    Assert-True (Wait-PortClosed -Port $activePort -TimeoutSeconds 15) 'T3 port is closed after stopping the server'
    Clear-PortServers -Port $activePort
    $leftovers = @(Get-PortServerProcesses $activePort)
    Assert-Equal 0 $leftovers.Count 'T3 no server process was left behind'
    $liveAfter = Get-LiveHomeFingerprint
    Compare-LiveHome -Before $liveBefore -After $liveAfter -Prefix 'T3'
    Restore-EnvironmentVariable -Name 'DSH_HOME' -Value $savedDshHome
    Restore-EnvironmentVariable -Name 'DSH_PROFILE_DIR' -Value $savedDshProfileDir
  }

  Invoke-Case 'T4: launcher.cmd forwards options and keeps the alternate home' {
    $case = Join-Path $tempRoot 't4'
    New-Item -ItemType Directory -Path $case -Force | Out-Null
    $kit = New-PortableKit $case
    $previousPreference = $ErrorActionPreference
    $output = $null
    $exitCode = 125
    try {
      $ErrorActionPreference = 'Continue'
      $output = & cmd.exe '/c' $kit.LauncherCmd '-DryRun' '-NoOpen' 2>&1
      $exitCode = $LASTEXITCODE
    } finally {
      $ErrorActionPreference = $previousPreference
    }
    $text = ($output | ForEach-Object { $_.ToString() }) -join "`n"
    Assert-Equal 0 $exitCode 'T4 launcher.cmd dry run exits 0'
    Assert-Match $text '(?i)DRY RUN' 'T4 launcher.cmd forwards options'
    Assert-Match $text ('DSH_HOME: ' + [regex]::Escape($kit.Home)) 'T4 launcher.cmd keeps the alternate home'
    Assert-True (-not (Test-Path -LiteralPath $kit.Home)) 'T4 launcher.cmd dry run created no home'
  }

  Write-Host ''
  Write-Host ('Checks: ' + $script:Checks + '; failures: ' + $script:Failures)
  if ($script:Failures -eq 0 -and $script:Checks -gt 0) {
    $resultCode = 0
    Write-Host 'ALL PORTABLE LAUNCHER TESTS PASSED' -ForegroundColor Green
  } else {
    Write-Host 'PORTABLE LAUNCHER TESTS FAILED' -ForegroundColor Red
  }
} finally {
  if ($null -ne $activeStarted) { Stop-ProcessTree -Process $activeStarted.Process }
  if ($activePort -gt 0) {
    Clear-PortServers -Port $activePort
    if (-not (Wait-PortClosed -Port $activePort)) {
      Write-Host ('  FAIL  port ' + $activePort + ' is still open after shutdown') -ForegroundColor Red
      $script:Failures++
    }
  }
  foreach ($process in $script:Processes) { Stop-ProcessTree -Process $process }
  Restore-EnvironmentVariable -Name 'DSH_HOME' -Value $savedDshHome
  Restore-EnvironmentVariable -Name 'DSH_PROFILE_DIR' -Value $savedDshProfileDir
  Restore-EnvironmentVariable -Name 'LINHOME_REPO_ROOT' -Value $savedRepoOverride
  if ($tempRoot -and (Test-Path -LiteralPath $tempRoot)) {
    $tempFull = [System.IO.Path]::GetFullPath($tempRoot)
    $tempBase = [System.IO.Path]::GetFullPath([System.IO.Path]::GetTempPath())
    if ($tempFull.StartsWith($tempBase, [System.StringComparison]::OrdinalIgnoreCase)) {
      Remove-Item -LiteralPath $tempFull -Recurse -Force -ErrorAction SilentlyContinue
    }
  }
}

exit $resultCode
