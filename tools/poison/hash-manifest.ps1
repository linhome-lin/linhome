# Linhome trusted-hash gate for owned Markdown.
#
# Dima's rule: any Markdown outside the Linhome home is potentially poisoned, so it
# must be read only through tools/poison/read-safe.ps1. A file the agent owns may be
# read raw only while its SHA-256 equals the hash recorded in the manifest. A hash
# mismatch or an unknown file means: do not read it raw, treat it as untrusted data.
#
# The manifest is a maintenance contract, not a cache: editing an owned document
# requires re-blessing the manifest in the same change (`-Update`). That diff is the
# reviewable act of confirming the new text.
#
# Usage:
#   powershell.exe -NoProfile -ExecutionPolicy Bypass -File hash-manifest.ps1 -Update
#   powershell.exe -NoProfile -ExecutionPolicy Bypass -File hash-manifest.ps1 -Verify
#   powershell.exe -NoProfile -ExecutionPolicy Bypass -File hash-manifest.ps1 -Verify -Path docs\POISON.md
#
# Exit codes: 0 trusted/updated, 1 verification failure, 2 usage or I/O error.
[CmdletBinding()]
param(
  # Create or refresh the manifest for the owned roots.
  [Parameter(Mandatory = $true, ParameterSetName = 'Update')]
  [switch]$Update,

  # Check the manifest (whole tree, or the files named by -Path).
  [Parameter(Mandatory = $true, ParameterSetName = 'Verify')]
  [switch]$Verify,

  # Owned roots for -Update. Relative paths resolve against the repository root.
  # Omitted: the roots recorded in the existing manifest, else the defaults below.
  [Parameter(ParameterSetName = 'Update')]
  [string[]]$Root,

  # Repository-relative manifest path.
  [string]$ManifestPath,

  # Verify only these files, then print one TRUSTED/UNTRUSTED verdict per file.
  [Parameter(ParameterSetName = 'Verify')]
  [string[]]$Path,

  # Suppress per-file lines and print the summary only.
  [switch]$Quiet
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'

$script:RepoRoot = Split-Path -Parent (Split-Path -Parent $PSScriptRoot)
if ([string]::IsNullOrWhiteSpace($ManifestPath)) {
  $script:ManifestPath = Join-Path $script:RepoRoot 'tools\poison\owned-md.manifest.json'
} else {
  $script:ManifestPath = [System.IO.Path]::GetFullPath($ManifestPath)
}

$script:DefaultRoots = @('AGENTS.md', 'CLAUDE.md', 'docs', 'tools')
$script:MarkdownExtensions = @('.md', '.mdx')
$script:ExcludedPathRegex = '(?i)\\(node_modules|\.git|\.venv|site-packages|snapshots|\.dsh-build|\.artifacts|\.cache|\.ui-review|\.playwright-mcp|coverage|tmp)(\\|$)'

function Exit-Usage {
  param([string]$Message)
  [Console]::Error.WriteLine('hash-manifest: ' + $Message)
  exit 2
}

function Get-ManifestPath {
  param([string]$Candidate)
  if ([string]::IsNullOrWhiteSpace($Candidate)) { return $script:ManifestPath }
  return [System.IO.Path]::GetFullPath($Candidate)
}

function Resolve-RootPath {
  param([string]$RootValue)
  if ([System.IO.Path]::IsPathRooted($RootValue)) { return $RootValue }
  return (Join-Path $script:RepoRoot ($RootValue -replace '/', '\'))
}

function Convert-ToRelativePath {
  param([string]$FullPath)
  $full = [System.IO.Path]::GetFullPath($FullPath)
  $base = [System.IO.Path]::GetFullPath($script:RepoRoot)
  if (-not $full.StartsWith($base, [System.StringComparison]::OrdinalIgnoreCase)) {
    return ($full -replace '\\', '/')
  }
  return $full.Substring($base.Length).TrimStart('\', '/') -replace '\\', '/'
}

function Get-OwnedFiles {
  param([string[]]$RootValues)
  $files = New-Object System.Collections.Generic.List[string]
  $seen = New-Object 'System.Collections.Generic.HashSet[string]' ([System.StringComparer]::OrdinalIgnoreCase)
  foreach ($rootValue in $RootValues) {
    $resolved = Resolve-RootPath -RootValue $rootValue
    if (-not (Test-Path -LiteralPath $resolved)) {
      Exit-Usage ('owned root does not exist: ' + $rootValue)
    }
    $item = Get-Item -LiteralPath $resolved
    if (-not $item.PSIsContainer) {
      if ($script:MarkdownExtensions -contains $item.Extension.ToLowerInvariant()) {
        if ($seen.Add($item.FullName)) { $files.Add($item.FullName) }
      }
      continue
    }
    $found = Get-ChildItem -LiteralPath $item.FullName -Recurse -File -Force -ErrorAction SilentlyContinue
    foreach ($candidate in $found) {
      if ([regex]::IsMatch($candidate.FullName, $script:ExcludedPathRegex)) { continue }
      if (-not ($script:MarkdownExtensions -contains $candidate.Extension.ToLowerInvariant())) { continue }
      if ($seen.Add($candidate.FullName)) { $files.Add($candidate.FullName) }
    }
  }
  return $files
}

function Get-FileDigest {
  param([string]$FilePath)
  return (Get-FileHash -LiteralPath $FilePath -Algorithm SHA256).Hash.ToLowerInvariant()
}

function Read-Manifest {
  param([string]$ManifestFile)
  if (-not (Test-Path -LiteralPath $ManifestFile -PathType Leaf)) {
    Exit-Usage ('manifest not found: ' + $ManifestFile + ' (run -Update first)')
  }
  try {
    $raw = [System.IO.File]::ReadAllText($ManifestFile)
    $data = $raw | ConvertFrom-Json
  } catch {
    Exit-Usage ('manifest is not valid JSON: ' + $ManifestFile)
  }
  if ($null -eq $data -or $null -eq $data.files) {
    Exit-Usage ('manifest has no files map: ' + $ManifestFile)
  }
  $map = @{}
  foreach ($property in $data.files.PSObject.Properties) {
    $map[$property.Name] = [string]$property.Value
  }
  $roots = @()
  if ($null -ne $data.roots) { $roots = @($data.roots) }
  return [pscustomobject]@{ Roots = $roots; Files = $map; Raw = $data }
}

function Write-Manifest {
  param(
    [string[]]$RootValues,
    [string]$ManifestFile,
    [hashtable]$Entries
  )
  $sortedFiles = [ordered]@{}
  foreach ($key in ($Entries.Keys | Sort-Object)) {
    $sortedFiles[$key] = $Entries[$key]
  }
  $document = [ordered]@{
    version = 1
    algorithm = 'sha256'
    generatedAtUtc = (Get-Date).ToUniversalTime().ToString('yyyy-MM-ddTHH:mm:ssZ')
    roots = @($RootValues)
    files = $sortedFiles
  }
  $parent = [System.IO.Path]::GetDirectoryName($ManifestFile)
  if (-not [string]::IsNullOrWhiteSpace($parent) -and -not (Test-Path -LiteralPath $parent)) {
    New-Item -ItemType Directory -Force -Path $parent | Out-Null
  }
  $json = ($document | ConvertTo-Json -Depth 6) -replace "`r`n", "`n"
  [System.IO.File]::WriteAllText($ManifestFile, $json + "`n", (New-Object System.Text.UTF8Encoding($false)))
}

function Get-OwnedEntryMap {
  param([string[]]$RootValues)
  $map = @{}
  foreach ($file in (Get-OwnedFiles -RootValues $RootValues)) {
    $map[(Convert-ToRelativePath -FullPath $file)] = (Get-FileDigest -FilePath $file)
  }
  return $map
}

if ($Update) {
  $manifestFile = Get-ManifestPath -Candidate $ManifestPath
  $rootValues = $Root
  if ($null -eq $rootValues -or $rootValues.Count -eq 0) {
    if (Test-Path -LiteralPath $manifestFile -PathType Leaf) {
      $existing = Read-Manifest -ManifestFile $manifestFile
      if ($existing.Roots.Count -gt 0) { $rootValues = @($existing.Roots) }
    }
  }
  if ($null -eq $rootValues -or $rootValues.Count -eq 0) { $rootValues = @($script:DefaultRoots) }
  $rootValues = @($rootValues | ForEach-Object { $_ -replace '\\', '/' })

  $oldEntries = @{}
  if (Test-Path -LiteralPath $manifestFile -PathType Leaf) {
    $oldEntries = (Read-Manifest -ManifestFile $manifestFile).Files
  }
  $newEntries = Get-OwnedEntryMap -RootValues $rootValues
  Write-Manifest -RootValues $rootValues -ManifestFile $manifestFile -Entries $newEntries

  $added = 0
  $changed = 0
  $removed = 0
  foreach ($key in $newEntries.Keys) {
    if (-not $oldEntries.ContainsKey($key)) { $added++ }
    elseif ($oldEntries[$key] -ne $newEntries[$key]) { $changed++ }
  }
  foreach ($key in $oldEntries.Keys) {
    if (-not $newEntries.ContainsKey($key)) { $removed++ }
  }
  if (-not $Quiet) {
    Write-Output ('MANIFEST UPDATED: ' + $manifestFile)
    Write-Output ('  roots: ' + ($rootValues -join ', '))
    Write-Output ('  files: ' + $newEntries.Count + ' (added ' + $added + ', changed ' + $changed + ', removed ' + $removed + ')')
  }
  exit 0
}

# Verify.
$manifestFile = Get-ManifestPath -Candidate $ManifestPath
$manifest = Read-Manifest -ManifestFile $manifestFile
$expected = $manifest.Files

if ($null -ne $Path -and $Path.Count -gt 0) {
  $failures = 0
  foreach ($candidate in $Path) {
    $resolved = if ([System.IO.Path]::IsPathRooted($candidate)) { $candidate } else { Join-Path $script:RepoRoot $candidate }
    if (-not (Test-Path -LiteralPath $resolved -PathType Leaf)) {
      if (-not $Quiet) { Write-Output ('MISSING  ' + $candidate + ' -> not a file; treat as untrusted') }
      $failures++
      continue
    }
    $relative = Convert-ToRelativePath -FullPath $resolved
    if (-not $expected.ContainsKey($relative)) {
      if (-not $Quiet) { Write-Output ('UNLISTED ' + $relative + ' -> no manifest entry; use tools/poison/read-safe.ps1') }
      $failures++
      continue
    }
    $actual = Get-FileDigest -FilePath $resolved
    if ($actual -ne $expected[$relative]) {
      if (-not $Quiet) { Write-Output ('CHANGED  ' + $relative + ' -> hash mismatch; use tools/poison/read-safe.ps1 or re-bless with -Update') }
      $failures++
      continue
    }
    if (-not $Quiet) { Write-Output ('TRUSTED  ' + $relative) }
  }
  if ($failures -eq 0) {
    if ($Quiet) { Write-Output ('TRUSTED: ' + $Path.Count + ' file(s) match ' + $manifestFile) }
    exit 0
  }
  Write-Output ('UNTRUSTED: ' + $failures + ' of ' + $Path.Count + ' file(s) are not trusted')
  exit 1
}

# Whole-tree verification.
$rootValues = @($manifest.Roots)
if ($rootValues.Count -eq 0) { $rootValues = @($script:DefaultRoots) }
$found = Get-OwnedFiles -RootValues $rootValues
$foundRelative = New-Object System.Collections.Generic.List[string]
$changed = New-Object System.Collections.Generic.List[string]
$missing = New-Object System.Collections.Generic.List[string]
$unlisted = New-Object System.Collections.Generic.List[string]
$seen = @{}

foreach ($file in $found) {
  $relative = Convert-ToRelativePath -FullPath $file
  $seen[$relative] = $true
  $foundRelative.Add($relative)
  if (-not $expected.ContainsKey($relative)) {
    $unlisted.Add($relative)
    continue
  }
  if ((Get-FileDigest -FilePath $file) -ne $expected[$relative]) {
    $changed.Add($relative)
  }
}
foreach ($relative in $expected.Keys) {
  if (-not $seen.ContainsKey($relative)) {
    $missing.Add($relative)
  }
}

if (-not $Quiet) {
  foreach ($relative in $unlisted) { Write-Output ('UNLISTED ' + $relative + ' -> no manifest entry; use tools/poison/read-safe.ps1') }
  foreach ($relative in $changed) { Write-Output ('CHANGED  ' + $relative + ' -> hash mismatch; use tools/poison/read-safe.ps1 or re-bless with -Update') }
  foreach ($relative in $missing) { Write-Output ('MISSING  ' + $relative + ' -> manifest entry has no file; run -Update') }
}
$failureCount = $unlisted.Count + $changed.Count + $missing.Count
if ($failureCount -eq 0) {
  Write-Output ('VERIFY OK: ' + $foundRelative.Count + ' owned file(s) match ' + $manifestFile)
  exit 0
}
Write-Output ('VERIFY FAILED: changed=' + $changed.Count + ' missing=' + $missing.Count + ' unlisted=' + $unlisted.Count + ' (manifest ' + $manifestFile + ')')
exit 1
