# M17 Stage 1 offline drills: encrypted content replication, checkpoint failover,
# partition/fork preservation and key backup/recovery on the lab line.
#
# Everything runs in temp directories under the checkout (`tmp-home/`, ignored by
# git), with loopback-only linmock endpoints: no provider API is called, no
# credential is read, and the live DSH home (`C:\Linhome\home`) / live process
# are never read or written. The installed DSH app/runtime are imported
# read-only only for the shipped reader/UI/web drills that prove the restored
# journals are accepted by the real harness.
#
# Usage (PowerShell 5.1 or 7):
#   powershell -File tools/m17/run-m17-drill.ps1
#   powershell -File tools/m17/run-m17-drill.ps1 -Only failover
#   powershell -File tools/m17/run-m17-drill.ps1 -Only partition,keyrecovery -SkipWeb
#   powershell -File tools/m17/run-m17-drill.ps1 -WorkRoot tmp-home/m17-manual
#
# Exit 0 only when every requested check passed. The temp root and evidence are
# kept for inspection; -CleanWorkRoot removes the root after printing the paths.
#
# The drills write evidence to <WorkRoot>\evidence.txt plus per-drill
# evidence\<drill>.txt and keep the nodes/homes/bundles for inspection.

[CmdletBinding()]
param(
    [string]$WorkRoot = '',
    [string]$DshApp = $(if ($env:DSH_APP) { $env:DSH_APP } else { 'C:\Linhome\app' }),
    [string]$NodePath = $env:LINHOME_NODE,
    [string]$Only = 'all',
    [switch]$SkipWeb,
    [switch]$SkipDshHarness,
    [switch]$CleanWorkRoot
)

$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'
$script:RepoRoot = (Resolve-Path (Join-Path $PSScriptRoot '..\..')).Path
$script:LinDir = Join-Path $script:RepoRoot 'tools\lin'
$script:LinExe = Join-Path $script:LinDir 'lin.exe'
$script:MockExe = Join-Path $script:LinDir 'linmock.exe'
$script:Log = [System.Text.StringBuilder]::new()
$script:Checks = @()
$script:MockProcess = $null
$script:DshApp = $DshApp
$script:NodePath = $NodePath
$script:Utf8NoBom = New-Object System.Text.UTF8Encoding($false)
$script:OriginalDshEnv = @{}
$script:OriginalDeepseekKey = $null
$script:EvidenceDir = ''

# ---------------------------------------------------------------------------
# evidence + checks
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
    Check $Label ($Text -like "*$Want*") "expected '$Want' in: $(Format-Tail $Text 8)"
}

function Format-Tail([string]$Text, [int]$Lines = 12) {
    $split = @($Text -split "`r?`n" | Where-Object { $_ -ne '' })
    if ($split.Count -le $Lines) { return ($split -join "`n") }
    return (($split | Select-Object -Last $Lines) -join "`n")
}

function Format-Compact([string]$Text, [int]$Lines = 10, [int]$MaxLine = 500) {
    $split = @($Text -split "`r?`n" | Where-Object { $_ -ne '' })
    if ($split.Count -gt $Lines) { $split = @($split | Select-Object -Last $Lines) }
    $short = @($split | ForEach-Object {
        if ($_.Length -gt $MaxLine) { $_.Substring(0, $MaxLine) + ' ...[truncated]' } else { $_ }
    })
    return ($short -join "`n")
}

function Get-Count($Value) {
    if ($null -eq $Value) { return 0 }
    return @($Value).Count
}

function Write-Utf8([string]$Path, [string]$Text) {
    $dir = Split-Path -Parent $Path
    if ($dir -and -not (Test-Path -LiteralPath $dir)) { New-Item -ItemType Directory -Force -Path $dir | Out-Null }
    [System.IO.File]::WriteAllText($Path, $Text, $script:Utf8NoBom)
}

function Read-TextFile([string]$Path) {
    if (-not (Test-Path -LiteralPath $Path)) { return '' }
    $text = Get-Content -LiteralPath $Path -Raw -ErrorAction SilentlyContinue
    if ($null -eq $text) { return '' }
    return [string]$text
}

function Save-DshEnvironment {
    $script:OriginalDeepseekKey = [Environment]::GetEnvironmentVariable('DEEPSEEK_API_KEY', 'Process')
    $names = @(Get-ChildItem Env: | Where-Object { $_.Name -like 'DSH_*' -or $_.Name -match '(?i)^(DEEPSEEK|ANTHROPIC|OPENAI|GEMINI).*' -or $_.Name -match '(?i)_API_KEY$|_API_TOKEN$' } | Select-Object -ExpandProperty Name)
    foreach ($name in $names) {
        $script:OriginalDshEnv[$name] = [Environment]::GetEnvironmentVariable($name, 'Process')
    }
    # The loopback mock needs a dummy value only (lin never sends it to loopback).
    [Environment]::SetEnvironmentVariable('DEEPSEEK_API_KEY', 'offline-m17-mock-key', 'Process')
    foreach ($name in @($script:OriginalDshEnv.Keys)) {
        if ($name -ne 'DEEPSEEK_API_KEY') { [Environment]::SetEnvironmentVariable($name, $null, 'Process') }
    }
}

function Restore-DshEnvironment {
    foreach ($name in @($script:OriginalDshEnv.Keys)) {
        [Environment]::SetEnvironmentVariable($name, $script:OriginalDshEnv[$name], 'Process')
    }
    if ($null -ne $script:OriginalDeepseekKey) {
        [Environment]::SetEnvironmentVariable('DEEPSEEK_API_KEY', $script:OriginalDeepseekKey, 'Process')
    }
}

# ---------------------------------------------------------------------------
# process / CLI helpers
# ---------------------------------------------------------------------------

function Invoke-Native([string]$Exe, [string[]]$Arguments) {
    $previous = $ErrorActionPreference
    $ErrorActionPreference = 'Continue'
    try {
        $output = & $Exe @Arguments 2>&1 | Out-String
        $exit = $LASTEXITCODE
    } finally {
        $ErrorActionPreference = $previous
    }
    return [pscustomobject]@{ Output = $output; ExitCode = $exit }
}

function Invoke-LinSplit([string[]]$Arguments) {
    $errFile = Join-Path $script:EvidenceDir ('.lin-stderr-' + [guid]::NewGuid().ToString('N') + '.txt')
    $previous = $ErrorActionPreference
    $ErrorActionPreference = 'Continue'
    try {
        $stdout = & $script:LinExe @Arguments 2>$errFile | Out-String
        $exit = $LASTEXITCODE
    } finally {
        $ErrorActionPreference = $previous
    }
    $stderr = Read-TextFile $errFile
    Remove-Item -LiteralPath $errFile -ErrorAction SilentlyContinue
    return [pscustomobject]@{ Output = $stdout; Error = $stderr; ExitCode = $exit }
}

function Invoke-Lin([string[]]$Arguments) {
    $result = Invoke-LinSplit $Arguments
    Record ("--- lin {0} (exit {1}) ---" -f ($Arguments -join ' '), $result.ExitCode)
    Record (Format-Compact ($result.Output + "`n" + $result.Error) 16 600)
    return $result
}

