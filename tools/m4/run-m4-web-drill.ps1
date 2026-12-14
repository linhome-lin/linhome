# M4 web drill: the SHIPPED DSH web server against an ISOLATED temp home.
#
# Proves, end-to-end below the browser, that the installed `dsh web` server can
# boot on a throwaway home (no live profile, no credentials, no model call) and
# serve the shipped SessionController read API over HTTP for a session written
# by `lin` (M1/M2/M3 Go writer) -- with a native DSH-written journal copied from
# the live home as the control.
#
# What the drill does (all offline, one process tree it owns and kills):
#
#   1. safety snapshot  recorder-only read of the live home (file hashes), the
#                       live 5363 listener, and the live node processes;
#   2. build            go build ./cmd/lin + ./cmd/linmock in tools/lin;
#   3. lin session      `lin chat` against the loopback mock writes a fresh v4
#                       journal; `lin journal verify/inspect` validate it;
#   4. temp home        <WorkRoot>\home is a brand-new DSH home; the lin journal
#                       is copied into its sessions/ root together with one
#                       complete native DSH journal copied READ-ONLY from the
#                       live sessions root;
#   5. server           C:\Linhome\runtime\node.exe ...\apps\cli\lib\bin.js web
#                       --host 127.0.0.1 --port 0 --no-open
#                       with DSH_HOME=<temp>\home, DSH_PROFILE_DIR=<temp>\home\profiles\web,
#                       every inherited DSH_*/credential env var scrubbed. The
#                       printed token URL is parsed from stdout;
#   6. HTTP drill       GET /?token=.... (303 + browser v1 Cookie),
#                       GET /connect?token=... (302 + API v2 Cookie),
#                       POST /api/session/list | session/projections |
#                       session/state | session/events for the lin session and
#                       the control session (exact browser-auth contract, see
#                       docs/M4-WEB-DRILL.md);
#   7. kill             the server tree is killed by PID, the port must close,
#                       and the live 5363 listener/home hashes must be unchanged;
#   8. evidence         <WorkRoot>\evidence.txt + raw request/response traces in
#                       <WorkRoot>\evidence\.
#
# Safety contract:
#   - the live home C:\Linhome\home is only ever READ (hashes, Copy-Item source);
#   - nothing under the live home is written, no live process is signalled or
#     restarted, port 5363 is never used (asserted);
#   - the drill's own home and every artifact live under -WorkRoot inside this
#     repository checkout (asserted), ignored by git (`/tmp-home/`);
#   - no provider API is contacted: the lin turn talks to a loopback linmock,
#     and the isolated DSH home holds no provider credential, so the read API
#     below cannot start a model call. No model turn is sent.
#
# Usage (PowerShell 5.1 or 7):
#   powershell -File tools/m4/run-m4-web-drill.ps1
#   powershell -File tools/m4/run-m4-web-drill.ps1 -KeepArtifacts -WorkRoot D:\Lin_projects\worktrees\lin-m4\tmp-home\run-manual
#   powershell -File tools/m4/run-m4-web-drill.ps1 -LinJournal <session.v4.jsonl.zstd> -ControlJournal <...>
#   powershell -File tools/m4/run-m4-web-drill.ps1 -LinJournal <soaked journal> `
#        -ExpectedTitle "..." -ExpectedProvider local-llama-cpp -ExpectedModel qwen2.5-1.5b `
#        -ExpectedEffort off
#
# Exit 0 only when every check passed. The temp root is kept for inspection;
# pass -CleanWorkRoot to remove it after the evidence path is printed.

[CmdletBinding()]
param(
    # Temp root under the checkout. Empty selects <repo>\tmp-home\run-<timestamp>.
    [string]$WorkRoot = '',
    [string]$DshApp = $(if ($env:DSH_APP) { $env:DSH_APP } else { 'C:\Linhome\app' }),
    [string]$NodePath = $env:LINHOME_NODE,
    # Live install (read-only): home and its sessions root.
    [string]$LiveHome = 'C:\Linhome\home',
    [string]$LiveSessions = '',
    # Optional pre-generated `lin chat` journal (or any v4 journal lin can read).
    [string]$LinJournal = '',
    # Optional prepared home (for example an M17 content-restored home) copied
    # into the throwaway temp home before the server boots. profiles/ and
    # .credentials.yaml are never copied: the boot must create a fresh isolated
    # profile/credential record. Requires -LinJournal.
    [string]$PreparedHome = '',
    # Expectations for a supplied -LinJournal: the projection title, header agent
    # preset, and the model picker's provider/model/effort. The drill cannot derive
    # them from its own prompt when it did not generate the journal. Omitted values
    # fall back to presence-only checks (non-empty title/provider/model).
    [string]$ExpectedTitle = '',
    [string]$ExpectedAgentPreset = '',
    [string]$ExpectedProvider = '',
    [string]$ExpectedModel = '',
    [string]$ExpectedEffort = '',
    # Expected permission-badge preset for a supplied -LinJournal. Omitted means:
    # pin the drill-generated default (workspace-write) for a fresh lin session,
    # and accept any shipped preset for a supplied journal (a real DSH session
    # legitimately ran with danger-full-access; its durable rows must not be
    # rewritten for the drill).
    [string]$ExpectedPermission = '',
    # Optional native DSH journal to use as the control instead of auto-picking
    # the smallest complete candidate under the live sessions root.
    [string]$ControlJournal = '',
    # Listen port; 0 asks the OS. 5363 is refused (the live server's port).
    [int]$Port = 0,
    [int]$TimeoutSeconds = 180,
    # Remove the temp root after the evidence is printed.
    [switch]$CleanWorkRoot
)

$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'
$script:RepoRoot = (Resolve-Path (Join-Path $PSScriptRoot '..\..')).Path
$script:LinDir = Join-Path $script:RepoRoot 'tools\lin'
$script:Log = [System.Text.StringBuilder]::new()
$script:Checks = @()
$script:EvidenceDir = ''
# Process handles are kept under names that cannot collide (case-insensitively)
# with the script's local variables.
$script:ServerProcess = $null
$script:ServerPid = 0
$script:MockProcess = $null
$script:SavedEnv = @{}
$script:CurlExe = $null
$script:Utf8NoBom = New-Object System.Text.UTF8Encoding($false)

# ---------------------------------------------------------------------------
# evidence + check plumbing
# ---------------------------------------------------------------------------

function Record([string]$Text) {
    [void]$script:Log.AppendLine($Text)
    Write-Host $Text
}

function Step([string]$Title) {
    Record ''
    Record ('=' * 78)
    Record "== $Title"
    Record ('=' * 78)
}

function Check([string]$Label, [bool]$Ok, [string]$Detail = '') {
    $script:Checks += [pscustomobject]@{ Label = $Label; Ok = $Ok; Detail = $Detail }
    if ($Ok) {
        Record "PASS  $Label"
    } else {
        Record "FAIL  $Label  $Detail"
        throw "check failed: $Label $Detail"
    }
}

function Assert-Contains([string]$Label, [string]$Text, [string]$Want) {
    Check $Label ($Text -like "*$Want*") "expected to find '$Want' in: $(Format-Tail $Text 6)"
}

function Format-Tail([string]$Text, [int]$Lines = 14) {
    $split = @($Text -split "`r?`n" | Where-Object { $_ -ne '' })
    if ($split.Count -le $Lines) { return ($split -join "`n") }
    return (($split | Select-Object -Last $Lines) -join "`n")
}

function Write-Utf8([string]$Path, [string]$Text) {
    $dir = Split-Path -Parent $Path
    if ($dir -and -not (Test-Path $dir)) { New-Item -ItemType Directory -Force -Path $dir | Out-Null }
    [System.IO.File]::WriteAllText($Path, $Text, $script:Utf8NoBom)
}

function Write-EvidenceFile([string]$Name, [string]$Text) {
    Write-Utf8 (Join-Path $script:EvidenceDir $Name) $Text
}

# Reading a possibly-empty file must yield '' rather than $null: Get-Content -Raw
# emits no object for an empty file, and a cast around that emits nothing too.
# Get-Content (unlike [System.IO.File]::ReadAllText) can read the redirected
# stdout/stderr log while the child process keeps it open.
function Read-TextFile([string]$Path) {
    if (-not (Test-Path -LiteralPath $Path)) { return '' }
    $text = Get-Content -LiteralPath $Path -Raw -ErrorAction SilentlyContinue
    if ($null -eq $text) { return '' }
    return [string]$text
}

function Invoke-Captured([string]$FilePath, [string[]]$Arguments, [string]$LogName) {
    $output = & $FilePath @Arguments 2>&1 | Out-String
    $exit = $LASTEXITCODE
    if ($LogName) {
        Record "--- $LogName (exit $exit) ---"
        Record (Format-Tail $output 20)
    }
    return [pscustomobject]@{ Output = $output; ExitCode = $exit }
}

