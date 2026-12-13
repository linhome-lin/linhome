# Prove the local runtime answers the wire contracts Linhome needs.
#
# Two modes:
#
#   (default)  hit a running sidecar started by Start-LocalRuntime.ps1:
#              /health, /v1/models, one non-streaming Messages call,
#              one streaming Messages call (SSE events, TTFT, decode speed),
#              and one OpenAI-compatible chat completion. Optionally run a real
#              `lin chat` headless turn against the same server (-LinExe).
#
#   -OfflineSelfTest  exercise the guard/planning code with no network and no
#              server: header parsing, loopback refusal, port refusal, live-home
#              refusal, the pinned preset, and Start-LocalRuntime.ps1 -DryRun
#              against a fake runtime tree.
#
# Exit 0 only when every check passed. Evidence JSON is written next to the run.

[CmdletBinding()]
param(
    [string]$BaseUrl = '',
    [string]$PidFile = '',
    [string]$ModelId = '',
    [string]$CacheRoot = '',
    [string]$Prompt = 'Say hello in one short sentence.',
    [int]$MaxTokens = 48,
    [int]$TimeoutSeconds = 120,
    [string]$EvidencePath = '',
    [string]$LinExe = '',
    [string]$LinHome = '',
    [switch]$SkipStream,
    [switch]$SkipOpenAI,
    [switch]$OfflineSelfTest,
    [switch]$Json
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'

. (Join-Path $PSScriptRoot 'LocalRuntimeCommon.ps1')

$script:CheckResults = New-Object System.Collections.Generic.List[object]

function Add-LocalRuntimeCheck {
  param(
    [string]$Name,
    [bool]$Passed,
    [string]$Detail = ''
  )
  $script:CheckResults.Add([pscustomobject]@{ name = $Name; passed = $Passed; detail = $Detail })
  $status = if ($Passed) { 'PASS' } else { 'FAIL' }
  Write-Host ('  [{0}] {1}{2}' -f $status, $Name, $(if ([string]::IsNullOrWhiteSpace($Detail)) { '' } else { ' - ' + $Detail }))
}

function Invoke-LocalRuntimeJsonPost {
  param(
    [string]$Url,
    [string]$Body,
    [int]$TimeoutSec = 120,
    [string]$Accept = 'application/json'
  )
  $request = [System.Net.HttpWebRequest]::Create($Url)
  $request.Method = 'POST'
  $request.ContentType = 'application/json'
  $request.Accept = $Accept
  $request.Timeout = $TimeoutSec * 1000
  $request.ReadWriteTimeout = $TimeoutSec * 1000
  $request.Headers.Add('anthropic-version', '2023-06-01')
  $payload = [System.Text.Encoding]::UTF8.GetBytes($Body)
  $request.ContentLength = $payload.Length
  $requestStream = $request.GetRequestStream()
  $requestStream.Write($payload, 0, $payload.Length)
  $requestStream.Close()
  $response = $request.GetResponse()
  $reader = New-Object System.IO.StreamReader($response.GetResponseStream())
  try {
    $text = $reader.ReadToEnd()
  } finally {
    $reader.Close()
    $response.Close()
  }
  return $text
}

function Invoke-LocalRuntimeMessagesStream {
  param(
    [string]$Url,
    [string]$Body,
    [int]$TimeoutSec = 120
  )
  $request = [System.Net.HttpWebRequest]::Create($Url)
  $request.Method = 'POST'
  $request.ContentType = 'application/json'
  $request.Accept = 'text/event-stream'
  $request.Timeout = $TimeoutSec * 1000
  $request.ReadWriteTimeout = $TimeoutSec * 1000
  $request.Headers.Add('anthropic-version', '2023-06-01')
  $payload = [System.Text.Encoding]::UTF8.GetBytes($Body)
  $request.ContentLength = $payload.Length
  $requestStream = $request.GetRequestStream()
  $requestStream.Write($payload, 0, $payload.Length)
  $requestStream.Close()
  $watch = [System.Diagnostics.Stopwatch]::StartNew()
  $response = $request.GetResponse()
  $reader = New-Object System.IO.StreamReader($response.GetResponseStream())
  $events = New-Object System.Collections.Generic.List[string]
  $textBuilder = New-Object System.Text.StringBuilder
  $firstDeltaMs = $null
  $lastDeltaMs = $null
  $deltaCount = 0
  $outputTokens = $null
  $currentEvent = ''
  $sawStop = $false
  try {
    while ($true) {
      $line = $reader.ReadLine()
      if ($null -eq $line) { break }
      if ($line.StartsWith('event: ')) {
        $currentEvent = $line.Substring(7).Trim()
        $events.Add($currentEvent)
        continue
      }
      if (-not $line.StartsWith('data: ')) { continue }
      $data = $line.Substring(6)
      if ($currentEvent -eq 'content_block_delta') {
        $parsed = $data | ConvertFrom-Json
        if ($null -ne $parsed.delta -and $parsed.delta.type -eq 'text_delta' -and -not [string]::IsNullOrEmpty($parsed.delta.text)) {
          [void]$textBuilder.Append($parsed.delta.text)
          $deltaCount++
          $nowMs = $watch.Elapsed.TotalMilliseconds
          if ($null -eq $firstDeltaMs) { $firstDeltaMs = $nowMs }
          $lastDeltaMs = $nowMs
        }
        continue
      }
      if ($currentEvent -eq 'message_delta') {
        $parsed = $data | ConvertFrom-Json
        if ($null -ne $parsed.usage -and $null -ne $parsed.usage.output_tokens) {
          $outputTokens = [int]$parsed.usage.output_tokens
        }
        continue
      }
      if ($currentEvent -eq 'message_stop') { $sawStop = $true; break }
      if ($currentEvent -eq 'error') { throw ('stream error event: ' + $data) }
    }
  } finally {
    $reader.Close()
    $response.Close()
    $watch.Stop()
  }
  $decodeSeconds = $null
  if ($null -ne $firstDeltaMs -and $null -ne $lastDeltaMs) {
    $decodeSeconds = [Math]::Max(($lastDeltaMs - $firstDeltaMs) / 1000.0, 0.001)
  }
  return [pscustomobject]@{
    Text             = $textBuilder.ToString()
    Events           = $events
    DeltaCount       = $deltaCount
    OutputTokens     = $outputTokens
    FirstDeltaMs     = $firstDeltaMs
    TotalMs          = $watch.Elapsed.TotalMilliseconds
    DecodeSeconds    = $decodeSeconds
    SawMessageStop   = $sawStop
  }
}

function Invoke-LocalRuntimeHealthCheck {
  param([string]$Url)
  try {
    $response = Invoke-WebRequest -Uri ($Url + '/health') -UseBasicParsing -TimeoutSec 10 -ErrorAction Stop
    $ok = $response.StatusCode -eq 200 -and $response.Content -match '"status"\s*:\s*"ok"'
    Add-LocalRuntimeCheck -Name 'health' -Passed $ok -Detail ('HTTP {0} {1}' -f $response.StatusCode, $response.Content.Trim())
  } catch {
    Add-LocalRuntimeCheck -Name 'health' -Passed $false -Detail $_.Exception.Message
  }
}

function Invoke-LocalRuntimeOfflineSelfTest {
  Write-Host 'offline self-test (no network, no server)'

  $fixture = @"
HTTP/1.1 302 Found
X-Linked-Size: 491400032
X-Linked-ETag: "74a4da8c9fdbcd15bd1f6d01d621410d31c6fc00986f5eb687824e7b93d7a9db"
X-Repo-Commit: 9217f5db79a29953eb74d5343926648285ec7e67

HTTP/1.1 200 OK
Content-Length: 491400032
"@
  try {
    $info = Read-LocalRuntimeHuggingFaceHeaders -HeaderText $fixture
    $ok = $info.Size -eq 491400032 -and $info.Sha256 -eq '74a4da8c9fdbcd15bd1f6d01d621410d31c6fc00986f5eb687824e7b93d7a9db' -and $info.Commit -eq '9217f5db79a29953eb74d5343926648285ec7e67'
    Add-LocalRuntimeCheck -Name 'parse HuggingFace resolve headers' -Passed $ok -Detail ('size={0} sha={1} commit={2}' -f $info.Size, $info.Sha256, $info.Commit)
  } catch {
    Add-LocalRuntimeCheck -Name 'parse HuggingFace resolve headers' -Passed $false -Detail $_.Exception.Message
  }

  $loopbackOk = $false
  try {
    Assert-LocalRuntimeLoopbackUrl -Url 'http://127.0.0.1:8081' | Out-Null
    $loopbackOk = $true
  } catch {
    $loopbackOk = $false
  }
  Add-LocalRuntimeCheck -Name 'accept loopback URL' -Passed $loopbackOk

  $publicRefused = $false
  try { Assert-LocalRuntimeLoopbackUrl -Url 'http://10.1.2.3:8080' | Out-Null } catch { $publicRefused = $true }
  Add-LocalRuntimeCheck -Name 'refuse non-loopback URL' -Passed $publicRefused

  $livePortRefused = $false
  try { Assert-LocalRuntimeLoopbackUrl -Url 'http://127.0.0.1:5363' | Out-Null } catch { $livePortRefused = $true }
  Add-LocalRuntimeCheck -Name 'refuse live DSH web port 5363' -Passed $livePortRefused

  $privilegedRefused = $false
  try { Resolve-LocalRuntimeFreePort -Port 80 | Out-Null } catch { $privilegedRefused = $true }
  Add-LocalRuntimeCheck -Name 'refuse privileged port' -Passed $privilegedRefused

  $liveHomeRefused = $false
  try { Assert-LocalRuntimeSafePath -Path 'C:\Linhome\home\sessions' -What 'test' | Out-Null } catch { $liveHomeRefused = $true }
  Add-LocalRuntimeCheck -Name 'refuse live home path' -Passed $liveHomeRefused

  $preset = $script:LocalRuntimePresets['smoke']
  $presetOk = $preset.Sha256.Length -eq 64 -and $preset.Size -gt 0
  Add-LocalRuntimeCheck -Name 'pinned smoke preset' -Passed $presetOk -Detail ('{0} {1} bytes' -f $preset.File, $preset.Size)

  # Launcher plan path against a fake runtime tree: proves argv and loopback
  # wiring without executing anything.
  $tempRoot = Join-Path ([System.IO.Path]::GetTempPath()) ('lin-lr-selftest-' + [guid]::NewGuid().ToString('N').Substring(0, 8))
  try {
    $fakeRuntime = Join-Path (Join-Path (Join-Path $tempRoot 'runtime') 'test-cpu') 'llama-server.exe'
    New-Item -ItemType Directory -Path (Split-Path -Parent $fakeRuntime) -Force | Out-Null
    [System.IO.File]::WriteAllText($fakeRuntime, 'fake')
    $fakeModel = Join-Path $tempRoot 'fake.gguf'
    [System.IO.File]::WriteAllText($fakeModel, 'not-a-real-gguf')
    $output = & powershell.exe -NoProfile -ExecutionPolicy Bypass -File (Join-Path $PSScriptRoot 'Start-LocalRuntime.ps1') `
      -ModelPath $fakeModel -CacheRoot $tempRoot -ReleaseTag test -DryRun 2>&1 | Out-String
    $exitCode = $LASTEXITCODE
    $planned = $exitCode -eq 0 -and $output -match 'RESULT\s+:\s+DRY-RUN' -and $output -match '--host 127.0.0.1' -and $output -match '--jinja'
    Add-LocalRuntimeCheck -Name 'launcher dry-run plan' -Passed $planned -Detail ('exit={0}' -f $exitCode)
  } catch {
    Add-LocalRuntimeCheck -Name 'launcher dry-run plan' -Passed $false -Detail $_.Exception.Message
  } finally {
    if (Test-Path -LiteralPath $tempRoot) { Remove-Item -LiteralPath $tempRoot -Recurse -Force -ErrorAction SilentlyContinue }
  }

  $passed = @($script:CheckResults | Where-Object { $_.passed }).Count
  $total = $script:CheckResults.Count
  Write-Host ''
  Write-Host ('checks     : {0}/{1} passed' -f $passed, $total)
  Write-Host ('RESULT     : {0}' -f $(if ($passed -eq $total) { 'PASS' } else { 'FAIL' }))
  if ($passed -ne $total) { exit 1 }
  exit 0
}

if ($OfflineSelfTest) {
  try {
    Invoke-LocalRuntimeOfflineSelfTest
  } catch {
    Write-Error ('local-runtime self-test: {0}' -f $_.Exception.Message) -ErrorAction Continue
    exit 1
  }
}

$evidence = [ordered]@{
  schemaVersion = $script:LocalRuntimeSchemaVersion
  startedAtUtc  = (Get-Date).ToUniversalTime().ToString('o')
  prompt        = $Prompt
  maxTokens     = $MaxTokens
  server        = $null
  checks        = @()
  messages      = $null
  stream        = $null
  openai        = $null
  lin           = $null
  cacheBytes    = 0
}

try {
  $cache = Get-LocalRuntimeCacheRoot -Override $CacheRoot
  $cache = Initialize-LocalRuntimeDirectories -CacheRoot $cache
  $record = $null
  if (-not [string]::IsNullOrWhiteSpace($PidFile)) {
    if (-not (Test-Path -LiteralPath $PidFile)) { throw ('PID record does not exist: {0}' -f $PidFile) }
    $record = [System.IO.File]::ReadAllText($PidFile) | ConvertFrom-Json
  } elseif ([string]::IsNullOrWhiteSpace($BaseUrl)) {
    $record = Get-LocalRuntimeLatestRunRecord -RunRoot (Join-Path $cache 'run')
    if ($null -eq $record) { throw 'no running local runtime record found; start Start-LocalRuntime.ps1 or pass -BaseUrl' }
  }
  if ([string]::IsNullOrWhiteSpace($BaseUrl)) { $BaseUrl = [string](Get-LocalRuntimeProperty -Object $record -Name 'baseUrl') }
  $BaseUrl = Assert-LocalRuntimeLoopbackUrl -Url $BaseUrl
  if ([string]::IsNullOrWhiteSpace($ModelId)) {
    $ModelId = [string](Get-LocalRuntimeProperty -Object $record -Name 'alias' -Default 'local-model')
  }
  $evidence['server'] = $record

  Invoke-LocalRuntimeHealthCheck -Url $BaseUrl

  # 2. Model list
  try {
    $models = Invoke-RestMethod -Uri ($BaseUrl + '/v1/models') -Method Get -TimeoutSec 30 -UseBasicParsing
    $modelId = $null
    if ($null -ne $models.data -and $models.data.Count -gt 0) { $modelId = [string]$models.data[0].id }
    Add-LocalRuntimeCheck -Name 'GET /v1/models' -Passed ($null -ne $modelId -and $modelId.Length -gt 0) -Detail ('model id {0}' -f $modelId)
  } catch {
    Add-LocalRuntimeCheck -Name 'GET /v1/models' -Passed $false -Detail $_.Exception.Message
  }

  # 3. Non-streaming Messages wire
  $messagesBody = @{
    model      = $ModelId
    max_tokens = $MaxTokens
    system     = 'You are a concise assistant. Answer in one sentence.'
    messages   = @(@{ role = 'user'; content = $Prompt })
  } | ConvertTo-Json -Depth 6 -Compress
  try {
    $watch = [System.Diagnostics.Stopwatch]::StartNew()
    $raw = Invoke-LocalRuntimeJsonPost -Url ($BaseUrl + '/v1/messages') -Body $messagesBody -TimeoutSec $TimeoutSeconds
    $watch.Stop()
    $response = $raw | ConvertFrom-Json
    $text = ''
    if ($null -ne $response.content) {
      foreach ($block in $response.content) {
        if ($block.type -eq 'text') { $text += [string]$block.text }
      }
    }
    $outputTokens = 0
    if ($null -ne $response.usage -and $null -ne $response.usage.output_tokens) { $outputTokens = [int]$response.usage.output_tokens }
    $tokensPerSecond = $null
    if ($outputTokens -gt 0) { $tokensPerSecond = [Math]::Round($outputTokens / [Math]::Max($watch.Elapsed.TotalSeconds, 0.001), 2) }
    $evidence['messages'] = [ordered]@{
      type = [string]$response.type; model = [string]$response.model
      stopReason = [string](Get-LocalRuntimeProperty -Object $response -Name 'stop_reason')
      inputTokens = if ($null -ne $response.usage) { $response.usage.input_tokens } else { $null }
      outputTokens = $outputTokens; elapsedMs = [Math]::Round($watch.Elapsed.TotalMilliseconds, 1)
      tokensPerSecond = $tokensPerSecond; text = $text
    }
    $ok = $response.type -eq 'message' -and -not [string]::IsNullOrWhiteSpace($text)
    $detail = ('tokens={0} elapsed={1:N0}ms tok/s={2} text="{3}"' -f $outputTokens, $watch.Elapsed.TotalMilliseconds, $tokensPerSecond, ($text -replace "`r?`n", ' '))
    Add-LocalRuntimeCheck -Name 'POST /v1/messages (Anthropic wire)' -Passed $ok -Detail $detail
  } catch {
    Add-LocalRuntimeCheck -Name 'POST /v1/messages (Anthropic wire)' -Passed $false -Detail $_.Exception.Message
  }

  # 4. Streaming Messages wire
  if (-not $SkipStream) {
    $streamBody = @{
      model      = $ModelId
      max_tokens = $MaxTokens
      stream     = $true
      messages   = @(@{ role = 'user'; content = $Prompt })
    } | ConvertTo-Json -Depth 6 -Compress
    try {
      $stream = Invoke-LocalRuntimeMessagesStream -Url ($BaseUrl + '/v1/messages') -Body $streamBody -TimeoutSec $TimeoutSeconds
      $decodeTokPerSecond = $null
      if ($null -ne $stream.DecodeSeconds -and $stream.DeltaCount -gt 0) {
        $decodeTokPerSecond = [Math]::Round($stream.DeltaCount / $stream.DecodeSeconds, 2)
      }
      $evidence['stream'] = [ordered]@{
        events = @($stream.Events | Select-Object -Unique)
        deltas = $stream.DeltaCount; outputTokens = $stream.OutputTokens
        ttftMs = $stream.FirstDeltaMs; totalMs = [Math]::Round($stream.TotalMs, 1)
        decodeTokensPerSecond = $decodeTokPerSecond
        text = $stream.Text
      }
      $ok = $stream.SawMessageStop -and -not [string]::IsNullOrWhiteSpace($stream.Text)
      $detail = ('events={0} deltas={1} ttft={2:N0}ms decode={3} tok/s text="{4}"' -f (($stream.Events | Select-Object -Unique) -join ','), $stream.DeltaCount, $stream.FirstDeltaMs, $decodeTokPerSecond, ($stream.Text -replace "`r?`n", ' '))
      Add-LocalRuntimeCheck -Name 'streaming /v1/messages (SSE)' -Passed $ok -Detail $detail
    } catch {
      Add-LocalRuntimeCheck -Name 'streaming /v1/messages (SSE)' -Passed $false -Detail $_.Exception.Message
    }
  }

  # 5. OpenAI-compatible wire (the bench/other clients path)
  if (-not $SkipOpenAI) {
    $openaiBody = @{
      model      = $ModelId
      max_tokens = $MaxTokens
      messages   = @(@{ role = 'user'; content = $Prompt })
    } | ConvertTo-Json -Depth 6 -Compress
    try {
      $openai = Invoke-RestMethod -Uri ($BaseUrl + '/v1/chat/completions') -Method Post -Body $openaiBody -ContentType 'application/json' -TimeoutSec $TimeoutSeconds -UseBasicParsing
      $content = ''
      if ($null -ne $openai.choices -and $openai.choices.Count -gt 0) { $content = [string]$openai.choices[0].message.content }
      $evidence['openai'] = [ordered]@{ content = $content; usage = $openai.usage }
      Add-LocalRuntimeCheck -Name 'POST /v1/chat/completions (OpenAI wire)' -Passed (-not [string]::IsNullOrWhiteSpace($content)) -Detail ('content="{0}"' -f ($content -replace "`r?`n", ' '))
    } catch {
      Add-LocalRuntimeCheck -Name 'POST /v1/chat/completions (OpenAI wire)' -Passed $false -Detail $_.Exception.Message
    }
  }

  # 6. Optional real `lin chat` turn against the local server.
  if (-not [string]::IsNullOrWhiteSpace($LinExe)) {
    try {
      $linExePath = [System.IO.Path]::GetFullPath($LinExe)
      if (-not (Test-Path -LiteralPath $linExePath)) { throw ('lin executable not found: {0}' -f $linExePath) }
      if ([string]::IsNullOrWhiteSpace($LinHome)) {
        $LinHome = Join-Path (Get-LocalRuntimeRepoRoot) ('tmp-home/local-runtime/lin-home-' + (Get-Date).ToString('yyyyMMdd-HHmmss'))
      }
      $LinHome = Assert-LocalRuntimeSafePath -Path $LinHome -What 'lin workshop home'
      # Prove the loopback no-key path: clear the inherited key for the child so
      # no real credential (and no spend) can be involved.
      $previousKey = $env:DEEPSEEK_API_KEY
      try {
        $env:DEEPSEEK_API_KEY = ''
        $watch = [System.Diagnostics.Stopwatch]::StartNew()
        $linOutput = & $linExePath chat --base-url $BaseUrl --model $ModelId --effort off `
          --max-tokens $MaxTokens --max-turns 1 --headless --home $LinHome `
          --permission-preset read-only --json 'Say hello in one short sentence.' 2>&1 | Out-String
        $watch.Stop()
      } finally {
        if ($null -eq $previousKey) { Remove-Item Env:DEEPSEEK_API_KEY -ErrorAction SilentlyContinue } else { $env:DEEPSEEK_API_KEY = $previousKey }
      }
      $linExit = $LASTEXITCODE
      $evidence['lin'] = [ordered]@{ exitCode = $linExit; elapsedMs = [Math]::Round($watch.Elapsed.TotalMilliseconds, 1); output = $linOutput.Trim() }
      Add-LocalRuntimeCheck -Name 'lin chat turn against local runtime' -Passed ($linExit -eq 0) -Detail ('exit={0} elapsed={1:N0}ms' -f $linExit, $watch.Elapsed.TotalMilliseconds)
    } catch {
      Add-LocalRuntimeCheck -Name 'lin chat turn against local runtime' -Passed $false -Detail $_.Exception.Message
    }
  }

  $evidence['checks'] = $script:CheckResults.ToArray()
  $evidence['cacheBytes'] = Get-LocalRuntimeCacheUsage -CacheRoot $cache
  $evidence['finishedAtUtc'] = (Get-Date).ToUniversalTime().ToString('o')
  if ([string]::IsNullOrWhiteSpace($EvidencePath)) {
    $EvidencePath = Join-Path (Join-Path $cache 'run') ('evidence-' + (Get-Date).ToUniversalTime().ToString('yyyyMMdd-HHmmss') + '.json')
  }
  [System.IO.File]::WriteAllText([System.IO.Path]::GetFullPath($EvidencePath), ($evidence | ConvertTo-Json -Depth 10), (New-Object System.Text.UTF8Encoding($false)))

  $passed = @($script:CheckResults | Where-Object { $_.passed }).Count
  $total = $script:CheckResults.Count
  Write-Host ''
  Write-Host ('base URL   : {0}' -f $BaseUrl)
  Write-Host ('checks     : {0}/{1} passed' -f $passed, $total)
  Write-Host ('cache      : {0}' -f (Format-LocalRuntimeBytes -Bytes $evidence['cacheBytes']))
  Write-Host ('EVIDENCE   : {0}' -f $EvidencePath)
  Write-Host ('RESULT     : {0}' -f $(if ($passed -eq $total -and $total -gt 0) { 'PASS' } else { 'FAIL' }))
  if ($Json) { Write-LocalRuntimeJson -Object $evidence }
  if ($passed -ne $total -or $total -eq 0) { exit 1 }
  exit 0
} catch {
  Write-Error ('local-runtime test: {0} at {1}' -f $_.Exception.Message, $_.ScriptStackTrace) -ErrorAction Continue
  switch -Regex ($_.Exception.Message) {
    'refusing|live home' { exit 4 }
    'no running local runtime|does not exist' { exit 3 }
    default { exit 1 }
  }
}
