#!/usr/bin/env node
/**
 * Offline physical codec for tools/journal/segment-journal.ps1.
 *
 * The v4 JSONL session journal is a concatenation of independent, checksummed
 * Zstandard frames (or plain JSONL lines when compression is `none`). This file
 * is the one place in the offline archiver that touches Zstandard:
 *
 *  - `scanZstdFrames` is a byte-for-byte port of the app's structural scanner
 *    (`packages/session/session-persistence-jsonl/src/zstd.ts:48-104`). It walks
 *    the container without decompressing, so frame boundaries are exactly the
 *    writer's publish units.
 *  - Each complete frame is decoded individually. Node's one-shot
 *    `zstdDecompressSync` stops after the FIRST frame of a concatenated stream
 *    (verified on Node 24.21.0), so a whole-file one-shot would silently drop
 *    every append after the header. The loop here decodes ALL frames, in file
 *    order, and fails on the first frame that does not decode or checksum.
 *  - The last incomplete frame (a torn append, `tornStart`) is reported, not
 *    decoded; the PowerShell archiver decides whether to refuse it.
 *
 * This helper is deliberately read-only over its input. It is a development
 * tool, not part of the running Harness: no package imports, no build step.
 *
 * Commands (JSON on stdout, exit 0; usage errors exit 2; data errors exit 3):
 *   plan    --path <journal> --encoding zstd|none --max-events <n> --max-bytes <n>
 *   inspect --path <journal> --encoding zstd|none [--headerless] [--first-seq <n>]
 *   encode  --input <plain.jsonl> --output <journal.zstd> --batch <n> [--first-batch <n>]
 *
 * Requires Node with `node:zlib` Zstandard support (>= 22.15 or >= 23.8; the
 * repository itself requires a Node release with zstd). Uses only node builtins.
 */

import { readFileSync, writeFileSync } from 'node:fs'
import { createHash } from 'node:crypto'
import zlib from 'node:zlib'

const EXIT_USAGE = 2
const EXIT_DATA = 3
const ZSTD_MAGIC = 0xfd2fb528
const CHECKSUM_OPTIONS = { params: { [zlib.constants.ZSTD_c_checksumFlag]: 1 } }

function fail(code, message) {
  process.stderr.write(`journal-codec: ${message}\n`)
  process.exit(code)
}

function assertZstdAvailable() {
  if (typeof zlib.zstdDecompressSync !== 'function' || typeof zlib.zstdCompressSync !== 'function') {
    fail(EXIT_DATA, `this Node (${process.version}) has no node:zlib Zstandard API; use Node >= 22.15 or >= 23.8`)
  }
}

/** Parse `--name value` options and `--switch` booleans into a plain object. */
function parseArguments(args, allowed, booleans) {
  const result = {}
  for (let index = 0; index < args.length; index += 1) {
    const token = args[index]
    if (!token.startsWith('--')) fail(EXIT_USAGE, `unexpected argument "${token}"`)
    const name = token.slice(2)
    if (booleans.has(name)) {
      result[name] = true
      continue
    }
    if (!allowed.has(name)) fail(EXIT_USAGE, `unknown option "--${name}"`)
    const value = args[index + 1]
    if (value === undefined || value.startsWith('--')) fail(EXIT_USAGE, `option "--${name}" requires a value`)
    result[name] = value
    index += 1
  }
  return result
}

function requirePositiveInteger(options, name) {
  if (options[name] === undefined) fail(EXIT_USAGE, `missing required option "--${name}"`)
  if (!/^\d+$/.test(options[name])) fail(EXIT_USAGE, `option "--${name}" must be a non-negative integer`)
  const value = Number(options[name])
  if (!Number.isSafeInteger(value) || value <= 0) fail(EXIT_USAGE, `option "--${name}" must be a positive safe integer`)
  return value
}

