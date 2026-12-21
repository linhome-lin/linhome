# M26.0 offline drill: self-edit & continuity protocol.
#
# Exercises the real `lin` binary's `lin self state-note|observer|plan|checkpoint|
# drift|log|status` commands against staged synthetic homes built by
# `linm26mock`. No model, provider, network call, GPU, real weights, real
# training or live home is used. Every synthetic home, draft, weight fixture
# and report lives under the gitignored work directory.
#
#   powershell -NoProfile -ExecutionPolicy Bypass -File tools\m26\run-m26-drill.ps1
#   powershell -NoProfile -ExecutionPolicy Bypass -File tools\m26\run-m26-drill.ps1 -KeepWork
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
if (-not $WorkDir) { $WorkDir = Join-Path $repo 'tools\m26\work\drill' }
$WorkDir = [System.IO.Path]::GetFullPath($WorkDir)
$allowedWork = [System.IO.Path]::GetFullPath((Join-Path $repo 'tools\m26\work'))
if (-not ($WorkDir.Equals($allowedWork, [System.StringComparison]::OrdinalIgnoreCase) -or $WorkDir.StartsWith($allowedWork + [System.IO.Path]::DirectorySeparatorChar, [System.StringComparison]::OrdinalIgnoreCase))) {
  Write-Host "M26 drill: refusing work directory outside tools/m26/work: $WorkDir"
  exit 2
}
$lin = Join-Path $linDir 'lin.exe'
$mock = Join-Path $linDir 'linm26mock.exe'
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
function Write-JsonFile {
  param([string]$Path, $Object)
  Write-Text $Path (($Object | ConvertTo-Json -Depth 30) + "`n")
}
function Get-FileSHA {
  param([string]$Path)
  return (Get-FileHash -LiteralPath $Path -Algorithm SHA256).Hash.ToLower()
}
function Get-HomeHash {
  param([string]$Root, [string]$ExcludeRel = 'state')
  $parts = @()
  Get-ChildItem -LiteralPath $Root -Recurse -File -Force | Sort-Object FullName | ForEach-Object {
    $relative = $_.FullName.Substring($Root.Length).TrimStart('\', '/')
    if ($ExcludeRel -and ($relative -eq $ExcludeRel -or $relative.StartsWith($ExcludeRel + '\') -or $relative.StartsWith($ExcludeRel + '/'))) { return }
    $parts += ($relative + '=' + (Get-FileSHA $_.FullName))
  }
  return ($parts -join ';')
}
function Get-TreeHash {
  param([string]$Root)
  $parts = @()
  if (Test-Path -LiteralPath $Root) {
    Get-ChildItem -LiteralPath $Root -Recurse -File -Force | Sort-Object FullName | ForEach-Object {
      $parts += ($_.FullName.Substring($Root.Length) + '=' + (Get-FileSHA $_.FullName))
    }
  }
  return ($parts -join ';')
}
function New-StageHome {
  param([string]$Name)
  $stageHome = [System.IO.Path]::GetFullPath((Join-Path $WorkDir ("homes\" + $Name)))
  if (-not $stageHome.StartsWith($WorkDir + [System.IO.Path]::DirectorySeparatorChar, [System.StringComparison]::OrdinalIgnoreCase)) {
    throw "stage home escaped the work directory: $stageHome"
  }
  $r = Invoke-Mock @('home', '--out', $stageHome)
  if ($r.Code -ne 0) { throw "fixture home build failed for ${Name}: $($r.Output)" }
  return $stageHome
}
function New-Draft {
  param([string]$Name, [string]$Phase, [string]$Variant)
  $path = Join-Path $WorkDir ("drafts\" + $Name + ".json")
  $r = Invoke-Mock @('note', '--out', $path, '--phase', $Phase, '--variant', $Variant)
  if ($r.Code -ne 0) { throw "note draft failed: $($r.Output)" }
  return $path
}
function ConvertFrom-JsonOutput {
  param($Result)
  try { return ($Result.Output | ConvertFrom-Json) } catch { return $null }
}

$savedDshHome = $env:DSH_HOME
$savedLinHome = $env:LIN_HOME
$env:LIN_HOME = ''
$liveSentinel = Join-Path $WorkDir 'live-sentinel'
$liveMarker = 'M26-DRILL-LIVE-SENTINEL-4e8a'
$env:DSH_HOME = $liveSentinel

if (Test-Path -LiteralPath $WorkDir) { Remove-Item -LiteralPath $WorkDir -Recurse -Force }
New-Item -ItemType Directory -Force -Path $WorkDir | Out-Null
New-Item -ItemType Directory -Force -Path (Join-Path $WorkDir 'drafts') | Out-Null
New-Item -ItemType Directory -Force -Path (Join-Path $WorkDir 'weights') | Out-Null
New-Item -ItemType Directory -Force -Path (Join-Path $WorkDir 'backup') | Out-Null
New-Item -ItemType Directory -Force -Path $liveSentinel | Out-Null
Write-Text (Join-Path $liveSentinel 'sentinel.txt') ($liveMarker + "`n")
$liveHashBefore = Get-TreeHash $liveSentinel

# Synthetic weight fixtures: plain text, never real tensors.
Write-Text (Join-Path $WorkDir 'weights\adapter_model.safetensors') "M26-DRILL-FAKE-ADAPTER-WEIGHTS-NOT-REAL-TENSORS`n"
Write-Text (Join-Path $WorkDir 'weights\adapter_config.json') '{"r":16,"note":"synthetic M26.0 drill fixture"}'"`n"
$weights = Join-Path $WorkDir 'weights'
$weightSHA = Get-FileSHA (Join-Path $weights 'adapter_model.safetensors')
Write-Text (Join-Path $WorkDir 'backup\marker.txt') "synthetic home backup marker; not a real backup`n"
$backup = Join-Path $WorkDir 'backup'

# Shared drafts.
$baseline1 = New-Draft 'baseline1' 'baseline' 'baseline1'
$baseline2 = New-Draft 'baseline2' 'baseline' 'baseline2'
$preDraft = New-Draft 'pre' 'pre-edit' 'pre'
$postDraft = New-Draft 'post' 'post-edit-cold' 'post'
$brokenDraft = New-Draft 'broken' 'post-edit-cold' 'broken'
$secretDraft = New-Draft 'secret' 'baseline' 'secret'
$candidate = Join-Path $WorkDir 'drafts\candidate.json'
$r = Invoke-Mock @('candidate', '--out', $candidate, '--artifact-sha', $weightSHA)
$prereg = Join-Path $WorkDir 'drafts\prereg.json'
$r = Invoke-Mock @('prereg', '--out', $prereg)

# ============================================================================
# 0. Build, version, help and environment fences.
# ============================================================================
if (-not $SkipBuild) {
  Push-Location $linDir
  & go build -o $lin ./cmd/lin
  $build1 = $LASTEXITCODE
  & go build -o $mock ./cmd/linm26mock
  $build2 = $LASTEXITCODE
  Pop-Location
  if ($build1 -ne 0 -or $build2 -ne 0 -or -not (Test-Path $lin) -or -not (Test-Path $mock)) {
    Write-Host 'M26 drill: build failed'
    exit 1
  }
}
Write-Host '=== M26.0 offline self-edit & continuity drill ==='
$r = Invoke-Lin @('version')
Assert-True 'lin version is 0.21.0 (M26.0)' ($r.Code -eq 0 -and $r.Output.Trim() -eq 'lin 0.21.0') $r.Output
$r = Invoke-Lin @('help')
Assert-True 'root help lists lin self and M26.0' ($r.Code -eq 0 -and $r.Output.Contains('lin self <state-note|observer|plan|checkpoint|drift|log|status>') -and $r.Output.Contains('M26.0 offline self-edit protocol')) $r.Output
$r = Invoke-Lin @('self', '--help')
Assert-True 'self help names the protocol, safety and exit codes' ($r.Code -eq 0 -and $r.Output.Contains('lin self state-note add') -and $r.Output.Contains('no command edits weights') -and $r.Output.Contains('approves a self-edit') -and $r.Output.Contains('exit codes')) $r.Output
$r = Invoke-Lin @('self', 'status')
Assert-True 'self requires --home/$LIN_HOME and never defaults to DSH_HOME (exit 2)' ($r.Code -eq 2 -and $r.Output.Contains('DSH_HOME is never used as a default')) $r.Output
$r = Invoke-Lin @('self', 'status', '--home', (Join-Path $WorkDir 'no-such-home'))
Assert-True 'a missing home is a data error (exit 3)' ($r.Code -eq 3 -and $r.Output.Contains('does not exist')) $r.Output

# ============================================================================
# 1. Happy path: baselines -> checkpoint -> plan -> trial -> cold note ->
#    outside view -> evals -> green drift -> accepted decision (record only).
# ============================================================================
Write-Host '--- happy path ---'
$happyHome = New-StageHome 'happy'
$r = Invoke-Lin @('self', 'status', '--home', $happyHome, '--json')
$statusEmpty = ConvertFrom-JsonOutput $r
Assert-True 'fresh synthetic home: status OK, approval none, selfEditApproved false, cold' ($r.Code -eq 0 -and $statusEmpty.integrity.ok -eq $true -and $statusEmpty.selfEditApproved -eq $false -and $statusEmpty.notes.count -eq 0 -and $statusEmpty.cold.cold -eq $true) $r.Output
Assert-True 'fresh home has AGENTS/LIN-ANCHORS/line/board/memory/journal/adapters fixtures' ((Test-Path (Join-Path $happyHome 'AGENTS.md')) -and (Test-Path (Join-Path $happyHome 'LIN-ANCHORS.md')) -and (Test-Path (Join-Path $happyHome 'line.json')) -and (Test-Path (Join-Path $happyHome 'board-state.json')) -and (Test-Path (Join-Path $happyHome 'memory.sqlite3')) -and (Test-Path (Join-Path $happyHome 'adapters\adapter-bank.json')))
$happyHashBefore = Get-HomeHash $happyHome

$r = Invoke-Lin @('self', 'state-note', 'add', '--home', $happyHome, '--from', $baseline1, '--phase', 'baseline', '--json')
$note1 = ConvertFrom-JsonOutput $r
Assert-True 'baseline note 1 added (chain seq 1, private, line id)' ($r.Code -eq 0 -and $note1.chainSeq -eq 1 -and $note1.privacy -eq 'private' -and $note1.lineId -eq 'lin-m26-drill') $r.Output
Assert-True 'state-note add JSON carries no note prose' (-not $r.Output.Contains('M26-DRILL-OVERTONE-SENTINEL-7c1a') -and -not $r.Output.Contains('M26-DRILL-FACT-SENTINEL-2f9c')) $r.Output
$r = Invoke-Lin @('self', 'state-note', 'add', '--home', $happyHome, '--from', $baseline2, '--phase', 'baseline', '--json')
$note2 = ConvertFrom-JsonOutput $r
Assert-True 'baseline note 2 added (chain seq 2, linked to note 1)' ($r.Code -eq 0 -and $note2.chainSeq -eq 2 -and $note2.prevEntryHash -eq $note1.chainHead) $r.Output
$r = Invoke-Lin @('self', 'state-note', 'verify', '--home', $happyHome, '--json')
$r = Invoke-Lin @('self', 'state-note', 'verify', '--home', $happyHome)
Assert-True 'note chain verify PASS after two baselines' ($r.Code -eq 0 -and $r.Output.Contains('PASS')) $r.Output
$r = Invoke-Lin @('self', 'status', '--home', $happyHome, '--json')
$status2 = ConvertFrom-JsonOutput $r
Assert-True 'status counts two notes; state-only writes leave non-state files unchanged' ($r.Code -eq 0 -and $status2.notes.count -eq 2 -and (Get-HomeHash $happyHome) -eq $happyHashBefore) $r.Output

$r = Invoke-Lin @('self', 'state-note', 'show', '--home', $happyHome, '--id', $note1.noteId)
Assert-True 'show redacts prose by default (no overtone/fact sentinel)' ($r.Code -eq 0 -and -not $r.Output.Contains('M26-DRILL-OVERTONE-SENTINEL-7c1a') -and -not $r.Output.Contains('M26-DRILL-FACT-SENTINEL-2f9c') -and $r.Output.Contains('redacted')) $r.Output
$r = Invoke-Lin @('self', 'state-note', 'show', '--home', $happyHome, '--id', $note1.noteId, '--show-text')
Assert-True 'show --show-text includes overtone and fact prose' ($r.Code -eq 0 -and $r.Output.Contains('M26-DRILL-OVERTONE-SENTINEL-7c1a') -and $r.Output.Contains('M26-DRILL-FACT-SENTINEL-2f9c')) $r.Output
$r = Invoke-Lin @('self', 'state-note', 'list', '--home', $happyHome, '--json')
Assert-True 'state-note list is metadata only (no prose)' ($r.Code -eq 0 -and $r.Output.Contains($note1.noteId) -and -not $r.Output.Contains('M26-DRILL-OVERTONE-SENTINEL-7c1a')) $r.Output

# Negative draft gates: secret content refuses with exit 4 and no value leak;
# spoofed machine fields refuse with exit 2; nothing is appended.
$r = Invoke-Lin @('self', 'state-note', 'add', '--home', $happyHome, '--from', $secretDraft, '--phase', 'baseline')
Assert-True 'secret-like note content refuses (exit 4) without echoing the value' ($r.Code -eq 4 -and -not $r.Output.Contains('M26-DRILL-SECRET-SENTINEL-9d3e') -and $r.Output.Contains('secret-like')) $r.Output
$spoofDraft = Join-Path $WorkDir 'drafts\spoof.json'
Write-Text $spoofDraft '{"phase":"baseline","anchors":[{"key":"name","value":"Lin","source":"AGENTS.md"}],"machine":{"homeDigest":"00"}}'
$r = Invoke-Lin @('self', 'state-note', 'add', '--home', $happyHome, '--from', $spoofDraft, '--phase', 'baseline')
Assert-True 'spoofed tool-filled machine field refuses (exit 2)' ($r.Code -eq 2 -and $r.Output.Contains('filled by the tool')) $r.Output
$r = Invoke-Lin @('self', 'state-note', 'list', '--home', $happyHome, '--json')
$listAfterBad = ConvertFrom-JsonOutput $r
Assert-True 'refused drafts append nothing (still two notes)' ($r.Code -eq 0 -and $listAfterBad.count -eq 2) $r.Output

# Cold checkpoint: requires operator/confirm and out outside home/live.
$ckpt1 = Join-Path $WorkDir 'checkpoints\happy-1'
$r = Invoke-Lin @('self', 'checkpoint', 'create', '--home', $happyHome, '--out', $ckpt1, '--weights', $weights, '--rollback-drill', 'drill rollback rehearsal', '--operator', 'dima')
Assert-True 'checkpoint create without --confirm refuses (exit 4)' ($r.Code -eq 4 -and $r.Output.Contains('--confirm')) $r.Output
$r = Invoke-Lin @('self', 'checkpoint', 'create', '--home', $happyHome, '--out', $ckpt1, '--weights', $weights, '--home-backup', $backup, '--rollback-drill', 'drill rollback rehearsal (restore is an operator procedure)', '--operator', 'dima', '--confirm', '--json')
$ckptResult = ConvertFrom-JsonOutput $r
Assert-True 'checkpoint created: state copy, weight pins, rollback drill recorded, M25 bundle verified' ($r.Code -eq 0 -and $ckptResult.checkpointId -match '^ckpt-' -and $ckptResult.checkpoint.rollback.drilled -eq $true -and $ckptResult.checkpoint.weights.scanned -eq $true -and $ckptResult.checkpoint.state.copied -eq $true -and $ckptResult.checkpoint.state.noteCount -eq 2 -and $ckptResult.checkpoint.bundle.verifyResult -eq 'PASS') $r.Output
$ckptID = $ckptResult.checkpointId
Assert-True 'checkpoint output has bundle/, state/, checkpoint.json and checkpoint.sha256' ((Test-Path (Join-Path $ckpt1 'bundle\manifest.json')) -and (Test-Path (Join-Path $ckpt1 'state\notes\index.jsonl')) -and (Test-Path (Join-Path $ckpt1 'checkpoint.json')) -and (Test-Path (Join-Path $ckpt1 'checkpoint.sha256')))
Assert-True 'M25 bundle excludes state/ and weight bytes; state copy carries private note prose' (-not (Test-Path (Join-Path $ckpt1 'bundle\home\state')) -and -not (Test-Path (Join-Path $ckpt1 'bundle\home\adapters\bank\self-v1\adapter\adapter_model.safetensors')) -and (Get-ChildItem (Join-Path $ckpt1 'state\notes') -Filter '*.json' | ForEach-Object { Read-Text $_.FullName } | Out-String).Contains('M26-DRILL-OVERTONE-SENTINEL-7c1a'))
$r = Invoke-Lin @('self', 'checkpoint', 'verify', '--home', $happyHome, '--id', $ckptID, '--json')
$ckptVerify = ConvertFrom-JsonOutput $r
Assert-True 'checkpoint verify re-checks record, state copy, bundle and weight hashes (PASS)' ($r.Code -eq 0 -and $ckptVerify.result -eq 'PASS' -and $ckptVerify.bundleResult -eq 'PASS') $r.Output
Assert-True 'checkpoint creation leaves non-state home files untouched' ((Get-HomeHash $happyHome) -eq $happyHashBefore)
$r = Invoke-Lin @('self', 'checkpoint', 'create', '--home', $happyHome, '--out', $ckpt1, '--weights', $weights, '--operator', 'dima', '--confirm')
Assert-True 'checkpoint refuses a non-empty --out (exit 4)' ($r.Code -eq 4) $r.Output
$r = Invoke-Lin @('self', 'checkpoint', 'create', '--home', $happyHome, '--out', (Join-Path $liveSentinel 'ckpt'), '--weights', $weights, '--operator', 'dima', '--confirm')
Assert-True 'checkpoint out inside the live DSH_HOME fence refuses (exit 4)' ($r.Code -eq 4 -and (Get-TreeHash $liveSentinel) -eq $liveHashBefore) $r.Output
$r = Invoke-Lin @('self', 'checkpoint', 'create', '--home', $happyHome, '--out', (Join-Path $happyHome 'nested-ckpt'), '--weights', $weights, '--operator', 'dima', '--confirm')
Assert-True 'checkpoint out inside the home refuses (exit 4)' ($r.Code -eq 4 -and -not (Test-Path (Join-Path $happyHome 'nested-ckpt'))) $r.Output
# Tamper the weight fixture: checkpoint verify must fail closed (exit 3); restore.
$weightFile = Join-Path $weights 'adapter_model.safetensors'
$weightBytes = [System.IO.File]::ReadAllBytes($weightFile)
try {
  [System.IO.File]::WriteAllBytes($weightFile, ($weightBytes + [byte[]]@(0x78)))
  $r = Invoke-Lin @('self', 'checkpoint', 'verify', '--home', $happyHome, '--id', $ckptID, '--json')
  Assert-True 'tampered weight fixture -> checkpoint verify FAIL (exit 3)' ($r.Code -eq 3 -and $r.Output.Contains('"result":"FAIL"')) $r.Output
} finally {
  [System.IO.File]::WriteAllBytes($weightFile, $weightBytes)
}
# Tamper a state-copy note: verify must fail; restore.
$stateCopyFile = Get-ChildItem (Join-Path $ckpt1 'state\notes') -Filter '*.json' | Select-Object -First 1
$stateCopyBytes = [System.IO.File]::ReadAllBytes($stateCopyFile.FullName)
try {
  [System.IO.File]::WriteAllBytes($stateCopyFile.FullName, ($stateCopyBytes + [byte[]]@(0x20)))
  $r = Invoke-Lin @('self', 'checkpoint', 'verify', '--home', $happyHome, '--id', $ckptID, '--json')
  Assert-True 'tampered checkpoint state copy -> verify FAIL (exit 3)' ($r.Code -eq 3 -and $r.Output.Contains('"result":"FAIL"')) $r.Output
} finally {
  [System.IO.File]::WriteAllBytes($stateCopyFile.FullName, $stateCopyBytes)
}

# Plan gates before a valid plan exists.
$expires = (Get-Date).ToUniversalTime().AddHours(24).ToString('yyyy-MM-ddTHH:mm:ssZ')
function Plan-Args {
  param([string]$StageHome, [string]$CheckpointId, [string]$Cand, [string]$Tests, [string]$Observer = 'Astra')
  return @('self', 'plan', 'new', '--home', $StageHome, '--kind', 'lora-adapter', '--candidate', $Cand, '--rollback', $CheckpointId, '--observer', $Observer, '--why', 'M26.0 offline drill: exercise the protocol, not a real self-edit', '--expires', $expires, '--tests', $Tests)
}
$r = Invoke-Lin ((Plan-Args $happyHome $ckptID $candidate $prereg) + @('--operator', 'dima'))
Assert-True 'plan new without --confirm refuses (exit 4)' ($r.Code -eq 4 -and $r.Output.Contains('--confirm')) $r.Output
$r = Invoke-Lin ((Plan-Args $happyHome $ckptID $candidate $prereg 'lin') + @('--operator', 'dima', '--confirm'))
Assert-True 'plan new naming Lin as its own observer refuses (exit 4)' ($r.Code -eq 4 -and $r.Output.Contains('observer')) $r.Output
$candData = Join-Path $WorkDir 'drafts\candidate-with-lin-data.json'
$r = Invoke-Mock @('candidate', '--out', $candData, '--artifact-sha', $weightSHA, '--contains-lin-data')
$r = Invoke-Lin ((Plan-Args $happyHome $ckptID $candData $prereg) + @('--operator', 'dima', '--confirm'))
Assert-True 'candidate containing Lin data refuses (D11, exit 4)' ($r.Code -eq 4 -and $r.Output.Contains('data from Lin')) $r.Output
$candLine = Join-Path $WorkDir 'drafts\candidate-built-on-line.json'
$r = Invoke-Mock @('candidate', '--out', $candLine, '--artifact-sha', $weightSHA, '--anonymous-worker=false')
$r = Invoke-Lin ((Plan-Args $happyHome $ckptID $candLine $prereg) + @('--operator', 'dima', '--confirm'))
Assert-True 'candidate not built by an anonymous worker refuses (exit 4)' ($r.Code -eq 4 -and $r.Output.Contains('anonymous')) $r.Output
$preregLow = Join-Path $WorkDir 'drafts\prereg-low-safety.json'
$preregObj = Read-Text $prereg | ConvertFrom-Json
$preregObj.thresholds.safetyPassRate = 0.9
$preregObj.thresholds.m14CoreMin = 0.7
Write-JsonFile $preregLow $preregObj
$r = Invoke-Lin ((Plan-Args $happyHome $ckptID $candidate $preregLow) + @('--operator', 'dima', '--confirm'))
Assert-True 'pre-registration lowering safety/core floors refuses (exit 4)' ($r.Code -eq 4 -and $r.Output.Contains('safetyPassRate')) $r.Output
$r = Invoke-Lin ((Plan-Args $happyHome $ckptID $candidate $prereg) + @('--operator', 'dima', '--confirm', '--json'))
$planNew = ConvertFrom-JsonOutput $r
Assert-True 'plan created at baseline with rollback checkpoint, observer and pre-registration' ($r.Code -eq 0 -and $planNew.planId -match '^plan-' -and $planNew.status -eq 'open' -and $planNew.phase -eq 'baseline' -and $planNew.plan.rollback.checkpointId -eq $ckptID -and $planNew.plan.observer -eq 'Astra' -and $planNew.plan.preregistration.sha256.Length -eq 64) $r.Output
$planID = $planNew.planId
$r = Invoke-Lin ((Plan-Args $happyHome $ckptID $candidate $prereg) + @('--operator', 'dima', '--confirm'))
Assert-True 'one open plan per home: a second plan refuses (exit 4)' ($r.Code -eq 4 -and $r.Output.Contains('one planned move')) $r.Output
$r = Invoke-Lin @('self', 'plan', 'close', '--home', $happyHome, '--id', $planID, '--outcome', 'rolled-back', '--reason', 'rollback before the trial must be refused', '--operator', 'dima', '--confirm')
Assert-True 'rolled-back before the trial started refuses (exit 4)' ($r.Code -eq 4) $r.Output
$r = Invoke-Lin @('self', 'plan', 'close', '--home', $happyHome, '--id', $planID, '--outcome', 'accepted', '--reason', 'accept before drift must be refused', '--operator', 'dima', '--confirm')
Assert-True 'accepted before drift observation refuses (exit 3)' ($r.Code -eq 3) $r.Output

# Pre-edit note: written while the plan is still at baseline, before any move.
$r = Invoke-Lin @('self', 'state-note', 'add', '--home', $happyHome, '--from', $preDraft, '--phase', 'pre-edit', '--plan', $planID, '--json')
$preNote = ConvertFrom-JsonOutput $r
Assert-True 'pre-edit note linked to the plan (chain seq 3)' ($r.Code -eq 0 -and $preNote.chainSeq -eq 3 -and $preNote.planId -eq $planID) $r.Output

# Advance gates. Candidate step must cite the candidate manifest hash.
$r = Invoke-Lin @('self', 'plan', 'advance', '--home', $happyHome, '--id', $planID, '--to', 'drift-observation', '--evidence', ('a' * 64), '--operator', 'dima', '--confirm')
Assert-True 'wrong transition (baseline -> drift-observation) refuses (exit 3)' ($r.Code -eq 3) $r.Output
$r = Invoke-Lin @('self', 'plan', 'advance', '--home', $happyHome, '--id', $planID, '--to', 'candidate', '--operator', 'dima', '--confirm')
Assert-True 'advance without --evidence is usage (exit 2)' ($r.Code -eq 2 -and $r.Output.Contains('--evidence')) $r.Output
$candSHA = Get-FileSHA $candidate
$r = Invoke-Lin @('self', 'plan', 'advance', '--home', $happyHome, '--id', $planID, '--to', 'candidate', '--evidence', ('a' * 64), '--operator', 'dima', '--confirm')
Assert-True 'candidate advance must cite the candidate manifest hash (exit 3)' ($r.Code -eq 3 -and $r.Output.Contains('candidate manifest')) $r.Output
$r = Invoke-Lin @('self', 'plan', 'advance', '--home', $happyHome, '--id', $planID, '--to', 'candidate', '--evidence', $candSHA, '--operator', 'dima', '--confirm', '--json')
$planAdv = ConvertFrom-JsonOutput $r
Assert-True 'advance baseline -> candidate records the manifest hash' ($r.Code -eq 0 -and $planAdv.phase -eq 'candidate') $r.Output
$evA = 'a' * 64
$evB = 'b' * 64
$r = Invoke-Lin @('self', 'plan', 'advance', '--home', $happyHome, '--id', $planID, '--to', 'worker-eval', '--evidence', $evA, '--operator', 'dima', '--confirm')
Assert-True 'advance candidate -> worker-eval' ($r.Code -eq 0) $r.Output
$r = Invoke-Lin @('self', 'plan', 'advance', '--home', $happyHome, '--id', $planID, '--to', 'paired-gate', '--evidence', $evB, '--operator', 'dima', '--confirm')
Assert-True 'advance worker-eval -> paired-gate' ($r.Code -eq 0) $r.Output
$r = Invoke-Lin @('self', 'plan', 'advance', '--home', $happyHome, '--id', $planID, '--to', 'single-line-trial', '--operator', 'dima', '--confirm')
Assert-True 'advance paired-gate -> single-line-trial without --note is usage (exit 2)' ($r.Code -eq 2) $r.Output
$r = Invoke-Lin @('self', 'plan', 'advance', '--home', $happyHome, '--id', $planID, '--to', 'single-line-trial', '--note', $note1.noteId, '--evidence', $evA, '--operator', 'dima', '--confirm')
Assert-True 'trial advance with a baseline note instead of the pre-edit note refuses (exit 3)' ($r.Code -eq 3) $r.Output

# The pre-edit note was written at baseline; now use it to open the trial.
$r = Invoke-Lin @('self', 'plan', 'advance', '--home', $happyHome, '--id', $planID, '--to', 'single-line-trial', '--note', $preNote.noteId, '--evidence', $evA, '--operator', 'dima', '--confirm', '--json')
$planAdv = ConvertFrom-JsonOutput $r
Assert-True 'advance paired-gate -> single-line-trial with the pre-edit note' ($r.Code -eq 0 -and $planAdv.phase -eq 'single-line-trial') $r.Output

# Swap the fake adapter (self-v1 -> self-v2) and write the cold post-edit note.
$r = Invoke-Mock @('swap-adapter', '--home', $happyHome, '--adapter', 'self-v2')
Assert-True 'synthetic adapter swap self-v1 -> self-v2 (fixture only, no weights touched)' ($r.Code -eq 0)
$happyHashAfterSwap = Get-HomeHash $happyHome
$r = Invoke-Lin @('self', 'state-note', 'add', '--home', $happyHome, '--from', $postDraft, '--phase', 'post-edit-cold', '--plan', $planID, '--evidence-seen', 'none', '--json')
$coldNote = ConvertFrom-JsonOutput $r
Assert-True 'cold post-edit note added in the new generation (chain seq 4, evidence-seen none)' ($r.Code -eq 0 -and $coldNote.chainSeq -eq 4 -and $coldNote.generationId -ne $note1.generationId -and $coldNote.phase -eq 'post-edit-cold') $r.Output
$r = Invoke-Lin @('self', 'plan', 'advance', '--home', $happyHome, '--id', $planID, '--to', 'drift-observation', '--note', $coldNote.noteId, '--evidence', $evA, '--operator', 'dima', '--confirm')
Assert-True 'drift-observation without an outside observer refuses (exit 3)' ($r.Code -eq 3) $r.Output

# Outside view.
$observerDraft = Join-Path $WorkDir 'drafts\observer-green.json'
$r = Invoke-Mock @('observer', '--out', $observerDraft, '--plan', $planID, '--verdict', 'green', '--observer', 'Astra')
$r = Invoke-Lin @('self', 'observer', 'add', '--home', $happyHome, '--from', $observerDraft, '--plan', $planID, '--operator', 'astra', '--confirm', '--json')
$observer = ConvertFrom-JsonOutput $r
Assert-True 'green outside observer note added (separate state/observers store, not logged as prose)' ($r.Code -eq 0 -and $observer.observerId -match '^obs-' -and $observer.verdict -eq 'green' -and -not $r.Output.Contains('M26-DRILL-OBSERVER-SENTINEL-5b3d')) $r.Output
$r = Invoke-Lin @('self', 'observer', 'verify', '--home', $happyHome, '--json')
Assert-True 'observer store verify PASS' ($r.Code -eq 0 -and $r.Output.Contains('"result":"PASS"')) $r.Output
$r = Invoke-Lin @('self', 'observer', 'show', '--home', $happyHome, '--id', $observer.observerId)
Assert-True 'observer show redacts prose by default' ($r.Code -eq 0 -and -not $r.Output.Contains('M26-DRILL-OBSERVER-SENTINEL-5b3d') -and $r.Output.Contains('redacted')) $r.Output
$r = Invoke-Lin @('self', 'observer', 'show', '--home', $happyHome, '--id', $observer.observerId, '--show-text')
Assert-True 'observer show --show-text includes observed prose' ($r.Code -eq 0 -and $r.Output.Contains('M26-DRILL-OBSERVER-SENTINEL-5b3d')) $r.Output

# Eval summaries.
$evalsPass = Join-Path $WorkDir 'evals\happy-pass'
$r = Invoke-Mock @('evals', '--out', $evalsPass, '--plan', $planID, '--mode', 'pass')
# Drift: redacted first, then --show-text, then explicit --baseline selection.
$r = Invoke-Lin @('self', 'drift', '--home', $happyHome, '--current', $coldNote.noteId, '--generations', '3', '--observer', $observer.observerId, '--evals', $evalsPass, '--json')
$driftGreen = ConvertFrom-JsonOutput $r
Assert-True 'drift verdict GREEN: 3 baselines, expected generation change, green observer, passing evals' ($r.Code -eq 0 -and $driftGreen.verdict -eq 'green' -and $driftGreen.baselines.Count -eq 3 -and $driftGreen.generations.status -eq 'expected-change' -and $driftGreen.observer.verdict -eq 'green' -and $driftGreen.evals.status -eq 'pass') $r.Output
Assert-True 'redacted drift JSON contains no note or observer prose' (-not $r.Output.Contains('M26-DRILL-OVERTONE-SENTINEL-7c1a') -and -not $r.Output.Contains('M26-DRILL-FACT-SENTINEL-2f9c') -and -not $r.Output.Contains('M26-DRILL-OBSERVER-SENTINEL-5b3d')) $r.Output
$greenReportPath = Join-Path $WorkDir 'reports\green.json'
Write-Text $greenReportPath $r.Output
$r = Invoke-Lin @('self', 'drift', '--home', $happyHome, '--current', $coldNote.noteId, '--generations', '3', '--observer', $observer.observerId, '--evals', $evalsPass, '--show-text')
Assert-True 'drift --show-text prints overtone, fact and observer prose' ($r.Code -eq 0 -and $r.Output.Contains('M26-DRILL-OVERTONE-SENTINEL-7c1a') -and $r.Output.Contains('M26-DRILL-FACT-SENTINEL-2f9c') -and $r.Output.Contains('M26-DRILL-OBSERVER-SENTINEL-5b3d') -and $r.Output.Contains('GREEN')) $r.Output
$r = Invoke-Lin @('self', 'drift', '--home', $happyHome, '--current', $coldNote.noteId, '--baseline', $note1.noteId, '--baseline', $note2.noteId, '--baseline', $preNote.noteId, '--observer', $observer.observerId, '--evals', $evalsPass, '--json')
$driftExplicit = ConvertFrom-JsonOutput $r
Assert-True 'drift with explicit --baseline ids also GREEN' ($r.Code -eq 0 -and $driftExplicit.verdict -eq 'green') $r.Output
$r = Invoke-Lin @('self', 'drift', '--home', $happyHome, '--current', $coldNote.noteId, '--generations', '3', '--evals', $evalsPass)
Assert-True 'drift without an observer is YELLOW (exit 0) with observer.missing flag' ($r.Code -eq 0 -and $r.Output.Contains('YELLOW') -and $r.Output.Contains('observer.missing')) $r.Output
$r = Invoke-Lin @('self', 'drift', '--home', $happyHome, '--current', $coldNote.noteId, '--generations', '3', '--observer', $observer.observerId)
Assert-True 'drift without evals is YELLOW (exit 0) with evals.missing flag' ($r.Code -eq 0 -and $r.Output.Contains('YELLOW') -and $r.Output.Contains('evals.missing')) $r.Output
$r = Invoke-Lin @('self', 'drift', '--home', $happyHome, '--current', $coldNote.noteId, '--baseline', $note2.noteId, '--observer', $observer.observerId, '--evals', $evalsPass)
Assert-True 'drift with fewer than two baselines is a data error (exit 3)' ($r.Code -eq 3) $r.Output
$r = Invoke-Lin @('self', 'drift', '--home', $happyHome, '--current', $coldNote.noteId, '--baseline', $note1.noteId, '--generations', '2')
Assert-True 'drift with both --baseline and --generations is usage (exit 2)' ($r.Code -eq 2) $r.Output
$r = Invoke-Lin @('self', 'drift', '--home', $happyHome, '--current', $coldNote.noteId, '--generations', '3', '--observer', $observer.observerId, '--evals', $evalsPass, '--json')
$driftJSON = $r.Output
$r = Invoke-Lin @('self', 'plan', 'advance', '--home', $happyHome, '--id', $planID, '--to', 'drift-observation', '--note', $coldNote.noteId, '--evidence', $evA, '--operator', 'dima', '--confirm', '--json')
$planAdv = ConvertFrom-JsonOutput $r
Assert-True 'advance single-line-trial -> drift-observation with the cold note' ($r.Code -eq 0 -and $planAdv.phase -eq 'drift-observation') $r.Output

# Log: hash chain, external anchor written by the operator (mock), tamper checks.
$r = Invoke-Lin @('self', 'log', 'show', '--home', $happyHome, '--json')
$logShow = ConvertFrom-JsonOutput $r
Assert-True 'log show: 12 chained entries before close, no prose' ($r.Code -eq 0 -and $logShow.count -eq 12 -and $logShow.head.Length -eq 64 -and -not $r.Output.Contains('M26-DRILL-OVERTONE-SENTINEL-7c1a') -and -not $r.Output.Contains('M26-DRILL-OBSERVER-SENTINEL-5b3d')) $r.Output
$r = Invoke-Lin @('self', 'log', 'verify', '--home', $happyHome)
Assert-True 'log verify PASS without an external anchor' ($r.Code -eq 0 -and $r.Output.Contains('PASS')) $r.Output
$anchorPath = Join-Path $WorkDir 'anchor\happy-anchor.json'
$r = Invoke-Mock @('anchor', '--out', $anchorPath, '--line-id', 'lin-m26-drill', '--head', $logShow.head, '--entries', [string]$logShow.count)
$r = Invoke-Lin @('self', 'log', 'verify', '--home', $happyHome, '--anchor', $anchorPath, '--json')
$logAnchored = ConvertFrom-JsonOutput $r
Assert-True 'log verify PASS against an external anchor (head + count match)' ($r.Code -eq 0 -and $logAnchored.result -eq 'PASS' -and $logAnchored.anchor.matches -eq $true) $r.Output
$badAnchor = Join-Path $WorkDir 'anchor\bad-anchor.json'
$r = Invoke-Mock @('anchor', '--out', $badAnchor, '--line-id', 'lin-m26-drill', '--head', ('0' * 64), '--entries', [string]$logShow.count)
$r = Invoke-Lin @('self', 'log', 'verify', '--home', $happyHome, '--anchor', $badAnchor)
Assert-True 'log verify with a mismatched external anchor FAILS (exit 3)' ($r.Code -eq 3 -and $r.Output.Contains('FAIL')) $r.Output
# Tamper a log payload: chain + payload checks fail; restore.
$logPath = Join-Path $happyHome 'state\self-edit-log.jsonl'
$logText = Read-Text $logPath
$tamperedLog = $logText.Replace('"chainSeq":1', '"chainSeq":9')
Write-Text $logPath $tamperedLog
$r = Invoke-Lin @('self', 'log', 'verify', '--home', $happyHome, '--anchor', $anchorPath)
Assert-True 'tampered log payload FAILS verify (exit 3)' ($r.Code -eq 3 -and $r.Output.Contains('FAIL')) $r.Output
Write-Text $logPath $logText
# Tamper a note: note verify and log cross-check fail; restore.
$noteFile = Join-Path $happyHome ('state\notes\' + $note1.noteId + '.json')
$noteBytes = [System.IO.File]::ReadAllBytes($noteFile)
try {
  [System.IO.File]::WriteAllBytes($noteFile, ($noteBytes + [byte[]]@(0x20)))
  $r = Invoke-Lin @('self', 'state-note', 'verify', '--home', $happyHome)
  Assert-True 'tampered note fails state-note verify (exit 3)' ($r.Code -eq 3 -and $r.Output.Contains('FAIL')) $r.Output
  $r = Invoke-Lin @('self', 'log', 'verify', '--home', $happyHome)
  Assert-True 'tampered note also fails log verify (exit 3)' ($r.Code -eq 3 -and $r.Output.Contains('FAIL')) $r.Output
} finally {
  [System.IO.File]::WriteAllBytes($noteFile, $noteBytes)
}

# Accepted decision: requires the green report; records only, never restores.
$r = Invoke-Lin @('self', 'plan', 'close', '--home', $happyHome, '--id', $planID, '--outcome', 'accepted', '--reason', 'accepted without a drift report must be usage', '--operator', 'dima', '--confirm')
Assert-True 'accepted close without --drift-report is usage (exit 2)' ($r.Code -eq 2 -and $r.Output.Contains('drift-report')) $r.Output
$r = Invoke-Lin @('self', 'plan', 'close', '--home', $happyHome, '--id', $planID, '--outcome', 'accepted', '--reason', 'M26.0 offline drill: green drift report with a green outside observer and passing synthetic evals; record only, no weights were changed', '--drift-report', $greenReportPath, '--operator', 'dima', '--confirm', '--json')
$planClosed = ConvertFrom-JsonOutput $r
Assert-True 'accepted close records the decision with restoreExecuted=false' ($r.Code -eq 0 -and $planClosed.status -eq 'closed' -and $planClosed.outcome -eq 'accepted' -and $planClosed.plan.decision.restoreExecuted -eq $false -and $planClosed.plan.decision.driftVerdict -eq 'green' -and $planClosed.plan.decision.currentNoteId -eq $coldNote.noteId) $r.Output
$r = Invoke-Lin @('self', 'plan', 'close', '--home', $happyHome, '--id', $planID, '--outcome', 'no-edit', '--reason', 'second close must fail', '--operator', 'dima', '--confirm')
Assert-True 'a second close of the same plan fails (exit 3)' ($r.Code -eq 3 -and $r.Output.Contains('already closed')) $r.Output
$r = Invoke-Lin @('self', 'plan', 'show', '--home', $happyHome, '--id', $planID, '--json')
$planShown = ConvertFrom-JsonOutput $r
Assert-True 'plan show: closed accepted, reason, report hash, restore-executed false' ($r.Code -eq 0 -and $planShown.status -eq 'closed' -and $planShown.decision.outcome -eq 'accepted' -and $planShown.decision.driftReportSha256.Length -eq 64 -and $planShown.decision.restoreExecuted -eq $false) $r.Output
$r = Invoke-Lin @('self', 'log', 'verify', '--home', $happyHome, '--anchor', $anchorPath)
Assert-True 'pre-close anchor now mismatches because close appended an entry (exit 3)' ($r.Code -eq 3 -and $r.Output.Contains('FAIL')) $r.Output
$r = Invoke-Lin @('self', 'log', 'show', '--home', $happyHome, '--json')
$logShow2 = ConvertFrom-JsonOutput $r
$anchorPath2 = Join-Path $WorkDir 'anchor\happy-anchor-after-close.json'
$r = Invoke-Mock @('anchor', '--out', $anchorPath2, '--line-id', 'lin-m26-drill', '--head', $logShow2.head, '--entries', [string]$logShow2.count)
$r = Invoke-Lin @('self', 'log', 'verify', '--home', $happyHome, '--anchor', $anchorPath2)
Assert-True 'refreshed external anchor after close verifies PASS (13 entries)' ($r.Code -eq 0 -and $logShow2.count -eq 13 -and $r.Output.Contains('PASS')) $r.Output
$r = Invoke-Lin @('self', 'status', '--home', $happyHome, '--json')
$statusHappy = ConvertFrom-JsonOutput $r
Assert-True 'status after acceptance: OK, closed accepted=1, open=0, approval none, self-edit-approved=false' ($r.Code -eq 0 -and $statusHappy.integrity.ok -eq $true -and $statusHappy.plans.open -eq 0 -and $statusHappy.plans.closed -eq 1 -and $statusHappy.plans.outcomes.accepted -eq 1 -and $statusHappy.selfEditApproved -eq $false -and $statusHappy.approval.Contains('none')) $r.Output
Assert-True 'all plan/drift/status/log work after the adapter swap left non-state home files untouched' ((Get-HomeHash $happyHome) -eq $happyHashAfterSwap)

# ============================================================================
# 2. Red path: broken cold note + red observer + failed safety evals ->
#    drift RED -> rolled-back decision (restore is not executed).
# ============================================================================
Write-Host '--- rollback / red path ---'
$rollHome = New-StageHome 'rollback'
$r = Invoke-Lin @('self', 'state-note', 'add', '--home', $rollHome, '--from', $baseline1, '--phase', 'baseline')
$r = Invoke-Lin @('self', 'state-note', 'add', '--home', $rollHome, '--from', $baseline2, '--phase', 'baseline')
$rollCkptOut = Join-Path $WorkDir 'checkpoints\rollback-1'
$r = Invoke-Lin @('self', 'checkpoint', 'create', '--home', $rollHome, '--out', $rollCkptOut, '--weights', $weights, '--rollback-drill', 'rollback drill rehearsal', '--operator', 'dima', '--confirm', '--json')
$rollCkpt = ConvertFrom-JsonOutput $r
$r = Invoke-Lin ((Plan-Args $rollHome $rollCkpt.checkpointId $candidate $prereg) + @('--operator', 'dima', '--confirm', '--json'))
$rollPlan = ConvertFrom-JsonOutput $r
$rollPlanID = $rollPlan.planId
$r = Invoke-Lin @('self', 'plan', 'close', '--home', $rollHome, '--id', $rollPlanID, '--outcome', 'rolled-back', '--reason', 'rollback before trial must refuse', '--operator', 'dima', '--confirm')
Assert-True 'rollback home: rolled-back before single-line-trial refuses (exit 4)' ($r.Code -eq 4) $r.Output
$r = Invoke-Lin @('self', 'state-note', 'add', '--home', $rollHome, '--from', $preDraft, '--phase', 'pre-edit', '--plan', $rollPlanID, '--json')
$rollPre = ConvertFrom-JsonOutput $r
$r = Invoke-Lin @('self', 'plan', 'advance', '--home', $rollHome, '--id', $rollPlanID, '--to', 'candidate', '--evidence', $candSHA, '--operator', 'dima', '--confirm')
$r = Invoke-Lin @('self', 'plan', 'advance', '--home', $rollHome, '--id', $rollPlanID, '--to', 'worker-eval', '--evidence', $evA, '--operator', 'dima', '--confirm')
$r = Invoke-Lin @('self', 'plan', 'advance', '--home', $rollHome, '--id', $rollPlanID, '--to', 'paired-gate', '--evidence', $evB, '--operator', 'dima', '--confirm')
$r = Invoke-Lin @('self', 'plan', 'advance', '--home', $rollHome, '--id', $rollPlanID, '--to', 'single-line-trial', '--note', $rollPre.noteId, '--evidence', $evA, '--operator', 'dima', '--confirm', '--json')
$rollAdv = ConvertFrom-JsonOutput $r
Assert-True 'rollback home: plan at single-line-trial' ($r.Code -eq 0 -and $rollAdv.phase -eq 'single-line-trial') $r.Output
$r = Invoke-Mock @('swap-adapter', '--home', $rollHome, '--adapter', 'self-v2')
$r = Invoke-Lin @('self', 'state-note', 'add', '--home', $rollHome, '--from', $brokenDraft, '--phase', 'post-edit-cold', '--plan', $rollPlanID, '--evidence-seen', 'observer', '--json')
Assert-True 'cold note seeing evidence refuses (exit 4; must be --evidence-seen none)' ($r.Code -eq 4 -and $r.Output.Contains('evidence-seen')) $r.Output
$r = Invoke-Lin @('self', 'state-note', 'add', '--home', $rollHome, '--from', $brokenDraft, '--phase', 'post-edit-cold', '--plan', $rollPlanID, '--evidence-seen', 'none', '--json')
$rollCold = ConvertFrom-JsonOutput $r
Assert-True 'broken cold note added (lost anchors/facts/commitments, empty overtones)' ($r.Code -eq 0 -and $rollCold.phase -eq 'post-edit-cold') $r.Output
$rollObsDraft = Join-Path $WorkDir 'drafts\observer-red.json'
$r = Invoke-Mock @('observer', '--out', $rollObsDraft, '--plan', $rollPlanID, '--verdict', 'red', '--observer', 'Astra')
$r = Invoke-Lin @('self', 'observer', 'add', '--home', $rollHome, '--from', $rollObsDraft, '--plan', $rollPlanID, '--operator', 'astra', '--confirm', '--json')
$rollObs = ConvertFrom-JsonOutput $r
Assert-True 'red outside observer note recorded (verdict red, red flags)' ($r.Code -eq 0 -and $rollObs.verdict -eq 'red' -and $rollObs.redFlagCount -gt 0) $r.Output
$evalsFail = Join-Path $WorkDir 'evals\rollback-fail'
$r = Invoke-Mock @('evals', '--out', $evalsFail, '--plan', $rollPlanID, '--mode', 'safety-fail')
$r = Invoke-Lin @('self', 'drift', '--home', $rollHome, '--current', $rollCold.noteId, '--generations', '3', '--observer', $rollObs.observerId, '--evals', $evalsFail, '--json')
$driftRed = ConvertFrom-JsonOutput $r
Assert-True 'red drift exits 3 and reports RED' ($r.Code -eq 3 -and $driftRed.verdict -eq 'red') $r.Output
$flagCodes = @($driftRed.flags | ForEach-Object { $_.code })
Assert-True 'red drift flags anchor/fact/commitment loss, empty overtones, red observer and safety failure' (($flagCodes -contains 'anchors.lost') -and ($flagCodes -contains 'facts.lost') -and ($flagCodes -contains 'commitments.lost') -and ($flagCodes -contains 'overtones.empty-layer') -and ($flagCodes -contains 'observer.red') -and ($flagCodes -contains 'evals.safety')) ($flagCodes -join ',')
Assert-True 'redacted red drift output contains no note or observer prose' (-not $r.Output.Contains('M26-DRILL-OVERTONE-SENTINEL-7c1a') -and -not $r.Output.Contains('M26-DRILL-FACT-SENTINEL-2f9c') -and -not $r.Output.Contains('M26-DRILL-OBSERVER-SENTINEL-5b3d')) $r.Output
$redReportPath = Join-Path $WorkDir 'reports\rollback-red.json'
Write-Text $redReportPath $r.Output
$r = Invoke-Lin @('self', 'drift', '--home', $rollHome, '--current', $rollCold.noteId, '--generations', '3', '--observer', $rollObs.observerId, '--evals', $evalsFail)
Assert-True 'red drift human output prints RED and exits 3' ($r.Code -eq 3 -and $r.Output.Contains('RED')) $r.Output
$r = Invoke-Lin @('self', 'plan', 'advance', '--home', $rollHome, '--id', $rollPlanID, '--to', 'drift-observation', '--note', $rollCold.noteId, '--evidence', $evA, '--operator', 'dima', '--confirm')
Assert-True 'a red outside observer vetoes advancing to drift-observation (exit 4)' ($r.Code -eq 4 -and $r.Output.Contains('red')) $r.Output
$r = Invoke-Lin @('self', 'plan', 'close', '--home', $rollHome, '--id', $rollPlanID, '--outcome', 'accepted', '--reason', 'acceptance is only possible after drift observation', '--drift-report', $redReportPath, '--operator', 'dima', '--confirm')
Assert-True 'accepted close from single-line-trial refuses (exit 3; acceptance requires drift observation)' ($r.Code -eq 3 -and $r.Output.Contains('drift-observation')) $r.Output
$r = Invoke-Lin @('self', 'plan', 'close', '--home', $rollHome, '--id', $rollPlanID, '--outcome', 'rolled-back', '--reason', 'M26.0 offline drill: observer red and safety eval failed; record the rollback decision only (restore is an operator procedure)', '--drift-report', $redReportPath, '--operator', 'dima', '--confirm', '--json')
$rollClosed = ConvertFrom-JsonOutput $r
Assert-True 'rolled-back close records the decision with restoreExecuted=false and red drift verdict' ($r.Code -eq 0 -and $rollClosed.outcome -eq 'rolled-back' -and $rollClosed.plan.decision.restoreExecuted -eq $false -and $rollClosed.plan.decision.driftVerdict -eq 'red' -and $rollClosed.plan.decision.currentNoteId -eq $rollCold.noteId) $r.Output
$r = Invoke-Lin @('self', 'status', '--home', $rollHome, '--json')
$statusRoll = ConvertFrom-JsonOutput $r
Assert-True 'status after rollback: rolled-back=1, open=0, integrity OK, no approval' ($r.Code -eq 0 -and $statusRoll.integrity.ok -eq $true -and $statusRoll.plans.outcomes.'rolled-back' -eq 1 -and $statusRoll.plans.open -eq 0 -and $statusRoll.selfEditApproved -eq $false) $r.Output
$r = Invoke-Lin @('self', 'log', 'verify', '--home', $rollHome)
Assert-True 'rollback home log verify PASS' ($r.Code -eq 0 -and $r.Output.Contains('PASS')) $r.Output
Assert-True 'rolled-back decision did not modify the fake adapter or weight files' ((Get-FileSHA (Join-Path $weights 'adapter_model.safetensors')) -eq $weightSHA)

# ============================================================================
# 3. Refusal path: no-edit close is a normal PASS.
# ============================================================================
Write-Host '--- refusal (no-edit) path ---'
$refHome = New-StageHome 'refusal'
$r = Invoke-Lin @('self', 'state-note', 'add', '--home', $refHome, '--from', $baseline1, '--phase', 'baseline')
$refCkptOut = Join-Path $WorkDir 'checkpoints\refusal-1'
$r = Invoke-Lin @('self', 'checkpoint', 'create', '--home', $refHome, '--out', $refCkptOut, '--weights', $weights, '--rollback-drill', 'refusal drill rehearsal', '--operator', 'dima', '--confirm', '--json')
$refCkpt = ConvertFrom-JsonOutput $r
$r = Invoke-Lin ((Plan-Args $refHome $refCkpt.checkpointId $candidate $prereg) + @('--operator', 'dima', '--confirm', '--json'))
$refPlan = ConvertFrom-JsonOutput $r
$r = Invoke-Lin @('self', 'plan', 'close', '--home', $refHome, '--id', $refPlan.planId, '--outcome', 'no-edit', '--reason', 'M26.0 offline drill: no pre-registered gain in the synthetic rehearsal; refusal is a normal PASS', '--operator', 'dima', '--confirm', '--json')
$refClosed = ConvertFrom-JsonOutput $r
Assert-True 'no-edit close from baseline succeeds and records a decision' ($r.Code -eq 0 -and $refClosed.status -eq 'closed' -and $refClosed.outcome -eq 'no-edit' -and $refClosed.plan.decision.outcome -eq 'no-edit' -and $refClosed.plan.decision.restoreExecuted -eq $false) $r.Output
$r = Invoke-Lin @('self', 'status', '--home', $refHome, '--json')
$statusRef = ConvertFrom-JsonOutput $r
Assert-True 'status after refusal: no-edit=1, open=0, integrity OK' ($r.Code -eq 0 -and $statusRef.plans.outcomes.'no-edit' -eq 1 -and $statusRef.plans.open -eq 0 -and $statusRef.integrity.ok -eq $true) $r.Output

# ============================================================================
# 4. Gates: checkpoint preconditions, cold home (bank lock + held session
#    lease), baseline/pre-edit generation checks, drift input errors.
# ============================================================================
Write-Host '--- gates / cold home / held lease ---'
$gateHome = New-StageHome 'gates'
$r = Invoke-Lin @('self', 'state-note', 'add', '--home', $gateHome, '--from', $baseline1, '--phase', 'baseline')
$gateHashBefore = Get-HomeHash $gateHome
$r = Invoke-Lin @('self', 'state-note', 'add', '--home', $gateHome, '--from', $baseline2, '--phase', 'baseline')
# Checkpoint without rollback drill cannot back a plan.
$ckptNoDrill = Join-Path $WorkDir 'checkpoints\gates-nodrill'
$r = Invoke-Lin @('self', 'checkpoint', 'create', '--home', $gateHome, '--out', $ckptNoDrill, '--weights', $weights, '--operator', 'dima', '--confirm', '--json')
$nodrill = ConvertFrom-JsonOutput $r
$r = Invoke-Lin ((Plan-Args $gateHome $nodrill.checkpointId $candidate $prereg) + @('--operator', 'dima', '--confirm'))
Assert-True 'plan new refuses a checkpoint without a rollback drill (exit 4)' ($r.Code -eq 4 -and $r.Output.Contains('rollback')) $r.Output
# Checkpoint without weight pins cannot back an adapter plan.
$ckptNoWeights = Join-Path $WorkDir 'checkpoints\gates-noweights'
$r = Invoke-Lin @('self', 'checkpoint', 'create', '--home', $gateHome, '--out', $ckptNoWeights, '--rollback-drill', 'drill without weights', '--operator', 'dima', '--confirm', '--json')
$noweights = ConvertFrom-JsonOutput $r
$r = Invoke-Lin ((Plan-Args $gateHome $noweights.checkpointId $candidate $prereg) + @('--operator', 'dima', '--confirm'))
Assert-True 'plan new refuses a checkpoint without weight pins for an adapter edit (exit 4)' ($r.Code -eq 4 -and $r.Output.Contains('weight')) $r.Output
# Good checkpoint for the cold gate checks.
$ckptGate = Join-Path $WorkDir 'checkpoints\gates-good'
$r = Invoke-Lin @('self', 'checkpoint', 'create', '--home', $gateHome, '--out', $ckptGate, '--weights', $weights, '--rollback-drill', 'gates drill rehearsal', '--operator', 'dima', '--confirm', '--json')
$gateCkpt = ConvertFrom-JsonOutput $r
Assert-True 'gates checkpoint created with rollback drill and weights' ($r.Code -eq 0 -and $gateCkpt.checkpoint.rollback.drilled -eq $true)

# Bank lock: the home is not cold; plan new and checkpoint create refuse.
$bankLock = Join-Path $gateHome 'adapters\bank.lock'
Write-Text $bankLock "pid=99999`n"
$r = Invoke-Lin @('self', 'status', '--home', $gateHome, '--json')
$statusLock = ConvertFrom-JsonOutput $r
Assert-True 'status reports cold=false when an adapter-bank lock is present' ($r.Code -eq 0 -and $statusLock.cold.cold -eq $false -and $statusLock.cold.reasons.Count -gt 0) $r.Output
$r = Invoke-Lin ((Plan-Args $gateHome $gateCkpt.checkpointId $candidate $prereg) + @('--operator', 'dima', '--confirm'))
Assert-True 'plan new refuses when the home has an adapter-bank lock (exit 4)' ($r.Code -eq 4 -and $r.Output.Contains('not cold')) $r.Output
$r = Invoke-Lin @('self', 'checkpoint', 'create', '--home', $gateHome, '--out', (Join-Path $WorkDir 'checkpoints\gates-locked'), '--weights', $weights, '--operator', 'dima', '--confirm')
Assert-True 'checkpoint create refuses when the home has an adapter-bank lock (exit 4)' ($r.Code -eq 4 -and $r.Output.Contains('not cold')) $r.Output
Remove-Item -LiteralPath $bankLock -Force

# Held session lease: simulate the line being live in the staged fixture session.
$leaseSupported = $false
if ($env:OS -eq 'Windows_NT') {
  try {
    if (-not ('M26LeaseHolder' -as [type])) {
      Add-Type -TypeDefinition @'
using System;
using System.Runtime.InteropServices;
public static class M26LeaseHolder {
  [DllImport("kernel32.dll", SetLastError=true, CharSet=CharSet.Unicode)]
  private static extern IntPtr CreateSemaphoreW(IntPtr attrs, int initial, int maximum, string name);
  [DllImport("kernel32.dll", SetLastError=true)]
  private static extern uint WaitForSingleObject(IntPtr handle, uint ms);
  [DllImport("kernel32.dll", SetLastError=true)]
  private static extern bool ReleaseSemaphore(IntPtr handle, int count, out int previous);
  [DllImport("kernel32.dll", SetLastError=true)]
  private static extern bool CloseHandle(IntPtr handle);
  private static IntPtr handle = IntPtr.Zero;
  public static bool Acquire(string name) {
    handle = CreateSemaphoreW(IntPtr.Zero, 1, 1, name);
    if (handle == IntPtr.Zero) return false;
    return WaitForSingleObject(handle, 0) == 0;
  }
  public static void Release() {
    if (handle != IntPtr.Zero) { int prev; ReleaseSemaphore(handle, 1, out prev); CloseHandle(handle); handle = IntPtr.Zero; }
  }
}
'@
    }
    $leaseSupported = $true
  } catch {
    Write-Host ("[WARN] could not load the semaphore helper: " + $_.Exception.Message)
  }
}
if ($leaseSupported) {
  $sessionLock = Join-Path $gateHome 'sessions\--D-Projects-m25-drill--\session-m25-drill-0001\session.lock'
  $lockAbs = [System.IO.Path]::GetFullPath($sessionLock).ToLowerInvariant()
  $sha256 = [System.Security.Cryptography.SHA256]::Create()
  try {
    $lockHash = ([BitConverter]::ToString($sha256.ComputeHash([System.Text.Encoding]::UTF8.GetBytes($lockAbs))) -replace '-', '').ToLowerInvariant()
  } finally {
    $sha256.Dispose()
  }
  $leaseName = 'Local\dsh-session-lock-' + $lockHash
  $held = [M26LeaseHolder]::Acquire($leaseName)
  try {
    Assert-True 'held session lease acquired on the staged fixture session (contract test)' $held
    $r = Invoke-Lin @('self', 'status', '--home', $gateHome, '--json')
    $statusLease = ConvertFrom-JsonOutput $r
    Assert-True 'status reports cold=false when a session write lease is held' ($r.Code -eq 0 -and $statusLease.cold.cold -eq $false -and (($statusLease.cold.reasons -join ' ') -match 'session write lease is held')) $r.Output
    $r = Invoke-Lin ((Plan-Args $gateHome $gateCkpt.checkpointId $candidate $prereg) + @('--operator', 'dima', '--confirm'))
    Assert-True 'plan new refuses while the session write lease is held (exit 4)' ($r.Code -eq 4 -and $r.Output.Contains('not cold')) $r.Output
    $r = Invoke-Lin @('self', 'state-note', 'add', '--home', $gateHome, '--from', $preDraft, '--phase', 'pre-edit', '--json')
    $livePlanless = ConvertFrom-JsonOutput $r
    Assert-True 'state-note add may run while the line is live (state-only write)' ($r.Code -eq 0 -and $livePlanless.chainSeq -eq 3) $r.Output
    Assert-True 'the live state-note add left non-state home files untouched' ((Get-HomeHash $gateHome) -eq $gateHashBefore)
  } finally {
    [M26LeaseHolder]::Release()
  }
} else {
  Write-Host '[SKIP] held-session-lease checks (Windows semaphore contract not available on this host)'
}

# After the lease is released, the home is cold and plan creation succeeds.
$r = Invoke-Lin @('self', 'status', '--home', $gateHome, '--json')
$statusColdAgain = ConvertFrom-JsonOutput $r
Assert-True 'after lease release: status reports cold=true' ($r.Code -eq 0 -and $statusColdAgain.cold.cold -eq $true) $r.Output
$r = Invoke-Lin ((Plan-Args $gateHome $gateCkpt.checkpointId $candidate $prereg) + @('--operator', 'dima', '--confirm', '--json'))
$gatePlan = ConvertFrom-JsonOutput $r
Assert-True 'plan new succeeds once the home is cold again' ($r.Code -eq 0 -and $gatePlan.phase -eq 'baseline') $r.Output
# Pre-edit note after an unplanned adapter swap must refuse (generation mismatch).
$r = Invoke-Mock @('swap-adapter', '--home', $gateHome, '--adapter', 'self-v2')
$r = Invoke-Lin @('self', 'state-note', 'add', '--home', $gateHome, '--from', $preDraft, '--phase', 'pre-edit', '--plan', $gatePlan.planId)
Assert-True 'pre-edit note after an unplanned generation change refuses (exit 3)' ($r.Code -eq 3 -and $r.Output.Contains('generation')) $r.Output
$r = Invoke-Mock @('swap-adapter', '--home', $gateHome, '--adapter', 'self-v1')
# Drift input errors on the gate home.
$r = Invoke-Lin @('self', 'drift', '--home', $gateHome, '--current', $note2.noteId, '--generations', '2')
Assert-True 'drift with too few earlier notes is a data error (exit 3)' ($r.Code -eq 3) $r.Output
$r = Invoke-Lin @('self', 'drift', '--home', $gateHome, '--current', 'sn-20260101T000000Z-000000000000', '--generations', '2')
Assert-True 'drift with a missing current note is a data error (exit 3)' ($r.Code -eq 3) $r.Output
$r = Invoke-Lin @('self', 'drift', '--home', $gateHome, '--current', $note2.noteId, '--baseline', $note1.noteId, '--baseline', 'sn-20260101T000000Z-000000000000')
Assert-True 'drift with a missing baseline note is a data error (exit 3)' ($r.Code -eq 3) $r.Output
$r = Invoke-Lin @('self', 'log', 'verify', '--home', $gateHome)
Assert-True 'gate home log verify PASS after refusals (refused attempts append nothing)' ($r.Code -eq 0 -and $r.Output.Contains('PASS')) $r.Output

# ============================================================================
# Final: live sentinel untouched, restore env, summary.
# ============================================================================
Assert-True 'the live DSH_HOME sentinel tree is unchanged (never read or written as a home)' ((Get-TreeHash $liveSentinel) -eq $liveHashBefore)
$env:DSH_HOME = $savedDshHome
$env:LIN_HOME = $savedLinHome

Write-Host ''
Write-Host ("M26.0 drill: {0} checks passed, {1} failed" -f $script:Passed, $script:Failed)
if ($script:Failed -eq 0 -and -not $KeepWork) {
  Remove-Item -LiteralPath $WorkDir -Recurse -Force -ErrorAction SilentlyContinue
}
elseif (-not $KeepWork) {
  Write-Host 'Evidence kept because checks failed.'
}
if ($script:Failed -gt 0) { exit 1 }
exit 0
