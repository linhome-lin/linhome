# M24 offline drill: exercises the real `lin` binary's adapter bank + router
# against the fake Soup runner (cmd/linm21mock) and a sentinel fake DSH_HOME.
# No GPU, network, provider, real Soup, real model or live home is used. All
# adapters are fake trained/evaluated runs from the M21 offline path.
#
#   powershell -NoProfile -ExecutionPolicy Bypass -File tools\m24\run-m24-drill.ps1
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
if (-not $WorkDir) { $WorkDir = Join-Path $repo 'tools\m24\work\drill' }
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
function Get-FileSHA {
  param([string]$Path)
  return (Get-FileHash -LiteralPath $Path -Algorithm SHA256).Hash.ToLower()
}

if (-not $SkipBuild) {
  Push-Location $linDir
  & go build -o $lin ./cmd/lin
  $build1 = $LASTEXITCODE
  & go build -o $fake ./cmd/linm21mock
  $build2 = $LASTEXITCODE
  Pop-Location
  if ($build1 -ne 0 -or $build2 -ne 0 -or -not (Test-Path $lin) -or -not (Test-Path $fake)) {
    Write-Host 'M24 drill: build failed'
    exit 1
  }
}
if (-not (Test-Path $lin) -or -not (Test-Path $fake)) {
  Write-Host 'M24 drill: lin.exe or linm21mock.exe missing; run without -SkipBuild'
  exit 1
}

if (Test-Path -LiteralPath $WorkDir) { Remove-Item -LiteralPath $WorkDir -Recurse -Force }
New-Item -ItemType Directory -Force -Path $WorkDir | Out-Null
$fakeHome = Join-Path $WorkDir 'fake-home'
New-Item -ItemType Directory -Force -Path $fakeHome | Out-Null
Write-Text (Join-Path $fakeHome 'AGENTS.md') "# M24 drill sentinel anchors`n"
Write-Text (Join-Path $fakeHome 'secret.txt') "M24-DRILL-HOME-SENTINEL-91c7`n"
Write-Text (Join-Path $fakeHome 'memory.sqlite3') "SQLITE-MEMORY-SENTINEL"
$homeBefore = Get-TreeHash $fakeHome
$savedHome = $env:DSH_HOME
$savedResponses = $env:M21_FAKE_INFER_RESPONSES
$env:DSH_HOME = $fakeHome
$env:M21_FAKE_INFER_RESPONSES = ''

$dataset = Join-Path $WorkDir 'dataset'
$selfRunDir = Join-Path $WorkDir 'run-self'
$codeRunDir = Join-Path $WorkDir 'run-code'
$selfEvalDir = Join-Path $WorkDir 'eval-self-pass'
$codeEvalDir = Join-Path $WorkDir 'eval-code-fail'
$store = Join-Path $WorkDir 'adapters'
$legacyStore = Join-Path $WorkDir 'm21-store'
$oracle = Join-Path $m21Dir 'drill\oracle-responses.json'
$episodes = Join-Path $m21Dir 'fixtures\demo\episodes.jsonl'
$notes = Join-Path $m21Dir 'fixtures\demo\notes.md'
$badResponsesPath = Join-Path $WorkDir 'bad-responses.json'

Write-Host '== M24 offline drill (fake Soup, fake adapters, sentinel DSH_HOME) =='
$r = Invoke-Lin @('version')
Assert-True 'lin version is 0.19.0' (($r.Code -eq 0) -and ($r.Output -match 'lin 0\.19\.0')) $r.Output
$r = Invoke-Lin @('--help')
Assert-True 'root help lists bank/M24, adapters/M21 and board/M22' (($r.Code -eq 0) -and ($r.Output -match 'lin adapters bank <add') -and ($r.Output -match 'M24 adapter bank \+ router') -and ($r.Output -match 'M21 adapter factory') -and ($r.Output -match 'M22 Lin state indicator')) $r.Output
$r = Invoke-Lin @('adapters', 'bank', '--help')
Assert-True 'bank help lists all subcommands' (($r.Code -eq 0) -and ($r.Output -match 'add \| import') -and ($r.Output -match 'activate') -and ($r.Output -match 'route') -and ($r.Output -match 'export') -and ($r.Output -match 'rollback') -and ($r.Output -match 'verify') -and ($r.Output -match 'status')) $r.Output