function requireString(options, name) {
  if (options[name] === undefined || options[name].length === 0) fail(EXIT_USAGE, `missing required option "--${name}"`)
  return options[name]
}

function requireEncoding(options) {
  const encoding = requireString(options, 'encoding')
  if (encoding !== 'zstd' && encoding !== 'none') fail(EXIT_USAGE, 'option "--encoding" must be "zstd" or "none"')
  return encoding
}

function readBytes(path) {
  try {
    return readFileSync(path)
  } catch (error) {
    fail(EXIT_DATA, `cannot read "${path}": ${error.message}`)
  }
}

function sha256Hex(buffer) {
  return createHash('sha256').update(buffer).digest('hex')
}

/**
 * Locate complete frames without decompressing their blocks. Ported from the
 * app's scanner so the archiver accepts exactly the containers the reader
 * accepts: invalid complete structure rejects, EOF inside the final frame
 * returns its start for the caller's torn-tail policy.
 */
function scanZstdFrames(buffer) {
  const frames = []
  let offset = 0
  while (offset < buffer.length) {
    const start = offset
    if (buffer.length - offset < 4) return { frames, tornStart: start }
    if (buffer.readUInt32LE(offset) !== ZSTD_MAGIC) {
      throw new Error(`corrupt Zstandard journal: invalid frame magic at byte ${offset}`)
    }
    offset += 4
    if (offset === buffer.length) return { frames, tornStart: start }
    const descriptor = buffer.readUInt8(offset)
    offset += 1
    if ((descriptor & 0x18) !== 0) {
      throw new Error(`corrupt Zstandard journal: reserved frame-header bit at byte ${offset - 1}`)
    }
    const contentSizeFlag = descriptor >>> 6
    const singleSegment = (descriptor & 0x20) !== 0
    const checksum = (descriptor & 0x04) !== 0
    const dictionaryFlag = descriptor & 0x03
    const dictionaryBytes = dictionaryFlag === 3 ? 4 : dictionaryFlag
    const contentSizeBytes = contentSizeFlag === 0 ? (singleSegment ? 1 : 0) : 1 << contentSizeFlag
    const remainingHeaderBytes = (singleSegment ? 0 : 1) + dictionaryBytes + contentSizeBytes
    if (buffer.length - offset < remainingHeaderBytes) return { frames, tornStart: start }
    offset += remainingHeaderBytes
    for (;;) {
      if (buffer.length - offset < 3) return { frames, tornStart: start }
      const blockHeader = buffer.readUIntLE(offset, 3)
      offset += 3
      const lastBlock = (blockHeader & 1) !== 0
      const blockType = (blockHeader >>> 1) & 0x03
      const blockSize = blockHeader >>> 3
      if (blockType === 0x03) {
        throw new Error(`corrupt Zstandard journal: reserved block type at byte ${offset - 3}`)
      }
      const payloadBytes = blockType === 0x01 ? 1 : blockSize
      if (buffer.length - offset < payloadBytes) return { frames, tornStart: start }
      offset += payloadBytes
      if (lastBlock) break
    }
    if (checksum) {
      if (buffer.length - offset < 4) return { frames, tornStart: start }
      offset += 4
    }
    frames.push({ start, end: offset })
  }
  return { frames }
}

/** Decode one structurally complete frame, validating its checksum. */
function decodeFrame(source, frame) {
  try {
    return zlib.zstdDecompressSync(source.subarray(frame.start, frame.end))
  } catch (error) {
    throw new Error(`corrupt Zstandard journal: frame at byte ${frame.start} failed validation: ${error.message}`)
  }
}

/** Split newline-terminated record bytes into rows; `null` means a torn tail. */
function splitRecords(plaintext) {
  if (plaintext.length === 0) return { rows: [], terminated: true }
  if (plaintext[plaintext.length - 1] !== 0x0a) return { rows: null, terminated: false }
  const rows = []
  let start = 0
  for (let index = 0; index < plaintext.length; index += 1) {
    if (plaintext[index] === 0x0a) {
      rows.push(plaintext.subarray(start, index))
      start = index + 1
    }
  }
  return { rows, terminated: true }
}

