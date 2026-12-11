#requires -Version 5.1
<#
.SYNOPSIS
Assemble a self-contained Linhome kit that runs from a copied directory.

.DESCRIPTION
pack.ps1 turns a built Linhome checkout into one directory that can be copied
elsewhere and started without LINHOME_REPO_ROOT, a system Node.js install, or
pnpm. It copies the checkout into <target>\app, bundles the Node executable used
by the repository into <target>\runtime\node.exe, installs the launcher files
into <target>\tools\portable, creates empty <target>\home and <target>\notes,
and records the assembly in <target>\kit.json and <target>\README-KIT.txt.

The checkout copy is made with robocopy /E /XJ, which omits .git, snapshots,
tools\tests, logs, and this copy's own home/notes. /XJ also drops pnpm's
junction links inside node_modules, so those links cannot point at the source
checkout after the kit is moved. The kit therefore replaces app\node_modules
with the symlink-free production dependency closure that the repository's own
Python runtime packaging builds: `pnpm deploy --filter dsh-python-runtime-closure
--prod --config.node-linker=hoisted ...`. That closure contains all runtime
packages (including the shipped profile plugins and the Web frontend) as real
directories with no reparse points, so the kit survives a plain directory copy.

The deploy step needs pnpm (the repository's declared package manager) and
either a complete pnpm store or network access. No other step needs the network.

.PARAMETER TargetDir
Kit directory to assemble. Default: D:\Linhome-kit. The directory must be empty
unless -Force is passed, and it must not be the repository root, contain the
repository, or sit inside it.

.PARAMETER SourceRepo
Repository checkout to package. Default: the parent directory of this script's
tools\portable folder.

.PARAMETER IncludeHome
Copy the checkout's home\ directory into the kit instead of creating an empty
home. Without this switch the kit starts with a fresh home.

.PARAMETER SkipRepoNodeModulesCopy
Do not copy the checkout's node_modules into the checkout copy before replacing
it with the symlink-free production closure. The assembled kit is identical; the
switch only skips a large temporary copy.

.PARAMETER Force
Replace the contents of a non-empty target directory.

.PARAMETER Help
Print this help and exit.

.EXAMPLE
powershell.exe -NoProfile -ExecutionPolicy Bypass -File tools\portable\pack.ps1

.EXAMPLE
powershell.exe -NoProfile -ExecutionPolicy Bypass -File tools\portable\pack.ps1 -TargetDir E:\Linhome-kit -IncludeHome

.EXAMPLE
powershell.exe -NoProfile -ExecutionPolicy Bypass -File tools\portable\pack.ps1 -TargetDir D:\Linhome-kit -SkipRepoNodeModulesCopy -Force -Verbose
#>
[CmdletBinding()]
param(
  # Kit directory to assemble; a bare path is a positional shortcut.
  [Parameter(Position = 0)]
  [string]$TargetDir = 'D:\Linhome-kit',

  # Linhome checkout to package.
  [string]$SourceRepo,

  # Copy the checkout's home instead of starting with an empty home.
  [switch]$IncludeHome,

  # Skip copying the checkout's node_modules before replacing it.
  [switch]$SkipRepoNodeModulesCopy,

  # Replace the contents of a non-empty target.
  [switch]$Force,

  # Print this help and exit.
  [switch]$Help,

  # Any argument this script does not own is a usage error.
  [Parameter(ValueFromRemainingArguments = $true)]
  [string[]]$RemainingArguments
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'

$script:Name = 'linhome-pack'
$script:Utf8NoBom = New-Object System.Text.UTF8Encoding($false)

$script:ExitOk = 0
$script:ExitFailure = 1
$script:ExitUsage = 2
$script:ExitPrerequisite = 3
$script:ExitTargetConflict = 4

$script:Staging = $null
$script:KitWritten = $false

function Write-Usage {
  Write-Output @'
Linhome self-contained kit builder

Usage:
  pack.ps1 [-TargetDir <dir>] [-SourceRepo <checkout>] [-IncludeHome]
           [-SkipRepoNodeModulesCopy] [-Force] [-Help]

Options:
  -TargetDir <dir>          Kit directory to assemble (default D:\Linhome-kit).
  -SourceRepo <checkout>    Checkout to package (default: this repository).
  -IncludeHome              Copy the checkout's home\ instead of an empty home.
  -SkipRepoNodeModulesCopy  Skip the temporary copy of the checkout's node_modules.
  -Force                    Replace the contents of a non-empty target directory.
  -Help                     Print this help and exit.

Result:
  <target>\app\              Linhome application checkout
  <target>\runtime\node.exe  bundled Node executable
  <target>\tools\portable\   launcher.ps1, launcher.cmd, README.md
  <target>\home\             DSH_HOME for this copy
  <target>\notes\            user files for this copy
  <target>\kit.json          machine-readable assembly record
  <target>\README-KIT.txt    start instructions and layout

Exit codes:
  0  kit assembled
  1  assembly failed
  2  invalid command line
  3  missing prerequisite (checkout, build output, Node, pnpm, or deploy)
  4  target conflicts with the source repository or is not replaceable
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
  $cliManifest = Join-Path $Directory 'apps\cli\package.json'
  if (-not (Test-PathFile $rootManifest)) {
    throw [System.IO.DirectoryNotFoundException]::new($Label + ' is not a Linhome checkout: ' + $rootManifest + ' is missing')
  }
  if (-not (Test-PathFile $cliManifest)) {
    throw [System.IO.DirectoryNotFoundException]::new($Label + ' is not a Linhome checkout: ' + $cliManifest + ' is missing')
  }
  $root = Get-Content -LiteralPath $rootManifest -Raw | ConvertFrom-Json
  $cli = Get-Content -LiteralPath $cliManifest -Raw | ConvertFrom-Json
  if ($root.name -ne '@deepseek-ai/dsh-root' -or $cli.name -ne '@deepseek-ai/dsh') {
    throw [System.IO.DirectoryNotFoundException]::new($Label + ' is not a Linhome checkout: package names do not match @deepseek-ai/dsh-root and @deepseek-ai/dsh')
  }
  return [pscustomobject]@{
    Root = $Directory
    Version = [string]$root.version
    DshVersion = [string]$cli.version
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

function Resolve-NodePath {
  param([string]$Repository)
  Write-Step 'discovering the Node.js executable'
  if (-not [string]::IsNullOrWhiteSpace($env:LINHOME_NODE)) {
    $override = [System.IO.Path]::GetFullPath($env:LINHOME_NODE)
    if (-not (Test-PathFile $override)) {
      throw [System.IO.FileNotFoundException]::new('LINHOME_NODE does not name an existing node.exe: ' + $override)
    }
    return [pscustomobject]@{ Path = $override; Source = 'LINHOME_NODE' }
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
  if ($null -ne $onPath) {
    return [pscustomobject]@{ Path = $onPath.Source; Source = 'PATH' }
  }
  $shim = Get-Command -Name 'node' -CommandType Application -ErrorAction SilentlyContinue |
    Select-Object -First 1
  if ($null -ne $shim -and $shim.Source -match '\.exe$') {
    return [pscustomobject]@{ Path = $shim.Source; Source = 'PATH' }
  }
  throw [System.IO.FileNotFoundException]::new(
    'node.exe not found; set LINHOME_NODE, add a node.exe below %USERPROFILE%\.dsh\dsh-runtimes, or put Node.js on PATH')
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

function Test-VersionAtLeast {
  param([pscustomobject]$Version, [int]$Major, [int]$Minor, [int]$Patch)
  if ($Version.Major -ne $Major) { return ($Version.Major -gt $Major) }
  if ($Version.Minor -ne $Minor) { return ($Version.Minor -gt $Minor) }
  return ($Version.Patch -ge $Patch)
}

function Test-NodeEngine {
  param([string]$VersionText, [string]$EngineRange)
  $version = ConvertTo-SemVer $VersionText
  if ($null -eq $version) { return $false }
  if ([string]::IsNullOrWhiteSpace($EngineRange)) { return $true }
  foreach ($alternative in ($EngineRange -split '\|\|')) {
    $clause = $alternative.Trim()
    if ($clause.Length -eq 0) { continue }
    if ($clause -match '^\^(\d+)\.(\d+)\.(\d+)$') {
      $major = [int]$Matches[1]
      $minor = [int]$Matches[2]
      $patch = [int]$Matches[3]
      if ($version.Major -eq $major -and (Test-VersionAtLeast -Version $version -Major $major -Minor $minor -Patch $patch)) {
        return $true
      }
      continue
    }
    if ($clause -match '^>=\s*(\d+)\.(\d+)\.(\d+)$') {
      if (Test-VersionAtLeast -Version $version -Major ([int]$Matches[1]) -Minor ([int]$Matches[2]) -Patch ([int]$Matches[3])) {
        return $true
      }
      continue
    }
    # An unrecognized range is treated as advisory only.
    return $true
  }
  return $false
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
            # A reparse point is metadata, not payload; count it as one entry
            # and never descend into it.
            if (($attributes -band [System.IO.FileAttributes]::Directory) -ne 0) {
              $directories++
            } else {
              $files++
              try { $bytes += (New-Object System.IO.FileInfo($entry)).Length } catch { }
            }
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
      # An unreadable directory contributes nothing to the estimate.
    } catch [System.UnauthorizedAccessException] {
      # An unreadable directory contributes nothing to the estimate.
    }
  }
  return [pscustomobject]@{ Bytes = $bytes; Files = $files; Directories = $directories }
}

function Get-ReparsePointPaths {
  param([string]$Path, [int]$Limit = 0)
  $found = New-Object 'System.Collections.Generic.List[string]'
  if (-not (Test-Path -LiteralPath $Path -PathType Container)) { return $found.ToArray() }
  $stack = New-Object 'System.Collections.Generic.Stack[string]'
  $stack.Push($Path)
  while ($stack.Count -gt 0) {
    $current = $stack.Pop()
    try {
      foreach ($entry in [System.IO.Directory]::EnumerateFileSystemEntries($current)) {
        try {
          $attributes = [System.IO.File]::GetAttributes($entry)
          if (($attributes -band [System.IO.FileAttributes]::ReparsePoint) -ne 0) {
            $found.Add($entry)
            if ($Limit -gt 0 -and $found.Count -ge $Limit) { return $found.ToArray() }
          } elseif (($attributes -band [System.IO.FileAttributes]::Directory) -ne 0) {
            $stack.Push($entry)
          }
        } catch [System.IO.IOException] {
          # A file removed during the scan cannot be a reparse point.
        }
      }
    } catch [System.IO.IOException] {
      # An unreadable directory hides no usable link information.
    } catch [System.UnauthorizedAccessException] {
      # An unreadable directory hides no usable link information.
    }
  }
  return $found.ToArray()
}

function Invoke-RobocopyCopy {
  param([string]$Source, [string]$Destination, [string[]]$ExcludeDirectories, [string[]]$ExcludeFiles, [string]$Label)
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
  if ($null -ne $ExcludeDirectories -and $ExcludeDirectories.Count -gt 0) {
    $arguments += '/XD'
    $arguments += $ExcludeDirectories
  }
  if ($null -ne $ExcludeFiles -and $ExcludeFiles.Count -gt 0) {
    $arguments += '/XF'
    $arguments += $ExcludeFiles
  }
  $stopwatch = [System.Diagnostics.Stopwatch]::StartNew()
  $previousPreference = $ErrorActionPreference
  try {
    $ErrorActionPreference = 'Continue'
    $output = @(& robocopy.exe @arguments 2>&1)
    $exitCode = $LASTEXITCODE
  } finally {
    $ErrorActionPreference = $previousPreference
  }
  if ($exitCode -ge 8) {
    $tail = @($output | Select-Object -Last 20 | ForEach-Object { [string]$_ }) -join [Environment]::NewLine
    throw [System.InvalidOperationException]::new($Label + ' failed with robocopy exit code ' + $exitCode + ':' + [Environment]::NewLine + $tail)
  }
  Write-Verbose ($Label + ' completed with robocopy exit code ' + $exitCode + ' in ' + (Format-Elapsed $stopwatch))
}

function Resolve-PnpmCommand {
  $candidates = @()
  $onPath = Get-Command -Name 'pnpm.cmd' -CommandType Application -ErrorAction SilentlyContinue |
    Select-Object -First 1
  if ($null -ne $onPath) { $candidates += $onPath.Source }
  $shim = Get-Command -Name 'pnpm' -CommandType Application -ErrorAction SilentlyContinue |
    Select-Object -First 1
  if ($null -ne $shim) { $candidates += $shim.Source }
  foreach ($candidate in $candidates) {
    if (Test-PathFile $candidate) { return $candidate }
  }
  throw [System.IO.FileNotFoundException]::new(
    'pnpm not found; install the package manager declared by package.json (pnpm@11.28.5) or make pnpm available on PATH')
}

function Invoke-ProductionDeploy {
  param([string]$Repository, [string]$Staging, [string]$PnpmCommand, [string]$PnpmFile)
  Write-Step 'building the symlink-free production dependency closure with pnpm deploy'
  $arguments = @(
    '--filter',
    'dsh-python-runtime-closure',
    'deploy',
    '--prod',
    '--config.allow-unused-patches=true',
    '--config.node-linker=hoisted',
    ('--config.pnpmfile=' + $PnpmFile),
    '--config.link-workspace-packages=true',
    '--config.hoist-workspace-packages=false',
    $Staging
  )
  Write-Verbose ('command: ' + $PnpmCommand + ' ' + ($arguments -join ' '))
  $stopwatch = [System.Diagnostics.Stopwatch]::StartNew()
  $previousPreference = $ErrorActionPreference
  try {
    $ErrorActionPreference = 'Continue'
    $output = @(& $PnpmCommand @arguments 2>&1)
    $exitCode = $LASTEXITCODE
  } finally {
    $ErrorActionPreference = $previousPreference
  }
  if ($exitCode -ne 0) {
    $tail = @($output | Select-Object -Last 30 | ForEach-Object { [string]$_ }) -join [Environment]::NewLine
    throw [System.InvalidOperationException]::new(
      'pnpm deploy failed with exit code ' + $exitCode + '. The deploy step needs pnpm and network access (or a complete pnpm store). Output:' + [Environment]::NewLine + $tail)
  }
  $nodeModules = Join-Path $Staging 'node_modules'
  if (-not (Test-Path -LiteralPath $nodeModules -PathType Container)) {
    throw [System.IO.DirectoryNotFoundException]::new('pnpm deploy produced no node_modules directory at ' + $nodeModules)
  }
  $entry = Join-Path $nodeModules '@deepseek-ai\dsh\lib\bin.js'
  if (-not (Test-PathFile $entry)) {
    throw [System.IO.FileNotFoundException]::new('deployed closure is missing the dsh CLI entry: ' + $entry)
  }
  Write-Step ('production closure deployed in ' + (Format-Elapsed $stopwatch))
}

function Assert-SymlinkFree {
  param([string]$Path, [string]$Label)
  $links = @(Get-ReparsePointPaths -Path $Path -Limit 5)
  if ($links.Count -gt 0) {
    throw [System.InvalidOperationException]::new(
      $Label + ' contains reparse points that a copied kit cannot resolve (for example ' + $links[0] + '); the deployed closure must be symlink-free')
  }
}

function Copy-RuntimeNode {
  param([string]$NodePath, [string]$RuntimeDirectory)
  Write-Step ('bundling Node from ' + $NodePath)
  $destination = Join-Path $RuntimeDirectory 'node.exe'
  Copy-Item -LiteralPath $NodePath -Destination $destination -Force
  $version = Get-NodeVersionText -NodePath $destination
  if ($null -ne $version) { return $version }
  # Some Node installations keep peer DLLs beside node.exe. Copy them only when
  # the standalone executable fails, then retest once.
  $sourceDirectory = Split-Path -Parent $NodePath
  $dlls = @(Get-ChildItem -LiteralPath $sourceDirectory -Filter '*.dll' -File -ErrorAction SilentlyContinue)
  if ($dlls.Count -gt 0) {
    Write-Step ('node.exe failed to start alone; copying ' + $dlls.Count + ' adjacent DLL(s) into runtime\')
    foreach ($dll in $dlls) {
      Copy-Item -LiteralPath $dll.FullName -Destination (Join-Path $RuntimeDirectory $dll.Name) -Force
    }
    $version = Get-NodeVersionText -NodePath $destination
    if ($null -ne $version) { return $version }
  }
  throw [System.InvalidOperationException]::new(
    'the bundled node.exe at ' + $destination + ' cannot run standalone; the source Node installation is not relocatable')
}

function Write-Utf8File {
  param([string]$Path, [string]$Content)
  [System.IO.File]::WriteAllText($Path, $Content, $script:Utf8NoBom)
}

function Write-ReadmeKit {
  param([string]$Path, [pscustomobject]$Metadata)
  $lines = @(
    'Linhome self-contained kit',
    '==========================',
    '',
    ('Assembled: ' + $Metadata.assembledAtUtc),
    ('Linhome version: ' + $Metadata.productVersion),
    ('Source commit: ' + $Metadata.source.commit + ' (' + $Metadata.source.branch + ')'),
    ('Bundled Node: ' + $Metadata.node.version + ' (runtime\node.exe)'),
    '',
    'Start the web UI:',
    '',
    '  tools\portable\launcher.cmd -Port 0 -NoOpen',
    '',
    'The launcher prints the token URL and also writes it to launcher.log. Open',
    'that URL in a browser. Omit -NoOpen to open the default browser, and pass',
    '-Port <port> to pin the loopback port. Every path resolves from this folder,',
    'so the whole directory can be copied or renamed.',
    '',
    'Layout:',
    '',
    '  app\              Linhome application checkout',
    '  runtime\node.exe  bundled Node executable (no system Node needed)',
    '  tools\portable\   launcher.ps1, launcher.cmd, README.md',
    '  home\             DSH_HOME for this copy; profiles and sessions live here',
    '  notes\            notes and user files for this copy',
    '  kit.json          machine-readable assembly record',
    '  README-KIT.txt    this file',
    '',
    'Startup needs Windows PowerShell 5.1 or later. No LINHOME_REPO_ROOT or',
    'LINHOME_NODE variable is required for this layout.',
    '',
    'Not portable yet: the Electron desktop application, the DeepSeek API key or',
    'other credentials (home\.credentials.yaml or environment), model weights,',
    'and user-global agent instructions and skills below DSH_AGENTS_HOME',
    '(default %USERPROFILE%\.agents). Network access is required for model calls.',
    '',
    'Verify the kit from the Linhome repository:',
    '',
    '  powershell.exe -NoProfile -ExecutionPolicy Bypass -File tools\tests\Test-LinhomeKit.ps1',
    ''
  )
  Write-Utf8File -Path $Path -Content (($lines -join [Environment]::NewLine) + [Environment]::NewLine)
}

# --- main ------------------------------------------------------------------

if ($Help.IsPresent) {
  Write-Usage
  exit $script:ExitOk
}

if ($null -ne $RemainingArguments -and $RemainingArguments.Count -gt 0) {
  Write-Fail ('unexpected argument(s): ' + ($RemainingArguments -join ' '))
  Write-Usage
  exit $script:ExitUsage
}

if ([string]::IsNullOrWhiteSpace($TargetDir)) {
  Write-Fail '-TargetDir must name a directory'
  exit $script:ExitUsage
}

$stopwatch = [System.Diagnostics.Stopwatch]::StartNew()

try {
  $repoRoot = if (-not [string]::IsNullOrWhiteSpace($SourceRepo)) {
    [System.IO.Path]::GetFullPath($SourceRepo)
  } else {
    [System.IO.Path]::GetFullPath((Split-Path -Parent (Split-Path -Parent $PSScriptRoot)))
  }
  $checkout = Assert-Checkout -Directory $repoRoot -Label 'source repository'
  $target = [System.IO.Path]::GetFullPath($TargetDir)
} catch [System.IO.DirectoryNotFoundException] {
  Write-Fail $_.Exception.Message
  exit $script:ExitPrerequisite
} catch {
  Write-Fail $_.Exception.Message
  exit $script:ExitFailure
}

$sourceRoot = $checkout.Root.TrimEnd('\')
$targetRoot = $target.TrimEnd('\')
if ($targetRoot -ieq $sourceRoot -or $targetRoot.StartsWith($sourceRoot + '\', [System.StringComparison]::OrdinalIgnoreCase)) {
  Write-Fail ('-TargetDir must be outside the source repository: ' + $targetRoot)
  exit $script:ExitTargetConflict
}
if ($sourceRoot.StartsWith($targetRoot + '\', [System.StringComparison]::OrdinalIgnoreCase)) {
  Write-Fail ('-TargetDir must not contain the source repository: ' + $targetRoot)
  exit $script:ExitTargetConflict
}
$targetParent = Split-Path -Parent $targetRoot
if ([string]::IsNullOrWhiteSpace($targetParent)) {
  Write-Fail ('-TargetDir must not be a drive root: ' + $targetRoot)
  exit $script:ExitTargetConflict
}

$sourceEntry = Join-Path $repoRoot 'apps\cli\lib\bin.js'
if (-not (Test-PathFile $sourceEntry)) {
  Write-Fail ('the checkout has no built CLI entry: ' + $sourceEntry + '; run pnpm install and pnpm run build:artifacts first')
  exit $script:ExitPrerequisite
}
$pnpmFile = Join-Path $repoRoot 'scripts\python-runtime-deploy.pnpmfile.mjs'
if (-not (Test-PathFile $pnpmFile)) {
  Write-Fail ('the checkout has no production deploy hook: ' + $pnpmFile)
  exit $script:ExitPrerequisite
}

try {
  $pnpmCommand = Resolve-PnpmCommand
} catch [System.IO.FileNotFoundException] {
  Write-Fail $_.Exception.Message
  exit $script:ExitPrerequisite
}

try {
  $node = Resolve-NodePath -Repository $repoRoot
} catch [System.IO.FileNotFoundException] {
  Write-Fail $_.Exception.Message
  exit $script:ExitPrerequisite
}
$nodeVersion = Get-NodeVersionText -NodePath $node.Path
if ($null -eq $nodeVersion) {
  $nodeVersion = Get-NodeVersionText -NodePath $node.Path
}
if ($null -eq $nodeVersion) {
  Write-Fail ('node.exe at ' + $node.Path + ' could not run --version')
  exit $script:ExitPrerequisite
}
if (-not (Test-NodeEngine -VersionText $nodeVersion -EngineRange $checkout.NodeEngine)) {
  Write-Step ('WARNING: Node ' + $nodeVersion + ' does not satisfy the repository engine range "' + $checkout.NodeEngine + '"; the kit may not start')
}

# Target preparation.
if (Test-Path -LiteralPath $target -PathType Leaf) {
  Write-Fail ('target path is a file, not a directory: ' + $target)
  exit $script:ExitTargetConflict
}
if (-not (Test-Path -LiteralPath $target -PathType Container)) {
  New-Item -ItemType Directory -Path $target -Force | Out-Null
} else {
  $existing = @(Get-ChildItem -LiteralPath $target -Force)
  if ($existing.Count -gt 0) {
    if (-not $Force.IsPresent) {
      Write-Fail ('target is not empty: ' + $target + '; pass -Force to replace it')
      exit $script:ExitTargetConflict
    }
    Write-Step ('clearing existing target contents: ' + $target)
    foreach ($entry in $existing) {
      Remove-Item -LiteralPath $entry.FullName -Recurse -Force
    }
  }
}

# Free-space estimate: the checkout copy (minus .git) plus runtime, closure, and
# headroom. Failing early is cheaper than a half-copied kit.
$sourceStats = Get-TreeStats -Path $repoRoot
$gitStats = Get-TreeStats -Path (Join-Path $repoRoot '.git')
$nodeModulesStats = Get-TreeStats -Path (Join-Path $repoRoot 'node_modules')
$copyBytes = $sourceStats.Bytes - $gitStats.Bytes
if ($SkipRepoNodeModulesCopy.IsPresent) {
  $copyBytes -= $nodeModulesStats.Bytes
}
$estimateBytes = $copyBytes + (2L * 1024 * 1024 * 1024)
try {
  $targetDrive = New-Object System.IO.DriveInfo([System.IO.Path]::GetPathRoot($target))
  if ($targetDrive.AvailableFreeSpace -lt $estimateBytes) {
    Write-Fail ('not enough free space on ' + $targetDrive.Name + ': need about ' + [math]::Round($estimateBytes / 1GB, 2) + ' GB, available ' + [math]::Round($targetDrive.AvailableFreeSpace / 1GB, 2) + ' GB')
    exit $script:ExitFailure
  }
} catch [System.ArgumentException] {
  # A UNC or unusual target is left to the copy step's own error reporting.
}

$git = Get-GitInfo -Repository $repoRoot
$nodeSizeBytes = ([System.IO.FileInfo]$node.Path).Length

$staging = Join-Path $target '.linhome-deploy'
$script:Staging = $staging
$appDirectory = Join-Path $target 'app'
$runtimeDirectory = Join-Path $target 'runtime'
$portableTools = Join-Path $target 'tools\portable'
$homeDirectory = Join-Path $target 'home'
$notesDirectory = Join-Path $target 'notes'
$applicationBytes = 0
$applicationFiles = 0
$closureBytes = 0
$closureFiles = 0

try {
  Write-Step ('assembling kit in ' + $target)
  Write-Step ('source repository: ' + $repoRoot + ' at ' + $git.Commit)

  New-Item -ItemType Directory -Path $runtimeDirectory -Force | Out-Null
  New-Item -ItemType Directory -Path $portableTools -Force | Out-Null
  New-Item -ItemType Directory -Path $homeDirectory -Force | Out-Null
  New-Item -ItemType Directory -Path $notesDirectory -Force | Out-Null

  # 1. Symlink-free production dependency closure (must happen before the copy:
  #    a failure here leaves no multi-gigabyte app tree behind).
  if (Test-Path -LiteralPath $staging) {
    Remove-Item -LiteralPath $staging -Recurse -Force
  }
  New-Item -ItemType Directory -Path $staging -Force | Out-Null
  Invoke-ProductionDeploy -Repository $repoRoot -Staging $staging -PnpmCommand $pnpmCommand -PnpmFile $pnpmFile
  $closureDirectory = Join-Path $staging 'node_modules'
  Assert-SymlinkFree -Path $closureDirectory -Label 'deployed dependency closure'
  $closureStats = Get-TreeStats -Path $closureDirectory
  $closureBytes = $closureStats.Bytes
  $closureFiles = $closureStats.Files

  # 2. Checkout copy. node_modules is temporary: pnpm junction links cannot be
  #    copied with /XJ, so it is replaced by the closure from step 1.
  Write-Step 'copying the repository checkout into app\'
  $excludeDirectories = @(
    '.git',
    (Join-Path $repoRoot 'snapshots'),
    (Join-Path $repoRoot 'tools\tests'),
    (Join-Path $repoRoot 'home'),
    (Join-Path $repoRoot 'notes')
  )
  if ($SkipRepoNodeModulesCopy.IsPresent) {
    $excludeDirectories += (Join-Path $repoRoot 'node_modules')
  }
  Invoke-RobocopyCopy -Source $repoRoot -Destination $appDirectory -ExcludeDirectories $excludeDirectories -ExcludeFiles @('*.log') -Label 'checkout copy'
  $appEntry = Join-Path $appDirectory 'apps\cli\lib\bin.js'
  if (-not (Test-PathFile $appEntry)) {
    throw [System.IO.FileNotFoundException]::new('the checkout copy is missing the CLI entry: ' + $appEntry)
  }

  # 3. Replace the incomplete junction-based node_modules with the closure.
  $appNodeModules = Join-Path $appDirectory 'node_modules'
  if (Test-Path -LiteralPath $appNodeModules) {
    Write-Step 'replacing the copied node_modules with the symlink-free closure'
    Remove-Item -LiteralPath $appNodeModules -Recurse -Force
  }
  Move-Item -LiteralPath $closureDirectory -Destination $appNodeModules
  Remove-Item -LiteralPath $staging -Recurse -Force
  $script:Staging = $null
  Assert-SymlinkFree -Path $appNodeModules -Label 'kit app\node_modules'

  # 4. Runtime Node.
  $bundledNodeVersion = Copy-RuntimeNode -NodePath $node.Path -RuntimeDirectory $runtimeDirectory

  # 5. Launcher files and the documentation they need.
  Write-Step 'installing launcher files in tools\portable\'
  foreach ($launcherFile in @('launcher.ps1', 'launcher.cmd', 'README.md', 'README.zh.md')) {
    $source = Join-Path $PSScriptRoot $launcherFile
    if (Test-PathFile $source) {
      Copy-Item -LiteralPath $source -Destination (Join-Path $portableTools $launcherFile) -Force
    }
  }
  if (-not (Test-PathFile (Join-Path $portableTools 'launcher.ps1'))) {
    throw [System.IO.FileNotFoundException]::new('launcher.ps1 is missing from ' + $PSScriptRoot)
  }

  # 6. Home and notes.
  if ($IncludeHome.IsPresent) {
    $sourceHome = Join-Path $repoRoot 'home'
    if (Test-Path -LiteralPath $sourceHome -PathType Container) {
      Write-Step 'copying the checkout home into home\'
      Invoke-RobocopyCopy -Source $sourceHome -Destination $homeDirectory -ExcludeDirectories @() -ExcludeFiles @() -Label 'home copy'
    } else {
      Write-Step 'WARNING: -IncludeHome was passed but the checkout has no home directory; the kit starts with an empty home'
    }
  }

  # 7. Assembly record.
  Write-Step 'writing kit.json and README-KIT.txt'
  $appStats = Get-TreeStats -Path $appDirectory
  $applicationBytes = $appStats.Bytes
  $applicationFiles = $appStats.Files
  $kitStats = Get-TreeStats -Path $target
  $assembledAtUtc = [datetime]::UtcNow.ToString('o')
  $metadata = [pscustomobject]@{
    formatVersion = 1
    name = 'Linhome self-contained kit'
    productVersion = $checkout.Version
    assembledAtUtc = $assembledAtUtc
    source = [pscustomobject]@{
      repo = $repoRoot
      commit = $git.Commit
      branch = $git.Branch
      dirty = [bool]$git.Dirty
    }
    node = [pscustomobject]@{
      version = $bundledNodeVersion
      source = $node.Source
      origin = $node.Path
      path = 'runtime\node.exe'
      engine = $checkout.NodeEngine
      supported = [bool](Test-NodeEngine -VersionText $bundledNodeVersion -EngineRange $checkout.NodeEngine)
    }
    launcher = [pscustomobject]@{
      command = 'tools\portable\launcher.cmd'
      powershell = 'tools\portable\launcher.ps1'
    }
    app = [pscustomobject]@{
      path = 'app'
      cliEntry = 'app\apps\cli\lib\bin.js'
      nodeModules = [pscustomobject]@{
        source = 'pnpm deploy --filter dsh-python-runtime-closure --prod --config.node-linker=hoisted'
        symlinkFree = $true
        files = $closureFiles
        bytes = $closureBytes
      }
      files = $appStats.Files
      bytes = $appStats.Bytes
    }
    home = [pscustomobject]@{ path = 'home'; included = [bool]$IncludeHome.IsPresent }
    notes = [pscustomobject]@{ path = 'notes' }
    sizes = [pscustomobject]@{
      kitBytes = $kitStats.Bytes
      kitFiles = $kitStats.Files
      nodeBytes = $nodeSizeBytes
      closureBytes = $closureBytes
    }
    nonPortable = @(
      'Electron desktop application (installed and packaged separately)',
      'DeepSeek API key and other credentials (home\.credentials.yaml or environment)',
      'Model weights (never part of Linhome)',
      'User-global agent instructions and skills below DSH_AGENTS_HOME (default %USERPROFILE%\.agents)'
    )
  }
  Write-Utf8File -Path (Join-Path $target 'kit.json') -Content (($metadata | ConvertTo-Json -Depth 8) + [Environment]::NewLine)
  Write-ReadmeKit -Path (Join-Path $target 'README-KIT.txt') -Metadata $metadata

  $script:KitWritten = $true
  Write-Host ''
  Write-Step 'kit assembled'
  Write-Host ('  target:        ' + $target)
  Write-Host ('  source commit: ' + $git.Commit + ' (' + $git.Branch + ')')
  Write-Host ('  node:          ' + $bundledNodeVersion + ' from ' + $node.Source)
  Write-Host ('  kit size:      ' + [math]::Round($kitStats.Bytes / 1MB, 1) + ' MB in ' + $kitStats.Files + ' files')
  Write-Host ('  app size:      ' + [math]::Round($appStats.Bytes / 1MB, 1) + ' MB')
  Write-Host ('  node_modules:  ' + [math]::Round($closureBytes / 1MB, 1) + ' MB (symlink-free production closure)')
  Write-Host ('  elapsed:       ' + (Format-Elapsed $stopwatch))
  Write-Host ('  start:         ' + (Join-Path $target 'tools\portable\launcher.cmd') + ' -Port 0 -NoOpen')
  exit $script:ExitOk
} catch {
  Write-Fail $_.Exception.Message
  if ($_.ScriptStackTrace) {
    Write-Verbose $_.ScriptStackTrace
  }
  if (-not $script:KitWritten) {
    Write-Fail ('kit assembly did not complete; inspect the target directory before retrying: ' + $target)
  }
  exit $script:ExitFailure
} finally {
  if ($null -ne $script:Staging -and (Test-Path -LiteralPath $script:Staging)) {
    try {
      Remove-Item -LiteralPath $script:Staging -Recurse -Force
    } catch [System.IO.IOException] {
      Write-Verbose ('could not remove deploy staging directory: ' + $script:Staging)
    }
  }
}
