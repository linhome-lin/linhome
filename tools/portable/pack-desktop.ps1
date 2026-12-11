#requires -Version 5.1
<#
.SYNOPSIS
Build and stage the unsigned Windows x64 Electron desktop application.

.DESCRIPTION
pack-desktop.ps1 turns a prepared Linhome checkout into a runnable unsigned
Electron application tree. It resolves the checkout from its own location, checks
the tools the repository's packaging sequence shells out to, runs the
repository's own unsigned directory build, copies the resulting win-unpacked tree
into <target>\desktop, proves that Linhome.exe is an x64 PE image, and records the
result in <target>\desktop.json.

The output is an unsigned local test build: no Authenticode signature, no NSIS
installer, and no automatic-update feed. It is not qualified for distribution or
update publishing. The build still runs the packaged-runtime smoke checks the
repository performs for unsigned Windows builds.

The build is started through the checkout's own pnpm JavaScript entry
(node_modules\pnpm\bin\pnpm.cjs). The repository's packaging script re-launches
pnpm as `node <npm_execpath>`, so a standalone pnpm.exe on PATH cannot be its
entry: Node rejects the .exe extension. The JavaScript entry keeps every nested
pnpm invocation runnable.

The build needs, besides this checkout: Windows x64, Node.js satisfying the
repository engine range, PowerShell 7 with Authenticode support (the default
portable install is D:\Tools\pwsh7), Visual Studio C++ Build Tools with the x64
toolset, a Windows SDK, the .NET SDK 10 (the Computer Use helper sets C# language
version 14; the default portable install is D:\Tools\dotnet10), tar, and network
access for Electron, Node.js, Python, PyPI and the npm production closure. The
build writes only below the checkout's apps\desktop\.desktop-build and below
<target>; it never reads or writes %USERPROFILE%\.dsh, and its runtime smoke tests
use their own temporary homes.

.PARAMETER TargetDir
Directory that receives the staged application. Default: D:\Linhome-kit, the same
kit root tools\portable\pack.ps1 assembles, so the two layers can share one
directory. The staged tree is written to <target>\desktop and the record to
<target>\desktop.json; nothing else below <target> is replaced. The directory
must not be the repository, sit inside it, or overlap %USERPROFILE%\.dsh.

.PARAMETER SourceRepo
Linhome checkout to build. Default: the parent of this script's tools\portable
folder.

.PARAMETER PwshRoot
Directory containing the portable pwsh.exe that is put first on PATH for the
build. Default: D:\Tools\pwsh7. When the directory has no pwsh.exe, a pwsh.exe on
PATH is used instead.

.PARAMETER DotnetRoot
Directory containing the .NET SDK 10 dotnet.exe that is put first on PATH for the
build. Default: D:\Tools\dotnet10. The Computer Use helper project sets C#
language version 14, which needs the .NET 10 SDK; another directory or a PATH
install is the fallback.

.PARAMETER NodeExe
node.exe used to run the build. Default: the first candidate that satisfies the
repository engine range, in order LINHOME_NODE, node.exe on PATH, the Node.js
install directories, then C:\Tools\Nodejs.

.PARAMETER SkipBuild
Copy the existing unsigned build output instead of running the build again. Use
it to re-stage a tree that was already built; staging does not change the
artifact.

.PARAMETER Help
Print this help and exit.

.EXAMPLE
powershell.exe -NoProfile -ExecutionPolicy Bypass -File tools\portable\pack-desktop.ps1

.EXAMPLE
powershell.exe -NoProfile -ExecutionPolicy Bypass -File tools\portable\pack-desktop.ps1 -TargetDir E:\Linhome-kit -PwshRoot D:\Tools\pwsh7

