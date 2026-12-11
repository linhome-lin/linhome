# Self-contained functional test for the packaged Linhome kit.
#
# The test assembles a kit with tools\portable\pack.ps1 into a unique temporary
# directory, copies that kit to a second temporary path, and starts the web
# server from the copy through its own launcher.cmd with a 90 second readiness
# deadline. It verifies:
#   a) the kit layout, kit.json assembly record, bundled Node, and the built
#      app\apps\cli\lib\bin.js entry
#   b) the kit has no reparse points, so a plain directory copy is enough
#   c) the launcher resolves <kit>\app and <kit>\runtime\node.exe without
#      LINHOME_REPO_ROOT or LINHOME_NODE
#   d) GET / answers with the auth fence, the printed token URL returns the HTML
#      page, and home\ is created below the copied kit
#   e) the live %USERPROFILE%\.dsh home markers are unchanged
# The first start after a fresh copy runs once untimed to warm the OS/antivirus
# file cache; the measured start then uses the 90 second readiness deadline.
# Every started process tree is stopped and the temporary tree is removed before
# the script exits.
[CmdletBinding()]
param(
  # Parent directory for the throwaway test tree. Defaults to the OS temp dir.
  [string]$TestRoot,

  # Readiness deadline for the real web start, in seconds.
  [int]$StartupTimeoutSeconds = 90,

  # Skip copying the checkout node_modules before the production closure replaces
  # it. The assembled kit is identical; only the pack step is faster.
  [switch]$SkipRepoNodeModulesCopy,

  # Keep the temporary kit and launcher logs for inspection.
  [switch]$KeepTemps
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'

$script:RepoRoot = Split-Path -Parent (Split-Path -Parent $PSScriptRoot)
$script:Pack = Join-Path $script:RepoRoot 'tools\portable\pack.ps1'
$script:Launcher = Join-Path $script:RepoRoot 'tools\portable\launcher.ps1'
$script:LauncherCmd = Join-Path $script:RepoRoot 'tools\portable\launcher.cmd'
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
    Write-Host ('        text:    ' + (($Text -replace "`r?`n", ' | '))) -ForegroundColor DarkYellow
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
  param([int]$Port, [int]$TimeoutSeconds = 20)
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

function Invoke-ForegroundPowerShell {
  param([string[]]$Arguments = @())
  $previousPreference = $ErrorActionPreference
  $output = $null
  $exitCode = 125
  try {
    $ErrorActionPreference = 'Continue'
    $output = & $script:PowerShell -NoProfile -ExecutionPolicy Bypass @Arguments 2>&1
    $exitCode = $LASTEXITCODE
  } finally {
    $ErrorActionPreference = $previousPreference
  }
  $text = ($output | ForEach-Object { $_.ToString() }) -join "`n"
  return [pscustomobject]@{ ExitCode = $exitCode; Output = $text }
}

function Invoke-ForegroundExecutable {
  param([string]$FilePath, [string[]]$Arguments = @())
  $tag = [guid]::NewGuid().ToString('N')
  $stdout = Join-Path $testDirectory ('exec-' + $tag + '.stdout.log')
  $stderr = Join-Path $testDirectory ('exec-' + $tag + '.stderr.log')
  # -Wait is required for Start-Process -PassThru to expose ExitCode on Windows
  # PowerShell 5.1; a process object returned before exit reports no exit code.
  $process = Start-Process -FilePath $FilePath -ArgumentList $Arguments -RedirectStandardOutput $stdout -RedirectStandardError $stderr -PassThru -Wait -WindowStyle Hidden
  $exitCode = 125
  try { $exitCode = $process.ExitCode } catch [System.InvalidOperationException] { }
  $text = (Read-TextFile $stdout) + (Read-TextFile $stderr)
  return [pscustomobject]@{ ExitCode = $exitCode; Output = $text.Trim() }
}

function Invoke-KitCommandLine {
  param([string]$LauncherCmd, [string]$WorkingDirectory, [string]$Arguments, [string]$Tag)
  $stdout = Join-Path $testDirectory ('cmd-' + $Tag + '.stdout.log')
  $stderr = Join-Path $testDirectory ('cmd-' + $Tag + '.stderr.log')
  # cmd.exe's /c quote rule: cmd /c ""<path>" <args>" drops the outer pair and
  # keeps the quoted command path, so this works for paths with spaces.
  $argumentLine = '/d /c ""' + $LauncherCmd + '" ' + $Arguments + '"'
  $process = Start-Process -FilePath $env:ComSpec -ArgumentList $argumentLine -WorkingDirectory $WorkingDirectory -RedirectStandardOutput $stdout -RedirectStandardError $stderr -PassThru -Wait -WindowStyle Hidden
  $exitCode = 125
  try { $exitCode = $process.ExitCode } catch [System.InvalidOperationException] { }
  $text = ((Read-TextFile $stdout) + "`n" + (Read-TextFile $stderr)).Trim()
  return [pscustomobject]@{ ExitCode = $exitCode; Output = $text }
}

function Get-TreeStats {
  param([string]$Path)
  $bytes = [long]0
  $files = 0
  $directories = 0
  $links = 0
  if (-not (Test-Path -LiteralPath $Path -PathType Container)) {
    return [pscustomobject]@{ Bytes = $bytes; Files = $files; Directories = $directories; Links = $links }
  }
  $stack = New-Object 'System.Collections.Generic.Stack[string]'
  $stack.Push($Path)
  while ($stack.Count -gt 0) {
    $current = $stack.Pop()
    try {
      foreach ($entry in [System.IO.Directory]::EnumerateFileSystemEntries($current)) {
        try {
          $attributes = [System.IO.File]::GetAttributes($entry)
          $isDirectory = (($attributes -band [System.IO.FileAttributes]::Directory) -ne 0)
          if (($attributes -band [System.IO.FileAttributes]::ReparsePoint) -ne 0) {
            $links++
            continue
          }
          if ($isDirectory) {
            $directories++
            $stack.Push($entry)
          } else {
            $files++
            try { $bytes += (New-Object System.IO.FileInfo($entry)).Length } catch { }
          }
        } catch [System.IO.IOException] {
          # A file removed during the scan contributes nothing.
        }
      }
    } catch [System.IO.IOException] {
      # An unreadable directory contributes nothing.
    } catch [System.UnauthorizedAccessException] {
      # An unreadable directory contributes nothing.
    }
  }
  return [pscustomobject]@{ Bytes = $bytes; Files = $files; Directories = $directories; Links = $links }
}

function Start-KitLauncher {
  param([pscustomobject]$Paths, [int]$Port)
  $stdout = Join-Path $Paths.TestRoot 'launcher.stdout.log'
  $stderr = Join-Path $Paths.TestRoot 'launcher.stderr.log'
  # cmd.exe /d /c ""<launcher.cmd>" -Port <n> -NoOpen": the doubled outer quotes
  # keep the command path intact when the test tree contains spaces.
  $argumentLine = '/d /c ""' + $Paths.LauncherCmd + '" -Port ' + $Port + ' -NoOpen"'
  $process = Start-Process -FilePath $env:ComSpec -ArgumentList $argumentLine -WorkingDirectory $Paths.Kit -RedirectStandardOutput $stdout -RedirectStandardError $stderr -PassThru -WindowStyle Hidden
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
    # taskkill can report that the tree already exited; the wait below is the check.
  }
  try { [void]$Process.WaitForExit(15000) } catch [System.InvalidOperationException] { }
}

