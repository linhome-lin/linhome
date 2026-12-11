#requires -Version 5.1
<#
.SYNOPSIS
Launch Linhome from a portable directory with its own home.

.DESCRIPTION
The launcher resolves the portable root from its own location, creates
<portable>\home as the DeepSeek Harness home for the launched process, and
starts the Linhome web UI from the application tree in <portable>\app. It never
reads or writes the machine-wide profiles (no registry, no %APPDATA%), and it
refuses to start when the requested port is already taken.

Layout of a self-contained kit (assembled by tools\portable\pack.ps1):

  Linhome-kit\
    app\                  Linhome application checkout
    runtime\node.exe      bundled Node.js runtime
    home\                 DSH_HOME for this copy; profiles and sessions live here
    notes\                notes and user files for this copy; not written by Linhome
    tools\portable\       launcher.ps1, launcher.cmd
    kit.json              assembly record (source commit, versions, sizes)
    launcher.log          transcript of the launcher and the server it starts

The launcher also runs from a plain checkout. The application is resolved in
this order: LINHOME_REPO_ROOT when set, <portable>\app when it is a checkout,
the portable root when it is a checkout, then the nearest ancestor of the
launcher that is a checkout. A kit therefore needs neither LINHOME_REPO_ROOT nor
a system Node.js.

Node discovery order: LINHOME_NODE, <portable>\runtime\node.exe,
<portable>\runtime\node\node.exe, %USERPROFILE%\.dsh\dsh-runtimes\**\node.exe,
then node.exe on PATH.

.PARAMETER Port
TCP port for the web UI on 127.0.0.1. 0 (the default) lets the server pick a
free port. A non-zero port that is already in use makes the launcher stop with
exit code 3 before writing anything.

.PARAMETER NoOpen
Do not open the web UI in the default browser.

.PARAMETER DryRun
Print the resolved plan and validate prerequisites without creating directories,
writing launcher.log, or starting a process. The exit code reports what a real
run would do: 0 for a launchable plan, 3 when the port is busy.

.PARAMETER Help
Print the launcher usage and exit.

.EXAMPLE
powershell.exe -NoProfile -ExecutionPolicy Bypass -File tools\portable\launcher.ps1

.EXAMPLE
powershell.exe -NoProfile -ExecutionPolicy Bypass -File tools\portable\launcher.ps1 -Port 63652 -NoOpen