.EXAMPLE
powershell.exe -NoProfile -ExecutionPolicy Bypass -File tools\portable\pack-desktop.ps1 -SkipBuild
#>
[CmdletBinding()]
param(
  # Kit root that receives desktop\ and desktop.json; a bare path is positional.
  [Parameter(Position = 0)]
  [string]$TargetDir = 'D:\Linhome-kit',

  # Linhome checkout to build.
  [string]$SourceRepo,

  # Directory containing the portable pwsh.exe used for the build.
  [string]$PwshRoot = 'D:\Tools\pwsh7',

  # Directory containing the .NET SDK 10 dotnet.exe used for the build.
  [string]$DotnetRoot = 'D:\Tools\dotnet10',

  # node.exe used to run the build.
  [string]$NodeExe,

  # Stage the existing unsigned build output instead of rebuilding.
  [switch]$SkipBuild,

  # Print this help and exit.
  [switch]$Help,

  # Any argument this script does not own is a usage error.
  [Parameter(ValueFromRemainingArguments = $true)]
  [string[]]$RemainingArguments
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'

$script:Name = 'linhome-pack-desktop'
$script:Utf8NoBom = New-Object System.Text.UTF8Encoding($false)

$script:ExitOk = 0
$script:ExitFailure = 1
$script:ExitUsage = 2
$script:ExitPrerequisite = 3
$script:ExitTargetConflict = 4

$script:AppId = 'com.linhome.app'
$script:TargetName = 'win-x64'
$script:BuildFilter = '@deepseek-ai/dsh-desktop'
$script:BuildScript = 'package:win:x64:unsigned'
$script:MinimumDotnetSdkMajor = 10
$script:ArtifactRelativePath = 'apps\desktop\.desktop-build\targets\win-x64\unsigned-artifacts\win-unpacked'
$script:BuildLog = $null
$script:Staged = $false

function Write-Usage {
  Write-Output @'
Linhome unsigned desktop builder

Usage:
  pack-desktop.ps1 [-TargetDir <dir>] [-SourceRepo <checkout>] [-PwshRoot <dir>]
                   [-DotnetRoot <dir>] [-NodeExe <node.exe>] [-SkipBuild] [-Help]

Options:
  -TargetDir <dir>      Kit root receiving desktop\ and desktop.json
                        (default D:\Linhome-kit).
  -SourceRepo <checkout>  Checkout to build (default: this repository).
  -PwshRoot <dir>       Directory holding the portable pwsh.exe (default
                        D:\Tools\pwsh7); a pwsh.exe on PATH is the fallback.
  -DotnetRoot <dir>     Directory holding the .NET SDK 10 dotnet.exe (default
                        D:\Tools\dotnet10); dotnet from PATH is the fallback.
  -NodeExe <node.exe>   Node.js used for the build (default: the first candidate
                        inside the repository engine range).
  -SkipBuild            Copy the existing unsigned build output without rebuilding.
  -Help                 Print this help and exit.

Result:
  <target>\desktop\           unsigned win-unpacked application tree
  <target>\desktop\Linhome.exe  the packaged Electron application
  <target>\desktop.json       machine-readable build and staging record

Exit codes:
  0  application built and staged
  1  build or staging failed
  2  invalid command line
  3  missing prerequisite (checkout, .env.windows, Node.js, PowerShell 7, .NET
     SDK 10, pnpm, tar, or Visual Studio C++ Build Tools)
  4  target conflicts with the repository, the user home, or the filesystem root
'@
}

function Write-Step {
  param([string]$Message)
  Write-Host ($script:Name + ': ' + $Message)
}

function Write-Fail {
  param([string]$Message)
  [Console]::Error.WriteLine($script:Name + ': ERROR: ' + $Message)
}

function Format-Elapsed {
  param([System.Diagnostics.Stopwatch]$Stopwatch)
  return ('{0:N1}s' -f $Stopwatch.Elapsed.TotalSeconds)
}

function Test-PathFile {
  param([string]$Path)
  return (Test-Path -LiteralPath $Path -PathType Leaf)
}

function Assert-Checkout {
  param([string]$Directory, [string]$Label)
  $rootManifest = Join-Path $Directory 'package.json'
  $desktopManifest = Join-Path $Directory 'apps\desktop\package.json'
  if (-not (Test-Path -LiteralPath $Directory -PathType Container)) {
    throw [System.IO.DirectoryNotFoundException]::new($Label + ' does not exist: ' + $Directory)
  }
  if (-not (Test-PathFile $rootManifest)) {
    throw [System.IO.DirectoryNotFoundException]::new($Label + ' is not a Linhome checkout: ' + $rootManifest + ' is missing')
  }
  if (-not (Test-PathFile $desktopManifest)) {
    throw [System.IO.DirectoryNotFoundException]::new($Label + ' is not a Linhome checkout: ' + $desktopManifest + ' is missing')
  }
  $root = Get-Content -LiteralPath $rootManifest -Raw | ConvertFrom-Json
  $desktop = Get-Content -LiteralPath $desktopManifest -Raw | ConvertFrom-Json
  if ($root.name -ne '@deepseek-ai/dsh-root' -or $desktop.name -ne '@deepseek-ai/dsh-desktop') {
    throw [System.IO.DirectoryNotFoundException]::new($Label + ' is not a Linhome checkout: package names do not match @deepseek-ai/dsh-root and @deepseek-ai/dsh-desktop')
  }
  return [pscustomobject]@{
    Root = $Directory
    Version = [string]$desktop.version
    DesktopVersion = [string]$desktop.version
    NodeEngine = [string]$root.engines.node
  }
}

function Get-GitInfo {
  param([string]$Repository)
  $info = [pscustomobject]@{ Commit = 'unknown'; Branch = 'unknown'; Dirty = $false }
  $git = Get-Command -Name 'git.exe' -CommandType Application -ErrorAction SilentlyContinue |
    Select-Object -First 1
  if ($null -eq $git) { return $info }
  $previousPreference = $ErrorActionPreference
  try {
    $ErrorActionPreference = 'Continue'
    $commit = @(& $git.Source '-C' $Repository 'rev-parse' 'HEAD' 2>&1)
    if ($LASTEXITCODE -eq 0 -and $commit.Count -gt 0) {
      $info.Commit = ([string]$commit[0]).Trim()
    }
    $branch = @(& $git.Source '-C' $Repository 'rev-parse' '--abbrev-ref' 'HEAD' 2>&1)
    if ($LASTEXITCODE -eq 0 -and $branch.Count -gt 0) {
      $info.Branch = ([string]$branch[0]).Trim()
    }
    $status = @(& $git.Source '-C' $Repository 'status' '--porcelain' 2>&1)
    if ($LASTEXITCODE -eq 0) {
      foreach ($line in $status) {
        if (-not [string]::IsNullOrWhiteSpace([string]$line)) { $info.Dirty = $true; break }
      }
    }
  } catch {
    # Git information is advisory; a checkout without a usable git works.
  } finally {
    $ErrorActionPreference = $previousPreference
  }
  return $info
}

function Get-TreeStats {
  param([string]$Path)
  $bytes = [long]0
  $files = 0
  $directories = 0
  if (-not (Test-Path -LiteralPath $Path -PathType Container)) {
    return [pscustomobject]@{ Bytes = $bytes; Files = $files; Directories = $directories }
  }
  $stack = New-Object 'System.Collections.Generic.Stack[string]'
  $stack.Push($Path)
  while ($stack.Count -gt 0) {
    $current = $stack.Pop()
    try {
      foreach ($entry in [System.IO.Directory]::EnumerateFileSystemEntries($current)) {
        try {
          $attributes = [System.IO.File]::GetAttributes($entry)
          if (($attributes -band [System.IO.FileAttributes]::ReparsePoint) -ne 0) {
            # A reparse point is metadata, not payload; never descend into it.
            if (($attributes -band [System.IO.FileAttributes]::Directory) -ne 0) { $directories++ }
            else { $files++; try { $bytes += (New-Object System.IO.FileInfo($entry)).Length } catch { } }
            continue
          }
          if (($attributes -band [System.IO.FileAttributes]::Directory) -ne 0) {
            $directories++
            $stack.Push($entry)
          } else {
            $files++
            try { $bytes += (New-Object System.IO.FileInfo($entry)).Length } catch { }
          }
        } catch [System.IO.IOException] {
          # A file removed during the scan still counts as seen; skip it.
        }
      }
    } catch [System.IO.IOException] {
      # An unreadable directory contributes nothing to the total.
    } catch [System.UnauthorizedAccessException] {
      # An unreadable directory contributes nothing to the total.
    }
  }
  return [pscustomobject]@{ Bytes = $bytes; Files = $files; Directories = $directories }
}

function ConvertTo-SemVer {
  param([string]$Version)
  if ([string]::IsNullOrWhiteSpace($Version)) { return $null }
  $match = [regex]::Match($Version.Trim(), '^v?(\d+)\.(\d+)\.(\d+)')
  if (-not $match.Success) { return $null }
  return [pscustomobject]@{
    Major = [int]$match.Groups[1].Value
    Minor = [int]$match.Groups[2].Value
    Patch = [int]$match.Groups[3].Value
    Text = $Version.Trim()
  }
}

function Compare-SemVer {
  param([pscustomobject]$Left, [pscustomobject]$Right)
  if ($Left.Major -ne $Right.Major) { return [math]::Sign($Left.Major - $Right.Major) }
  if ($Left.Minor -ne $Right.Minor) { return [math]::Sign($Left.Minor - $Right.Minor) }
  return [math]::Sign($Left.Patch - $Right.Patch)
}

function Test-NodeEngineRange {
  param([string]$VersionText, [string]$Range)
  $version = ConvertTo-SemVer $VersionText
  if ($null -eq $version) { return $false }
  if ([string]::IsNullOrWhiteSpace($Range)) { return $true }
  foreach ($rawClause in ($Range -split '\|\|')) {
    $clause = $rawClause.Trim()
    if ($clause -eq '') { continue }
    $caret = [regex]::Match($clause, '^\^(\d+)\.(\d+)\.(\d+)$')
    if ($caret.Success) {
      $floor = [pscustomobject]@{
        Major = [int]$caret.Groups[1].Value
        Minor = [int]$caret.Groups[2].Value
        Patch = [int]$caret.Groups[3].Value
      }
      if ($version.Major -eq $floor.Major -and (Compare-SemVer $version $floor) -ge 0) { return $true }
      continue
    }
    $atLeast = [regex]::Match($clause, '^>=(\d+)\.(\d+)\.(\d+)$')
    if ($atLeast.Success) {
      $floor = [pscustomobject]@{
        Major = [int]$atLeast.Groups[1].Value
        Minor = [int]$atLeast.Groups[2].Value
        Patch = [int]$atLeast.Groups[3].Value
      }
      if ((Compare-SemVer $version $floor) -ge 0) { return $true }
    }
  }
  return $false
}

function Invoke-NodeVersion {
  param([string]$NodePath)
  $previousPreference = $ErrorActionPreference
  try {
    $ErrorActionPreference = 'Continue'
    $output = @(& $NodePath '--version' 2>&1)
    $versionExit = $LASTEXITCODE
    if ($versionExit -ne 0 -or $output.Count -eq 0) { return $null }
    $versionText = ([string]($output | Select-Object -First 1)).Trim()
    if ($versionText -eq '') { return $null }
    return [pscustomobject]@{ Path = $NodePath; Version = $versionText }
  } catch {
    return $null
  } finally {
    $ErrorActionPreference = $previousPreference
  }
}

function Resolve-NodePath {
  param([string]$Requested, [string]$EngineRange)
  $candidates = New-Object 'System.Collections.Generic.List[pscustomobject]'
  $seen = New-Object 'System.Collections.Generic.HashSet[string]'
  $addCandidate = {
    param([string]$Path, [string]$Source)
    if ([string]::IsNullOrWhiteSpace($Path)) { return }
    $full = [System.IO.Path]::GetFullPath($Path)
    if (-not (Test-PathFile $full)) { return }
    $key = $full.ToLowerInvariant()
    if (-not $seen.Add($key)) { return }
    $candidates.Add([pscustomobject]@{ Path = $full; Source = $Source })
  }
  if (-not [string]::IsNullOrWhiteSpace($Requested)) {
    & $addCandidate $Requested '-NodeExe'
  }
  if (-not [string]::IsNullOrWhiteSpace($env:LINHOME_NODE)) {
    & $addCandidate $env:LINHOME_NODE 'LINHOME_NODE'
  }
  $onPathExe = Get-Command -Name 'node.exe' -CommandType Application -ErrorAction SilentlyContinue |
    Select-Object -First 1
  if ($null -ne $onPathExe) { & $addCandidate $onPathExe.Source 'PATH' }
  $onPath = Get-Command -Name 'node' -CommandType Application -ErrorAction SilentlyContinue |
    Select-Object -First 1
  if ($null -ne $onPath -and $onPath.Source -match '\.exe$') { & $addCandidate $onPath.Source 'PATH' }
  $installDirectories = @('C:\Tools\Nodejs')
  if (-not [string]::IsNullOrWhiteSpace($env:ProgramFiles)) {
    $installDirectories += (Join-Path $env:ProgramFiles 'nodejs')
  }
  foreach ($installDirectory in $installDirectories) {
    & $addCandidate (Join-Path $installDirectory 'node.exe') 'install directory'
  }
  $rejected = New-Object 'System.Collections.Generic.List[string]'
  foreach ($candidate in $candidates) {
    $resolved = Invoke-NodeVersion $candidate.Path
    if ($null -eq $resolved) {
      $rejected.Add(($candidate.Path + ' (' + $candidate.Source + '): --version failed'))
      continue
    }
    if (Test-NodeEngineRange -VersionText $resolved.Version -Range $EngineRange) {
      return [pscustomobject]@{
        Path = $resolved.Path
        Version = $resolved.Version
        Source = $candidate.Source
        Engine = $EngineRange
      }
    }
    $rejected.Add(($candidate.Path + ' (' + $candidate.Source + '): ' + $resolved.Version))
  }
  $details = 'Node.js satisfying "' + $EngineRange + '" was not found; searched: ' +
    ($(if ($rejected.Count -eq 0) { 'no candidates' } else { $rejected -join '; ' }))
  throw [System.IO.FileNotFoundException]::new($details)
}

function Resolve-Pwsh {
  param([string]$RequestedRoot)
  $candidates = New-Object 'System.Collections.Generic.List[pscustomobject]'
  if (-not [string]::IsNullOrWhiteSpace($RequestedRoot)) {
    $candidates.Add([pscustomobject]@{ Path = (Join-Path $RequestedRoot 'pwsh.exe'); Source = '-PwshRoot' })
  }
  $onPath = Get-Command -Name 'pwsh.exe' -CommandType Application -ErrorAction SilentlyContinue |
    Select-Object -First 1
  if ($null -ne $onPath) {
    $candidates.Add([pscustomobject]@{ Path = $onPath.Source; Source = 'PATH' })
  }
  $checked = New-Object 'System.Collections.Generic.List[string]'
  foreach ($candidate in $candidates) {
    $path = $candidate.Path
    if (-not (Test-PathFile $path)) {
      $checked.Add(($path + ' (' + $candidate.Source + '): missing'))
      continue
    }
    $previousPreference = $ErrorActionPreference
    $versionText = $null
    $probeExit = 1
    try {
      $ErrorActionPreference = 'Continue'
      $versionOutput = @(& $path '-NoProfile' '-NonInteractive' '-Command' '$PSVersionTable.PSVersion.ToString()' 2>&1)
      $versionText = ([string]($versionOutput | Select-Object -First 1)).Trim()
      & $path '-NoProfile' '-NonInteractive' '-Command' 'if ($PSVersionTable.PSVersion.Major -lt 7) { exit 1 }; Import-Module "$PSHOME/Modules/Microsoft.PowerShell.Security/Microsoft.PowerShell.Security.psd1" -ErrorAction Stop; Get-Command Get-AuthenticodeSignature -ErrorAction Stop | Out-Null' | Out-Null
      $probeExit = $LASTEXITCODE
    } catch {
      $probeExit = 1
    } finally {
      $ErrorActionPreference = $previousPreference
    }
    $major = 0
    if ($null -ne $versionText) {
      $parsed = ConvertTo-SemVer $versionText
      if ($null -ne $parsed) { $major = $parsed.Major }
    }
    if ($major -lt 7 -or $probeExit -ne 0) {
      $checked.Add(($path + ' (' + $candidate.Source + '): PowerShell ' + [string]$versionText + ', Authenticode probe exit ' + [string]$probeExit))
      continue
    }
    return [pscustomobject]@{ Path = $path; Version = [string]$versionText; Source = $candidate.Source }
  }
  throw [System.IO.FileNotFoundException]::new(
    'PowerShell 7 with Authenticode support was not found; searched: ' +
    ($(if ($checked.Count -eq 0) { 'no candidates' } else { $checked -join '; ' })) +
    '. Run the build with -PwshRoot <dir> pointing at a portable PowerShell 7, or put pwsh.exe on PATH.')
}

function Resolve-Dotnet {
  param([string]$RequestedRoot)
  $candidates = New-Object 'System.Collections.Generic.List[pscustomobject]'
  $seen = New-Object 'System.Collections.Generic.HashSet[string]'
  $addCandidate = {
    param([string]$Path, [string]$Source)
    if ([string]::IsNullOrWhiteSpace($Path)) { return }
    $full = [System.IO.Path]::GetFullPath($Path)
    if (-not (Test-PathFile $full)) { return }
    $key = $full.ToLowerInvariant()
    if (-not $seen.Add($key)) { return }
    $candidates.Add([pscustomobject]@{ Path = $full; Source = $Source })
  }
  if (-not [string]::IsNullOrWhiteSpace($RequestedRoot)) {
    & $addCandidate (Join-Path $RequestedRoot 'dotnet.exe') '-DotnetRoot'
  }
  $onPath = Get-Command -Name 'dotnet.exe' -CommandType Application -ErrorAction SilentlyContinue |
    Select-Object -First 1
  if ($null -ne $onPath) { & $addCandidate $onPath.Source 'PATH' }
  $installDirectories = @('C:\Program Files\dotnet')
  if (-not [string]::IsNullOrWhiteSpace($env:ProgramFiles)) {
    $installDirectories += (Join-Path $env:ProgramFiles 'dotnet')
  }
  foreach ($installDirectory in $installDirectories) {
    & $addCandidate (Join-Path $installDirectory 'dotnet.exe') 'install directory'
  }
  $checked = New-Object 'System.Collections.Generic.List[string]'
  foreach ($candidate in $candidates) {
    $probe = Test-CommandProbe $candidate.Path @('--list-sdks')
    if ($probe.ExitCode -ne 0) {
      $checked.Add(($candidate.Path + ' (' + $candidate.Source + '): --list-sdks failed'))
      continue
    }
    $best = $null
    foreach ($line in $probe.Output) {
      $match = [regex]::Match(([string]$line), '^(\d+)\.(\d+)\.(\d+)')
      if (-not $match.Success) { continue }
      $version = [pscustomobject]@{
        Major = [int]$match.Groups[1].Value
        Minor = [int]$match.Groups[2].Value
        Patch = [int]$match.Groups[3].Value
        Text = $match.Groups[1].Value + '.' + $match.Groups[2].Value + '.' + $match.Groups[3].Value
      }
      if ($version.Major -lt $script:MinimumDotnetSdkMajor) { continue }
      if ($null -eq $best -or (Compare-SemVer $version $best) -gt 0) { $best = $version }
    }
    if ($null -ne $best) {
      return [pscustomobject]@{
        Path = $candidate.Path
        Root = (Split-Path -Parent $candidate.Path)
        Sdk = $best.Text
        Source = $candidate.Source
      }
    }
    $checked.Add(($candidate.Path + ' (' + $candidate.Source + '): no .NET SDK ' + [string]$script:MinimumDotnetSdkMajor + '.0 or newer'))
  }
  throw [System.IO.FileNotFoundException]::new(
    '.NET SDK ' + [string]$script:MinimumDotnetSdkMajor + '.0 or newer was not found (the Computer Use helper sets C# language version 14); searched: ' +
    ($(if ($checked.Count -eq 0) { 'no candidates' } else { $checked -join '; ' })) +
    '. Run the build with -DotnetRoot <dir> pointing at a .NET SDK 10 install, or put its dotnet.exe on PATH.')
}

function Test-CommandProbe {
  param([string]$Command, [string[]]$Arguments)
  $previousPreference = $ErrorActionPreference
  try {
    $ErrorActionPreference = 'Continue'
    $output = @(& $Command $Arguments 2>&1)
    $code = $LASTEXITCODE
    return [pscustomobject]@{ ExitCode = $code; Output = $output }
  } catch {
    return [pscustomobject]@{ ExitCode = -1; Output = @($_.Exception.Message) }
  } finally {
    $ErrorActionPreference = $previousPreference
  }
}

function Resolve-VisualStudioInstallation {
  $programFilesX86 = ${env:ProgramFiles(x86)}
  if ([string]::IsNullOrWhiteSpace($programFilesX86)) {
    throw [System.IO.FileNotFoundException]::new('ProgramFiles(x86) is not set, so Visual Studio cannot be located')
  }
  $vswhere = Join-Path $programFilesX86 'Microsoft Visual Studio\Installer\vswhere.exe'
  if (-not (Test-PathFile $vswhere)) {
    throw [System.IO.FileNotFoundException]::new('Visual Studio C++ Build Tools are missing: ' + $vswhere + ' does not exist')
  }
  $probe = Test-CommandProbe $vswhere @('-latest', '-products', '*', '-requires', 'Microsoft.VisualStudio.Component.VC.Tools.x86.x64', '-property', 'installationPath')
  if ($probe.ExitCode -ne 0) {
    throw [System.IO.FileNotFoundException]::new('vswhere failed: ' + ($probe.Output -join ' '))
  }
  $installation = ''
  foreach ($line in $probe.Output) {
    $text = ([string]$line).Trim()
    if ($text -ne '') { $installation = $text; break }
  }
  if ($installation -eq '') {
    throw [System.IO.FileNotFoundException]::new('Visual Studio C++ Build Tools (Microsoft.VisualStudio.Component.VC.Tools.x86.x64) are not installed')
  }
  return $installation
}

function Assert-EnvWindows {
  param([string]$Repository)
  $envFile = Join-Path $Repository 'apps\desktop\.env.windows'
  $template = @'
# Local unsigned directory build for Linhome. Git ignores this file.
DSH_DESKTOP_APP_ID=com.linhome.app
DSH_DESKTOP_AUTO_UPDATE_ENV=test
DSH_DESKTOP_MANDATORY_UPDATE_TEST_ORIGIN=https://example.com
DSH_DESKTOP_MANDATORY_UPDATE_CONFIG={"allowedAuthOrigins":["https://linline.net"]}
'@
  if (-not (Test-PathFile $envFile)) {
    Write-Step ('creating the Git-ignored packaging settings file ' + $envFile)
    [System.IO.File]::WriteAllText($envFile, $template + [Environment]::NewLine, $script:Utf8NoBom)
    return $envFile
  }
  $declared = $null
  foreach ($line in [System.IO.File]::ReadAllLines($envFile)) {
    $match = [regex]::Match($line, '^\s*DSH_DESKTOP_APP_ID\s*=\s*(.+?)\s*$')
    if ($match.Success) { $declared = $match.Groups[1].Value; break }
  }
  if ($null -eq $declared) {
    Write-Step ('adding DSH_DESKTOP_APP_ID to the existing packaging settings file ' + $envFile)
    $content = [System.IO.File]::ReadAllText($envFile)
    if ($content.Length -gt 0 -and -not $content.EndsWith([Environment]::NewLine)) {
      $content += [Environment]::NewLine
    }
    $content += ('DSH_DESKTOP_APP_ID=' + $script:AppId + [Environment]::NewLine)
    [System.IO.File]::WriteAllText($envFile, $content, $script:Utf8NoBom)
    return $envFile
  }
  if ($declared -ne $script:AppId) {
    throw [System.InvalidOperationException]::new(
      'the Git-ignored ' + $envFile + ' owns the application ID and declares "' + $declared +
      '", but this build expects "' + $script:AppId + '"; update that file before staging')
  }
  return $envFile
}

function Invoke-RobocopyCopy {
  param([string]$Source, [string]$Destination, [string]$Label)
  $robocopy = Get-Command -Name 'robocopy.exe' -CommandType Application -ErrorAction SilentlyContinue |
    Select-Object -First 1
  if ($null -eq $robocopy) {
    throw [System.IO.FileNotFoundException]::new('robocopy.exe is not available, so the application tree cannot be copied')
  }
  $arguments = @(
    $Source,
    $Destination,
    '/E',
    '/XJ',
    '/R:2',
    '/W:2',
    '/MT:16',
    '/NFL',
    '/NDL',
    '/NP',
    '/NJH',
    '/NJS'
  )
  $code = 1
  $previousPreference = $ErrorActionPreference
  try {
    $ErrorActionPreference = 'Continue'
    $output = @(& $robocopy.Source @arguments 2>&1)
    $code = $LASTEXITCODE
  } finally {
    $ErrorActionPreference = $previousPreference
  }
  if ($code -ge 8) {
    throw [System.IO.IOException]::new($Label + ' failed: robocopy exited ' + [string]$code)
  }
}

function Get-PeMachine {
  param([string]$Path)
  $stream = [System.IO.File]::Open($Path, [System.IO.FileMode]::Open, [System.IO.FileAccess]::Read, [System.IO.FileShare]::Read)
  try {
    $reader = New-Object System.IO.BinaryReader($stream)
    try {
      if ($reader.ReadUInt16() -ne 0x5A4D) { return 0 }
      $stream.Position = 0x3C
      $peOffset = $reader.ReadInt32()
      if ($peOffset -lt 0 -or $peOffset -gt ($stream.Length - 6)) { return 0 }
      $stream.Position = $peOffset
      if ($reader.ReadUInt32() -ne 0x4550) { return 0 }
      return [int]$reader.ReadUInt16()
    } finally {
      $reader.Dispose()
    }
  } finally {
    $stream.Dispose()
  }
}

function Get-ExecutableRecord {
  param([string]$Path, [string]$RelativePath)
  $machine = Get-PeMachine $Path
  $machineName = switch ($machine) {
    0x8664 { 'x64' }
    0xAA64 { 'arm64' }
    0x014C { 'x86' }
    default { 'unknown' }
  }
  if ($machine -ne 0x8664) {
    throw [System.IO.InvalidDataException]::new(
      $Path + ' is not an x64 PE image (machine ' + ('0x{0:X4}' -f $machine) + ', ' + $machineName + ')')
  }
  $hash = Get-FileHash -LiteralPath $Path -Algorithm SHA256
  $file = Get-Item -LiteralPath $Path
  return [pscustomobject]@{
    path = $RelativePath.Replace('\', '/')
    bytes = [long]$file.Length
    sha256 = $hash.Hash.ToLowerInvariant()
    machine = $machineName
  }
}

function Write-Utf8File {
  param([string]$Path, [string]$Content)
  [System.IO.File]::WriteAllText($Path, $Content, $script:Utf8NoBom)
}

function New-DesktopRecord {
  param(
    [pscustomobject]$Checkout,
    [pscustomobject]$Git,
    [pscustomobject]$Node,
    [pscustomobject]$Pwsh,
    [pscustomobject]$Dotnet,
    [pscustomobject]$Executable,
    [pscustomobject]$Application,
    [string]$ArtifactDirectory,
    [string]$LogPath,
    [string]$PnpmVersion,
    [string]$VisualStudio,
    [datetime]$BuildStartedUtc,
    [datetime]$BuildFinishedUtc,
    [double]$BuildSeconds,
    [bool]$Reused
  )
  $stagedAtUtc = [datetime]::UtcNow
  $buildSecondsValue = $null
  if (-not $Reused) { $buildSecondsValue = [math]::Round($BuildSeconds, 1) }
  $logValue = $null
  if (-not $Reused) { $logValue = $LogPath }
  return [pscustomobject]@{
    schemaVersion = 1
    name = 'Linhome unsigned desktop application'
    productVersion = $Checkout.Version
    appId = $script:AppId
    target = $script:TargetName
    signed = $false
    installer = $false
    automaticUpdates = $false
    builtAtUtc = $BuildFinishedUtc.ToString('o')
    stagedAtUtc = $stagedAtUtc.ToString('o')
    build = [pscustomobject]@{
      command = 'node node_modules/pnpm/bin/pnpm.cjs --filter ' + $script:BuildFilter + ' run ' + $script:BuildScript + ' -- --dir'
      script = $script:BuildScript
      mode = 'unsigned-directory'
      reused = $Reused
      startedAtUtc = $BuildStartedUtc.ToString('o')
      seconds = $buildSecondsValue
      log = $logValue
      artifactDirectory = $ArtifactDirectory
    }
    source = [pscustomobject]@{
      repo = $Checkout.Root
      commit = $Git.Commit
      branch = $Git.Branch
      dirty = [bool]$Git.Dirty
    }
    toolchain = [pscustomobject]@{
      node = $Node.Version
      nodePath = $Node.Path
      nodeSource = $Node.Source
      powershell = $Pwsh.Version
      powershellPath = $Pwsh.Path
      powershellSource = $Pwsh.Source
      dotnet = $Dotnet.Sdk
      dotnetPath = $Dotnet.Path
      dotnetSource = $Dotnet.Source
      pnpm = $PnpmVersion
      visualStudio = $VisualStudio
      engine = $Checkout.NodeEngine
    }
    application = [pscustomobject]@{
      path = 'desktop'
      files = [int]$Application.Files
      bytes = [long]$Application.Bytes
    }
    exe = $Executable
    notes = @(
      'Unsigned local test build: no Authenticode signature, no NSIS installer, and no automatic-update feed.',
      'Not qualified for distribution or update publishing.',
      'Copy or move desktop\ as a whole; Linhome.exe needs its resources and dsh runtime beside it.',
      'Start the application without a user data override; the packaged manifest names the product Linhome, so Electron derives %APPDATA%\Linhome and the single-instance lock is acquired there. Pass --user-data-dir to keep device preferences beside the kit. See docs/DESKTOP.md.',
      'The build writes only below the checkout apps\desktop\.desktop-build and this target; it does not write %USERPROFILE%\.dsh.'
    )
  }
}

# Command line and help.
if ($Help.IsPresent) {
  Write-Usage
  exit $script:ExitOk
}
if ($null -ne $RemainingArguments -and $RemainingArguments.Count -gt 0) {
  Write-Fail ('unknown argument(s): ' + ($RemainingArguments -join ' '))
  Write-Usage
  exit $script:ExitUsage
}

$stopwatch = [System.Diagnostics.Stopwatch]::StartNew()

# Resolve the checkout.
$repoDirectory = $null
if ([string]::IsNullOrWhiteSpace($SourceRepo)) {
  $repoDirectory = Split-Path -Parent (Split-Path -Parent $PSScriptRoot)
} else {
  $repoDirectory = [System.IO.Path]::GetFullPath($SourceRepo)
}
$repoDirectory = [System.IO.Path]::GetFullPath($repoDirectory)
try {
  $checkout = Assert-Checkout -Directory $repoDirectory -Label 'source checkout'
} catch {
  Write-Fail $_.Exception.Message
  exit $script:ExitPrerequisite
}
Write-Step ('source checkout: ' + $checkout.Root + ' (version ' + $checkout.Version + ')')

# Resolve and validate the target before any long-running work.
$target = [System.IO.Path]::GetFullPath($TargetDir)
$targetRoot = [System.IO.Path]::GetPathRoot($target)
$repoPrefix = $repoDirectory.TrimEnd('\') + '\'
$userProfile = $env:USERPROFILE
if ([string]::IsNullOrWhiteSpace($userProfile)) {
  $userProfile = [Environment]::GetFolderPath('UserProfile')
}
if ($target.TrimEnd('\') -eq $targetRoot.TrimEnd('\')) {
  Write-Fail ('target must not be a filesystem root: ' + $target)
  exit $script:ExitTargetConflict
}
if ($target.TrimEnd('\') -eq $repoDirectory.TrimEnd('\') -or $target.StartsWith($repoPrefix, [System.StringComparison]::OrdinalIgnoreCase)) {
  Write-Fail ('target must not be the source checkout or inside it: ' + $target)
  exit $script:ExitTargetConflict
}
if (-not [string]::IsNullOrWhiteSpace($userProfile)) {
  $dshHome = [System.IO.Path]::GetFullPath((Join-Path $userProfile '.dsh'))
  $dshPrefix = $dshHome.TrimEnd('\') + '\'
  if ($target.TrimEnd('\') -eq $dshHome.TrimEnd('\') -or $target.StartsWith($dshPrefix, [System.StringComparison]::OrdinalIgnoreCase)) {
    Write-Fail ('target must not overlap the live DeepSeek Harness home: ' + $dshHome)
    exit $script:ExitTargetConflict
  }
}
$desktopDirectory = Join-Path $target 'desktop'
if (Test-Path -LiteralPath $desktopDirectory -PathType Leaf) {
  Write-Fail ('desktop path is a file, not a directory: ' + $desktopDirectory)
  exit $script:ExitTargetConflict
}

# Host and toolchain prerequisites.
if ($env:PROCESSOR_ARCHITECTURE -ne 'AMD64') {
  Write-Fail ('the win-x64 build requires an x64 Windows host, found PROCESSOR_ARCHITECTURE=' + [string]$env:PROCESSOR_ARCHITECTURE)
  exit $script:ExitPrerequisite
}

$envFile = $null
try {
  $envFile = Assert-EnvWindows -Repository $checkout.Root
} catch {
  Write-Fail $_.Exception.Message
  exit $script:ExitPrerequisite
}
Write-Step ('packaging settings: ' + $envFile + ' (application ID ' + $script:AppId + ')')

try {
  $pwsh = Resolve-Pwsh -RequestedRoot $PwshRoot
} catch {
  Write-Fail $_.Exception.Message
  exit $script:ExitPrerequisite
}
Write-Step ('PowerShell 7: ' + $pwsh.Version + ' at ' + $pwsh.Path + ' (' + $pwsh.Source + ')')

try {
  $node = Resolve-NodePath -Requested $NodeExe -EngineRange $checkout.NodeEngine
} catch {
  Write-Fail $_.Exception.Message
  exit $script:ExitPrerequisite
}
Write-Step ('Node.js: ' + $node.Version + ' at ' + $node.Path + ' (' + $node.Source + ')')

$pnpmEntry = Join-Path $checkout.Root 'node_modules\pnpm\bin\pnpm.cjs'
if (-not (Test-PathFile $pnpmEntry)) {
  Write-Fail ('the checkout has no pnpm JavaScript entry: ' + $pnpmEntry + '; run pnpm install --frozen-lockfile in the checkout')
  exit $script:ExitPrerequisite
}
$pnpmProbe = Test-CommandProbe $node.Path @($pnpmEntry, '--version')
if ($pnpmProbe.ExitCode -ne 0) {
  Write-Fail ('pnpm JavaScript entry failed to start: ' + ($pnpmProbe.Output -join ' '))
  exit $script:ExitPrerequisite
}
$pnpmVersion = ''
foreach ($line in $pnpmProbe.Output) {
  $text = ([string]$line).Trim()
  if ($text -ne '') { $pnpmVersion = $text; break }
}

$tar = Get-Command -Name 'tar.exe' -CommandType Application -ErrorAction SilentlyContinue |
  Select-Object -First 1
if ($null -eq $tar) {
  Write-Fail 'tar.exe was not found on PATH; Windows packaging archives the runtime with it'
  exit $script:ExitPrerequisite
}
$tarProbe = Test-CommandProbe $tar.Source @('--version')
if ($tarProbe.ExitCode -ne 0) {
  Write-Fail ('tar is not usable: ' + ($tarProbe.Output -join ' '))
  exit $script:ExitPrerequisite
}

$visualStudio = $null
try {
  $visualStudio = Resolve-VisualStudioInstallation
} catch {
  Write-Fail $_.Exception.Message
  exit $script:ExitPrerequisite
}
Write-Step ('Visual Studio: ' + $visualStudio)

try {
  $dotnet = Resolve-Dotnet -RequestedRoot $DotnetRoot
} catch {
  Write-Fail $_.Exception.Message
  exit $script:ExitPrerequisite
}
Write-Step ('dotnet SDK: ' + $dotnet.Sdk + ' at ' + $dotnet.Path + ' (' + $dotnet.Source + ')')

# Build environment: the portable pwsh, the selected Node.js, and the .NET SDK
# lead PATH so the packaging probes and every nested pnpm/node/dotnet invocation
# use them.
$pwshDirectory = Split-Path -Parent $pwsh.Path
$nodeDirectory = Split-Path -Parent $node.Path
$dotnetDirectory = Split-Path -Parent $dotnet.Path
$originalPath = $env:PATH
$env:PATH = $pwshDirectory + ';' + $nodeDirectory + ';' + $dotnetDirectory + ';' + $originalPath
$env:DSH_DESKTOP_APP_ID = $script:AppId
if (-not [string]::IsNullOrWhiteSpace($env:DSH_PACKAGING_PRESET)) {
  Write-Step ('ignoring ambient DSH_PACKAGING_PRESET=' + $env:DSH_PACKAGING_PRESET + '; the dotenv file owns this unsigned build')
  Remove-Item Env:DSH_PACKAGING_PRESET -ErrorAction SilentlyContinue
}
if (-not [string]::IsNullOrWhiteSpace($env:DSH_PACKAGING_CONFIG_DIR)) {
  Write-Step 'ignoring ambient DSH_PACKAGING_CONFIG_DIR; the dotenv file owns this unsigned build'
  Remove-Item Env:DSH_PACKAGING_CONFIG_DIR -ErrorAction SilentlyContinue
}

$artifactDirectory = Join-Path $checkout.Root $script:ArtifactRelativePath
$logsDirectory = Join-Path $checkout.Root 'apps\desktop\.desktop-build\logs'
New-Item -ItemType Directory -Path $logsDirectory -Force | Out-Null
$timestamp = [datetime]::UtcNow.ToString('yyyyMMddTHHmmssZ')
$logPath = Join-Path $logsDirectory ('pack-desktop-' + $timestamp + '.log')
$script:BuildLog = $logPath

$buildStartedUtc = [datetime]::UtcNow
$buildFinishedUtc = $buildStartedUtc
$buildSeconds = 0.0
$reused = $false

if (-not $SkipBuild.IsPresent) {
  Write-Step ('running the unsigned directory build; log: ' + $logPath)
  Write-Step ('command: node "' + $pnpmEntry + '" --filter ' + $script:BuildFilter + ' run ' + $script:BuildScript + ' -- --dir')
  $writer = New-Object System.IO.StreamWriter($logPath, $false, $script:Utf8NoBom)
  $writer.AutoFlush = $true
  $buildStopwatch = [System.Diagnostics.Stopwatch]::StartNew()
  $previousPreference = $ErrorActionPreference
  $buildExit = 1
  $nodePath = $node.Path
  try {
    # Native stderr is redirected as text records here; 'Stop' would turn the
    # first warning line into a terminating error, so keep 'Continue' for the run.
    $ErrorActionPreference = 'Continue'
    & $nodePath $pnpmEntry '--filter' $script:BuildFilter 'run' $script:BuildScript '--' '--dir' 2>&1 |
      ForEach-Object {
        if ($_ -is [System.Management.Automation.ErrorRecord]) { $line = $_.Exception.Message }
        else { $line = [string]$_ }
        $writer.WriteLine($line)
        Write-Host $line
      }
    $buildExit = $LASTEXITCODE
  } catch {
    $buildExit = 1
    $writer.WriteLine($_.Exception.Message)
    Write-Fail $_.Exception.Message
  } finally {
    $buildStopwatch.Stop()
    $writer.Dispose()
    $ErrorActionPreference = $previousPreference
  }
  $buildSeconds = $buildStopwatch.Elapsed.TotalSeconds
  $buildFinishedUtc = [datetime]::UtcNow
  if ($buildExit -ne 0) {
    Write-Fail ('the unsigned directory build failed with exit code ' + [string]$buildExit + '; last log lines:')
    $tail = @(Get-Content -LiteralPath $logPath -Tail 40 -ErrorAction SilentlyContinue)
    foreach ($line in $tail) { [Console]::Error.WriteLine('  ' + $line) }
    Write-Fail ('full log: ' + $logPath)
    Write-Fail ('packaging run evidence is under ' + (Join-Path $checkout.Root 'apps\desktop\.desktop-build\packaging-runs') + ' (events.jsonl per run)')
    exit $script:ExitFailure
  }
  Write-Step ('build finished in ' + (Format-Elapsed $buildStopwatch))
} else {
  Write-Step 'skipping the build; staging the existing unsigned build output'
  $reused = $true
  if (Test-Path -LiteralPath $artifactDirectory -PathType Container) {
    $artifactStamp = (Get-Item -LiteralPath $artifactDirectory).LastWriteTimeUtc
    $buildStartedUtc = $artifactStamp
    $buildFinishedUtc = $artifactStamp
  }
}

# Verify the artifact before copying it.
$artifactExe = Join-Path $artifactDirectory 'Linhome.exe'
if (-not (Test-PathFile $artifactExe)) {
  Write-Fail ('the build produced no Linhome.exe at ' + $artifactExe + '; the build log is ' + $logPath)
  exit $script:ExitFailure
}
try {
  $executable = Get-ExecutableRecord -Path $artifactExe -RelativePath 'desktop\Linhome.exe'
} catch {
  Write-Fail $_.Exception.Message
  exit $script:ExitFailure
}
$artifactStats = Get-TreeStats -Path $artifactDirectory
Write-Step ('artifact: ' + $artifactDirectory + ' (' + [math]::Round($artifactStats.Bytes / 1MB, 1) + ' MB in ' + $artifactStats.Files + ' files)')
Write-Step ('Linhome.exe: ' + $executable.machine + ', ' + [math]::Round($executable.bytes / 1MB, 1) + ' MB, sha256 ' + $executable.sha256)

# Target preparation and free-space check.
if (-not (Test-Path -LiteralPath $target -PathType Container)) {
  Write-Step ('creating target: ' + $target)
  New-Item -ItemType Directory -Path $target -Force | Out-Null
}
try {
  $targetDrive = New-Object System.IO.DriveInfo([System.IO.Path]::GetPathRoot($target))
  $requiredBytes = [long]($artifactStats.Bytes * 1.1)
  if ($targetDrive.AvailableFreeSpace -lt $requiredBytes) {
    Write-Fail ('not enough free space on ' + $targetDrive.Name + ': need about ' + [math]::Round($requiredBytes / 1GB, 2) + ' GB, available ' + [math]::Round($targetDrive.AvailableFreeSpace / 1GB, 2) + ' GB')
    exit $script:ExitFailure
  }
} catch [System.ArgumentException] {
  # A UNC or unusual target is left to the copy step's own error reporting.
}

if (Test-Path -LiteralPath $desktopDirectory) {
  Write-Step ('replacing existing staged application: ' + $desktopDirectory)
  Remove-Item -LiteralPath $desktopDirectory -Recurse -Force
}

try {
  Write-Step ('staging the application into ' + $desktopDirectory)
  Invoke-RobocopyCopy -Source $artifactDirectory -Destination $desktopDirectory -Label 'application copy'
  $stagedExe = Join-Path $desktopDirectory 'Linhome.exe'
  if (-not (Test-PathFile $stagedExe)) {
    throw [System.IO.FileNotFoundException]::new('the staged tree is missing Linhome.exe: ' + $stagedExe)
  }
  $stagedExecutable = Get-ExecutableRecord -Path $stagedExe -RelativePath 'desktop\Linhome.exe'
  if ($stagedExecutable.sha256 -ne $executable.sha256) {
    throw [System.IO.InvalidDataException]::new('the staged Linhome.exe differs from the build output')
  }
  $applicationStats = Get-TreeStats -Path $desktopDirectory
} catch {
  Write-Fail $_.Exception.Message
  exit $script:ExitFailure
}

# Record the run.
$git = Get-GitInfo -Repository $checkout.Root
$record = New-DesktopRecord -Checkout $checkout -Git $git -Node $node -Pwsh $pwsh -Dotnet $dotnet `
  -Executable $stagedExecutable -Application $applicationStats -ArtifactDirectory $artifactDirectory `
  -LogPath $logPath -PnpmVersion $pnpmVersion -VisualStudio $visualStudio `
  -BuildStartedUtc $buildStartedUtc -BuildFinishedUtc $buildFinishedUtc `
  -BuildSeconds $buildSeconds -Reused $reused
$desktopJsonPath = Join-Path $target 'desktop.json'
Write-Utf8File -Path $desktopJsonPath -Content (($record | ConvertTo-Json -Depth 8) + [Environment]::NewLine)
$script:Staged = $true

Write-Host ''
Write-Step 'unsigned desktop application staged'
Write-Host ('  target:        ' + $target)
Write-Host ('  application:   ' + $desktopDirectory)
Write-Host ('  product:       ' + $checkout.Version + ' (' + $script:TargetName + ', unsigned)')
Write-Host ('  executable:    ' + (Join-Path $desktopDirectory 'Linhome.exe'))
Write-Host ('  size:          ' + [math]::Round($applicationStats.Bytes / 1MB, 1) + ' MB in ' + $applicationStats.Files + ' files')
Write-Host ('  record:        ' + $desktopJsonPath)
Write-Host ('  build log:     ' + $logPath)
Write-Host ('  elapsed:       ' + (Format-Elapsed $stopwatch))
Write-Host ''
Write-Step 'unsigned local test build only: no Authenticode signature, no installer, no automatic updates'
exit $script:ExitOk