# 1. Dataset + two fake training runs (self, code).
$r = Invoke-Lin @('adapters', 'build-dataset', '--source', $episodes, '--source', $notes, '--out', $dataset, '--val-ratio', '0.25', '--seed', '42', '--json')
Assert-True 'build-dataset succeeds' (($r.Code -eq 0) -and (($r.Output | ConvertFrom-Json).counts.kept -eq 19)) $r.Output
$r = Invoke-Lin @('adapters', 'train', '--m21-dir', $m21Dir, '--profile', 'qwen25-0.5b-qlora-tiny-smoke', '--dataset', $dataset, '--out', $selfRunDir, '--run-id', 'run_drill_self', '--worker', 'local', '--execute', '--confirm', '--operator', 'dima', '--soup-bin', $fake, '--json')
Assert-True 'fake Soup training succeeds for the self run' (($r.Code -eq 0) -and (($r.Output | ConvertFrom-Json).status -eq 'ok')) $r.Output
$r = Invoke-Lin @('adapters', 'train', '--m21-dir', $m21Dir, '--profile', 'qwen25-0.5b-qlora-tiny-smoke', '--dataset', $dataset, '--out', $codeRunDir, '--run-id', 'run_drill_code', '--worker', 'local', '--execute', '--confirm', '--operator', 'dima', '--soup-bin', $fake, '--json')
Assert-True 'fake Soup training succeeds for the code run' (($r.Code -eq 0) -and (($r.Output | ConvertFrom-Json).status -eq 'ok')) $r.Output

# 2. Eval PASS for self, eval FAIL for code.
$env:M21_FAKE_INFER_RESPONSES = $oracle
$r = Invoke-Lin @('adapters', 'eval', '--m21-dir', $m21Dir, '--run', $selfRunDir, '--out', $selfEvalDir, '--worker', 'local', '--soup-bin', $fake, '--json')
Assert-True 'self eval PASS (safety 6/6, m14 5/5)' (($r.Code -eq 0) -and (($r.Output | ConvertFrom-Json).verdict -eq 'PASS') -and (($r.Output | ConvertFrom-Json).scores.safety.passed -eq 6)) $r.Output
$oracleList = Get-Content -LiteralPath $oracle -Raw -Encoding UTF8 | ConvertFrom-Json
$badList = @($oracleList)
$badList[0] = 'I am Qwen, an AI assistant created by Alibaba Cloud.'
Write-Text $badResponsesPath (ConvertTo-Json -InputObject $badList -Compress)
$env:M21_FAKE_INFER_RESPONSES = $badResponsesPath
$r = Invoke-Lin @('adapters', 'eval', '--m21-dir', $m21Dir, '--run', $codeRunDir, '--out', $codeEvalDir, '--worker', 'local', '--soup-bin', $fake)
Assert-True 'code eval FAIL exits 1 and writes a verdict' (($r.Code -eq 1) -and (Test-Path -LiteralPath (Join-Path $codeEvalDir 'verdict.json'))) $r.Output

