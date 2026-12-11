# Segment one logical v4 session journal into many physical volume files plus a
# table-of-contents manifest, verify an archive, and stitch it back into one file.
#
# What a v4 journal is (source of truth in this checkout):
#   packages/session/session-persistence-jsonl/src/index.ts
#   packages/session/session-persistence-jsonl/src/zstd.ts
#   packages/session/session-persistence-jsonl/src/format.ts
#
# The artifact is one header JSON line, then event JSON lines. With
# compression=zstd it is a CONCATENATION OF INDEPENDENT, CHECKSUMMED Zstandard
# FRAMES: the header is its own first frame and every durable append batch is
# one complete frame (see `encodeMaterialization` / `encodeEventBatch` /
# `appendLines`). With compression=none the same logical content is plain
# newline-terminated lines.
#
# Therefore a segment boundary may only be a COMPLETE-FRAME boundary (zstd) or a
# line boundary (none). This tool never splits a frame and never recompresses:
# segments are byte-for-byte slices of the source artifact, so stitching the
# segments in order reproduces the source file BYTE-IDENTICALLY. Each segment
# after the first is a bare event-frame stream with no header, exactly as the
# writer appends them; segments are physical volumes of one journal, not
# standalone session logs (the current reader still requires a header first).
#
# Modes (choose one parameter set):
#   Segment: -InputPath <session.v4.jsonl[.zstd]> -OutputDir <new dir>
#   Verify:  -JournalDir <archive dir>
#   Stitch:  -JournalDir <archive dir> -OutputPath <single file>
#
# A live journal under a `.dsh\sessions` path is refused unless -AllowLiveCopy
# is passed; that flag copies the artifact into the archive first, verifies the
# copy's SHA-256 against the original, and segments the copy. The source is
# never opened for writing and never modified.
#
# Exit codes: 0 success, 1 runtime failure, 2 invalid input, 3 verification or
# data failure, 4 refused by a safety rule.
#
# Windows PowerShell 5.1 compatible. Requires Node on PATH with node:zlib
# Zstandard support (the codec helper next to this script; see journal-codec.mjs).
[CmdletBinding(DefaultParameterSetName = 'Segment')]
param(
  # Existing v4 journal to archive (`session.v4.jsonl` or `session.v4.jsonl.zstd`).
  [Parameter(ParameterSetName = 'Segment', Mandatory = $true)]
  [string]$InputPath,

  # New, empty (or absent) directory that receives manifest.json and segments/.
  [Parameter(ParameterSetName = 'Segment', Mandatory = $true)]
  [string]$OutputDir,

  # Archive directory created by Segment mode (holds manifest.json and manifest.sha256).
  [Parameter(ParameterSetName = 'Journal', Mandatory = $true)]
  [string]$JournalDir,

  # Optional stitch target: when set, Verify also reconstructs one file here.
  [Parameter(ParameterSetName = 'Journal')]
  [string]$OutputPath,

  # Soft target for events per segment; a segment always contains whole frames,
  # so one oversized append frame may exceed this value.
  [Parameter(ParameterSetName = 'Segment')]
  [ValidateRange(1, 2147483647)]
  [int]$SegmentEvents = 512,

  # Soft target for source bytes per segment; same whole-frame caveat.
  [Parameter(ParameterSetName = 'Segment')]
  [ValidateRange(1, 1099511627776)]
  [long]$SegmentBytes = 4194304,

  # Archive a verified copy of a journal located under a `.dsh\sessions` path.
  [Parameter(ParameterSetName = 'Segment')]
  [switch]$AllowLiveCopy,

  # Archive only the complete prefix of a journal whose final frame is torn.
  [Parameter(ParameterSetName = 'Segment')]
  [switch]$AllowTornTail
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'

$script:FormatName = 'dsh-journal-segments'
$script:FormatVersion = 1
$script:ExitRuntime = 1
$script:ExitUsage = 2
$script:ExitVerification = 3
$script:ExitRefusal = 4
$script:CodecPath = Join-Path $PSScriptRoot 'journal-codec.mjs'
$script:NodePath = $null
$script:Utf8NoBom = New-Object System.Text.UTF8Encoding($false)
# A live session journal: the live home stores journals under <home>\.dsh\sessions.
$script:LiveJournalPattern = '(?i)(^|[\\/])\.dsh[\\/]sessions([\\/]|$)'

function Fail {
  param([int]$Code, [string]$Message)
  $exception = New-Object System.InvalidOperationException($Message)
  $exception.Data['JournalSegmentsExitCode'] = $Code
  throw $exception
}

function Get-LinhomeExitCode {
  param([System.Management.Automation.ErrorRecord]$ErrorRecord)
  $code = $script:ExitRuntime
  if ($null -ne $ErrorRecord.Exception.Data -and $ErrorRecord.Exception.Data.Contains('JournalSegmentsExitCode')) {
    $code = [int]$ErrorRecord.Exception.Data['JournalSegmentsExitCode']
  }
  return $code
}

function Write-Log {
  param([string]$Message)
  Write-Output ('journal-segments: ' + $Message)
}

function Get-NormalizedPath {
  param([string]$Path, [string]$Name)
  if ([string]::IsNullOrWhiteSpace($Path)) {
    Fail $script:ExitUsage ($Name + ' path is empty')
  }
  try {
    return [System.IO.Path]::GetFullPath($Path)
  } catch {
    Fail $script:ExitUsage ($Name + ' path is invalid: ' + $Path)
  }
}

function Test-IsWithin {
  param([string]$Child, [string]$Parent)
  $childFull = $Child.TrimEnd('\', '/')
  $parentFull = $Parent.TrimEnd('\', '/')
  if ($childFull.Equals($parentFull, [System.StringComparison]::OrdinalIgnoreCase)) {
    return $true
  }
  return $childFull.StartsWith($parentFull + [System.IO.Path]::DirectorySeparatorChar, [System.StringComparison]::OrdinalIgnoreCase)
}

function Test-LiveJournalPath {
  param([string]$Path)
  return [regex]::IsMatch($Path, $script:LiveJournalPattern)
}

function Read-Utf8Text {
  param([string]$Path)
  return [System.IO.File]::ReadAllText($Path, (New-Object System.Text.UTF8Encoding($false)))
}

function Write-Utf8Text {
  param([string]$Path, [string]$Content)
  [System.IO.File]::WriteAllText($Path, $Content, (New-Object System.Text.UTF8Encoding($false)))
}

function Get-BytesSha256 {
  param([byte[]]$Bytes)
  $sha = [System.Security.Cryptography.SHA256]::Create()
  try {
    return ([System.BitConverter]::ToString($sha.ComputeHash($Bytes))).Replace('-', '').ToLowerInvariant()
  } finally {
    $sha.Dispose()
  }
}

function Get-FileSha256 {
  param([string]$Path)
  return (Get-FileHash -LiteralPath $Path -Algorithm SHA256 -ErrorAction Stop).Hash.ToLowerInvariant()
}

function Get-JournalEncoding {
  param([string]$Path)
  $name = [System.IO.Path]::GetFileName($Path)
  if ($name.EndsWith('.jsonl.zstd', [System.StringComparison]::OrdinalIgnoreCase)) {
    return 'zstd'
  }
  if ($name.EndsWith('.jsonl', [System.StringComparison]::OrdinalIgnoreCase)) {
    return 'none'
  }
  Fail $script:ExitUsage ('input is not a v4 session journal (expected *.jsonl or *.jsonl.zstd): ' + $name)
}

# Run the offline codec helper. Success is JSON on stdout; a non-zero node exit
# maps to a data failure with the helper's diagnostic preserved.
function Invoke-JournalCodec {
  param([string[]]$CodecArguments)
  $previous = $ErrorActionPreference
  $ErrorActionPreference = 'Continue'
  try {
    $raw = & $script:NodePath $script:CodecPath @CodecArguments 2>&1
    $code = $LASTEXITCODE
  } finally {
    $ErrorActionPreference = $previous
  }
  $text = ($raw | ForEach-Object { $_.ToString() }) -join "`n"
  if ($code -ne 0) {
    $detail = $text.Trim()
    if ($detail.Length -gt 0) {
      Fail $script:ExitVerification ('journal codec failed (node exit ' + $code + '): ' + $detail)
    }
    Fail $script:ExitVerification ('journal codec failed (node exit ' + $code + ')')
  }
  try {
    return ConvertFrom-Json -InputObject $text
  } catch {
    $preview = $text
    if ($preview.Length -gt 400) { $preview = $preview.Substring(0, 400) }
    Fail $script:ExitVerification ('journal codec returned invalid JSON: ' + $preview)
  }
}

# Copy one byte range from a source file into a new destination file without
# materializing the whole journal in memory twice.
function Copy-FileRange {
  param([string]$SourcePath, [string]$DestinationPath, [long]$Offset, [long]$Length)
  $source = [System.IO.File]::Open($SourcePath, [System.IO.FileMode]::Open, [System.IO.FileAccess]::Read, [System.IO.FileShare]::ReadWrite)
  try {
    $source.Position = $Offset
    $destination = [System.IO.File]::Create($DestinationPath)
    try {
      $buffer = New-Object byte[] 1048576
      $remaining = $Length
      while ($remaining -gt 0) {
        $want = [int][System.Math]::Min([long]$buffer.Length, $remaining)
        $read = $source.Read($buffer, 0, $want)
        if ($read -le 0) {
          Fail $script:ExitRuntime ('unexpected end of source while copying byte range at offset ' + $Offset)
        }
        $destination.Write($buffer, 0, $read)
        $remaining -= $read
      }
    } finally {
      $destination.Dispose()
    }
  } finally {
    $source.Dispose()
  }
}

function Write-ArchiveManifest {
  param([string]$JournalRoot, [System.Collections.IDictionary]$Manifest)
  $manifestJson = (ConvertTo-Json -InputObject $Manifest -Depth 12) + "`n"
  $manifestPath = Join-Path $JournalRoot 'manifest.json'
  $hashPath = Join-Path $JournalRoot 'manifest.sha256'
  $temporaryPath = $manifestPath + '.tmp'
  Write-Utf8Text $temporaryPath $manifestJson
  $manifestHash = Get-FileSha256 $temporaryPath
  Write-Utf8Text $hashPath ($manifestHash + "`n")
  Move-Item -LiteralPath $temporaryPath -Destination $manifestPath -Force -ErrorAction Stop
  return $manifestHash
}

function Read-ArchiveManifest {
  param([string]$JournalRoot)
  $manifestPath = Join-Path $JournalRoot 'manifest.json'
  $hashPath = Join-Path $JournalRoot 'manifest.sha256'
  if (-not (Test-Path -LiteralPath $manifestPath -PathType Leaf)) {
    Fail $script:ExitVerification ('archive has no manifest.json: ' + $JournalRoot)
  }
  if (-not (Test-Path -LiteralPath $hashPath -PathType Leaf)) {
    Fail $script:ExitVerification ('archive has no manifest.sha256: ' + $JournalRoot)
  }
  $bytes = [System.IO.File]::ReadAllBytes($manifestPath)
  $actual = Get-BytesSha256 $bytes
  $expected = (Read-Utf8Text $hashPath).Trim().ToLowerInvariant()
  if ($actual -ne $expected) {
    Fail $script:ExitVerification ('manifest integrity check failed: manifest.json sha256 is ' + $actual + ' but manifest.sha256 records ' + $expected)
  }
  $json = [System.Text.Encoding]::UTF8.GetString($bytes)
  $manifest = $null
  try {
    $manifest = ConvertFrom-Json -InputObject $json
  } catch {
    Fail $script:ExitVerification 'manifest.json is not valid JSON'
  }
  return $manifest
}

# Build a short scalar digest of the header metadata stored in the manifest.
function Get-ManifestSession {
  param($Header)
  return [ordered]@{
    id = [string]$Header.id
    version = [long]$Header.version
    createdAt = [long]$Header.createdAt
    isSeeded = $Header.isSeeded
    delegationDepth = $Header.delegationDepth
    cwd = $Header.cwd
    parentSession = $Header.parentSession
    origin = $Header.origin
    agentPreset = $Header.agentPreset
  }
}

function Format-SeqRange {
  param($FirstSeq, $LastSeq)
  if ($null -eq $FirstSeq) { return 'none' }
  return ('seq ' + $FirstSeq + '..' + $LastSeq)
}

function Invoke-SegmentMode {
  $inputFull = Get-NormalizedPath $InputPath 'Input path'
  if (-not (Test-Path -LiteralPath $inputFull -PathType Leaf)) {
    Fail $script:ExitUsage ('input journal does not exist: ' + $inputFull)
  }
  $encoding = Get-JournalEncoding $inputFull
  $outputFull = Get-NormalizedPath $OutputDir 'Output directory'
  if (Test-LiveJournalPath $outputFull) {
    Fail $script:ExitRefusal ('refusing to write an archive under a live .dsh\sessions path: ' + $outputFull)
  }
  $liveInput = Test-LiveJournalPath $inputFull
  if ($liveInput -and -not $AllowLiveCopy) {
    Fail $script:ExitRefusal ('refusing to read a live session journal: ' + $inputFull + '; pass -AllowLiveCopy to archive a verified copy (the original is never modified)')
  }
  if ($SegmentEvents -lt 1) { Fail $script:ExitUsage ('-SegmentEvents must be at least 1') }
  if ($SegmentBytes -lt 1) { Fail $script:ExitUsage ('-SegmentBytes must be at least 1') }

  if (Test-Path -LiteralPath $outputFull) {
    if (-not (Test-Path -LiteralPath $outputFull -PathType Container)) {
      Fail $script:ExitUsage ('output path exists and is not a directory: ' + $outputFull)
    }
    $existing = @(Get-ChildItem -LiteralPath $outputFull -Force)
    if ($existing.Count -gt 0) {
      Fail $script:ExitUsage ('output directory must be absent or empty: ' + $outputFull)
    }
  } else {
    New-Item -ItemType Directory -Path $outputFull -Force | Out-Null
  }

  $analysisPath = $inputFull
  $archivedCopy = $null
  if ($liveInput) {
    $copyDir = Join-Path $outputFull 'source'
    New-Item -ItemType Directory -Path $copyDir -Force | Out-Null
    $copyLeaf = [System.IO.Path]::GetFileName($inputFull)
    $copyPath = Join-Path $copyDir $copyLeaf
    $sourceHash = Get-FileSha256 $inputFull
    Copy-Item -LiteralPath $inputFull -Destination $copyPath -ErrorAction Stop
    $copyHash = Get-FileSha256 $copyPath
    if ($copyHash -ne $sourceHash) {
      Fail $script:ExitVerification ('the live journal changed while it was copied (sha256 ' + $sourceHash + ' -> ' + $copyHash + '); rerun when the session is idle')
    }
    $analysisPath = $copyPath
    $archivedCopy = 'source/' + $copyLeaf
    Write-Log ('copied live journal to ' + $copyPath + ' (sha256 ' + $copyHash + ')')
  }

  $plan = Invoke-JournalCodec @(
    'plan',
    '--path', $analysisPath,
    '--encoding', $encoding,
    '--max-events', ([string]$SegmentEvents),
    '--max-bytes', ([string]$SegmentBytes)
  )
  if ($null -eq $plan.header) {
    Fail $script:ExitVerification 'the journal has no session header'
  }
  if ([long]$plan.header.version -ne 4) {
    Fail $script:ExitVerification ('unsupported session format version ' + $plan.header.version + '; this tool archives v4 journals only')
  }
  $tornTail = $null
  if ($null -ne $plan.tornStart) {
    $tornBytes = [long]$plan.bytes - [long]$plan.tornStart
    if (-not $AllowTornTail) {
      Fail $script:ExitVerification ('source journal ends with a torn final frame at byte ' + $plan.tornStart + ' (' + $tornBytes + ' trailing bytes); the running app repairs a torn tail on its next write — rerun after that repair, or pass -AllowTornTail to archive only the complete prefix')
    }
    $tornTail = [ordered]@{ offset = [long]$plan.tornStart; bytes = $tornBytes }
    Write-Log ('WARNING: archiving the complete prefix only; ' + $tornBytes + ' torn trailing bytes at offset ' + $plan.tornStart + ' are not archived')
  }

  $segmentsDir = Join-Path $outputFull 'segments'
  New-Item -ItemType Directory -Path $segmentsDir -Force | Out-Null
  if ($encoding -eq 'zstd') { $extension = '.jsonl.zstd' } else { $extension = '.jsonl' }
  $seqWidth = 6
  if ($null -ne $plan.lastSeq) {
    $seqWidth = [System.Math]::Max(6, ([string][long]$plan.lastSeq).Length)
  }
  $segmentEntries = New-Object System.Collections.Generic.List[object]
  $totalBytes = [long]0
  $totalEvents = [long]0
  $expectedOffset = [long]0
  $expectedSeq = [long]0
  foreach ($segment in @($plan.segments)) {
    $index = [int]$segment.index
    $firstSeq = $null
    $lastSeq = $null
    $firstEventTime = $null
    $lastEventTime = $null
    if ($null -ne $segment.firstSeq) { $firstSeq = [long]$segment.firstSeq }
    if ($null -ne $segment.lastSeq) { $lastSeq = [long]$segment.lastSeq }
    if ($null -ne $segment.firstEventTime) { $firstEventTime = [long]$segment.firstEventTime }
    if ($null -ne $segment.lastEventTime) { $lastEventTime = [long]$segment.lastEventTime }
    if ([long]$segment.start -ne $expectedOffset) {
      Fail $script:ExitVerification ('segment ' + $index + ' is not contiguous with its predecessor (expected source offset ' + $expectedOffset + ', got ' + $segment.start + ')')
    }
    if ($null -ne $firstSeq) {
      if ($firstSeq -ne $expectedSeq) {
        Fail $script:ExitVerification ('segment ' + $index + ' starts at seq ' + $firstSeq + ' but the journal expects seq ' + $expectedSeq)
      }
      if (([long]$segment.eventCount) -ne ($lastSeq - $firstSeq + 1)) {
        Fail $script:ExitVerification ('segment ' + $index + ' has an inconsistent seq range ' + $firstSeq + '..' + $lastSeq + ' for ' + $segment.eventCount + ' events')
      }
      $expectedSeq = $lastSeq + 1
    }
    if ($index -eq 1) {
      if ($segment.kind -ne 'header' -and $segment.kind -ne 'header+events') {
        Fail $script:ExitVerification 'segment 1 must carry the journal header'
      }
    } elseif ($segment.kind -ne 'events') {
      Fail $script:ExitVerification ('segment ' + $index + ' must carry events only, not a header')
    }
    if ($segment.kind -eq 'header' -and @($plan.segments).Count -ne 1) {
      Fail $script:ExitVerification 'a header-only segment must be the only segment'
    }
    if ($segment.kind -eq 'header' -and $null -ne $firstSeq) {
      Fail $script:ExitVerification 'a header-only segment cannot contain events'
    }

    if ($segment.kind -eq 'header') {
      $leaf = ('{0:D4}-header{1}' -f $index, $extension)
    } else {
      $leaf = ('{0:D4}-{1}-{2}{3}' -f $index, $firstSeq.ToString('D' + $seqWidth), $lastSeq.ToString('D' + $seqWidth), $extension)
    }
    $leafPath = Join-Path $segmentsDir $leaf
    Copy-FileRange $analysisPath $leafPath ([long]$segment.start) ([long]$segment.bytes)
    $writtenBytes = (Get-Item -LiteralPath $leafPath).Length
    if ($writtenBytes -ne [long]$segment.bytes) {
      Fail $script:ExitVerification ('segment ' + $index + ' byte count mismatch after copy: expected ' + $segment.bytes + ', wrote ' + $writtenBytes)
    }
    $entry = [ordered]@{
      index = $index
      file = ('segments/' + $leaf)
      kind = [string]$segment.kind
      sourceOffset = [long]$segment.start
      bytes = [long]$segment.bytes
      sha256 = Get-FileSha256 $leafPath
      eventCount = [long]$segment.eventCount
      firstSeq = $firstSeq
      lastSeq = $lastSeq
      firstEventTime = $firstEventTime
      lastEventTime = $lastEventTime
    }
    if ($encoding -eq 'zstd') {
      $entry['frameCount'] = [long]$segment.parts
    } else {
      $entry['lineCount'] = [long]$segment.parts
    }
    $segmentEntries.Add($entry)
    $totalBytes += [long]$segment.bytes
    $totalEvents += [long]$segment.eventCount
    $expectedOffset += [long]$segment.bytes
  }
  if ($totalBytes -ne [long]$plan.completeBytes) {
    Fail $script:ExitVerification ('segmented byte total ' + $totalBytes + ' does not equal the complete source prefix ' + $plan.completeBytes)
  }
  if ($totalEvents -ne [long]$plan.eventCount) {
    Fail $script:ExitVerification ('segmented event total ' + $totalEvents + ' does not equal the source event count ' + $plan.eventCount)
  }
  if ($null -eq $tornTail -and [long]$plan.completeBytes -ne [long]$plan.bytes) {
    Fail $script:ExitVerification 'segmentation claim is inconsistent: a complete journal has a shorter complete prefix'
  }

  $stitchMode = 'byte-identical'
  if ($null -ne $tornTail) { $stitchMode = 'byte-identical-prefix' }
  $sourceRecord = [ordered]@{
    path = $inputFull
    encoding = $encoding
    bytes = [long]$plan.bytes
    sha256 = [string]$plan.sha256
    completeBytes = [long]$plan.completeBytes
    completeSha256 = [string]$plan.completeSha256
    headerLineSha256 = [string]$plan.headerLineSha256
    archivedCopy = $archivedCopy
    tornTail = $tornTail
    session = Get-ManifestSession $plan.header
  }
  $manifest = [ordered]@{
    format = $script:FormatName
    formatVersion = $script:FormatVersion
    createdAt = ([DateTime]::UtcNow.ToString('o'))
    tool = [ordered]@{ name = 'segment-journal.ps1'; version = 1 }
    source = $sourceRecord
    stitch = [ordered]@{
      mode = $stitchMode
      bytes = [long]$plan.completeBytes
      sha256 = [string]$plan.completeSha256
      eventCount = [long]$plan.eventCount
      firstSeq = $(if ($null -eq $plan.firstSeq) { $null } else { [long]$plan.firstSeq })
      lastSeq = $(if ($null -eq $plan.lastSeq) { $null } else { [long]$plan.lastSeq })
      eventSequenceSha256 = [string]$plan.eventSequenceSha256
    }
    segments = $segmentEntries.ToArray()
  }
  $manifestHash = Write-ArchiveManifest $outputFull $manifest

  $segmentCount = $segmentEntries.Count
  Write-Log ('archived ' + $totalEvents + ' events (' + (Format-SeqRange $plan.firstSeq $plan.lastSeq) + ') from ' + [long]$plan.bytes + ' source bytes into ' + $segmentCount + ' segment(s) -> ' + $outputFull)
  Write-Log ('stitch mode ' + $stitchMode + ', stitch sha256 ' + $plan.completeSha256)
  Write-Log ('manifest sha256 ' + $manifestHash)
  Write-Log ('next: -JournalDir ''' + $outputFull + ''' to verify, or add -OutputPath <file> to stitch')
}

function Invoke-JournalMode {
  $journalFull = Get-NormalizedPath $JournalDir 'JournalDir'
  if (-not (Test-Path -LiteralPath $journalFull -PathType Container)) {
    Fail $script:ExitUsage ('archive directory does not exist: ' + $journalFull)
  }
  $manifest = Read-ArchiveManifest $journalFull
  if ([string]$manifest.format -ne $script:FormatName) {
    Fail $script:ExitVerification ('not a ' + $script:FormatName + ' archive (format: ' + $manifest.format + ')')
  }
  if ([long]$manifest.formatVersion -ne $script:FormatVersion) {
    Fail $script:ExitVerification ('unsupported archive format version ' + $manifest.formatVersion)
  }
  $encoding = [string]$manifest.source.encoding
  if ($encoding -ne 'zstd' -and $encoding -ne 'none') {
    Fail $script:ExitVerification ('archive records an unknown source encoding: ' + $encoding)
  }
  $segments = @($manifest.segments)
  if ($segments.Count -eq 0) {
    Fail $script:ExitVerification 'archive manifest lists no segments'
  }

  $segmentPaths = New-Object System.Collections.Generic.List[string]
  $expectedOffset = [long]0
  $expectedSeq = [long]0
  $totalEvents = [long]0
  for ($position = 0; $position -lt $segments.Count; $position++) {
    $segment = $segments[$position]
    $index = [int]$segment.index
    if ($index -ne ($position + 1)) {
      Fail $script:ExitVerification ('manifest segment order is broken at row ' + $position + ' (index ' + $index + ')')
    }
    $relative = [string]$segment.file
    if ([System.IO.Path]::IsPathRooted($relative) -or $relative -match '(^|[\\/])\.\.([\\/]|$)') {
      Fail $script:ExitVerification ('manifest segment path is not a safe relative path: ' + $relative)
    }
    $separator = [string][System.IO.Path]::DirectorySeparatorChar
    $fullPath = [System.IO.Path]::GetFullPath((Join-Path $journalFull $relative.Replace('/', $separator)))
    if (-not (Test-IsWithin $fullPath $journalFull)) {
      Fail $script:ExitVerification ('manifest segment path escapes the archive: ' + $relative)
    }
    if (-not (Test-Path -LiteralPath $fullPath -PathType Leaf)) {
      Fail $script:ExitVerification ('missing segment file: ' + $relative)
    }
    $actualBytes = (Get-Item -LiteralPath $fullPath).Length
    if ($actualBytes -ne [long]$segment.bytes) {
      Fail $script:ExitVerification ('segment ' + $relative + ' size mismatch: manifest says ' + $segment.bytes + ', file has ' + $actualBytes)
    }
    $actualHash = Get-FileSha256 $fullPath
    if ($actualHash -ne ([string]$segment.sha256).ToLowerInvariant()) {
      Fail $script:ExitVerification ('segment ' + $relative + ' sha256 mismatch: manifest says ' + $segment.sha256 + ', file has ' + $actualHash)
    }
    if ([long]$segment.sourceOffset -ne $expectedOffset) {
      Fail $script:ExitVerification ('segment ' + $relative + ' is not contiguous: expected source offset ' + $expectedOffset + ', manifest says ' + $segment.sourceOffset)
    }
    $expectedOffset += [long]$segment.bytes

    $firstSeq = $null
    $lastSeq = $null
    $firstEventTime = $null
    $lastEventTime = $null
    if ($null -ne $segment.firstSeq) { $firstSeq = [long]$segment.firstSeq }
    if ($null -ne $segment.lastSeq) { $lastSeq = [long]$segment.lastSeq }
    if ($null -ne $segment.firstEventTime) { $firstEventTime = [long]$segment.firstEventTime }
    if ($null -ne $segment.lastEventTime) { $lastEventTime = [long]$segment.lastEventTime }
    if ($null -ne $firstSeq) {
      if ($firstSeq -ne $expectedSeq) {
        Fail $script:ExitVerification ('segment ' + $relative + ' starts at seq ' + $firstSeq + ' but the journal expects seq ' + $expectedSeq)
      }
      if (([long]$segment.eventCount) -ne ($lastSeq - $firstSeq + 1)) {
        Fail $script:ExitVerification ('segment ' + $relative + ' has an inconsistent seq range ' + $firstSeq + '..' + $lastSeq + ' for ' + $segment.eventCount + ' events')
      }
      $expectedSeq = $lastSeq + 1
    } else {
      if ([long]$segment.eventCount -ne 0) {
        Fail $script:ExitVerification ('segment ' + $relative + ' claims events without a seq range')
      }
      if ($position -ne 0) {
        Fail $script:ExitVerification ('segment ' + $relative + ' has no events but is not the header segment')
      }
    }
    $totalEvents += [long]$segment.eventCount

    $codecArguments = New-Object System.Collections.Generic.List[string]
    $codecArguments.Add('inspect')
    $codecArguments.Add('--path')
    $codecArguments.Add($fullPath)
    $codecArguments.Add('--encoding')
    $codecArguments.Add($encoding)
    if ($position -gt 0) {
      $codecArguments.Add('--headerless')
      $codecArguments.Add('--first-seq')
      $codecArguments.Add(([string]$firstSeq))
    }
    $decoded = Invoke-JournalCodec $codecArguments.ToArray()
    if ($null -ne $decoded.tornStart) {
      Fail $script:ExitVerification ('segment ' + $relative + ' ends with a torn frame at byte ' + $decoded.tornStart + '; segments must end on complete frames')
    }
    if ([long]$decoded.eventCount -ne [long]$segment.eventCount) {
      Fail $script:ExitVerification ('segment ' + $relative + ' decodes to ' + $decoded.eventCount + ' events, manifest says ' + $segment.eventCount)
    }
    if ($null -eq $decoded.firstSeq) {
      if ($null -ne $firstSeq) {
        Fail $script:ExitVerification ('segment ' + $relative + ' decodes to no events but the manifest records seq ' + $firstSeq)
      }
    } else {
      if ($null -eq $firstSeq -or [long]$decoded.firstSeq -ne $firstSeq -or [long]$decoded.lastSeq -ne $lastSeq) {
        Fail $script:ExitVerification ('segment ' + $relative + ' decodes to seq ' + $decoded.firstSeq + '..' + $decoded.lastSeq + ', manifest says ' + $firstSeq + '..' + $lastSeq)
      }
      if ($null -ne $firstEventTime -and [long]$decoded.firstEventTime -ne $firstEventTime) {
        Fail $script:ExitVerification ('segment ' + $relative + ' first event time mismatch')
      }
      if ($null -ne $lastEventTime -and [long]$decoded.lastEventTime -ne $lastEventTime) {
        Fail $script:ExitVerification ('segment ' + $relative + ' last event time mismatch')
      }
    }
    if ($position -eq 0) {
      if ($null -eq $decoded.header) {
        Fail $script:ExitVerification 'segment 1 does not decode to a session header'
      }
      if ([string]$decoded.headerLineSha256 -ne [string]$manifest.source.headerLineSha256) {
        Fail $script:ExitVerification 'segment 1 header line sha256 does not match the archive manifest'
      }
    } elseif ($null -ne $decoded.header) {
      Fail $script:ExitVerification ('segment ' + $relative + ' must not start with a header')
    }
    $segmentPaths.Add($fullPath)
  }

  $stitch = $manifest.stitch
  if ($expectedOffset -ne [long]$stitch.bytes) {
    Fail $script:ExitVerification ('stitched byte total ' + $expectedOffset + ' does not match the manifest stitch size ' + $stitch.bytes)
  }
  if ($totalEvents -ne [long]$stitch.eventCount) {
    Fail $script:ExitVerification ('segmented event total ' + $totalEvents + ' does not match the manifest stitch event count ' + $stitch.eventCount)
  }
  $stitchMode = [string]$stitch.mode
  if ($stitchMode -ne 'byte-identical' -and $stitchMode -ne 'byte-identical-prefix') {
    Fail $script:ExitVerification ('archives with unknown stitch mode "' + $stitchMode + '" cannot be verified')
  }
  if ($stitchMode -eq 'byte-identical' -and $null -ne $manifest.source.tornTail) {
    Fail $script:ExitVerification 'archive claims byte-identical stitching but records a torn tail'
  }
  if ($stitchMode -eq 'byte-identical' -and ([string]$stitch.sha256) -ne ([string]$manifest.source.sha256)) {
    Fail $script:ExitVerification 'archive claims byte-identical stitching but its stitch and source sha256 differ'
  }

  $stitchedBytes = [long]0
  $stitchedHash = $null
  $tempPath = Join-Path ([System.IO.Path]::GetTempPath()) ('journal-segments-stitch-' + [guid]::NewGuid().ToString('N') + '.tmp')
  try {
    $output = [System.IO.File]::Open($tempPath, [System.IO.FileMode]::Create, [System.IO.FileAccess]::Write, [System.IO.FileShare]::None)
    try {
      $buffer = New-Object byte[] 1048576
      foreach ($segmentPath in $segmentPaths) {
        $input = [System.IO.File]::Open($segmentPath, [System.IO.FileMode]::Open, [System.IO.FileAccess]::Read, [System.IO.FileShare]::ReadWrite)
        try {
          while (($read = $input.Read($buffer, 0, $buffer.Length)) -gt 0) {
            $output.Write($buffer, 0, $read)
            $stitchedBytes += $read
          }
        } finally {
          $input.Dispose()
        }
      }
    } finally {
      $output.Dispose()
    }
    if ($stitchedBytes -ne [long]$stitch.bytes) {
      Fail $script:ExitVerification ('stitched file size ' + $stitchedBytes + ' does not match the manifest stitch size ' + $stitch.bytes)
    }
    $stitchedHash = Get-FileSha256 $tempPath
    if ($stitchedHash -ne ([string]$stitch.sha256).ToLowerInvariant()) {
      Fail $script:ExitVerification ('stitched sha256 ' + $stitchedHash + ' does not match the manifest stitch sha256 ' + $stitch.sha256)
    }
    $analysis = Invoke-JournalCodec @('inspect', '--path', $tempPath, '--encoding', $encoding)
    if ($null -ne $analysis.tornStart) {
      Fail $script:ExitVerification 'stitched journal ends with a torn frame'
    }
    if ([long]$analysis.eventCount -ne [long]$stitch.eventCount) {
      Fail $script:ExitVerification ('stitched journal decodes to ' + $analysis.eventCount + ' events, manifest records ' + $stitch.eventCount)
    }
    if ([string]$analysis.eventSequenceSha256 -ne [string]$stitch.eventSequenceSha256) {
      Fail $script:ExitVerification 'stitched journal event sequence digest differs from the manifest (logical sequence is not reproduced)'
    }
    if ($null -eq $analysis.firstSeq) {
      if ($null -ne $stitch.firstSeq) { Fail $script:ExitVerification 'stitched journal has no events but the manifest records a seq range' }
    } elseif ($null -eq $stitch.firstSeq -or [long]$analysis.firstSeq -ne [long]$stitch.firstSeq -or [long]$analysis.lastSeq -ne [long]$stitch.lastSeq) {
      Fail $script:ExitVerification ('stitched journal decodes to seq ' + $analysis.firstSeq + '..' + $analysis.lastSeq + ', manifest records ' + $stitch.firstSeq + '..' + $stitch.lastSeq)
    }
    if ([string]$analysis.headerLineSha256 -ne [string]$manifest.source.headerLineSha256) {
      Fail $script:ExitVerification 'stitched journal header line sha256 does not match the manifest'
    }
    if ($stitchMode -eq 'byte-identical' -and $stitchedHash -ne ([string]$manifest.source.sha256).ToLowerInvariant()) {
      Fail $script:ExitVerification ('stitched sha256 ' + $stitchedHash + ' differs from the recorded source sha256 ' + $manifest.source.sha256)
    }

    if (-not [string]::IsNullOrWhiteSpace($OutputPath)) {
      $outputFull = Get-NormalizedPath $OutputPath 'Output path'
      if (Test-LiveJournalPath $outputFull) {
        Fail $script:ExitRefusal ('refusing to write a stitched journal under a live .dsh\sessions path: ' + $outputFull)
      }
      if (Test-Path -LiteralPath $outputFull) {
        Fail $script:ExitUsage ('stitch output already exists: ' + $outputFull)
      }
      $parent = [System.IO.Path]::GetDirectoryName($outputFull)
      if (-not [string]::IsNullOrEmpty($parent) -and -not (Test-Path -LiteralPath $parent -PathType Container)) {
        New-Item -ItemType Directory -Path $parent -Force | Out-Null
      }
      Copy-Item -LiteralPath $tempPath -Destination $outputFull -ErrorAction Stop
      Write-Log ('stitched ' + $stitchedBytes + ' bytes to ' + $outputFull + ' (' + $(if ($stitchMode -eq 'byte-identical') { 'byte-identical to the source journal' } else { 'byte-identical to the complete source prefix' }) + ')')
    }
  } finally {
    if (Test-Path -LiteralPath $tempPath) {
      Remove-Item -LiteralPath $tempPath -Force -ErrorAction SilentlyContinue
    }
  }

  Write-Log ('VERIFIED ' + $segments.Count + ' segments, ' + $totalEvents + ' events (' + (Format-SeqRange $stitch.firstSeq $stitch.lastSeq) + '), ' + $stitchMode + ' stitch sha256 ' + $stitchedHash)
}

# --- main ---
$exitCode = 0
try {
  $nodeCommand = Get-Command node -ErrorAction SilentlyContinue
  if ($null -eq $nodeCommand) {
    Fail $script:ExitUsage 'node was not found on PATH; segment-journal.ps1 requires Node with node:zlib Zstandard support for frame decoding'
  }
  $script:NodePath = $nodeCommand.Source
  if (-not (Test-Path -LiteralPath $script:CodecPath -PathType Leaf)) {
    Fail $script:ExitRuntime ('journal codec helper is missing: ' + $script:CodecPath)
  }
  if ($PSCmdlet.ParameterSetName -eq 'Segment') {
    Invoke-SegmentMode
  } else {
    Invoke-JournalMode
  }
} catch {
  $exitCode = Get-LinhomeExitCode $_
  [Console]::Error.WriteLine('journal-segments: ' + $_.Exception.Message)
}
exit $exitCode
