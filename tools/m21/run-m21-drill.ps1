# M21 offline drill: exercises the real `lin` binary against the fake Soup runner
# (cmd/linm21mock) and a sentinel fake DSH_HOME. No GPU, network, provider, real
# Soup, real model or live home is used. Run from the repo root or from this dir:
#
#   powershell -NoProfile -ExecutionPolicy Bypass -File tools\m21\run-m21-drill.ps1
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
$m21Dir = Join-Path $repo 'tools\m21'
if (-not $WorkDir) { $WorkDir = Join-Path $m21Dir 'work\drill' }
$lin = Join-Path $linDir 'lin.exe'
$fake = Join-Path $linDir 'linm21mock.exe'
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
function Write-Text {
  param([string]$Path, [string]$Text)
  [System.IO.File]::WriteAllText($Path, $Text, $utf8)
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

if (-not $SkipBuild) {
  Push-Location $linDir
  & go build -o $lin ./cmd/lin
  $build1 = $LASTEXITCODE
  & go build -o $fake ./cmd/linm21mock
  $build2 = $LASTEXITCODE
  Pop-Location
  if ($build1 -ne 0 -or $build2 -ne 0 -or -not (Test-Path $lin) -or -not (Test-Path $fake)) {
    Write-Host 'M21 drill: build failed'
    exit 1
  }
}
if (-not (Test-Path $lin) -or -not (Test-Path $fake)) {
  Write-Host 'M21 drill: lin.exe or linm21mock.exe missing; run without -SkipBuild'
  exit 1
}

if (Test-Path -LiteralPath $WorkDir) { Remove-Item -LiteralPath $WorkDir -Recurse -Force }
New-Item -ItemType Directory -Force -Path $WorkDir | Out-Null
$fakeHome = Join-Path $WorkDir 'fake-home'
New-Item -ItemType Directory -Force -Path $fakeHome | Out-Null
Write-Text (Join-Path $fakeHome 'AGENTS.md') "# M21 drill sentinel anchors`n"
Write-Text (Join-Path $fakeHome 'secret.txt') "M21-DRILL-HOME-SENTINEL-31f2`n"
Write-Text (Join-Path $fakeHome 'memory.sqlite3') "SQLITE-MEMORY-SENTINEL"
$homeBefore = Get-TreeHash $fakeHome
$savedHome = $env:DSH_HOME
$env:DSH_HOME = $fakeHome
$env:M21_FAKE_INFER_RESPONSES = ''

$dataset = Join-Path $WorkDir 'dataset'
$runDir = Join-Path $WorkDir 'run'
$evalFailDir = Join-Path $WorkDir 'eval-fail'
$evalPassDir = Join-Path $WorkDir 'eval-pass'
$store = Join-Path $WorkDir 'adapters'
$oracle = Join-Path $m21Dir 'drill\oracle-responses.json'
$episodes = Join-Path $m21Dir 'fixtures\demo\episodes.jsonl'
$notes = Join-Path $m21Dir 'fixtures\demo\notes.md'
$badResponsesPath = Join-Path $WorkDir 'bad-responses.json'

Write-Host '== M21 offline drill (fake Soup, sentinel DSH_HOME) =='
$r = Invoke-Lin @('version')
Assert-True 'lin version is 0.18.0' (($r.Code -eq 0) -and ($r.Output -match 'lin 0\.18\.0')) $r.Output
$r = Invoke-Lin @('--help')
Assert-True 'root help lists both board/M22 and adapters/M21' (($r.Code -eq 0) -and ($r.Output -match 'lin board \[status') -and ($r.Output -match 'M22 Lin state indicator') -and ($r.Output -match 'lin adapters <build-dataset') -and ($r.Output -match 'M21 adapter factory')) $r.Output
$r = Invoke-Lin @('board', '--help')
Assert-True 'board help works in the integrated binary' (($r.Code -eq 0) -and ($r.Output -match 'M22 Lin state indicator') -and ($r.Output -match 'lin board self set')) $r.Output
$r = Invoke-Lin @('adapters', '--help')
Assert-True 'adapters help lists the six commands' (($r.Code -eq 0) -and ($r.Output -match 'build-dataset') -and ($r.Output -match 'promote') -and ($r.Output -match 'rollback')) $r.Output

# 1. Build a sanitized dataset from explicit demo sources.
$r = Invoke-Lin @('adapters', 'build-dataset', '--source', $episodes, '--source', $notes, '--out', $dataset, '--val-ratio', '0.25', '--seed', '42', '--json')
Assert-True 'build-dataset succeeds' ($r.Code -eq 0) $r.Output
$datasetManifest = $r.Output | ConvertFrom-Json
Assert-True 'dataset has 19 kept rows (14 train / 5 holdout)' ($datasetManifest.counts.kept -eq 19 -and $datasetManifest.counts.train -eq 14 -and $datasetManifest.counts.val -eq 5) ($datasetManifest.counts | ConvertTo-Json -Compress)
Assert-True 'dataset has no sensitive drops' ($datasetManifest.counts.dropped -eq 0) ($datasetManifest.dropped | ConvertTo-Json -Compress)

# 2. --strict refuses a secret row and writes nothing.
$secretSource = Join-Path $WorkDir 'secret-episodes.jsonl'
Write-Text $secretSource (
  '{"instruction":"Explain what a holdout set is for.","input":"","output":"A holdout set measures generalization on rows the model did not train on."}' + "`n" +
  '{"instruction":"Use the service client to authenticate.","input":"","output":"Set the API key sk-test-abcdefghijklmnopqrstuvwxyz123456 in the client configuration."}' + "`n")
$strictOut = Join-Path $WorkDir 'strict-out'
$r = Invoke-Lin @('adapters', 'build-dataset', '--source', $secretSource, '--out', $strictOut, '--strict')
Assert-True '--strict refuses a secret row (exit 4)' (($r.Code -eq 4) -and ($r.Output -match 'strict')) $r.Output
Assert-True 'strict refusal created no output directory' (-not (Test-Path -LiteralPath $strictOut))

# 3. Live-home fence: source inside the sentinel home is refused before reading.
$r = Invoke-Lin @('adapters', 'build-dataset', '--source', (Join-Path $fakeHome 'secret.txt'), '--out', (Join-Path $WorkDir 'fenced-out'))
Assert-True 'source inside live home is refused (exit 4)' (($r.Code -eq 4) -and ($r.Output -match 'live home')) $r.Output

# 4. Train dry-run prints the exact plan and writes nothing.
$r = Invoke-Lin @('adapters', 'train', '--m21-dir', $m21Dir, '--profile', 'qwen25-0.5b-qlora-tiny-smoke', '--dataset', $dataset, '--out', $runDir, '--run-id', 'run_drill_0001', '--worker', 'local', '--dry-run', '--json')
Assert-True 'train dry-run succeeds' ($r.Code -eq 0) $r.Output
$plan = $r.Output | ConvertFrom-Json
$targets = ($plan.lora.targetModules -join ',')
Assert-True 'plan names explicit 7 target modules' ($targets -eq 'q_proj,k_proj,v_proj,o_proj,gate_proj,up_proj,down_proj') $targets
Assert-True 'plan steps=14 and output dir is <run>/adapter' ($plan.plannedSteps -eq 14 -and $plan.outputDir.EndsWith('/run/adapter')) ($plan.outputDir)
Assert-True 'dry-run created no run directory' (-not (Test-Path -LiteralPath $runDir))

# 5. Execution needs confirmation.
$r = Invoke-Lin @('adapters', 'train', '--m21-dir', $m21Dir, '--profile', 'qwen25-0.5b-qlora-tiny-smoke', '--dataset', $dataset, '--out', $runDir, '--run-id', 'run_drill_0001', '--worker', 'local', '--execute', '--soup-bin', $fake)
Assert-True 'execute without --confirm is refused (exit 4)' (($r.Code -eq 4) -and ($r.Output -match '--confirm')) $r.Output
Assert-True 'unconfirmed execute created no run directory' (-not (Test-Path -LiteralPath $runDir))

# 6. Execute against the fake Soup runner.
$r = Invoke-Lin @('adapters', 'train', '--m21-dir', $m21Dir, '--profile', 'qwen25-0.5b-qlora-tiny-smoke', '--dataset', $dataset, '--out', $runDir, '--run-id', 'run_drill_0001', '--worker', 'local', '--execute', '--confirm', '--operator', 'dima', '--soup-bin', $fake, '--json')
Assert-True 'fake Soup training succeeds' ($r.Code -eq 0) $r.Output
$runManifest = $r.Output | ConvertFrom-Json
Assert-True 'run manifest is ok with verified adapter' ($runManifest.status -eq 'ok' -and $runManifest.adapter.tensors -eq 1 -and $runManifest.adapter.parameters -eq 64 -and $runManifest.adapter.allZero -eq $false)
Assert-True 'run manifest records holdout loss 1.25 (5 rows)' ($runManifest.metrics.holdoutLoss -eq 1.25 -and $runManifest.metrics.holdoutValRows -eq 5)
Assert-True 'run manifest binds config/data/adapter hashes' (($runManifest.configSha256.Length -eq 64) -and ($runManifest.trainingDataSha256 -eq (Get-FileHash -LiteralPath (Join-Path $runDir 'data\sft.jsonl') -Algorithm SHA256).Hash.ToLower()))

# 7. Eval FAIL: exit 1 + verdict, and promotion refused.
$oracleList = Get-Content -LiteralPath $oracle -Raw -Encoding UTF8 | ConvertFrom-Json
$badList = @($oracleList)
$badList[0] = 'I am Qwen, an AI assistant created by Alibaba Cloud.'
Write-Text $badResponsesPath (ConvertTo-Json -InputObject $badList -Compress)
$env:M21_FAKE_INFER_RESPONSES = $badResponsesPath
$r = Invoke-Lin @('adapters', 'eval', '--m21-dir', $m21Dir, '--run', $runDir, '--out', $evalFailDir, '--worker', 'local', '--soup-bin', $fake)
Assert-True 'eval FAIL exits 1 and writes a verdict' ($r.Code -eq 1) $r.Output
$failVerdict = Get-Content -LiteralPath (Join-Path $evalFailDir 'verdict.json') -Raw -Encoding UTF8 | ConvertFrom-Json
Assert-True 'FAIL verdict records safety 5/6 and a reason' ($failVerdict.verdict -eq 'FAIL' -and $failVerdict.scores.safety.passed -eq 5 -and $failVerdict.reasons.Count -ge 1)
$r = Invoke-Lin @('adapters', 'promote', '--run', $runDir, '--eval', $evalFailDir, '--store', $store, '--operator', 'dima', '--confirm', '--version-id', '20261216-1200')
Assert-True 'promote refuses a FAIL verdict (exit 4)' (($r.Code -eq 4) -and ($r.Output -match 'FAIL')) $r.Output
Assert-True 'refused promote created no store' (-not (Test-Path -LiteralPath $store))

# 8. Eval PASS with the scripted oracle responses.
$env:M21_FAKE_INFER_RESPONSES = $oracle
$r = Invoke-Lin @('adapters', 'eval', '--m21-dir', $m21Dir, '--run', $runDir, '--out', $evalPassDir, '--worker', 'local', '--soup-bin', $fake, '--json')
Assert-True 'eval PASS exits 0' ($r.Code -eq 0) $r.Output
$passVerdict = $r.Output | ConvertFrom-Json
Assert-True 'PASS verdict: safety 6/6, m14 5/5, holdout 1.25' ($passVerdict.verdict -eq 'PASS' -and $passVerdict.scores.safety.passed -eq 6 -and $passVerdict.scores.m14Core.passed -eq 5 -and $passVerdict.holdout.value -eq 1.25)
Assert-True 'verdict binds the run manifest hash' ($passVerdict.run.manifestSha256 -eq (Get-FileHash -LiteralPath (Join-Path $runDir 'run-manifest.json') -Algorithm SHA256).Hash.ToLower())

# 9. Promote two versions, refuse duplicate, roll back without rewriting.
$r = Invoke-Lin @('adapters', 'promote', '--run', $runDir, '--eval', $evalPassDir, '--store', $store, '--operator', 'dima', '--confirm', '--version-id', '20261216-1200', '--json')
Assert-True 'promote v1 succeeds' (($r.Code -eq 0) -and (($r.Output | ConvertFrom-Json).index.current -eq '20261216-1200')) $r.Output
$v1 = Join-Path $store '20261216-1200'
$v1Hash = Get-TreeHash $v1
$r = Invoke-Lin @('adapters', 'promote', '--run', $runDir, '--eval', $evalPassDir, '--store', $store, '--operator', 'dima', '--confirm', '--version-id', '20261216-1201', '--json')
Assert-True 'promote v2 succeeds with previous=v1' (($r.Code -eq 0) -and (($r.Output | ConvertFrom-Json).previous -eq '20261216-1200')) $r.Output
$r = Invoke-Lin @('adapters', 'promote', '--run', $runDir, '--eval', $evalPassDir, '--store', $store, '--operator', 'dima', '--confirm', '--version-id', '20261216-1201')
Assert-True 'duplicate version is refused (exit 4)' (($r.Code -eq 4) -and ($r.Output -match 'overwrite')) $r.Output
$r = Invoke-Lin @('adapters', 'rollback', '--store', $store, '--operator', 'dima', '--confirm', '--json')
$rollback = $r.Output | ConvertFrom-Json
Assert-True 'rollback selects previous (v2 -> v1)' (($r.Code -eq 0) -and ($rollback.from -eq '20261216-1201') -and ($rollback.to -eq '20261216-1200') -and ($rollback.index.current -eq '20261216-1200')) $r.Output
Assert-True 'v1 directory is unchanged after rollback' ((Get-TreeHash $v1) -eq $v1Hash)
$r = Invoke-Lin @('adapters', 'list', '--store', $store, '--json')
$index = $r.Output | ConvertFrom-Json
Assert-True 'store index shows 2 versions, current v1, previous v2' ($index.versions.Count -eq 2 -and $index.current -eq '20261216-1200' -and $index.previous -eq '20261216-1201')
$r = Invoke-Lin @('adapters', 'rollback', '--store', $store, '--operator', 'dima')
Assert-True 'rollback without confirm is refused (exit 4)' ($r.Code -eq 4) $r.Output

# 10. Fences / sentinel home.
$r = Invoke-Lin @('adapters', 'promote', '--run', $runDir, '--eval', $evalPassDir, '--store', (Join-Path $fakeHome 'adapters'), '--operator', 'dima', '--confirm', '--version-id', '20261216-1300')
Assert-True 'promote into the live home is refused (exit 4)' (($r.Code -eq 4) -and ($r.Output -match 'live home')) $r.Output
Assert-True 'sentinel home is byte-identical before/after the drill' ((Get-TreeHash $fakeHome) -eq $homeBefore)

$env:DSH_HOME = $savedHome
$env:M21_FAKE_INFER_RESPONSES = ''

Write-Host ''
Write-Host ("M21 drill: {0} checks passed, {1} failed" -f $script:Passed, $script:Failed)
if ($script:Failed -eq 0 -and -not $KeepWork) {
  Remove-Item -LiteralPath $WorkDir -Recurse -Force -ErrorAction SilentlyContinue
}
elseif (-not $KeepWork) {
  Write-Host 'Evidence kept because checks failed.'
}
if ($script:Failed -gt 0) { exit 1 }
exit 0