function parseJsonRecord(rowBuffer, label) {
  try {
    return JSON.parse(rowBuffer.toString('utf8'))
  } catch {
    fail(EXIT_DATA, `corrupt journal: ${label} is not valid JSON`)
  }
}

function parseHeader(rowBuffer) {
  const value = parseJsonRecord(rowBuffer, 'header record')
  if (typeof value !== 'object' || value === null || Array.isArray(value)) {
    fail(EXIT_DATA, 'corrupt journal: header record is not a JSON object')
  }
  if (value.type !== 'session') fail(EXIT_DATA, 'corrupt journal: first record is not a session header')
  if (typeof value.version !== 'number' || !Number.isSafeInteger(value.version) || value.version < 0) {
    fail(EXIT_DATA, 'corrupt journal: header has no valid format version')
  }
  if (typeof value.id !== 'string' || value.id.length === 0) fail(EXIT_DATA, 'corrupt journal: header has no session id')
  if (typeof value.createdAt !== 'number' || !Number.isSafeInteger(value.createdAt) || value.createdAt < 0) {
    fail(EXIT_DATA, 'corrupt journal: header has no valid createdAt')
  }
  return {
    value: {
      type: 'session',
      version: value.version,
      id: value.id,
      createdAt: value.createdAt,
      isSeeded: typeof value.isSeeded === 'boolean' ? value.isSeeded : null,
      delegationDepth: Number.isSafeInteger(value.delegationDepth) ? value.delegationDepth : null,
      cwd: typeof value.cwd === 'string' ? value.cwd : null,
      parentSession: typeof value.parentSession === 'string' ? value.parentSession : null,
      origin: typeof value.origin === 'string' ? value.origin : null,
      agentPreset: typeof value.agentPreset === 'string' ? value.agentPreset : null,
    },
    headerLineSha256: sha256Hex(rowBuffer),
  }
}

/**
 * Parse one journal into chronological event rows plus the boundaries of its
 * atomic units: one complete Zstandard frame, or one plain JSONL line.
 */
