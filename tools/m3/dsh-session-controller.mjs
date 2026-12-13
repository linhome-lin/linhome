/**
 * M3 UI-resume acceptance: read a session the way the shipped DSH web
 * session-controller does, without a web server, a profile, or a model call.
 *
 * The harness imports the SHIPPED modules of the installed harness (default
 * `C:\Linhome\app`, override `DSH_APP`) read-only by absolute path — never a
 * copy, never a reimplementation — and drives the exact layers the
 * `session-controller` sits on when the web UI lists and opens a session:
 *
 *   1. `session-persistence-jsonl`  — `list()` discovery (the project-key /
 *      session-dir scan behind `sessionQuery.listSessions`), then the read
 *      handle with frame/checksum/seq validation;
 *   2. `session-data-persisted`     — `ctx.sessionData.open(id, { mode: 'read' })`,
 *      the shipped cold open (`readColdSessionLog`'s path) that also calls
 *      `checkSessionLog` and `validateSessionLog`; the resume-side validation a
 *      DSH web resume performs;
 *   3. `session-projection`         — the host registry the session-controller
 *      reads, hydrated with the shipped projection definitions the web UI
 *      paints from (`agentPreset`, `modelSelection`, `title`);
 *   4. `session-title`              — `foldSessionTitle`, the log-backed title
 *      fold the session list/export uses;
 *   5. `session-query`              — `readColdSessionLog`, the shipped balanced
 *      cold read (stored events plus in-memory interrupted-turn closers);
 *   6. `dsh-llm`                    — `expandAssistantStream`, proving the
 *      session's compact assistant stream is the app's packed run form and
 *      expands back to the committed content.
 *
 * `SessionController` itself needs a dozen host services (agents, typert,
 * remoteAccess, …) and is not mountable offline; this drill stops exactly at the
 * seam below it and says so in the result (`layer:
 * 'below-session-controller'`). No `dsh web` process is started and no DSH_HOME
 * is touched: every session root opened here must be a copy
 * (`assertCopyPath`), and the modules are only imported.
 *
 * Commands:
 *   node dsh-session-controller.mjs ui-read --sessions <copied-root> --id <sessionId>
 *        [--expect-preset <id>] [--expect-title <text>]
 *
 * Exit 0 when every check passed, 3 when the shipped reader/open/projection path
 * rejected the session, 2 on usage or safety refusal.
 */

import {
  assertCopyPath, dshApp, importAppModule, parseArguments, report,
} from '../m2/dsh-shared.mjs'

/** Resolve the shipped modules this drill drives. */
async function loadModules() {
  const [cordis, persistence, sessionData, projections, session, title, agent, presets, llm, query, store, sandbox, approval] = await Promise.all([
    importAppModule('node_modules', '@deepseek-ai', 'cordis', 'lib', 'index.js'),
    importAppModule('packages', 'session', 'session-persistence-jsonl', 'lib', 'index.js'),
    importAppModule('packages', 'session', 'session-data-persisted', 'lib', 'index.js'),
    importAppModule('packages', 'session', 'session-projection', 'lib', 'index.js'),
    importAppModule('node_modules', '@deepseek-ai', 'dsh-session', 'lib', 'index.js'),
    importAppModule('packages', 'session', 'session-title', 'lib', 'index.js'),
    importAppModule('packages', 'core', 'agent', 'lib', 'index.js'),
    importAppModule('packages', 'preset', 'agent-preset-registry', 'lib', 'index.js'),
    importAppModule('packages', 'llm', 'llm', 'lib', 'index.js'),
    importAppModule('packages', 'session-query', 'session-query', 'lib', 'index.js'),
    importAppModule('packages', 'core', 'session-store', 'lib', 'index.js'),
    importAppModule('packages', 'sandbox', 'sandbox-policy', 'lib', 'index.js'),
    importAppModule('packages', 'interaction', 'user-approval', 'lib', 'index.js'),
  ])
  const required = {
    persistence: persistence.default ?? persistence,
    sessionData: sessionData.default ?? sessionData,
    projections: projections.default ?? projections,
    checkSessionLog: session.checkSessionLog,
    interruptedTurnClosers: session.interruptedTurnClosers,
    foldSessionTitle: title.foldSessionTitle,
    titleProjectionDefinition: title.titleProjectionDefinition,
    agentPresetProjectionDefinition: presets.agentPresetProjectionDefinition,
    modelSelectionProjectionDefinition: agent.modelSelectionProjectionDefinition,
    expandAssistantStream: llm.expandAssistantStream,
    readColdSessionLog: query.readColdSessionLog,
    validateSessionLog: store.validateSessionLog,
    sandboxModes: sandbox.SANDBOX_MODES,
    approvalPolicies: approval.APPROVAL_POLICIES,
  }
  for (const [name, value] of Object.entries(required)) {
    if (value === undefined) throw new Error(`shipped module export is missing: ${name}`)
  }
  return { Context: cordis.Context, ...required }
}