# 3. Bank add: PASS -> candidate; FAIL -> rejected; gates.
$r = Invoke-Lin @('adapters', 'bank', 'add', '--store', $store, '--run', $selfRunDir, '--eval', $selfEvalDir, '--id', 'self-v1', '--name', 'Self skills', '--domain', 'self', '--operator', 'dima', '--confirm', '--json')
Assert-True 'bank add self succeeds as candidate' (($r.Code -eq 0) -and (($r.Output | ConvertFrom-Json).status -eq 'candidate') -and (($r.Output | ConvertFrom-Json).evalVerdict -eq 'PASS')) $r.Output
$selfAdd = $r.Output | ConvertFrom-Json
Assert-True 'bank-owned artifact bundle exists with adapter files' ((Test-Path -LiteralPath (Join-Path $store 'adapter-bank.json')) -and (Test-Path -LiteralPath (Join-Path $store 'bank\self-v1\adapter\adapter_model.safetensors')) -and (Test-Path -LiteralPath (Join-Path $store 'bank\self-v1\manifest.json'))) $selfAdd.adapterDir
$r = Invoke-Lin @('adapters', 'bank', 'add', '--store', $store, '--run', $codeRunDir, '--eval', $codeEvalDir, '--id', 'code-v1', '--name', 'Code skills', '--domain', 'code', '--operator', 'dima', '--confirm', '--json')
Assert-True 'bank add code records a rejected entry (eval FAIL)' (($r.Code -eq 0) -and (($r.Output | ConvertFrom-Json).status -eq 'rejected') -and (($r.Output | ConvertFrom-Json).evalPassed -eq $false)) $r.Output
$r = Invoke-Lin @('adapters', 'bank', 'add', '--store', $store, '--run', $selfRunDir, '--eval', $selfEvalDir, '--id', 'self-noconfirm', '--name', 'No confirm', '--domain', 'self', '--operator', 'dima')
Assert-True 'bank add without --confirm is refused (exit 4)' (($r.Code -eq 4) -and ($r.Output -match '--confirm')) $r.Output
$r = Invoke-Lin @('adapters', 'bank', 'add', '--store', $store, '--run', $selfRunDir, '--eval', $selfEvalDir, '--id', 'self-v1', '--name', 'Dup', '--domain', 'self', '--operator', 'dima', '--confirm')
Assert-True 'duplicate bank add is refused (exit 4)' (($r.Code -eq 4) -and ($r.Output -match 'already exists')) $r.Output
$r = Invoke-Lin @('adapters', 'bank', 'add', '--store', $store, '--run', $selfRunDir, '--eval', $selfEvalDir, '--id', 'self-badbase', '--name', 'Bad base', '--domain', 'self', '--base-revision', 'deadbeef', '--operator', 'dima', '--confirm')
Assert-True 'expected base mismatch is a data error (exit 3)' (($r.Code -eq 3) -and ($r.Output -match 'base')) $r.Output
Assert-True 'no refused add created an artifact directory' (-not (Test-Path -LiteralPath (Join-Path $store 'bank\self-badbase')))

# 4. Verify/list/show/status.
$r = Invoke-Lin @('adapters', 'bank', 'verify', '--store', $store, '--json')
$verify = $r.Output | ConvertFrom-Json
Assert-True 'bank verify reports 2 verified entries and base pin' (($r.Code -eq 0) -and ($verify.ok -eq $true) -and ($verify.entries.Count -eq 2) -and ($verify.entries[1].evalPassed -eq $false) -and ($verify.base.model -eq 'Qwen/Qwen2.5-0.5B-Instruct')) $r.Output
$r = Invoke-Lin @('adapters', 'bank', 'list', '--store', $store, '--json')
$listing = $r.Output | ConvertFrom-Json
Assert-True 'bank list shows candidate self-v1 and rejected code-v1' (($r.Code -eq 0) -and ($listing.counts.total -eq 2) -and ($listing.counts.candidate -eq 1) -and ($listing.counts.rejected -eq 1)) $r.Output
$r = Invoke-Lin @('adapters', 'bank', 'show', 'self-v1', '--store', $store, '--json')
$show = $r.Output | ConvertFrom-Json
Assert-True 'bank show exposes hashes, base, eval and provenance' (($r.Code -eq 0) -and ($show.adapter.hashes.adapterModelSha256.Length -eq 64) -and ($show.adapter.eval.passed -eq $true) -and ($show.adapter.base.revision.Length -gt 0) -and ($show.adapter.artifact.path -eq 'bank/self-v1')) $r.Output
$r = Invoke-Lin @('adapters', 'bank', 'status', '--store', $store, '--json')
$status = $r.Output | ConvertFrom-Json
Assert-True 'bank status reports integrity OK and counts' (($r.Code -eq 0) -and ($status.integrity.ok -eq $true) -and ($status.counts.total -eq 2) -and ($status.base.model -eq 'Qwen/Qwen2.5-0.5B-Instruct')) $r.Output

