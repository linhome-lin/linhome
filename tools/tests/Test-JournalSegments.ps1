# Functional test for tools/journal/segment-journal.ps1, the offline v4 journal
# segmenter/verifier/stitcher.
#
# The test never reads or writes a real session journal: every fixture is built in
# a temporary directory from a synthetic v4 log (header plus user, assistant, and
# compaction/shadow events) with no live-home path involved. The only exception is
# a deliberately fake `<temp>\.dsh\sessions\...` path used to prove the live-path
# refusal; it is inside the temp tree and is removed with it.
#
# It asserts:
#   a) Segmentation: a multi-frame zstd journal (header frame + one frame per
#      append batch) becomes contiguous, frame-aligned segments whose manifest
#      byte/event/seq totals match the source and whose names encode the seq range.
#   b) Verify: manifest.sha256, per-segment sha256/length, header line, contiguous
#      seq ranges, and a stitched logical event sequence all validate.
#   c) Stitch: with the source deleted, the archive reconstructs a file that is
#      byte-identical to the original AND whose decoded event sequence digest,
#      count, and seq range exactly match the manifest.
#   d) Corruption detection: a flipped segment byte, a broken manifest.sha256, a
#      logically inconsistent manifest (with a re-recorded hash), and non-journal
#      input all fail verification with exit code 3 and without claiming VERIFIED.
#   e) Live-path refusal: an input under a `.dsh\sessions` path is refused with
#      exit code 4 unless -AllowLiveCopy is passed; then only a verified copy is
#      archived and the source is untouched.
#   f) Torn final frame: refused by default, archivable with -AllowTornTail into a
#      byte-identical complete prefix, and verifiable.
#   g) Plain (compression=none) and header-only journals round-trip byte-identically.
#
# Exit codes: 0 all checks pass, 1 at least one check failed, 2 the test harness
# could not run (missing Node/PowerShell fixture tooling).
[CmdletBinding()]
param(
  # Keep the temporary fixture tree for inspection.
  [switch]$KeepTemps
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'

$script:RepoRoot = Split-Path -Parent (Split-Path -Parent $PSScriptRoot)
$script:Segmenter = Join-Path $script:RepoRoot 'tools\journal\segment-journal.ps1'
$script:Codec = Join-Path $script:RepoRoot 'tools\journal\journal-codec.mjs'
$script:PowerShellExe = (Get-Command powershell.exe -ErrorAction Stop).Source
$script:NodeExe = (Get-Command node -ErrorAction Stop).Source
$script:Checks = 0
$script:Failures = 0
$script:Utf8NoBom = New-Object System.Text.UTF8Encoding($false)

function Add-Check {
  param([bool]$Passed, [string]$Name)
  $script:Checks++
  if ($Passed) {
    Write-Host ('  PASS  ' + $Name)
  } else {
    $script:Failures++
    Write-Host ('  FAIL  ' + $Name) -ForegroundColor Red
  }
}

function Assert-True {
  param([bool]$Condition, [string]$Name)
  Add-Check $Condition $Name
}

function Assert-Equal {
  param($Expected, $Actual, [string]$Name)
  $passed = $Expected -eq $Actual
  Add-Check $passed $Name
  if (-not $passed) {
    Write-Host ('        expected: [' + $Expected + ']') -ForegroundColor DarkYellow
    Write-Host ('        actual:   [' + $Actual + ']') -ForegroundColor DarkYellow
  }
}

function Assert-Contains {
  param([string]$Text, [string]$Needle, [string]$Name)
  $passed = $Text.IndexOf($Needle, [System.StringComparison]::OrdinalIgnoreCase) -ge 0
  Add-Check $passed $Name
  if (-not $passed) {
    Write-Host ('        missing: [' + $Needle + '] in output: ' + $Text) -ForegroundColor DarkYellow
  }
}

function Assert-NotContains {
  param([string]$Text, [string]$Needle, [string]$Name)
  $passed = $Text.IndexOf($Needle, [System.StringComparison]::OrdinalIgnoreCase) -lt 0
  Add-Check $passed $Name
  if (-not $passed) {
    Write-Host ('        unexpected: [' + $Needle + '] in output: ' + $Text) -ForegroundColor DarkYellow
  }
}

function Invoke-Segmenter {
  param([string[]]$SegmenterArguments)
  $previous = $ErrorActionPreference
  $ErrorActionPreference = 'Continue'
  try {
    $raw = & $script:PowerShellExe -NoProfile -ExecutionPolicy Bypass -File $script:Segmenter @SegmenterArguments 2>&1
    $code = $LASTEXITCODE
  } finally {
    $ErrorActionPreference = $previous
  }
  $text = ($raw | ForEach-Object { $_.ToString() }) -join "`n"
  return [pscustomobject]@{ ExitCode = $code; Output = $text }
}

function Invoke-Codec {
  param([string[]]$CodecArguments)
  $previous = $ErrorActionPreference
  $ErrorActionPreference = 'Continue'
  try {
    $raw = & $script:NodeExe $script:Codec @CodecArguments 2>&1
    $code = $LASTEXITCODE
  } finally {
    $ErrorActionPreference = $previous
  }
  $text = ($raw | ForEach-Object { $_.ToString() }) -join "`n"
  if ($code -ne 0) {
    throw ('journal codec failed (exit ' + $code + '): ' + $text)
  }
  return (ConvertFrom-Json -InputObject $text)
}

function Get-Sha256 {
  param([string]$Path)
  return (Get-FileHash -LiteralPath $Path -Algorithm SHA256 -ErrorAction Stop).Hash.ToLowerInvariant()
}

function Write-Utf8File {
  param([string]$Path, [string]$Content)
  [System.IO.File]::WriteAllText($Path, $Content, $script:Utf8NoBom)
}

function Read-JsonFile {
  param([string]$Path)
  return ConvertFrom-Json -InputObject (Get-Content -Raw -LiteralPath $Path)
}

# Rewrite manifest.json and re-record manifest.sha256, the way a malicious or
# careless operator would after editing the table of contents.
function Write-ManifestAndHash {
  param([string]$ArchiveDir, $Manifest)
  $json = (ConvertTo-Json -InputObject $Manifest -Depth 12) + "`n"
  $manifestPath = Join-Path $ArchiveDir 'manifest.json'
  Write-Utf8File $manifestPath $json
  $hash = Get-Sha256 $manifestPath
  Write-Utf8File (Join-Path $ArchiveDir 'manifest.sha256') ($hash + "`n")
}

function Copy-Archive {
  param([string]$Source, [string]$Destination)
  New-Item -ItemType Directory -Path $Destination -Force | Out-Null
  Copy-Item -Path (Join-Path $Source '*') -Destination $Destination -Recurse -Force
}

# --- synthetic v4 journal fixture -------------------------------------------

function New-FixtureHeaderLine {
  param([string]$SessionId)
  $header = [ordered]@{
    type = 'session'
    version = 4
    id = $SessionId
    createdAt = 1765000000000
    isSeeded = $false
    delegationDepth = 0
    cwd = 'D:\Projects\Linhome'
  }
  return (ConvertTo-Json -InputObject $header -Compress -Depth 8)
}

function New-UserMessage {
  param([string]$Id, [string]$Text)
  return [ordered]@{
    id = $Id
    role = 'user'
    content = @([ordered]@{ type = 'text'; text = $Text })
    source = [ordered]@{ kind = 'user' }
  }
}

function New-AssistantMessage {
  param([string]$Id, [string]$Text)
  return [ordered]@{
    id = $Id
    role = 'assistant'
    content = @([ordered]@{ type = 'text'; text = $Text })
    source = [ordered]@{ kind = 'model'; provider = 'fixture'; model = 'fixture' }
  }
}

# One plausible v4 event row for the given index. The tool validates the
# envelope (type/seq/time + contiguous seq) and never interprets `data`, so the
# fixture keeps `data` minimal but shaped like the released v4 rows.
function New-FixtureEventRow {
  param([int]$Seq, [long]$CreatedAt)
  $time = $CreatedAt + $Seq + 1
  $row = $null
  if ($Seq -eq 0) {
    $row = [ordered]@{ type = 'turn/start'; data = [ordered]@{ turn = 1 } }
  } elseif ($Seq -eq 1) {
    $row = [ordered]@{ type = 'step/start'; data = [ordered]@{ turn = 1; step = 1 } }
  } elseif ($Seq -eq 2) {
    $row = [ordered]@{ type = 'user/message'; surfaceOp = 'append'; data = (New-UserMessage ('fixture-user-' + $Seq) ('user message ' + $Seq)) }
  } elseif ($Seq -eq 3) {
    $row = [ordered]@{ type = 'assistant/message'; surfaceOp = 'append'; data = [ordered]@{ turn = 1; step = 1; message = (New-AssistantMessage ('fixture-assistant-' + $Seq) ('assistant message ' + $Seq)); stream = @() } }
  } elseif ($Seq -eq 4) {
    $row = [ordered]@{ type = 'step/end'; data = [ordered]@{ turn = 1; step = 1 } }
  } elseif ($Seq -eq 5) {
    $row = [ordered]@{ type = 'turn/end'; data = [ordered]@{ turn = 1; reason = [ordered]@{ kind = 'completed' } } }
  } elseif ($Seq -eq 30) {
    $row = [ordered]@{ type = 'compaction/start'; data = [ordered]@{ compactionId = 'compact-fixture'; turn = $null } }
  } elseif ($Seq -eq 31) {
    $row = [ordered]@{ type = 'compaction/prune'; data = [ordered]@{ shadowedRange = [ordered]@{ start = 2; end = 2 }; shadowedSeqs = @(2); shadowedTokenCount = 10 } }
  } elseif ($Seq -eq 32) {
    $row = [ordered]@{ type = 'compaction/summary'; data = [ordered]@{ compactionId = 'compact-fixture'; summary = @([ordered]@{ type = 'text'; text = 'fixture summary' }); shadowedRange = [ordered]@{ start = 2; end = 2 }; shadowedSeqs = @(2); shadowedTokenCount = 10; provider = 'fixture'; model = 'fixture' } }
  } elseif ($Seq -eq 33) {
    $row = [ordered]@{ type = 'user/message'; surfaceOp = [ordered]@{ op = 'replace'; startSeq = 2; endSeq = 2 }; sourceEventSeqs = @(2); data = [ordered]@{ id = 'fixture-checkpoint'; role = 'user'; content = @([ordered]@{ type = 'text'; text = 'fixture summary' }); source = [ordered]@{ kind = 'compact-checkpoint'; compactionId = 'compact-fixture' } } }
  } elseif ($Seq -eq 34) {
    $row = [ordered]@{ type = 'compaction/end'; data = [ordered]@{ compactionId = 'compact-fixture'; turn = $null } }
  } else {
    $cycle = $Seq % 6
    $turn = [int][Math]::Floor($Seq / 6) + 1
    if ($cycle -eq 0) { $row = [ordered]@{ type = 'turn/start'; data = [ordered]@{ turn = $turn } } }
    elseif ($cycle -eq 1) { $row = [ordered]@{ type = 'step/start'; data = [ordered]@{ turn = $turn; step = 1 } } }
    elseif ($cycle -eq 2) { $row = [ordered]@{ type = 'user/message'; surfaceOp = 'append'; data = (New-UserMessage ('fixture-user-' + $Seq) ('user message ' + $Seq)) } }
    elseif ($cycle -eq 3) { $row = [ordered]@{ type = 'assistant/message'; surfaceOp = 'append'; data = [ordered]@{ turn = $turn; step = 1; message = (New-AssistantMessage ('fixture-assistant-' + $Seq) ('assistant message ' + $Seq)); stream = @() } } }
    elseif ($cycle -eq 4) { $row = [ordered]@{ type = 'step/end'; data = [ordered]@{ turn = $turn; step = 1 } } }
    else { $row = [ordered]@{ type = 'turn/end'; data = [ordered]@{ turn = $turn; reason = [ordered]@{ kind = 'completed' } } } }
  }
  $row['seq'] = $Seq
  $row['time'] = $time
  # Keep a stable key order: type, data, seq, time (order does not matter to the
  # format, but stable fixture bytes make failures reproducible).
  $ordered = [ordered]@{ type = $row['type']; data = $row['data'] }
  if ($row.Contains('surfaceOp')) { $ordered['surfaceOp'] = $row['surfaceOp'] }
  if ($row.Contains('sourceEventSeqs')) { $ordered['sourceEventSeqs'] = $row['sourceEventSeqs'] }
  $ordered['seq'] = $Seq
  $ordered['time'] = $time
  return (ConvertTo-Json -InputObject $ordered -Compress -Depth 12)
}

function New-FixtureJournal {
  param([string]$Directory, [string]$SessionId, [int]$EventCount)
  $createdAt = 1765000000000
  $lines = New-Object System.Collections.Generic.List[string]
  $lines.Add((New-FixtureHeaderLine $SessionId))
  for ($seq = 0; $seq -lt $EventCount; $seq++) {
    $lines.Add((New-FixtureEventRow $seq $createdAt))
  }
  $path = Join-Path $Directory 'session.v4.jsonl'
  Write-Utf8File $path (($lines -join "`n") + "`n")
  return $path
}

$tempRoot = Join-Path ([System.IO.Path]::GetTempPath()) ('linhome-journal-segments-' + [guid]::NewGuid().ToString('N'))
$resultCode = 0
$fixtureEvents = 40
try {
  New-Item -ItemType Directory -Force -Path $tempRoot | Out-Null
  if (-not (Test-Path -LiteralPath $script:Segmenter -PathType Leaf)) {
    throw ('segmenter not found: ' + $script:Segmenter)
  }
  if (-not (Test-Path -LiteralPath $script:Codec -PathType Leaf)) {
    throw ('codec helper not found: ' + $script:Codec)
  }

  # --- fixture: plain log, then a writer-shaped zstd journal ------------------
  $plainPath = New-FixtureJournal $tempRoot 'journal-segments-fixture' $fixtureEvents
  $sourceZstd = Join-Path $tempRoot 'session.v4.jsonl.zstd'
  $encode = Invoke-Codec @('encode', '--input', $plainPath, '--output', $sourceZstd, '--batch', '3')
  Assert-Equal 15 ([int]$encode.frames) 'fixture zstd journal has one header frame plus 14 append frames'
  $sourceHash = Get-Sha256 $sourceZstd
  $sourceAnalysis = Invoke-Codec @('inspect', '--path', $sourceZstd, '--encoding', 'zstd')
  Assert-Equal $fixtureEvents ([int]$sourceAnalysis.eventCount) 'codec decodes every frame, not only the first'

  # --- a) segmentation --------------------------------------------------------
  Write-Host ''
  Write-Host 'segmentation:'
  $archiveA = Join-Path $tempRoot 'archive-events'
  $segment = Invoke-Segmenter @('-InputPath', $sourceZstd, '-OutputDir', $archiveA, '-SegmentEvents', '5', '-SegmentBytes', '1000000')
  Assert-Equal 0 $segment.ExitCode 'segment mode exits 0'
  Assert-Contains $segment.Output 'archived 40 events' 'segment mode reports 40 archived events'
  Assert-Contains $segment.Output 'byte-identical' 'segment mode reports byte-identical stitching'
  Assert-True (Test-Path -LiteralPath (Join-Path $archiveA 'manifest.json')) 'manifest.json is written'
  Assert-True (Test-Path -LiteralPath (Join-Path $archiveA 'manifest.sha256')) 'manifest.sha256 is written'

  $manifest = Read-JsonFile (Join-Path $archiveA 'manifest.json')
  Assert-Equal 'dsh-journal-segments' $manifest.format 'manifest names the archive format'
  Assert-Equal 1 ([int]$manifest.formatVersion) 'manifest records format version 1'
  Assert-Equal 'zstd' $manifest.source.encoding 'manifest records the zstd encoding'
  Assert-Equal $sourceHash $manifest.source.sha256 'manifest records the source sha256'
  Assert-Equal ([long](Get-Item -LiteralPath $sourceZstd).Length) ([long]$manifest.source.bytes) 'manifest records the source byte size'
  Assert-Equal 'journal-segments-fixture' $manifest.source.session.id 'manifest records the session id'
  Assert-Equal 4 ([int]$manifest.source.session.version) 'manifest records the v4 format version'
  Assert-Equal $null $manifest.source.tornTail 'a complete journal records no torn tail'
  Assert-Equal 'byte-identical' $manifest.stitch.mode 'a complete journal records byte-identical stitching'
  Assert-Equal $fixtureEvents ([int]$manifest.stitch.eventCount) 'manifest stitch event count is 40'
  Assert-Equal 0 ([int]$manifest.stitch.firstSeq) 'manifest first seq is 0'
  Assert-Equal 39 ([int]$manifest.stitch.lastSeq) 'manifest last seq is 39'
  Assert-Equal ([string]$sourceAnalysis.eventSequenceSha256) ([string]$manifest.stitch.eventSequenceSha256) 'manifest event sequence digest matches a full decode'

  $segments = @($manifest.segments)
  Assert-Equal 13 $segments.Count 'five-event threshold yields 13 frame-aligned segments'
  $frameTotal = 0
  $eventTotal = 0
  $byteTotal = [long]0
  $expectedSeq = 0
  for ($index = 0; $index -lt $segments.Count; $index++) {
    $entry = $segments[$index]
    Assert-Equal ($index + 1) ([int]$entry.index) ('segment ' + ($index + 1) + ' index is ordered')
    $frameTotal += [int]$entry.frameCount
    $eventTotal += [int]$entry.eventCount
    $byteTotal += [long]$entry.bytes
    Assert-Equal ([long]$byteTotal - [long]$entry.bytes) ([long]$entry.sourceOffset) ('segment ' + ($index + 1) + ' source offset is contiguous')
    if ([int]$entry.eventCount -gt 0) {
      Assert-Equal $expectedSeq ([int]$entry.firstSeq) ('segment ' + ($index + 1) + ' starts at the expected seq')
      $expectedSeq = [int]$entry.lastSeq + 1
    }
    if ($index -eq 0) {
      Assert-True (([string]$entry.kind -eq 'header+events')) 'segment 1 carries the header plus events'
    } else {
      Assert-Equal 'events' ([string]$entry.kind) ('segment ' + ($index + 1) + ' carries events only')
    }
    $segmentFile = Join-Path $archiveA ([string]$entry.file).Replace('/', '\')
    Assert-True (Test-Path -LiteralPath $segmentFile) ('segment ' + ($index + 1) + ' file exists')
    Assert-Equal ([string]$entry.sha256) (Get-Sha256 $segmentFile) ('segment ' + ($index + 1) + ' sha256 matches the manifest')
    Assert-Equal ([long]$entry.bytes) ([long](Get-Item -LiteralPath $segmentFile).Length) ('segment ' + ($index + 1) + ' length matches the manifest')
    Assert-True (([string]$entry.file) -match '^segments/\d{4}-\d{6}-\d{6}\.jsonl\.zstd$') ('segment ' + ($index + 1) + ' filename encodes the padded seq range')
  }
  Assert-Equal 15 $frameTotal 'segment frame counts add up to the writer publish units'
  Assert-Equal $fixtureEvents $eventTotal 'segment event counts add up to the journal event count'
  Assert-Equal ([long]$manifest.source.bytes) $byteTotal 'segment bytes add up to the source file size'

  # A byte threshold exercises the second soft limit: volumes close at frame
  # boundaries even when the event count would allow more frames.
  $byteArchive = Join-Path $tempRoot 'archive-bytes'
  $byteSegment = Invoke-Segmenter @('-InputPath', $sourceZstd, '-OutputDir', $byteArchive, '-SegmentEvents', '1000000', '-SegmentBytes', '150')
  Assert-Equal 0 $byteSegment.ExitCode 'byte-threshold segmentation exits 0'
  $byteManifest = Read-JsonFile (Join-Path $byteArchive 'manifest.json')
  $byteSegments = @($byteManifest.segments)
  Assert-True ($byteSegments.Count -gt 1) 'a byte threshold closes more than one volume'
  $byteFrameTotal = 0
  foreach ($entry in $byteSegments) { $byteFrameTotal += [int]$entry.frameCount }
  Assert-Equal 15 $byteFrameTotal 'byte-threshold volumes never split a writer frame'
  Assert-Equal $fixtureEvents ([int]$byteManifest.stitch.eventCount) 'byte-threshold volumes still cover every event'
  Assert-Equal 0 (Invoke-Segmenter @('-JournalDir', $byteArchive)).ExitCode 'byte-threshold archive verifies'
  # --- b) verify --------------------------------------------------------------
  Write-Host ''
  Write-Host 'verify:'
  $verify = Invoke-Segmenter @('-JournalDir', $archiveA)
  Assert-Equal 0 $verify.ExitCode 'verify exits 0 on a sound archive'
  Assert-Contains $verify.Output 'VERIFIED 13 segments, 40 events' 'verify reports the segment and event totals'
  Assert-Contains $verify.Output 'byte-identical stitch sha256' 'verify reports the byte-identical stitch digest'

  # --- c) stitch without the source ------------------------------------------
  Write-Host ''
  Write-Host 'stitch:'
  $sourceBackup = Join-Path $tempRoot 'source-backup.zstd'
  Copy-Item -LiteralPath $sourceZstd -Destination $sourceBackup
  Remove-Item -LiteralPath $sourceZstd -Force
  $stitchedPath = Join-Path (Join-Path $tempRoot 'stitched') 'session.v4.jsonl.zstd'
  $stitch = Invoke-Segmenter @('-JournalDir', $archiveA, '-OutputPath', $stitchedPath)
  Assert-Equal 0 $stitch.ExitCode 'stitch exits 0 with the original journal deleted'
  Assert-Contains $stitch.Output 'byte-identical to the source journal' 'stitch reports byte identity with the source'
  Assert-Equal $sourceHash (Get-Sha256 $stitchedPath) 'stitched file is byte-identical to the original journal'
  Assert-Equal ([long]$manifest.stitch.bytes) ([long](Get-Item -LiteralPath $stitchedPath).Length) 'stitched file has the recorded byte size'
  $stitchedAnalysis = Invoke-Codec @('inspect', '--path', $stitchedPath, '--encoding', 'zstd')
  Assert-Equal ([int]$manifest.stitch.eventCount) ([int]$stitchedAnalysis.eventCount) 'stitched file decodes to the recorded event count'
  Assert-Equal ([int]$manifest.stitch.firstSeq) ([int]$stitchedAnalysis.firstSeq) 'stitched file starts at the recorded seq'
  Assert-Equal ([int]$manifest.stitch.lastSeq) ([int]$stitchedAnalysis.lastSeq) 'stitched file ends at the recorded seq'
  Assert-Equal ([string]$manifest.stitch.eventSequenceSha256) ([string]$stitchedAnalysis.eventSequenceSha256) 'stitched event sequence digest matches the manifest exactly'
  $verifyAfter = Invoke-Segmenter @('-JournalDir', $archiveA)
  Assert-Equal 0 $verifyAfter.ExitCode 'archive stays verifiable after stitching'
  $stitchAgain = Invoke-Segmenter @('-JournalDir', $archiveA, '-OutputPath', $stitchedPath)
  Assert-Equal 2 $stitchAgain.ExitCode 'stitch refuses to overwrite an existing output file'
  Move-Item -LiteralPath $sourceBackup -Destination $sourceZstd

  # --- d) corruption detection ------------------------------------------------
  Write-Host ''
  Write-Host 'corruption detection:'
  $tamperedArchive = Join-Path $tempRoot 'archive-tampered-byte'
  Copy-Archive $archiveA $tamperedArchive
  $tamperedManifest = Read-JsonFile (Join-Path $tamperedArchive 'manifest.json')
  $tamperedFile = Join-Path $tamperedArchive ([string](@($tamperedManifest.segments)[1].file)).Replace('/', '\')
  $tamperedBytes = [System.IO.File]::ReadAllBytes($tamperedFile)
  $tamperedBytes[[int][Math]::Floor($tamperedBytes.Length / 2)] = [byte]($tamperedBytes[[int][Math]::Floor($tamperedBytes.Length / 2)] -bxor 0xFF)
  [System.IO.File]::WriteAllBytes($tamperedFile, $tamperedBytes)
  $tamperedVerify = Invoke-Segmenter @('-JournalDir', $tamperedArchive)
  Assert-Equal 3 $tamperedVerify.ExitCode 'a flipped segment byte fails verification with exit 3'
  Assert-Contains $tamperedVerify.Output 'sha256 mismatch' 'the failure names the segment sha256 mismatch'
  Assert-NotContains $tamperedVerify.Output 'VERIFIED' 'a corrupt archive never reports VERIFIED'

  $brokenManifestArchive = Join-Path $tempRoot 'archive-broken-manifest-hash'
  Copy-Archive $archiveA $brokenManifestArchive
  $brokenManifestPath = Join-Path $brokenManifestArchive 'manifest.json'
  Write-Utf8File $brokenManifestPath ((Get-Content -Raw -LiteralPath $brokenManifestPath) + ' ')
  $brokenVerify = Invoke-Segmenter @('-JournalDir', $brokenManifestArchive)
  Assert-Equal 3 $brokenVerify.ExitCode 'a manifest whose recorded sha256 no longer matches fails with exit 3'
  Assert-Contains $brokenVerify.Output 'manifest integrity check failed' 'the failure names manifest integrity'

  # Logical corruption that keeps every byte hash valid: edit the table of
  # contents (seq range) and re-record manifest.sha256.
  $logicalArchive = Join-Path $tempRoot 'archive-logical-tamper'
  Copy-Archive $archiveA $logicalArchive
  $logicalManifest = Read-JsonFile (Join-Path $logicalArchive 'manifest.json')
  $logicalSegments = @($logicalManifest.segments)
  $logicalSegments[1].eventCount = 999
  $logicalManifest.segments = $logicalSegments
  Write-ManifestAndHash $logicalArchive $logicalManifest
  $logicalVerify = Invoke-Segmenter @('-JournalDir', $logicalArchive)
  Assert-Equal 3 $logicalVerify.ExitCode 'a hash-consistent but logically inconsistent manifest fails with exit 3'
  Assert-NotContains $logicalVerify.Output 'VERIFIED' 'a logically inconsistent archive never reports VERIFIED'

  $missingSegmentArchive = Join-Path $tempRoot 'archive-missing-segment'
  Copy-Archive $archiveA $missingSegmentArchive
  $missingManifest = Read-JsonFile (Join-Path $missingSegmentArchive 'manifest.json')
  $missingFile = Join-Path $missingSegmentArchive ([string](@($missingManifest.segments)[2].file)).Replace('/', '\')
  Remove-Item -LiteralPath $missingFile -Force
  $missingVerify = Invoke-Segmenter @('-JournalDir', $missingSegmentArchive)
  Assert-Equal 3 $missingVerify.ExitCode 'a missing segment file fails verification with exit 3'
  Assert-Contains $missingVerify.Output 'missing segment file' 'the failure names the missing segment'

  $garbagePath = Join-Path $tempRoot 'garbage.jsonl.zstd'
  Write-Utf8File $garbagePath 'this is not a zstandard frame'
  $garbageOut = Join-Path $tempRoot 'archive-garbage'
  $garbage = Invoke-Segmenter @('-InputPath', $garbagePath, '-OutputDir', $garbageOut)
  Assert-Equal 3 $garbage.ExitCode 'a non-frame file with a .zstd suffix fails with exit 3'
  Assert-Contains $garbage.Output 'not a Zstandard journal' 'the failure names the missing frame magic'

  $v3Dir = Join-Path $tempRoot 'v3'
  New-Item -ItemType Directory -Path $v3Dir -Force | Out-Null
  $v3Path = Join-Path $v3Dir 'session.v3.jsonl'
  Write-Utf8File $v3Path ((New-FixtureHeaderLine 'journal-segments-v3').Replace('"version":4', '"version":3') + "`n")
  $v3Out = Join-Path $tempRoot 'archive-v3'
  $v3 = Invoke-Segmenter @('-InputPath', $v3Path, '-OutputDir', $v3Out)
  Assert-Equal 3 $v3.ExitCode 'a v3 journal is refused with exit 3'
  Assert-Contains $v3.Output 'unsupported session format version 3' 'the failure names the unsupported version'

  # --- e) live-path refusal ---------------------------------------------------
  Write-Host ''
  Write-Host 'live-path refusal:'
  $liveSessionDir = Join-Path $tempRoot '.dsh\sessions\--proj--\live-session'
  New-Item -ItemType Directory -Path $liveSessionDir -Force | Out-Null
  $liveJournal = Join-Path $liveSessionDir 'session.v4.jsonl'
  Copy-Item -LiteralPath $plainPath -Destination $liveJournal
  $liveHashBefore = Get-Sha256 $liveJournal
  $refusedOut = Join-Path $tempRoot 'archive-refused-live'
  $refused = Invoke-Segmenter @('-InputPath', $liveJournal, '-OutputDir', $refusedOut)
  Assert-Equal 4 $refused.ExitCode 'a journal under .dsh\sessions is refused with exit 4'
  Assert-Contains $refused.Output 'refusing to read a live session journal' 'the refusal names the live path rule'
  Assert-True (-not (Test-Path -LiteralPath $refusedOut)) 'a refused live read creates no output directory'

  $liveCopyOut = Join-Path $tempRoot 'archive-live-copy'
  $liveCopy = Invoke-Segmenter @('-InputPath', $liveJournal, '-OutputDir', $liveCopyOut, '-AllowLiveCopy')
  Assert-Equal 0 $liveCopy.ExitCode '-AllowLiveCopy archives a verified copy with exit 0'
  Assert-Contains $liveCopy.Output 'copied live journal' 'the copy step is reported'
  Assert-Equal $liveHashBefore (Get-Sha256 $liveJournal) 'the live journal is not modified'
  $liveManifest = Read-JsonFile (Join-Path $liveCopyOut 'manifest.json')
  Assert-Equal 'source/session.v4.jsonl' $liveManifest.source.archivedCopy 'the manifest records the archived copy'
  Assert-True (Test-Path -LiteralPath (Join-Path $liveCopyOut 'source\session.v4.jsonl')) 'the archived copy exists in the archive'
  Assert-Equal $liveHashBefore $liveManifest.source.sha256 'the archived copy hash matches the live journal'
  $liveVerify = Invoke-Segmenter @('-JournalDir', $liveCopyOut)
  Assert-Equal 0 $liveVerify.ExitCode 'the live-copy archive verifies'

  $liveOutputRefused = Invoke-Segmenter @('-InputPath', $plainPath, '-OutputDir', (Join-Path $tempRoot '.dsh\sessions\--proj--\out'))
  Assert-Equal 4 $liveOutputRefused.ExitCode 'an archive output under .dsh\sessions is refused with exit 4'

  # --- f) torn final frame ----------------------------------------------------
  Write-Host ''
  Write-Host 'torn final frame:'
  $tornSource = Join-Path $tempRoot 'session.torn.v4.jsonl.zstd'
  $wholeBytes = [System.IO.File]::ReadAllBytes($sourceZstd)
  $keptBytes = [byte[]]::new($wholeBytes.Length - 20)
  [System.Array]::Copy($wholeBytes, $keptBytes, $keptBytes.Length)
  [System.IO.File]::WriteAllBytes($tornSource, $keptBytes)
  $tornRefused = Invoke-Segmenter @('-InputPath', $tornSource, '-OutputDir', (Join-Path $tempRoot 'archive-torn-refused'))
  Assert-Equal 3 $tornRefused.ExitCode 'a torn final frame is refused with exit 3 by default'
  Assert-Contains $tornRefused.Output 'torn final frame' 'the refusal reports the torn frame offset'

  $tornOut = Join-Path $tempRoot 'archive-torn-allowed'
  $tornAllowed = Invoke-Segmenter @('-InputPath', $tornSource, '-OutputDir', $tornOut, '-AllowTornTail')
  Assert-Equal 0 $tornAllowed.ExitCode '-AllowTornTail archives the complete prefix with exit 0'
  $tornManifest = Read-JsonFile (Join-Path $tornOut 'manifest.json')
  Assert-Equal 'byte-identical-prefix' $tornManifest.stitch.mode 'a torn archive records prefix-only stitching'
  Assert-True ($null -ne $tornManifest.source.tornTail) 'a torn archive records the torn tail'
  Assert-Equal ([long]$tornManifest.source.tornTail.offset + [long]$tornManifest.source.tornTail.bytes) ([long]$tornManifest.source.bytes) 'the torn tail is the source suffix'
  Assert-Equal 39 ([int]$tornManifest.stitch.eventCount) 'the complete prefix holds the 39 decodable events (the final one-event frame is torn)'
  $tornStitchPath = Join-Path $tempRoot 'stitched-torn.zstd'
  $tornStitch = Invoke-Segmenter @('-JournalDir', $tornOut, '-OutputPath', $tornStitchPath)
  Assert-Equal 0 $tornStitch.ExitCode 'a prefix archive stitches with exit 0'
  Assert-Contains $tornStitch.Output 'complete source prefix' 'the prefix stitch is reported as prefix-only'
  $prefixBytes = [byte[]]::new([int]$tornManifest.stitch.bytes)
  [System.Array]::Copy($wholeBytes, $prefixBytes, $prefixBytes.Length)
  Assert-Equal ([System.Convert]::ToBase64String($prefixBytes)) ([System.Convert]::ToBase64String([System.IO.File]::ReadAllBytes($tornStitchPath))) 'prefix stitching is byte-identical to the complete source prefix'
  $tornVerify = Invoke-Segmenter @('-JournalDir', $tornOut)
  Assert-Equal 0 $tornVerify.ExitCode 'a prefix archive verifies'

  # --- g) plain and header-only journals --------------------------------------
  Write-Host ''
  Write-Host 'plain and header-only journals:'
  $plainArchive = Join-Path $tempRoot 'archive-plain'
  $plainSegment = Invoke-Segmenter @('-InputPath', $plainPath, '-OutputDir', $plainArchive, '-SegmentEvents', '8', '-SegmentBytes', '1000000')
  Assert-Equal 0 $plainSegment.ExitCode 'plain segmentation exits 0'
  $plainManifest = Read-JsonFile (Join-Path $plainArchive 'manifest.json')
  Assert-Equal 'none' $plainManifest.source.encoding 'plain archive records encoding none'
  Assert-Equal 5 (@($plainManifest.segments).Count) 'a 40-event plain journal at 8 events per segment yields 5 segments'
  Assert-True (([string](@($plainManifest.segments)[1].file)) -match '^segments/\d{4}-\d{6}-\d{6}\.jsonl$') 'plain segments keep the .jsonl suffix'
  Assert-Equal 8 ([int](@($plainManifest.segments)[1].lineCount)) 'plain segment records its line count'
  $plainStitchPath = Join-Path $tempRoot 'stitched-plain.jsonl'
  $plainStitch = Invoke-Segmenter @('-JournalDir', $plainArchive, '-OutputPath', $plainStitchPath)
  Assert-Equal 0 $plainStitch.ExitCode 'plain stitch exits 0'
  Assert-Equal (Get-Sha256 $plainPath) (Get-Sha256 $plainStitchPath) 'plain stitching is byte-identical'
  Assert-Equal 0 (Invoke-Segmenter @('-JournalDir', $plainArchive)).ExitCode 'plain archive verifies'

  $headerOnlyDir = Join-Path $tempRoot 'header-only'
  New-Item -ItemType Directory -Path $headerOnlyDir -Force | Out-Null
  $headerOnlyPath = Join-Path $headerOnlyDir 'session.v4.jsonl.zstd'
  $headerOnlyPlain = Join-Path $headerOnlyDir 'session.v4.jsonl'
  Write-Utf8File $headerOnlyPlain ((New-FixtureHeaderLine 'journal-segments-header-only') + "`n")
  $null = Invoke-Codec @('encode', '--input', $headerOnlyPlain, '--output', $headerOnlyPath, '--batch', '3')
  $headerOnlyArchive = Join-Path $tempRoot 'archive-header-only'
  $headerOnly = Invoke-Segmenter @('-InputPath', $headerOnlyPath, '-OutputDir', $headerOnlyArchive)
  Assert-Equal 0 $headerOnly.ExitCode 'a header-only journal segments with exit 0'
  $headerOnlyManifest = Read-JsonFile (Join-Path $headerOnlyArchive 'manifest.json')
  $headerOnlySegments = @($headerOnlyManifest.segments)
  Assert-Equal 1 $headerOnlySegments.Count 'a header-only journal is one segment'
  Assert-Equal 'header' ([string]$headerOnlySegments[0].kind) 'the only segment is a header-kind segment'
  Assert-True (Test-Path -LiteralPath (Join-Path $headerOnlyArchive 'segments\0001-header.jsonl.zstd')) 'the header-only segment has the header filename form'
  $headerOnlyStitch = Join-Path $tempRoot 'stitched-header-only.zstd'
  Assert-Equal 0 (Invoke-Segmenter @('-JournalDir', $headerOnlyArchive, '-OutputPath', $headerOnlyStitch)).ExitCode 'a header-only archive verifies and stitches'
  Assert-Equal (Get-Sha256 $headerOnlyPath) (Get-Sha256 $headerOnlyStitch) 'header-only stitching is byte-identical'

  # --- usage refusals ---------------------------------------------------------
  Write-Host ''
  Write-Host 'usage refusals:'
  Assert-Equal 2 (Invoke-Segmenter @('-InputPath', (Join-Path $tempRoot 'absent.jsonl.zstd'), '-OutputDir', (Join-Path $tempRoot 'archive-absent'))).ExitCode 'a missing input journal is a usage error (exit 2)'
  $nonEmpty = Join-Path $tempRoot 'archive-non-empty'
  New-Item -ItemType Directory -Path $nonEmpty -Force | Out-Null
  Write-Utf8File (Join-Path $nonEmpty 'keep.txt') 'existing'
  Assert-Equal 2 (Invoke-Segmenter @('-InputPath', $plainPath, '-OutputDir', $nonEmpty)).ExitCode 'a non-empty output directory is a usage error (exit 2)'
  $wrongExtension = Join-Path $tempRoot 'journal.txt'
  Copy-Item -LiteralPath $plainPath -Destination $wrongExtension
  $wrongExtensionRun = Invoke-Segmenter @('-InputPath', $wrongExtension, '-OutputDir', (Join-Path $tempRoot 'archive-wrong-extension'))
  Assert-Equal 2 $wrongExtensionRun.ExitCode 'a non-journal filename is a usage error (exit 2)'
  Assert-Contains $wrongExtensionRun.Output 'not a v4 session journal' 'the usage error names the expected journal suffixes'
  Assert-Equal 2 (Invoke-Segmenter @('-JournalDir', (Join-Path $tempRoot 'absent-archive'))).ExitCode 'verifying a missing archive is a usage error (exit 2)'
} catch {
  $script:Failures++
  Write-Host ('  FAIL  test harness error: ' + $_.Exception.Message) -ForegroundColor Red
  Write-Host ($_.ScriptStackTrace) -ForegroundColor DarkYellow
} finally {
  if ($KeepTemps) {
    Write-Host ''
    Write-Host ('fixtures kept at: ' + $tempRoot)
  } else {
    try {
      Remove-Item -LiteralPath $tempRoot -Recurse -Force -ErrorAction Stop
    } catch {
      Write-Host ('could not remove temporary fixture tree: ' + $tempRoot) -ForegroundColor DarkYellow
    }
  }
}

if ($script:Failures -gt 0) {
  $resultCode = 1
  Write-Host ''
  Write-Host ('FAILED: ' + $script:Failures + ' of ' + $script:Checks + ' checks failed.') -ForegroundColor Red
} else {
  Write-Host ''
  Write-Host ('OK: ' + $script:Checks + ' checks passed.')
}
exit $resultCode
