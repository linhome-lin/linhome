/**
 * M2 reader-acceptance harness: open a session root with the SHIPPED DSH
 * session-persistence reader over a COPY of a workshop home and prove the real
 * harness can load the journal.
 *
 * Commands:
 *   node dsh-reader.mjs reader-check --sessions <root> --id <sessionId>
 *   node dsh-reader.mjs write-probe  --sessions <root> --id <sessionId>
 *
 * `reader-check` uses the exact production read path: the JSONL persistence
 * service lists the root, `open(id, 'read')` decodes+validates every frame, and
 * the stored events are then passed through `checkSessionLog` — the same
 * function `session-data-persisted` calls on resume — so the artifact is
 * accepted both as a persistence log and as a Session data seed.
 *
 * `write-probe` additionally exercises the resume-side write path: it
 * write-opens the session (which acquires the kernel-backed cross-process
 * lease and re-validates the whole log) and appends one `turn/start`/`turn/end`
 * bracket. It REFUSES to run over a live home path; only pass a copy.
 *
 * Every result ends with a `RESULT_JSON=` line (machine-readable) and a
 * `RESULT=OK|FAILED` line. Exit 0 on acceptance, 3 on rejection, 2 on usage or
 * safety refusal.
 */

import { assertCopyPath, dshApp, openPersistence, parseArguments, report } from './dsh-shared.mjs'

async function openContext(persistenceRoot) {
  return openPersistence(persistenceRoot)
}

function eventTypeHistogram(events) {
  const types = {}
  for (const event of events) types[event.type] = (types[event.type] ?? 0) + 1
  return types
}

async function readerCheck(options) {
  const sessions = options.sessions
  const id = options.id
  if (sessions === undefined || id === undefined) throw new Error('reader-check requires --sessions and --id')
  const { ctx, checkSessionLog } = await openContext(sessions)
  try {
    const snapshots = await ctx.sessionPersistence.list()
    const matches = snapshots.filter((snapshot) => snapshot.header.id === id)
    if (matches.length !== 1) {
      throw new Error(`expected exactly one listed session "${id}", found ${matches.length}`)
    }
    const handle = await ctx.sessionPersistence.open(id, 'read')
    try {
      const read = await handle.read()
      if (read.events.length === 0) throw new Error('reader returned no events')
      // The resume-side Session data construction: header + events must form a
      // valid stored log. Failing here is exactly what a resuming DSH would hit.
      const checked = checkSessionLog(
        id,
        structuredClone(handle.header),
        [...read.events],
        handle.inheritedEventCount,
        read.eventState,
      )
      report({
        ok: true,
        command: 'reader-check',
        dshApp: dshApp(),
        sessions,
        id,
        listedSessions: snapshots.length,
        header: checked.header,
        inheritedEventCount: checked.inheritedEventCount,
        eventCount: read.events.length,
        firstSeq: read.events[0].seq,
        lastSeq: read.events[read.events.length - 1].seq,
        eventState: read.eventState,
        sessionModel: 'checkSessionLog accepted',
        types: eventTypeHistogram(read.events),
      })
    } finally {
      await handle.close()
    }
  } finally {
    await ctx.fiber.dispose()
  }
}

async function writeProbe(options) {
  const sessions = options.sessions
  const id = options.id
  if (sessions === undefined || id === undefined) throw new Error('write-probe requires --sessions and --id')
  assertCopyPath(sessions)
  const { ctx } = await openContext(sessions)
  try {
    const handle = await ctx.sessionPersistence.open(id, 'write')
    try {
      const before = await handle.read()
      const nextSeq = readNextSeq(before.events)
      const nextTurn = nextTurnNumber(before.events)
      const time = Date.now()
      await handle.append([
        { type: 'turn/start', seq: nextSeq, time, data: { turn: nextTurn } },
        { type: 'turn/end', seq: nextSeq + 1, time, data: { turn: nextTurn, reason: { kind: 'completed' } } },
      ])
      const after = await handle.read()
      if (after.events.length !== before.events.length + 2) {
        throw new Error(`append did not land: before=${before.events.length} after=${after.events.length}`)
      }
      report({
        ok: true,
        command: 'write-probe',
        dshApp: dshApp(),
        sessions,
        id,
        access: 'write',
        beforeEventCount: before.events.length,
        appendedSeqRange: [nextSeq, nextSeq + 1],
        afterEventCount: after.events.length,
        lastSeq: after.events[after.events.length - 1].seq,
      })
    } finally {
      await handle.close()
    }
  } finally {
    await ctx.fiber.dispose()
  }
}

function readNextSeq(events) {
  if (events.length === 0) return 0
  return events[events.length - 1].seq + 1
}

function nextTurnNumber(events) {
  let last = 0
  for (const event of events) {
    if (event.type === 'turn/start' && typeof event.data?.turn === 'number' && event.data.turn > last) last = event.data.turn
  }
  return last + 1
}

async function main(argv) {
  const command = argv[0]
  const parsed = parseArguments(argv.slice(1), { values: ['sessions', 'id'] })
  if (command === 'reader-check') return readerCheck(parsed)
  if (command === 'write-probe') return writeProbe(parsed)
  throw new Error(`unknown command "${command}" (expected reader-check|write-probe)`)
}

try {
  await main(process.argv.slice(2))
} catch (error) {
  const message = `${error?.name ?? 'Error'}: ${error?.message ?? String(error)}`
  process.stderr.write(`READER_REJECTED ${message}\n`)
  process.stdout.write(`RESULT_JSON=${JSON.stringify({ ok: false, error: message })}\n`)
  process.stdout.write('RESULT=FAILED\n')
  process.exitCode = 3
}
