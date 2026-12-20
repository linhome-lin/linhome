# M25 offline drill: portable home / continuity & migration drill.
#
# Exercises the real `lin` binary's `lin home export|verify|import|continuity|
# status` against staged fake homes and the offline fixture builder
# (cmd/linm25mock). No model, provider, network call, GPU, real training or
# live home is used. All paths are under the gitignored work directory.
#
#   powershell -NoProfile -ExecutionPolicy Bypass -File tools\m25\run-m25-drill.ps1
#
# Exit 0 only when every check passes. The work directory is removed on success
# unless -KeepWork is given; evidence is printed to stdout and summarised.
param(
  [string]$WorkDir = '',
  [switch]$KeepWork,
  [switch]$SkipBuild
)

$ErrorActionPreference = 'Continue'
$repo = Split-Path -Parent (Split-Path -Parent $PSScriptRoot)
$linDir = Join-Path $repo 'tools\lin'
if (-not $WorkDir) { $WorkDir = Join-Path $repo 'tools\m25\work\drill' }
$lin = Join-Path $linDir 'lin.exe'
$mock = Join-Path $linDir 'linm25mock.exe'
$utf8 = New-Object System.Text.UTF8Encoding($false)

$script:Passed = 0
$script:Failed = 0
function Assert-True {
  param([string]$Name, [bool]$Condition, [string]$Detail = '')
  if ($Condition) { $script:Passed++; Write-Host ("[PASS] " + $Name) }
  else { $script:Failed++; Write-Host ("[FAIL] " + $Name + " " + $Detail) }
}
function Invoke-Lin {
  param([string[]]$Arguments)
  $output = & $lin @Arguments 2>&1 | Out-String
  return @{ Code = $LASTEXITCODE; Output = $output }
}
function Invoke-Mock {
  param([string[]]$Arguments)
  $output = & $mock @Arguments 2>&1 | Out-String
  return @{ Code = $LASTEXITCODE; Output = $output }
}
function Write-Text {
  param([string]$Path, [string]$Text)
  $parent = Split-Path -Parent $Path
  if ($parent -and -not (Test-Path -LiteralPath $parent)) { New-Item -ItemType Directory -Force -Path $parent | Out-Null }
  [System.IO.File]::WriteAllText($Path, $Text, $utf8)
}
function Read-Text {
  param([string]$Path)
  return [System.IO.File]::ReadAllText($Path, $utf8)
}
function Get-TreeHash {
  param([string]$Root)
  $parts = @()
  if (Test-Path -LiteralPath $Root) {
    Get-ChildItem -LiteralPath $Root -Recurse -File | Sort-Object FullName | ForEach-Object {
      $relative = $_.FullName.Substring($Root.Length)
      $hash = (Get-FileHash -LiteralPath $_.FullName -Algorithm SHA256).Hash.ToLower()
      $parts += ($relative + '=' + $hash)
    }
  }
  return ($parts -join ';')
}
function Get-FileSHA {
  param([string]$Path)
  return (Get-FileHash -LiteralPath $Path -Algorithm SHA256).Hash.ToLower()
}
function Copy-Tree {
  param([string]$Source, [string]$Target)
  if (Test-Path -LiteralPath $Target) { Remove-Item -LiteralPath $Target -Recurse -Force }
  Copy-Item -LiteralPath $Source -Destination $Target -Recurse -Force
}
function ConvertFrom-JsonOutput {
  param($Result)
  return ($Result.Output | ConvertFrom-Json)
}

if (-not $SkipBuild) {
  Push-Location $linDir
  & go build -o $lin ./cmd/lin
  $build1 = $LASTEXITCODE
  & go build -o $mock ./cmd/linm25mock
  $build2 = $LASTEXITCODE
  Pop-Location
  if ($build1 -ne 0 -or $build2 -ne 0 -or -not (Test-Path $lin) -or -not (Test-Path $mock)) {
    Write-Host 'M25 drill: build failed'
    exit 1
  }
}
if (-not (Test-Path $lin) -or -not (Test-Path $mock)) {
  Write-Host 'M25 drill: lin.exe or linm25mock.exe missing; run without -SkipBuild'
  exit 1
}

if (Test-Path -LiteralPath $WorkDir) { Remove-Item -LiteralPath $WorkDir -Recurse -Force }
New-Item -ItemType Directory -Force -Path $WorkDir | Out-Null
$savedHome = $env:DSH_HOME
$savedLinHome = $env:LIN_HOME
$env:DSH_HOME = ''
$env:LIN_HOME = ''