function Get-Sha256([string]$Path) {
    if (-not (Test-Path $Path)) { return '' }
    return (Get-FileHash -Algorithm SHA256 -LiteralPath $Path).Hash
}

function Get-FileStat([string]$Path) {
    if (-not (Test-Path $Path)) { return 'missing' }
    $item = Get-Item -LiteralPath $Path
    return ('{0} bytes, mtime {1:o}' -f $item.Length, $item.LastWriteTimeUtc)
}

# ---------------------------------------------------------------------------
# paths, environment, processes
# ---------------------------------------------------------------------------

function Assert-PathUnder([string]$Child, [string]$Parent, [string]$What) {
    $childFull = [System.IO.Path]::GetFullPath($Child).TrimEnd('\')
    $parentFull = [System.IO.Path]::GetFullPath($Parent).TrimEnd('\')
    $ok = $childFull.Equals($parentFull, [System.StringComparison]::OrdinalIgnoreCase) -or
        $childFull.StartsWith($parentFull + '\', [System.StringComparison]::OrdinalIgnoreCase)
    Check "$What stays under $parentFull" $ok "got $childFull"
}

function Save-DshEnvironment {
    # Snapshot every DSH_* / provider-credential variable so the child process can
    # start scrubbed and the parent shell can be restored.
    $script:SavedEnv = @{}
    $names = @(Get-ChildItem Env: | Where-Object { $_.Name -like 'DSH_*' -or $_.Name -match '(?i)^(DEEPSEEK|ANTHROPIC|OPENAI|GEMINI).*' -or $_.Name -match '(?i)_API_KEY$|_API_TOKEN$' } | Select-Object -ExpandProperty Name)
    foreach ($name in $names) {
        $script:SavedEnv[$name] = [Environment]::GetEnvironmentVariable($name, 'Process')
        Remove-Item ("Env:" + $name) -ErrorAction SilentlyContinue
    }
    Record "env: scrubbed $($names.Count) inherited DSH_*/credential variable(s) for the test subject"
}

function Restore-DshEnvironment {
    foreach ($name in @($script:SavedEnv.Keys)) {
        [Environment]::SetEnvironmentVariable($name, $script:SavedEnv[$name], 'Process')
    }
    $script:SavedEnv = @{}
}

function Set-DshEnvironment([string]$TempDshHome) {
    [Environment]::SetEnvironmentVariable('DSH_HOME', $TempDshHome, 'Process')
    [Environment]::SetEnvironmentVariable('DSH_PROFILE_DIR', (Join-Path $TempDshHome 'profiles\web'), 'Process')
    [Environment]::SetEnvironmentVariable('DSH_TELEMETRY_DISABLED', '1', 'Process')
}

function Get-ProcessTreePids([int]$RootProcessId) {
    $all = @(Get-CimInstance Win32_Process -ErrorAction SilentlyContinue | Select-Object ProcessId, ParentProcessId)
    $byParent = @{}
    foreach ($process in $all) {
        $key = [string]$process.ParentProcessId
        if (-not $byParent.ContainsKey($key)) { $byParent[$key] = @() }
        $byParent[$key] += [int]$process.ProcessId
    }
    $pids = @()
    $queue = @($RootProcessId)
    while ($queue.Count -gt 0) {
        $current = $queue[0]
        $queue = @($queue | Select-Object -Skip 1)
        if (@($pids) -contains $current) { continue }
        $pids += $current
        if ($byParent.ContainsKey([string]$current)) { $queue += @($byParent[[string]$current]) }
    }
    return @($pids)
}

function Stop-ProcessTree([int]$RootProcessId, [string]$What) {
    $pids = @(Get-ProcessTreePids $RootProcessId)
    Record ("kill: {0} tree pids: {1}" -f $What, ($pids -join ','))
    foreach ($processId in $pids) {
        if ($processId -eq 21468) { throw 'refusing to kill the live DSH process 21468' }
    }
    & taskkill /PID $RootProcessId /T /F 2>&1 | Out-String | ForEach-Object { Record ("kill: " + (Format-Tail $_ 4)) }
    $deadline = (Get-Date).AddSeconds(15)
    while ((Get-Date) -lt $deadline) {
        $alive = @($pids | Where-Object { Get-Process -Id $_ -ErrorAction SilentlyContinue })
        if ($alive.Count -eq 0) { return }
        Start-Sleep -Milliseconds 200
    }
    throw ("{0} tree still alive after taskkill: {1}" -f $What, (($pids | Where-Object { Get-Process -Id $_ -ErrorAction SilentlyContinue }) -join ','))
}

function Wait-PortClosed([int]$PortNumber, [int]$TimeoutMs = 15000) {
    $deadline = (Get-Date).AddMilliseconds($TimeoutMs)
    while ((Get-Date) -lt $deadline) {
        $listener = @(Get-NetTCPConnection -LocalPort $PortNumber -State Listen -ErrorAction SilentlyContinue)
        if ($listener.Count -eq 0) { return $true }
        Start-Sleep -Milliseconds 200
    }
    return $false
}

function Get-WebNodeProcesses {
    return @(Get-CimInstance Win32_Process -Filter "Name = 'node.exe'" -ErrorAction SilentlyContinue |
        Where-Object { $_.CommandLine -like '*apps\cli\lib\bin.js web*' -or $_.CommandLine -like '*apps/cli/lib/bin.js web*' })
}

# ---------------------------------------------------------------------------
# linmock / lin
# ---------------------------------------------------------------------------

function Start-LinMock([string]$Script) {
    $outFile = Join-Path $script:EvidenceDir 'linmock.out.log'
    $errFile = Join-Path $script:EvidenceDir 'linmock.err.log'
    $mockExe = Join-Path $script:LinDir 'linmock.exe'
    $process = Start-Process -FilePath $mockExe -ArgumentList @('-script', $Script) -PassThru -WindowStyle Hidden `
        -RedirectStandardOutput $outFile -RedirectStandardError $errFile
    $script:MockProcess = $process
    $url = $null
    for ($attempt = 0; $attempt -lt 150; $attempt++) {
        Start-Sleep -Milliseconds 100
        if (Test-Path $outFile) {
            $match = Select-String -Path $outFile -Pattern '^MOCK_URL=(.+)$' -ErrorAction SilentlyContinue | Select-Object -First 1
            if ($match) { $url = $match.Matches[0].Groups[1].Value.Trim(); break }
        }
        if ($process.HasExited) { break }
    }
    if (-not $url) {
        $stderr = Read-TextFile $errFile
        throw "linmock ($Script) did not start: $stderr"
    }
    Record "linmock ($Script) listening at $url (pid $($process.Id))"
    return [pscustomobject]@{ Process = $process; Url = $url; OutFile = $outFile; ErrFile = $errFile }
}

function Stop-LinMock {
    if ($script:MockProcess -and -not $script:MockProcess.HasExited) {
        & taskkill /PID $script:MockProcess.Id /T /F 2>&1 | Out-Null
    }
    $script:MockProcess = $null
}

function Invoke-Lin([string[]]$Arguments, [string]$LogName) {
    return Invoke-Captured (Join-Path $script:LinDir 'lin.exe') $Arguments $LogName
}

function Get-JournalEntries([string]$SessionsRoot) {
    if (-not (Test-Path $SessionsRoot)) { return @() }
    return @(Get-ChildItem $SessionsRoot -Recurse -File -Filter 'session.v4.jsonl.zstd' | Sort-Object Length)
}

function Get-SeqCount([string]$VerifyOutput) {
    $match = [regex]::Match($VerifyOutput, 'seq-contiguity:\s+ok 0\.\.(\d+)')
    if (-not $match.Success) { return -1 }
    return [long]$match.Groups[1].Value + 1
}

function Get-LastSeq([string]$VerifyOutput) {
    $match = [regex]::Match($VerifyOutput, 'seq-contiguity:\s+ok 0\.\.(\d+)')
    if (-not $match.Success) { return -1 }
    return [long]$match.Groups[1].Value
}

function Invoke-LinInspect([string]$JournalPath) {
    $inspect = Invoke-Lin @('journal', 'inspect', $JournalPath, '--json') 'lin journal inspect --json'
    Check "lin journal inspect exits 0 ($([System.IO.Path]::GetFileName((Split-Path -Parent $JournalPath))))" ($inspect.ExitCode -eq 0)
    return ($inspect.Output | ConvertFrom-Json)
}

# ---------------------------------------------------------------------------
# HTTP helpers (the browser-auth contract + the session-controller Remote API)
# ---------------------------------------------------------------------------

function Invoke-Http {
    [CmdletBinding()]
    param(
        [Parameter(Mandatory = $true)][string]$Label,
        [Parameter(Mandatory = $true)][string]$Path,
        [string[]]$ExtraArgs = @(),
        [string]$CookieJar = '',
        [switch]$SaveCookieJar
    )
    $headersFile = Join-Path $script:EvidenceDir ("http-$Label.headers.txt")
    $bodyFile = Join-Path $script:EvidenceDir ("http-$Label.body")
    Remove-Item $headersFile, $bodyFile -ErrorAction SilentlyContinue
    $curlArgs = @('-s', '--max-time', '90', '-D', $headersFile, '-o', $bodyFile)
    if ($CookieJar) { $curlArgs += @('-b', $CookieJar) }
    if ($SaveCookieJar) { $curlArgs += @('-c', $CookieJar) }
    $curlArgs += $ExtraArgs
    $curlArgs += ($script:BaseUrl + $Path)
    $stderr = & $script:CurlExe @curlArgs 2>&1 | Out-String
    $exit = $LASTEXITCODE
    $headers = Read-TextFile $headersFile
    $body = Read-TextFile $bodyFile
    $status = 0
    $statusMatch = [regex]::Match($headers, '(?m)^HTTP/\S+\s+(\d{3})')
    if ($statusMatch.Success) { $status = [int]$statusMatch.Groups[1].Value }
    if ($exit -ne 0) { throw "curl failed ($Label) exit $exit stderr: $(Format-Tail $stderr 6)" }
    return [pscustomobject]@{
        Label = $Label; Status = $status; Headers = $headers; Body = $body
        BodyFile = $bodyFile; HeadersFile = $headersFile
    }
}

function New-RpcEnvelopeFile([string]$Label, [string]$Endpoint, [hashtable]$RpcArgs) {
    $rpcId = [guid]::NewGuid().ToString()
    $envelope = @{
        type = 'client-request'; rpcId = $rpcId; method = $Endpoint
        payload = @{ args = $RpcArgs }
    }
    $json = $envelope | ConvertTo-Json -Depth 16 -Compress
    $path = Join-Path $script:EvidenceDir ("rpc-$Label.req.json")
    Write-Utf8 $path $json
    return [pscustomobject]@{ RpcId = $rpcId; Path = $path; Json = $json }
}

function Invoke-Rpc([string]$Label, [string]$Endpoint, [hashtable]$RpcArgs, [string]$CookieJar = '') {
    if (-not $CookieJar) { $CookieJar = $script:BrowserJar }
    $request = New-RpcEnvelopeFile $Label $Endpoint $RpcArgs
    $response = Invoke-Http -Label "rpc-$Label" -Path ("/api/" + $Endpoint) -CookieJar $CookieJar -ExtraArgs @(
        '-X', 'POST', '-H', 'content-type: application/json', '--data-binary', ('@' + $request.Path)
    )
    Write-Utf8 (Join-Path $script:EvidenceDir ("rpc-$Label.resp.json")) $response.Body
    if ($response.Status -ne 200) {
        throw "RPC $Endpoint ($Label) returned HTTP $($response.Status): $(Format-Tail $response.Body 4)"
    }
    $parsed = $response.Body | ConvertFrom-Json
    if ($parsed.type -ne 'server-response') { throw "RPC ${Endpoint}: response is not a server-response envelope" }
    if ($parsed.rpcId -ne $request.RpcId) { throw "RPC ${Endpoint}: rpcId mismatch" }
    Record ("rpc  {0,-30} HTTP {1}  ok={2}" -f $Endpoint, $response.Status, $parsed.result.ok)
    return $parsed
}

function Get-RpcValue($RpcResult, [string]$What) {
    if ($RpcResult.result.ok -ne $true) {
        throw ("{0} failed: {1}: {2}" -f $What, $RpcResult.result.error.code, $RpcResult.result.error.message)
    }
    return $RpcResult.result.value
}

# ---------------------------------------------------------------------------
# main
# ---------------------------------------------------------------------------

$exitCode = 1
try {
    # ----- paths and safety preconditions ------------------------------------
    Step 'safety preconditions'
    $workRootExplicit = [bool]$WorkRoot
    if (-not $WorkRoot) {
        $WorkRoot = Join-Path $script:RepoRoot ('tmp-home\run-' + (Get-Date -Format 'yyyyMMdd-HHmmss'))
    }
    $WorkRoot = [System.IO.Path]::GetFullPath($WorkRoot)
    $repoRootFull = [System.IO.Path]::GetFullPath($script:RepoRoot)
    Assert-PathUnder $WorkRoot $repoRootFull 'temp work root'
    Check 'the temp work root is strictly inside the checkout (never the checkout root)' (
        -not $WorkRoot.TrimEnd('\').Equals($repoRootFull.TrimEnd('\'), [System.StringComparison]::OrdinalIgnoreCase)
    ) $WorkRoot
    $liveHomeFull = [System.IO.Path]::GetFullPath($LiveHome)
    if ($WorkRoot.Equals($liveHomeFull, [System.StringComparison]::OrdinalIgnoreCase) -or
        $WorkRoot.StartsWith($liveHomeFull + '\', [System.StringComparison]::OrdinalIgnoreCase)) {
        throw "refusing a work root inside the live home: $WorkRoot"
    }
    if ($Port -eq 5363) { throw 'refusing port 5363 (the live DSH web port)' }
    if (-not (Test-Path (Join-Path $DshApp 'apps\cli\lib\bin.js'))) { throw "not a DSH install: $DshApp" }
    if (-not (Test-Path (Join-Path $script:LinDir 'go.mod'))) { throw "tools\lin not found under $($script:RepoRoot)" }
    if (Test-Path $WorkRoot) {
        $existing = @(Get-ChildItem -LiteralPath $WorkRoot -Force -ErrorAction SilentlyContinue)
        if ($existing.Count -gt 0) {
            if (-not $CleanWorkRoot) {
                throw "work root is not empty: $WorkRoot (pass -CleanWorkRoot to replace it, or choose a new -WorkRoot)"
            }
            Remove-Item -Recurse -Force $WorkRoot
        }
    }
    if (-not $NodePath) {
        $candidates = @()
        if ($env:OS -eq 'Windows_NT') { $candidates += 'C:\Linhome\runtime\node.exe' }
        $candidates += 'node'
        foreach ($candidate in $candidates) {
            $command = Get-Command $candidate -ErrorAction SilentlyContinue
            if ($command) { $NodePath = $command.Source; break }
        }
    }
    if (-not $NodePath) { throw 'node runtime not found; pass -NodePath or set LINHOME_NODE' }
    $curlCommand = Get-Command 'curl.exe' -ErrorAction SilentlyContinue
    if (-not $curlCommand) { throw 'curl.exe not found on PATH' }
    $script:CurlExe = $curlCommand.Source
    if (-not $LiveSessions) { $LiveSessions = Join-Path $LiveHome 'sessions' }
    $LiveSessions = $LiveSessions.TrimEnd('\')
    $tempHome = Join-Path $WorkRoot 'home'
    $linHome = Join-Path $WorkRoot 'lin-workshop'
    $script:EvidenceDir = Join-Path $WorkRoot 'evidence'
    New-Item -ItemType Directory -Force -Path $tempHome, (Join-Path $tempHome 'sessions'), $linHome, $script:EvidenceDir | Out-Null
    Record "repo:        $($script:RepoRoot)"
    Record "DSH app:     $DshApp"
    Record "DSH node:    $NodePath"
    Record "work root:   $WorkRoot"
    Record "temp home:   $tempHome"
    Record "live home:   $liveHomeFull (read-only)"
    Record "curl:        $($script:CurlExe)"

    # ----- live installation snapshot (read-only) --------------------------
    Step 'live installation snapshot (read-only)'
    $liveListenerBefore = @(Get-NetTCPConnection -LocalPort 5363 -State Listen -ErrorAction SilentlyContinue)
    $liveListenerPidBefore = if ($liveListenerBefore.Count -eq 1) { [int]$liveListenerBefore[0].OwningProcess } else { 0 }
    $liveListenerProcessBefore = if ($liveListenerPidBefore) { Get-Process -Id $liveListenerPidBefore -ErrorAction SilentlyContinue } else { $null }
    Record ("live 5363 listener: " + $(if ($liveListenerBefore.Count -eq 1) { "pid $liveListenerPidBefore on $($liveListenerBefore[0].LocalAddress)" } else { "none" }))
    $liveHashFiles = @(
        (Join-Path $liveHomeFull '.credentials.yaml'),
        (Join-Path $liveHomeFull 'AGENTS.md'),
        (Join-Path $liveHomeFull 'profiles\web\package.json'),
        (Join-Path $liveHomeFull 'profiles\web\cordis.patch.yml')
    )
    $liveHashesBefore = @{}
    foreach ($path in $liveHashFiles) {
        $liveHashesBefore[$path] = Get-Sha256 $path
        Record ("live hash  {0}  {1}" -f (Get-Sha256 $path), $path)
    }
    $liveSessionFilesBefore = @(Get-ChildItem $liveSessions -Recurse -File -ErrorAction SilentlyContinue)
    $liveSessionsFingerprintBefore = [pscustomobject]@{
        count = $liveSessionFilesBefore.Count
        bytes = [long](($liveSessionFilesBefore | Measure-Object Length -Sum).Sum)
        latest = if ($liveSessionFilesBefore.Count -gt 0) { (($liveSessionFilesBefore | Sort-Object LastWriteTime | Select-Object -Last 1).LastWriteTime).ToString('o') } else { '' }
    }
    Record ("live sessions before: {0} file(s), {1} bytes, latest write {2}" -f $liveSessionsFingerprintBefore.count, $liveSessionsFingerprintBefore.bytes, $liveSessionsFingerprintBefore.latest)
    $webNodesBefore = @(Get-WebNodeProcesses)
    Record ("live web node process(es) before: " + (($webNodesBefore | ForEach-Object { $_.ProcessId }) -join ','))
    Check 'the drill is not running as the live DSH process tree' ($liveListenerPidBefore -ne $PID) "live pid $liveListenerPidBefore"

    # ----- build the Go writer ---------------------------------------------
    Step 'build: go build lin.exe + linmock.exe'
    Push-Location $script:LinDir
    try {
        $buildLin = Invoke-Captured 'go' @('build', '-o', 'lin.exe', './cmd/lin') 'go build ./cmd/lin'
        Check 'go build ./cmd/lin' ($buildLin.ExitCode -eq 0)
        $buildMock = Invoke-Captured 'go' @('build', '-o', 'linmock.exe', './cmd/linmock') 'go build ./cmd/linmock'
        Check 'go build ./cmd/linmock' ($buildMock.ExitCode -eq 0)
    } finally {
        Pop-Location
    }
    Check 'lin.exe exists' (Test-Path (Join-Path $script:LinDir 'lin.exe'))
    Check 'linmock.exe exists' (Test-Path (Join-Path $script:LinDir 'linmock.exe'))

    # ----- generate the lin session (mock model, loopback only) ------------
    Step 'lin: a fresh session written by the lin Go writer'
    $linPrompt = 'Run the read-only shell smoke marker and report it.'
    $linSessionId = 'session-m4-web-drill'
    $linJournalSource = ''
    if ($LinJournal) {
        $linJournalSource = (Resolve-Path -LiteralPath $LinJournal).Path
        Check 'supplied lin journal exists' (Test-Path $linJournalSource)
    } else {
        $mockServer = Start-LinMock 'tool-then-text'
        $originalDeepseekKey = [Environment]::GetEnvironmentVariable('DEEPSEEK_API_KEY', 'Process')
        try {
            # Dummy value for the loopback mock only; never a real credential.
            [Environment]::SetEnvironmentVariable('DEEPSEEK_API_KEY', 'offline-m4-mock-key', 'Process')
            $chat = Invoke-Lin @(
                'chat', '--headless', '--json', '--home', $linHome, '--base-url', $mockServer.Url,
                '--session-id', $linSessionId, '--max-turns', '4', $linPrompt
            ) 'lin chat (mock endpoint)'
        } finally {
            [Environment]::SetEnvironmentVariable('DEEPSEEK_API_KEY', $originalDeepseekKey, 'Process')
            Stop-LinMock
        }
        Check 'lin chat completed one mock turn (exit 0)' ($chat.ExitCode -eq 0)
        Assert-Contains 'lin projection carries the shell marker' $chat.Output 'LIN_M2_MARKER'
        Assert-Contains 'lin projection reports a completed turn' $chat.Output '"kind":"completed"'
        $journals = @(Get-JournalEntries (Join-Path $linHome 'sessions'))
        Check 'lin wrote exactly one v4 journal' ($journals.Count -eq 1) "found $($journals.Count)"
        $linJournalSource = $journals[0].FullName
    }
    $linVerify = Invoke-Lin @('journal', 'verify', $linJournalSource, '--require-complete') 'lin journal verify (lin-written)'
    Check 'lin journal verify --require-complete (lin-written)' ($linVerify.ExitCode -eq 0)
    $linEventCount = Get-SeqCount $linVerify.Output
    $linLastSeq = Get-LastSeq $linVerify.Output
    $linInspect = Invoke-LinInspect $linJournalSource
    $linHeader = $linInspect.header
    Record ("lin journal: {0} events, header id={1}, preset={2}, cwd={3}" -f $linInspect.eventCount, $linHeader.id, $linHeader.agentPreset, $linHeader.cwd)
    # Expectations for a supplied journal come from the caller; the drill's own
    # generated session keeps the shipped web defaults. Presence-only checks are
    # the fallback when a supplied journal omits an expectation.
    $expectedTitle = if ($ExpectedTitle) { $ExpectedTitle } elseif (-not $LinJournal) { (($linPrompt -split '\s+' | Select-Object -First 5) -join ' ') } else { '' }
    $expectedPreset = if ($ExpectedAgentPreset) { $ExpectedAgentPreset } elseif (-not $LinJournal) { 'standard' } else { '' }
    $expectedProvider = if ($ExpectedProvider) { $ExpectedProvider } elseif (-not $LinJournal) { 'deepseek-official' } else { '' }
    $expectedModel = if ($ExpectedModel) { $ExpectedModel } elseif (-not $LinJournal) { 'deepseek-flash' } else { '' }
    $expectedEffort = if ($ExpectedEffort) { $ExpectedEffort } elseif (-not $LinJournal) { 'high' } else { '' }
    Record ("expectations: title='{0}' preset='{1}' model={2}/{3}/{4}" -f $expectedTitle, $expectedPreset, $expectedProvider, $expectedModel, $expectedEffort)
    if ($expectedPreset) {
        Check 'the lin journal header records the expected agent preset' ($linHeader.agentPreset -eq $expectedPreset) "agentPreset=$($linHeader.agentPreset) expected=$expectedPreset"
    } else {
        Check 'the lin journal header records an agent preset' ([bool]$linHeader.agentPreset) "agentPreset=$($linHeader.agentPreset)"
    }
    Check 'the lin journal header records a cwd (a web list row needs one)' ([bool]($linHeader.cwd)) "cwd=$($linHeader.cwd)"
    Check 'the lin journal is complete (no torn tail)' ([bool]$linInspect.completeSha256)
    $linSessionId = $linHeader.id

    # ----- copy the lin session into the isolated home ---------------------
    Step 'temp home: copy the lin session + one DSH-written control journal'
    if ($PreparedHome) {
        if (-not $LinJournal) { throw '-PreparedHome requires -LinJournal (the session whose journal is opened by the web drill)' }
        $preparedFull = (Resolve-Path -LiteralPath $PreparedHome).Path
        Check 'the supplied prepared home exists as a directory' (Test-Path -LiteralPath $preparedFull -PathType Container) $preparedFull
        Check 'the prepared home is not the live home' (-not $preparedFull.TrimEnd('\').Equals($liveHomeFull.TrimEnd('\'), [System.StringComparison]::OrdinalIgnoreCase)) $preparedFull
        $skipNames = @('profiles', '.credentials.yaml', '.credentials.yml', 'node.key')
        foreach ($item in @(Get-ChildItem -LiteralPath $preparedFull -Force)) {
            if ($skipNames -contains $item.Name) { continue }
            $destination = Join-Path $tempHome $item.Name
            if ($item.PSIsContainer) {
                New-Item -ItemType Directory -Force -Path $destination | Out-Null
                $children = @(Get-ChildItem -LiteralPath $item.FullName -Force)
                if ($children.Count -gt 0) {
                    Copy-Item -Path (Join-Path $item.FullName '*') -Destination $destination -Recurse -Force
                }
            } else {
                Copy-Item -LiteralPath $item.FullName -Destination $destination -Force
            }
        }
        Record "prepared home copied: $preparedFull -> $tempHome (profiles/credentials excluded; the boot creates a fresh isolated profile)"
    }
    # <sessions>\<project-key>\<session-id>\session.v4.jsonl.zstd: three parents up.
    $linSourceSessions = Split-Path -Parent (Split-Path -Parent (Split-Path -Parent $linJournalSource))
    $tempSessions = Join-Path $tempHome 'sessions'
    if ($LinJournal) {
        # Supplied journal: copy just its project/session directory pair.
        $linProjectName = Split-Path -Parent (Split-Path -Parent $linJournalSource) | Split-Path -Leaf
        $linSessionDirName = Split-Path -Parent $linJournalSource | Split-Path -Leaf
        $linCopyPath = Join-Path $tempSessions ("$linProjectName\$linSessionDirName\session.v4.jsonl.zstd")
        New-Item -ItemType Directory -Force -Path (Split-Path -Parent $linCopyPath) | Out-Null
        Copy-Item -Force $linJournalSource $linCopyPath
    } else {
        Assert-PathUnder $linSourceSessions $WorkRoot 'lin sessions source'
        Copy-Item -Recurse -Force (Join-Path $linSourceSessions '*') $tempSessions
        $linCopyPath = Join-Path $tempSessions ($linJournalSource.Substring($linSourceSessions.Length + 1))
    }
    Assert-PathUnder $linCopyPath $tempSessions 'lin session copy'
    Check 'the lin session was copied into <temp-home>\sessions' (Test-Path $linCopyPath) $linCopyPath
    $linCopyShaBefore = Get-Sha256 $linCopyPath
    Record ("lin copy:   {0} sha256={1}" -f $linCopyPath, $linCopyShaBefore)

    # Control: a DSH-written journal, copied read-only from the live sessions
    # root. Pick the smallest complete, non-blank candidate so the drill stays
    # fast and deterministic.
    $control = $null
    if ($ControlJournal) {
        $controlSource = (Resolve-Path -LiteralPath $ControlJournal).Path
        $controlVerify = Invoke-Lin @('journal', 'verify', $controlSource, '--require-complete') 'lin journal verify (supplied control)'
        Check 'supplied control journal verifies complete' ($controlVerify.ExitCode -eq 0)
        $controlInspect = Invoke-LinInspect $controlSource
        $control = [pscustomobject]@{
            Source = $controlSource; EventCount = [long]$controlInspect.eventCount; LastSeq = [long]$controlInspect.lastSeq
            Header = $controlInspect.header; RelPath = ''
        }
    } else {
        if (-not (Test-Path $liveSessions)) { throw "live sessions root not found: $liveSessions" }
        $candidates = @(Get-JournalEntries $liveSessions | Where-Object {
            $_.Length -ge 100KB -and $_.Length -le 2MB -and $_.LastWriteTime -lt (Get-Date).AddSeconds(-120)
        } | Sort-Object Length)
        Record "control candidates (complete, quiet, 100KB-2MB): $($candidates.Count)"
        # A supplied lin journal may be a copy of a live session (the M11 real
        # run compacts a real DSH session). Auto-picking that same session as the
        # control would put two copies of one id in the temp home, so skip it:
        # the control must be a different native session.
        $excludedControlId = if ($LinJournal) { [string]$linHeader.id } else { '' }
        foreach ($candidate in $candidates) {
            $verify = Invoke-Lin @('journal', 'verify', $candidate.FullName, '--require-complete') 'lin journal verify (control candidate)'
            if ($verify.ExitCode -ne 0) { Record "  skip (incomplete copy): $($candidate.FullName)"; continue }
            $inspect = Invoke-LinInspect $candidate.FullName
            if ([long]$inspect.eventCount -lt 20) { Record "  skip (too short): $($candidate.FullName)"; continue }
            if ($excludedControlId -and [string]$inspect.header.id -eq $excludedControlId) {
                Record "  skip (same session id as the supplied lin journal): $($candidate.FullName)"
                continue
            }
            $relative = $candidate.FullName.Substring($liveSessions.Length + 1)
            $control = [pscustomobject]@{
                Source = $candidate.FullName; EventCount = [long]$inspect.eventCount; LastSeq = [long]$inspect.lastSeq
                Header = $inspect.header; RelPath = $relative
            }
            break
        }
        Check 'a native DSH-written control journal was selected' ($null -ne $control)
    }
    $controlTarget = Join-Path $tempSessions $control.RelPath
    if (-not $control.RelPath) {
        # Supplied control: rebuild the project/session layout from its path.
        $controlProjectName = (Split-Path -Parent (Split-Path -Parent $control.Source)) | Split-Path -Leaf
        $controlSessionDirName = (Split-Path -Parent $control.Source) | Split-Path -Leaf
        $controlTarget = Join-Path $tempSessions ("$controlProjectName\$controlSessionDirName\session.v4.jsonl.zstd")
    }
    Assert-PathUnder $controlTarget $tempSessions 'control journal copy'
    New-Item -ItemType Directory -Force -Path (Split-Path -Parent $controlTarget) | Out-Null
    Copy-Item -Force $control.Source $controlTarget
    Check 'the DSH-written control journal was copied into <temp-home>\sessions' (Test-Path $controlTarget) $controlTarget
    $controlCopyShaBefore = Get-Sha256 $controlTarget
    Record ("control:    id={0}, preset={1}, cwd={2}, {3} events, source={4}" -f $control.Header.id, $control.Header.agentPreset, $control.Header.cwd, $control.EventCount, $control.Source)
    Record ("control copy: {0} sha256={1}" -f $controlTarget, $controlCopyShaBefore)
    Check 'the control journal names a cwd' ([bool]($control.Header.cwd)) "cwd=$($control.Header.cwd)"

    # ----- start the shipped web server on the isolated home ---------------
    Step 'start: shipped dsh web against the isolated temp home'
    Save-DshEnvironment
    Set-DshEnvironment $tempHome
    Record "DSH_HOME=$tempHome"
    Record "DSH_PROFILE_DIR=$(Join-Path $tempHome 'profiles\web')"
    $serverOut = Join-Path $script:EvidenceDir 'server.out.log'
    $serverErr = Join-Path $script:EvidenceDir 'server.err.log'
    Remove-Item $serverOut, $serverErr -ErrorAction SilentlyContinue
    $startedAt = Get-Date
    $script:ServerProcess = Start-Process -FilePath $NodePath -ArgumentList @(
        (Join-Path $DshApp 'apps\cli\lib\bin.js'), 'web', '--host', '127.0.0.1', '--port', "$Port", '--no-open'
    ) -PassThru -WindowStyle Hidden -RedirectStandardOutput $serverOut -RedirectStandardError $serverErr
    $script:ServerPid = [int]$script:ServerProcess.Id
    Restore-DshEnvironment
    Record "started shipped web server pid=$($script:ServerPid) (port requested $Port)"
    $url = $null
    $deadline = (Get-Date).AddSeconds($TimeoutSeconds)
    while ((Get-Date) -lt $deadline) {
        Start-Sleep -Milliseconds 250
        if (Test-Path $serverOut) {
            $match = Select-String -Path $serverOut -Pattern 'dsh web: (http://127\.0\.0\.1:(\d+)/\?token=([A-Za-z0-9_-]+))' -ErrorAction SilentlyContinue | Select-Object -First 1
            if ($match) { $url = $match.Matches[0].Groups[1].Value; break }
        }
        if ($script:ServerProcess.HasExited) { break }
    }
    $bootSeconds = [math]::Round(((Get-Date) - $startedAt).TotalSeconds, 1)
    if (-not $url) {
        $tail = Read-TextFile $serverErr
        Record (Format-Tail $tail 30)
        throw "BLOCKER: shipped dsh web did not print a token URL within ${TimeoutSeconds}s (exited=$($script:ServerProcess.HasExited)); see evidence server.err.log. This is the precise startup blocker on an isolated home."
    }
    $urlMatch = [regex]::Match($url, 'http://127\.0\.0\.1:(\d+)/\?token=([A-Za-z0-9_-]+)')
    $serverPort = [int]$urlMatch.Groups[1].Value
    $serverToken = $urlMatch.Groups[2].Value
    $script:BaseUrl = "http://127.0.0.1:$serverPort"
    Record ("server URL line reached after {0}s: {1}" -f $bootSeconds, ($url -replace 'token=[A-Za-z0-9_-]+', 'token=<redacted>'))
    Check 'the shipped server did not reuse the live port 5363' ($serverPort -ne 5363) "port=$serverPort"
    if ($liveListenerPidBefore -gt 0) {
        Check 'the test server is a different process from the live DSH' ($script:ServerPid -ne $liveListenerPidBefore) "test=$($script:ServerPid) live=$liveListenerPidBefore"
    }
    $listener = @(Get-NetTCPConnection -LocalPort $serverPort -State Listen -ErrorAction SilentlyContinue)
    Check 'the test server owns its own loopback listener' ($listener.Count -eq 1 -and [int]$listener[0].OwningProcess -eq $script:ServerPid) "listener=$(($listener | ForEach-Object { "$($_.LocalAddress):$($_.LocalPort)/$($_.OwningProcess)" }) -join ',')"
    # The boot must have materialized a fresh TINY profile from the shipped
    # template, not the live home's profile with its local plugins.
    $tempProfileManifest = Join-Path $tempHome 'profiles\web\package.json'
    Check 'the boot created the web profile inside the temp home' (Test-Path $tempProfileManifest) $tempProfileManifest
    $bundles = @((Get-Content $tempProfileManifest -Raw | ConvertFrom-Json).dsh.profile.bundles)
    Record ("temp profile bundles: " + ($bundles -join ', '))
    Check 'the temp profile is the shipped web template (base + web-app only)' (
        $bundles.Count -eq 2 -and $bundles[0] -eq '@deepseek-ai/dsh-base' -and $bundles[1] -eq '@deepseek-ai/dsh-web-app'
    ) ($bundles -join ', ')
    Check 'the boot created a separate temp-home credential record' (Test-Path (Join-Path $tempHome '.credentials.yaml')) 'no .credentials.yaml'
    $tempCredentials = Join-Path $tempHome '.credentials.yaml'
    $liveCredentials = Join-Path $liveHomeFull '.credentials.yaml'
    if ((Test-Path $liveCredentials) -and (Test-Path $tempCredentials)) {
        Check 'the temp-home credential record is not the live one' ((Get-Sha256 $tempCredentials) -ne (Get-Sha256 $liveCredentials)) 'hashes equal'
    }
    # The launch token is a live credential for this process: never copy it into
    # the human-readable evidence (the isolated server is killed below anyway).
    Record ("server stdout: " + ((Format-Tail (Read-TextFile $serverOut) 5) -replace 'token=[A-Za-z0-9_-]+', 'token=<redacted>'))
    $serverErrText = Read-TextFile $serverErr
    Record ("server stderr: " + (Format-Tail $serverErrText 10))
    # A printed URL alone is not a healthy boot: a degraded plugin (for example a
    # session directory the workspace scanner rejects) leaves dependent entries
    # pending and the session-controller API unavailable. Assert full activation.
    Check 'the shipped composition activated every entry (no "did not activate")' (
        $serverErrText.IndexOf('did not activate') -lt 0
    ) (Format-Tail $serverErrText 12)

    # ----- browser-auth contract ------------------------------------------
    Step 'HTTP: browser-auth contract (token exchange)'
    $script:BrowserJar = Join-Path $script:EvidenceDir 'browser-cookies.txt'
    $script:ApiJar = Join-Path $script:EvidenceDir 'api-cookies.txt'
    Remove-Item $script:BrowserJar, $script:ApiJar -ErrorAction SilentlyContinue

    # Negative 1: no cookie -> the API is closed.
    $unauthorizedProbe = New-RpcEnvelopeFile 'unauthorized-probe' 'session/list' @{ _request = @{} }
    $unauthorized = Invoke-Http -Label 'rpc-list-unauthorized' -Path '/api/session/list' -ExtraArgs @(
        '-X', 'POST', '-H', 'content-type: application/json', '--data-binary', ('@' + $unauthorizedProbe.Path)
    )
    Check 'an unauthenticated /api call is refused with 401' ($unauthorized.Status -eq 401) "status=$($unauthorized.Status)"
    $noCookie = Invoke-Http -Label 'index-unauthorized' -Path '/'
    Check 'the index without a Cookie is refused with 401' ($noCookie.Status -eq 401) "status=$($noCookie.Status)"
    $badToken = Invoke-Http -Label 'index-bad-token' -Path '/?token=not-the-process-token'
    Check 'a wrong launch token is refused with 401' ($badToken.Status -eq 401) "status=$($badToken.Status)"

    # Positive: root token exchange, the browser contract.
    $root = Invoke-Http -Label 'root-token-exchange' -Path ("/?token=" + $serverToken) -SaveCookieJar $script:BrowserJar
    Check 'GET /?token= answers 303' ($root.Status -eq 303) "status=$($root.Status)"
    Check 'the exchange sets the authority-scoped browser Cookie' (
        $root.Headers -match '(?im)^set-cookie:\s*dsh-auth-[^=]+=v1\.'
    ) (Format-Tail $root.Headers 6)
    Check 'the exchange redirects to the app root' ($root.Headers -match '(?im)^location:\s*\./\s*$') (Format-Tail $root.Headers 6)
    $jarText = Read-TextFile $script:BrowserJar
    Check 'the browser Cookie is stored in the jar (HttpOnly row)' ($jarText -match 'v1\.') 'no v1 cookie row'
    Record 'browser cookie: <redacted v1 token>'

    # The API-caller token exchange on the same process token.
    $connect = Invoke-Http -Label 'connect-token-exchange' -Path ("/connect?token=" + $serverToken + '&interactions=answer') -SaveCookieJar $script:ApiJar
    Check 'GET /connect?token= answers 302' ($connect.Status -eq 302) "status=$($connect.Status)"
    Check 'the API exchange redirects to the Remote mux' ($connect.Headers -match '(?im)^location:\s*\./api/remote\.mux\s*$') (Format-Tail $connect.Headers 6)
    Check 'the API exchange sets the v2 API Cookie' ($connect.Headers -match '(?im)^set-cookie:\s*dsh-auth-[^=]+=v2\.') (Format-Tail $connect.Headers 6)
    # The doc says a v2 Cookie authenticates pages and API requests alike: prove
    # the unary path with the API jar too, not only with the browser jar.
    $apiJarList = Invoke-Rpc 'session-list-api-cookie' 'session/list' @{ _request = @{} } -CookieJar $script:ApiJar
    Check 'the /connect v2 API Cookie authenticates /api unary calls' ($apiJarList.result.ok -eq $true) $(
        if ($apiJarList.result.ok -eq $true) { '' } else { "$($apiJarList.result.error.code): $($apiJarList.result.error.message)" }
    )

    # ----- the session-controller read API --------------------------------
    Step 'HTTP: session-controller list/open reads (lin session)'
    $list = Invoke-Rpc 'session-list' 'session/list' @{ _request = @{} }
    Check 'the session-controller Remote service is available on the isolated home' ($list.result.ok -eq $true) $(
        if ($list.result.ok -eq $true) { '' } else { "$($list.result.error.code): $($list.result.error.message)" }
    )
    $listValue = Get-RpcValue $list 'session/list'
    $items = @($listValue.items)
    Write-EvidenceFile 'session-list.json' ($list.result | ConvertTo-Json -Depth 12)
    Record "list rows: $($items.Count)"
    foreach ($item in $items) {
        Record ("  row {0} cwd={1} presetHint={2} blank={3} running={4}" -f $item.sessionId, $item.cwd, $(if ($item.projections) { $item.projections.kind } else { '(none)' }), $item.blank, $item.running)
    }
    $linRow = @($items | Where-Object { $_.sessionId -eq $linSessionId })
    Check 'session/list returns the lin-written session exactly once' ($linRow.Count -eq 1) "matches=$($linRow.Count) of $($items.Count) rows"
    Check 'the lin list row carries the header cwd' ($linRow[0].cwd -eq $linHeader.cwd) "row=$($linRow[0].cwd) header=$($linHeader.cwd)"
    Check 'the lin list row reports formatStatus=current' ($linRow[0].formatStatus -eq 'current') "formatStatus=$($linRow[0].formatStatus)"
    Check 'the lin list row is a cold, non-running row (no Agent activated)' (
        $linRow[0].agentAvailable -eq $false -and $linRow[0].running -eq $false
    ) "agentAvailable=$($linRow[0].agentAvailable) running=$($linRow[0].running)"

    $linProjections = Invoke-Rpc 'lin-projections' 'session/projections' @{ request = @{ sessionId = $linSessionId } }
    $projections = Get-RpcValue $linProjections 'session/projections'
    Write-EvidenceFile 'lin-projections.json' ($linProjections.result | ConvertTo-Json -Depth 16)
    Check 'session/projections returns a sequenced baseline for the lin session' ($projections.kind -eq 'sequenced') "kind=$($projections.kind)"
    Check 'the baseline is cut at the lin journal end' ([long]$projections.asOfSeq -eq $linLastSeq) "asOfSeq=$($projections.asOfSeq) lastSeq=$linLastSeq"
    $values = $projections.values
    if ($expectedTitle) {
        Check 'the projection carries the expected list title' ($values.title -eq $expectedTitle) "title=$($values.title) expected=$expectedTitle"
    } else {
        Check 'the projection carries a list title for the supplied journal' ([bool]$values.title) "title='$($values.title)' (pass -ExpectedTitle to pin it)"
    }
    Check 'the projection carries the header agent preset' ($values.agentPreset -eq $linHeader.agentPreset) "agentPreset=$($values.agentPreset)"
    if ($expectedProvider -and $expectedModel -and $expectedEffort) {
        Check 'the model picker projection carries the expected provider/model/effort' (
            $values.modelSelection.next.provider -eq $expectedProvider -and
            $values.modelSelection.next.model -eq $expectedModel -and
            $values.modelSelection.next.reasoningEffort -eq $expectedEffort
        ) ($values.modelSelection.next | ConvertTo-Json -Compress)
    } else {
        Check 'the model picker projection names a provider and model' (
            [bool]$values.modelSelection.next.provider -and [bool]$values.modelSelection.next.model
        ) ($values.modelSelection.next | ConvertTo-Json -Compress)
    }
    if (-not $LinJournal) {
        Check 'the model picker has a retired lastUsed selection as well' ($null -ne $values.modelSelection.lastUsed) 'lastUsed missing'
    } else {
        Record ('model picker lastUsed: ' + ($values.modelSelection.lastUsed | ConvertTo-Json -Compress))
    }
    $expectedPermission = if ($ExpectedPermission) {
        $ExpectedPermission
    } elseif (-not $LinJournal) {
        'workspace-write'
    } else {
        ''
    }
    if ($expectedPermission) {
        Check "the permission badge projection carries the $expectedPermission preset" ($values.permissions.currentValue -eq $expectedPermission) "permissions=$($values.permissions.currentValue)"
    } else {
        Check 'the permission badge projection carries a shipped preset' (
            @('read-only', 'workspace-write', 'danger-full-access') -contains $values.permissions.currentValue
        ) "permissions=$($values.permissions.currentValue)"
    }
    Check 'the projection records the lin workshop working directory' ($values.workingDirectory -eq $linHeader.cwd) "workingDirectory=$($values.workingDirectory)"

    $linState = Invoke-Rpc 'lin-state' 'session/state' @{ request = @{ sessionId = $linSessionId } }
    $state = Get-RpcValue $linState 'session/state'
    Write-EvidenceFile 'lin-state.json' ($linState.result | ConvertTo-Json -Depth 8)
    Check 'session/state reads the passive cursor at the lin journal end' ([long]$state.cursor -eq $linLastSeq) "cursor=$($state.cursor) lastSeq=$linLastSeq"
    Check 'session/state reports a cold, idle Session (no resume, no model call)' (
        $state.active -eq $false -and $state.running -eq $false -and $null -eq $state.queue
    ) "active=$($state.active) running=$($state.running) queue=$($state.queue)"

    # A supplied journal may be a subagent child (a real DSH delegation); its
    # transcript opens only through the durable parent address, exactly like the
    # control journal below.
    if ($linHeader.parentSession) {
        $linAddress = @{ kind = 'subagent'; parentSessionId = $linHeader.parentSession; childSessionId = $linHeader.id; mode = 'unknown' }
    } else {
        $linAddress = @{ kind = 'session'; sessionId = $linSessionId }
    }
    $linEvents = Invoke-Rpc 'lin-events' 'session/events' @{ request = @{ address = $linAddress } }
    $events = Get-RpcValue $linEvents 'session/events'
    Write-EvidenceFile 'lin-events.json' ($linEvents.result | ConvertTo-Json -Depth 16)
    $records = @($events.records)
    Check 'session/events opens the lin transcript through the shipped history controller' (
        [long]$events.cursor -eq $linLastSeq -and $records.Count -eq $linEventCount
    ) "cursor=$($events.cursor) records=$($records.Count) expected=$linEventCount"
    $eventTypes = @($records | ForEach-Object { $_.event.type })
    if ($LinJournal) {
        # A real supplied journal may be a subagent child: its creation rows are
        # subagent/descriptor + the state rows, with no human text before them.
        Check 'the supplied transcript starts at a durable creation state row' (
            @('model/selection', 'sandbox/mode', 'approval/policy', 'permission/preset', 'subagent/descriptor') -contains $eventTypes[0]
        ) "first=$($eventTypes[0])"
        Check 'the supplied transcript carries at least one human prompt' (
            @($eventTypes | Where-Object { $_ -eq 'user/message' }).Count -ge 1
        ) "user/message=$(@($eventTypes | Where-Object { $_ -eq 'user/message' }).Count)"
    } else {
        Check 'the opened transcript starts at the creation state row (model/selection)' ($eventTypes[0] -eq 'model/selection') "first=$($eventTypes[0])"
        Check 'the opened transcript carries the human prompt' (@($eventTypes | Where-Object { $_ -eq 'user/message' }).Count -eq 1) "user/message=$(@($eventTypes | Where-Object { $_ -eq 'user/message' }).Count)"
    }
    Check 'the opened transcript ends on a closed turn' (@($eventTypes)[-1] -eq 'turn/end') "last=$(@($eventTypes)[-1])"
    $linEventsText = $linEvents.result | ConvertTo-Json -Depth 16 -Compress
    if ($LinJournal) {
        Check 'the supplied transcript carries an assistant message' (
            ($linEventsText.IndexOf('assistant/message') -ge 0) -or (@($eventTypes | Where-Object { $_ -eq 'assistant/message' }).Count -ge 1)
        ) 'no assistant message in the transcript'
    } else {
        Check 'the transcript replays the mock assistant answer' ($linEventsText.IndexOf('Offline M2 mock turn complete.') -ge 0) 'final answer missing'
        Check 'the transcript replays the tool result marker' ($linEventsText.IndexOf('LIN_M2_MARKER') -ge 0) 'tool marker missing'
    }

    Step 'HTTP: session-controller list/open reads (DSH-written control)'
    $controlRow = @($items | Where-Object { $_.sessionId -eq $control.Header.id })
    Check 'session/list returns the DSH-written control session' ($controlRow.Count -eq 1) "matches=$($controlRow.Count)"
    Check 'the control list row carries its header cwd' ($controlRow[0].cwd -eq $control.Header.cwd) "row=$($controlRow[0].cwd)"
    Check 'the control row is cold too (no Agent activated)' ($controlRow[0].agentAvailable -eq $false -and $controlRow[0].running -eq $false) "agentAvailable=$($controlRow[0].agentAvailable)"
    if ($control.Header.parentSession) {
        Check 'the control list row names its durable parent session' ($controlRow[0].parentSessionId -eq $control.Header.parentSession) "row=$($controlRow[0].parentSessionId) header=$($control.Header.parentSession)"
        Check 'the control list row is marked as a subagent origin' ($controlRow[0].origin -eq 'subagent') "origin=$($controlRow[0].origin)"
    }
    $controlProjections = Invoke-Rpc 'control-projections' 'session/projections' @{ request = @{ sessionId = $control.Header.id } }
    $controlProjectionValue = Get-RpcValue $controlProjections 'session/projections'
    Write-EvidenceFile 'control-projections.json' ($controlProjections.result | ConvertTo-Json -Depth 16)
    Check 'session/projections returns a sequenced baseline for the control' ($controlProjectionValue.kind -eq 'sequenced') "kind=$($controlProjectionValue.kind)"
    Check 'the control baseline is cut at the control journal end' ([long]$controlProjectionValue.asOfSeq -eq $control.LastSeq) "asOfSeq=$($controlProjectionValue.asOfSeq) lastSeq=$($control.LastSeq)"
    if ($control.Header.agentPreset) {
        Check 'the control projection carries its header agent preset' ($controlProjectionValue.values.agentPreset -eq $control.Header.agentPreset) "agentPreset=$($controlProjectionValue.values.agentPreset)"
    }
    $controlState = Invoke-Rpc 'control-state' 'session/state' @{ request = @{ sessionId = $control.Header.id } }
    $controlStateValue = Get-RpcValue $controlState 'session/state'
    Check 'session/state reads the control cursor at its journal end' ([long]$controlStateValue.cursor -eq $control.LastSeq) "cursor=$($controlStateValue.cursor) lastSeq=$($control.LastSeq)"
    if ($control.Header.parentSession) {
        $controlAddress = @{ kind = 'subagent'; parentSessionId = $control.Header.parentSession; childSessionId = $control.Header.id; mode = 'unknown' }
    } else {
        $controlAddress = @{ kind = 'session'; sessionId = $control.Header.id }
    }
    $controlEvents = Invoke-Rpc 'control-events' 'session/events' @{ request = @{ address = $controlAddress } }
    $controlEventsValue = Get-RpcValue $controlEvents 'session/events'
    Write-EvidenceFile 'control-events.json' ($controlEvents.result | ConvertTo-Json -Depth 16)
    $controlRecords = @($controlEventsValue.records)
    Check 'session/events opens the full control transcript' (
        [long]$controlEventsValue.cursor -eq $control.LastSeq -and $controlRecords.Count -eq $control.EventCount
    ) "cursor=$($controlEventsValue.cursor) records=$($controlRecords.Count) expected=$($control.EventCount)"
    Check 'the control transcript contains a completed turn' (
        @($controlRecords | Where-Object { $_.event.type -eq 'turn/end' }).Count -ge 1
    ) 'no turn/end'

    Step 'HTTP: the browser shell is served (below the render)'
    $index = Invoke-Http -Label 'index' -Path '/' -CookieJar $script:BrowserJar
    Check 'the authenticated index answers 200 text/html' ($index.Status -eq 200 -and $index.Headers -match '(?im)^content-type:\s*text/html') "status=$($index.Status)"
    Check 'the served index carries the DSH boot payload markers' ($index.Body.IndexOf('__DSH_BOOT__') -ge 0) 'no __DSH_BOOT__'
    Check 'the served index is a real app shell (bytes)' ($index.Body.Length -gt 10000) "length=$($index.Body.Length)"
    Write-EvidenceFile 'index.html' $index.Body
    $hostTrust = Invoke-Http -Label 'index-host-trust' -Path '/' -CookieJar $script:BrowserJar -ExtraArgs @('-H', 'Host: evil.example')
    Check 'a non-loopback Host is refused by the request-trust policy' ($hostTrust.Status -eq 403) "status=$($hostTrust.Status)"

    # ----- kill the test subject ------------------------------------------
    Step 'kill: stop the test server tree and prove the live listener stayed up'
    $killedPid = $script:ServerPid
    $serverPortLocal = $serverPort
    $treePids = @(Get-ProcessTreePids $killedPid)
    Record ("server pid tree: " + ($treePids -join ','))
    if ($liveListenerPidBefore -gt 0) {
        Check 'the test server tree does not contain the live DSH pid' (-not ($treePids -contains $liveListenerPidBefore)) "tree=$($treePids -join ',')"
    }
    Check 'the test server tree does not contain port 5363 (it never bound it)' ($serverPortLocal -ne 5363)
    Stop-ProcessTree $killedPid 'test server'
    $script:ServerProcess = $null
    $script:ServerPid = 0
    Check 'the test server process is gone' ($null -eq (Get-Process -Id $killedPid -ErrorAction SilentlyContinue)) "pid $killedPid still alive"
    Check ("the test server port {0} is closed" -f $serverPortLocal) (Wait-PortClosed $serverPortLocal) "port $serverPortLocal still listening"
    $liveListenerAfter = @(Get-NetTCPConnection -LocalPort 5363 -State Listen -ErrorAction SilentlyContinue)
    $liveListenerPidAfter = if ($liveListenerAfter.Count -eq 1) { [int]$liveListenerAfter[0].OwningProcess } else { 0 }
    Check 'the live 5363 listener survived unchanged' ($liveListenerAfter.Count -eq $liveListenerBefore.Count -and $liveListenerPidAfter -eq $liveListenerPidBefore) "before=$($liveListenerPidBefore) after=$($liveListenerPidAfter)"
    $webNodesAfter = @(Get-WebNodeProcesses)
    Check 'no extra dsh web node process is left behind' ($webNodesAfter.Count -eq $webNodesBefore.Count) "before=$($webNodesBefore.Count) after=$($webNodesAfter.Count)"

    # ----- after: safety hashes + no mutation of the read journals --------
    Step 'safety: live home untouched, drill copies unchanged by the reads'
    $liveHashesUnchanged = $true
    foreach ($path in $liveHashFiles) {
        $after = Get-Sha256 $path
        if ($after -ne $liveHashesBefore[$path]) {
            $liveHashesUnchanged = $false
            Record ("MISMATCH {0}: {1} -> {2}" -f $path, $liveHashesBefore[$path], $after)
        }
    }
    Check 'every hashed live-home file is byte-identical after the drill' $liveHashesUnchanged 'see MISMATCH lines'
    Check 'the copied lin journal was not mutated by the web read path' ((Get-Sha256 $linCopyPath) -eq $linCopyShaBefore) 'sha256 changed'
    Check 'the copied control journal was not mutated by the web read path' ((Get-Sha256 $controlTarget) -eq $controlCopyShaBefore) 'sha256 changed'
    $liveListenerAfter2 = @(Get-NetTCPConnection -LocalPort 5363 -State Listen -ErrorAction SilentlyContinue)
    Check 'the live 5363 listener is still exactly the pre-drill one' (
        $liveListenerAfter2.Count -eq $liveListenerBefore.Count -and
        ($liveListenerAfter2.Count -eq 0 -or [int]$liveListenerAfter2[0].OwningProcess -eq $liveListenerPidBefore)
    ) "listener=$(($liveListenerAfter2 | ForEach-Object { "$($_.LocalPort)/$($_.OwningProcess)" }) -join ',')"
    $serverCommand = Read-TextFile $serverOut
    Check 'the test subject log shows no provider/model request' (
        $serverCommand.IndexOf('api.deepseek.com') -lt 0 -and $serverCommand.IndexOf('model listing') -lt 0
    ) 'provider traffic appeared in the isolated log'
    $liveSessionFilesAfter = @(Get-ChildItem $liveSessions -Recurse -File -ErrorAction SilentlyContinue)
    $liveSessionsFingerprintAfter = [pscustomobject]@{
        count = $liveSessionFilesAfter.Count
        bytes = [long](($liveSessionFilesAfter | Measure-Object Length -Sum).Sum)
        latest = if ($liveSessionFilesAfter.Count -gt 0) { (($liveSessionFilesAfter | Sort-Object LastWriteTime | Select-Object -Last 1).LastWriteTime).ToString('o') } else { '' }
    }
    Record ("live sessions after: {0} file(s), {1} bytes, latest write {2}" -f $liveSessionsFingerprintAfter.count, $liveSessionsFingerprintAfter.bytes, $liveSessionsFingerprintAfter.latest)
    Record 'note: the live DSH keeps writing its own attached sessions while it runs; the drill only READ the live tree (the hard checks above use hashes of files the drill never opens for write).'

    # ----- summary --------------------------------------------------------
    Step 'summary'
    $failed = @($script:Checks | Where-Object { -not $_.Ok })
    Record ("checks: {0} passed, {1} failed" -f ($script:Checks.Count - $failed.Count), $failed.Count)
    Record ''
    Record 'result matrix:'
    Record '  lin session     - listed, projections (title/preset/model/permission/cwd), passive state, full transcript'
    Record '  control session - listed, projections, passive state, full transcript (durable address)'
    Record '  browser shell   - authenticated index served; boot payload present; no render exercised'
    Record '  auth            - 401 without cookie/bad token; 303 + v1 cookie; 302 + v2 cookie; Host trust 403'
    Record '  isolation       - shipped template profile in temp home, temp credential record, live 5363 untouched'
    Record '  no model call   - cold rows, idle state, no provider traffic in the isolated log'
    $evidence = Join-Path $WorkRoot 'evidence.txt'
    Write-Utf8 $evidence $script:Log.ToString()
    Record "evidence written to $evidence"
    Record ("raw traces: " + ((Get-ChildItem $script:EvidenceDir -File -ErrorAction SilentlyContinue | Select-Object -ExpandProperty Name) -join ', '))
    Write-Output ("EVIDENCE_ROOT=" + $WorkRoot)
    Write-Output ("EVIDENCE_DIR=" + $script:EvidenceDir)
    Write-Output ("EVIDENCE_FILE=" + $evidence)
    if ($failed.Count -gt 0) { $exitCode = 1 } else { $exitCode = 0 }
} catch {
    Record ''
    Record ("ABORTED: " + $_.Exception.Message)
    Record $_.ScriptStackTrace
    $failed = @($script:Checks | Where-Object { -not $_.Ok })
    Record ("checks: {0} passed, {1} failed" -f ($script:Checks.Count - $failed.Count), $failed.Count)
    if ($script:EvidenceDir -and (Test-Path $script:EvidenceDir)) {
        $evidence = Join-Path ([System.IO.Path]::GetDirectoryName($script:EvidenceDir)) 'evidence.txt'
        try { Write-Utf8 $evidence $script:Log.ToString() } catch { }
        Write-Host "evidence written to $evidence"
        Write-Host ("EVIDENCE_ROOT=" + $WorkRoot)
        Write-Host ("EVIDENCE_DIR=" + $script:EvidenceDir)
        Write-Host ("EVIDENCE_FILE=" + $evidence)
    }
    $exitCode = 1
} finally {
    Restore-DshEnvironment
    Stop-LinMock
    if ($script:ServerPid) {
        try { Stop-ProcessTree $script:ServerPid 'test server (cleanup)' } catch { Record ("cleanup: " + $_.Exception.Message) }
        $script:ServerProcess = $null
        $script:ServerPid = 0
    }
    if ($CleanWorkRoot -and $WorkRoot -and (Test-Path $WorkRoot)) {
        $repoRootFull = [System.IO.Path]::GetFullPath($script:RepoRoot)
        $workRootFull = [System.IO.Path]::GetFullPath($WorkRoot)
        $leaf = Split-Path $workRootFull -Leaf
        $safe = $workRootFull.StartsWith($repoRootFull + '\', [System.StringComparison]::OrdinalIgnoreCase) -and
            -not $workRootFull.TrimEnd('\').Equals($repoRootFull.TrimEnd('\'), [System.StringComparison]::OrdinalIgnoreCase)
        if ($safe -and ($workRootExplicit -or $leaf -like 'run-*')) {
            Remove-Item -Recurse -Force $WorkRoot -ErrorAction SilentlyContinue
            Write-Host "cleaned $WorkRoot"
        }
    } elseif ($WorkRoot) {
        Write-Host "temp root kept: $WorkRoot (delete it when done)"
    }
}
exit $exitCode