function readJournal(buffer, encoding, options = {}) {
  const headerless = options.headerless === true
  const firstExpectedSeq = options.firstSeq ?? 0
  assertZstdAvailable()
  const state = {
    encoding,
    bytes: buffer.length,
    completeBytes: buffer.length,
    tornStart: null,
    header: null,
    headerLineSha256: null,
    units: [],
    eventCount: 0,
    firstSeq: null,
    lastSeq: null,
    firstEventTime: null,
    lastEventTime: null,
    eventSequenceSha256: null,
  }
  const eventHash = createHash('sha256')
  let expectedSeq = firstExpectedSeq
  let rowNumber = 0

  const acceptEvent = (rowBuffer) => {
    rowNumber += 1
    const value = parseJsonRecord(rowBuffer, `event row ${rowNumber}`)
    if (typeof value !== 'object' || value === null || Array.isArray(value)) {
      fail(EXIT_DATA, `corrupt journal: event row ${rowNumber} is not a JSON object`)
    }
    const { seq, type, time } = value
    if (!Number.isSafeInteger(seq) || seq < 0) fail(EXIT_DATA, `corrupt journal: event row ${rowNumber} has an invalid seq`)
    if (typeof type !== 'string' || type.length === 0) fail(EXIT_DATA, `corrupt journal: event row ${rowNumber} has no type`)
    if (typeof time !== 'number' || !Number.isFinite(time)) fail(EXIT_DATA, `corrupt journal: event row ${rowNumber} has no valid time`)
    if (seq !== expectedSeq) {
      fail(EXIT_DATA, `corrupt journal: event row ${rowNumber} has seq ${seq}, expected ${expectedSeq} (the seq = log.length contract)`)
    }
    expectedSeq += 1
    state.eventCount += 1
    if (state.firstSeq === null) {
      state.firstSeq = seq
      state.firstEventTime = time
    }
    state.lastSeq = seq
    state.lastEventTime = time
    eventHash.update(rowBuffer)
    eventHash.update(Buffer.from('\n'))
    return { seq, time }
  }

  if (encoding === 'zstd') {
    if (buffer.length < 4 || buffer.readUInt32LE(0) !== ZSTD_MAGIC) {
      fail(EXIT_DATA, 'not a Zstandard journal: the file does not start with a Zstandard frame')
    }
    const scan = scanZstdFrames(buffer)
    state.tornStart = scan.tornStart ?? null
    state.completeBytes = scan.tornStart ?? buffer.length
    if (scan.frames.length === 0) fail(EXIT_DATA, 'empty or header-less Zstandard journal')
    let startFrame = 0
    if (!headerless) {
      const headerFrame = scan.frames[0]
      const plaintext = decodeFrame(buffer, headerFrame)
      if (plaintext.length === 0 || plaintext.indexOf(0x0a) !== plaintext.length - 1) {
        fail(EXIT_DATA, 'corrupt Zstandard journal: first frame is not exactly one header line')
      }
      const parsed = parseHeader(plaintext.subarray(0, plaintext.length - 1))
      state.header = parsed.value
      state.headerLineSha256 = parsed.headerLineSha256
      if (options.collectUnits) {
        state.units.push({
          kind: 'header',
          start: headerFrame.start,
          end: headerFrame.end,
          eventCount: 0,
          firstSeq: null,
          lastSeq: null,
          firstEventTime: null,
          lastEventTime: null,
        })
      }
      startFrame = 1
    }
    for (let frameIndex = startFrame; frameIndex < scan.frames.length; frameIndex += 1) {
      const frame = scan.frames[frameIndex]
      const plaintext = decodeFrame(buffer, frame)
      const split = splitRecords(plaintext)
      if (!split.terminated) {
        fail(EXIT_DATA, `corrupt Zstandard journal: complete frame at byte ${frame.start} contains a torn JSONL record`)
      }
      let firstSeq = null
      let lastSeq = null
      let firstEventTime = null
      let lastEventTime = null
      for (const row of split.rows) {
        const accepted = acceptEvent(row)
        if (firstSeq === null) {
          firstSeq = accepted.seq
          firstEventTime = accepted.time
        }
        lastSeq = accepted.seq
        lastEventTime = accepted.time
      }
      if (options.collectUnits) {
        state.units.push({
          kind: 'frame',
          start: frame.start,
          end: frame.end,
          eventCount: split.rows.length,
          firstSeq,
          lastSeq,
          firstEventTime,
          lastEventTime,
        })
      }
    }
  } else {
    if (buffer.length >= 4 && buffer.readUInt32LE(0) === ZSTD_MAGIC) {
      fail(EXIT_DATA, 'the file is Zstandard-compressed but encoding "none" was requested')
    }
    let cursor = 0
    if (!headerless) {
      const headerEnd = buffer.indexOf(0x0a)
      if (headerEnd === -1) fail(EXIT_DATA, 'empty or header-less journal: no complete header line')
      const parsed = parseHeader(buffer.subarray(0, headerEnd))
      state.header = parsed.value
      state.headerLineSha256 = parsed.headerLineSha256
      if (options.collectUnits) {
        state.units.push({ kind: 'header', start: 0, end: headerEnd + 1, eventCount: 0, firstSeq: null, lastSeq: null, firstEventTime: null, lastEventTime: null })
      }
      cursor = headerEnd + 1
    }
    const lastNewline = buffer.lastIndexOf(0x0a)
    const terminatedEnd = lastNewline + 1
    if (terminatedEnd < buffer.length) {
      state.tornStart = terminatedEnd
      state.completeBytes = terminatedEnd
    }
    let lineStart = cursor
    while (lineStart < terminatedEnd) {
      let lineEnd = buffer.indexOf(0x0a, lineStart)
      if (lineEnd === -1) lineEnd = terminatedEnd
      const accepted = acceptEvent(buffer.subarray(lineStart, lineEnd))
      if (options.collectUnits) {
        state.units.push({
          kind: 'line',
          start: lineStart,
          end: lineEnd + 1,
          eventCount: 1,
          firstSeq: accepted.seq,
          lastSeq: accepted.seq,
          firstEventTime: accepted.time,
          lastEventTime: accepted.time,
        })
      }
      lineStart = lineEnd + 1
    }
  }

  state.eventSequenceSha256 = eventHash.digest('hex')
  return state
}