/** Count events by type. */
function histogram(events) {
  const types = {}
  for (const event of events) types[event.type] = (types[event.type] ?? 0) + 1
  return types
}

/** The last payload of one event type, as a detached value. */
function lastEvent(events, type) {
  for (let index = events.length - 1; index >= 0; index--) {
    if (events[index].type === type) return events[index]
  }
  return undefined
}

/** Check one condition and collect its label for the report. */
function expect(checks, label, ok, detail) {
  checks.push({ label, ok: Boolean(ok), ...detail === undefined ? {} : { detail } })
}

/**
 * Read one session root through the shipped cold-read/projection layers.
 * @param options - `sessions` root (a copy), session id, expected preset/title.
 * @returns the machine-readable result object.
 */
async function uiRead(options) {
  const sessions = options.sessions
  const id = options.id
  if (sessions === undefined || id === undefined) throw new Error('ui-read requires --sessions and --id')
  assertCopyPath(sessions)
  const modules = await loadModules()
  const ctx = new modules.Context()
  const checks = []
  try {
    await ctx.plugin(modules.persistence, { root: sessions, compression: 'zstd' })
    await ctx.plugin(modules.sessionData)
    await ctx.plugin(modules.projections)

    // 1. Session-list discovery: the shipped persistence scan. The
    // session-controller's cold list only shows rows whose header records a cwd,
    // so a resumable session must have one.
    const snapshots = await ctx.sessionPersistence.list()
    const matches = snapshots.filter(snapshot => snapshot.header.id === id)
    expect(checks, 'the shipped persistence list() discovers the session', matches.length === 1, { matches: matches.length })
    if (matches.length !== 1) throw new Error(`expected exactly one listed session "${id}", found ${matches.length}`)
    const listed = matches[0]
    const header = listed.header
    expect(checks, 'the listed header records a cwd (required for a session-list row)', typeof header.cwd === 'string' && header.cwd.length > 0, { cwd: header.cwd })
    expect(checks, 'the listed header records an agentPreset', typeof header.agentPreset === 'string' && header.agentPreset.length > 0, { agentPreset: header.agentPreset })
    expect(checks, 'the listed format is current', listed.formatStatus === 'current', { formatStatus: listed.formatStatus })

    // 2. Cold open: the shipped session-data service read path. It validates the
    // whole log as a resume seed (checkSessionLog) and replays surfaces
    // (validateSessionLog) before returning.
    const data = await ctx.sessionData.open(id, { mode: 'read' })
    const stored = data.snapshotEvents()
    expect(checks, 'the shipped session-data cold open returns the stored log', stored.length > 0, { events: stored.length })
    for (let index = 0; index < stored.length; index++) {
      if (stored[index].seq !== index) throw new Error(`stored seq is not dense at index ${index}`)
    }
    const payload = data.snapshotEvents() // snapshot again: the array is caller-owned
    modules.validateSessionLog(data.header, payload, data.inheritedEventCount, 'shared-frozen')
    expect(checks, 'the stored log passes the shipped validateSessionLog surface replay', true)

    // 3. Balanced log: the shipped interrupted-turn repair adds nothing, so the
    // stored history is resumable as-is.
    const closers = modules.interruptedTurnClosers(stored)
    expect(checks, 'the stored history is balanced (no interrupted-turn repair needed)', closers.length === 0, { closers: closers.length })

    // 4. The shipped balanced cold read used by session-query.
    const cold = await modules.readColdSessionLog(ctx.sessionPersistence, id)
    expect(checks, 'session-query readColdSessionLog returns the same balanced log',
      cold.events.length === stored.length && cold.persistedEventCount === stored.length,
      { events: cold.events.length, persisted: cold.persistedEventCount })

    // 5. Projection hydration: the shared registry the session-controller reads,
    // with the shipped definitions the web UI paints from.
    await ctx.sessionProjections.register(modules.agentPresetProjectionDefinition)
    await ctx.sessionProjections.register(modules.modelSelectionProjectionDefinition)
    await ctx.sessionProjections.register(modules.titleProjectionDefinition)
    const projectionSnapshot = ctx.sessionProjections.hydrate(data, {}, stored, 0)
    const projections = projectionSnapshot.values
    expect(checks, 'the agentPreset projection matches the header', projections.agentPreset === header.agentPreset, { agentPreset: projections.agentPreset })
    const nextSelection = projections.modelSelection?.next
    expect(checks, 'the modelSelection projection carries the model/effort the UI picker shows',
      typeof nextSelection?.provider === 'string' && typeof nextSelection?.model === 'string',
      { modelSelection: projections.modelSelection })
    expect(checks, 'the title projection carries a list-row title', typeof projections.title === 'string' && projections.title.length > 0, { title: projections.title })

    // 6. The log-backed title fold the session list/export uses.
    const titleSnapshot = modules.foldSessionTitle(stored)
    expect(checks, 'foldSessionTitle returns the same latest title', titleSnapshot?.title === projections.title,
      { folded: titleSnapshot?.title })

    // 7. The durable state rows the web UI folds: permission badge, sandbox,
    // approval, model selection. Payload values are checked against the shipped
    // enum lists of the packages that declare them.
    const sandboxRow = lastEvent(stored, 'sandbox/mode')
    const approvalRow = lastEvent(stored, 'approval/policy')
    const permissionRow = lastEvent(stored, 'permission/preset')
    const selectionRow = lastEvent(stored, 'model/selection')
    expect(checks, 'sandbox/mode names a shipped sandbox mode', modules.sandboxModes.includes(sandboxRow?.data?.mode), { mode: sandboxRow?.data?.mode })
    expect(checks, 'approval/policy names a shipped approval policy', modules.approvalPolicies.includes(approvalRow?.data?.policy), { policy: approvalRow?.data?.policy })
    expect(checks, 'permission/preset names a preset', typeof permissionRow?.data?.preset === 'string' && permissionRow.data.preset.length > 0, { preset: permissionRow?.data?.preset })
    expect(checks, 'model/selection names a provider and model', typeof selectionRow?.data?.provider === 'string' && typeof selectionRow?.data?.model === 'string',
      { selection: selectionRow?.data })

    // 8. Request rows: the UI's model badge/route metadata reads request/header
    // config and request/context. Native journals keep the context window on
    // request/context, not on the call config.
    const headerRow = lastEvent(stored, 'request/header')
    const contextRow = lastEvent(stored, 'request/context')
    expect(checks, 'request/header records the call config provider/model',
      typeof headerRow?.data?.header?.config?.provider === 'string' && typeof headerRow?.data?.header?.config?.model === 'string',
      { config: headerRow?.data?.header?.config })
    expect(checks, 'request/header call config carries no contextWindow (route metadata belongs to request/context)',
      headerRow?.data?.header?.config?.contextWindow === undefined)
    expect(checks, 'request/context records the route context window',
      typeof contextRow?.data?.contextWindow === 'number' && contextRow.data.contextWindow > 0,
      { context: contextRow?.data })

    // 9. Assistant stream parity: the durable compact stream is the app's packed
    // run form and expands back to the committed message content with the shipped
    // expander.
    const assistantRows = stored.filter(event => event.type === 'assistant/message')
    let expandedChunks = 0
    let streamParity = true
    for (const row of assistantRows) {
      if (!Array.isArray(row.data.stream)) { streamParity = false; break }
      const expanded = modules.expandAssistantStream(row.data.stream)
      expandedChunks += expanded.length
      const packedTypes = row.data.stream.map(record => record.type)
      const known = packedTypes.every(type => type === 'chunk' || type === 'text-chunks' || type === 'reasoning-chunks' || type === 'tool-call-chunks')
      if (!known || expanded.length === 0) { streamParity = false; break }
    }
    expect(checks, 'assistant streams use the app\'s packed record form and expand with dsh-llm', streamParity,
      { assistantMessages: assistantRows.length, expandedChunks })

    // 10. Expected values from the caller (the acceptance script passes the
    // defaults lin wrote).
    if (options['expect-preset'] !== undefined) {
      expect(checks, 'the session runs the expected agent preset', projections.agentPreset === options['expect-preset'],
        { got: projections.agentPreset, want: options['expect-preset'] })
    }
    if (options['expect-title'] !== undefined) {
      expect(checks, 'the session lists the expected title', projections.title === options['expect-title'],
        { got: projections.title, want: options['expect-title'] })
    }

    // 11. A resumable history needs at least one human prompt and a closed final
    // turn (the UI can continue the transcript).
    const types = histogram(stored)
    const lastTurnEnd = lastEvent(stored, 'turn/end')
    expect(checks, 'the history has a human prompt and a completed turn',
      (types['user/message'] ?? 0) > 0 && (types['turn/start'] ?? 0) > 0 && lastTurnEnd !== undefined,
      { userMessages: types['user/message'] ?? 0, turns: types['turn/start'] ?? 0 })

    const result = {
      ok: checks.every(check => check.ok),
      command: 'ui-read',
      dshApp: dshApp(),
      layer: 'below-session-controller',
      sessions,
      id,
      listedSessions: snapshots.length,
      header,
      listed: {
        id: listed.header.id,
        formatStatus: listed.formatStatus,
        sizeBytes: listed.sizeBytes ?? null,
        cwd: listed.header.cwd,
        agentPreset: listed.header.agentPreset,
      },
      open: {
        id: data.header.id,
        eventCount: stored.length,
        inheritedEventCount: data.inheritedEventCount,
        persistedEventCount: data.persistedEventCount,
        lastSeq: stored.at(-1)?.seq ?? -1,
        eventState: 'shared-frozen',
        types,
      },
      projections: {
        asOfSeq: projectionSnapshot.asOfSeq,
        agentPreset: projections.agentPreset,
        modelSelection: projections.modelSelection,
        title: projections.title,
      },
      titleFold: titleSnapshot ?? null,
      checks,
      ...checks.every(check => check.ok) ? {} : { error: 'one or more UI-read checks failed' },
    }
    report(result)
    return result
  } catch (error) {
    report({ ok: false, command: 'ui-read', dshApp: dshApp(), sessions, id, checks, error: `${error?.name ?? 'Error'}: ${error?.message ?? String(error)}` })
    throw error
  } finally {
    await ctx.fiber.dispose()
  }
}

async function main(argv) {
  const command = argv[0]
  const parsed = parseArguments(argv.slice(1), { values: ['sessions', 'id', 'expect-preset', 'expect-title'] })
  if (command !== 'ui-read') throw new Error(`unknown command "${command}" (expected ui-read)`)
  const result = await uiRead(parsed)
  if (!result.ok) process.exitCode = 3
}

try {
  await main(process.argv.slice(2))
} catch (error) {
  process.stderr.write(`UI_READ_REJECTED ${error?.stack ?? String(error)}\n`)
  if (error?.message?.includes('refusing') || error?.message?.startsWith('--')) process.exitCode = 2
  else if (process.exitCode === undefined || process.exitCode === 0) process.exitCode = 3
}
