/**
 * M2 persistence harness: drive the SHIPPED DSH JSONL persistence service over
 * a COPY of a session root, as the live harness would.
 *
 *   node dsh-persistence.mjs hold --sessions <root> --id <id> --cwd <abs dir>
 *       Create a real DSH session (create + append a turn bracket), print
 *       `HOLDING` while the handle — and therefore the kernel write lease —
 *       stays open, then hold until stdin EOF before closing.
 *
 *   node dsh-persistence.mjs try-write --sessions <root> --id <id> [--append]
 *       Write-open the session. `OWNED` means another process holds the lease
 *       (exit 0); `WROTE ...` means the write-open succeeded, and with
 *       `--append` one turn bracket was durably appended.
 *
 * All write modes refuse live home paths; pass a copy.
 */

import { once } from 'node:events'
import { assertCopyPath, openPersistence, parseArguments, report } from './dsh-shared.mjs'

const SESSION_FORMAT_VERSION = 4

function headerFor(id, cwd) {
  return {
    version: SESSION_FORMAT_VERSION,
    id,
    createdAt: Date.now(),
    cwd,
    isSeeded: false,
  }
}

function nextSeq(events) {
  return events.length === 0 ? 0 : events[events.length - 1].seq + 1
}

function nextTurn(events) {
  let last = 0
  for (const event of events) {
    if (event.type === 'turn/start' && typeof event.data?.turn === 'number' && event.data.turn > last) last = event.data.turn
  }
  return last + 1
}

function turnBracket(events, time) {
  const start = nextSeq(events)
  const turn = nextTurn(events)
  return [
    { type: 'turn/start', seq: start, time, data: { turn } },
    { type: 'turn/end', seq: start + 1, time, data: { turn, reason: { kind: 'completed' } } },
  ]
}

async function hold(options) {
  assertCopyPath(options.sessions)
  const { ctx } = await openPersistence(options.sessions)
  if (options.id === undefined) throw new Error('hold requires --id')
  const cwd = options.cwd ?? process.cwd()
  try {
    const handle = await ctx.sessionPersistence.create(headerFor(options.id, cwd))
    try {
      const initial = await handle.read()
      await handle.append(turnBracket(initial.events, Date.now()))
      process.stdout.write(`ACQUIRED\nHOLDING\n`)
      await new Promise((resolve) => {
        process.stdin.on('end', resolve)
        process.stdin.on('close', resolve)
        process.stdin.resume()
      })
    } finally {
      await handle.close()
    }
    process.stdout.write('RELEASED\n')
    report({ ok: true, command: 'persistence-hold', sessions: options.sessions, id: options.id, cwd })
  } finally {
    await ctx.fiber.dispose()
  }
}

async function tryWrite(options) {
  assertCopyPath(options.sessions)
  const { ctx } = await openPersistence(options.sessions)
  if (options.id === undefined) throw new Error('try-write requires --id')
  try {
    let handle
    try {
      handle = await ctx.sessionPersistence.open(options.id, 'write')
    } catch (error) {
      if (error?.name === 'SessionAlreadyOwnedError') {
        process.stdout.write('OWNED\n')
        report({ ok: true, command: 'persistence-try-write', sessions: options.sessions, id: options.id, write: 'owned-by-another-writer' })
        return
      }
      throw error
    }
    try {
      const before = await handle.read()
      let after = before
      if (options.append) {
        await handle.append(turnBracket(before.events, Date.now()))
        after = await handle.read()
      }
      process.stdout.write(`WROTE before=${before.events.length} after=${after.events.length}\n`)
      report({
        ok: true,
        command: 'persistence-try-write',
        sessions: options.sessions,
        id: options.id,
        write: 'write-open-acquired',
        beforeEventCount: before.events.length,
        afterEventCount: after.events.length,
      })
    } finally {
      await handle.close()
    }
  } finally {
    await ctx.fiber.dispose()
  }
}

async function main(argv) {
  const command = argv[0]
  const options = parseArguments(argv.slice(1), { values: ['sessions', 'id', 'cwd'], switches: ['append'] })
  if (options.sessions === undefined) throw new Error(`${command} requires --sessions`)
  if (command === 'hold') return hold(options)
  if (command === 'try-write') return tryWrite(options)
  throw new Error(`unknown command "${command}" (expected hold|try-write)`)
}

try {
  await main(process.argv.slice(2))
} catch (error) {
  const message = `${error?.name ?? 'Error'}: ${error?.message ?? String(error)}`
  process.stderr.write(`PERSISTENCE_FAILED ${message}\n`)
  process.stdout.write('RESULT=FAILED\n')
  process.exitCode = 3
}
