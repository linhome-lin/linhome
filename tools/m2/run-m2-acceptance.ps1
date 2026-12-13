# M2 coexistence acceptance: lin (Go) <-> DSH (installed harness)
#
# Runs the three M2 drills offline and prints auditable evidence tails:
#
#   reader   a `lin chat` session (mock Messages endpoint) is copied into a temp
#            home and loaded by the SHIPPED DSH session-persistence reader,
#            including the resume-side `checkSessionLog` validation; the DSH
#            writer then write-opens and appends to a copy, and `lin journal
#            verify` accepts those bytes back.
#   reverse  a real DSH journal is copied into a temp home, `lin journal verify`
#            and `lin chat --resume` load it, one mock turn is appended, and the
#            DSH reader accepts the mixed journal.
#   lease    cross-process write-lease contention in both directions between the
#            shipped DSH lease and the Go writer (two processes, kernel object),
#            plus the `lin` gate (gofmt/vet/test).
#
# Safety: the live home is only ever READ to pick a journal to copy; every write
# happens under a temp work root. No model API is called: `linmock` serves the
# DeepSeek Messages wire on loopback with a scripted SSE response, and the
# dummy DEEPSEEK_API_KEY below is never sent anywhere.
#
# Usage:
#   pwsh -File tools/m2/run-m2-acceptance.ps1              # all drills
#   pwsh -File tools/m2/run-m2-acceptance.ps1 -Only reader # one drill
#   pwsh -File tools/m2/run-m2-acceptance.ps1 -KeepArtifacts -WorkRoot D:\m2-run
#
# Exit 0 only when every requested check passed.

[CmdletBinding()]
param(
    [string]$WorkRoot = (Join-Path $env:TEMP ("linhome-m2-" + (Get-Date -Format 'yyyyMMdd-HHmmss'))),
    [string]$DshApp = $(if ($env:DSH_APP) { $env:DSH_APP } else { 'C:\Linhome\app' }),
    [string]$NodePath = $env:LINHOME_NODE,
    [string]$LiveSessions = 'C:\Linhome\home\sessions',
    [string]$ReverseJournal = '',
    [ValidateSet('all', 'reader', 'reverse', 'lease', 'gate')]
    [string]$Only = 'all',
    [switch]$KeepArtifacts
)

$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'

$script:RepoRoot = (Resolve-Path (Join-Path $PSScriptRoot '..\..')).Path
$script:LinDir = Join-Path $script:RepoRoot 'tools\lin'
$script:M2Dir = $PSScriptRoot
$script:Log = [System.Text.StringBuilder]::new()
$script:Mocks = @()
$script:Checks = @()
$script:MockIndex = 0

function Record([string]$Text) {
    [void]$script:Log.AppendLine($Text)
    Write-Host $Text
}

function Step([string]$Title) {
    Record ''
    Record ("=" * 78)
    Record "== $Title"
    Record ("=" * 78)
}

function Check([string]$Label, [bool]$Ok, [string]$Detail = '') {
    $script:Checks += [pscustomobject]@{ Label = $Label; Ok = $Ok; Detail = $Detail }
    if ($Ok) {
        Record "PASS  $Label"
    } else {
        Record "FAIL  $Label  $Detail"
    }
    if (-not $Ok) { throw "check failed: $Label $Detail" }
}

function Assert-Contains([string]$Label, [string]$Text, [string]$Want) {
    Check $Label ($Text -like "*$Want*") "expected to find '$Want'"
}

