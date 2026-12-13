# Start one pinned llama.cpp `llama-server` sidecar on 127.0.0.1 and wait until
# it answers /health. The server is an external, killable process: nothing is
# embedded, nothing is installed as a service, nothing listens off loopback.
#
# It downloads two bounded artifacts on first use (both under .cache, total
# under 600 MiB for the smoke preset): the llama.cpp Windows CPU release that
# contains llama-server.exe, and one GGUF model. -DryRun prints the plan and
# downloads nothing. -NoDownload refuses to fetch either artifact and prints the
# exact commands instead.
#
# Exit codes: 0 running or dry-run, 1 runtime failure, 2 usage, 3 artifact not
# available, 4 safety refusal.

[CmdletBinding()]
param(
    [string]$Model = 'smoke',
    [string]$ModelPath = '',
    [int]$Port = 0,
    [string]$CacheRoot = '',
    [string]$ReleaseTag = 'b13171',
    [int]$CtxSize = 4096,
    [int]$Threads = 0,
    [int]$GpuLayers = 0,
    [int]$TimeoutSeconds = 180,
    [string]$Alias = 'local-model',
    [string[]]$ServerArguments = @(),
    [switch]$Offline,
    [switch]$NoDownload,
    [switch]$DryRun,
    [switch]$Json
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'

. (Join-Path $PSScriptRoot 'LocalRuntimeCommon.ps1')

function ConvertTo-LocalRuntimeArgumentString {
  param([string[]]$Arguments)
  $quoted = foreach ($argument in $Arguments) {
    $value = [string]$argument
    if ($value -match '[\s"]') {
      '"{0}"' -f ($value -replace '"', '\"')
    } else {
      $value
    }
  }
  return ($quoted -join ' ')
}

function Write-LocalRuntimeServerLogTail {
  param([string]$Path, [int]$Lines = 30)
  if (-not (Test-Path -LiteralPath $Path)) { return }
  Write-Host ('--- tail: {0}' -f $Path)
  Get-Content -LiteralPath $Path -Tail $Lines | ForEach-Object { '  ' + $_ }
}

$startedProcess = $null
try {
  if ($CtxSize -lt 512) { throw 'local-runtime: -CtxSize must be at least 512' }
  if ($Threads -lt 0) { throw 'local-runtime: -Threads must not be negative' }
  if ($GpuLayers -lt 0) { throw 'local-runtime: -GpuLayers must not be negative' }
  if ($Port -ne 0 -and $Port -lt 1024) { throw ('local-runtime: refusing privileged port {0}' -f $Port) }
  if ($Alias -notmatch '^[A-Za-z0-9._-]{1,64}$') { throw ('local-runtime: invalid model alias {0}' -f $Alias) }

  $cache = Get-LocalRuntimeCacheRoot -Override $CacheRoot
  $cache = Assert-LocalRuntimeSafePath -Path $cache -What 'cache root'
  $cache = Initialize-LocalRuntimeDirectories -CacheRoot $cache

  # 1. Model: an explicit path is verified, otherwise the preset is resolved and
  # (outside -DryRun/-Offline) downloaded.
  $modelInfo = $null
  if (-not [string]::IsNullOrWhiteSpace($ModelPath)) {
    $resolvedModelPath = [System.IO.Path]::GetFullPath($ModelPath)
    if (-not (Test-Path -LiteralPath $resolvedModelPath)) {
      throw ('local-runtime: model file does not exist: {0}' -f $resolvedModelPath)
    }
    $fileInfo = Get-Item -LiteralPath $resolvedModelPath
    $modelInfo = [pscustomobject]@{
      Path   = $resolvedModelPath
      Size   = $fileInfo.Length
      Sha256 = (Get-FileHash -LiteralPath $resolvedModelPath -Algorithm SHA256).Hash.ToLowerInvariant()
      Status = 'EXPLICIT'
    }
  } else {
    $modelInfo = Resolve-LocalRuntimeModel -Name $Model -CacheRoot $cache -Offline:$Offline -DryRun:$DryRun
  }

  # 2. Runtime: pinned llama.cpp release. -DryRun plans, never installs.
  $runtimeInfo = $null
  if ($DryRun) {
    $plannedRoot = Join-Path (Join-Path (Join-Path $cache 'runtime') ('{0}-cpu' -f $ReleaseTag)) ''
    $plannedExe = Join-Path $plannedRoot 'llama-server.exe'
    $runtimeInfo = [pscustomobject]@{
      Path       = $plannedExe
      Root       = $plannedRoot
      ReleaseTag = $ReleaseTag
      Status     = if (Test-Path -LiteralPath $plannedExe) { 'PRESENT' } else { 'WOULD-INSTALL' }
      Asset      = Get-LocalRuntimeVariantAssetName -ReleaseTag $ReleaseTag -Variant 'cpu'
    }
  } else {
    $runtimeInfo = Install-LocalRuntimeServer -ReleaseTag $ReleaseTag -Variant 'cpu' -CacheRoot $cache -NoDownload:$NoDownload
  }

  # 3. Loopback port and argv.
  $chosenPort = Resolve-LocalRuntimeFreePort -Port $Port
  $baseUrl = 'http://127.0.0.1:{0}' -f $chosenPort
  $threads = $Threads
  if ($threads -eq 0) { $threads = Get-LocalRuntimePhysicalCores }
  $serverArgv = New-Object System.Collections.Generic.List[string]
  $serverArgv.Add('-m')
  $serverArgv.Add($modelInfo.Path)
  $serverArgv.Add('--host')
  $serverArgv.Add('127.0.0.1')
  $serverArgv.Add('--port')
  $serverArgv.Add([string]$chosenPort)
  $serverArgv.Add('-c')
  $serverArgv.Add([string]$CtxSize)
  $serverArgv.Add('-t')
  $serverArgv.Add([string]$threads)
  $serverArgv.Add('-ngl')
  $serverArgv.Add([string]$GpuLayers)
  $serverArgv.Add('--alias')
  $serverArgv.Add($Alias)
  $serverArgv.Add('--jinja')
  foreach ($extra in $ServerArguments) { $serverArgv.Add($extra) }

  if ($DryRun) {
    Write-Host ''
    Write-Host ('server     : {0} [{1}]' -f $runtimeInfo.Path, $runtimeInfo.Status)
    Write-Host ('model      : {0}' -f $modelInfo.Path)
    Write-Host ('model size : {0}' -f (Format-LocalRuntimeBytes -Bytes $modelInfo.Size))
    Write-Host ('model sha  : {0}' -f $modelInfo.Sha256)
    if ($runtimeInfo.Status -eq 'WOULD-INSTALL') {
      Write-Host ('runtime    : download {0} from https://github.com/ggml-org/llama.cpp/releases/download/{1}/{0}' -f $runtimeInfo.Asset, $ReleaseTag)
    }
    Write-Host ('argv       : llama-server.exe {0}' -f (ConvertTo-LocalRuntimeArgumentString -Arguments $serverArgv.ToArray()))
    Write-Host ('base URL   : {0}' -f $baseUrl)
    Write-Host ('anthropic  : {0}/v1/messages' -f $baseUrl)
    Write-Host ('openai     : {0}/v1' -f $baseUrl)
    Write-Host 'RESULT     : DRY-RUN (nothing started, nothing downloaded)'
    exit 0
  }

  # 4. Start the owned sidecar and wait for health.
  $logRoot = Join-Path $cache 'logs'
  $stamp = (Get-Date).ToUniversalTime().ToString('yyyyMMdd-HHmmss')
  $stdoutLog = Join-Path $logRoot ('llama-server-{0}-{1}.out.log' -f $stamp, $chosenPort)
  $stderrLog = Join-Path $logRoot ('llama-server-{0}-{1}.err.log' -f $stamp, $chosenPort)
  Write-Host ('  starting {0}' -f $runtimeInfo.Path)
  $argumentString = ConvertTo-LocalRuntimeArgumentString -Arguments $serverArgv.ToArray()
  $startedProcess = Start-Process -FilePath $runtimeInfo.Path -ArgumentList $argumentString `
    -WorkingDirectory $runtimeInfo.Root -RedirectStandardOutput $stdoutLog `
    -RedirectStandardError $stderrLog -WindowStyle Hidden -PassThru

  $healthy = Wait-LocalRuntimeHealth -BaseUrl $baseUrl -TimeoutSeconds $TimeoutSeconds -ProcessId $startedProcess.Id
  if (-not $healthy) {
    Write-LocalRuntimeServerLogTail -Path $stderrLog
    Write-LocalRuntimeServerLogTail -Path $stdoutLog
    if (Test-LocalRuntimeProcessAlive -ProcessId $startedProcess.Id) {
      Stop-Process -Id $startedProcess.Id -Force -ErrorAction SilentlyContinue
    }
    throw ('local-runtime: llama-server did not answer /health at {0} within {1}s' -f $baseUrl, $TimeoutSeconds)
  }

  $record = [pscustomobject]@{
    schemaVersion = $script:LocalRuntimeSchemaVersion
    pid           = $startedProcess.Id
    port          = $chosenPort
    baseUrl       = $baseUrl
    alias         = $Alias
    modelPath     = $modelInfo.Path
    modelBytes    = $modelInfo.Size
    modelSha256   = $modelInfo.Sha256
    modelStatus   = $modelInfo.Status
    ctxSize       = $CtxSize
    threads       = $threads
    gpuLayers     = $GpuLayers
    runtimeTag    = $ReleaseTag
    serverExe     = $runtimeInfo.Path
    argv          = $serverArgv.ToArray()
    startedAtUtc  = $startedProcess.StartTime.ToUniversalTime().ToString('o')
    recordCreatedAtUtc = (Get-Date).ToUniversalTime().ToString('o')
    stdoutLog     = $stdoutLog
    stderrLog     = $stderrLog
    host          = '127.0.0.1'
  }
  $recordPath = Write-LocalRuntimeRunRecord -Record $record

  if ($Json) {
    Write-LocalRuntimeJson -Object $record
  } else {
    Write-Host ''
    Write-Host ('BASE_URL   : {0}' -f $baseUrl)
    Write-Host ('ANTHROPIC  : {0}/v1/messages' -f $baseUrl)
    Write-Host ('OPENAI     : {0}/v1' -f $baseUrl)
    Write-Host ('PID        : {0}' -f $startedProcess.Id)
    Write-Host ('MODEL      : {0}' -f $modelInfo.Path)
    Write-Host ('CTX/THREADS: {0} / {1}' -f $CtxSize, $threads)
    Write-Host ('RUN_RECORD : {0}' -f $recordPath)
    Write-Host ('LOG        : {0}' -f $stderrLog)
    Write-Host ('STOP       : powershell -NoProfile -ExecutionPolicy Bypass -File "{0}" -PidFile "{1}"' -f (Join-Path $PSScriptRoot 'Stop-LocalRuntime.ps1'), $recordPath)
    Write-Host 'RESULT     : RUNNING'
  }
  exit 0
} catch {
  $message = $_.Exception.Message
  Write-Error ('local-runtime start: {0}' -f $message) -ErrorAction Continue
  if ($null -ne $startedProcess -and (Test-LocalRuntimeProcessAlive -ProcessId $startedProcess.Id)) {
    Stop-Process -Id $startedProcess.Id -Force -ErrorAction SilentlyContinue
  }
  switch -Regex ($message) {
    'refusing|live home' { exit 4 }
    'not installed|NoDownload|not available|not in the cache' { exit 3 }
    'must|invalid|unknown model preset|privileged' { exit 2 }
    default { exit 1 }
  }
}