function Get-KitServerProcesses {
  param([string]$KitRoot)
  $servers = New-Object 'System.Collections.Generic.List[object]'
  $escaped = [regex]::Escape($KitRoot)
  foreach ($candidate in @(Get-CimInstance Win32_Process -Filter "Name = 'node.exe'" -ErrorAction SilentlyContinue)) {
    $commandLine = $candidate.CommandLine
    if ([string]::IsNullOrEmpty($commandLine)) { continue }
    if ($commandLine -match $escaped -and $commandLine -like '*apps\cli\lib\bin.js*') {
      $servers.Add($candidate)
    }
  }
  return $servers.ToArray()
}

function Clear-KitServers {
  param([string]$KitRoot)
  foreach ($server in @(Get-KitServerProcesses -KitRoot $KitRoot)) {
    Start-Process -FilePath 'taskkill.exe' -ArgumentList @('/PID', [string]$server.ProcessId, '/T', '/F') -Wait -WindowStyle Hidden -ErrorAction SilentlyContinue | Out-Null
  }
}

function Get-LiveHomeFingerprint {
  $fingerprint = [pscustomobject]@{
    Exists = (Test-Path -LiteralPath $script:LiveHome -PathType Container)
    Markers = @{}
    WebProfileExists = (Test-Path -LiteralPath (Join-Path $script:LiveHome 'profiles\web'))
  }
  if (-not $fingerprint.Exists) { return $fingerprint }
  $markerPaths = @('.credentials.yaml', '.anonymous-user-id', 'storages\workspace.json', 'profiles\desktop\cordis.yml')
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
  Assert-Equal $Before.WebProfileExists $After.WebProfileExists ($Prefix + ': live home profiles\web presence unchanged')
  $markerNames = @($Before.Markers.Keys | Sort-Object)
  Assert-Equal ($markerNames -join '|') ((@($After.Markers.Keys | Sort-Object)) -join '|') ($Prefix + ': live home marker set unchanged')
  foreach ($name in $markerNames) {
    Assert-Equal $Before.Markers[$name] $After.Markers[$name] ($Prefix + ': live home marker unchanged: ' + $name)
  }
}

