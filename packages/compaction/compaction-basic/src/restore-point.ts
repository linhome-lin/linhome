/**
 * Verified filesystem restore point for manual context compaction.
 *
 * The repository's recovery tooling (`tools/linhome-backup.ps1`) copies the
 * live Harness home, re-hashes every copied file, writes the manifest, and only
 * then advances `serie.json`. This module resolves the live home and the script,
 * runs the backup, and fails closed: a manual compaction must abort when no
 * verified snapshot was produced.
 *
 * The seam is deliberately the provider's own manual entry points
 * ({@link BasicCompactionEngine.compactNow} and
 * {@link BasicCompactionEngine.compactRegion}); the compaction service has no
 * pre-transaction event, and `compaction/start` is already the durable commit
 * point inside the region transaction.
 *
 * @module @deepseek-ai/dsh-compaction-basic/restore-point
 */

import { spawn } from 'node:child_process'
import { existsSync } from 'node:fs'
import { dirname, join, resolve } from 'node:path'
import { resolveDshHome } from '@deepseek-ai/dsh-home-paths'
import type { ResolvedRestorePoint } from './types.ts'

/** Environment switch that turns the guard off without editing a profile. */
export const DISABLE_ENV = 'LINHOME_DISABLE_RESTORE_POINT'

/** Path segments of the recovery script inside a Linhome checkout or install. */
const SCRIPT_SEGMENTS = ['tools', 'linhome-backup.ps1'] as const

/** How many ancestor directories a script discovery walk inspects. */
const DISCOVERY_DEPTH = 6

/** Bound on captured process output carried into one failure message. */
const OUTPUT_TAIL_CHARS = 4096

/** Default PowerShell executable on Windows. */
const DEFAULT_POWERSHELL = 'powershell.exe'

/**
 * Minimal child-process surface the runner drives. Kept structural so tests can
 * supply an in-memory process without asserting through `unknown`.
 */
export interface RestorePointChild {
  /** Captured standard output, or `null` when the launcher provides no pipe. */
  readonly stdout: Pick<NodeJS.ReadableStream, 'on'> | null
  /** Captured standard error, or `null` when the launcher provides no pipe. */
  readonly stderr: Pick<NodeJS.ReadableStream, 'on'> | null
  /** Subscribe to process failure. */
  on(event: 'error', listener: (error: Error) => void): unknown
  /** Subscribe to process termination. */
  on(
    event: 'close',
    listener: (code: number | null, signal: NodeJS.Signals | null) => void,
  ): unknown
  /** Terminate the process; the runner ignores a process that already exited. */
  kill(): boolean
}

/**
 * Stable failure raised when the pre-compaction restore point cannot be
 * verified. Callers must not start the compaction transaction.
 */
export class RestorePointError extends Error {
  override readonly name = 'RestorePointError'

  /** Stable machine-readable failure code. */
  readonly code = 'RESTORE_POINT_FAILED'

  /**
   * @param message - actionable failure detail shown to the user or model.
   * @param options - optional original failure.
   */
  constructor(message: string, options?: ErrorOptions) {
    super(message, options)
  }
}

/** The process launch a runner performs, injectable for tests. */
export type SpawnFunction = (
  command: string,
  args: readonly string[],
  options: { cwd: string | undefined; env: NodeJS.ProcessEnv; windowsHide: boolean },
) => RestorePointChild

/** Environment facts the resolver reads; tests substitute them. */
export interface RestorePointDependencies {
  /** Process environment; defaults to `process.env`. */
  readonly env?: NodeJS.ProcessEnv
  /** Working directory that anchors script discovery; defaults to `process.cwd()`. */
  readonly cwd?: string
  /** Host platform used for the Windows-only check; defaults to `process.platform`. */
  readonly platform?: NodeJS.Platform
  /** Process launcher; defaults to `node:child_process.spawn`. */
  readonly spawn?: SpawnFunction
  /** One-line success reporter; defaults to a no-op. */
  readonly log?: (message: string) => void
}

/** One resolved backup command, before it is spawned. */
export interface RestorePointInvocation {
  /** PowerShell executable to start. */
  readonly executable: string
  /** Complete argument vector passed to the executable. */
  readonly args: readonly string[]
  /** Working directory of the launched process. */
  readonly cwd: string | undefined
  /** Environment of the launched process; carries `DSH_HOME` for the script. */
  readonly env: NodeJS.ProcessEnv
  /** Live Harness home being snapshotted. */
  readonly home: string
  /** Absolute path of the recovery script. */
  readonly script: string
  /** Snapshot store the script writes. */
  readonly snapshotsDir: string
}