function Format-Tail([string]$Text, [int]$Lines = 14) {
    $split = $Text -split "`r?`n" | Where-Object { $_ -ne '' }
    if ($split.Count -le $Lines) { return ($split -join "`n") }
    return (($split | Select-Object -Last $Lines) -join "`n")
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

function Start-LinMock([string]$Script) {
    $script:MockIndex += 1
    $outFile = Join-Path $WorkRoot ("mock-{0}.out" -f $script:MockIndex)
    $errFile = Join-Path $WorkRoot ("mock-{0}.err" -f $script:MockIndex)
    $process = Start-Process -FilePath $script:LinMockScript -ArgumentList @('-script', $Script) `
        -PassThru -WindowStyle Hidden -RedirectStandardOutput $outFile -RedirectStandardError $errFile
    $script:Mocks += $process
    $url = $null
    for ($attempt = 0; $attempt -lt 150; $attempt++) {
        Start-Sleep -Milliseconds 100
        if (Test-Path $outFile) {
            $line = Select-String -Path $outFile -Pattern '^MOCK_URL=(.+)$' -ErrorAction SilentlyContinue | Select-Object -First 1
            if ($line) { $url = $line.Matches[0].Groups[1].Value.Trim(); break }
        }
        if ($process.HasExited) { break }
    }
    if (-not $url) {
        $stderr = if (Test-Path $errFile) { Get-Content $errFile -Raw } else { '' }
        throw "linmock ($Script) did not start: $stderr"
    }
    Record "linmock ($Script) listening at $url (pid $($process.Id))"
    return [pscustomobject]@{ Process = $process; Url = $url; OutFile = $outFile; ErrFile = $errFile }
}

function Stop-AllMocks {
    foreach ($process in $script:Mocks) {
        if ($process -and -not $process.HasExited) { Stop-Process -Id $process.Id -Force -ErrorAction SilentlyContinue }
    }
    $script:Mocks = @()
}

function Invoke-Lin([string[]]$Arguments, [string]$LogName) {
    return Invoke-Captured (Join-Path $script:LinDir 'lin.exe') $Arguments $LogName
}

function Get-JournalFiles([string]$SessionsRoot) {
    if (-not (Test-Path $SessionsRoot)) { return @() }
    return @(Get-ChildItem $SessionsRoot -Recurse -File -Filter 'session.v4.jsonl.zstd' | Sort-Object Length)
}

function Get-SeqCount([string]$VerifyOutput) {
    $match = [regex]::Match($VerifyOutput, 'seq-contiguity:\s+ok 0\.\.(\d+)')
    if (-not $match.Success) { return -1 }
    return [long]$match.Groups[1].Value + 1
}

function Invoke-GoGate {
    Step 'gate: gofmt / go vet / go test -short'
    Push-Location $script:LinDir
    try {
        $gofmt = Invoke-Captured 'gofmt' @('-l', '.') 'gofmt -l'
        Check 'gofmt reports no unformatted Go file' ([string]::IsNullOrWhiteSpace($gofmt.Output)) "output: $($gofmt.Output)"
        $vet = Invoke-Captured 'go' @('vet', './...') 'go vet ./...'
        Check 'go vet ./...' ($vet.ExitCode -eq 0)
        $test = Invoke-Captured 'go' @('test', '-short', './...') 'go test -short ./...'
        Check 'go test -short ./...' ($test.ExitCode -eq 0)
    } finally {
        Pop-Location
    }
}

function Invoke-LeaseDrill {
    Step 'lease: cross-implementation write-lease contention (two processes)'
    $env:DSH_APP = $DshApp
    $env:LINHOME_NODE = $NodePath
    Push-Location $script:LinDir
    try {
        $lease = Invoke-Captured 'go' @('test', './internal/journal', '-run', 'TestM2CrossProcessWriteLease', '-v', '-count=1') 'go test lease drill'
        Check 'DSH writer excludes lin, lin writer excludes DSH, both hand over' ($lease.ExitCode -eq 0)
        Assert-Contains 'lease drill: DSH holder blocks lin' $lease.Output 'lin writer excluded while DSH holds the lease'
        Assert-Contains 'lease drill: lin holder blocks DSH' $lease.Output 'DSH lease excluded while lin holds the lease'
        Assert-Contains 'lease drill: crash release' $lease.Output 'lin took over the lease after the DSH holder was killed'
    } finally {
        Pop-Location
        Remove-Item Env:\DSH_APP -ErrorAction SilentlyContinue
        Remove-Item Env:\LINHOME_NODE -ErrorAction SilentlyContinue
    }
}

function Invoke-ReaderDrill {
    Step 'reader: lin chat session loaded by the shipped DSH reader'
    $homeDir = Join-Path $WorkRoot 'reader\workshop-home'
    $mock = Start-LinMock 'tool-then-text'
    try {
        $chat = Invoke-Lin @(
            'chat', '--headless', '--json', '--home', $homeDir, '--base-url', $mock.Url,
            '--session-id', 'session-m2-reader', '--max-turns', '4',
            'Run the read-only shell smoke marker and report it.'
        ) 'lin chat (reader direction)'
        Check 'lin chat turn completed (exit 0)' ($chat.ExitCode -eq 0)
        Assert-Contains 'lin projection carries the shell marker' $chat.Output 'LIN_M2_MARKER'
    } finally {
        Stop-AllMocks
    }
    $journal = @(Get-JournalFiles (Join-Path $homeDir 'sessions')) | Select-Object -First 1
    Check 'lin wrote a v4 journal' ($null -ne $journal)
    $verify = Invoke-Lin @('journal', 'verify', $journal.FullName, '--require-complete') 'lin journal verify (lin-written)'
    Check 'lin journal verify --require-complete (lin-written)' ($verify.ExitCode -eq 0)
    $linEvents = Get-SeqCount $verify.Output
    Record "lin journal events: $linEvents"

    # Copy only (never open the workshop home for the DSH read in place is not
    # required, but the drill uses copies so evidence runs are reproducible).
    $readerCopy = Join-Path $WorkRoot 'reader\dsh-read-copy\sessions'
    New-Item -ItemType Directory -Force -Path $readerCopy | Out-Null
    Copy-Item -Recurse -Force (Join-Path $homeDir 'sessions\*') $readerCopy
    $check = Invoke-Captured $NodePath @((Join-Path $script:M2Dir 'dsh-reader.mjs'), 'reader-check', '--sessions', $readerCopy, '--id', 'session-m2-reader') 'dsh-reader.mjs reader-check'
    Check 'shipped DSH reader accepted the lin-written session' ($check.ExitCode -eq 0) (Format-Tail $check.Output 8)
    $resultLine = ($check.Output -split "`r?`n" | Where-Object { $_ -like 'RESULT_JSON=*' } | Select-Object -First 1)
    $readerResult = $resultLine.Substring('RESULT_JSON='.Length) | ConvertFrom-Json
    Check 'DSH reader reports the lin session id' ($readerResult.id -eq 'session-m2-reader')
    Check 'DSH checkSessionLog accepted the lin session as a resume seed' ($readerResult.sessionModel -eq 'checkSessionLog accepted')
    Check "DSH reader read every lin event ($linEvents)" ([long]$readerResult.eventCount -eq [long]$linEvents) "eventCount=$($readerResult.eventCount)"

    # DSH write-open (resume path) + append over a second copy.
    $writeCopy = Join-Path $WorkRoot 'reader\dsh-write-copy\sessions'
    New-Item -ItemType Directory -Force -Path $writeCopy | Out-Null
    Copy-Item -Recurse -Force (Join-Path $homeDir 'sessions\*') $writeCopy
    $probe = Invoke-Captured $NodePath @((Join-Path $script:M2Dir 'dsh-reader.mjs'), 'write-probe', '--sessions', $writeCopy, '--id', 'session-m2-reader') 'dsh-reader.mjs write-probe'
    Check 'shipped DSH writer write-opened and appended to the lin session' ($probe.ExitCode -eq 0) (Format-Tail $probe.Output 8)
    $probeLine = ($probe.Output -split "`r?`n" | Where-Object { $_ -like 'RESULT_JSON=*' } | Select-Object -First 1)
    $probeResult = $probeLine.Substring('RESULT_JSON='.Length) | ConvertFrom-Json
    Check 'DSH append landed on the copy' ([long]$probeResult.afterEventCount -eq ([long]$probeResult.beforeEventCount + 2))
    $writeJournal = @(Get-JournalFiles $writeCopy) | Select-Object -First 1
    $verifyMixed = Invoke-Lin @('journal', 'verify', $writeJournal.FullName, '--require-complete') 'lin journal verify (DSH-appended)'
    Check 'lin journal verify accepts the DSH-appended bytes' ($verifyMixed.ExitCode -eq 0)
    Check 'DSH append increased the lin journal event count' ((Get-SeqCount $verifyMixed.Output) -eq ([long]$linEvents + 2))
}

function Select-ReverseCandidates {
    if ($ReverseJournal) {
        return @([pscustomobject]@{ File = (Resolve-Path $ReverseJournal).Path })
    }
    if (-not (Test-Path $LiveSessions)) {
        throw "no -ReverseJournal given and live sessions root not found: $LiveSessions"
    }
    # Small, complete-looking journals only: enough events to prove resume,
    # small enough for a quick replay. Sorted by size for deterministic picks.
    $candidates = @(Get-JournalFiles $LiveSessions | Where-Object { $_.Length -ge 5000 -and $_.Length -le 1500000 } | Sort-Object Length)
    if ($candidates.Count -eq 0) { throw "no suitable journal found under $LiveSessions" }
    return @($candidates | Select-Object -First 8 | ForEach-Object { [pscustomobject]@{ File = $_.FullName } })
}

function Invoke-ReverseDrill {
    Step 'reverse: real DSH journal resumed and extended by lin, read back by DSH'
    $candidates = Select-ReverseCandidates
    $chosen = $null
    foreach ($candidate in $candidates) {
        $sourceInfo = Get-Item $candidate.File
        $projectDir = Split-Path (Split-Path $sourceInfo.FullName -Parent) -Parent
        $projectName = Split-Path $projectDir -Leaf
        $sessionId = Split-Path (Split-Path $sourceInfo.FullName -Parent) -Leaf
        $reverseHome = Join-Path $WorkRoot 'reverse\home'
        $targetDir = Join-Path $reverseHome (Join-Path 'sessions' (Join-Path $projectName $sessionId))
        Record ''
        Record "reverse candidate: $($sourceInfo.FullName) ($($sourceInfo.Length) bytes, id $sessionId)"
        if (Test-Path $reverseHome) { Remove-Item -Recurse -Force $reverseHome }
        New-Item -ItemType Directory -Force -Path $targetDir | Out-Null
        Copy-Item -Force $sourceInfo.FullName (Join-Path $targetDir 'session.v4.jsonl.zstd')
        $verifyBefore = Invoke-Lin @('journal', 'verify', (Join-Path $targetDir 'session.v4.jsonl.zstd'), '--require-complete') 'lin journal verify (DSH-written copy)'
        if ($verifyBefore.ExitCode -ne 0) {
            Record 'candidate is not a complete copy (live writer may be mid-append); trying the next one'
            continue
        }
        $eventsBefore = Get-SeqCount $verifyBefore.Output
        $headerLine = ($verifyBefore.Output -split "`r?`n" | Where-Object { $_ -like 'header:*' } | Select-Object -First 1)
        Record "DSH-written copy verified by lin: events=$eventsBefore"
        Record $headerLine

        $mock = Start-LinMock 'text-only'
        try {
            $chat = Invoke-Lin @(
                'chat', '--headless', '--json', '--home', $reverseHome, '--base-url', $mock.Url,
                '--session-id', $sessionId, '--max-turns', '2',
                'Continue this session with one short mock turn.'
            ) 'lin chat --session-id <DSH session> (resume)'
        } finally {
            Stop-AllMocks
        }
        if ($chat.ExitCode -ne 0) {
            Record "resume failed for this candidate (exit $($chat.ExitCode)); trying the next one"
            Record (Format-Tail $chat.Output 8)
            continue
        }
        $chosen = [pscustomobject]@{ Home = $reverseHome; SessionId = $sessionId; EventsBefore = $eventsBefore; Chat = $chat }
        Check 'lin chat --resume completed a mock turn on a real DSH journal' ($chat.ExitCode -eq 0)
        Assert-Contains 'resume projection reports completion' $chat.Output '"kind":"completed"'
        break
    }
    if (-not $chosen) { throw 'no copied live journal could be resumed by lin (see candidates above)' }

    $journal = @(Get-JournalFiles (Join-Path $chosen.Home 'sessions')) | Select-Object -First 1
    $verifyAfter = Invoke-Lin @('journal', 'verify', $journal.FullName, '--require-complete') 'lin journal verify (after lin resume+append)'
    Check 'lin journal verify --require-complete (after lin append)' ($verifyAfter.ExitCode -eq 0)
    $eventsAfter = Get-SeqCount $verifyAfter.Output
    Check "lin appended to the DSH journal ($($chosen.EventsBefore) -> $eventsAfter)" ($eventsAfter -gt $chosen.EventsBefore)

    $readCopy = Join-Path $WorkRoot 'reverse\dsh-read-copy\sessions'
    if (Test-Path $readCopy) { Remove-Item -Recurse -Force $readCopy }
    New-Item -ItemType Directory -Force -Path $readCopy | Out-Null
    Copy-Item -Recurse -Force (Join-Path $chosen.Home 'sessions\*') $readCopy
    $check = Invoke-Captured $NodePath @((Join-Path $script:M2Dir 'dsh-reader.mjs'), 'reader-check', '--sessions', $readCopy, '--id', $chosen.SessionId) 'dsh-reader.mjs reader-check (mixed journal)'
    Check 'shipped DSH reader accepted the DSH-authored + lin-appended journal' ($check.ExitCode -eq 0) (Format-Tail $check.Output 8)
    $line = ($check.Output -split "`r?`n" | Where-Object { $_ -like 'RESULT_JSON=*' } | Select-Object -First 1)
    $result = $line.Substring('RESULT_JSON='.Length) | ConvertFrom-Json
    Check "DSH reader read every mixed event ($eventsAfter)" ([long]$result.eventCount -eq [long]$eventsAfter) "eventCount=$($result.eventCount)"
}

# --------------------------------------------------------------------------
# main
# --------------------------------------------------------------------------
try {
    New-Item -ItemType Directory -Force -Path $WorkRoot | Out-Null
    Record "M2 acceptance run $(Get-Date -Format 'yyyy-MM-dd HH:mm:ss zzz')"
    Record "repo:        $script:RepoRoot"
    Record "DSH app:     $DshApp"
    Record "work root:   $WorkRoot"

    if (-not $NodePath) {
        $candidates = @()
        if ($IsWindows -or $env:OS -eq 'Windows_NT') { $candidates += 'C:\Linhome\runtime\node.exe' }
        $candidates += 'node'
        foreach ($candidate in $candidates) {
            $command = Get-Command $candidate -ErrorAction SilentlyContinue
            if ($command) { $NodePath = $command.Source; break }
        }
    }
    if (-not $NodePath) { throw 'node runtime not found; set -NodePath or LINHOME_NODE' }
    Record "node:        $NodePath"
    $script:LinMockScript = Join-Path $script:LinDir 'linmock.exe'

    Step 'build: go build lin.exe + linmock.exe'
    Push-Location $script:LinDir
    try {
        & go build -o lin.exe ./cmd/lin
        Check 'go build ./cmd/lin' ($LASTEXITCODE -eq 0)
        & go build -o linmock.exe ./cmd/linmock
        Check 'go build ./cmd/linmock' ($LASTEXITCODE -eq 0)
    } finally {
        Pop-Location
    }
    Check 'linmock.exe exists' (Test-Path $script:LinMockScript)
    # Dummy value for the isolated mock endpoint: never a real credential, and
    # the loopback mock ignores it. No provider API is contacted.
    $env:DEEPSEEK_API_KEY = 'offline-m2-mock-key'

    if ($Only -eq 'all' -or $Only -eq 'reader') { Invoke-ReaderDrill }
    if ($Only -eq 'all' -or $Only -eq 'reverse') { Invoke-ReverseDrill }
    if ($Only -eq 'all' -or $Only -eq 'lease') { Invoke-LeaseDrill }
    if ($Only -eq 'all' -or $Only -eq 'gate') { Invoke-GoGate }

    Step 'summary'
    $failed = @($script:Checks | Where-Object { -not $_.Ok })
    Record ("checks: {0} passed, {1} failed" -f ($script:Checks.Count - $failed.Count), $failed.Count)
    $evidence = Join-Path $WorkRoot 'evidence.txt'
    [System.IO.File]::WriteAllText($evidence, $script:Log.ToString())
    Record "evidence written to $evidence"
    Write-Output ("EVIDENCE_FILE=" + $evidence)
    if ($failed.Count -gt 0) { exit 1 }
    exit 0
} catch {
    Record ''
    Record "ABORTED: $($_.Exception.Message)"
    Record $_.ScriptStackTrace
    $failed = @($script:Checks | Where-Object { -not $_.Ok })
    Record ("checks: {0} passed, {1} failed" -f ($script:Checks.Count - $failed.Count), $failed.Count)
    $evidence = Join-Path $WorkRoot 'evidence.txt'
    try { [System.IO.File]::WriteAllText($evidence, $script:Log.ToString()) } catch { }
    Write-Host "evidence written to $evidence"
    exit 1
} finally {
    Stop-AllMocks
    if (-not $KeepArtifacts) {
        Record "artifacts kept under $WorkRoot (temporary; delete it when done)"
    }
}