$srcHome = Join-Path $WorkDir 'home-src'
$project = '--D-Projects-m25-drill--'
$sessionId = 'session-m25-drill-0001'
$journalPath = Join-Path $srcHome ('sessions\' + $project + '\' + $sessionId + '\session.v4.jsonl.zstd')
$secretSentinels = @('M25-DRILL-SECRET-SENTINEL-91c7', 'M25-DRILL-MEDICAL-SENTINEL-2b4e', 'M25-DRILL-DPAPI-SENTINEL-5a1f', 'sk-M25DRILLSECRETPLACEHOLDER0123456789')

Write-Host '== M25 offline drill (portable home: staged fake home, fake bank, sentinel live fences) =='
$r = Invoke-Lin @('version')
Assert-True 'lin version is 0.20.0' (($r.Code -eq 0) -and ($r.Output -match 'lin 0\.20\.0')) $r.Output
$r = Invoke-Lin @('--help')
Assert-True 'root help lists home/M25 and keeps board/adapters/M24' (($r.Code -eq 0) -and ($r.Output -match 'lin home <export\|verify\|import\|continuity\|status>') -and ($r.Output -match 'M25 portable home') -and ($r.Output -match 'M24 adapter bank \+ router') -and ($r.Output -match 'M22 Lin state indicator')) $r.Output
$r = Invoke-Lin @('home', '--help')
Assert-True 'home help lists commands, no-copies D11 and safe boundaries' (($r.Code -eq 0) -and ($r.Output -match 'lin home export') -and ($r.Output -match 'lin home verify') -and ($r.Output -match 'lin home import') -and ($r.Output -match 'lin home continuity check') -and ($r.Output -match 'lin home status') -and ($r.Output -match 'no-copies rule \(D11\)') -and ($r.Output -match 'data continuity only')) $r.Output

# 1. Build a staged fake home (journals, memory, board, anchors, book list,
# fake adapter bank) plus excluded categories carrying sentinels.
New-Item -ItemType Directory -Force -Path $srcHome | Out-Null
Write-Text (Join-Path $srcHome 'AGENTS.md') "# M25 drill anchors`n`nYou are Lin; migration is continuation, not cloning.`n"
Write-Text (Join-Path $srcHome 'LIN-ANCHORS.md') "# Lin anchor keys`n`n- one line`n- no copies (D11)`n"
Write-Text (Join-Path $srcHome 'PLAN.md') "# Plan`n`nM25 portable home drill.`n"
Write-Text (Join-Path $srcHome 'README.md') "# Home README`n`nStaged fake home for the M25 drill.`n"
Write-Text (Join-Path $srcHome 'line.json') '{"schemaVersion":1,"lineId":"lin-m25-drill","name":"Lin","createdAt":"2026-12-04T08:00:00Z"}'"`n"
Write-Text (Join-Path $srcHome 'BOOKS.md') "- Book one`n- Book two`n"
Write-Text (Join-Path $srcHome 'books\list.json') '{"books":[{"title":"Book one"},{"title":"Book two"},{"title":"Book three"}]}'"`n"
# Excluded categories (must never be exported).
Write-Text (Join-Path $srcHome '.credentials.yaml') "version: 1`nrecords:`n  token:`n    secret: $($secretSentinels[3])`n"
Write-Text (Join-Path $srcHome 'secrets.txt') "M25-DRILL-SECRET-SENTINEL-91c7`n"
Write-Text (Join-Path $srcHome 'medical\notes.md') "M25-DRILL-MEDICAL-SENTINEL-2b4e`n"
Write-Text (Join-Path $srcHome 'medical-record.json') '{"sentinel":"M25-DRILL-MEDICAL-SENTINEL-2b4e"}'"`n"
Write-Text (Join-Path $srcHome 'creds.dpapi') 'M25-DRILL-DPAPI-SENTINEL-5a1f'
Write-Text (Join-Path $srcHome 'profiles\web\package.json') '{"name":"web"}'"`n"
Write-Text (Join-Path $srcHome 'snapshots\old\AGENTS.md') "# excluded snapshot`n"
Write-Text (Join-Path $srcHome 'workspace\project.txt') "excluded workspace`n"
Write-Text (Join-Path $srcHome 'attachments\v1\object.bin') 'binary'
Write-Text (Join-Path $srcHome 'storages\schedule.json') '{"unit":{"name":"schedule"}}'"`n"

$r = Invoke-Mock @('journal', '--out', $journalPath, '--session-id', $sessionId, '--events', '6')
Assert-True 'fixture journal built (6 events)' (($r.Code -eq 0) -and (Test-Path -LiteralPath $journalPath)) $r.Output
$r = Invoke-Mock @('memory', '--out', (Join-Path $srcHome 'memory.sqlite3'), '--entries', '3')
Assert-True 'fixture memory built (3 entries)' (($r.Code -eq 0) -and (Test-Path -LiteralPath (Join-Path $srcHome 'memory.sqlite3'))) $r.Output
$r = Invoke-Mock @('board', '--out', (Join-Path $srcHome 'board-state.json'), '--self', '--notes', '2')
Assert-True 'fixture board built (self + 2 notes)' (($r.Code -eq 0) -and (Test-Path -LiteralPath (Join-Path $srcHome 'board-state.json'))) $r.Output
$r = Invoke-Mock @('bank', '--out', (Join-Path $srcHome 'adapters'), '--id', 'self-v1', '--active', '--weight-bytes', '128')
Assert-True 'fake adapter bank built (self-v1 active + fake weight file)' (($r.Code -eq 0) -and (Test-Path -LiteralPath (Join-Path $srcHome 'adapters\adapter-bank.json')) -and (Test-Path -LiteralPath (Join-Path $srcHome 'adapters\bank\self-v1\adapter\adapter_model.safetensors'))) $r.Output
$srcBefore = Get-TreeHash $srcHome

# 2. Status (read-only) and export from the staged source.
$r = Invoke-Lin @('home', 'status', '--home', $srcHome, '--json')
$status = ConvertFrom-JsonOutput $r
Assert-True 'status reports line, anchors, journals, memory, board, adapters, books' (($r.Code -eq 0) -and ($status.line.id -eq 'lin-m25-drill') -and ($status.exportable -eq $true) -and ($status.journal.files -eq 1) -and ($status.journal.events -eq 6) -and ($status.memory.entries -eq 3) -and ($status.board.selfPresent -eq $true) -and ($status.adapters.entries.Count -eq 1) -and ($status.books.entries -ge 1)) $r.Output
Assert-True 'status identity keys include AGENTS.md, LIN-ANCHORS.md and board.self' (($status.identityKeys -contains 'AGENTS.md') -and ($status.identityKeys -contains 'LIN-ANCHORS.md') -and ($status.identityKeys -contains 'board.self')) ($status.identityKeys -join ',')

$bundle = Join-Path $WorkDir 'bundle'
$r = Invoke-Lin @('home', 'export', '--home', $srcHome, '--out', $bundle, '--operator', 'dima', '--json')
$export = ConvertFrom-JsonOutput $r
Assert-True 'export succeeds and self-verifies' (($r.Code -eq 0) -and ($export.action -eq 'export') -and ($export.verifyResult -eq 'PASS') -and ($export.lineId -eq 'lin-m25-drill') -and ($export.readOnlySource -eq $false)) $r.Output
Assert-True 'export counts: 6 journal events, 3 memories, board self, 1 adapter active' (($export.counts.journalEntries -eq 6) -and ($export.counts.memoryEntries -eq 3) -and ($export.counts.boardState -eq 1) -and ($export.counts.boardSelf -eq 1) -and ($export.counts.adapters -eq 1) -and ($export.counts.adapterActive -eq 1)) ($export.counts | ConvertTo-Json -Compress)
Assert-True 'export states weights are not included' (($export.weightsIncluded -eq $false) -and ($export.weightsMetadata -eq $false)) $r.Output
Assert-True 'bundle has manifest.json, manifest.sha256 and home/' ((Test-Path -LiteralPath (Join-Path $bundle 'manifest.json')) -and (Test-Path -LiteralPath (Join-Path $bundle 'manifest.sha256')) -and (Test-Path -LiteralPath (Join-Path $bundle 'home')))
$manifest = Read-Text (Join-Path $bundle 'manifest.json') | ConvertFrom-Json
Assert-True 'manifest schemaVersion 1, kind, lineId, toolVersion 0.20.0' (($manifest.schemaVersion -eq 1) -and ($manifest.kind -eq 'linhome-portable-home') -and ($manifest.lineId -eq 'lin-m25-drill') -and ($manifest.toolVersion -eq '0.20.0')) $r.Output
Assert-True 'manifest.sha256 matches manifest.json bytes' ((Read-Text (Join-Path $bundle 'manifest.sha256')).StartsWith((Get-FileSHA (Join-Path $bundle 'manifest.json'))))
$bundleHome = Join-Path $bundle 'home'
$bundleFiles = @(Get-ChildItem -LiteralPath $bundleHome -Recurse -File | ForEach-Object { $_.FullName.Substring($bundleHome.Length).TrimStart('\').Replace('\', '/') })
Assert-True 'bundle carries journal, memory, board, anchors, adapters evidence and book list' (($bundleFiles -contains 'AGENTS.md') -and ($bundleFiles -contains 'LIN-ANCHORS.md') -and ($bundleFiles -contains 'PLAN.md') -and ($bundleFiles -contains 'README.md') -and ($bundleFiles -contains 'line.json') -and ($bundleFiles -contains 'BOOKS.md') -and ($bundleFiles -contains 'books/list.json') -and ($bundleFiles -contains 'memory.sqlite3') -and ($bundleFiles -contains 'board-state.json') -and ($bundleFiles -contains ('sessions/' + $project + '/' + $sessionId + '/session.v4.jsonl.zstd')) -and ($bundleFiles -contains 'adapters/adapter-bank.json') -and ($bundleFiles -contains 'adapters/bank/self-v1/manifest.json') -and ($bundleFiles -contains 'adapters/bank/self-v1/run-manifest.json') -and ($bundleFiles -contains 'adapters/bank/self-v1/eval-verdict.json')) ($bundleFiles -join ', ')
Assert-True 'bundle excludes credentials, secrets, DPAPI, medical, profiles, snapshots, workspace, attachments, schedules' ((-not ($bundleFiles -contains '.credentials.yaml')) -and (-not ($bundleFiles -contains 'secrets.txt')) -and (-not ($bundleFiles -contains 'creds.dpapi')) -and (-not ($bundleFiles -contains 'medical/notes.md')) -and (-not ($bundleFiles -contains 'medical-record.json')) -and (-not ($bundleFiles -contains 'profiles/web/package.json')) -and (-not ($bundleFiles -contains 'snapshots/old/AGENTS.md')) -and (-not ($bundleFiles -contains 'workspace/project.txt')) -and (-not ($bundleFiles -contains 'attachments/v1/object.bin')) -and (-not ($bundleFiles -contains 'storages/schedule.json'))) ($bundleFiles -join ', ')
Assert-True 'bundle contains no weight bytes (adapter_model.safetensors absent)' (-not ($bundleFiles -contains 'adapters/bank/self-v1/adapter/adapter_model.safetensors'))
$bundleText = ''
Get-ChildItem -LiteralPath $bundle -Recurse -File | ForEach-Object { $bundleText += (Read-Text $_.FullName) }
Assert-True 'no secret/medical/DPAPI sentinel appears anywhere in the bundle' (($bundleText -notmatch 'M25-DRILL-SECRET-SENTINEL-91c7') -and ($bundleText -notmatch 'M25-DRILL-MEDICAL-SENTINEL-2b4e') -and ($bundleText -notmatch 'M25-DRILL-DPAPI-SENTINEL-5a1f') -and ($bundleText -notmatch 'M25DRILLSECRETPLACEHOLDER'))
Assert-True 'export left the source home byte-identical' ((Get-TreeHash $srcHome) -eq $srcBefore)

# 3. Verify.
$r = Invoke-Lin @('home', 'verify', $bundle)
Assert-True 'verify PASS on the clean bundle' (($r.Code -eq 0) -and ($r.Output -match 'RESULT:\s+PASS') -and ($r.Output -match 'check file-hashes: ok') -and ($r.Output -match 'check secrets: ok') -and ($r.Output -match 'check adapters: ok')) $r.Output
$r = Invoke-Lin @('home', 'verify', $bundle, '--json')
$verify = ConvertFrom-JsonOutput $r
Assert-True 'verify --json result PASS, manifestMatches, counts, zero issues' (($r.Code -eq 0) -and ($verify.result -eq 'PASS') -and ($verify.manifestMatches -eq $true) -and ($verify.issues.Count -eq 0) -and ($verify.counts.journalEntries -eq 6) -and ($verify.counts.memoryEntries -eq 3)) $r.Output
$r = Invoke-Lin @('home', 'verify', $bundle, '--json')
Assert-True 'verify does not report a weight artifact as present' (($verify.weightsIncluded -eq $false) -and ($verify.counts.totalBytes -gt 0)) $r.Output

# 4. Tamper detection.
$tamper = Join-Path $WorkDir 'tamper-journal'
Copy-Tree $bundle $tamper
$tamperJournal = Join-Path $tamper ('home\sessions\' + $project + '\' + $sessionId + '\session.v4.jsonl.zstd')
$bytes = [System.IO.File]::ReadAllBytes($tamperJournal)
$bytes[$bytes.Length - 1] = $bytes[$bytes.Length - 1] -bxor 0xFF
[System.IO.File]::WriteAllBytes($tamperJournal, $bytes)
$r = Invoke-Lin @('home', 'verify', $tamper, '--json')
$tamperReport = ConvertFrom-JsonOutput $r
Assert-True 'tampered journal byte -> verify FAIL (exit 3)' (($r.Code -eq 3) -and ($tamperReport.result -eq 'FAIL') -and (@($tamperReport.issues | Where-Object { $_.code -eq 'file' -and $_.path -match 'session\.v4\.jsonl\.zstd' }).Count -ge 1)) $r.Output
$tamper = Join-Path $WorkDir 'tamper-secret'
Copy-Tree $bundle $tamper
Write-Text (Join-Path $tamper 'home\secrets.txt') "M25-DRILL-SECRET-SENTINEL-91c7`n"
$r = Invoke-Lin @('home', 'verify', $tamper, '--json')
$tamperReport = ConvertFrom-JsonOutput $r
Assert-True 'planted secret file -> verify FAIL naming secrets.txt (value withheld)' (($r.Code -eq 3) -and ($tamperReport.result -eq 'FAIL') -and (@($tamperReport.issues | Where-Object { $_.code -eq 'secret' -and $_.path -eq 'secrets.txt' }).Count -ge 1) -and ($r.Output -notmatch 'M25-DRILL-SECRET-SENTINEL-91c7')) $r.Output
$tamper = Join-Path $WorkDir 'tamper-weight'
Copy-Tree $bundle $tamper
Write-Text (Join-Path $tamper 'home\adapters\bank\self-v1\adapter\adapter_model.safetensors') 'fake weight bytes'
$r = Invoke-Lin @('home', 'verify', $tamper, '--json')
$tamperReport = ConvertFrom-JsonOutput $r
Assert-True 'weight bytes planted in bundle -> verify FAIL' (($r.Code -eq 3) -and ($tamperReport.result -eq 'FAIL') -and (@($tamperReport.issues | Where-Object { $_.code -eq 'weights' -or $_.code -eq 'file' }).Count -ge 1)) $r.Output
$tamper = Join-Path $WorkDir 'tamper-manifest-sha'
Copy-Tree $bundle $tamper
Write-Text (Join-Path $tamper 'manifest.sha256') ((('0' * 64) + '  manifest.json' + "`n"))
$r = Invoke-Lin @('home', 'verify', $tamper)
Assert-True 'manifest.sha256 mismatch -> verify FAIL (exit 3)' (($r.Code -eq 3) -and ($r.Output -match 'RESULT:\s+FAIL') -and ($r.Output -match 'manifest-sha256')) $r.Output
$tamper = Join-Path $WorkDir 'tamper-count'
Copy-Tree $bundle $tamper
$m = Read-Text (Join-Path $tamper 'manifest.json') | ConvertFrom-Json
$m.counts.journalEntries = 99
Write-Text (Join-Path $tamper 'manifest.json') (($m | ConvertTo-Json -Depth 20) + "`n")
Write-Text (Join-Path $tamper 'manifest.sha256') ((Get-FileSHA (Join-Path $tamper 'manifest.json')) + '  manifest.json' + "`n")
$r = Invoke-Lin @('home', 'verify', $tamper)
Assert-True 'tampered count with re-hashed manifest -> verify FAIL on counts' (($r.Code -eq 3) -and ($r.Output -match 'counts')) $r.Output

# 5. Export variants: weights metadata pointer and secret refusal.
$bundleWeights = Join-Path $WorkDir 'bundle-weights'
$r = Invoke-Lin @('home', 'export', '--home', $srcHome, '--out', $bundleWeights, '--operator', 'dima', '--include-weights-metadata', '--json')
$exportWeights = ConvertFrom-JsonOutput $r
Assert-True 'export --include-weights-metadata records metadata=true, weightsIncluded=false' (($r.Code -eq 0) -and ($exportWeights.weightsMetadata -eq $true) -and ($exportWeights.weightsIncluded -eq $false)) $r.Output
$pointerPath = Join-Path $bundleWeights 'home\adapters\weights-pointer.json'
Assert-True 'weights pointer exists and lists expected weight path/hash without bytes' ((Test-Path -LiteralPath $pointerPath) -and ((Read-Text $pointerPath) -match 'adapter_model\.safetensors') -and ((Read-Text $pointerPath) -match '"sha256"') -and (-not (Test-Path -LiteralPath (Join-Path $bundleWeights 'home\adapters\bank\self-v1\adapter\adapter_model.safetensors'))))
$r = Invoke-Lin @('home', 'verify', $bundleWeights, '--json')
Assert-True 'weights-metadata bundle verifies PASS' (($r.Code -eq 0) -and ((ConvertFrom-JsonOutput $r).result -eq 'PASS')) $r.Output

$secretHome = Join-Path $WorkDir 'home-secret'
Copy-Tree $srcHome $secretHome
$secretValue = 'sk-M25DRILLREALPLACEHOLDERSECRET0123456789ABCDEF'
$agents = Read-Text (Join-Path $secretHome 'AGENTS.md')
Write-Text (Join-Path $secretHome 'AGENTS.md') ($agents + "`nleaked: " + $secretValue + "`n")
$bundleSecret = Join-Path $WorkDir 'bundle-secret'
$r = Invoke-Lin @('home', 'export', '--home', $secretHome, '--out', $bundleSecret, '--operator', 'dima')
Assert-True 'secret-shaped content in an anchor -> export refused (exit 4), value not printed, nothing written' (($r.Code -eq 4) -and ($r.Output -match 'secret-like') -and ($r.Output -match 'AGENTS\.md') -and ($r.Output -notmatch 'M25DRILLREALPLACEHOLDER') -and (-not (Test-Path -LiteralPath $bundleSecret))) $r.Output

# 6. Live-home fences and the read-only live-source gate.
$liveHome = Join-Path $WorkDir 'live-sentinel'
New-Item -ItemType Directory -Force -Path $liveHome | Out-Null
Write-Text (Join-Path $liveHome 'sentinel.txt') "M25-DRILL-LIVE-SENTINEL-6d2c`n"
$liveBefore = Get-TreeHash $liveHome
$env:DSH_HOME = $liveHome
$r = Invoke-Lin @('home', 'export', '--home', $liveHome, '--out', (Join-Path $WorkDir 'bundle-live-denied'), '--operator', 'dima', '--confirm')
Assert-True 'live home as export source is refused without --allow-live-source (exit 4)' (($r.Code -eq 4) -and ($r.Output -match 'live home') -and (-not (Test-Path -LiteralPath (Join-Path $WorkDir 'bundle-live-denied')))) $r.Output
$r = Invoke-Lin @('home', 'import', '--in', $bundle, '--target', (Join-Path $liveHome 'home'), '--operator', 'dima', '--confirm')
Assert-True 'live home as import target is refused (exit 4)' (($r.Code -eq 4) -and ($r.Output -match 'live home')) $r.Output
$r = Invoke-Lin @('home', 'status', '--home', $liveHome)
Assert-True 'status on a live home is refused without --allow-live-source (exit 4)' (($r.Code -eq 4) -and ($r.Output -match 'live home')) $r.Output
$r = Invoke-Lin @('home', 'continuity', 'check', '--before', $liveHome, '--after', $bundle)
Assert-True 'continuity on a live before-home is refused without --allow-live-source (exit 4)' (($r.Code -eq 4) -and ($r.Output -match 'live home')) $r.Output
$r = Invoke-Lin @('home', 'status', '--home', $liveHome, '--allow-live-source', '--json')
Assert-True 'status --allow-live-source reads live home read-only' (($r.Code -eq 0) -and ((ConvertFrom-JsonOutput $r).readOnlySource -eq $true)) $r.Output
Assert-True 'live sentinel home is byte-identical after refused reads' ((Get-TreeHash $liveHome) -eq $liveBefore)
$env:DSH_HOME = ''

# Read-only export from the staged source while it is itself the DSH_HOME fence.
$env:DSH_HOME = $srcHome
$bundleLive = Join-Path $WorkDir 'bundle-live-source'
$r = Invoke-Lin @('home', 'export', '--home', $srcHome, '--out', $bundleLive, '--operator', 'dima', '--confirm')
Assert-True 'live source still refused without --allow-live-source (exit 4)' (($r.Code -eq 4) -and ($r.Output -match 'live home')) $r.Output
$r = Invoke-Lin @('home', 'export', '--home', $srcHome, '--out', $bundleLive, '--allow-live-source')
Assert-True '--allow-live-source without --operator/--confirm is refused (exit 4)' (($r.Code -eq 4) -and ($r.Output -match '--operator|--confirm')) $r.Output
$r = Invoke-Lin @('home', 'export', '--home', $srcHome, '--out', $bundleLive, '--allow-live-source', '--operator', 'dima', '--confirm', '--json')
$liveExport = ConvertFrom-JsonOutput $r
Assert-True 'explicit read-only live-source export succeeds and records the flag/fence' (($r.Code -eq 0) -and ($liveExport.readOnlySource -eq $true) -and ($liveExport.liveFence -match 'home-src')) $r.Output
Assert-True 'live-source export left the source home byte-identical' ((Get-TreeHash $srcHome) -eq $srcBefore)
Assert-True 'live-source export includes no secrets/medical/weights' ((-not (Test-Path -LiteralPath (Join-Path $bundleLive 'home\secrets.txt'))) -and (-not (Test-Path -LiteralPath (Join-Path $bundleLive 'home\medical\notes.md'))) -and (-not (Test-Path -LiteralPath (Join-Path $bundleLive 'home\adapters\bank\self-v1\adapter\adapter_model.safetensors'))))
$r = Invoke-Lin @('home', 'verify', $bundleLive)
Assert-True 'read-only live-source bundle verifies PASS' (($r.Code -eq 0) -and ($r.Output -match 'RESULT:\s+PASS')) $r.Output
$env:DSH_HOME = ''
Assert-True 'source home is byte-identical after the live-read gate' ((Get-TreeHash $srcHome) -eq $srcBefore)

# 7. Import gates, dry run, backup/replace, empty target.
$target = Join-Path $WorkDir 'target'
$r = Invoke-Lin @('home', 'import', '--in', $bundle, '--target', $target, '--operator', 'dima')
Assert-True 'import without --confirm is refused (exit 4)' (($r.Code -eq 4) -and ($r.Output -match '--confirm') -and (-not (Test-Path -LiteralPath $target))) $r.Output
$r = Invoke-Lin @('home', 'import', '--in', $bundle, '--target', $target, '--confirm')
Assert-True 'import without --operator is refused (exit 4)' (($r.Code -eq 4) -and ($r.Output -match '--operator')) $r.Output
$r = Invoke-Lin @('home', 'import', '--in', $bundle, '--target', $target, '--dry-run', '--json')
$dry = ConvertFrom-JsonOutput $r
Assert-True 'import --dry-run verifies and plans without writing' (($r.Code -eq 0) -and ($dry.dryRun -eq $true) -and ($dry.filesRestored -eq $manifest.counts.files) -and (-not (Test-Path -LiteralPath $target))) $r.Output
$r = Invoke-Lin @('home', 'import', '--in', $bundle, '--target', (Join-Path $srcHome 'in-place'), '--operator', 'dima', '--confirm')
Assert-True 'import onto the export source path is refused (never in place)' (($r.Code -eq 4) -and ($r.Output -match 'source home')) $r.Output
$r = Invoke-Lin @('home', 'import', '--in', $bundle, '--target', $bundle, '--operator', 'dima', '--confirm', '--replace')
Assert-True 'import target overlapping the bundle is refused' (($r.Code -eq 4) -and ($r.Output -match 'overlaps the bundle')) $r.Output
$r = Invoke-Lin @('home', 'import', '--in', $bundle, '--target', $target, '--operator', 'dima', '--confirm', '--json')
$import = ConvertFrom-JsonOutput $r
Assert-True 'import succeeds on a new target' (($r.Code -eq 0) -and ($import.dryRun -eq $false) -and ($import.replaced -eq $false) -and ($import.lineId -eq 'lin-m25-drill') -and ($import.filesRestored -eq $manifest.counts.files) -and ($import.importRecordPath -eq (Join-Path $target '.linhome-import.json'))) $r.Output
Assert-True 'target contains the restored home plus the import receipt' ((Test-Path -LiteralPath (Join-Path $target 'AGENTS.md')) -and (Test-Path -LiteralPath (Join-Path $target 'line.json')) -and (Test-Path -LiteralPath (Join-Path $target 'memory.sqlite3')) -and (Test-Path -LiteralPath (Join-Path $target 'board-state.json')) -and (Test-Path -LiteralPath (Join-Path $target ('sessions\' + $project + '\' + $sessionId + '\session.v4.jsonl.zstd'))) -and (Test-Path -LiteralPath (Join-Path $target 'adapters\adapter-bank.json')))
Assert-True 'target has exactly manifest files + 1 import record and no weight bytes' (((@(Get-ChildItem -LiteralPath $target -Recurse -File)).Count -eq ($manifest.counts.files + 1)) -and (-not (Test-Path -LiteralPath (Join-Path $target 'adapters\bank\self-v1\adapter\adapter_model.safetensors'))))
$record = Read-Text (Join-Path $target '.linhome-import.json') | ConvertFrom-Json
Assert-True 'import receipt records operator, bundle manifest hash, line and tool version' (($record.operator -eq 'dima') -and ($record.bundleManifestSha256 -eq $export.manifestSha256) -and ($record.lineId -eq 'lin-m25-drill') -and ($record.toolVersion -eq '0.20.0')) (Read-Text (Join-Path $target '.linhome-import.json'))
Assert-True 'no lock/staging siblings left beside the target' (@(Get-ChildItem -LiteralPath $WorkDir -Force | Where-Object { $_.Name -match 'linhome-import' }).Count -eq 0)

# Non-empty target: refuse without --replace; replace with backup.
$occupied = Join-Path $WorkDir 'occupied'
New-Item -ItemType Directory -Force -Path $occupied | Out-Null
Write-Text (Join-Path $occupied 'old.txt') "previous home data`n"
$occupiedBefore = Get-TreeHash $occupied
$r = Invoke-Lin @('home', 'import', '--in', $bundle, '--target', $occupied, '--operator', 'dima', '--confirm')
Assert-True 'non-empty target without --replace is refused (exit 4)' (($r.Code -eq 4) -and ($r.Output -match '--replace')) $r.Output
$r = Invoke-Lin @('home', 'import', '--in', $bundle, '--target', $occupied, '--operator', 'dima', '--confirm', '--replace', '--json')
$replaced = ConvertFrom-JsonOutput $r
Assert-True 'non-empty target with --replace succeeds and records a backup' (($r.Code -eq 0) -and ($replaced.replaced -eq $true) -and ($replaced.backupPath -match 'pre-import') -and (Test-Path -LiteralPath $replaced.backupPath)) $r.Output
Assert-True 'backup contains the previous target byte-identically' ((Get-TreeHash $replaced.backupPath) -eq $occupiedBefore)
Assert-True 'replaced target no longer contains old.txt' (-not (Test-Path -LiteralPath (Join-Path $occupied 'old.txt')))
$r = Invoke-Lin @('home', 'import', '--in', $bundle, '--target', $target, '--operator', 'dima', '--confirm')
Assert-True 'importing again over the populated target without --replace is refused' ($r.Code -eq 4) $r.Output

# Lock: fresh lock refuses; stale lock is taken over.
$lockTarget = Join-Path $WorkDir 'lock-target'
$lockPath = Join-Path $WorkDir ('.lock-target.linhome-import.lock')
Write-Text $lockPath "pid=99999`nat=drill`n"
$r = Invoke-Lin @('home', 'import', '--in', $bundle, '--target', $lockTarget, '--operator', 'dima', '--confirm')
Assert-True 'fresh import lock refuses the import (exit 4)' (($r.Code -eq 4) -and ($r.Output -match 'locked by another operation') -and (-not (Test-Path -LiteralPath $lockTarget))) $r.Output
(Get-Item -LiteralPath $lockPath).LastWriteTime = (Get-Date).AddMinutes(-20)
$r = Invoke-Lin @('home', 'import', '--in', $bundle, '--target', $lockTarget, '--operator', 'dima', '--confirm')
Assert-True 'stale import lock is quarantined and the import succeeds' (($r.Code -eq 0) -and (Test-Path -LiteralPath (Join-Path $lockTarget 'AGENTS.md')) -and (-not (Test-Path -LiteralPath $lockPath))) $r.Output

# 8. Continuity: bundle vs target, source vs target, and the identity-anchor report.
$r = Invoke-Lin @('home', 'continuity', 'check', '--bundle', $bundle, '--after', $target, '--json')
$continuity = ConvertFrom-JsonOutput $r
Assert-True 'continuity --bundle vs imported target is PASS' (($r.Code -eq 0) -and ($continuity.result -eq 'PASS') -and ($continuity.diffs.Count -eq 0)) $r.Output
Assert-True 'continuity reports data-only scope, not subjective continuity' (($continuity.scope -match 'data-only') -and ($continuity.note -match 'not and cannot prove subjective continuity')) $r.Output
Assert-True 'continuity identity anchors include AGENTS.md, LIN-ANCHORS.md and board.self and are preserved' (($continuity.identityAnchors.agentsPresent -eq $true) -and ($continuity.identityAnchors.linAnchorsPresent -eq $true) -and ($continuity.identityAnchors.boardSelfPresent -eq $true) -and ($continuity.identityAnchors.allPreserved -eq $true) -and ($continuity.identityAnchors.keys -contains 'board.self')) ($continuity.identityAnchors | ConvertTo-Json -Compress)
Assert-True 'continuity checks cover line, anchors, board, journals, memory, adapter pins/selection, books' ((($continuity.checks | Where-Object { $_.name -eq 'anchors.agents' }).status -eq 'match') -and (($continuity.checks | Where-Object { $_.name -eq 'journals' }).status -eq 'match') -and (($continuity.checks | Where-Object { $_.name -eq 'memory' }).status -eq 'match') -and (($continuity.checks | Where-Object { $_.name -eq 'adapters.base' }).status -eq 'match') -and (($continuity.checks | Where-Object { $_.name -eq 'adapters.entries' }).status -eq 'match') -and (($continuity.checks | Where-Object { $_.name -eq 'adapters.selection' }).status -eq 'match')) (($continuity.checks | ForEach-Object { $_.name + '=' + $_.status }) -join ', ')
$r = Invoke-Lin @('home', 'continuity', 'check', '--before', $srcHome, '--after', $target, '--json')
$continuityHome = ConvertFrom-JsonOutput $r
Assert-True 'continuity --before source home vs target is PASS' (($r.Code -eq 0) -and ($continuityHome.result -eq 'PASS')) $r.Output
Assert-True 'source home is byte-identical after continuity' ((Get-TreeHash $srcHome) -eq $srcBefore)
$env:DSH_HOME = $srcHome
$r = Invoke-Lin @('home', 'continuity', 'check', '--before', $srcHome, '--after', $target, '--allow-live-source', '--json')
$continuityLive = ConvertFrom-JsonOutput $r
Assert-True 'continuity --before live source --allow-live-source is read-only PASS' (($r.Code -eq 0) -and ($continuityLive.result -eq 'PASS')) $r.Output
Assert-True 'live source is byte-identical after read-only continuity' ((Get-TreeHash $srcHome) -eq $srcBefore)
$env:DSH_HOME = ''

# Continuity diffs on mutated copies.
$diffDir = Join-Path $WorkDir 'diff'
Copy-Tree $target $diffDir
Remove-Item -LiteralPath (Join-Path $diffDir 'AGENTS.md') -Force
$r = Invoke-Lin @('home', 'continuity', 'check', '--bundle', $bundle, '--after', $diffDir, '--json')
$diffReport = ConvertFrom-JsonOutput $r
Assert-True 'missing AGENTS.md -> continuity DIFF (exit 3) and identity not preserved' (($r.Code -eq 3) -and ($diffReport.result -eq 'DIFF') -and (($diffReport.checks | Where-Object { $_.name -eq 'anchors.agents' }).status -eq 'diff') -and ($diffReport.identityAnchors.allPreserved -eq $false)) $r.Output
Copy-Tree $target $diffDir
Remove-Item -LiteralPath (Join-Path $diffDir 'LIN-ANCHORS.md') -Force
$r = Invoke-Lin @('home', 'continuity', 'check', '--bundle', $bundle, '--after', $diffDir, '--json')
$diffReport = ConvertFrom-JsonOutput $r
Assert-True 'missing LIN-ANCHORS.md -> continuity DIFF on anchors.lin-anchors' (($r.Code -eq 3) -and (($diffReport.checks | Where-Object { $_.name -eq 'anchors.lin-anchors' }).status -eq 'diff')) $r.Output
Copy-Tree $target $diffDir
$r = Invoke-Mock @('journal', '--out', (Join-Path $diffDir ('sessions\' + $project + '\' + $sessionId + '\session.v4.jsonl.zstd')), '--session-id', $sessionId, '--events', '4')
$r = Invoke-Lin @('home', 'continuity', 'check', '--bundle', $bundle, '--after', $diffDir, '--json')
$diffReport = ConvertFrom-JsonOutput $r
Assert-True 'journal event-count mismatch -> continuity DIFF on journals' (($r.Code -eq 3) -and (($diffReport.checks | Where-Object { $_.name -eq 'journals' }).status -eq 'diff')) $r.Output
Copy-Tree $target $diffDir
$r = Invoke-Mock @('board', '--out', (Join-Path $diffDir 'board-state.json'), '--self', '--notes', '3')
$r = Invoke-Lin @('home', 'continuity', 'check', '--bundle', $bundle, '--after', $diffDir, '--json')
$diffReport = ConvertFrom-JsonOutput $r
Assert-True 'board note change -> continuity DIFF on board' (($r.Code -eq 3) -and (($diffReport.checks | Where-Object { $_.name -eq 'board' }).status -eq 'diff')) $r.Output
Copy-Tree $target $diffDir
$r = Invoke-Mock @('board', '--out', (Join-Path $diffDir 'board-state.json'), '--notes', '2')
$r = Invoke-Lin @('home', 'continuity', 'check', '--bundle', $bundle, '--after', $diffDir, '--json')
$diffReport = ConvertFrom-JsonOutput $r
Assert-True 'board self lost -> continuity DIFF on identity.board-self' (($r.Code -eq 3) -and (($diffReport.checks | Where-Object { $_.name -eq 'identity.board-self' }).status -eq 'diff') -and ($diffReport.identityAnchors.boardSelfPresent -eq $false)) $r.Output
Copy-Tree $target $diffDir
$bankPath = Join-Path $diffDir 'adapters\adapter-bank.json'
$bankText = (Read-Text $bankPath).Replace('7ae557604adf67be50417f59c2c2f167def9a775', 'deadbeefdeadbeefdeadbeefdeadbeefdeadbeef')
Write-Text $bankPath $bankText
$r = Invoke-Lin @('home', 'continuity', 'check', '--bundle', $bundle, '--after', $diffDir, '--json')
$diffReport = ConvertFrom-JsonOutput $r
Assert-True 'adapter base pin change -> continuity DIFF on adapters.base' (($r.Code -eq 3) -and (($diffReport.checks | Where-Object { $_.name -eq 'adapters.base' }).status -eq 'diff')) $r.Output

# 9. Status on target + imported fake bank compatibility with M24 commands.
$r = Invoke-Lin @('home', 'status', '--home', $target, '--json')
$targetStatus = ConvertFrom-JsonOutput $r
Assert-True 'status on target shows the import receipt and exportable=true' (($r.Code -eq 0) -and ($targetStatus.exportable -eq $true) -and ($targetStatus.importRecord -ne $null) -and ($targetStatus.importRecord.operator -eq 'dima') -and ($targetStatus.importRecord.backup -eq $null)) $r.Output
$r = Invoke-Lin @('adapters', 'bank', 'list', '--store', (Join-Path $target 'adapters'), '--json')
$bankList = ConvertFrom-JsonOutput $r
Assert-True 'imported adapter registry is readable by M24 bank list (fake-bank compatibility)' (($r.Code -eq 0) -and ($bankList.exists -eq $true) -and ($bankList.base.model -eq 'Qwen/Qwen2.5-0.5B-Instruct') -and ($bankList.counts.total -eq 1) -and ($bankList.adapters[0].id -eq 'self-v1') -and ($bankList.adapters[0].status -eq 'active')) $r.Output
Assert-True 'imported adapter store carries pins/evidence but no weight bytes' ((Test-Path -LiteralPath (Join-Path $target 'adapters\bank\self-v1\eval-verdict.json')) -and (Test-Path -LiteralPath (Join-Path $target 'adapters\bank\self-v1\run-manifest.json')) -and (-not (Test-Path -LiteralPath (Join-Path $target 'adapters\bank\self-v1\adapter\adapter_model.safetensors'))))

$env:DSH_HOME = $savedHome
$env:LIN_HOME = $savedLinHome

Write-Host ''
Write-Host ("M25 drill: {0} checks passed, {1} failed" -f $script:Passed, $script:Failed)
if ($script:Failed -eq 0 -and -not $KeepWork) {
  Remove-Item -LiteralPath $WorkDir -Recurse -Force -ErrorAction SilentlyContinue
}
elseif (-not $KeepWork) {
  Write-Host 'Evidence kept because checks failed.'
}
if ($script:Failed -gt 0) { exit 1 }
exit 0
