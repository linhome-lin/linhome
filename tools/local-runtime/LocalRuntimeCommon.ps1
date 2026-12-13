# Shared helpers for the local-runtime prototype under tools\local-runtime.
#
# This file owns the pieces every script needs exactly once: cache layout,
# loopback-only URL and port guards, live-home refusals, the HuggingFace
# resolve/download path with SHA-256 verification, the pinned llama.cpp
# release install, the PID record that makes a started server killable, and the
# health wait. Windows PowerShell 5.1 and built-in cmdlets only; this file stays
# ASCII so 5.1 reads it without a BOM.

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'

$script:LocalRuntimeToolsRoot = $PSScriptRoot
$script:LocalRuntimeSchemaVersion = 1
$script:LocalRuntimeUserAgent = 'linhome-local-runtime/0.1 (+research prototype)'
$script:LocalRuntimeDefaultReleaseTag = 'b13171'
$script:LocalRuntimeLiveWebPort = 5363

# Known-good tiny GGUF preset. The size and SHA-256 are pinned so a cached file
# is verified without a network round trip; the HuggingFace resolver is still
# consulted on a normal (non -Offline) run and its values must agree.
$script:LocalRuntimePresets = @{
  'smoke' = @{
    Repo    = 'Qwen/Qwen2.5-0.5B-Instruct-GGUF'
    File    = 'qwen2.5-0.5b-instruct-q4_k_m.gguf'
    Size    = 491400032
    Sha256  = '74a4da8c9fdbcd15bd1f6d01d621410d31c6fc00986f5eb687824e7b93d7a9db'
    Comment = 'Qwen2.5-0.5B-Instruct Q4_K_M: the CPU smoke model, not a production brain'
  }
}

# --------------------------------------------------------------------------
# Small shared helpers
# --------------------------------------------------------------------------

function Get-LocalRuntimeProperty {
  param(
    $Object,
    [string]$Name,
    $Default = $null
  )
  if ($null -eq $Object) { return $Default }
  if ($Object -is [System.Collections.IDictionary]) {
    if (-not $Object.Contains($Name)) { return $Default }
    return $Object[$Name]
  }
  $property = $Object.PSObject.Properties[$Name]
  if ($null -eq $property) { return $Default }
  return $property.Value
}

function Format-LocalRuntimeBytes {
  param([long]$Bytes)
  if ($Bytes -ge 1GB) { return ('{0:N2} GiB' -f ($Bytes / 1GB)) }
  if ($Bytes -ge 1MB) { return ('{0:N1} MiB' -f ($Bytes / 1MB)) }
  if ($Bytes -ge 1KB) { return ('{0:N1} KiB' -f ($Bytes / 1KB)) }
  return ('{0} B' -f $Bytes)
}

function Write-LocalRuntimeJson {
  param($Object)
  $Object | ConvertTo-Json -Depth 8
}

function Get-LocalRuntimeRepoRoot {
  return [System.IO.Path]::GetFullPath((Split-Path -Parent (Split-Path -Parent $script:LocalRuntimeToolsRoot)))
}

function Get-LocalRuntimeCacheRoot {
  param([string]$Override)
  if (-not [string]::IsNullOrWhiteSpace($Override)) {
    return [System.IO.Path]::GetFullPath($Override)
  }
  return [System.IO.Path]::GetFullPath((Join-Path $script:LocalRuntimeToolsRoot '.cache'))
}

function Initialize-LocalRuntimeDirectories {
  param([string]$CacheRoot)
  foreach ($name in @('models', 'runtime', 'downloads', 'run', 'logs')) {
    $path = Join-Path $CacheRoot $name
    if (-not (Test-Path -LiteralPath $path)) {
      New-Item -ItemType Directory -Path $path -Force | Out-Null
    }
  }
  return $CacheRoot
}

function Get-LocalRuntimeCacheUsage {
  param([string]$CacheRoot)
  if (-not (Test-Path -LiteralPath $CacheRoot)) { return 0 }
  $total = 0L
  foreach ($file in Get-ChildItem -LiteralPath $CacheRoot -Recurse -File -ErrorAction SilentlyContinue) {
    $total += $file.Length
  }
  return $total
}

