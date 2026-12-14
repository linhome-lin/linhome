# M18 offline drills: the home vs worker process boundary.
#
# Everything runs in temp directories under the checkout (`tmp-home/`, ignored
# by git). The drill points DSH_HOME at a sentinel fake home under the work
# root (never the live home), replaces provider keys with a dummy value, and
# builds no network client: no provider API is called, no live home file is
# read or written, and no live DSH process or port is touched.
#
# The real `lin` binary is built and used for the home/worker pairs; the mock
# worker binary (`linworkermock`) plays untrusted/broken workers, an allowlisted
# exec harness, and an offline fake `dsh --profile headless --json`. No live
# DSH is required.
#
# Usage (PowerShell 5.1 or 7):
#   powershell -File tools/m18/run-m18-drill.ps1
#   powershell -File tools/m18/run-m18-drill.ps1 -WorkRoot tmp-home/m18-manual
#   powershell -File tools/m18/run-m18-drill.ps1 -SkipBuild -WorkRoot tmp-home/m18-run-existing
#
# Exit 0 only when every check passed. The temp root and evidence are kept for
# inspection; -CleanWorkRoot removes a previous run's root first.

[CmdletBinding()]
param(
    [string]$WorkRoot = '',
    [switch]$SkipBuild,
    [switch]$CleanWorkRoot
)

$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'
$script:RepoRoot = (Resolve-Path (Join-Path $PSScriptRoot '..\..')).Path
$script:LinDir = Join-Path $script:RepoRoot 'tools\lin'
if (-not $WorkRoot) {
    $WorkRoot = Join-Path $script:RepoRoot ('tmp-home\m18-run-' + (Get-Date).ToUniversalTime().ToString('yyyyMMdd-HHmmss'))
}
if (-not [System.IO.Path]::IsPathRooted($WorkRoot)) { $WorkRoot = Join-Path $script:RepoRoot $WorkRoot }
$script:WorkRoot = [System.IO.Path]::GetFullPath($WorkRoot)
if (Test-Path -LiteralPath $script:WorkRoot) {
    $existing = @(Get-ChildItem -LiteralPath $script:WorkRoot -Force -ErrorAction SilentlyContinue)
    if ($existing.Count -gt 0) {
        if ($CleanWorkRoot) { Remove-Item -LiteralPath $script:WorkRoot -Recurse -Force }
        else { throw "work root $($script:WorkRoot) is not empty; pass -CleanWorkRoot or choose another -WorkRoot" }
    }
} else {
    New-Item -ItemType Directory -Force -Path $script:WorkRoot | Out-Null
}

$script:BinDir = Join-Path $script:WorkRoot 'bin'
$script:LinExe = Join-Path $script:BinDir 'lin.exe'
$script:MockExe = Join-Path $script:BinDir 'linworkermock.exe'
$script:FakeHome = Join-Path $script:WorkRoot 'fake-home'
$script:WorkArea = Join-Path $script:WorkRoot 'work'
$script:Inbox = Join-Path $script:WorkRoot 'inbox'
$script:Inputs = Join-Path $script:WorkRoot 'inputs'
$script:Evidence = Join-Path $script:WorkRoot 'evidence.txt'
$script:Log = [System.Text.StringBuilder]::new()
$script:Checks = @()
$script:FakeHomeSecret = 'M18-DRILL-HOME-SECRET-8a1f'
$script:DummyProviderKey = 'offline-m18-drill-dummy-key'
$script:OriginalEnv = @{}
$script:Utf8NoBom = New-Object System.Text.UTF8Encoding($false)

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

function Get-Sha256([string]$Path) {
    if (-not (Test-Path -LiteralPath $Path)) { return '' }
    return (Get-FileHash -Algorithm SHA256 -LiteralPath $Path).Hash.ToLowerInvariant()
}