.EXAMPLE
powershell.exe -NoProfile -ExecutionPolicy Bypass -File tools\portable\launcher.ps1 -DryRun
#>
[CmdletBinding()]
param(
  # TCP port on 127.0.0.1; 0 lets the OS pick a free port. A bare number is a
  # positional shortcut for -Port.
  [Parameter(Position = 0)]
  [string]$Port = '0',

  # Do not open the web UI in the default browser.
  [switch]$NoOpen,

  # Print and validate the plan without writing files or starting processes.
  [switch]$DryRun,

  # Print the launcher usage.
  [switch]$Help,

  # Any argument the launcher does not own is a usage error.
  [Parameter(ValueFromRemainingArguments = $true)]
  [string[]]$RemainingArguments
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'

$script:Name = 'linhome-portable'
$script:Utf8NoBom = New-Object System.Text.UTF8Encoding($false)

$script:ExitOk = 0
$script:ExitRuntime = 1
$script:ExitUsage = 2
$script:ExitPortBusy = 3
$script:ExitPrerequisite = 4

$script:PortableRoot = $null
$script:RepoRoot = $null
$script:HomeDir = $null
$script:ProfileDir = $null
$script:NotesDir = $null
$script:LogPath = $null
$script:LoggingEnabled = $false

function Write-Usage {
  Write-Output @'
LinHome portable launcher

Usage:
  launcher.cmd [-Port <0-65535>] [-NoOpen] [-DryRun]
  launcher.ps1 [-Port <0-65535>] [-NoOpen] [-DryRun] [-Help]

Options:
  -Port <n>   TCP port on 127.0.0.1; 0 (default) lets the OS pick a free port.
  -NoOpen     Do not open the web UI in the default browser.
  -DryRun     Print and validate the plan without writing files or starting.
  -Help       Print this help.

Environment:
  LINHOME_PORTABLE_ROOT  Portable root override; defaults to the checkout root
                         for tools\portable\launcher.ps1, else the script folder.
  LINHOME_REPO_ROOT      Optional application override for a plain checkout; a
                         kit finds its application in <portable>\app without it.
  LINHOME_NODE           node.exe to use before the bundled/PATH lookup.

Exit codes:
  0  clean stop (DryRun: a real run would start)
  1  launcher or server runtime failure
  2  invalid command line
  3  requested port is already in use
  4  missing prerequisite (Node, Linhome application, or CLI entry)
'@
}

function Write-LauncherLine {
  param([string]$Message)
  $line = ('{0:o} {1}: {2}' -f [datetime]::UtcNow, $script:Name, $Message)
  if ($script:LoggingEnabled) {
    [System.IO.File]::AppendAllText($script:LogPath, $line + [Environment]::NewLine, $script:Utf8NoBom)
  }
  Write-Host ($script:Name + ': ' + $Message)
}

function Write-ServerLine {
  param([string]$Message)
  if ($script:LoggingEnabled) {
    $line = ('{0:o} {1}: [server] {2}' -f [datetime]::UtcNow, $script:Name, $Message)
    [System.IO.File]::AppendAllText($script:LogPath, $line + [Environment]::NewLine, $script:Utf8NoBom)
  }
  Write-Host $Message
}

function Write-LauncherError {
  param([string]$Message)
  $text = $script:Name + ': ERROR: ' + $Message
  if ($script:LoggingEnabled) {
    try {
      $line = ('{0:o} {1}: ERROR: {2}' -f [datetime]::UtcNow, $script:Name, $Message)
      [System.IO.File]::AppendAllText($script:LogPath, $line + [Environment]::NewLine, $script:Utf8NoBom)
    } catch {
      # The failure report must still reach stderr when the log is unwritable.
    }
  }
  [Console]::Error.WriteLine($text)
}

function Format-CommandLine {
  param([string]$FilePath, [string[]]$Arguments)
  $parts = New-Object 'System.Collections.Generic.List[string]'
  $parts.Add('"' + $FilePath + '"')
  foreach ($argument in $Arguments) {
    if ($argument -match '[\s"]') {
      $parts.Add('"' + ($argument -replace '"', '\"') + '"')
    } else {
      $parts.Add($argument)
    }
  }
  return ($parts -join ' ')
}

function Resolve-PortableRoot {
  param([string]$OwnDirectory)
  if (-not [string]::IsNullOrWhiteSpace($env:LINHOME_PORTABLE_ROOT)) {
    $override = [System.IO.Path]::GetFullPath($env:LINHOME_PORTABLE_ROOT)
    if (-not (Test-Path -LiteralPath $override -PathType Container)) {
      throw [System.IO.DirectoryNotFoundException]::new(
        'LINHOME_PORTABLE_ROOT does not name an existing directory: ' + $override)
    }
    return $override
  }
  $ownParent = Split-Path -Parent $OwnDirectory
  $ownGrandParent = if ($null -ne $ownParent) { Split-Path -Parent $ownParent } else { $null }
  if ($null -ne $ownGrandParent -and
    (Split-Path -Leaf $OwnDirectory) -ieq 'portable' -and
    (Split-Path -Leaf $ownParent) -ieq 'tools') {
    return [System.IO.Path]::GetFullPath($ownGrandParent)
  }
  return [System.IO.Path]::GetFullPath($OwnDirectory)
}

function Test-LinhomeCheckout {
  param([string]$Directory)
  $rootManifest = Join-Path $Directory 'package.json'
  $cliManifest = Join-Path $Directory 'apps\cli\package.json'
  if (-not (Test-Path -LiteralPath $rootManifest -PathType Leaf)) { return $false }
  if (-not (Test-Path -LiteralPath $cliManifest -PathType Leaf)) { return $false }
  try {
    $root = Get-Content -LiteralPath $rootManifest -Raw | ConvertFrom-Json
    $cli = Get-Content -LiteralPath $cliManifest -Raw | ConvertFrom-Json
  } catch {
    return $false
  }
  return ($root.name -eq '@deepseek-ai/dsh-root' -and $cli.name -eq '@deepseek-ai/dsh')
}

function Resolve-RepoRoot {
  param([string]$PortableRoot, [string]$OwnDirectory)
  if (-not [string]::IsNullOrWhiteSpace($env:LINHOME_REPO_ROOT)) {
    $override = [System.IO.Path]::GetFullPath($env:LINHOME_REPO_ROOT)
    if (-not (Test-LinhomeCheckout $override)) {
      throw [System.IO.DirectoryNotFoundException]::new(
        'LINHOME_REPO_ROOT does not name a Linhome checkout: ' + $override)
    }
    return $override
  }
  # A self-contained kit keeps the application in <portable>\app.
  $kitApplication = Join-Path $PortableRoot 'app'
  if (Test-LinhomeCheckout $kitApplication) { return $kitApplication }
  if (Test-LinhomeCheckout $PortableRoot) { return $PortableRoot }
  $candidate = $OwnDirectory
  for ($level = 0; $level -lt 8; $level++) {
    $candidate = Split-Path -Parent $candidate
    if ([string]::IsNullOrEmpty($candidate)) { break }
    if (Test-LinhomeCheckout $candidate) { return $candidate }
  }
  throw [System.IO.DirectoryNotFoundException]::new(
    'no Linhome application found; expected app\ next to this launcher (a self-contained kit), a checkout containing the launcher, or LINHOME_REPO_ROOT')
}

function Resolve-Node {
  param([string]$PortableRoot)
  $candidates = @()
  if (-not [string]::IsNullOrWhiteSpace($env:LINHOME_NODE)) {
    $candidates += [pscustomobject]@{ Path = [System.IO.Path]::GetFullPath($env:LINHOME_NODE); Source = 'LINHOME_NODE' }
  }
  $candidates += [pscustomobject]@{ Path = (Join-Path $PortableRoot 'runtime\node.exe'); Source = 'portable runtime' }
  $candidates += [pscustomobject]@{ Path = (Join-Path $PortableRoot 'runtime\node\node.exe'); Source = 'portable runtime' }
  foreach ($candidate in $candidates) {
    if (Test-Path -LiteralPath $candidate.Path -PathType Leaf) { return $candidate }
  }

  $userProfile = $env:USERPROFILE
  if ([string]::IsNullOrWhiteSpace($userProfile)) {
    $userProfile = [Environment]::GetFolderPath('UserProfile')
  }
  if (-not [string]::IsNullOrWhiteSpace($userProfile)) {
    $runtimes = Join-Path $userProfile '.dsh\dsh-runtimes'
    if (Test-Path -LiteralPath $runtimes -PathType Container) {
      $bundled = Get-ChildItem -LiteralPath $runtimes -Recurse -Filter 'node.exe' -File -ErrorAction SilentlyContinue |
        Sort-Object -Property LastWriteTime -Descending |
        Select-Object -First 1
      if ($null -ne $bundled) {
        return [pscustomobject]@{ Path = $bundled.FullName; Source = 'dsh-runtimes' }
      }
    }
  }

  $onPath = Get-Command -Name 'node.exe' -CommandType Application -ErrorAction SilentlyContinue |
    Select-Object -First 1
  if ($null -eq $onPath) {
    $onPath = Get-Command -Name 'node' -CommandType Application -ErrorAction SilentlyContinue |
      Select-Object -First 1
  }
  if ($null -ne $onPath) {
    return [pscustomobject]@{ Path = $onPath.Source; Source = 'PATH' }
  }
  throw [System.IO.FileNotFoundException]::new(
    'node.exe not found; set LINHOME_NODE, add runtime\node.exe to the portable root, or install Node.js')
}

function Get-NodeVersionText {
  param([string]$NodePath)
  $previousPreference = $ErrorActionPreference
  try {
    $ErrorActionPreference = 'Continue'
    $output = @(& $NodePath '--version' 2>&1)
    $versionExit = $LASTEXITCODE
    if ($versionExit -ne 0 -or $output.Count -eq 0) { return $null }
    return ([string]($output | Select-Object -First 1)).Trim()
  } catch {
    return $null
  } finally {
    $ErrorActionPreference = $previousPreference
  }
}

function Resolve-CliCommand {
  param([string]$RepoRoot)
  $builtEntry = Join-Path $RepoRoot 'apps\cli\lib\bin.js'
  if (Test-Path -LiteralPath $builtEntry -PathType Leaf) {
    return [pscustomobject]@{ Kind = 'built'; Entry = $builtEntry; NodeArguments = @($builtEntry) }
  }
  $sourceEntry = Join-Path $RepoRoot 'apps\cli\src\bin.ts'
  if (Test-Path -LiteralPath $sourceEntry -PathType Leaf) {
    $tsxLoader = Join-Path $RepoRoot 'node_modules\tsx\dist\esm\index.mjs'
    if (-not (Test-Path -LiteralPath $tsxLoader -PathType Leaf)) {
      throw [System.IO.FileNotFoundException]::new(
        'apps\cli\lib\bin.js is missing and node_modules\tsx is not installed; build the checkout with pnpm run build:artifacts')
    }
    $loaderUrl = 'file:///' + ($tsxLoader -replace '\\', '/')
    return [pscustomobject]@{
      Kind = 'source'
      Entry = $sourceEntry
      NodeArguments = @('--import', $loaderUrl, $sourceEntry)
    }
  }
  throw [System.IO.FileNotFoundException]::new(
    'no CLI entry found; build the checkout with pnpm run build:artifacts (apps\cli\lib\bin.js)')
}

function Test-PortAvailable {
  param([int]$PortNumber)
  $listener = $null
  try {
    $listener = New-Object System.Net.Sockets.TcpListener([System.Net.IPAddress]::Loopback, $PortNumber)
    $listener.Start()
    return $true
  } catch [System.Net.Sockets.SocketException] {
    return $false
  } finally {
    if ($null -ne $listener) {
      try { $listener.Stop() } catch {
        # A listener that failed to start has nothing to release.
      }
    }
  }
}

function Invoke-PortPreflight {
  param([int]$PortNumber)
  if ($PortNumber -eq 0) { return }
  if (-not (Test-PortAvailable $PortNumber)) {
    Write-LauncherError ('port ' + $PortNumber + ' is already in use on 127.0.0.1; refusing to start')
    throw [System.InvalidOperationException]::new('port-busy')
  }
}

function Initialize-PortableDirectories {
  param([string]$HomePath, [string]$NotesPath)
  New-Item -ItemType Directory -Path $HomePath -Force | Out-Null
  New-Item -ItemType Directory -Path $NotesPath -Force | Out-Null
}

# --- main ------------------------------------------------------------------

if ($Help.IsPresent) {
  Write-Usage
  exit $script:ExitOk
}

if ($null -ne $RemainingArguments -and $RemainingArguments.Count -gt 0) {
  Write-LauncherError ('unexpected argument(s): ' + ($RemainingArguments -join ' '))
  Write-Usage
  exit $script:ExitUsage
}

$portNumber = 0
if (-not [int]::TryParse($Port, [ref]$portNumber) -or $portNumber -lt 0 -or $portNumber -gt 65535) {
  Write-LauncherError ('-Port must be an integer between 0 and 65535, got "' + $Port + '"')
  Write-Usage
  exit $script:ExitUsage
}

try {
  $script:PortableRoot = Resolve-PortableRoot -OwnDirectory $PSScriptRoot
  $script:HomeDir = Join-Path $script:PortableRoot 'home'
  $script:ProfileDir = Join-Path $script:HomeDir 'profiles\web'
  $script:NotesDir = Join-Path $script:PortableRoot 'notes'
  $script:LogPath = Join-Path $script:PortableRoot 'launcher.log'
  $script:RepoRoot = Resolve-RepoRoot -PortableRoot $script:PortableRoot -OwnDirectory $PSScriptRoot
  $node = Resolve-Node -PortableRoot $script:PortableRoot
  $cli = Resolve-CliCommand -RepoRoot $script:RepoRoot
} catch [System.IO.DirectoryNotFoundException] {
  Write-LauncherError $_.Exception.Message
  exit $script:ExitPrerequisite
} catch [System.IO.FileNotFoundException] {
  Write-LauncherError $_.Exception.Message
  exit $script:ExitPrerequisite
}

$nodeVersion = Get-NodeVersionText -NodePath $node.Path
if ($null -eq $nodeVersion) {
  Write-LauncherError ('node.exe at ' + $node.Path + ' could not run --version')
  exit $script:ExitPrerequisite
}

$cliArguments = @('web', '--host', '127.0.0.1', '--port', [string]$portNumber)
if ($NoOpen.IsPresent) { $cliArguments += '--no-open' }
$nodeArguments = @($cli.NodeArguments) + $cliArguments
$commandLine = Format-CommandLine -FilePath $node.Path -Arguments $nodeArguments

if ($DryRun.IsPresent) {
  $exitCode = $script:ExitOk
  Write-Output ($script:Name + ': DRY RUN; nothing will be written or started')
  Write-Output ($script:Name + ': portable root: ' + $script:PortableRoot)
  Write-Output ($script:Name + ': application root: ' + $script:RepoRoot)
  Write-Output ($script:Name + ': DSH_HOME: ' + $script:HomeDir)
  Write-Output ($script:Name + ': DSH_PROFILE_DIR: ' + $script:ProfileDir)
  Write-Output ($script:Name + ': notes directory: ' + $script:NotesDir)
  Write-Output ($script:Name + ': launcher.log: ' + $script:LogPath)
  Write-Output ($script:Name + ': node: ' + $node.Path + ' (' + $node.Source + ', ' + $nodeVersion + ')')
  Write-Output ($script:Name + ': CLI entry: ' + $cli.Entry + ' (' + $cli.Kind + ')')
  Write-Output ($script:Name + ': command: ' + $commandLine)
  if ($portNumber -eq 0) {
    Write-Output ($script:Name + ': port: 0 (OS picks a free port)')
  } elseif (Test-PortAvailable $portNumber) {
    Write-Output ($script:Name + ': port: ' + $portNumber + ' is free')
  } else {
    Write-Output ($script:Name + ': port: ' + $portNumber + ' is busy; a real run would refuse with exit ' + $script:ExitPortBusy)
    $exitCode = $script:ExitPortBusy
  }
  exit $exitCode
}

try {
  Invoke-PortPreflight -PortNumber $portNumber
} catch [System.InvalidOperationException] {
  exit $script:ExitPortBusy
}

try {
  Initialize-PortableDirectories -HomePath $script:HomeDir -NotesPath $script:NotesDir
  $script:LoggingEnabled = $true
  Write-LauncherLine ('launcher start (powershell ' + $PSVersionTable.PSVersion.ToString() + ')')
  Write-LauncherLine ('portable root: ' + $script:PortableRoot)
  Write-LauncherLine ('application root: ' + $script:RepoRoot)
  Write-LauncherLine ('node: ' + $node.Path + ' (' + $node.Source + ', ' + $nodeVersion + ')')
  Write-LauncherLine ('CLI entry: ' + $cli.Entry + ' (' + $cli.Kind + ')')
  Write-LauncherLine ('DSH_HOME: ' + $script:HomeDir)
  Write-LauncherLine ('DSH_PROFILE_DIR: ' + $script:ProfileDir)
  Write-LauncherLine ('command: ' + $commandLine)

  $env:DSH_HOME = $script:HomeDir
  $env:DSH_PROFILE_DIR = $script:ProfileDir

  Write-LauncherLine ('starting server on http://127.0.0.1:' + $portNumber + '/')
  $exitCode = 1
  try {
    $previousPreference = $ErrorActionPreference
    $ErrorActionPreference = 'Continue'
    try {
      & $node.Path @nodeArguments 2>&1 | ForEach-Object {
        $text = [string]$_
        if ($text.Length -gt 0) { Write-ServerLine $text }
      }
      $childExit = $LASTEXITCODE
      if ($null -ne $childExit) { $exitCode = [int]$childExit }
    } finally {
      $ErrorActionPreference = $previousPreference
    }
  } catch {
    Write-LauncherError ('server failed: ' + $_.Exception.Message)
    $exitCode = $script:ExitRuntime
  }
  Write-LauncherLine ('server stopped with exit code ' + $exitCode)
  exit $exitCode
} catch {
  Write-LauncherError ('launch failed: ' + $_.Exception.Message)
  exit $script:ExitRuntime
}