/** Serialized restore-point runner owned by one compaction engine. */
export interface RestorePointRunner {
  /**
   * Run one verified backup, waiting for any earlier backup to settle first.
   * @returns a promise that resolves only after the script exited zero.
   * @throws {RestorePointError} when no verified snapshot could be produced.
   */
  run(): Promise<void>
}

/** Recognize an explicitly disabled guard in the ambient environment. */
function disabledByEnvironment(env: NodeJS.ProcessEnv): boolean {
  const raw = env[DISABLE_ENV]
  if (raw === undefined) return false
  const value = raw.trim().toLowerCase()
  return value === '1' || value === 'true' || value === 'yes' || value === 'on'
}

/** Return a trimmed string only when it has content. */
function nonEmpty(value: string | undefined): string | undefined {
  if (typeof value !== 'string') return undefined
  const trimmed = value.trim()
  return trimmed.length === 0 ? undefined : trimmed
}

/** Fail one backup attempt with the standard actionable suffix. */
function failure(detail: string, options?: ErrorOptions): RestorePointError {
  return new RestorePointError(
    `restore point failed: ${detail}. Manual compaction was aborted and no compaction events were written.`,
    options,
  )
}

/** Whether `child` is the same path as, or nested under, `parent`. */
function isWithin(child: string, parent: string): boolean {
  const childPath = child.replace(/[\\/]+$/, '').toLowerCase()
  const parentPath = parent.replace(/[\\/]+$/, '').toLowerCase()
  return childPath === parentPath || childPath.startsWith(`${parentPath}\\`) || childPath.startsWith(`${parentPath}/`)
}

/** Find `tools/linhome-backup.ps1` walking up from the installation anchors. */
function discoverScript(cwd: string, env: NodeJS.ProcessEnv): string | undefined {
  const starts = new Set<string>([cwd])
  const installDir = nonEmpty(env['DSH_INSTALL_DIR'])
  if (installDir !== undefined) starts.add(installDir)
  const profileDir = nonEmpty(env['DSH_PROFILE_DIR'])
  if (profileDir !== undefined) starts.add(dirname(profileDir))

  for (const start of starts) {
    let current = resolve(start)
    for (let depth = 0; depth <= DISCOVERY_DEPTH; depth += 1) {
      const candidate = join(current, ...SCRIPT_SEGMENTS)
      if (existsSync(candidate)) return candidate
      const parent = dirname(current)
      if (parent === current) break
      current = parent
    }
  }
  return undefined
}

/** Resolve the live Harness home to snapshot. */
function resolveSourceHome(settings: ResolvedRestorePoint, env: NodeJS.ProcessEnv): string {
  const configured = nonEmpty(settings.sourceHome)
  return resolveDshHome(configured, env)
}

/** Resolve the script, the home, and the snapshot store into one launch. */
function resolveInvocation(
  settings: ResolvedRestorePoint,
  dependencies: RestorePointDependencies,
): RestorePointInvocation {
  const env = dependencies.env ?? process.env
  const cwd = dependencies.cwd ?? process.cwd()
  const platform = dependencies.platform ?? process.platform
  if (platform !== 'win32') {
    throw failure(
      `the Linhome backup script requires Windows PowerShell, but this process reports platform "${platform}"`,
    )
  }

  const configuredScript = nonEmpty(settings.backupScript)
  const script = configuredScript === undefined
    ? discoverScript(cwd, env)
    : resolve(configuredScript)
  if (script === undefined) {
    throw failure(
      'tools/linhome-backup.ps1 was not found; set restorePoint.backupScript to its absolute path',
    )
  }
  if (!existsSync(script)) {
    throw failure(`the configured restorePoint.backupScript does not exist: ${script}`)
  }

  const home = resolveSourceHome(settings, env)
  const configuredSnapshots = nonEmpty(settings.snapshotsDir)
  const snapshotsDir = configuredSnapshots === undefined
    ? join(dirname(dirname(script)), 'snapshots', 'linhome-recovery')
    : resolve(configuredSnapshots)
  if (isWithin(snapshotsDir, home) || isWithin(home, snapshotsDir)) {
    throw failure(
      `the snapshot store ${snapshotsDir} and the source home ${home} must not contain each other`,
    )
  }

  const executable = nonEmpty(settings.powershell) ?? DEFAULT_POWERSHELL
  const args = [
    '-NoProfile',
    '-NonInteractive',
    '-ExecutionPolicy',
    'Bypass',
    '-File',
    script,
    '-Source',
    home,
    '-SnapshotsDir',
    snapshotsDir,
    '-Label',
    settings.label,
  ]
  if (settings.keep > 0) args.push('-Keep', String(settings.keep))
  return {
    executable,
    args,
    cwd: undefined,
    env: { ...env, DSH_HOME: home },
    home,
    script,
    snapshotsDir,
  }
}