/**
 * Group atomic units into segments without ever splitting a unit (a frame or a
 * line). The thresholds are targets: the unit that first crosses a threshold is
 * kept whole, so one oversized append frame becomes one oversized segment.
 */
function planSegments(units, maxEvents, maxBytes) {
  const segments = []
  let cursor = 0
  while (cursor < units.length) {
    const first = units[cursor]
    const mayHaveHeader = first.kind === 'header'
    const segment = {
      hasHeader: mayHaveHeader,
      start: first.start,
      end: first.end,
      eventCount: first.eventCount,
      firstSeq: first.firstSeq,
      lastSeq: first.lastSeq,
      firstEventTime: first.firstEventTime,
      lastEventTime: first.lastEventTime,
      parts: 1,
    }
    cursor += 1
    while (cursor < units.length) {
      const next = units[cursor]
      const wouldExceed = segment.eventCount > 0
        && (segment.eventCount + next.eventCount > maxEvents || (segment.end - segment.start) + (next.end - next.start) > maxBytes)
      if (wouldExceed) break
      segment.end = next.end
      segment.eventCount += next.eventCount
      if (next.eventCount > 0) {
        segment.lastSeq = next.lastSeq
        segment.lastEventTime = next.lastEventTime
        if (segment.firstSeq === null) {
          segment.firstSeq = next.firstSeq
          segment.firstEventTime = next.firstEventTime
        }
      }
      segment.parts += 1
      cursor += 1
    }
    segments.push(segment)
  }
  for (let index = 0; index < segments.length; index += 1) {
    const segment = segments[index]
    segment.kind = segment.eventCount === 0 ? 'header' : segment.hasHeader ? 'header+events' : 'events'
    delete segment.hasHeader
    segment.index = index + 1
    segment.bytes = segment.end - segment.start
    // parts is the unit count: frames (zstd) or lines (none).
  }
  return segments
}

function commandPlan(options) {
  const path = requireString(options, 'path')
  const encoding = requireEncoding(options)
  const maxEvents = requirePositiveInteger(options, 'max-events')
  const maxBytes = requirePositiveInteger(options, 'max-bytes')
  const buffer = readBytes(path)
  const journal = readJournal(buffer, encoding, { collectUnits: true })
  const segments = planSegments(journal.units, maxEvents, maxBytes)
  process.stdout.write(JSON.stringify({
    encoding: journal.encoding,
    bytes: journal.bytes,
    sha256: sha256Hex(buffer),
    completeBytes: journal.completeBytes,
    completeSha256: sha256Hex(buffer.subarray(0, journal.completeBytes)),
    tornStart: journal.tornStart,
    header: journal.header,
    headerLineSha256: journal.headerLineSha256,
    eventCount: journal.eventCount,
    firstSeq: journal.firstSeq,
    lastSeq: journal.lastSeq,
    firstEventTime: journal.firstEventTime,
    lastEventTime: journal.lastEventTime,
    eventSequenceSha256: journal.eventSequenceSha256,
    segments,
  }))
}