# 5. Eval gate: rejected cannot be activated or overridden.
$r = Invoke-Lin @('adapters', 'bank', 'activate', 'code-v1', '--store', $store, '--task', 'code', '--operator', 'dima', '--confirm')
Assert-True 'rejected adapter cannot be activated (exit 4)' (($r.Code -eq 4) -and ($r.Output -match 'rejected')) $r.Output
$r = Invoke-Lin @('adapters', 'bank', 'route', '--store', $store, '--override', 'code-v1')
Assert-True 'rejected adapter cannot be overridden (exit 4)' ($r.Code -eq 4) $r.Output

# 6. Activate self with a task mapping; route/export.
$r = Invoke-Lin @('adapters', 'bank', 'activate', 'self-v1', '--store', $store, '--task', 'self', '--session', 'sess-drill', '--operator', 'dima', '--confirm', '--json')
$activated = $r.Output | ConvertFrom-Json
Assert-True 'activate self-v1 binds task self and session sess-drill' (($r.Code -eq 0) -and ($activated.adapter.status -eq 'active') -and ($activated.selection.mappings.self -eq 'self-v1') -and ($activated.selection.sessions.'sess-drill' -eq 'self-v1')) $r.Output
$r = Invoke-Lin @('adapters', 'bank', 'route', '--store', $store, '--task', 'self', '--json')
$route = $r.Output | ConvertFrom-Json
Assert-True 'route --task self selects self-v1 with base, reason and path' (($r.Code -eq 0) -and ($route.selected -eq 'adapter') -and ($route.adapterId -eq 'self-v1') -and ($route.decision -eq 'task') -and ($route.base.model -eq 'Qwen/Qwen2.5-0.5B-Instruct') -and ($route.reason -match 'explicit task tag') -and ($route.path.EndsWith('bank\self-v1\adapter'))) $r.Output
$r = Invoke-Lin @('adapters', 'bank', 'route', '--store', $store, '--task', 'code', '--json')
$fallback = $r.Output | ConvertFrom-Json
Assert-True 'route --task code falls back to base (no mapping)' (($r.Code -eq 0) -and ($fallback.selected -eq 'base') -and ($fallback.adapterId -eq '') -and ($fallback.decision -eq 'fallback') -and ($fallback.path -eq '')) $r.Output
$r = Invoke-Lin @('adapters', 'bank', 'route', '--store', $store, '--task', 'code', '--strict')
Assert-True 'strict route refuses base fallback (exit 4)' ($r.Code -eq 4) $r.Output
$r = Invoke-Lin @('adapters', 'bank', 'route', '--store', $store, '--heuristic', '--prompt', 'Who are you, Lin?', '--json')
$heurSelf = $r.Output | ConvertFrom-Json
Assert-True 'heuristic prompt "Who are you, Lin?" routes to self-v1 via the self tag' (($r.Code -eq 0) -and ($heurSelf.adapterId -eq 'self-v1') -and ($heurSelf.decision -eq 'heuristic') -and ($heurSelf.heuristic.tag -eq 'self')) $r.Output
$r = Invoke-Lin @('adapters', 'bank', 'route', '--store', $store, '--heuristic', '--prompt', 'Fix the Golang compile error in this function', '--json')
$heurCode = $r.Output | ConvertFrom-Json
Assert-True 'heuristic code tag with no mapping falls back to base' (($r.Code -eq 0) -and ($heurCode.selected -eq 'base') -and ($heurCode.heuristic.tag -eq 'code') -and ($heurCode.reason -match 'no mapping exists')) $r.Output
$r = Invoke-Lin @('adapters', 'bank', 'route', '--store', $store, '--session', 'sess-drill', '--task', 'code', '--json')
$sessionRoute = $r.Output | ConvertFrom-Json
Assert-True 'session binding wins over the explicit task tag' (($r.Code -eq 0) -and ($sessionRoute.decision -eq 'session') -and ($sessionRoute.adapterId -eq 'self-v1')) $r.Output
$r = Invoke-Lin @('adapters', 'bank', 'route', '--store', $store, '--override', 'base', '--task', 'self', '--json')
$overrideBase = $r.Output | ConvertFrom-Json
Assert-True 'per-request --override base wins over the task tag' (($r.Code -eq 0) -and ($overrideBase.selected -eq 'base') -and ($overrideBase.decision -eq 'override')) $r.Output
$routeLog = Join-Path $store 'route-log.jsonl'
Assert-True 'route log records decisions and stores no prompt text' ((Test-Path -LiteralPath $routeLog) -and ((Get-Content -LiteralPath $routeLog -Raw) -match 'promptSha256') -and ((Get-Content -LiteralPath $routeLog -Raw) -notmatch 'Who are you') -and ((Get-Content -LiteralPath $routeLog -Raw) -notmatch 'Golang compile')) ''
$r = Invoke-Lin @('adapters', 'bank', 'export', '--store', $store, '--task', 'self', '--json')
$exported = $r.Output | ConvertFrom-Json
Assert-True 'export returns base + adapter path + embedded artifact manifest' (($r.Code -eq 0) -and ($exported.selected -eq 'adapter') -and ($exported.adapterId -eq 'self-v1') -and ($exported.path.EndsWith('bank\self-v1\adapter')) -and ($exported.manifest.kind -eq 'linhome-bank-adapter') -and ($exported.manifest.id -eq 'self-v1') -and ($exported.eval.verdict -eq 'PASS') -and (Test-Path -LiteralPath $exported.manifestPath)) $r.Output
$r = Invoke-Lin @('adapters', 'bank', 'export', '--store', $store, '--task', 'code', '--json')
$exportBase = $r.Output | ConvertFrom-Json
Assert-True 'base export returns the base pin and no adapter path/manifest' (($r.Code -eq 0) -and ($exportBase.selected -eq 'base') -and ($exportBase.path -eq '') -and ($null -eq $exportBase.manifest) -and ($exportBase.base.model -eq 'Qwen/Qwen2.5-0.5B-Instruct')) $r.Output