/** Keep only the recent tail of a stream, bounded in characters. */
function tailOf(current: string, chunk: unknown): string {
  return `${current}${String(chunk)}`.slice(-OUTPUT_TAIL_CHARS)
}

/** Last non-empty line of captured output, for one failure sentence. */
function lastLine(text: string): string | undefined {
  const lines = text.split(/\r?\n/).map(line => line.trim()).filter(line => line.length > 0)
  return lines.at(-1)
}

/** Default launcher over `node:child_process.spawn`. */
const defaultSpawn: SpawnFunction = (command, args, options) => (
  spawn(command, [...args], options)
)

/** Run one resolved backup and reject unless it exited zero. */
function invokeBackup(
  invocation: RestorePointInvocation,
  settings: ResolvedRestorePoint,
  dependencies: RestorePointDependencies,
): Promise<void> {
  const spawnProcess = dependencies.spawn ?? defaultSpawn
  return new Promise<void>((resolvePromise, rejectPromise) => {
    let stdout = ''
    let stderr = ''
    let settled = false
    let timer: ReturnType<typeof setTimeout> | undefined
    let child: RestorePointChild
    try {
      child = spawnProcess(invocation.executable, invocation.args, {
        cwd: invocation.cwd,
        env: invocation.env,
        windowsHide: true,
      })
    } catch (error: unknown) {
      rejectPromise(failure(`cannot start ${invocation.executable}`, { cause: error }))
      return
    }

    const finish = (error?: RestorePointError): void => {
      if (settled) return
      settled = true
      if (timer !== undefined) clearTimeout(timer)
      if (error !== undefined) {
        try {
          child.kill()
        } catch (_killFailed) {
          // The process already exited, so no lock or handle remains to repair.
        }
        rejectPromise(error)
        return
      }
      resolvePromise()
    }

    timer = setTimeout(() => {
      finish(failure(
        `${invocation.script} did not finish within ${settings.timeoutMs} ms`,
      ))
    }, settings.timeoutMs)

    child.stdout?.on('data', (chunk: unknown) => { stdout = tailOf(stdout, chunk) })
    child.stderr?.on('data', (chunk: unknown) => { stderr = tailOf(stderr, chunk) })
    child.on('error', (error: Error) => {
      finish(failure(`cannot start ${invocation.executable}: ${error.message}`, { cause: error }))
    })
    child.on('close', (code, signal) => {
      if (code === 0) {
        const verification = lastLine(stdout)
        dependencies.log?.(
          verification === undefined
            ? `restore point verified at ${invocation.snapshotsDir}`
            : `restore point verified: ${verification}`,
        )
        finish()
        return
      }
      const diagnostic = lastLine(stderr) ?? lastLine(stdout) ?? 'no diagnostic output'
      const exit = code === null ? `signal ${String(signal)}` : `exit code ${code}`
      finish(failure(`${invocation.script} failed with ${exit}: ${diagnostic}`))
    })
  })
}

/**
 * Build the serialized runner for one resolved configuration.
 *
 * A disabled configuration or the emergency environment switch yields
 * `undefined`, so the engine runs no process and logs nothing. Backups are
 * serialized: concurrent manual compactions wait for each other instead of
 * racing the same snapshot store.
 *
 * @param settings - resolved `restorePoint` configuration.
 * @param dependencies - optional environment, launcher, and success reporter.
 * @returns the runner, or `undefined` when the guard is off.
 */
export function createRestorePointRunner(
  settings: ResolvedRestorePoint,
  dependencies: RestorePointDependencies = {},
): RestorePointRunner | undefined {
  if (!settings.enabled) return undefined
  const env = dependencies.env ?? process.env
  if (disabledByEnvironment(env)) {
    dependencies.log?.(`restore point disabled by ${DISABLE_ENV}`)
    return undefined
  }

  let queue: Promise<void> = Promise.resolve()
  return {
    run(): Promise<void> {
      const attempt = queue.then(async () => {
        const invocation = resolveInvocation(settings, { ...dependencies, env })
        await invokeBackup(invocation, settings, dependencies)
      })
      queue = attempt.catch(() => undefined)
      return attempt
    },
  }
}

/**
 * Resolve the exact backup command without running it.
 *
 * Exported for diagnostics and tests: the launcher prints this shape in
 * failure messages, and tests assert the `-Source`/`-SnapshotsDir`/`-Label`
 * contract against the recovery script.
 *
 * @param settings - resolved `restorePoint` configuration.
 * @param dependencies - optional environment and platform facts.
 * @returns the resolved invocation.
 * @throws {RestorePointError} when the platform, script, or paths are unusable.
 */
export function resolveRestorePointInvocation(
  settings: ResolvedRestorePoint,
  dependencies: RestorePointDependencies = {},
): RestorePointInvocation {
  return resolveInvocation(settings, dependencies)
}
