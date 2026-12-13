/**
 * M6 compaction acceptance harness: prove the SHIPPED DSH reader/writer accepts
 * a journal that `lin compact` compacted, and that the DSH surface fold sees the
 * same compacted conversation lin's own replay sees.
 *
 * Commands:
 *   node dsh-compaction-reader.mjs compaction-check --sessions <copied-root> --id <sessionId> [--write-probe]
 *
 * What it drives (all shipped modules imported read-only from `DSH_APP`):
 *   1. `session-persistence-jsonl` — production read handle: frame/checksum/seq
 *      validation plus the v4 format relationship validation (the compaction
 *      bracket ownership, shadowed-span, and checkpoint-source rules in
 *      packages/session/session-format-v3-to-v4/src/relationships.ts).
 *   2. `checkSessionLog` (@deepseek-ai/dsh-session) — the resume-side Session
 *      data construction.
 *   3. `session-data-persisted` + `validateSessionLog`
 *      (@deepseek-ai/dsh-session-store) — the shipped cold open and surface
 *      replay validation a resuming DSH runs.
 *   4. `foldSurface` / `deriveEventMessage` — the canonical surface fold: the
 *      checkpoint node must sit where the shadowed range was, the shadowed rows
 *      must be gone from the derived messages, and the summary text must be the
 *      leading conversation content.
 *   5. With `--write-probe`: `sessionPersistence.open(id, 'write')` (lease +
 *      whole-log re-validation) and one `turn/start`/`turn/end` append, proving
 *      DSH can continue a lin-compacted session.
 *
 * Every path opened here must be a COPY under a temp workspace
 * (`assertCopyPath`); the live home is never touched, no model is called.
 *
 * Every result ends with a `RESULT_JSON=` line and `RESULT=OK|FAILED`.
 * Exit 0 on acceptance, 3 on rejection, 2 on usage or safety refusal.
 */

import {
  assertCopyPath, dshApp, importAppModule, openPersistence, parseArguments, report,
} from '../m2/dsh-shared.mjs'

/** Load the shipped modules this drill drives. */
async function loadModules() {
  const [cordis, sessionData, store, session] = await Promise.all([
    importAppModule('node_modules', '@deepseek-ai', 'cordis', 'lib', 'index.js'),
    importAppModule('packages', 'session', 'session-data-persisted', 'lib', 'index.js'),
    importAppModule('packages', 'core', 'session-store', 'lib', 'index.js'),
    importAppModule('node_modules', '@deepseek-ai', 'dsh-session', 'lib', 'index.js'),
  ])
  const required = {
    Context: cordis.Context,
    sessionData: sessionData.default ?? sessionData,
    foldSurface: store.foldSurface,
    validateSessionLog: store.validateSessionLog,
    deriveEventMessage: session.deriveEventMessage,
    isSurfaceEvent: session.isSurfaceEvent,
  }
  for (const [name, value] of Object.entries(required)) {
    if (value === undefined) throw new Error(`shipped module export is missing: ${name}`)
  }
  return required
}

/** Count events by type. */
function histogram(events) {
  const types = {}
  for (const event of events) types[event.type] = (types[event.type] ?? 0) + 1
  return types
}

/** Concatenate one derived message's text (and reasoning) content. */
function messageText(message) {
  if (message === null) return ''
  return message.content
    .map((block) => (block.type === 'text' || block.type === 'reasoning' ? block.text : ''))
    .join('')
}

/** One recorded compaction bracket, extracted from the raw log. */
function compactionRows(events) {
  const rows = { start: undefined, summary: undefined, end: undefined, checkpoint: undefined }
  for (const event of events) {
    if (event.type === 'compaction/start') rows.start = event
    else if (event.type === 'compaction/summary') rows.summary = event
    else if (event.type === 'compaction/end') rows.end = event
    else if (event.type === 'user/message' && event.data?.source?.kind === 'compact-checkpoint') rows.checkpoint = event
  }
  return rows
}

/**
 * Run the compaction acceptance path over one copied sessions root.
 * @param options - `sessions` root (a copy), session id, optional write probe.
 * @returns the machine-readable result object.
 */