function Get-LocalRuntimePhysicalCores {
  try {
    $processor = Get-CimInstance -ClassName Win32_Processor -ErrorAction Stop | Select-Object -First 1
    if ($null -ne $processor -and $processor.NumberOfCores -gt 0) { return [int]$processor.NumberOfCores }
  } catch {
    # Fall through to the logical count.
  }
  return [int][Environment]::ProcessorCount
}

# --------------------------------------------------------------------------
# Live-home guard
# --------------------------------------------------------------------------

function Get-LocalRuntimeLiveHomes {
  $homes = New-Object System.Collections.Generic.List[string]
  if (-not [string]::IsNullOrWhiteSpace($env:DSH_HOME)) {
    $homes.Add([System.IO.Path]::GetFullPath($env:DSH_HOME))
  }
  $profileRoot = [Environment]::GetFolderPath('UserProfile')
  if (-not [string]::IsNullOrWhiteSpace($profileRoot)) {
    $homes.Add([System.IO.Path]::GetFullPath((Join-Path $profileRoot '.dsh')))
  }
  $homes.Add([System.IO.Path]::GetFullPath('C:\Linhome\home'))
  return $homes
}

function Test-LocalRuntimePathOverlap {
  param([string]$Left, [string]$Right)
  $leftPath = [System.IO.Path]::GetFullPath($Left).TrimEnd('\', '/')
  $rightPath = [System.IO.Path]::GetFullPath($Right).TrimEnd('\', '/')
  if ($leftPath.Equals($rightPath, [System.StringComparison]::OrdinalIgnoreCase)) { return $true }
  foreach ($pair in @(@($leftPath, $rightPath), @($rightPath, $leftPath))) {
    $inner = $pair[0]
    $outer = $pair[1]
    if ($inner.StartsWith($outer + '\', [System.StringComparison]::OrdinalIgnoreCase)) { return $true }
  }
  return $false
}

# Refuse a write or read target that is, contains, or lies inside a live home.
# The local runtime writes only under tools\local-runtime\.cache and a throwaway
# `lin` workshop home; nothing else is allowed anywhere near the live line.
function Assert-LocalRuntimeSafePath {
  param(
    [string]$Path,
    [string]$What = 'path'
  )
  if ([string]::IsNullOrWhiteSpace($Path)) {
    throw ("local-runtime: {0} must not be blank" -f $What)
  }
  $full = [System.IO.Path]::GetFullPath($Path)
  foreach ($liveHome in Get-LocalRuntimeLiveHomes) {
    if (Test-LocalRuntimePathOverlap -Left $full -Right $liveHome) {
      throw ("local-runtime: refusing {0} {1}: it overlaps the live home {2}" -f $What, $full, $liveHome)
    }
  }
  return $full
}

# --------------------------------------------------------------------------
# Loopback-only guard and port allocation
# --------------------------------------------------------------------------

function Assert-LocalRuntimeLoopbackUrl {
  param([string]$Url)
  if ([string]::IsNullOrWhiteSpace($Url)) {
    throw 'local-runtime: the base URL must not be blank'
  }
  $uri = $null
  if (-not [System.Uri]::TryCreate($Url, [System.UriKind]::Absolute, [ref]$uri)) {
    throw ("local-runtime: invalid URL {0}" -f $Url)
  }
  if ($uri.Scheme -ne 'http') {
    throw ("local-runtime: the local runtime is plain HTTP on loopback only (got {0})" -f $uri.Scheme)
  }
  if ($uri.Host -ne '127.0.0.1' -and $uri.Host -ne 'localhost') {
    throw ("local-runtime: refusing non-loopback host {0}; the local runtime must not listen on or be called from a network address" -f $uri.Host)
  }
  if ($uri.Port -eq $script:LocalRuntimeLiveWebPort) {
    throw ("local-runtime: refusing port {0}: it is the live DSH web port" -f $script:LocalRuntimeLiveWebPort)
  }
  return $Url.TrimEnd('/')
}

# Reserve one free loopback TCP port, then release it for llama-server. Port 0
# asks the OS for an ephemeral port, which keeps parallel runs apart.
function Resolve-LocalRuntimeFreePort {
  param([int]$Port = 0)
  if ($Port -eq $script:LocalRuntimeLiveWebPort) {
    throw ("local-runtime: refusing port {0}: it is the live DSH web port" -f $script:LocalRuntimeLiveWebPort)
  }
  if ($Port -ne 0 -and $Port -lt 1024) {
    throw ("local-runtime: refusing privileged port {0}" -f $Port)
  }
  $listener = New-Object System.Net.Sockets.TcpListener([System.Net.IPAddress]::Loopback, $Port)
  try {
    $listener.Start()
    $chosen = ([System.Net.IPEndPoint]$listener.LocalEndpoint).Port
  } finally {
    $listener.Stop()
  }
  return $chosen
}

function Test-LocalRuntimePortFree {
  param([int]$Port)
  $listener = New-Object System.Net.Sockets.TcpListener([System.Net.IPAddress]::Loopback, $Port)
  try {
    $listener.Start()
    return $true
  } catch {
    return $false
  } finally {
    try { $listener.Stop() } catch { }
  }
}

# --------------------------------------------------------------------------
# HuggingFace resolution and download
# --------------------------------------------------------------------------

function New-LocalRuntimeHuggingFaceUrl {
  param([string]$Repo, [string]$File, [string]$Revision = 'main')
  return ('https://huggingface.co/{0}/resolve/{1}/{2}' -f $Repo, $Revision, $File)
}

# Parse the headers of an HTTP HEAD response to a HuggingFace resolve URL. The
# redirect hop carries X-Linked-Size / X-Linked-ETag (the LFS SHA-256) and
# X-Repo-Commit; the final hop carries Content-Length. Pure function: the tests
# feed it fixture header text, so no network is needed to prove the parser.
function Read-LocalRuntimeHuggingFaceHeaders {
  param([string]$HeaderText)
  if ([string]::IsNullOrWhiteSpace($HeaderText)) {
    throw 'local-runtime: empty HuggingFace response headers'
  }
  $size = $null
  $sha = $null
  $commit = $null
  $status = $null
  foreach ($match in [regex]::Matches($HeaderText, '(?im)^HTTP/[\d.]+\s+(\d{3})')) {
    $status = [int]$match.Groups[1].Value
  }
  $match = [regex]::Match($HeaderText, '(?im)^X-Linked-Size:\s*(\d+)\s*$')
  if ($match.Success) { $size = [long]$match.Groups[1].Value }
  $match = [regex]::Match($HeaderText, '(?im)^X-Linked-ETag:\s*"?([0-9a-fA-F]{64})"?\s*$')
  if (-not $match.Success) {
    $match = [regex]::Match($HeaderText, '(?im)^ETag:\s*"?([0-9a-fA-F]{64})"?\s*$')
  }
  if ($match.Success) { $sha = $match.Groups[1].Value.ToLowerInvariant() }
  $match = [regex]::Match($HeaderText, '(?im)^X-Repo-Commit:\s*([0-9a-fA-F]{7,64})\s*$')
  if ($match.Success) { $commit = $match.Groups[1].Value.ToLowerInvariant() }
  if ($null -eq $size) {
    $match = [regex]::Match($HeaderText, '(?im)^Content-Length:\s*(\d+)\s*$')
    if ($match.Success -and $status -eq 200) { $size = [long]$match.Groups[1].Value }
  }
  if ($null -eq $size -and $null -eq $sha -and $null -eq $commit) {
    throw ("local-runtime: no recognizable HuggingFace headers in the response (last status {0})" -f $status)
  }
  return [pscustomobject]@{
    Status = $status
    Size   = $size
    Sha256 = $sha
    Commit = $commit
  }
}

function Get-LocalRuntimeHuggingFaceFileInfo {
  param(
    [string]$Repo,
    [string]$File,
    [string]$Revision = 'main'
  )
  $url = New-LocalRuntimeHuggingFaceUrl -Repo $Repo -File $File -Revision $Revision
  $attempt = 0
  $lastError = ''
  while ($attempt -lt 4) {
    $attempt++
    $headerText = & curl.exe -sS -I -L -m 60 -A $script:LocalRuntimeUserAgent $url 2>&1 | Out-String
    $exitCode = $LASTEXITCODE
    if ($exitCode -eq 0) {
      try {
        $info = Read-LocalRuntimeHuggingFaceHeaders -HeaderText $headerText
        if ($null -ne $info.Size -or $null -ne $info.Sha256) {
          $info | Add-Member -NotePropertyName Url -NotePropertyValue $url
          $info | Add-Member -NotePropertyName Repo -NotePropertyValue $Repo
          $info | Add-Member -NotePropertyName File -NotePropertyValue $File
          $info | Add-Member -NotePropertyName Revision -NotePropertyValue $Revision
          return $info
        }
        $lastError = 'the response carried no size or digest'
      } catch {
        $lastError = $_.Exception.Message
      }
    } else {
      $lastError = ("curl exit {0}: {1}" -f $exitCode, $headerText.Trim())
    }
    if ($attempt -lt 4) {
      $delay = 2 * $attempt
      Write-Host ("  resolver retry {0}/3 in {1}s ({2})" -f $attempt, $delay, $lastError)
      Start-Sleep -Seconds $delay
    }
  }
  throw ("local-runtime: could not resolve {0} ({1}): {2}" -f $Repo, $File, $lastError)
}

function Save-LocalRuntimeHuggingFaceFile {
  param(
    [string]$Repo,
    [string]$File,
    [string]$Revision = 'main',
    [string]$Destination,
    [string]$ExpectedSha256 = '',
    [long]$ExpectedSize = 0,
    [switch]$Force
  )
  $destinationPath = [System.IO.Path]::GetFullPath($Destination)
  $destinationDirectory = Split-Path -Parent $destinationPath
  if (-not (Test-Path -LiteralPath $destinationDirectory)) {
    New-Item -ItemType Directory -Path $destinationDirectory -Force | Out-Null
  }
  Assert-LocalRuntimeSafePath -Path $destinationPath -What 'model destination' | Out-Null

  if ((Test-Path -LiteralPath $destinationPath) -and -not $Force) {
    $existing = Get-Item -LiteralPath $destinationPath
    $hash = (Get-FileHash -LiteralPath $destinationPath -Algorithm SHA256).Hash.ToLowerInvariant()
    if ([string]::IsNullOrWhiteSpace($ExpectedSha256) -or $hash -eq $ExpectedSha256.ToLowerInvariant()) {
      return [pscustomobject]@{
        Path   = $destinationPath
        Size   = $existing.Length
        Sha256 = $hash
        Status = 'PRESENT'
      }
    }
    Write-Host ("  cached file has the wrong SHA-256 ({0}); re-downloading" -f $hash)
  }

  $url = New-LocalRuntimeHuggingFaceUrl -Repo $Repo -File $File -Revision $Revision
  $partPath = $destinationPath + '.part'
  if ((Test-Path -LiteralPath $partPath) -and $Force) { Remove-Item -LiteralPath $partPath -Force }
  Write-Host ("  downloading {0}" -f $url)
  Write-Host ("  to {0}" -f $destinationPath)
  $started = Get-Date
  & curl.exe --fail --location --silent --show-error --retry 5 --retry-delay 2 --continue-at - --output $partPath $url
  if ($LASTEXITCODE -ne 0) {
    throw ("local-runtime: download failed with curl exit {0}; the partial file is kept at {1}" -f $LASTEXITCODE, $partPath)
  }
  $elapsed = ((Get-Date) - $started).TotalSeconds
  $downloaded = Get-Item -LiteralPath $partPath
  if ($ExpectedSize -gt 0 -and $downloaded.Length -ne $ExpectedSize) {
    throw ("local-runtime: downloaded {0} bytes, expected {1}; the partial file is kept at {2}" -f $downloaded.Length, $ExpectedSize, $partPath)
  }
  Move-Item -LiteralPath $partPath -Destination $destinationPath -Force
  $hash = (Get-FileHash -LiteralPath $destinationPath -Algorithm SHA256).Hash.ToLowerInvariant()
  if (-not [string]::IsNullOrWhiteSpace($ExpectedSha256) -and $hash -ne $ExpectedSha256.ToLowerInvariant()) {
    throw ("local-runtime: SHA-256 mismatch at {0}: got {1}, expected {2}" -f $destinationPath, $hash, $ExpectedSha256)
  }
  $size = (Get-Item -LiteralPath $destinationPath).Length
  Write-Host ("  downloaded {0} in {1:N1}s ({2:N2} MiB/s), sha256 {3}" -f (Format-LocalRuntimeBytes -Bytes $size), $elapsed, ($size / 1MB / [Math]::Max($elapsed, 0.1)), $hash)
  return [pscustomobject]@{
    Path   = $destinationPath
    Size   = $size
    Sha256 = $hash
    Status = 'DOWNLOADED'
  }
}

function Get-LocalRuntimeModelDestination {
  param([string]$CacheRoot, [string]$Repo, [string]$File)
  $repoName = ($Repo -split '/')[-1]
  return Join-Path (Join-Path (Join-Path $CacheRoot 'models') $repoName) $File
}

# Resolve, verify against the pinned preset when there is one, and download the
# model. Offline mode trusts only the pinned size/SHA-256 and a present cache.
function Resolve-LocalRuntimeModel {
  param(
    [string]$Name = 'smoke',
    [string]$Repo,
    [string]$File,
    [string]$Revision = 'main',
    [string]$Destination,
    [string]$ExpectedSha256 = '',
    [long]$ExpectedSize = 0,
    [string]$CacheRoot,
    [switch]$Force,
    [switch]$Offline,
    [switch]$DryRun
  )
  $preset = $null
  if ([string]::IsNullOrWhiteSpace($Repo) -or [string]::IsNullOrWhiteSpace($File)) {
    if (-not $script:LocalRuntimePresets.ContainsKey($Name)) {
      throw ("local-runtime: unknown model preset {0}; pass -Repo and -File, or one of: {1}" -f $Name, (($script:LocalRuntimePresets.Keys | Sort-Object) -join ', '))
    }
    $preset = $script:LocalRuntimePresets[$Name]
    $Repo = $preset.Repo
    $File = $preset.File
    if ($ExpectedSize -eq 0) { $ExpectedSize = [long]$preset.Size }
    if ([string]::IsNullOrWhiteSpace($ExpectedSha256)) { $ExpectedSha256 = [string]$preset.Sha256 }
  }

  if ([string]::IsNullOrWhiteSpace($Destination)) {
    $Destination = Get-LocalRuntimeModelDestination -CacheRoot $CacheRoot -Repo $Repo -File $File
  }

  $resolved = $null
  if (-not $Offline) {
    $resolved = Get-LocalRuntimeHuggingFaceFileInfo -Repo $Repo -File $File -Revision $Revision
    if (-not [string]::IsNullOrWhiteSpace($ExpectedSha256) -and $null -ne $resolved.Sha256 -and $resolved.Sha256 -ne $ExpectedSha256.ToLowerInvariant()) {
      throw ("local-runtime: the resolver reports sha256 {0} for {1}/{2}, but the pinned preset says {3}" -f $resolved.Sha256, $Repo, $File, $ExpectedSha256)
    }
    if ($ExpectedSize -gt 0 -and $null -ne $resolved.Size -and $resolved.Size -ne $ExpectedSize) {
      throw ("local-runtime: the resolver reports {0} bytes for {1}/{2}, but the pinned preset says {3}" -f $resolved.Size, $Repo, $File, $ExpectedSize)
    }
    if ($null -ne $resolved.Sha256) { $ExpectedSha256 = $resolved.Sha256 }
    if ($null -ne $resolved.Size) { $ExpectedSize = [long]$resolved.Size }
  }

  if ($DryRun) {
    return [pscustomobject]@{
      Name      = $Name
      Repo      = $Repo
      File      = $File
      Revision  = $Revision
      Commit    = if ($null -ne $resolved) { $resolved.Commit } else { $null }
      Url       = New-LocalRuntimeHuggingFaceUrl -Repo $Repo -File $File -Revision $Revision
      Path      = [System.IO.Path]::GetFullPath($Destination)
      Size      = $ExpectedSize
      Sha256    = $ExpectedSha256
      Status    = 'DRY-RUN'
      Preset    = if ($null -ne $preset) { $Name } else { $null }
      Offline   = [bool]$Offline
    }
  }

  if ($Offline) {
    if (-not (Test-Path -LiteralPath $Destination)) {
      throw ("local-runtime: {0} is not in the cache and -Offline refuses to download it; fetch it with: curl.exe -L --fail -o `"{1}`" {2}" -f $Destination, $Destination, (New-LocalRuntimeHuggingFaceUrl -Repo $Repo -File $File -Revision $Revision))
    }
    $cached = Get-Item -LiteralPath $Destination
    $hash = (Get-FileHash -LiteralPath $Destination -Algorithm SHA256).Hash.ToLowerInvariant()
    if (-not [string]::IsNullOrWhiteSpace($ExpectedSha256) -and $hash -ne $ExpectedSha256.ToLowerInvariant()) {
      throw ("local-runtime: SHA-256 mismatch for cached file {0}: got {1}, expected {2}" -f $Destination, $hash, $ExpectedSha256)
    }
    if ($ExpectedSize -gt 0 -and $cached.Length -ne $ExpectedSize) {
      throw ("local-runtime: cached file {0} is {1} bytes, expected {2}" -f $Destination, $cached.Length, $ExpectedSize)
    }
    return [pscustomobject]@{
      Name      = $Name
      Repo      = $Repo
      File      = $File
      Revision  = $Revision
      Commit    = if ($null -ne $resolved) { $resolved.Commit } else { $null }
      Url       = New-LocalRuntimeHuggingFaceUrl -Repo $Repo -File $File -Revision $Revision
      Path      = [System.IO.Path]::GetFullPath($Destination)
      Size      = $cached.Length
      Sha256    = $hash
      Status    = 'PRESENT'
      Preset    = if ($null -ne $preset) { $Name } else { $null }
      Offline   = $true
    }
  }

  $download = Save-LocalRuntimeHuggingFaceFile -Repo $Repo -File $File -Revision $Revision -Destination $Destination -ExpectedSha256 $ExpectedSha256 -ExpectedSize $ExpectedSize -Force:$Force
  return [pscustomobject]@{
    Name      = $Name
    Repo      = $Repo
    File      = $File
    Revision  = $Revision
    Commit    = if ($null -ne $resolved) { $resolved.Commit } else { $null }
    Url       = New-LocalRuntimeHuggingFaceUrl -Repo $Repo -File $File -Revision $Revision
    Path      = $download.Path
    Size      = $download.Size
    Sha256    = $download.Sha256
    Status    = $download.Status
    Preset    = if ($null -ne $preset) { $Name } else { $null }
    Offline   = [bool]$Offline
  }
}

# --------------------------------------------------------------------------
# Pinned llama.cpp runtime install
# --------------------------------------------------------------------------

function Get-LocalRuntimeVariantAssetName {
  param([string]$ReleaseTag, [string]$Variant = 'cpu')
  return ('llama-{0}-bin-win-{1}-x64.zip' -f $ReleaseTag, $Variant)
}

function Install-LocalRuntimeServer {
  param(
    [string]$ReleaseTag = $script:LocalRuntimeDefaultReleaseTag,
    [string]$Variant = 'cpu',
    [string]$CacheRoot,
    [switch]$NoDownload
  )
  if ($Variant -ne 'cpu') {
    throw ("local-runtime: this prototype installs the CPU build only (got variant {0}); the GPU steps are documented in docs/LOCAL-RUNTIME.md" -f $Variant)
  }
  $runtimeRoot = Join-Path (Join-Path $CacheRoot 'runtime') ('{0}-{1}' -f $ReleaseTag, $Variant)
  $serverExe = Join-Path $runtimeRoot 'llama-server.exe'
  if (Test-Path -LiteralPath $serverExe) {
    return [pscustomobject]@{
      Path      = $serverExe
      Root      = $runtimeRoot
      ReleaseTag = $ReleaseTag
      Variant   = $Variant
      Status    = 'PRESENT'
      ZipSha256 = $null
    }
  }
  if ($NoDownload) {
    $asset = Get-LocalRuntimeVariantAssetName -ReleaseTag $ReleaseTag -Variant $Variant
    throw ("local-runtime: llama-server.exe is not installed; -NoDownload refuses to fetch it. Download {0} from https://github.com/ggml-org/llama.cpp/releases/download/{1}/{0} and extract it to {2}" -f $asset, $ReleaseTag, $runtimeRoot)
  }

  $asset = Get-LocalRuntimeVariantAssetName -ReleaseTag $ReleaseTag -Variant $Variant
  $url = ('https://github.com/ggml-org/llama.cpp/releases/download/{0}/{1}' -f $ReleaseTag, $asset)
  $zipPath = Join-Path (Join-Path $CacheRoot 'downloads') $asset
  Assert-LocalRuntimeSafePath -Path $zipPath -What 'runtime download' | Out-Null
  if (-not (Test-Path -LiteralPath $zipPath)) {
    Write-Host ("  downloading {0}" -f $url)
    & curl.exe --fail --location --silent --show-error --retry 5 --retry-delay 2 --output $zipPath $url
    if ($LASTEXITCODE -ne 0) {
      throw ("local-runtime: runtime download failed with curl exit {0}; exact command: curl.exe -L -o `"{1}`" {2}" -f $LASTEXITCODE, $zipPath, $url)
    }
  }
  $zipSha = (Get-FileHash -LiteralPath $zipPath -Algorithm SHA256).Hash.ToLowerInvariant()
  $zipSize = (Get-Item -LiteralPath $zipPath).Length
  Write-Host ("  runtime zip {0} ({1}), sha256 {2}" -f $asset, (Format-LocalRuntimeBytes -Bytes $zipSize), $zipSha)

  $extractRoot = Join-Path (Join-Path $CacheRoot 'downloads') ('extract-' + $ReleaseTag)
  if (Test-Path -LiteralPath $extractRoot) { Remove-Item -LiteralPath $extractRoot -Recurse -Force }
  New-Item -ItemType Directory -Path $extractRoot -Force | Out-Null
  Expand-Archive -LiteralPath $zipPath -DestinationPath $extractRoot -Force
  if (-not (Test-Path -LiteralPath $runtimeRoot)) {
    New-Item -ItemType Directory -Path $runtimeRoot -Force | Out-Null
  }
  # The release archive may unpack into a single top-level directory; flatten
  # it so the launcher always finds llama-server.exe beside its DLLs.
  $top = Get-ChildItem -LiteralPath $extractRoot -Force
  if ($top.Count -eq 1 -and $top[0].PSIsContainer) {
    $sourceRoot = $top[0].FullName
  } else {
    $sourceRoot = $extractRoot
  }
  foreach ($item in Get-ChildItem -LiteralPath $sourceRoot -Force) {
    Move-Item -LiteralPath $item.FullName -Destination (Join-Path $runtimeRoot $item.Name) -Force
  }
  Remove-Item -LiteralPath $extractRoot -Recurse -Force -ErrorAction SilentlyContinue
  if (-not (Test-Path -LiteralPath $serverExe)) {
    throw ("local-runtime: {0} does not contain llama-server.exe; inspect {1}" -f $asset, $runtimeRoot)
  }
  $record = [ordered]@{
    schemaVersion = $script:LocalRuntimeSchemaVersion
    releaseTag     = $ReleaseTag
    variant        = $Variant
    asset          = $asset
    url            = $url
    zipBytes       = $zipSize
    zipSha256      = $zipSha
    installedAtUtc = (Get-Date).ToUniversalTime().ToString('o')
  }
  $recordPath = Join-Path $runtimeRoot 'runtime-record.json'
  $json = $record | ConvertTo-Json -Depth 4
  [System.IO.File]::WriteAllText($recordPath, $json, (New-Object System.Text.UTF8Encoding($false)))
  return [pscustomobject]@{
    Path       = $serverExe
    Root       = $runtimeRoot
    ReleaseTag = $ReleaseTag
    Variant    = $Variant
    Status     = 'INSTALLED'
    ZipSha256  = $zipSha
  }
}

# --------------------------------------------------------------------------
# Health, process ownership, and run records
# --------------------------------------------------------------------------

function Wait-LocalRuntimeHealth {
  param(
    [string]$BaseUrl,
    [int]$TimeoutSeconds = 180,
    [int]$ProcessId = 0
  )
  $deadline = (Get-Date).AddSeconds($TimeoutSeconds)
  $lastStatus = 'no response'
  while ((Get-Date) -lt $deadline) {
    if ($ProcessId -gt 0) {
      $process = Get-Process -Id $ProcessId -ErrorAction SilentlyContinue
      if ($null -eq $process) { return $false }
    }
    try {
      $response = Invoke-WebRequest -Uri ($BaseUrl + '/health') -UseBasicParsing -TimeoutSec 5 -ErrorAction Stop
      if ($response.StatusCode -eq 200) { return $true }
      $lastStatus = [string]$response.StatusCode
    } catch {
      $lastStatus = $_.Exception.Message
    }
    Start-Sleep -Milliseconds 500
  }
  Write-Host ("  health wait ended: {0}" -f $lastStatus)
  return $false
}

function Test-LocalRuntimeProcessAlive {
  param([int]$ProcessId)
  if ($ProcessId -le 0) { return $false }
  return $null -ne (Get-Process -Id $ProcessId -ErrorAction SilentlyContinue)
}

function Get-LocalRuntimeProcessStartTimeUtc {
  param([int]$ProcessId)
  $process = Get-Process -Id $ProcessId -ErrorAction Stop
  return $process.StartTime.ToUniversalTime()
}

function Get-LocalRuntimeProcessCommandLine {
  param([int]$ProcessId)
  $info = Get-CimInstance -ClassName Win32_Process -Filter ('ProcessId={0}' -f $ProcessId) -ErrorAction SilentlyContinue
  if ($null -eq $info) { return $null }
  return [string]$info.CommandLine
}

function Write-LocalRuntimeRunRecord {
  param(
    $Record,
    [string]$RunRoot = (Join-Path (Get-LocalRuntimeCacheRoot) 'run')
  )
  if (-not (Test-Path -LiteralPath $RunRoot)) {
    New-Item -ItemType Directory -Path $RunRoot -Force | Out-Null
  }
  $json = $Record | ConvertTo-Json -Depth 8
  $timestamp = (Get-Date).ToUniversalTime().ToString('yyyyMMdd-HHmmss')
  $path = Join-Path $RunRoot ('local-runtime-{0}-pid{1}.json' -f $timestamp, $Record.pid)
  [System.IO.File]::WriteAllText($path, $json, (New-Object System.Text.UTF8Encoding($false)))
  $latest = Join-Path $RunRoot 'latest.json'
  [System.IO.File]::WriteAllText($latest, $json, (New-Object System.Text.UTF8Encoding($false)))
  return $path
}

function Get-LocalRuntimeLatestRunRecord {
  param([string]$RunRoot = (Join-Path (Get-LocalRuntimeCacheRoot) 'run'))
  $latest = Join-Path $RunRoot 'latest.json'
  if (-not (Test-Path -LiteralPath $latest)) { return $null }
  $text = [System.IO.File]::ReadAllText($latest)
  $record = $text | ConvertFrom-Json
  $record | Add-Member -NotePropertyName RecordPath -NotePropertyValue $latest -Force
  return $record
}

# Stop only a process this prototype started: the PID must still exist, its
# command line must name llama-server and the recorded model path, and its start
# time must match the record within five seconds. There is no force flag that
# skips these checks.
function Stop-LocalRuntimeOwnedProcess {
  param($Record)
  $pidValue = [int](Get-LocalRuntimeProperty -Object $Record -Name 'pid')
  $process = Get-Process -Id $pidValue -ErrorAction SilentlyContinue
  if ($null -eq $process) {
    return [pscustomobject]@{ Pid = $pidValue; Stopped = $false; Reason = 'process is not running' }
  }
  $commandLine = Get-LocalRuntimeProcessCommandLine -ProcessId $pidValue
  if ([string]::IsNullOrWhiteSpace($commandLine) -or $commandLine -notmatch 'llama-server') {
    throw ("local-runtime: refusing to stop PID {0}: its command line does not name llama-server" -f $pidValue)
  }
  $modelPath = [string](Get-LocalRuntimeProperty -Object $Record -Name 'modelPath')
  if (-not [string]::IsNullOrWhiteSpace($modelPath) -and $commandLine.IndexOf($modelPath, [System.StringComparison]::OrdinalIgnoreCase) -lt 0) {
    throw ("local-runtime: refusing to stop PID {0}: its command line does not name the recorded model {1}" -f $pidValue, $modelPath)
  }
  $recordedStartText = [string](Get-LocalRuntimeProperty -Object $Record -Name 'startedAtUtc')
  $recordedStart = [datetime]::Parse($recordedStartText, [System.Globalization.CultureInfo]::InvariantCulture, [System.Globalization.DateTimeStyles]::RoundtripKind).ToUniversalTime()
  $actualStart = Get-LocalRuntimeProcessStartTimeUtc -ProcessId $pidValue
  if ([Math]::Abs(($actualStart - $recordedStart).TotalSeconds) -gt 5) {
    throw ("local-runtime: refusing to stop PID {0}: its start time does not match the record (possible PID reuse)" -f $pidValue)
  }
  Stop-Process -Id $pidValue -Force -ErrorAction Stop
  $deadline = (Get-Date).AddSeconds(15)
  while ((Get-Date) -lt $deadline -and (Test-LocalRuntimeProcessAlive -ProcessId $pidValue)) {
    Start-Sleep -Milliseconds 200
  }
  if (Test-LocalRuntimeProcessAlive -ProcessId $pidValue) {
    throw ("local-runtime: PID {0} is still running after Stop-Process" -f $pidValue)
  }
  return [pscustomobject]@{ Pid = $pidValue; Stopped = $true; Reason = 'stopped' }
}