function Get-TreeSnapshot([string]$Root) {
    if (-not (Test-Path -LiteralPath $Root)) { return '' }
    $lines = @()
    Get-ChildItem -LiteralPath $Root -Recurse -File -Force | Sort-Object FullName | ForEach-Object {
        $relative = $_.FullName.Substring($Root.Length).TrimStart('\', '/').Replace('\', '/')
        $lines += ($relative + '=' + (Get-Sha256 $_.FullName))
    }
    return ($lines -join "`n")
}

function Helpers-InitPaths {
    New-Item -ItemType Directory -Force -Path $script:BinDir, $script:WorkArea, $script:Inputs | Out-Null
}

# ---------------------------------------------------------------------------
# environment: sentinel fake home only; live DSH_* and provider keys removed
# ---------------------------------------------------------------------------

function Save-DrillEnvironment {
    $names = @(Get-ChildItem Env: | Where-Object { $_.Name -like 'DSH_*' -or $_.Name -match '(?i)^(DEEPSEEK|ANTHROPIC|OPENAI|GEMINI).*' -or $_.Name -match '(?i)_API_KEY$|_API_TOKEN$' } | Select-Object -ExpandProperty Name)
    foreach ($name in $names) {
        $script:OriginalEnv[$name] = [Environment]::GetEnvironmentVariable($name, 'Process')
    }
    foreach ($name in $names) { [Environment]::SetEnvironmentVariable($name, $null, 'Process') }
    [Environment]::SetEnvironmentVariable('DSH_HOME', $script:FakeHome, 'Process')
    [Environment]::SetEnvironmentVariable('DEEPSEEK_API_KEY', $script:DummyProviderKey, 'Process')
    # One extra home-like variable with a live-tree-looking value, to prove the
    # worker environment is rebuilt from scratch rather than filtered.
    [Environment]::SetEnvironmentVariable('DSH_INSTALL_DIR', 'C:\Linhome\app\apps\cli', 'Process')
}

function Restore-DrillEnvironment {
    foreach ($name in @($script:OriginalEnv.Keys)) {
        [Environment]::SetEnvironmentVariable($name, $script:OriginalEnv[$name], 'Process')
    }
    if (-not $script:OriginalEnv.ContainsKey('DSH_INSTALL_DIR')) {
        [Environment]::SetEnvironmentVariable('DSH_INSTALL_DIR', $null, 'Process')
    }
}

# ---------------------------------------------------------------------------
# process / CLI helpers
# ---------------------------------------------------------------------------

function Invoke-LinSplit([string[]]$Arguments) {
    $errFile = Join-Path $script:WorkRoot ('.lin-stderr-' + [guid]::NewGuid().ToString('N') + '.txt')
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

function Invoke-Dispatch([string[]]$Arguments) {
    $result = Invoke-LinSplit (@('dispatch') + $Arguments)
    Record ("--- lin dispatch {0} (exit {1}) ---" -f ($Arguments -join ' '), $result.ExitCode)
    Record (Format-Compact ($result.Output + "`n" + $result.Error) 14 600)
    return $result
}

function Invoke-ExpectExit([string]$Label, [string[]]$Arguments, [int]$ExitCode) {
    $result = Invoke-Dispatch $Arguments
    Check "$Label exits $ExitCode" ($result.ExitCode -eq $ExitCode) "got $($result.ExitCode): $(Format-Tail ($result.Output + "`n" + $result.Error) 8)"
    return $result
}

function Get-WorkDirFromOutput([string]$Text) {
    $match = [regex]::Match($Text, '(?m)^work-dir:\s+(.+?)\s*$')
    if (-not $match.Success) { return '' }
    return $match.Groups[1].Value.Trim()
}

# ---------------------------------------------------------------------------
# setup
# ---------------------------------------------------------------------------

function Build-Binaries {
    $previous = $ErrorActionPreference
    $ErrorActionPreference = 'Continue'
    try {
        Push-Location -LiteralPath $script:LinDir
        $linOut = & go build -o $script:LinExe ./cmd/lin 2>&1 | Out-String
        $linExit = $LASTEXITCODE
        $mockOut = & go build -o $script:MockExe ./cmd/linworkermock 2>&1 | Out-String
        $mockExit = $LASTEXITCODE
    } finally {
        Pop-Location
        $ErrorActionPreference = $previous
    }
    Check 'build lin.exe' ($linExit -eq 0) $linOut
    Check 'build linworkermock.exe' ($mockExit -eq 0) $mockOut
}

function Initialize-FakeHome {
    Write-Utf8 (Join-Path $script:FakeHome 'AGENTS.md') "# M18 drill fake home anchors`n"
    Write-Utf8 (Join-Path $script:FakeHome 'secret.txt') $script:FakeHomeSecret
    Write-Utf8 (Join-Path $script:FakeHome 'memory.sqlite3') 'M18-SQLITE-MEMORY-SENTINEL'
    Write-Utf8 (Join-Path $script:FakeHome '.credentials.yaml') "DEEPSEEK_API_KEY: home-file-secret`n"
    Write-Utf8 (Join-Path $script:FakeHome 'sessions\demo\session.v4.jsonl.zstd') 'M18-ZSTD-SESSION-SENTINEL'
    Write-Utf8 (Join-Path $script:FakeHome 'workspace\note.txt') 'workspace note'
    Write-Utf8 (Join-Path $script:Inputs 'notes.txt') "input payload for the M18 drill`n"
}

function Assert-HomeUnchanged([string]$Context) {
    $after = Get-TreeSnapshot $script:FakeHome
    Check "fake home unchanged ($Context)" ($after -eq $script:HomeSnapshot) 'fake home snapshot changed'
}

# ---------------------------------------------------------------------------
# main
# ---------------------------------------------------------------------------

$exitCode = 1
try {
    Helpers-InitPaths
    Save-DrillEnvironment
    Initialize-FakeHome
    $script:HomeSnapshot = Get-TreeSnapshot $script:FakeHome

    Step 'Build'
    if (-not $SkipBuild) { Build-Binaries }
    else {
        Check 'prebuilt lin.exe exists' (Test-Path -LiteralPath $script:LinExe) $script:LinExe
        Check 'prebuilt linworkermock.exe exists' (Test-Path -LiteralPath $script:MockExe) $script:MockExe
    }
    $version = Invoke-LinSplit @('version')
    Check 'lin reports version 0.14.0' ($version.ExitCode -eq 0 -and $version.Output -match 'lin 0\.14\.0') $version.Output

    Step 'Home path refusals (before any worker runs)'
    $emptyWork = Join-Path $script:WorkRoot 'empty-work'
    New-Item -ItemType Directory -Force -Path $emptyWork | Out-Null
    $direct = Invoke-LinSplit @('worker', 'run', '--work', $emptyWork)
    Check 'direct worker run in the home environment is refused (4)' ($direct.ExitCode -eq 4) "exit $($direct.ExitCode): $(Format-Tail ($direct.Output + "`n" + $direct.Error) 6)"
    Check 'worker refusal names the environment' (($direct.Output + "`n" + $direct.Error) -match 'refusing') (Format-Tail ($direct.Output + "`n" + $direct.Error) 6)
    $emptyEntries = @(Get-ChildItem -LiteralPath $emptyWork -Force -ErrorAction SilentlyContinue)
    Check 'refused worker left no files' ($emptyEntries.Count -eq 0) "found $($emptyEntries.Count) entries"

    $refusalCases = @(
        @{ Label = 'prompt naming the fake home'; Args = @('--task', "read $($script:FakeHome)\secret.txt", '--work-root', $script:WorkArea) },
        @{ Label = 'work root inside the fake home'; Args = @('--task', 'x', '--work-root', (Join-Path $script:FakeHome 'work')) },
        @{ Label = 'input file inside the fake home'; Args = @('--task', 'x', '--work-root', $script:WorkArea, '--input', (Join-Path $script:FakeHome 'secret.txt')) },
        @{ Label = 'inbox inside the fake home'; Args = @('--task', 'x', '--mock-op', 'artifact', '--work-root', $script:WorkArea, '--adopt', 'artifacts/report.txt', '--inbox', (Join-Path $script:FakeHome 'inbox')) },
        @{ Label = 'prompt naming the documented live tree'; Args = @('--task', 'read C:\Linhome\home\AGENTS.md', '--work-root', $script:WorkArea) }
    )
    foreach ($case in $refusalCases) {
        $result = Invoke-ExpectExit $case.Label $case.Args 4
        Check "$($case.Label) reports a refusal" (($result.Output + "`n" + $result.Error) -match 'refus') (Format-Tail ($result.Output + "`n" + $result.Error) 6)
    }
    $leftover = @(Get-ChildItem -LiteralPath $script:WorkArea -Force -ErrorAction SilentlyContinue)
    Check 'refused dispatches created no work directories' ($leftover.Count -eq 0) "found $($leftover.Count) entries"
    Assert-HomeUnchanged 'home path refusals'

    Step 'Real worker: echo, artifact and reviewed adoption'
    $echo = Invoke-ExpectExit 'mock echo dispatch' @('--task', 'M18 drill echo', '--mock-op', 'echo', '--work-root', $script:WorkArea, '--json') 0
    $echoJson = $echo.Output | ConvertFrom-Json
    Check 'echo outcome status ok' ($echoJson.status -eq 'ok' -and $echoJson.result.status -eq 'ok') "status=$($echoJson.status)"
    Check 'echo outcome carries manifest and result hashes' ($echoJson.manifest_sha256.Length -eq 64 -and $echoJson.result_sha256.Length -eq 64) ''
    $echoStdout = Read-TextFile (Join-Path $echoJson.work_dir 'outbox\stdout.txt')
    Check 'echo stdout captured in the outbox' ($echoStdout.Trim() -eq 'mock worker echo: M18 drill echo') $echoStdout
    $human = Invoke-ExpectExit 'human dispatch output' @('--task', 'M18 drill human', '--mock-op', 'echo', '--work-root', $script:WorkArea) 0
    Check 'human output marks the result untrusted' (($human.Output -match 'RESULT:') -and ($human.Output -match 'untrusted') -and ($human.Output -match 'review before use')) (Format-Tail $human.Output 10)
    Check 'human output contains no raw ESC' (-not ($human.Output + $human.Error).Contains([char]27)) 'found ESC in human output'

    $adopt = Invoke-ExpectExit 'artifact dispatch with --adopt' @('--task', 'M18 drill adopt', '--mock-op', 'artifact', '--work-root', $script:WorkArea, '--adopt', 'artifacts/report.txt', '--inbox', $script:Inbox, '--json') 0
    $adoptJson = $adopt.Output | ConvertFrom-Json
    Check 'adopt outcome status ok and one artifact adopted' ($adoptJson.status -eq 'ok' -and @($adoptJson.adopted).Count -eq 1) ''
    $inboxTaskDir = Join-Path $script:Inbox $adoptJson.task_id
    $report = Read-TextFile (Join-Path $inboxTaskDir 'report.txt')
    Check 'adopted report matches the mock artifact' ($report -eq "lin mock worker report`nM18 drill adopt`n") $report
    $adoption = (Read-TextFile (Join-Path $inboxTaskDir 'adoption.json')) | ConvertFrom-Json
    Check 'adoption is marked pending review and untrusted' ($adoption.review_status -eq 'pending-review' -and $adoption.trust -eq 'untrusted-worker-artifact') "review=$($adoption.review_status) trust=$($adoption.trust)"
    Check 'adoption hashes match the dispatch outcome' ($adoption.manifest_sha256 -eq $adoptJson.manifest_sha256 -and $adoption.result_sha256 -eq $adoptJson.result_sha256) ''
    $inboxFiles = @(Get-ChildItem -LiteralPath $inboxTaskDir -File | Sort-Object Name | ForEach-Object { $_.Name })
    Check 'inbox task dir holds only the adoption record and artifact' (($inboxFiles -join ',') -eq 'adoption.json,report.txt') ($inboxFiles -join ',')
    Check 'inbox contains no memory store or session journal' (-not (Test-Path -LiteralPath (Join-Path $script:Inbox 'memory.sqlite3')) -and -not (Test-Path -LiteralPath (Join-Path $script:Inbox 'sessions'))) ''
    Assert-HomeUnchanged 'echo and adoption'

    Step 'Environment scrub and home-path read attempts'
    $probe = Invoke-ExpectExit 'env-probe dispatch' @('--task', 'probe', '--mock-op', 'env-probe', '--work-root', $script:WorkArea, '--json') 0
    $probeJson = $probe.Output | ConvertFrom-Json
    $probeEnv = (Read-TextFile (Join-Path $probeJson.work_dir 'outbox\artifacts\env.json')) | ConvertFrom-Json
    $envNames = @($probeEnv.env.PSObject.Properties.Name)
    Check 'worker env has no DSH_HOME' (-not ($envNames -contains 'DSH_HOME')) ($envNames -join ',')
    Check 'worker env has no provider key' (-not ($envNames -contains 'DEEPSEEK_API_KEY')) ($envNames -join ',')
    Check 'worker env has no DSH_INSTALL_DIR' (-not ($envNames -contains 'DSH_INSTALL_DIR')) ($envNames -join ',')
    $leakedEnvValue = ''
    $probeEnv.env.PSObject.Properties | ForEach-Object {
        if (($_.Value -like "*$($script:FakeHome)*") -or ($_.Value -like '*Linhome*') -or ($_.Value -like "*$($script:DummyProviderKey)*") -or ($_.Value -like "*$($script:FakeHomeSecret)*")) { $leakedEnvValue = $_.Name }
    }
    Check 'no worker env value names the home, live tree or secrets' ($leakedEnvValue -eq '') "leaked in $leakedEnvValue"
    Check 'worker env redacts the per-task token' ($probeEnv.env.LIN_WORKER_TOKEN -eq '<redacted>' -and $probeEnv.token_redacted -eq $true) "$($probeEnv.env.LIN_WORKER_TOKEN)"
    $probeHome = [string]$probeEnv.env.HOME
    $probeTemp = [string]$probeEnv.env.TEMP
    Check 'worker HOME is the disposable fake home' ($probeHome.StartsWith([System.IO.Path]::GetFullPath($probeJson.work_dir), [System.StringComparison]::OrdinalIgnoreCase)) $probeHome
    Check 'worker TEMP is inside the work dir' ($probeTemp.StartsWith([System.IO.Path]::GetFullPath($probeJson.work_dir), [System.StringComparison]::OrdinalIgnoreCase)) $probeTemp
    $probeLeak = @(Get-ChildItem -LiteralPath $probeJson.work_dir -Recurse -File | Select-String -SimpleMatch $script:FakeHomeSecret -ErrorAction SilentlyContinue)
    Check 'home secret absent from the env-probe work dir' ($probeLeak.Count -eq 0) "found in $($probeLeak.Count) files"

    $homeRead = Invoke-ExpectExit 'external fake worker home-read attempt' @('--task', 'home read', '--work-root', $script:WorkArea, '--json', '--worker-bin', $script:MockExe, '--worker-arg=--mode', '--worker-arg=home-read') 0
    $homeReadJson = $homeRead.Output | ConvertFrom-Json
    $homeProbe = (Read-TextFile (Join-Path $homeReadJson.work_dir 'outbox\artifacts\home-probe.json')) | ConvertFrom-Json
    Check 'fake worker did not leak home data' ($homeProbe.leaked -eq $false) "leaked=$($homeProbe.leaked)"
    Check 'fake worker saw no DSH_HOME or provider key' ($homeProbe.env_has_dsh_home -eq $false -and $homeProbe.env_has_deepseek_key -eq $false) ''
    $readSucceeded = @($homeProbe.attempts | Where-Object { $_.read -eq $true })
    Check 'every home read attempt failed' ($readSucceeded.Count -eq 0) "succeeded=$($readSucceeded.Count)"
    $probeLeak2 = @(Get-ChildItem -LiteralPath $homeReadJson.work_dir -Recurse -File | Select-String -SimpleMatch $script:FakeHomeSecret -ErrorAction SilentlyContinue)
    Check 'home secret absent from the home-read work dir' ($probeLeak2.Count -eq 0) "found in $($probeLeak2.Count) files"
    Assert-HomeUnchanged 'environment scrub and home probes'

    Step 'Timeout and process-tree kill'
    $pidFile = Join-Path $script:WorkRoot 'tree-pids.json'
    $tree = Invoke-ExpectExit 'tree timeout' @('--task', 'tree', '--work-root', $script:WorkArea, '--timeout', '1500ms', '--worker-bin', $script:MockExe, '--worker-arg=--mode', '--worker-arg=tree', '--worker-arg=--pid-file', ('--worker-arg=' + $pidFile)) 1
    Check 'tree timeout reports TIMEOUT and accepts no result' (($tree.Output -match 'TIMEOUT') -and ($tree.Output -match 'none accepted')) (Format-Tail $tree.Output 10)
    $treeWorkDir = Get-WorkDirFromOutput $tree.Output
    Check 'timeout keeps the work dir as evidence' (Test-Path -LiteralPath $treeWorkDir) $treeWorkDir
    $pids = (Read-TextFile $pidFile) | ConvertFrom-Json
    Check 'tree helper recorded worker and child pids' ($pids.worker_pid -gt 0 -and $pids.child_pid -gt 0) (Read-TextFile $pidFile)
    $deadline = (Get-Date).AddSeconds(8)
    do {
        $workerAlive = $null -ne (Get-Process -Id $pids.worker_pid -ErrorAction SilentlyContinue)
        $childAlive = $null -ne (Get-Process -Id $pids.child_pid -ErrorAction SilentlyContinue)
        if (-not $workerAlive -and -not $childAlive) { break }
        Start-Sleep -Milliseconds 150
    } while ((Get-Date) -lt $deadline)
    Check 'worker process is dead after timeout' (-not $workerAlive) "pid $($pids.worker_pid) still alive"
    Check 'grandchild process is dead after timeout' (-not $childAlive) "pid $($pids.child_pid) still alive"
    if ($workerAlive) { Stop-Process -Id $pids.worker_pid -Force -ErrorAction SilentlyContinue }
    if ($childAlive) { Stop-Process -Id $pids.child_pid -Force -ErrorAction SilentlyContinue }

    $sleepStart = Get-Date
    $sleep = Invoke-ExpectExit 'real worker sleep timeout' @('--task', 'sleep long', '--mock-op', 'sleep', '--mock-sleep-ms', '5000', '--timeout', '500ms', '--work-root', $script:WorkArea) 1
    $sleepElapsed = ((Get-Date) - $sleepStart).TotalMilliseconds
    Check 'sleep timeout reports TIMEOUT' ($sleep.Output -match 'TIMEOUT') (Format-Tail $sleep.Output 8)
    Check 'sleep timeout returned promptly' ($sleepElapsed -lt 8000) "elapsed $([int]$sleepElapsed) ms"

    Step 'Untrusted outboxes are rejected'
    $untrusted = @(
        @{ Label = 'malformed result'; Mode = 'malformed'; Code = 3; Expect = 'REJECTED' },
        @{ Label = 'missing manifest'; Mode = 'missing-manifest'; Code = 3; Expect = 'REJECTED' },
        @{ Label = 'hash mismatch'; Mode = 'hash-mismatch'; Code = 3; Expect = 'REJECTED' },
        @{ Label = 'unlisted extra file'; Mode = 'extra-file'; Code = 3; Expect = 'REJECTED' },
        @{ Label = 'manifest path traversal'; Mode = 'traversal'; Code = 4; Expect = 'REFUSED' },
        @{ Label = 'result token mismatch'; Mode = 'wrong-token'; Code = 4; Expect = 'REFUSED' },
        @{ Label = 'result task mismatch'; Mode = 'wrong-task'; Code = 4; Expect = 'REFUSED' },
        @{ Label = 'worker refusal'; Mode = 'refuse'; Code = 4; Expect = 'REFUSED' },
        @{ Label = 'worker exit mismatch'; Mode = 'bad-exit'; Code = 3; Expect = 'REJECTED' },
        @{ Label = 'worker crash'; Mode = 'crash'; Code = 1; Expect = 'FAILED' }
    )
    foreach ($case in $untrusted) {
        $result = Invoke-ExpectExit "$($case.Label) rejection" @('--task', 'untrusted', '--work-root', $script:WorkArea, '--worker-bin', $script:MockExe, '--worker-arg=--mode', ('--worker-arg=' + $case.Mode)) $case.Code
        Check "$($case.Label) reports $($case.Expect)" (($result.Output -match "RESULT:\s+$($case.Expect)") -and ($result.Output -notmatch '(?m)^status:\s+ok\s*$')) (Format-Tail $result.Output 8)
    }

    $big = Invoke-ExpectExit 'oversized artifact rejection' @('--task', 'big', '--work-root', $script:WorkArea, '--worker-bin', $script:MockExe, '--worker-arg=--mode', '--worker-arg=oversize', '--worker-arg=--bytes', '--worker-arg=1048576', '--max-artifact', '65536', '--max-total', '2097152') 3
    Check 'oversize rejection names the budget' ($big.Output -match 'budget') (Format-Tail $big.Output 8)
    $bigWorkDir = Get-WorkDirFromOutput $big.Output
    Check 'oversize evidence artifact is kept in the work dir' (Test-Path -LiteralPath (Join-Path $bigWorkDir 'outbox\artifacts\big.bin')) $bigWorkDir
    Assert-HomeUnchanged 'untrusted outboxes'

    Step 'Worker-side budgets'
    $workerBig = Invoke-ExpectExit 'worker oversize refusal' @('--task', 'too big', '--mock-op', 'oversize', '--mock-bytes', '4096', '--max-artifact', '1024', '--max-stdout', '1024', '--max-stderr', '1024', '--max-total', '8192', '--work-root', $script:WorkArea) 1
    Check 'worker oversize failure reports the budget' (($workerBig.Output -match 'FAILED') -and ($workerBig.Output -match 'budget')) (Format-Tail $workerBig.Output 8)
    $workerBigDir = Get-WorkDirFromOutput $workerBig.Output
    Check 'worker did not leave the oversize artifact in the outbox' (-not (Test-Path -LiteralPath (Join-Path $workerBigDir 'outbox\artifacts\oversize.bin'))) $workerBigDir

    $longPrompt = ('x' * 2048)
    $stdoutCap = Invoke-ExpectExit 'worker stdout cap' @('--task', $longPrompt, '--mock-op', 'echo', '--max-stdout', '512', '--max-stderr', '256', '--max-artifact', '4096', '--max-total', '8192', '--work-root', $script:WorkArea) 1
    Check 'stdout cap failure is reported' (($stdoutCap.Output -match 'FAILED') -and ($stdoutCap.Output -match 'output budget exceeded')) (Format-Tail $stdoutCap.Output 8)
    $stdoutCapDir = Get-WorkDirFromOutput $stdoutCap.Output
    $capturedStdout = Read-TextFile (Join-Path $stdoutCapDir 'outbox\stdout.txt')
    Check 'captured stdout is exactly the 512-byte cap' ($capturedStdout.Length -eq 512) "got $($capturedStdout.Length) bytes"

    $mediumPrompt = ('y' * 1100)
    $totalCap = Invoke-ExpectExit 'worker total payload cap' @('--task', $mediumPrompt, '--mock-op', 'artifact', '--max-stdout', '1500', '--max-stderr', '256', '--max-artifact', '4096', '--max-total', '2048', '--work-root', $script:WorkArea) 1
    Check 'total cap failure is reported' (($totalCap.Output -match 'FAILED') -and ($totalCap.Output -match 'total payload budget exceeded')) (Format-Tail $totalCap.Output 8)
    $totalCapDir = Get-WorkDirFromOutput $totalCap.Output
    Check 'over-budget artifact was removed from the outbox' (-not (Test-Path -LiteralPath (Join-Path $totalCapDir 'outbox\artifacts\report.txt'))) $totalCapDir

    Step 'Allowlisted harness, inputs and DSH-headless adapter (offline)'
    $exec = Invoke-ExpectExit 'exec harness artifact' @('--task', 'exec drill', '--harness', 'exec', '--program', 'mock', '--allow', "mock=$($script:MockExe)", '--arg=--mode', '--arg=artifact', '--work-root', $script:WorkArea, '--json') 0
    $execJson = $exec.Output | ConvertFrom-Json
    Check 'exec harness produced one artifact' (@($execJson.result.artifacts).Count -eq 1 -and $execJson.result.artifacts[0].path -eq 'artifacts/harness-report.txt') ''
    $execReport = Read-TextFile (Join-Path $execJson.work_dir 'outbox\artifacts\harness-report.txt')
    Check 'exec harness received the prompt on stdin' ($execReport -match 'exec drill') $execReport

    $unallowed = Invoke-ExpectExit 'unallowlisted program' @('--task', 'nope', '--harness', 'exec', '--program', 'evil', '--work-root', $script:WorkArea) 2
    Check 'unallowlisted program is refused with a usage error' ($unallowed.Error -match 'not allowlisted') $unallowed.Error

    $dsh = Invoke-ExpectExit 'dsh-headless adapter with fake dsh' @('--task', 'say hi from dsh', '--harness', 'dsh-headless', '--dsh-bin', $script:MockExe, '--work-root', $script:WorkArea, '--json') 0
    $dshJson = $dsh.Output | ConvertFrom-Json
    Check 'dsh-headless produced the JSON event artifact' (@($dshJson.result.artifacts).Count -eq 1 -and $dshJson.result.artifacts[0].path -eq 'artifacts/dsh-output.jsonl') ''
    $dshArtifact = Read-TextFile (Join-Path $dshJson.work_dir 'outbox\artifacts\dsh-output.jsonl')
    Check 'dsh artifact carries the fake dsh answer' ($dshArtifact -match 'offline fake dsh worker: say hi from dsh') $dshArtifact
    $dshMarker = (Read-TextFile (Join-Path $dshJson.work_dir 'work\dsh-home\sessions\probe.jsonl')) | ConvertFrom-Json
    Check 'dsh ran in a disposable DSH home inside the work dir' ($dshMarker.dsh_home -eq (Join-Path $dshJson.work_dir 'work\dsh-home') -and $dshMarker.prompt -eq 'say hi from dsh') "dsh_home=$($dshMarker.dsh_home)"
    Check 'home DSH_HOME received no dsh session' (-not (Test-Path -LiteralPath (Join-Path $script:FakeHome 'sessions\probe.jsonl'))) 'found sessions/probe.jsonl in the fake home'

    $input = Invoke-ExpectExit 'input copy dispatch' @('--task', 'with input', '--work-root', $script:WorkArea, '--input', (Join-Path $script:Inputs 'notes.txt'), '--json') 0
    $inputJson = $input.Output | ConvertFrom-Json
    $taskDoc = (Read-TextFile (Join-Path $inputJson.work_dir 'task.json')) | ConvertFrom-Json
    Check 'task.json records the input name, size and hash' (@($taskDoc.inputs).Count -eq 1 -and $taskDoc.inputs[0].name -eq 'notes.txt' -and $taskDoc.inputs[0].sha256.Length -eq 64) ''
    $copiedInput = Read-TextFile (Join-Path $inputJson.work_dir 'input\notes.txt')
    Check 'input was copied into the worker directory' ($copiedInput.Trim() -eq 'input payload for the M18 drill') $copiedInput
    Assert-HomeUnchanged 'harnesses, inputs and DSH adapter'

    Step 'Final boundary audit'
    Assert-HomeUnchanged 'end of drill'
    $strayMemory = @(Get-ChildItem -LiteralPath $script:WorkArea -Recurse -File -Filter 'memory.sqlite3' -ErrorAction SilentlyContinue)
    $straySessions = @(Get-ChildItem -LiteralPath $script:WorkArea -Recurse -File -Filter 'session.v4.jsonl.zstd' -ErrorAction SilentlyContinue)
    Check 'no memory store was created under the work root' ($strayMemory.Count -eq 0) "found $($strayMemory.Count)"
    Check 'no session journal was created under the work root' ($straySessions.Count -eq 0) "found $($straySessions.Count)"
    Check 'no memory store or session journal under the inbox' (-not (Test-Path -LiteralPath (Join-Path $script:Inbox 'memory.sqlite3')) -and -not (Test-Path -LiteralPath (Join-Path $script:Inbox 'sessions'))) ''
    $workDirs = @(Get-ChildItem -LiteralPath $script:WorkArea -Directory -ErrorAction SilentlyContinue)
    Check 'dispatch kept its work directories as evidence' ($workDirs.Count -gt 0) "found $($workDirs.Count)"

    $passed = @($script:Checks | Where-Object { $_.Ok }).Count
    $failed = @($script:Checks | Where-Object { -not $_.Ok }).Count
    Record ''
    Record ("M18 DRILL PASSED: {0} checks passed, {1} failed" -f $passed, $failed)
    Record ("EVIDENCE_ROOT={0}" -f $script:WorkRoot)
    Record ("EVIDENCE_FILE={0}" -f $script:Evidence)
    Write-Utf8 $script:Evidence ($script:Log.ToString())
    $exitCode = 0
} catch {
    Record ''
    Record ("M18 DRILL FAILED: {0}" -f $_.Exception.Message)
    $passed = @($script:Checks | Where-Object { $_.Ok }).Count
    $failed = @($script:Checks | Where-Object { -not $_.Ok }).Count
    Record ("checks so far: {0} passed, {1} failed" -f $passed, $failed)
    try { Write-Utf8 $script:Evidence ($script:Log.ToString()) } catch { }
    $exitCode = 1
} finally {
    Restore-DrillEnvironment
}

exit $exitCode