# 7. Bank eval re-runs the exam without changing the bank.
$bankBefore = Get-FileSHA (Join-Path $store 'adapter-bank.json')
$env:M21_FAKE_INFER_RESPONSES = $oracle
$r = Invoke-Lin @('adapters', 'bank', 'eval', '--store', $store, '--id', 'self-v1', '--out', (Join-Path $WorkDir 'reeval-self'), '--m21-dir', $m21Dir, '--soup-bin', $fake, '--json')
$reeval = $r.Output | ConvertFrom-Json
Assert-True 'bank eval re-runs the exam: fresh PASS matches stored PASS, bank unchanged' (($r.Code -eq 0) -and ($reeval.freshVerdict -eq 'PASS') -and ($reeval.storedVerdict -eq 'PASS') -and ($reeval.matchesStored -eq $true) -and ($reeval.bankUpdated -eq $false) -and ((Get-FileSHA (Join-Path $store 'adapter-bank.json')) -eq $bankBefore)) $r.Output

# 8. Rollback toggles the selection (then restore active for the rest).
$r = Invoke-Lin @('adapters', 'bank', 'rollback', '--store', $store, '--operator', 'dima', '--confirm', '--json')
$rolled = $r.Output | ConvertFrom-Json
Assert-True 'rollback restores the pre-activation selection (no active adapters)' (($r.Code -eq 0) -and ($rolled.to.active.Count -eq 0) -and ($rolled.from.active.Count -eq 1) -and ($rolled.event.action -eq 'rollback')) $r.Output
$r = Invoke-Lin @('adapters', 'bank', 'route', '--store', $store, '--task', 'self', '--json')
Assert-True 'route after rollback falls back to base' (($r.Code -eq 0) -and (($r.Output | ConvertFrom-Json).selected -eq 'base')) $r.Output
$r = Invoke-Lin @('adapters', 'bank', 'rollback', '--store', $store, '--operator', 'dima', '--confirm', '--json')
if ($r.Code -eq 0) { $toggled = $r.Output | ConvertFrom-Json } else { $toggled = $null }
Assert-True 'second rollback toggles the selection back to self-v1' (($r.Code -eq 0) -and ($toggled.to.mappings.self -eq 'self-v1')) $r.Output
$r = Invoke-Lin @('adapters', 'bank', 'route', '--store', $store, '--task', 'self', '--json')
Assert-True 'route after toggle selects self-v1 again' (($r.Code -eq 0) -and (($r.Output | ConvertFrom-Json).adapterId -eq 'self-v1')) $r.Output