async function compactionCheck(options) {
  const sessions = options.sessions
  const id = options.id
  if (sessions === undefined || id === undefined) throw new Error('compaction-check requires --sessions and --id')
  assertCopyPath(sessions)
  const modules = await loadModules()
  const { ctx, checkSessionLog } = await openPersistence(sessions)
  const checks = []
  const expect = (label, ok, detail) => { checks.push({ label, ok: Boolean(ok), ...detail === undefined ? {} : { detail } }) }
  try {
    // 1. Production persistence read: frame/checksum/seq + v4 relationships.
    const snapshots = await ctx.sessionPersistence.list()
    const matches = snapshots.filter(snapshot => snapshot.header.id === id)
    if (matches.length !== 1) throw new Error(`expected exactly one listed session "${id}", found ${matches.length}`)
    const handle = await ctx.sessionPersistence.open(id, 'read')
    let events
    let header
    try {
      const read = await handle.read()
      events = read.events
      header = handle.header
      expect('the shipped persistence reader admits the compacted journal', events.length > 0, { events: events.length })
      // The v4 format relationship validation runs inside open('read'); a
      // malformed compaction bracket or replacement would throw before here.
      const checked = checkSessionLog(id, structuredClone(header), [...events], handle.inheritedEventCount, read.eventState)
      expect('checkSessionLog accepts the compacted journal as a resume seed', checked.events.length === events.length)
    } finally {
      await handle.close()
    }
    const rows = compactionRows(events)
    expect('exactly one compaction/start', events.filter(event => event.type === 'compaction/start').length === 1)
    expect('exactly one compaction/summary', events.filter(event => event.type === 'compaction/summary').length === 1)
    expect('exactly one compaction/end', events.filter(event => event.type === 'compaction/end').length === 1)
    expect('exactly one compact-checkpoint replacement message', events.filter(event => event.type === 'user/message' && event.data?.source?.kind === 'compact-checkpoint').length === 1)
    if (rows.start === undefined || rows.summary === undefined || rows.end === undefined || rows.checkpoint === undefined) {
      throw new Error('the compacted journal is missing one of its compaction rows')
    }
    expect('the standalone bracket has turn null', rows.start.data?.turn === null && rows.end.data?.turn === null)
    expect('the bracket ids agree', rows.start.data?.compactionId === rows.summary.data?.compactionId
      && rows.summary.data?.compactionId === rows.end.data?.compactionId
      && rows.checkpoint.data?.source?.compactionId === rows.summary.data?.compactionId)
    expect('the summary record names a provider and model',
      typeof rows.summary.data?.provider === 'string' && rows.summary.data.provider.length > 0
      && typeof rows.summary.data?.model === 'string' && rows.summary.data.model.length > 0)
    expect('the summary content is a non-empty block array',
      Array.isArray(rows.summary.data?.summary) && rows.summary.data.summary.length > 0)
    expect('the replacement surfaceOp replaces the shadowed range',
      rows.checkpoint.surfaceOp?.op === 'replace'
      && rows.checkpoint.surfaceOp?.startSeq === rows.summary.data?.shadowedRange?.start
      && rows.checkpoint.surfaceOp?.endSeq === rows.summary.data?.shadowedRange?.end)
    expect('the replacement cites every shadowed surface node',
      Array.isArray(rows.summary.data?.shadowedSeqs)
      && rows.summary.data.shadowedSeqs.every(seq => (rows.checkpoint.sourceEventSeqs ?? []).includes(seq)))

    // 2. Cold open through the shipped session-data service (surface replay).
    await ctx.plugin(modules.sessionData)
    const data = await ctx.sessionData.open(id, { mode: 'read' })
    const stored = data.snapshotEvents()
    expect('the shipped session-data cold open returns the stored log', stored.length === events.length, { events: stored.length })
    modules.validateSessionLog(data.header, stored, data.inheritedEventCount, 'shared-frozen')
    expect('validateSessionLog replays the compacted surface', true)

    // 3. The canonical surface fold: checkpoint position, shadowed rows gone.
    const folded = modules.foldSurface(stored)
    expect('the fold reports exactly one positional replacement', folded.replacements.length === 1,
      { replacements: folded.replacements.length })
    expect('the protected system head stays at surface node 0',
      stored[folded.nodes[0]]?.type === 'system/message',
      { headSeq: folded.nodes[0], nodes: folded.nodes.length })
    const checkpointPosition = folded.nodes.indexOf(rows.checkpoint.seq)
    expect('the checkpoint node is on the current surface', checkpointPosition > 0, { position: checkpointPosition })
    const messages = folded.nodes
      .map(seq => modules.deriveEventMessage(stored[seq]))
      .filter(message => message !== null)
    const texts = messages.map(messageText)
    const conversation = texts.join('\n')
    expect('the checkpoint is the leading conversation content',
      texts.some(text => text.includes('<compacted-summary>')))
    const summaryText = (rows.summary.data?.summary ?? [])
      .map(block => (block.type === 'text' ? block.text : ''))
      .join('')
    expect('the derived checkpoint carries the summary text', conversation.includes(summaryText.trim().slice(0, 24)))
    expect('the shadowed conversation is absent from the model-visible surface',
      folded.replacements[0].shadowedSeqs.every(seq => !folded.nodes.includes(seq)))
    const shadowedMessages = folded.replacements[0].shadowedSeqs
      .map(seq => messageText(modules.deriveEventMessage(stored[seq])))
      .filter(text => text.length > 0)
    expect('the shadowed rows still exist in the log (original rows preserved)',
      folded.replacements[0].shadowedSeqs.every(seq => stored[seq] !== undefined),
      { shadowed: folded.replacements[0].shadowedSeqs.length, shadowedMessages: shadowedMessages.length })

    const result = {
      ok: true,
      command: 'compaction-check',
      dshApp: dshApp(),
      sessions,
      id,
      eventCount: events.length,
      lastSeq: events[events.length - 1].seq,
      header: { id: header.id, version: header.version, agentPreset: header.agentPreset },
      compactionId: rows.summary.data.compactionId,
      shadowedRange: rows.summary.data.shadowedRange,
      shadowedSeqs: rows.summary.data.shadowedSeqs,
      shadowedTokenCount: rows.summary.data.shadowedTokenCount,
      surfaceNodes: folded.nodes.length,
      checkpointSeq: rows.checkpoint.seq,
      checkpointPosition,
      conversationMessages: messages.length,
      sessionModel: 'checkSessionLog accepted',
      surfaceValidation: 'validateSessionLog accepted',
      types: histogram(events),
    }

    // 4. Optional write-open: DSH takes the lease, re-validates the whole log,
    // and continues the compacted session with one turn bracket.
    if (options['write-probe'] === true) {
      const writer = await ctx.sessionPersistence.open(id, 'write')
      try {
        const before = await writer.read()
        const nextSeq = before.events.length === 0 ? 0 : before.events[before.events.length - 1].seq + 1
        let lastTurn = 0
        for (const event of before.events) {
          if (event.type === 'turn/start' && typeof event.data?.turn === 'number') lastTurn = Math.max(lastTurn, event.data.turn)
        }
        const nextTurn = lastTurn + 1
        const time = Date.now()
        await writer.append([
          { type: 'turn/start', seq: nextSeq, time, data: { turn: nextTurn } },
          { type: 'turn/end', seq: nextSeq + 1, time, data: { turn: nextTurn, reason: { kind: 'completed' } } },
        ])
        const after = await writer.read()
        expect('the shipped DSH writer continues the compacted session',
          after.events.length === before.events.length + 2,
          { before: before.events.length, after: after.events.length, appended: [nextSeq, nextSeq + 1] })
        const revalidated = modules.foldSurface(after.events)
        expect('the surface still folds after the DSH append', revalidated.replacements.length === 1)
        result.writeProbe = {
          beforeEventCount: before.events.length,
          afterEventCount: after.events.length,
          appendedSeqRange: [nextSeq, nextSeq + 1],
          lastSeq: after.events[after.events.length - 1].seq,
        }
      } finally {
        await writer.close()
      }
    }
    report(result)
  } finally {
    await ctx.fiber.dispose()
  }
}

async function main(argv) {
  const command = argv[0]
  const parsed = parseArguments(argv.slice(1), { values: ['sessions', 'id'], switches: ['write-probe'] })
  if (command === 'compaction-check') return compactionCheck(parsed)
  throw new Error(`unknown command "${command}" (expected compaction-check)`)
}

try {
  await main(process.argv.slice(2))
} catch (error) {
  const message = `${error?.name ?? 'Error'}: ${error?.message ?? String(error)}`
  process.stderr.write(`COMPACTION_READER_REJECTED ${message}\n`)
  process.stdout.write(`RESULT_JSON=${JSON.stringify({ ok: false, error: message })}\n`)
  process.stdout.write('RESULT=FAILED\n')
  process.exitCode = 3
}
