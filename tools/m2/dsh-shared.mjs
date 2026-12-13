/**
 * Shared helpers for the M2 coexistence harness.
 *
 * The harness imports the SHIPPED DeepSeek Harness modules from an installed
 * app tree (default `C:\Linhome\app`, override with `DSH_APP`) so that the M2
 * evidence is produced by the real reader/writer/lease code, not by a
 * reimplementation. Nothing here writes to the installed tree: modules are
 * imported read-only by absolute path, and every session directory the
 * harness opens for writing MUST be a copy under the caller's temp workspace
 * (see {@link assertCopyPath}).
 */

import { existsSync } from 'node:fs'
import { resolve } from 'node:path'
import { pathToFileURL } from 'node:url'

/** Installed DSH app root. */
export function dshApp() {
  const configured = process.env.DSH_APP
  const app = configured ?? (process.platform === 'win32' ? 'C:\\Linhome\\app' : undefined)
  if (app === undefined) {
    throw new Error('DSH_APP is required on this platform: point it at the installed DeepSeek Harness tree')
  }
  const absolute = resolve(app)
  if (!existsSync(absolute)) throw new Error(`DSH_APP does not exist: ${absolute}`)
  return absolute
}

/** Absolute path of one shipped module inside the app tree. */
export function appModule(...segments) {
  const path = resolve(dshApp(), ...segments)
  if (!existsSync(path)) throw new Error(`shipped DSH module is missing: ${path}`)
  return path
}

/** Import one shipped DSH ES module by absolute file URL. */
export async function importAppModule(...segments) {
  return import(pathToFileURL(appModule(...segments)).href)
}

/** The shipped Cordis Context + JSONL persistence backend + stored-log validator. */
export async function loadPersistence() {
  const [cordis, persistence, session] = await Promise.all([
    importAppModule('node_modules', '@deepseek-ai', 'cordis', 'lib', 'index.js'),
    importAppModule('packages', 'session', 'session-persistence-jsonl', 'lib', 'index.js'),
    importAppModule('node_modules', '@deepseek-ai', 'dsh-session', 'lib', 'index.js'),
  ])
  if (typeof session.checkSessionLog !== 'function') {
    throw new Error('shipped @deepseek-ai/dsh-session does not export checkSessionLog; cannot validate as the session model does')
  }
  return { Context: cordis.Context, persistence, checkSessionLog: session.checkSessionLog }
}

/** The shipped cross-process write lease (kernel-backed on every platform). */
export async function loadLease() {
  const lease = await importAppModule('packages', 'session', 'session-persistence-jsonl', 'lib', 'types', 'lease.js')
  if (typeof lease.SessionWriteLease?.acquire !== 'function') {
    throw new Error('shipped lease module does not export SessionWriteLease')
  }
  return lease.SessionWriteLease
}

/**
 * Start a shipped JSONL persistence service over one sessions root.
 * @param sessionsRoot - directory containing `<project-key>/<session-id>/...`.
 * @returns the live Cordis context, the mounted service, and the stored-log validator.
 */
export async function openPersistence(sessionsRoot) {
  const { Context, persistence, checkSessionLog } = await loadPersistence()
  const ctx = new Context()
  await ctx.plugin(persistence, { root: sessionsRoot, compression: 'zstd' })
  return { ctx, persistence: ctx.sessionPersistence, checkSessionLog }
}

/**
 * Refuse to write under a live harness or Linhome home. The M2 drill only ever
 * opens session directories copied into a temp workspace; this guard is the
 * script-level counterpart of `lin`'s live-path refusal so a mistyped command
 * cannot touch the live line.
 *
 * @param path - directory the caller intends to write.
 */
export function assertCopyPath(path) {
  const target = resolve(path).toLowerCase().replace(/\\/g, '/')
  const forbidden = []
  if (process.env.DSH_HOME) forbidden.push(resolve(process.env.DSH_HOME).toLowerCase().replace(/\\/g, '/'))
  if (process.platform === 'win32') {
    forbidden.push('c:/linhome/home', 'c:/linhome')
  }
  if (target.split('/').includes('.dsh') && target.includes('/sessions')) {
    throw new Error(`refusing to write under a live sessions path: ${path}`)
  }
  for (const root of forbidden) {
    if (target === root || target.startsWith(`${root}/`)) {
      throw new Error(`refusing to write under a live home (${root}): ${path}`)
    }
  }
}

/** Print one machine-readable result line and, with `--json`, the whole object. */
export function report(result) {
  const status = result.ok ? 'OK' : 'FAILED'
  process.stdout.write(`RESULT_JSON=${JSON.stringify(result)}\n`)
  if (!result.ok) process.stderr.write(`${result.error ?? 'unknown failure'}\n`)
  process.stdout.write(`RESULT=${status}\n`)
}

/** Parse `--name value` arguments into a plain object; switches are bare names. */
export function parseArguments(argv, { values = [], switches = [] } = {}) {
  const parsed = {}
  for (let index = 0; index < argv.length; index += 1) {
    const token = argv[index]
    if (!token.startsWith('--')) throw new Error(`unexpected argument "${token}"`)
    const name = token.slice(2)
    if (switches.includes(name)) {
      parsed[name] = true
      continue
    }
    if (!values.includes(name)) throw new Error(`unknown option --${name}`)
    const value = argv[index + 1]
    if (value === undefined) throw new Error(`--${name} requires a value`)
    parsed[name] = value
    index += 1
  }
  return parsed
}