function commandInspect(options) {
  const path = requireString(options, 'path')
  const encoding = requireEncoding(options)
  const headerless = options.headerless !== undefined
  let firstSeq = 0
  if (options['first-seq'] !== undefined) {
    if (!/^\d+$/.test(options['first-seq'])) fail(EXIT_USAGE, 'option "--first-seq" must be a non-negative integer')
    firstSeq = Number(options['first-seq'])
    if (!Number.isSafeInteger(firstSeq)) fail(EXIT_USAGE, 'option "--first-seq" is out of range')
  }
  const buffer = readBytes(path)
  const journal = readJournal(buffer, encoding, { headerless, firstSeq })
  process.stdout.write(JSON.stringify({
    encoding: journal.encoding,
    bytes: journal.bytes,
    sha256: sha256Hex(buffer),
    completeBytes: journal.completeBytes,
    completeSha256: sha256Hex(buffer.subarray(0, journal.completeBytes)),
    tornStart: journal.tornStart,
    header: journal.header,
    headerLineSha256: journal.headerLineSha256,
    eventCount: journal.eventCount,
    firstSeq: journal.firstSeq,
    lastSeq: journal.lastSeq,
    firstEventTime: journal.firstEventTime,
    lastEventTime: journal.lastEventTime,
    eventSequenceSha256: journal.eventSequenceSha256,
  }))
}

function commandEncode(options) {
  assertZstdAvailable()
  const input = requireString(options, 'input')
  const output = requireString(options, 'output')
  const batch = requirePositiveInteger(options, 'batch')
  const firstBatch = options['first-batch'] === undefined ? batch : requirePositiveInteger(options, 'first-batch')
  const text = readBytes(input).toString('utf8')
  const lines = text.split('\n')
  if (lines[lines.length - 1] !== '') fail(EXIT_DATA, 'fixture input must end with a newline')
  lines.pop()
  if (lines.length === 0) fail(EXIT_DATA, 'fixture input has no header line')
  for (const line of lines) {
    const parsed = parseJsonRecord(Buffer.from(line), 'fixture line')
    if (typeof parsed !== 'object' || parsed === null || Array.isArray(parsed)) {
      fail(EXIT_DATA, 'fixture line is not a JSON object')
    }
  }
  const frames = [zlib.zstdCompressSync(Buffer.from(lines[0] + '\n'), CHECKSUM_OPTIONS)]
  let index = 1
  let take = firstBatch
  while (index < lines.length) {
    const count = Math.min(take, lines.length - index)
    const body = lines.slice(index, index + count).map(line => line + '\n').join('')
    frames.push(zlib.zstdCompressSync(Buffer.from(body), CHECKSUM_OPTIONS))
    index += count
    take = batch
  }
  writeFileSync(output, Buffer.concat(frames))
  process.stdout.write(JSON.stringify({ frames: frames.length, events: lines.length - 1, bytes: Buffer.concat(frames).length }))
}

const COMMANDS = {
  plan: { run: commandPlan, options: new Set(['path', 'encoding', 'max-events', 'max-bytes']), booleans: new Set() },
  inspect: { run: commandInspect, options: new Set(['path', 'encoding', 'first-seq']), booleans: new Set(['headerless']) },
  encode: { run: commandEncode, options: new Set(['input', 'output', 'batch', 'first-batch']), booleans: new Set() },
}

function main(argv) {
  if (argv.length === 0) fail(EXIT_USAGE, 'missing command (plan, inspect, encode)')
  const [name, ...rest] = argv
  const command = COMMANDS[name]
  if (command === undefined) fail(EXIT_USAGE, `unknown command "${name}" (expected plan, inspect, encode)`)
  const parsed = parseArguments(rest, command.options, command.booleans)
  try {
    command.run(parsed)
  } catch (error) {
    if (error instanceof Error && error.message.startsWith('corrupt ')) fail(EXIT_DATA, error.message)
    fail(EXIT_DATA, error instanceof Error ? error.message : String(error))
  }
}

main(process.argv.slice(2))