function Wait-KitServer {
  param([System.Diagnostics.Process]$Process, [string]$KitRoot, [int]$Port, [int]$TimeoutSeconds)
  $state = [pscustomobject]@{
    Ready = $false
    TokenUrl = $null
    RootStatus = -1
    HomeMarker = $false
    ExitedEarly = $false
  }
  $logPath = Join-Path $KitRoot 'launcher.log'
  $marker = Join-Path $KitRoot 'home\profiles\web\cordis.yml'
  $deadline = (Get-Date).AddSeconds($TimeoutSeconds)
  while ((Get-Date) -lt $deadline) {
    try { $state.ExitedEarly = $Process.HasExited } catch [System.InvalidOperationException] { $state.ExitedEarly = $true }
    if ($state.ExitedEarly) { break }
    if ($null -eq $state.TokenUrl) {
      $text = Read-TextFile $logPath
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
  param([pscustomobject]$Paths, [pscustomobject]$Started)
  if ($null -ne $Started) {
    Write-Host ('        launcher stdout: ' + (Read-TextFile $Started.Stdout)) -ForegroundColor DarkYellow
    Write-Host ('        launcher stderr: ' + (Read-TextFile $Started.Stderr)) -ForegroundColor DarkYellow
  }
  if ($null -ne $Paths) {
    $logTail = Read-TextFile (Join-Path $Paths.Kit 'launcher.log')
    if ($logTail.Length -gt 5000) { $logTail = $logTail.Substring($logTail.Length - 5000) }
    Write-Host ('        launcher.log tail: ' + $logTail) -ForegroundColor DarkYellow
  }
}

function Get-GitHead {
  param([string]$Repository)
  $git = Get-Command -Name 'git.exe' -CommandType Application -ErrorAction SilentlyContinue |
    Select-Object -First 1
  if ($null -eq $git) { return $null }
  $previousPreference = $ErrorActionPreference
  try {
    $ErrorActionPreference = 'Continue'
    $output = @(& $git.Source '-C' $Repository 'rev-parse' 'HEAD' 2>&1)
    if ($LASTEXITCODE -ne 0 -or $output.Count -eq 0) { return $null }
    return ([string]$output[0]).Trim()
  } catch {
    return $null
  } finally {
    $ErrorActionPreference = $previousPreference
  }
}

$baseRoot = if ($TestRoot) { $TestRoot } else { [System.IO.Path]::GetTempPath() }
if (-not (Test-Path -LiteralPath $baseRoot -PathType Container)) {
  New-Item -ItemType Directory -Path $baseRoot -Force | Out-Null
}
$testDirectory = Join-Path $baseRoot ('linhome-kit-test-' + [guid]::NewGuid().ToString('N'))
New-Item -ItemType Directory -Path $testDirectory -Force | Out-Null
$packedKit = Join-Path $testDirectory 'packed-kit'
$copiedKit = Join-Path $testDirectory 'copied-kit'

$savedEnvironment = @{}
foreach ($name in @('DSH_HOME', 'DSH_PROFILE_DIR', 'LINHOME_REPO_ROOT', 'LINHOME_NODE', 'LINHOME_PORTABLE_ROOT')) {
  $savedEnvironment[$name] = [Environment]::GetEnvironmentVariable($name, 'Process')
}
foreach ($name in @('DSH_HOME', 'DSH_PROFILE_DIR', 'LINHOME_REPO_ROOT', 'LINHOME_NODE', 'LINHOME_PORTABLE_ROOT')) {
  Remove-Item -LiteralPath ('Env:\' + $name) -ErrorAction SilentlyContinue
}

$resultCode = 1
$activeStarted = $null
$activePort = 0
$activeKitRoot = $null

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
  Write-Host ('Linhome kit test root: ' + $testDirectory)
  Assert-True (Test-Path -LiteralPath $script:Pack -PathType Leaf) 'pack.ps1 exists'
  Assert-True (Test-Path -LiteralPath $script:Launcher -PathType Leaf) 'launcher.ps1 exists'
  try {
    [void][scriptblock]::Create((Read-TextFile $script:Pack))
    Add-Check $true 'pack.ps1 parses'
  } catch {
    Add-Check $false ('pack.ps1 parses: ' + $_.Exception.Message)
  }

  Invoke-Case 'T1: pack.ps1 assembles a self-contained kit' {
    $packArguments = @('-File', $script:Pack, '-TargetDir', $packedKit)
    if ($SkipRepoNodeModulesCopy.IsPresent) { $packArguments += '-SkipRepoNodeModulesCopy' }
    $stopwatch = [System.Diagnostics.Stopwatch]::StartNew()
    $packResult = Invoke-ForegroundPowerShell -Arguments $packArguments
    $stopwatch.Stop()
    $packLog = Join-Path $testDirectory 'pack.log'
    [System.IO.File]::WriteAllText($packLog, $packResult.Output, (New-Object System.Text.UTF8Encoding($false)))
    Write-Host ('        pack exit code: ' + $packResult.ExitCode + '; elapsed: ' + ('{0:N1}s' -f $stopwatch.Elapsed.TotalSeconds) + '; log: ' + $packLog)
    if ($packResult.ExitCode -ne 0) {
      $tail = (($packResult.Output -split "`n") | Select-Object -Last 60) -join "`n"
      Write-Host ('        pack output tail:' + "`n" + $tail) -ForegroundColor DarkYellow
    }
    Assert-Equal 0 $packResult.ExitCode 'T1 pack.ps1 exits 0'
    Assert-True (Test-Path -LiteralPath $packedKit -PathType Container) 'T1 kit directory exists'
    Assert-True (Test-Path -LiteralPath (Join-Path $packedKit 'app\apps\cli\lib\bin.js') -PathType Leaf) 'T1 app\apps\cli\lib\bin.js exists'
    Assert-True (Test-Path -LiteralPath (Join-Path $packedKit 'app\package.json') -PathType Leaf) 'T1 app\package.json exists'
    Assert-True (Test-Path -LiteralPath (Join-Path $packedKit 'app\node_modules\@deepseek-ai\dsh-app-boot') -PathType Container) 'T1 app node_modules has runtime packages'
    Assert-True (Test-Path -LiteralPath (Join-Path $packedKit 'runtime\node.exe') -PathType Leaf) 'T1 runtime\node.exe exists'
    foreach ($name in @('launcher.ps1', 'launcher.cmd', 'README.md')) {
      Assert-True (Test-Path -LiteralPath (Join-Path $packedKit ('tools\portable\' + $name)) -PathType Leaf) ('T1 tools\portable\' + $name + ' exists')
    }
    Assert-True (Test-Path -LiteralPath (Join-Path $packedKit 'home') -PathType Container) 'T1 home directory exists'
    Assert-True (Test-Path -LiteralPath (Join-Path $packedKit 'notes') -PathType Container) 'T1 notes directory exists'
    Assert-True (Test-Path -LiteralPath (Join-Path $packedKit 'kit.json') -PathType Leaf) 'T1 kit.json exists'
    Assert-True (Test-Path -LiteralPath (Join-Path $packedKit 'README-KIT.txt') -PathType Leaf) 'T1 README-KIT.txt exists'
    Assert-True (-not (Test-Path -LiteralPath (Join-Path $packedKit 'app\.git'))) 'T1 app excludes .git'
    Assert-True (-not (Test-Path -LiteralPath (Join-Path $packedKit 'app\snapshots'))) 'T1 app excludes snapshots'
    Assert-True (-not (Test-Path -LiteralPath (Join-Path $packedKit 'app\tools\tests'))) 'T1 app excludes tools\tests'

    $kitStats = Get-TreeStats -Path $packedKit
    Write-Host ('        kit size: ' + [math]::Round($kitStats.Bytes / 1MB, 1) + ' MB in ' + $kitStats.Files + ' files')
    Assert-True ($kitStats.Files -gt 1000) 'T1 kit contains the application payload'
    Assert-Equal 0 $kitStats.Links 'T1 kit has no reparse points (a plain copy is enough)'

    $runtimeVersion = Invoke-ForegroundExecutable -FilePath (Join-Path $packedKit 'runtime\node.exe') -Arguments @('--version')
    Assert-Equal 0 $runtimeVersion.ExitCode 'T1 bundled node.exe runs standalone'
    $runtimeVersionText = $runtimeVersion.Output.Trim()
    Assert-Match $runtimeVersionText '^v\d+\.\d+\.\d+' 'T1 bundled node.exe reports a version'

    $metadata = $null
    try { $metadata = Get-Content -LiteralPath (Join-Path $packedKit 'kit.json') -Raw | ConvertFrom-Json } catch { }
    Assert-True ($null -ne $metadata) 'T1 kit.json parses'
    if ($null -ne $metadata) {
      $repomanifest = Get-Content -LiteralPath (Join-Path $script:RepoRoot 'package.json') -Raw | ConvertFrom-Json
      Assert-Equal 1 $metadata.formatVersion 'T1 kit.json formatVersion'
      Assert-Equal ([string]$repomanifest.version) ([string]$metadata.productVersion) 'T1 kit.json product version matches the checkout'
      Assert-Equal $runtimeVersionText ([string]$metadata.node.version) 'T1 kit.json node version matches runtime\node.exe'
      Assert-Equal 'runtime\node.exe' ([string]$metadata.node.path) 'T1 kit.json records the bundled Node path'
      Assert-Equal $true ([bool]$metadata.app.nodeModules.symlinkFree) 'T1 kit.json records a symlink-free closure'
      Assert-True ([long]$metadata.sizes.kitBytes -gt 0) 'T1 kit.json records a kit size'
      $head = Get-GitHead -Repository $script:RepoRoot
      if ($null -ne $head) {
        Assert-Equal $head ([string]$metadata.source.commit) 'T1 kit.json records the source commit'
      }
      try {
        $assembled = [datetime]::Parse([string]$metadata.assembledAtUtc, [System.Globalization.CultureInfo]::InvariantCulture, [System.Globalization.DateTimeStyles]::RoundtripKind)
        Add-Check ($assembled.Year -ge 2020) 'T1 kit.json records the assembly time'
      } catch {
        Add-Check $false 'T1 kit.json records the assembly time'
      }
    }
    $readme = Read-TextFile (Join-Path $packedKit 'README-KIT.txt')
    Assert-Match $readme 'Linhome self-contained kit' 'T1 README-KIT.txt identifies the kit'
    Assert-Match $readme 'launcher\.cmd' 'T1 README-KIT.txt documents the launcher'
  }

  Invoke-Case 'T2: the launcher resolves app\ and runtime\ without environment overrides' {
    Assert-True (-not (Test-Path Env:\LINHOME_REPO_ROOT)) 'T2 LINHOME_REPO_ROOT is unset'
    Assert-True (-not (Test-Path Env:\LINHOME_NODE)) 'T2 LINHOME_NODE is unset'
    $freePort = Get-FreeTcpPort
    $kitLauncher = Join-Path $packedKit 'tools\portable\launcher.ps1'
    $dry = Invoke-ForegroundPowerShell -Arguments @('-File', $kitLauncher, '-DryRun', '-Port', [string]$freePort, '-NoOpen')
    Assert-Equal 0 $dry.ExitCode 'T2 kit dry run exits 0'
    Assert-Match $dry.Output ('application root: ' + [regex]::Escape((Join-Path $packedKit 'app'))) 'T2 launcher resolves application root inside app\'
    Assert-Match $dry.Output ('DSH_HOME: ' + [regex]::Escape((Join-Path $packedKit 'home'))) 'T2 launcher resolves home inside the kit'
    Assert-Match $dry.Output ('node: ' + [regex]::Escape((Join-Path $packedKit 'runtime\node.exe')) + ' \(portable runtime, v') 'T2 launcher prefers the bundled runtime'
    Assert-Match $dry.Output 'CLI entry: .*\\apps\\cli\\lib\\bin\.js \(built\)' 'T2 launcher prefers the built CLI entry'
    Assert-True (-not (Test-Path -LiteralPath (Join-Path $packedKit 'launcher.log'))) 'T2 dry run wrote no launcher.log'

    $cmdDry = Invoke-KitCommandLine -LauncherCmd (Join-Path $packedKit 'tools\portable\launcher.cmd') -WorkingDirectory $packedKit -Arguments '-DryRun -NoOpen' -Tag 'dry'
    Assert-Equal 0 $cmdDry.ExitCode 'T2 launcher.cmd dry run exits 0'
    Assert-Match $cmdDry.Output '(?i)DRY RUN' 'T2 launcher.cmd forwards options'
    Assert-Match $cmdDry.Output ('application root: ' + [regex]::Escape((Join-Path $packedKit 'app'))) 'T2 launcher.cmd keeps the kit application'
  }

  Invoke-Case 'T3: the kit can be copied to another location' {
    $robocopyArguments = @($packedKit, $copiedKit, '/E', '/XJ', '/R:2', '/W:2', '/MT:16', '/NFL', '/NDL', '/NP', '/NJH', '/NJS')
    $previousPreference = $ErrorActionPreference
    try {
      $ErrorActionPreference = 'Continue'
      $robocopyOutput = @(& robocopy.exe @robocopyArguments 2>&1)
      $robocopyExit = $LASTEXITCODE
    } finally {
      $ErrorActionPreference = $previousPreference
    }
    Assert-True ($robocopyExit -lt 8) ('T3 kit copy succeeds (robocopy exit ' + $robocopyExit + ')')
    if ($robocopyExit -ge 8) {
      Write-Host (($robocopyOutput | Select-Object -Last 10) -join "`n") -ForegroundColor DarkYellow
    }
    Assert-True (Test-Path -LiteralPath (Join-Path $copiedKit 'app\apps\cli\lib\bin.js') -PathType Leaf) 'T3 copied kit has the built CLI entry'
    Assert-True (Test-Path -LiteralPath (Join-Path $copiedKit 'runtime\node.exe') -PathType Leaf) 'T3 copied kit has the bundled Node'
    $copiedStats = Get-TreeStats -Path $copiedKit
    $packedStats = Get-TreeStats -Path $packedKit
    Assert-Equal $packedStats.Files $copiedStats.Files 'T3 copied kit has the same file count'
    Assert-Equal 0 $copiedStats.Links 'T3 copied kit has no reparse points'
  }

  Invoke-Case 'T4: the copied kit starts and serves the web UI from its own home' {
    $paths = [pscustomobject]@{
      TestRoot = $testDirectory
      Kit = $copiedKit
      LauncherCmd = (Join-Path $copiedKit 'tools\portable\launcher.cmd')
    }
    $activeKitRoot = $copiedKit

    # The first start after a fresh directory copy is much slower than a
    # relaunch: the OS and antivirus read and scan the newly written files. Warm
    # the copy once with an untimed start so the measured start exercises the
    # launcher readiness deadline instead of first-touch file scanning.
    $warmStopwatch = [System.Diagnostics.Stopwatch]::StartNew()
    $warmPort = Get-FreeTcpPort
    $warmStarted = Start-KitLauncher -Paths $paths -Port $warmPort
    $activeStarted = $warmStarted
    $activePort = $warmPort
    $warmState = Wait-KitServer -Process $warmStarted.Process -KitRoot $copiedKit -Port $warmPort -TimeoutSeconds ([Math]::Max($StartupTimeoutSeconds * 3, 180))
    $warmStopwatch.Stop()
    if (-not $warmState.Ready) {
      Show-Diagnostics -Paths $paths -Started $warmStarted
    }
    Assert-True $warmState.Ready ('T4 first (cold-cache) start from the copy becomes ready within ' + ([Math]::Max($StartupTimeoutSeconds * 3, 180)) + 's')
    Write-Host ('        cold-cache readiness: ' + ('{0:N1}s' -f $warmStopwatch.Elapsed.TotalSeconds))
    Stop-ProcessTree -Process $warmStarted.Process
    $activeStarted = $null
    [void](Wait-PortClosed -Port $warmPort -TimeoutSeconds 20)
    Clear-KitServers -KitRoot $copiedKit
    $activePort = 0
    Remove-Item -LiteralPath (Join-Path $copiedKit 'home') -Recurse -Force -ErrorAction SilentlyContinue
    Remove-Item -LiteralPath (Join-Path $copiedKit 'launcher.log') -Force -ErrorAction SilentlyContinue

    $liveBefore = Get-LiveHomeFingerprint
    $activePort = Get-FreeTcpPort
    $startStopwatch = [System.Diagnostics.Stopwatch]::StartNew()
    $started = Start-KitLauncher -Paths $paths -Port $activePort
    $activeStarted = $started
    $state = Wait-KitServer -Process $started.Process -KitRoot $copiedKit -Port $activePort -TimeoutSeconds $StartupTimeoutSeconds
    $startStopwatch.Stop()
    if (-not $state.Ready) {
      Show-Diagnostics -Paths $paths -Started $started
    }
    Assert-True $state.Ready ('T4 copied kit server becomes ready within ' + $StartupTimeoutSeconds + 's')
    Write-Host ('        measured readiness: ' + ('{0:N1}s' -f $startStopwatch.Elapsed.TotalSeconds))
    Assert-Equal 401 $state.RootStatus 'T4 GET / responds with the auth fence'
    Assert-True ($null -ne $state.TokenUrl) 'T4 launcher.log printed a token URL'
    if ($null -ne $state.TokenUrl) {
      $page = Get-TokenPage -Url $state.TokenUrl
      Assert-Equal 200 $page.Status 'T4 token URL returns the web page'
      Assert-True ($page.Length -gt 1000) 'T4 web page has content'
      Assert-True $page.HasHtml 'T4 web page is HTML'
      Assert-Equal 200 $page.StatusWithCookie 'T4 / serves the page after the auth cookie'
    }
    $profileDirectory = Join-Path $copiedKit 'home\profiles\web'
    Assert-True (Test-Path -LiteralPath (Join-Path $copiedKit 'home') -PathType Container) 'T4 home was created below the copied kit'
    Assert-True (Test-Path -LiteralPath (Join-Path $profileDirectory 'package.json') -PathType Leaf) 'T4 web profile manifest exists in the kit home'
    Assert-True (Test-Path -LiteralPath (Join-Path $profileDirectory 'cordis.yml') -PathType Leaf) 'T4 web profile config exists in the kit home'
    Assert-True (Test-Path -LiteralPath (Join-Path $profileDirectory 'cordis.patch.yml') -PathType Leaf) 'T4 web profile patch exists in the kit home'
    Assert-True (Test-Path -LiteralPath (Join-Path $copiedKit 'home\storages\workspace.json') -PathType Leaf) 'T4 workspace record exists in the kit home'
    Assert-True (-not (Test-Path -LiteralPath (Join-Path $packedKit 'home\profiles'))) 'T4 the packed kit home stayed untouched'
    $logPath = Join-Path $copiedKit 'launcher.log'
    Assert-True (Test-Path -LiteralPath $logPath -PathType Leaf) 'T4 launcher.log was created in the copied kit'
    $logText = Read-TextFile $logPath
    Assert-Match $logText ('DSH_HOME: ' + [regex]::Escape((Join-Path $copiedKit 'home'))) 'T4 launcher.log records the kit home'
    Assert-Match $logText ('application root: ' + [regex]::Escape((Join-Path $copiedKit 'app'))) 'T4 launcher.log records the kit application'
    Assert-Match $logText ('node: ' + [regex]::Escape((Join-Path $copiedKit 'runtime\node.exe'))) 'T4 launcher.log records the bundled Node'
    Assert-Match $logText 'linhome-portable: launcher start' 'T4 launcher.log records the launcher start'

    Stop-ProcessTree -Process $started.Process
    $activeStarted = $null
    Assert-True (Wait-PortClosed -Port $activePort -TimeoutSeconds 20) 'T4 port is closed after stopping the server'
    Clear-KitServers -KitRoot $copiedKit
    $leftovers = @(Get-KitServerProcesses -KitRoot $copiedKit)
    Assert-Equal 0 $leftovers.Count 'T4 no server process was left behind'
    $liveAfter = Get-LiveHomeFingerprint
    Compare-LiveHome -Before $liveBefore -After $liveAfter -Prefix 'T4'
    $activePort = 0
    $activeKitRoot = $null
  }

  Write-Host ''
  Write-Host ('Checks: ' + $script:Checks + '; failures: ' + $script:Failures)
  if ($script:Failures -eq 0 -and $script:Checks -gt 0) {
    $resultCode = 0
    Write-Host 'ALL LINHOME KIT TESTS PASSED' -ForegroundColor Green
  } else {
    Write-Host 'LINHOME KIT TESTS FAILED' -ForegroundColor Red
  }
} finally {
  if ($null -ne $activeStarted) { Stop-ProcessTree -Process $activeStarted.Process }
  if (-not [string]::IsNullOrEmpty($activeKitRoot)) {
    Clear-KitServers -KitRoot $activeKitRoot
  }
  if ($activePort -gt 0) {
    Clear-KitServers -KitRoot $copiedKit
    if (-not (Wait-PortClosed -Port $activePort)) {
      Write-Host ('  FAIL  port ' + $activePort + ' is still open after shutdown') -ForegroundColor Red
      $script:Failures++
    }
  }
  foreach ($process in $script:Processes) { Stop-ProcessTree -Process $process }
  foreach ($name in $savedEnvironment.Keys) {
    Restore-EnvironmentVariable -Name $name -Value $savedEnvironment[$name]
  }
  if ($KeepTemps.IsPresent) {
    Write-Host ('Keeping test tree: ' + $testDirectory)
  } elseif (Test-Path -LiteralPath $testDirectory) {
    $testFull = [System.IO.Path]::GetFullPath($testDirectory)
    $baseFull = [System.IO.Path]::GetFullPath($baseRoot)
    if ($testFull.StartsWith($baseFull, [System.StringComparison]::OrdinalIgnoreCase) -and $testFull.Length -gt $baseFull.Length) {
      Remove-Item -LiteralPath $testFull -Recurse -Force -ErrorAction SilentlyContinue
    } else {
      Write-Host ('  WARNING: refusing to remove a test tree outside ' + $baseFull + ': ' + $testFull) -ForegroundColor DarkYellow
    }
  }
}

exit $resultCode