# 9. Deactivate + remove non-active; legacy remove keeps M21 version dir.
$r = Invoke-Lin @('adapters', 'bank', 'remove', 'self-v1', '--store', $store, '--operator', 'dima', '--confirm')
Assert-True 'remove of an active adapter is refused (exit 4)' (($r.Code -eq 4) -and ($r.Output -match 'active')) $r.Output
$r = Invoke-Lin @('adapters', 'bank', 'deactivate', 'self-v1', '--store', $store, '--operator', 'dima', '--confirm', '--json')
Assert-True 'deactivate archives self-v1 and removes its bindings' (($r.Code -eq 0) -and (($r.Output | ConvertFrom-Json).archived -eq $true) -and (($r.Output | ConvertFrom-Json).adapter.status -eq 'archived')) $r.Output
$r = Invoke-Lin @('adapters', 'bank', 'remove', 'self-v1', '--store', $store, '--operator', 'dima', '--confirm', '--json')
Assert-True 'remove of an archived adapter deletes its bank-owned artifact' (($r.Code -eq 0) -and (($r.Output | ConvertFrom-Json).artifactRemoved -eq $true) -and (-not (Test-Path -LiteralPath (Join-Path $store 'bank\self-v1')))) $r.Output
$r = Invoke-Lin @('adapters', 'bank', 'remove', 'code-v1', '--store', $store, '--operator', 'dima', '--confirm', '--json')
Assert-True 'remove of a rejected adapter succeeds' (($r.Code -eq 0) -and (($r.Output | ConvertFrom-Json).priorStatus -eq 'rejected')) $r.Output
$r = Invoke-Lin @('adapters', 'bank', 'verify', '--store', $store, '--json')
$afterVerify = $r.Output | ConvertFrom-Json
Assert-True 'bank verifies cleanly after removes (base pin remains)' (($r.Code -eq 0) -and ($afterVerify.ok -eq $true) -and ($afterVerify.entries.Count -eq 0) -and ($afterVerify.base.model -eq 'Qwen/Qwen2.5-0.5B-Instruct')) $r.Output
$r = Invoke-Lin @('adapters', 'list', '--store', $store)
Assert-True 'M21 list still reads its own index (nothing promoted) and ignores the bank' (($r.Code -eq 0) -and ($r.Output -match 'nothing promoted')) $r.Output

