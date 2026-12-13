<#
.SYNOPSIS
M6 context-compaction acceptance drill: build lin, run a real workshop session
against a loopback mock Messages endpoint, compact it with `lin compact`, then
prove the shipped DSH reader/writer accepts the compacted journal.

Every artifact lives under a fresh temp work root: no live home is opened, no
DSH process is started, and no provider API is contacted (the mock endpoint is a
loopback server from cmd/linmock with a dummy in-process script; no key is read
for it).

Usage:
  & .\tools\m6\run-m6-drill.ps1                 # temp work root, prints PASS/FAIL lines
  & .\tools\m6\run-m6-drill.ps1 -WorkRoot D:\tmp\m6 -Keep
  & .\tools\m6\run-m6-drill.ps1 -SkipBuild      # reuse lin.exe/linmock.exe in the work root

Exit codes: 0 all checks passed, 1 a check failed, 2 missing prerequisite.
#>
[CmdletBinding()]
param(
  [string]$WorkRoot,
  [switch]$Keep,
  [switch]$SkipBuild
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'

$script:Failures = 0
$script:Checks = 0

function Pass([string]$Label, [string]$Detail = '') {
  $script:Checks++
  if ($Detail -ne '') { Write-Output ("PASS  $Label ($Detail)") } else { Write-Output ("PASS  $Label") }
}

function Fail([string]$Label, [string]$Detail = '') {
  $script:Checks++
  $script:Failures++
  if ($Detail -ne '') { Write-Output ("FAIL  $Label ($Detail)") } else { Write-Output ("FAIL  $Label") }
}

function Expect([string]$Label, [bool]$Ok, [string]$Detail = '') {
  if ($Ok) { Pass $Label $Detail } else { Fail $Label $Detail }
}

$repoRoot = Split-Path -Parent (Split-Path -Parent $PSScriptRoot)
$linRoot = Join-Path $repoRoot 'tools\lin'
$readerScript = Join-Path $PSScriptRoot 'dsh-compaction-reader.mjs'
if (-not (Test-Path $readerScript)) { Write-Error "missing $readerScript"; exit 2 }

$node = $env:LINHOME_NODE
if (-not $node) {
  $candidates = @('C:\Linhome\runtime\node.exe', 'node')
  foreach ($candidate in $candidates) {
    $resolved = Get-Command $candidate -ErrorAction SilentlyContinue
    if ($resolved) { $node = $resolved.Source; break }
  }
}
if (-not $node) { Write-Error 'node runtime not found; set LINHOME_NODE'; exit 2 }
$dshApp = $env:DSH_APP
if (-not $dshApp) {
  if (Test-Path 'C:\Linhome\app') { $dshApp = 'C:\Linhome\app' } else { Write-Error 'set DSH_APP to the installed DeepSeek Harness tree'; exit 2 }
}
if (-not (Test-Path (Join-Path $dshApp 'packages\session\session-persistence-jsonl\lib\index.js'))) {
  Write-Error "installed DSH modules not found under $dshApp"; exit 2
}
$env:DSH_APP = $dshApp

if (-not $WorkRoot) { $WorkRoot = Join-Path $env:TEMP ('lin-m6-drill-' + [guid]::NewGuid().ToString('N').Substring(0, 8)) }
New-Item -ItemType Directory -Path $WorkRoot -Force | Out-Null
$homeDir = Join-Path $WorkRoot 'workshop-home'
$sid = 'session-m6-drill-0001'
$long = ('alpha detail ' * 110)
$linExe = Join-Path $WorkRoot 'lin.exe'
$mockExe = Join-Path $WorkRoot 'linmock.exe'

$mock = $null
Push-Location $linRoot
try {
  if (-not $SkipBuild) {
    & go build -o $linExe ./cmd/lin
    if ($LASTEXITCODE -ne 0) { throw 'go build ./cmd/lin failed' }
    & go build -o $mockExe ./cmd/linmock
    if ($LASTEXITCODE -ne 0) { throw 'go build ./cmd/linmock failed' }
  }
  if (-not (Test-Path $linExe) -or -not (Test-Path $mockExe)) { throw 'lin.exe/linmock.exe missing; run without -SkipBuild' }
  Pass 'built lin.exe and linmock.exe'

  $mockOut = Join-Path $WorkRoot 'mock.out'
  $mockErr = Join-Path $WorkRoot 'mock.err'
  $mock = Start-Process -FilePath $mockExe -ArgumentList '-script', 'text-only' -RedirectStandardOutput $mockOut -RedirectStandardError $mockErr -PassThru -NoNewWindow
  $mockURL = $null
  for ($attempt = 0; $attempt -lt 100; $attempt++) {
    Start-Sleep -Milliseconds 100
    if (Test-Path $mockOut) {
      $line = Get-Content $mockOut -ErrorAction SilentlyContinue | Where-Object { $_ -like 'MOCK_URL=*' } | Select-Object -First 1
      if ($line) { $mockURL = $line.Substring('MOCK_URL='.Length); break }
    }
  }
  if (-not $mockURL) { throw 'linmock did not print MOCK_URL' }
  Pass 'loopback mock Messages endpoint started' $mockURL

  for ($turn = 1; $turn -le 3; $turn++) {
    $task = "REQUEST-$turn " + $long
    $out = & $linExe chat --home $homeDir --base-url $mockURL --max-tokens 128 --headless --json --session-id $sid $task 2>&1
    if ($LASTEXITCODE -ne 0) { throw ("chat turn {0} failed: {1}" -f $turn, ($out -join "`n")) }
  }
  Pass 'three-turn workshop session written by lin chat (mock endpoint)'

  $compactOut = & $linExe compact --home $homeDir --session-id $sid --base-url $mockURL --context-window 4096 --headroom-tokens 64 --retain-tokens 100 --summary-max-tokens 256 2>&1
  $compactExit = $LASTEXITCODE
  Write-Output '--- lin compact ---'
  Write-Output ($compactOut -join "`n")
  Expect 'lin compact committed a compaction transaction' ($compactExit -eq 0 -and (($compactOut -join "`n") -like '*RESULT:*COMPACTED*'))

  $session = Get-ChildItem -Path (Join-Path $homeDir 'sessions') -Recurse -Filter 'session.v4.jsonl.zstd' |
    Where-Object { $_.FullName -like "*$sid*" } | Select-Object -First 1
  if (-not $session) { throw 'compacted session journal not found' }

  $verifyOut = & $linExe journal verify $session.FullName --require-complete 2>&1
  $verifyText = $verifyOut -join "`n"
  Write-Output '--- lin journal verify --require-complete ---'
  Write-Output $verifyText
  Expect 'lin journal verify --require-complete accepts the compacted journal' ($LASTEXITCODE -eq 0 -and $verifyText -like '*RESULT:*VERIFIED*')

  $readerOut = & $node $readerScript compaction-check --sessions (Join-Path $homeDir 'sessions') --id $sid --write-probe 2>&1
  $readerText = $readerOut -join "`n"
  Write-Output '--- shipped DSH compaction reader ---'
  Write-Output $readerText
  $resultLine = ($readerText -split "`n" | Where-Object { $_ -like 'RESULT_JSON=*' } | Select-Object -First 1)
  $result = $null
  if ($resultLine) { $result = $resultLine.Substring('RESULT_JSON='.Length) | ConvertFrom-Json }
  $readerOk = $LASTEXITCODE -eq 0 -and $result -and $result.ok -eq $true
  Expect 'shipped DSH reader accepts the compacted journal' ([bool]$readerOk)
  if ($result -and $result.ok -eq $true) {
    Expect 'checkSessionLog accepts the compacted journal as a resume seed' ($result.sessionModel -eq 'checkSessionLog accepted')
    Expect 'validateSessionLog replays the compacted surface' ($result.surfaceValidation -eq 'validateSessionLog accepted')
    Expect 'the DSH surface fold reports one positional replacement' ($result.surfaceNodes -ge 2)
    Expect 'the DSH write handle continues the compacted session' ($result.writeProbe.afterEventCount -eq ($result.eventCount + 2))
  }

  $snapRoot = Join-Path $homeDir 'snapshots\linhome-compaction'
  $snapshots = @(Get-ChildItem $snapRoot -Directory -ErrorAction SilentlyContinue)
  Expect 'a verified pre-compaction restore point exists' ($snapshots.Count -eq 1) ($snapshots.Count.ToString() + ' snapshot(s)')
  if ($snapshots.Count -ge 1) {
    $snapshot = $snapshots | Sort-Object Name -Descending | Select-Object -First 1
    $manifestPath = Join-Path $snapshot.FullName 'manifest.json'
    $hashPath = Join-Path $snapshot.FullName 'manifest.sha256'
    $journalCopy = Join-Path $snapshot.FullName 'session.v4.jsonl.zstd'
    $manifest = Get-Content $manifestPath -Raw | ConvertFrom-Json
    $declaredHash = (Get-Content $hashPath -Raw).Split(' ')[0]
    $actualHash = (Get-FileHash $manifestPath -Algorithm SHA256).Hash.ToLowerInvariant()
    $copyHash = (Get-FileHash $journalCopy -Algorithm SHA256).Hash.ToLowerInvariant()
    Expect 'the restore point manifest hash matches manifest.json' ($declaredHash -eq $actualHash)
    Expect 'the restore point journal copy matches the manifest' ($copyHash -eq $manifest.files[0].sha256)
    Expect 'the restore point records the pre-compaction event count' ($manifest.journal.eventCount -gt 0)
    Write-Output '--- restore point manifest ---'
    Write-Output (Get-Content $manifestPath -Raw)
  }
} catch {
  Fail 'M6 drill runtime' $_.Exception.Message
} finally {
  if ($mock -and -not $mock.HasExited) { Stop-Process -Id $mock.Id -Force -ErrorAction SilentlyContinue }
  Pop-Location
  if (-not $Keep -and $WorkRoot -like (Join-Path $env:TEMP 'lin-m6-drill-*')) {
    Remove-Item -LiteralPath $WorkRoot -Recurse -Force -ErrorAction SilentlyContinue
  }
}

Write-Output ("checks: {0} passed, {1} failed" -f ($script:Checks - $script:Failures), $script:Failures)
if ($script:Failures -gt 0) { exit 1 }
exit 0