function Invoke-LinJSON([string[]]$Arguments, [string]$What) {
    $result = Invoke-LinSplit $Arguments
    Record ("--- lin {0} (exit {1}) ---" -f ($Arguments -join ' '), $result.ExitCode)
    Record (Format-Compact ($result.Output + "`n" + $result.Error) 14 600)
    if ($result.ExitCode -ne 0) { throw "$What failed (exit $($result.ExitCode)): $(Format-Tail ($result.Output + "`n" + $result.Error) 10)" }
    try { return ($result.Output | ConvertFrom-Json) } catch { throw "$What returned non-JSON: $(Format-Tail $result.Output 10)" }
}

function Invoke-Expect([string]$Label, [string[]]$Arguments, [int]$ExitCode, [string]$Contains = '') {
    $result = Invoke-LinSplit $Arguments
    Record ("--- expect {0} (exit {1}, want {2}) ---" -f ($Arguments -join ' '), $result.ExitCode, $ExitCode)
    Record (Format-Compact ($result.Output + "`n" + $result.Error) 14 600)
    Check "$Label exits $ExitCode" ($result.ExitCode -eq $ExitCode) "got $($result.ExitCode): $(Format-Tail ($result.Output + "`n" + $result.Error) 6)"
    if ($Contains) { Assert-Contains "$Label reports '$Contains'" ($result.Output + "`n" + $result.Error) $Contains }
    return $result
}

function Get-Sha256([string]$Path) {
    if (-not (Test-Path -LiteralPath $Path)) { return '' }
    return (Get-FileHash -Algorithm SHA256 -LiteralPath $Path).Hash.ToLowerInvariant()
}

function Start-LinMock([string]$ScriptName) {
    $outFile = Join-Path $script:EvidenceDir ("linmock-{0}.out.log" -f $ScriptName)
    $errFile = Join-Path $script:EvidenceDir ("linmock-{0}.err.log" -f $ScriptName)
    Remove-Item -LiteralPath $outFile, $errFile -ErrorAction SilentlyContinue
    $process = Start-Process -FilePath $script:MockExe -ArgumentList @('-script', $ScriptName) -PassThru -WindowStyle Hidden `
        -RedirectStandardOutput $outFile -RedirectStandardError $errFile
    $url = $null
    for ($attempt = 0; $attempt -lt 150; $attempt++) {
        Start-Sleep -Milliseconds 100
        if (Test-Path -LiteralPath $outFile) {
            $match = Select-String -Path $outFile -Pattern '^MOCK_URL=(.+)$' -ErrorAction SilentlyContinue | Select-Object -First 1
            if ($match) { $url = $match.Matches[0].Groups[1].Value.Trim(); break }
        }
        if ($process.HasExited) { break }
    }
    if (-not $url) { throw "linmock ($ScriptName) did not start: $(Read-TextFile $errFile)" }
    Record "linmock ($ScriptName) listening at $url (pid $($process.Id))"
    $script:MockProcess = $process
    return $url
}

function Stop-LinMock {
    if ($script:MockProcess -and -not $script:MockProcess.HasExited) {
        $previous = $ErrorActionPreference
        $ErrorActionPreference = 'Continue'
        try { & taskkill /PID $script:MockProcess.Id /T /F 2>&1 | Out-Null } finally { $ErrorActionPreference = $previous }
    }
    $script:MockProcess = $null
}

function Invoke-MockChat([string]$MockScript, [string]$HomeDir, [string]$SessionId, [string]$Prompt, [switch]$MemoryWrite, [string]$MemorySpace = '') {
    $url = Start-LinMock $MockScript
    try {
        $arguments = @('chat', '--headless', '--json', '--home', $HomeDir, '--base-url', $url, '--session-id', $SessionId, '--max-turns', '4', $Prompt)
        if ($MemoryWrite -and -not $MemorySpace) { $arguments = @('chat', '--headless', '--json', '--home', $HomeDir, '--base-url', $url, '--session-id', $SessionId, '--memory-write', '--max-turns', '4', $Prompt) }
        if ($MemorySpace) { $arguments = @('chat', '--headless', '--json', '--home', $HomeDir, '--base-url', $url, '--session-id', $SessionId, '--memory-write', '--memory-space', $MemorySpace, '--max-turns', '4', $Prompt) }
        $result = Invoke-Native $script:LinExe $arguments
        Record ("--- lin chat ({0}) session {1} (exit {2}) ---" -f $MockScript, $SessionId, $result.ExitCode)
        Record (Format-Tail $result.Output 8)
        Check "lin chat completes a mock turn on $SessionId ($MockScript)" ($result.ExitCode -eq 0) "exit $($result.ExitCode): $(Format-Tail $result.Output 6)"
        return $result
    } finally {
        Stop-LinMock
    }
}

function Wait-PastExpiry([long]$ExpiresAtMs, [string]$What) {
    $target = [DateTimeOffset]::FromUnixTimeMilliseconds($ExpiresAtMs).AddMilliseconds(1200)
    $waitMs = [int][math]::Ceiling(($target - [DateTimeOffset]::UtcNow).TotalMilliseconds)
    if ($waitMs -gt 0) {
        Record ("wait: {0} for the lease to expire at {1} ({2} ms)" -f $What, [DateTimeOffset]::FromUnixTimeMilliseconds($ExpiresAtMs).UtcDateTime.ToString('o'), $waitMs)
        Start-Sleep -Milliseconds $waitMs
    } else {
        Record ("wait: {0} already past lease expiry {1}" -f $What, [DateTimeOffset]::FromUnixTimeMilliseconds($ExpiresAtMs).UtcDateTime.ToString('o'))
    }
}

function Wait-PastUnixMs([long]$UnixMs, [int]$ExtraMs = 1200, [string]$What = 'timestamp') {
    $target = [DateTimeOffset]::FromUnixTimeMilliseconds($UnixMs).AddMilliseconds($ExtraMs)
    $waitMs = [int][math]::Ceiling(($target - [DateTimeOffset]::UtcNow).TotalMilliseconds)
    if ($waitMs -gt 0) {
        Record ("wait: {0} ({1} ms, until {2})" -f $What, $waitMs, $target.UtcDateTime.ToString('o'))
        Start-Sleep -Milliseconds $waitMs
    }
}

function Assert-PathUnder([string]$Child, [string]$Parent, [string]$What) {
    $childFull = [System.IO.Path]::GetFullPath($Child).TrimEnd('\')
    $parentFull = [System.IO.Path]::GetFullPath($Parent).TrimEnd('\')
    $ok = $childFull.Equals($parentFull, [System.StringComparison]::OrdinalIgnoreCase) -or
        $childFull.StartsWith($parentFull + '\', [System.StringComparison]::OrdinalIgnoreCase)
    Check "$What stays under $parentFull" $ok "got $childFull"
}

function Get-JournalFiles([string]$HomeDir) {
    $sessions = Join-Path $HomeDir 'sessions'
    if (-not (Test-Path -LiteralPath $sessions)) { return @() }
    return @(Get-ChildItem -LiteralPath $sessions -Recurse -File -Filter 'session.v4.jsonl.zstd' | Sort-Object FullName)
}

function Find-SessionJournal([string]$HomeDir, [string]$SessionId) {
    foreach ($file in @(Get-JournalFiles $HomeDir)) {
        if ($file.FullName -like "*\$SessionId\session.v4.jsonl.zstd" -or $file.FullName -like "*/$SessionId/session.v4.jsonl.zstd") { return $file.FullName }
    }
    return ''
}

function New-LabHome([string]$HomeDir, [string]$AgentsMarker, [string]$WorkspaceMarker) {
    New-Item -ItemType Directory -Force -Path (Join-Path $HomeDir 'workspace') | Out-Null
    Write-Utf8 (Join-Path $HomeDir 'AGENTS.md') ("# M17 lab home anchors`nThis is a lab home. Marker: {0}.`n" -f $AgentsMarker)
    Write-Utf8 (Join-Path $HomeDir 'workspace\note.txt') ("workspace note: {0}`n" -f $WorkspaceMarker)
}

function New-NodeLine([string]$RootDir) {
    $shared = Join-Path $RootDir 'shared'
    $dirA = Join-Path $RootDir 'node-alpha'
    $dirB = Join-Path $RootDir 'node-bravo'
    $bravo = Invoke-LinJSON @('node', 'init', '--dir', $dirB, '--name', 'bravo', '--shared', $shared, '--json') 'node init bravo'
    $alpha = Invoke-LinJSON @('node', 'init', '--dir', $dirA, '--name', 'alpha', '--shared', $shared, '--line', 'Linhome', '--authorize', [string]$bravo.node.id, '--ttl', '5s', '--commitment', 'copies are not one continuous experiencer', '--json') 'node init alpha'
    $sync = Invoke-LinJSON @('node', 'sync', '--dir', $dirB, '--json') 'initial bravo sync'
    Check 'line founded with both nodes authorized' ($alpha.founder -eq $true -and $alpha.line -like 'line-*') "alpha=$($alpha.line)"
    Check 'bravo joined the line' ($sync.status.health -eq 'ok' -and $sync.status.authorized -eq $true -and $sync.status.events -eq 1) "health=$($sync.status.health) events=$($sync.status.events)"
    return [pscustomobject]@{ Shared = $shared; DirA = $dirA; DirB = $dirB; AlphaId = [string]$alpha.node.id; BravoId = [string]$bravo.node.id; Line = [string]$alpha.line }
}

function Assert-SharedHasNoSecrets([string]$SharedDir, [string]$SeedText, [string[]]$Markers, [string]$Label) {
    $leaks = @()
    $files = @(Get-ChildItem -LiteralPath $SharedDir -Recurse -File -Force)
    foreach ($file in $files) {
        if ($file.Name -eq 'node.key') { $leaks += "file $($file.FullName)" }
        $text = Read-TextFile $file.FullName
        if ($SeedText -and $text.Contains($SeedText)) { $leaks += "seed in $($file.FullName)" }
        foreach ($marker in $Markers) {
            if ($marker -and $text.Contains($marker)) { $leaks += "marker '$marker' in $($file.FullName)" }
        }
    }
    Check "${Label}: shared transport has no private key or plaintext home content" ($leaks.Count -eq 0) ($leaks -join '; ')
}

function Assert-JournalVerified([string]$HomeDir, [string]$Label) {
    $files = @(Get-JournalFiles $HomeDir)
    Check "$Label has at least one v4 journal" ($files.Count -ge 1) "found $($files.Count)"
    foreach ($file in $files) {
        $verify = Invoke-Native $script:LinExe @('journal', 'verify', $file.FullName, '--require-complete')
        Record ("journal verify [{0}] (exit {1}): {2}" -f $file.FullName.Substring($HomeDir.Length + 1), $verify.ExitCode, (Format-Tail $verify.Output 6))
        Check "$Label journal verifies --require-complete ($($file.Name) under $(Split-Path -Parent $file.DirectoryName | Split-Path -Leaf))" ($verify.ExitCode -eq 0) (Format-Tail $verify.Output 8)
    }
}

function Invoke-DshReader([string]$HomeDir, [string]$SessionId, [string]$Label) {
    $sessions = Join-Path $HomeDir 'sessions'
    foreach ($step in @(
        @{ Name = 'm2-reader'; Script = (Join-Path $script:RepoRoot 'tools\m2\dsh-reader.mjs'); Args = @('reader-check', '--sessions', $sessions, '--id', $SessionId) },
        @{ Name = 'm3-ui-read'; Script = (Join-Path $script:RepoRoot 'tools\m3\dsh-session-controller.mjs'); Args = @('ui-read', '--sessions', $sessions, '--id', $SessionId) }
    )) {
        $result = Invoke-Native $script:NodePath (@($step.Script) + $step.Args)
        Record ("--- {0} ({1}) (exit {2}) ---" -f $step.Name, $Label, $result.ExitCode)
        Record (Format-Tail $result.Output 6)
        Check "$($step.Name) accepts the restored home's journal ($Label)" ($result.ExitCode -eq 0 -and $result.Output -like '*RESULT=OK*') "exit $($result.ExitCode): $(Format-Tail $result.Output 6)"
    }
}

function Invoke-M4WebDrill([string]$RootDir, [string]$PreparedHome, [string]$LinJournal, [string]$ControlJournal, [string]$Label) {
    $m4Root = Join-Path $RootDir 'm4-web'
    $fakeLive = Join-Path $RootDir 'fake-live'
    New-Item -ItemType Directory -Force -Path $fakeLive, (Join-Path $fakeLive 'sessions') | Out-Null
    $scriptPath = Join-Path $script:RepoRoot 'tools\m4\run-m4-web-drill.ps1'
    $arguments = @('-NoProfile', '-File', $scriptPath, '-WorkRoot', $m4Root, '-PreparedHome', $PreparedHome,
        '-LinJournal', $LinJournal, '-ControlJournal', $ControlJournal, '-LiveHome', $fakeLive,
        '-LiveSessions', (Join-Path $fakeLive 'sessions'))
    $result = Invoke-Native 'powershell' $arguments
    $evidence = Join-Path $m4Root 'evidence.txt'
    if (Test-Path -LiteralPath $evidence) {
        $text = Read-TextFile $evidence
        $summary = @($text -split "`r?`n" | Where-Object { $_ -match '^checks: \d+ passed' } | Select-Object -Last 1)
        Record ("--- m4 web drill ({0}) (exit {1}) ---" -f $Label, $result.ExitCode)
        Record (Format-Tail $result.Output 16)
        Check "M4 web drill on the restored home passes ($Label)" ($result.ExitCode -eq 0 -and $summary.Count -eq 1 -and $summary[0] -like '*0 failed*') "exit $($result.ExitCode); summary=$($summary -join ' ')"
        Record ("M4 evidence: " + $evidence)
    } else {
        Record ("--- m4 web drill ({0}) (exit {1}) ---" -f $Label, $result.ExitCode)
        Record (Format-Tail $result.Output 20)
        Check "M4 web drill on the restored home passes ($Label)" ($result.ExitCode -eq 0) "exit $($result.ExitCode)"
    }
    return [pscustomobject]@{ Evidence = $evidence; Output = $result.Output }
}

# ---------------------------------------------------------------------------
# drills
# ---------------------------------------------------------------------------

function Invoke-FailoverDrill([string]$RootDir) {
    Step 'FAILOVER DRILL: write -> replicate -> restore -> kill alpha -> bravo claims/continues -> alpha returns'
    $lin = $script:LinExe
    $shared = Join-Path $RootDir 'shared'
    $dirA = Join-Path $RootDir 'node-alpha'
    $dirB = Join-Path $RootDir 'node-bravo'
    $homeA = Join-Path $RootDir 'home-alpha'
    $homeB = Join-Path $RootDir 'home-bravo'
    $sessionId = 'session-m17-main'
    $memorySession = 'session-m17-memory'
    New-LabHome $homeA 'M17-AGENTS-MARKER-991' 'M17-WORKSPACE-MARKER-772'

    Record 'alpha turn 0: seed the living-memory store through the memory tool'
    Invoke-MockChat 'memory-then-text' $homeA $memorySession 'Remember the M17 lab anchor in the living-memory store.' -MemoryWrite -MemorySpace 'hand' | Out-Null
    Check 'the memory store was created by the memory tool' (Test-Path -LiteralPath (Join-Path $homeA 'memory.sqlite3')) 'no memory.sqlite3'

    Record 'alpha turn 1: start the continuity session'
    Invoke-MockChat 'tool-then-text' $homeA $sessionId 'First turn in the M17 continuity lab: run the read-only smoke marker.' | Out-Null
    $line = New-NodeLine $RootDir

    $claimA = Invoke-LinJSON @('node', 'claim', '--dir', $dirA, '--ttl', '20s', '--json') 'alpha claim'
    Check 'alpha claims epoch 1' ($claimA.claimed -eq $true -and $claimA.lease.epoch -eq 1) "lease=$($claimA.lease | ConvertTo-Json -Compress)"
    $expiresAt = [long]$claimA.lease.expires_at
    Record ("alpha lease epoch 1 expires at " + [DateTimeOffset]::FromUnixTimeMilliseconds($expiresAt).UtcDateTime.ToString('o'))

    $c1 = Invoke-LinJSON @('node', 'checkpoint', '--dir', $dirA, '--home', $homeA, '--replicate', '--note', 'C1 root content seal', '--json') 'alpha checkpoint C1'
    Check 'C1 carries a signed content reference' ($c1.content.bundle_sha256 -like '*' -and $c1.content.manifest_sha256 -like '*' -and $c1.checkpoint.journal_digest -eq $c1.content.journal_digest) "content=$($c1.content | ConvertTo-Json -Compress)"
    Check 'C1 includes the living-memory store and workspace' ($c1.content.memory_included -eq $true -and $c1.content.workspace_included -eq $true) "content=$($c1.content | ConvertTo-Json -Compress)"
    Record ("C1 event={0} bundle={1} manifest={2} journal-digest={3} files={4} bytes={5}" -f $c1.event, $c1.content.bundle_sha256, $c1.content.manifest_sha256, $c1.checkpoint.journal_digest, $c1.content.file_count, $c1.content.total_bytes)

    $syncB = Invoke-LinJSON @('node', 'sync', '--dir', $dirB, '--json') 'bravo sync C1'
    Check 'bravo sync pulls C1 content into its verified cache' ((Get-Count $syncB.pulled_content) -eq 1 -and $syncB.status.head.event -eq $c1.event) "pulled=$($syncB.pulled_content -join ',') head=$($syncB.status.head.event)"

    $restore1 = Invoke-LinJSON @('node', 'content', 'restore', '--dir', $dirB, '--out', $homeB, '--json') 'bravo restore C1'
    Check 'bravo reconstructs a fresh home from C1' ($restore1.verified -eq $true -and $restore1.memory_restored -eq $true -and $restore1.workspace_restored -eq $true -and $restore1.checkpoint -eq $c1.event) "restore=$($restore1 | ConvertTo-Json -Compress)"
    Check 'restored home contains the journal, memory, anchors and workspace note' (
        (Test-Path -LiteralPath (Find-SessionJournal $homeB $sessionId)) -and
        (Test-Path -LiteralPath (Join-Path $homeB 'memory.sqlite3')) -and
        (Read-TextFile (Join-Path $homeB 'AGENTS.md')).Contains('M17-AGENTS-MARKER-991') -and
        (Read-TextFile (Join-Path $homeB 'workspace\note.txt')).Contains('M17-WORKSPACE-MARKER-772')
    ) 'restored files missing'
    $verify1 = Invoke-LinJSON @('node', 'content', 'verify', '--dir', $dirB, '--home', $homeB, '--json') 'bravo verify C1 home'
    Check 'bravo verify: restored home matches C1' ($verify1.ok -eq $true -and $verify1.journal_match -eq $true) "verify=$($verify1 | ConvertTo-Json -Compress)"

    Record 'alpha turn 2: continue the same session and checkpoint C2'
    Invoke-MockChat 'text-only' $homeA $sessionId 'Second turn on alpha before the failure.' | Out-Null
    $c2 = Invoke-LinJSON @('node', 'checkpoint', '--dir', $dirA, '--home', $homeA, '--replicate', '--note', 'C2 after alpha turn 2', '--json') 'alpha checkpoint C2'
    Check 'C2 chains onto C1 and changes the journal digest' ($c2.checkpoint.prev_checkpoint -eq $c1.event -and $c2.checkpoint.journal_digest -ne $c1.checkpoint.journal_digest) "prev=$($c2.checkpoint.prev_checkpoint) digest=$($c2.checkpoint.journal_digest)"
    Record ("C2 event={0} bundle={1} journal-digest={2}" -f $c2.event, $c2.content.bundle_sha256, $c2.checkpoint.journal_digest)

    $syncB2 = Invoke-LinJSON @('node', 'sync', '--dir', $dirB, '--json') 'bravo sync C2'
    Check 'bravo sync pulls C2 content' ((Get-Count $syncB2.pulled_content) -eq 1 -and $syncB2.status.head.event -eq $c2.event) "pulled=$($syncB2.pulled_content -join ',') head=$($syncB2.status.head.event)"
    $restore2 = Invoke-LinJSON @('node', 'content', 'restore', '--dir', $dirB, '--out', $homeB, '--replace', '--json') 'bravo catch-up restore C2'
    Check 'bravo catches its home up to C2 and preserves the previous home' ($restore2.verified -eq $true -and $restore2.checkpoint -eq $c2.event -and $restore2.backup -ne '') "restore=$($restore2 | ConvertTo-Json -Compress)"

    # "Kill" alpha by moving its node dir and home aside: bravo must not read them.
    $killedNode = Join-Path $RootDir 'killed-alpha-node'
    $killedHome = Join-Path $RootDir 'killed-alpha-home'
    Move-Item -LiteralPath $dirA -Destination $killedNode
    Move-Item -LiteralPath $homeA -Destination $killedHome
    Record "killed alpha: moved $dirA -> $killedNode and $homeA -> $killedHome (no release was signed)"
    Check 'alpha node directory and home are absent while bravo takes over' ((-not (Test-Path -LiteralPath $dirA)) -and (-not (Test-Path -LiteralPath $homeA))) 'alpha still present'

    Wait-PastExpiry $expiresAt 'alpha lease (bravo failover)'
    $claimB = Invoke-LinJSON @('node', 'claim', '--dir', $dirB, '--ttl', '30s', '--json') 'bravo failover claim'
    Check 'bravo claims epoch 2 after alpha TTL expiry' ($claimB.claimed -eq $true -and $claimB.lease.epoch -eq 2 -and $claimB.status.health -eq 'ok') "lease=$($claimB.lease | ConvertTo-Json -Compress)"
    $verifyPre = Invoke-LinJSON @('node', 'content', 'verify', '--dir', $dirB, '--home', $homeB, '--json') 'bravo pre-write content verify'
    Check 'bravo verifies its home against C2 before writing' ($verifyPre.ok -eq $true -and $verifyPre.checkpoint -eq $c2.event) "verify=$($verifyPre | ConvertTo-Json -Compress)"

    Record 'bravo turn 3: continue the session after failover'
    Invoke-MockChat 'text-only' $homeB $sessionId 'Third turn on bravo after failover.' | Out-Null
    $c3 = Invoke-LinJSON @('node', 'checkpoint', '--dir', $dirB, '--home', $homeB, '--replicate', '--note', 'C3 after bravo continuation', '--json') 'bravo checkpoint C3'
    Check 'C3 chains onto C2 under epoch 2 and changes the journal digest' ($c3.checkpoint.epoch -eq 2 -and $c3.checkpoint.prev_checkpoint -eq $c2.event -and $c3.checkpoint.journal_digest -ne $c2.checkpoint.journal_digest) "epoch=$($c3.checkpoint.epoch) prev=$($c3.checkpoint.prev_checkpoint) digest=$($c3.checkpoint.journal_digest)"
    Record ("C3 event={0} bundle={1} manifest={2} journal-digest={3}" -f $c3.event, $c3.content.bundle_sha256, $c3.content.manifest_sha256, $c3.checkpoint.journal_digest)

    # Alpha returns with its stale node dir and home.
    Move-Item -LiteralPath $killedNode -Destination $dirA
    Move-Item -LiteralPath $killedHome -Destination $homeA
    Record 'alpha returns; syncing its stale node directory against the transport'
    $syncA = Invoke-LinJSON @('node', 'sync', '--dir', $dirA, '--json') 'alpha return sync'
    Check 'alpha returns without a fork and sees C3 as head' ($syncA.status.health -eq 'ok' -and (Get-Count $syncA.status.forks) -eq 0 -and $syncA.status.head.event -eq $c3.event) "health=$($syncA.status.health) forks=$(Get-Count $syncA.status.forks) head=$($syncA.status.head.event)"
    Check 'alpha return sync pulled C3 content' ((Get-Count $syncA.pulled_content) -eq 1) "pulled=$($syncA.pulled_content -join ',')"
    $stale = Invoke-Expect 'alpha stale home verify' @('node', 'content', 'verify', '--dir', $dirA, '--home', $homeA, '--json') 3 'does not match checkpoint'
    Record ("alpha stale verify: " + (Format-Tail $stale.Output 12))
    $restoreA = Invoke-LinJSON @('node', 'content', 'restore', '--dir', $dirA, '--out', $homeA, '--replace', '--json') 'alpha catch-up restore'
    Check 'alpha catches its home up from C3 and preserves the stale copy' ($restoreA.verified -eq $true -and $restoreA.checkpoint -eq $c3.event -and $restoreA.backup -ne '') "restore=$($restoreA | ConvertTo-Json -Compress)"
    $verifyA = Invoke-LinJSON @('node', 'content', 'verify', '--dir', $dirA, '--home', $homeA, '--json') 'alpha caught-up verify'
    Check 'alpha caught-up home matches C3' ($verifyA.ok -eq $true -and $verifyA.checkpoint -eq $c3.event) "verify=$($verifyA | ConvertTo-Json -Compress)"
    $verifyB = Invoke-LinJSON @('node', 'content', 'verify', '--dir', $dirB, '--home', $homeB, '--json') 'bravo final verify'
    Check 'bravo surviving home matches C3' ($verifyB.ok -eq $true -and $verifyB.checkpoint -eq $c3.event) "verify=$($verifyB | ConvertTo-Json -Compress)"

    Step 'FAILOVER DRILL: journal, DSH reader/UI and M4 web evidence on the resulting home'
    Assert-JournalVerified $homeB 'bravo resulting home'
    Assert-JournalVerified $homeA 'alpha caught-up home'
    $mainJournalB = Find-SessionJournal $homeB $sessionId
    $controlJournalB = Find-SessionJournal $homeB $memorySession
    Check 'both the main and memory-session journals are present in the restored home' ($mainJournalB -ne '' -and $controlJournalB -ne '') "main=$mainJournalB control=$controlJournalB"
    $inspect = Invoke-LinJSON @('journal', 'inspect', $mainJournalB, '--json') 'inspect resulting main journal'
    Check 'the resulting main journal carries all three resumed turns' ([long]$inspect.eventCount -ge 20) "eventCount=$($inspect.eventCount)"
    Record ("resulting main journal: id={0} events={1} lastSeq={2} bytes={3} sha256={4}" -f $inspect.header.id, $inspect.eventCount, $inspect.lastSeq, $inspect.bytes, $inspect.sha256)

    if (-not $SkipDshHarness) {
        Invoke-DshReader $homeB $sessionId 'bravo resulting home'
    } else {
        Record 'DSH reader/UI harness skipped (-SkipDshHarness)'
    }
    if (-not $SkipWeb) {
        $m4 = Invoke-M4WebDrill $RootDir $homeB $mainJournalB $controlJournalB 'bravo resulting home'
        Record ("M4 evidence: " + $m4.Evidence)
    } else {
        Record 'M4 web drill skipped (-SkipWeb)'
    }

    $seed = (Read-TextFile (Join-Path $dirA 'node.key')).Trim()
    Assert-SharedHasNoSecrets $shared $seed @('M17-AGENTS-MARKER-991', 'M17-WORKSPACE-MARKER-772') 'failover'
    Check 'no private key was published in the transport' (-not (Test-Path -LiteralPath (Join-Path $shared 'node.key'))) 'node.key in shared'

    Record ''
    Record ("FAILOVER EVIDENCE: line={0} alpha={1} bravo={2}" -f $line.Line, $line.AlphaId, $line.BravoId)
    Record ("  C1={0} bundle={1}" -f $c1.event, $c1.content.bundle_sha256)
    Record ("  C2={0} bundle={1}" -f $c2.event, $c2.content.bundle_sha256)
    Record ("  C3={0} bundle={1} manifest={2}" -f $c3.event, $c3.content.bundle_sha256, $c3.content.manifest_sha256)
    Record ("  resulting home={0} (previous-home backup={1})" -f $homeB, $restore2.backup)
    Record ("  alpha stale home backup={0}" -f $restoreA.backup)
}

function Invoke-PartitionDrill([string]$RootDir) {
    Step 'PARTITION/FORK DRILL: split transport, both write, reconnect -> deterministic fork, both bundles preserved, no silent merge'
    $shared = Join-Path $RootDir 'shared'
    $dirA = Join-Path $RootDir 'node-alpha'
    $dirB = Join-Path $RootDir 'node-bravo'
    $homeA = Join-Path $RootDir 'home-alpha'
    $homeB = Join-Path $RootDir 'home-bravo'
    $sessionId = 'session-m17-main'
    New-LabHome $homeA 'M17-PARTITION-AGENTS' 'M17-PARTITION-WORKSPACE'
    Invoke-MockChat 'text-only' $homeA $sessionId 'Partition drill base turn on alpha.' | Out-Null
    $line = New-NodeLine $RootDir

    $claimA = Invoke-LinJSON @('node', 'claim', '--dir', $dirA, '--ttl', '30s', '--json') 'alpha claim'
    $expiresAt = [long]$claimA.lease.expires_at
    Check 'alpha claims epoch 1' ($claimA.claimed -eq $true -and $claimA.lease.epoch -eq 1) "lease=$($claimA.lease | ConvertTo-Json -Compress)"
    $c1 = Invoke-LinJSON @('node', 'checkpoint', '--dir', $dirA, '--home', $homeA, '--replicate', '--note', 'C1 root', '--json') 'alpha C1'
    Check 'C1 content seal published' ($c1.content.bundle_sha256 -ne '') "content=$($c1.content | ConvertTo-Json -Compress)"
    $syncB = Invoke-LinJSON @('node', 'sync', '--dir', $dirB, '--json') 'bravo sync C1'
    Check 'bravo pulls C1 content' ((Get-Count $syncB.pulled_content) -eq 1) "pulled=$($syncB.pulled_content -join ',')"
    $restoreB = Invoke-LinJSON @('node', 'content', 'restore', '--dir', $dirB, '--out', $homeB, '--json') 'bravo restore C1'
    Check 'bravo starts from a restored C1 home' ($restoreB.verified -eq $true -and $restoreB.checkpoint -eq $c1.event) "restore=$($restoreB | ConvertTo-Json -Compress)"

    $sharedA = Join-Path $RootDir 'shared-alpha'
    $sharedB = Join-Path $RootDir 'shared-bravo'
    Copy-Item -LiteralPath $shared -Destination $sharedA -Recurse -Force
    Copy-Item -LiteralPath $shared -Destination $sharedB -Recurse -Force
    Record "partition: copied transport to $sharedA and $sharedB"

    # Alpha's branch: new session + workspace file, then C2 in-term.
    Invoke-MockChat 'text-only' $homeA 'session-m17-alpha-branch' 'Alpha branch turn during the partition.' | Out-Null
    Write-Utf8 (Join-Path $homeA 'workspace\alpha-branch.txt') "M17-PARTITION-ALPHA-BRANCH`n"
    $c2 = Invoke-LinJSON @('node', 'checkpoint', '--dir', $dirA, '--shared', $sharedA, '--home', $homeA, '--replicate', '--note', 'C2 alpha split write', '--json') 'alpha split C2'
    Check 'alpha seals C2 in its partition' ($c2.checkpoint.epoch -eq 1 -and $c2.checkpoint.prev_checkpoint -eq $c1.event -and $c2.content.bundle_sha256 -ne '') "C2=$($c2 | ConvertTo-Json -Compress)"

    Wait-PastExpiry $expiresAt 'alpha lease before bravo split claim'
    $claimB = Invoke-LinJSON @('node', 'claim', '--dir', $dirB, '--shared', $sharedB, '--ttl', '30s', '--json') 'bravo split claim'
    Check 'bravo claims epoch 2 in its partition' ($claimB.claimed -eq $true -and $claimB.lease.epoch -eq 2) "lease=$($claimB.lease | ConvertTo-Json -Compress)"
    Invoke-MockChat 'text-only' $homeB 'session-m17-bravo-branch' 'Bravo branch turn during the partition.' | Out-Null
    Write-Utf8 (Join-Path $homeB 'workspace\bravo-branch.txt') "M17-PARTITION-BRAVO-BRANCH`n"
    $c3 = Invoke-LinJSON @('node', 'checkpoint', '--dir', $dirB, '--shared', $sharedB, '--home', $homeB, '--replicate', '--note', 'C3 bravo split write', '--json') 'bravo split C3'
    Check 'bravo seals C3 (sibling of C2) in its partition' ($c3.checkpoint.epoch -eq 2 -and $c3.checkpoint.prev_checkpoint -eq $c1.event -and $c3.content.bundle_sha256 -ne '') "C3=$($c3 | ConvertTo-Json -Compress)"

    # Heal: alpha syncs against bravo's transport and sees the fork.
    $healA = Invoke-Expect 'alpha heal sync' @('node', 'sync', '--dir', $dirA, '--shared', $sharedB, '--json') 3 'line view is forked'
    $healAJSON = $healA.Output | ConvertFrom-Json
    $forkA = $healAJSON.status.forks[0]
    Check 'heal produces a deterministic checkpoint-lineage fork' ($forkA.kind -eq 'checkpoint-lineage' -and $forkA.parent -eq $c1.event) "fork=$($forkA.id) kind=$($forkA.kind) parent=$($forkA.parent)"
    $branchEvents = @($forkA.branches | ForEach-Object { $_.event } | Sort-Object)
    $wantEvents = @(@($c2.event, $c3.event) | Sort-Object)
    Check 'both branch checkpoints are preserved as fork branches' (($branchEvents -join ',') -eq ($wantEvents -join ',')) "branches=$($branchEvents -join ',') want=$($wantEvents -join ',')"
    $branchBundles = @($forkA.branches | ForEach-Object { $_.content.bundle_sha256 } | Sort-Object)
    $wantBundles = @(@($c2.content.bundle_sha256, $c3.content.bundle_sha256) | Sort-Object)
    Check 'both fork branches carry their content bundle references' (($branchBundles -join ',') -eq ($wantBundles -join ',')) "bundles=$($branchBundles -join ',') want=$($wantBundles -join ',')"
    Check 'the preferred branch is a hint only (epoch 2 branch), not a resolution' ($forkA.preferred -eq $c3.event) "preferred=$($forkA.preferred) C3=$($c3.event)"
    Record ("fork: id={0} kind={1} parent={2} events={3} preferred={4}" -f $forkA.id, $forkA.kind, $forkA.parent, ($forkA.events -join ','), $forkA.preferred)

    # Bravo heals too and pulls alpha's C2 bundle (alpha's heal mirrored it into sharedB).
    $healB = Invoke-Expect 'bravo heal sync' @('node', 'sync', '--dir', $dirB, '--shared', $sharedB, '--json') 3 'line view is forked'
    $healBJSON = $healB.Output | ConvertFrom-Json
    $forkB = $healBJSON.status.forks[0]
    Check 'both nodes compute the same deterministic fork id' ($forkB.id -eq $forkA.id) "alpha=$($forkA.id) bravo=$($forkB.id)"
    $healB2 = Invoke-Native $script:LinExe @('node', 'sync', '--dir', $dirB, '--shared', $sharedB, '--json')
    Record ("bravo second heal sync (exit {0})" -f $healB2.ExitCode)
    Check 'bravo has both branch bundles cached after heal' (
        (Test-Path -LiteralPath (Join-Path $dirB ("content\" + $c2.content.bundle_sha256 + ".linc"))) -and
        (Test-Path -LiteralPath (Join-Path $dirB ("content\" + $c3.content.bundle_sha256 + ".linc")))
    ) 'a fork bundle is missing from bravo local cache'
    Check 'alpha has both branch bundles cached after heal' (
        (Test-Path -LiteralPath (Join-Path $dirA ("content\" + $c2.content.bundle_sha256 + ".linc"))) -and
        (Test-Path -LiteralPath (Join-Path $dirA ("content\" + $c3.content.bundle_sha256 + ".linc")))
    ) 'a fork bundle is missing from alpha local cache'

    $list = Invoke-LinJSON @('node', 'content', 'list', '--dir', $dirA, '--shared', $sharedB, '--json') 'alpha fork content list'
    Check 'content list shows the three lineage checkpoints and the forked health' ($list.health -eq 'forked' -and (Get-Count $list.entries) -eq 3) "health=$($list.health) entries=$(Get-Count $list.entries)"
    $heads = @($list.entries | Where-Object { $_.head -eq $true })
    Check 'content list marks exactly the two sibling branches as heads' ($heads.Count -eq 2 -and (($heads | ForEach-Object { $_.checkpoint } | Sort-Object) -join ',') -eq (($c2.event, $c3.event | Sort-Object) -join ',')) "heads=$(($heads | ForEach-Object { $_.checkpoint }) -join ',')"

    # No silent choice; writes blocked; each branch restores explicitly.
    Invoke-Expect 'default restore on fork' @('node', 'content', 'restore', '--dir', $dirA, '--out', (Join-Path $RootDir 'home-silent'), '--shared', $sharedB, '--json') 4 'forked' | Out-Null
    Invoke-Expect 'claim on forked line' @('node', 'claim', '--dir', $dirA, '--shared', $sharedB, '--ttl', '5s', '--json') 3 'forked' | Out-Null
    Invoke-Expect 'checkpoint on forked line' @('node', 'checkpoint', '--dir', $dirA, '--shared', $sharedB, '--home', $homeA, '--json') 3 'forked' | Out-Null

    $alphaBranchHome = Join-Path $RootDir 'home-branch-alpha'
    $restoreAlpha = Invoke-LinJSON @('node', 'content', 'restore', '--dir', $dirA, '--out', $alphaBranchHome, '--shared', $sharedB, '--checkpoint', $c2.event, '--json') 'restore alpha branch'
    Check 'explicit alpha-branch restore reconstructs the C2 content' ($restoreAlpha.verified -eq $true -and $restoreAlpha.checkpoint -eq $c2.event -and (Test-Path -LiteralPath (Join-Path $alphaBranchHome 'workspace\alpha-branch.txt'))) "restore=$($restoreAlpha | ConvertTo-Json -Compress)"
    Check 'the alpha-branch home does not contain bravo branch content' (-not (Test-Path -LiteralPath (Join-Path $alphaBranchHome 'workspace\bravo-branch.txt'))) 'bravo file leaked into alpha branch'
    $verifyAlpha = Invoke-LinJSON @('node', 'content', 'verify', '--dir', $dirA, '--home', $alphaBranchHome, '--shared', $sharedB, '--checkpoint', $c2.event, '--json') 'verify alpha branch'
    Check 'alpha-branch home verifies against C2' ($verifyAlpha.ok -eq $true -and $verifyAlpha.checkpoint -eq $c2.event) "verify=$($verifyAlpha | ConvertTo-Json -Compress)"

    $bravoBranchHome = Join-Path $RootDir 'home-branch-bravo'
    $restoreBravo = Invoke-LinJSON @('node', 'content', 'restore', '--dir', $dirA, '--out', $bravoBranchHome, '--shared', $sharedB, '--checkpoint', $c3.event, '--json') 'restore bravo branch'
    Check 'explicit bravo-branch restore reconstructs the C3 content' ($restoreBravo.verified -eq $true -and $restoreBravo.checkpoint -eq $c3.event -and (Test-Path -LiteralPath (Join-Path $bravoBranchHome 'workspace\bravo-branch.txt'))) "restore=$($restoreBravo | ConvertTo-Json -Compress)"
    Check 'the bravo-branch home does not contain alpha branch content' (-not (Test-Path -LiteralPath (Join-Path $bravoBranchHome 'workspace\alpha-branch.txt'))) 'alpha file leaked into bravo branch'
    $verifyBravo = Invoke-LinJSON @('node', 'content', 'verify', '--dir', $dirA, '--home', $bravoBranchHome, '--shared', $sharedB, '--checkpoint', $c3.event, '--json') 'verify bravo branch'
    Check 'bravo-branch home verifies against C3' ($verifyBravo.ok -eq $true -and $verifyBravo.checkpoint -eq $c3.event) "verify=$($verifyBravo | ConvertTo-Json -Compress)"

    Assert-JournalVerified $alphaBranchHome 'alpha branch restored home'
    Assert-JournalVerified $bravoBranchHome 'bravo branch restored home'
    Check 'neither live home was silently merged by sync' (
        (-not (Test-Path -LiteralPath (Join-Path $homeA 'workspace\bravo-branch.txt'))) -and
        (-not (Test-Path -LiteralPath (Join-Path $homeB 'workspace\alpha-branch.txt')))
    ) 'sync merged branch content into a live home'
    Check 'the live homes still hold only their own branch files' (
        (Test-Path -LiteralPath (Join-Path $homeA 'workspace\alpha-branch.txt')) -and
        (Test-Path -LiteralPath (Join-Path $homeB 'workspace\bravo-branch.txt'))
    ) 'a live home lost its branch file'

    $seed = (Read-TextFile (Join-Path $dirA 'node.key')).Trim()
    Assert-SharedHasNoSecrets $sharedB $seed @('M17-PARTITION-AGENTS', 'M17-PARTITION-WORKSPACE', 'M17-PARTITION-ALPHA-BRANCH', 'M17-PARTITION-BRAVO-BRANCH') 'partition'

    Record ''
    Record ("PARTITION EVIDENCE: line={0} fork={1} kind=checkpoint-lineage parent={2}" -f $line.Line, $forkA.id, $forkA.parent)
    Record ("  C1={0} bundle={1}" -f $c1.event, $c1.content.bundle_sha256)
    Record ("  C2={0} bundle={1} (alpha epoch 1)" -f $c2.event, $c2.content.bundle_sha256)
    Record ("  C3={0} bundle={1} (bravo epoch 2)" -f $c3.event, $c3.content.bundle_sha256)
    Record ("  preferred hint={0} (not a resolution)" -f $forkA.preferred)
    Record ("  branch homes: alpha={0} bravo={1}" -f $alphaBranchHome, $bravoBranchHome)
}

function Invoke-KeyRecoveryDrill([string]$RootDir) {
    Step 'KEY BACKUP/RECOVERY DRILL: 2-of-3 shares, simulate node+home loss, recover node key, adopt log, decrypt content, continue'
    $shared = Join-Path $RootDir 'shared'
    $dirA = Join-Path $RootDir 'node-alpha'
    $dirB = Join-Path $RootDir 'node-bravo'
    $homeA = Join-Path $RootDir 'home-alpha'
    $sessionId = 'session-m17-main'
    $memorySession = 'session-m17-memory'
    New-LabHome $homeA 'M17-KEY-AGENTS' 'M17-KEY-WORKSPACE'
    Invoke-MockChat 'memory-then-text' $homeA $memorySession 'Remember the M17 key-recovery lab anchor.' -MemoryWrite -MemorySpace 'hand' | Out-Null
    Invoke-MockChat 'text-only' $homeA $sessionId 'Key recovery drill base turn.' | Out-Null
    $line = New-NodeLine $RootDir

    $claimA = Invoke-LinJSON @('node', 'claim', '--dir', $dirA, '--ttl', '10s', '--json') 'alpha claim'
    $expiresAt = [long]$claimA.lease.expires_at
    Check 'alpha claims epoch 1 before key backup' ($claimA.claimed -eq $true -and $claimA.lease.epoch -eq 1) "lease=$($claimA.lease | ConvertTo-Json -Compress)"
    $c1 = Invoke-LinJSON @('node', 'checkpoint', '--dir', $dirA, '--home', $homeA, '--replicate', '--note', 'C1 before key loss', '--json') 'alpha C1'
    Check 'C1 content seal exists before key loss' ($c1.content.bundle_sha256 -ne '') "content=$($c1.content | ConvertTo-Json -Compress)"

    $backupDir = Join-Path $RootDir 'key-backup'
    $backup = Invoke-LinJSON @('node', 'key', 'backup', '--dir', $dirA, '--out', $backupDir, '--shares', '3', '--threshold', '2', '--json') 'alpha key backup'
    Check 'key backup writes 3 shares with threshold 2' ($backup.threshold -eq 2 -and $backup.total -eq 3 -and (Get-Count $backup.files) -eq 3) "backup=$($backup | ConvertTo-Json -Compress)"
    Check 'key backup directory has a public manifest and 3 share files' ((Test-Path -LiteralPath (Join-Path $backupDir 'backup.json')) -and @(Get-ChildItem -LiteralPath $backupDir -Filter 'key-share-*.json').Count -eq 3) 'share files missing'
    Invoke-Expect 'key backup into shared transport refused' @('node', 'key', 'backup', '--dir', $dirA, '--out', (Join-Path $shared 'shares'), '--json') 4 'shared transport' | Out-Null

    # Distribute shares to separate holder directories (simulating separate people/locations).
    $holderDirs = @()
    for ($index = 1; $index -le 3; $index++) {
        $holder = Join-Path $RootDir ("holder-{0}" -f $index)
        New-Item -ItemType Directory -Force -Path $holder | Out-Null
        Copy-Item -LiteralPath (Join-Path $backupDir ("key-share-{0}-of-3.json" -f $index)) -Destination (Join-Path $holder 'key-share.json') -Force
        $holderDirs += $holder
    }
    Record ("shares distributed: " + (($holderDirs | ForEach-Object { $_ }) -join ', '))

    # Simulate loss of the primary node dir and home (transport survives; no release signed).
    $lostNode = Join-Path $RootDir 'lost-alpha-node'
    $lostHome = Join-Path $RootDir 'lost-alpha-home'
    Move-Item -LiteralPath $dirA -Destination $lostNode
    Move-Item -LiteralPath $homeA -Destination $lostHome
    Record "simulated loss: moved $dirA -> $lostNode and $homeA -> $lostHome"

    $recoveredDir = Join-Path $RootDir 'node-alpha-recovered'
    Invoke-Expect 'key restore with one share refused' @('node', 'key', 'restore', '--dir', (Join-Path $RootDir 'node-one-share'), '--shared', $shared, '--share', (Join-Path $holderDirs[0] 'key-share.json'), '--json') 4 'needs 2 shares' | Out-Null
    $keyRestore = Invoke-LinJSON @('node', 'key', 'restore', '--dir', $recoveredDir, '--shared', $shared, '--share', (Join-Path $holderDirs[0] 'key-share.json'), '--share', (Join-Path $holderDirs[2] 'key-share.json'), '--json') 'alpha key restore (shares 1+3)'
    Check '2 of 3 shares recover the same node identity' ($keyRestore.node.id -eq $line.AlphaId -and $keyRestore.shares_used -eq 2 -and $keyRestore.adopt_own_log -eq $true) "restore=$($keyRestore | ConvertTo-Json -Compress)"
    Record ("key restore: node={0} fingerprint={1} enc={2}" -f $keyRestore.node.id, $keyRestore.ed25519_fingerprint, $keyRestore.enc_fingerprint)

    $syncRecovered = Invoke-LinJSON @('node', 'sync', '--dir', $recoveredDir, '--json') 'recovered node sync (adopt own log)'
    Check 'recovered node adopts its verified own log from the transport once' ($syncRecovered.adopted_own_events -eq 3 -and $syncRecovered.status.health -eq 'ok' -and $syncRecovered.status.head.event -eq $c1.event) "adopted=$($syncRecovered.adopted_own_events) health=$($syncRecovered.status.health) head=$($syncRecovered.status.head.event)"
    $status = Invoke-LinJSON @('node', 'status', '--dir', $recoveredDir, '--json') 'recovered status'
    Check 'recovered node is authorized and healthy for the same line' ($status.authorized -eq $true -and $status.health -eq 'ok' -and $status.line -eq $line.Line -and $status.events -eq 3) "status=$($status.health) events=$($status.events)"

    Wait-PastExpiry $expiresAt 'original lease before the recovered node claims'
    $claimRecovered = Invoke-LinJSON @('node', 'claim', '--dir', $recoveredDir, '--ttl', '30s', '--json') 'recovered node claim epoch 2'
    Check 'the recovered node claims epoch 2 with the recovered key' ($claimRecovered.claimed -eq $true -and $claimRecovered.lease.epoch -eq 2) "lease=$($claimRecovered.lease | ConvertTo-Json -Compress)"

    $recoveredHome = Join-Path $RootDir 'home-alpha-recovered'
    $restoreContent = Invoke-LinJSON @('node', 'content', 'restore', '--dir', $recoveredDir, '--out', $recoveredHome, '--json') 'recovered node content restore'
    Check 'the recovered node decrypts C1 and rebuilds the home' ($restoreContent.verified -eq $true -and $restoreContent.checkpoint -eq $c1.event -and $restoreContent.memory_restored -eq $true) "restore=$($restoreContent | ConvertTo-Json -Compress)"
    Check 'recovered home has the sealed journal and workspace markers' ((Test-Path -LiteralPath (Find-SessionJournal $recoveredHome $sessionId)) -and (Read-TextFile (Join-Path $recoveredHome 'AGENTS.md')).Contains('M17-KEY-AGENTS') -and (Read-TextFile (Join-Path $recoveredHome 'workspace\note.txt')).Contains('M17-KEY-WORKSPACE')) 'recovered home content missing'
    $verifyRecovered = Invoke-LinJSON @('node', 'content', 'verify', '--dir', $recoveredDir, '--home', $recoveredHome, '--json') 'recovered home verify'
    Check 'recovered home verifies against C1' ($verifyRecovered.ok -eq $true) "verify=$($verifyRecovered | ConvertTo-Json -Compress)"

    Record 'recovered alpha continues the same session and checkpoints C2 under epoch 2'
    Invoke-MockChat 'text-only' $recoveredHome $sessionId 'Continuation turn on the key-recovered node.' | Out-Null
    $c2 = Invoke-LinJSON @('node', 'checkpoint', '--dir', $recoveredDir, '--home', $recoveredHome, '--replicate', '--note', 'C2 after key recovery continuation', '--json') 'recovered node checkpoint C2'
    Check 'the recovered node seals C2 on the same lineage under epoch 2' ($c2.checkpoint.epoch -eq 2 -and $c2.checkpoint.prev_checkpoint -eq $c1.event -and $c2.checkpoint.journal_digest -ne $c1.checkpoint.journal_digest) "C2=$($c2 | ConvertTo-Json -Compress)"
    $verifyC2 = Invoke-LinJSON @('node', 'content', 'verify', '--dir', $recoveredDir, '--home', $recoveredHome, '--json') 'recovered home verify C2'
    Check 'recovered home verifies against C2' ($verifyC2.ok -eq $true -and $verifyC2.checkpoint -eq $c2.event) "verify=$($verifyC2 | ConvertTo-Json -Compress)"
    Assert-JournalVerified $recoveredHome 'key-recovered home'

    # Negative cases: tampered share (checksum) and mixed shares from another node.
    $tamperedShare = Join-Path $RootDir 'tampered-share.json'
    $shareText = Read-TextFile (Join-Path $backupDir 'key-share-2-of-3.json')
    $shareObject = $shareText | ConvertFrom-Json
    $shareObject.share = ('0' * 64)
    Write-Utf8 $tamperedShare (($shareObject | ConvertTo-Json -Depth 8) + "`n")
    Invoke-Expect 'tampered share refused' @('node', 'key', 'restore', '--dir', (Join-Path $RootDir 'node-tampered'), '--shared', $shared, '--share', (Join-Path $holderDirs[0] 'key-share.json'), '--share', $tamperedShare, '--json') 3 'checksum' | Out-Null
    $bravoBackupDir = Join-Path $RootDir 'bravo-key-backup'
    $bravoBackup = Invoke-LinJSON @('node', 'key', 'backup', '--dir', $dirB, '--out', $bravoBackupDir, '--shares', '3', '--threshold', '2', '--json') 'bravo key backup'
    Invoke-Expect 'mixed shares from two nodes refused' @('node', 'key', 'restore', '--dir', (Join-Path $RootDir 'node-mixed'), '--shared', $shared, '--share', (Join-Path $holderDirs[0] 'key-share.json'), '--share', (Join-Path $bravoBackupDir 'key-share-1-of-3.json'), '--json') 3 'different nodes' | Out-Null

    $seed = (Read-TextFile (Join-Path $recoveredDir 'node.key')).Trim()
    Assert-SharedHasNoSecrets $shared $seed @('M17-KEY-AGENTS', 'M17-KEY-WORKSPACE', 'M17-MEMORY-MARKER-554') 'keyrecovery'
    Check 'no key share file entered the shared transport' (@(Get-ChildItem -LiteralPath $shared -Recurse -File -Filter 'key-share-*.json').Count -eq 0) 'share file in shared transport'

    Record ''
    Record ("KEY RECOVERY EVIDENCE: line={0} alpha={1} bravo={2}" -f $line.Line, $line.AlphaId, $line.BravoId)
    Record ("  backup={0} threshold={1}-of-{2} files={3}" -f $backupDir, $backup.threshold, $backup.total, ($backup.files -join ','))
    Record ("  recovered node={0} shares_used={1} fingerprint={2}" -f $keyRestore.node.id, $keyRestore.shares_used, $keyRestore.ed25519_fingerprint)
    Record ("  C1={0} bundle={1}" -f $c1.event, $c1.content.bundle_sha256)
    Record ("  C2={0} bundle={1}" -f $c2.event, $c2.content.bundle_sha256)
    Record ("  recovered home={0}" -f $recoveredHome)
}

# ---------------------------------------------------------------------------
# main
# ---------------------------------------------------------------------------

$exitCode = 1
$savedWorkRootExplicit = [bool]$WorkRoot
try {
    Step 'safety preconditions and build'
    if (-not $WorkRoot) { $WorkRoot = Join-Path $script:RepoRoot ('tmp-home\m17-run-' + (Get-Date -Format 'yyyyMMdd-HHmmss')) }
    $WorkRoot = [System.IO.Path]::GetFullPath($WorkRoot)
    Assert-PathUnder $WorkRoot $script:RepoRoot 'M17 temp work root'
    if ($WorkRoot.TrimEnd('\').Equals($script:RepoRoot.TrimEnd('\'), [System.StringComparison]::OrdinalIgnoreCase)) { throw 'work root must not be the repository root' }
    if (Test-Path -LiteralPath $WorkRoot) {
        $existing = @(Get-ChildItem -LiteralPath $WorkRoot -Force -ErrorAction SilentlyContinue)
        if ($existing.Count -gt 0) {
            if (-not $CleanWorkRoot) { throw "work root is not empty: $WorkRoot (choose a new -WorkRoot or pass -CleanWorkRoot)" }
            Remove-Item -Recurse -Force -LiteralPath $WorkRoot
        }
    }
    if (-not (Test-Path -LiteralPath (Join-Path $DshApp 'apps\cli\lib\bin.js'))) { throw "not a DSH install: $DshApp" }
    if (-not (Test-Path -LiteralPath (Join-Path $script:LinDir 'go.mod'))) { throw "tools\lin not found under $($script:RepoRoot)" }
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
    $script:NodePath = $NodePath
    $script:EvidenceDir = Join-Path $WorkRoot 'evidence'
    New-Item -ItemType Directory -Force -Path $WorkRoot, $script:EvidenceDir | Out-Null
    Record "repo:       $($script:RepoRoot)"
    Record "work root:  $WorkRoot"
    Record "DSH app:    $DshApp (imported read-only by the shipped reader/UI/web drills)"
    Record "DSH node:   $NodePath"
    Record "live home:  C:\Linhome\home is never read or written; live DSH is never signalled"
    Record "provider:   no provider call; loopback linmock only"

    Push-Location $script:LinDir
    try {
        $buildLin = Invoke-Native 'go' @('build', '-o', 'lin.exe', './cmd/lin')
        Check 'go build ./cmd/lin' ($buildLin.ExitCode -eq 0) (Format-Tail $buildLin.Output 10)
        $buildMock = Invoke-Native 'go' @('build', '-o', 'linmock.exe', './cmd/linmock')
        Check 'go build ./cmd/linmock' ($buildMock.ExitCode -eq 0) (Format-Tail $buildMock.Output 10)
    } finally {
        Pop-Location
    }

    Save-DshEnvironment
    $drills = @()
    if ($Only -eq 'all') { $drills = @('failover', 'partition', 'keyrecovery') } else { $drills = @($Only -split ',' | ForEach-Object { $_.Trim() }) }
    foreach ($drill in $drills) {
        $drillRoot = Join-Path $WorkRoot $drill
        New-Item -ItemType Directory -Force -Path $drillRoot | Out-Null
        $drillLogStart = $script:Log.Length
        switch ($drill) {
            'failover' { Invoke-FailoverDrill $drillRoot }
            'partition' { Invoke-PartitionDrill $drillRoot }
            'keyrecovery' { Invoke-KeyRecoveryDrill $drillRoot }
            default { throw "unknown drill $drill" }
        }
        $drillText = $script:Log.ToString().Substring($drillLogStart)
        Write-Utf8 (Join-Path $script:EvidenceDir ("{0}.txt" -f $drill)) $drillText
        Write-Utf8 (Join-Path $WorkRoot ("evidence-{0}.txt" -f $drill)) $drillText
    }

    $failed = @($script:Checks | Where-Object { -not $_.Ok })
    Record ''
    Record ("checks: {0} passed, {1} failed" -f ($script:Checks.Count - $failed.Count), $failed.Count)
    $evidence = Join-Path $WorkRoot 'evidence.txt'
    Write-Utf8 $evidence $script:Log.ToString()
    Record "evidence written to $evidence"
    Write-Output ("EVIDENCE_ROOT=" + $WorkRoot)
    Write-Output ("EVIDENCE_FILE=" + $evidence)
    if ($failed.Count -gt 0) { $exitCode = 1 } else { $exitCode = 0 }
} catch {
    Record ''
    Record ("ABORTED: " + $_.Exception.Message)
    Record $_.ScriptStackTrace
    $failed = @($script:Checks | Where-Object { -not $_.Ok })
    Record ("checks: {0} passed, {1} failed" -f ($script:Checks.Count - $failed.Count), $failed.Count)
    if ($WorkRoot) {
        try {
            $evidence = Join-Path $WorkRoot 'evidence.txt'
            Write-Utf8 $evidence $script:Log.ToString()
            Write-Host "evidence written to $evidence"
            Write-Host ("EVIDENCE_ROOT=" + $WorkRoot)
            Write-Host ("EVIDENCE_FILE=" + $evidence)
        } catch { }
    }
    $exitCode = 1
} finally {
    Stop-LinMock
    Restore-DshEnvironment
    if ($CleanWorkRoot -and $WorkRoot -and (Test-Path -LiteralPath $WorkRoot)) {
        $workRootFull = [System.IO.Path]::GetFullPath($WorkRoot)
        $repoFull = [System.IO.Path]::GetFullPath($script:RepoRoot)
        $safe = $workRootFull.StartsWith($repoFull + '\', [System.StringComparison]::OrdinalIgnoreCase)
        if ($safe -and ($savedWorkRootExplicit -or (Split-Path $workRootFull -Leaf) -like 'm17-run-*')) {
            Remove-Item -Recurse -Force -LiteralPath $WorkRoot -ErrorAction SilentlyContinue
            Write-Host "cleaned $WorkRoot"
        }
    } elseif ($WorkRoot) {
        Write-Host "temp root kept: $WorkRoot (delete it when done)"
    }
}
exit $exitCode