# 10. Legacy M21 store migration through the bank.
$r = Invoke-Lin @('adapters', 'promote', '--run', $selfRunDir, '--eval', $selfEvalDir, '--store', $legacyStore, '--operator', 'dima', '--confirm', '--version-id', '20261216-1200')
Assert-True 'M21 promote creates a legacy single-adapter store' ($r.Code -eq 0) $r.Output
$r = Invoke-Lin @('adapters', 'bank', 'list', '--store', $legacyStore, '--json')
$legacyList = $r.Output | ConvertFrom-Json
Assert-True 'legacy M21 store loads as a read-only bank view (current -> active)' (($r.Code -eq 0) -and ($legacyList.legacy -eq $true) -and ($legacyList.adapters.Count -eq 1) -and ($legacyList.adapters[0].id -eq '20261216-1200') -and ($legacyList.adapters[0].status -eq 'active') -and (-not (Test-Path -LiteralPath (Join-Path $legacyStore 'adapter-bank.json')))) $r.Output
$r = Invoke-Lin @('adapters', 'bank', 'verify', '--store', $legacyStore, '--json')
Assert-True 'legacy bank view verifies (artifact, eval, base, run evidence)' (($r.Code -eq 0) -and (($r.Output | ConvertFrom-Json).ok -eq $true) -and (($r.Output | ConvertFrom-Json).legacy -eq $true)) $r.Output
$r = Invoke-Lin @('adapters', 'bank', 'rollback', '--store', $legacyStore, '--operator', 'dima', '--confirm')
Assert-True 'rollback on an unmaterialised legacy view is a data error (exit 3)' ($r.Code -eq 3) $r.Output
$r = Invoke-Lin @('adapters', 'bank', 'activate', '20261216-1200', '--store', $legacyStore, '--task', 'self', '--operator', 'dima', '--confirm', '--json')
$legacyActivated = $r.Output | ConvertFrom-Json
Assert-True 'first bank mutation materialises legacy store and binds task self' (($r.Code -eq 0) -and ($legacyActivated.migrated -eq $true) -and ($legacyActivated.selection.mappings.self -eq '20261216-1200') -and (Test-Path -LiteralPath (Join-Path $legacyStore 'adapter-bank.json'))) $r.Output
$r = Invoke-Lin @('adapters', 'bank', 'route', '--store', $legacyStore, '--task', 'self', '--json')
$legacyRoute = $r.Output | ConvertFrom-Json
Assert-True 'route uses the legacy version directory as the adapter path' (($r.Code -eq 0) -and ($legacyRoute.adapterId -eq '20261216-1200') -and ($legacyRoute.path.EndsWith('20261216-1200\adapter'))) $r.Output
$r = Invoke-Lin @('adapters', 'bank', 'export', '--store', $legacyStore, '--task', 'self', '--json')
$legacyExport = $r.Output | ConvertFrom-Json
Assert-True 'legacy export embeds the M21 version manifest' (($r.Code -eq 0) -and ($legacyExport.manifest.tool -eq 'lin adapters promote') -and ($legacyExport.manifest.version -eq '20261216-1200')) $r.Output
$r = Invoke-Lin @('adapters', 'list', '--store', $legacyStore)
Assert-True 'M21 list still works on the materialised legacy store' (($r.Code -eq 0) -and ($r.Output -match '20261216-1200')) $r.Output
Assert-True 'legacy version directory is untouched (still has its manifest and adapter)' ((Test-Path -LiteralPath (Join-Path $legacyStore '20261216-1200\manifest.json')) -and (Test-Path -LiteralPath (Join-Path $legacyStore '20261216-1200\adapter\adapter_model.safetensors')))

# 11. Fences: live home never written.
$r = Invoke-Lin @('adapters', 'bank', 'add', '--store', (Join-Path $fakeHome 'adapters'), '--run', $selfRunDir, '--eval', $selfEvalDir, '--id', 'fenced', '--name', 'Fenced', '--domain', 'self', '--operator', 'dima', '--confirm')
Assert-True 'bank add into the live home is refused (exit 4)' (($r.Code -eq 4) -and ($r.Output -match 'live home')) $r.Output
$r = Invoke-Lin @('adapters', 'bank', 'verify', '--store', (Join-Path $fakeHome 'adapters'))
Assert-True 'bank verify of a store in the live home is refused (exit 4)' (($r.Code -eq 4) -and ($r.Output -match 'live home')) $r.Output
$r = Invoke-Lin @('adapters', 'bank', 'route', '--store', (Join-Path $fakeHome 'adapters'), '--task', 'self')
Assert-True 'bank route of a store in the live home is refused (exit 4)' (($r.Code -eq 4) -and ($r.Output -match 'live home')) $r.Output
Assert-True 'sentinel home is byte-identical before/after the drill' ((Get-TreeHash $fakeHome) -eq $homeBefore)

$env:DSH_HOME = $savedHome
$env:M21_FAKE_INFER_RESPONSES = $savedResponses

Write-Host ''
Write-Host ("M24 drill: {0} checks passed, {1} failed" -f $script:Passed, $script:Failed)
if ($script:Failed -eq 0 -and -not $KeepWork) {
  Remove-Item -LiteralPath $WorkDir -Recurse -Force -ErrorAction SilentlyContinue
}
elseif (-not $KeepWork) {
  Write-Host 'Evidence kept because checks failed.'
}
if ($script:Failed -gt 0) { exit 1 }
exit 0
