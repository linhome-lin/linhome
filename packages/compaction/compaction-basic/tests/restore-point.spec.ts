import { EventEmitter } from 'node:events'
import { existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { PassThrough } from 'node:stream'
import { fileURLToPath } from 'node:url'
import { afterEach, describe, expect, it } from 'vitest'
import { Context } from '@deepseek-ai/cordis'
import AgentLoop from '@deepseek-ai/dsh-agent-loop'
import { mountAgentLoopTestDependencies } from '@deepseek-ai/dsh-agent-loop-testkit'
import type { Agent } from '@deepseek-ai/dsh-agent'
import { brandString } from '@deepseek-ai/dsh-brand'
import CommandRuntime from '@deepseek-ai/dsh-commands'
import * as commandCompact from '@deepseek-ai/dsh-command-compact'
import { BasicCompactionEngine } from '@deepseek-ai/dsh-compaction-basic'
import { resolveConfig } from '@deepseek-ai/dsh-compaction-basic/src/config.ts'
import {
  createRestorePointRunner,
  DISABLE_ENV,
  resolveRestorePointInvocation,
  RestorePointError,
} from '@deepseek-ai/dsh-compaction-basic/src/restore-point.ts'
import type { SpawnFunction } from '@deepseek-ai/dsh-compaction-basic/src/restore-point.ts'
import type { ResolvedRestorePoint } from '@deepseek-ai/dsh-compaction-basic'
import {
  createUserMessage,
  LlmAdapter,
} from '@deepseek-ai/dsh-llm'
import type { LlmResolvedModelInfo, RequestMessage, StreamChunk } from '@deepseek-ai/dsh-llm'
import type { SessionId, SessionEvent } from '@deepseek-ai/dsh-session'
import TokenMeter from '@deepseek-ai/dsh-token-meter'

const MODEL = 'mock'
const SIGNAL = new AbortController().signal
const PROMPT = 'older conversation history '.repeat(60)
const LABEL = 'pre-compaction'

const contexts: Context[] = []

afterEach(async () => {
  for (const ctx of contexts.splice(0)) await ctx.fiber.dispose()
})

/** One text answer per request, with a context window large enough to avoid pressure. */
class TextAdapter extends LlmAdapter {
  override resolveModel(provider: string, model: string): Promise<LlmResolvedModelInfo> {
    return Promise.resolve({ provider, id: model, name: model, context: { contextWindow: 100_000 } })
  }

  override async * stream(_options: { messages: readonly RequestMessage[] }): AsyncIterable<StreamChunk> {
    yield { type: 'block-start', index: 0, blockType: 'text' }
    yield { type: 'block-end', index: 0, block: { type: 'text', text: 'answer' } }
    yield { type: 'finish', reason: { kind: 'stop' } }
  }
}

/** Engine whose restore-point boundary is scripted per test. */
class GuardedEngine extends BasicCompactionEngine {
  ensureCalls = 0
  guardFailure: Error | undefined

  protected override async ensureRestorePoint(): Promise<void> {
    this.ensureCalls += 1
    if (this.guardFailure !== undefined) throw this.guardFailure
  }
}

/** A real agent loop around one guarded engine. */
interface LoopHarness {
  readonly ctx: Context
  readonly agent: Agent
  readonly engine: GuardedEngine
}

/** Mount the real loop, meter, adapter and guarded engine. */
async function loopHarness(): Promise<LoopHarness> {
  const ctx = new Context()
  contexts.push(ctx)
  await mountAgentLoopTestDependencies(ctx)
  await ctx.plugin(AgentLoop, { agents: [] })
  await ctx.plugin(TokenMeter)
  ctx.llm.registerAdapter([MODEL], new TextAdapter())
  const engine = new GuardedEngine(ctx, { auto: false, restorePoint: { enabled: true } })
  const agent = await ctx.agentLoop.create(
    brandString<SessionId>('restore-point'),
    { provider: MODEL, model: MODEL },
  )
  return { ctx, agent, engine }
}

/** Drive one real turn so the closed history holds a compactable older span. */
async function seedHistory(agent: Agent): Promise<void> {
  agent.followup(createUserMessage({
    content: [{ type: 'text', text: PROMPT }],
    source: { kind: 'user' },
  }))
  await agent.whenIdle()
}

/** Every durable compaction marker a failed guard must not append. */
function compactionEvents(session: Agent['session']): SessionEvent[] {
  return session.snapshotEvents().filter(event => event.type.startsWith('compaction/'))
}

/** Resolved settings with a disabled-by-default shape the tests override. */
function settings(overrides: Partial<ResolvedRestorePoint> = {}): ResolvedRestorePoint {
  return { enabled: true, label: LABEL, keep: 0, timeoutMs: 5_000, ...overrides }
}

/** A temporary installation with the recovery script and a home directory. */
function installation(): { root: string; home: string; script: string } {
  const root = mkdtempSync(join(tmpdir(), 'linhome-restore-point-'))
  const tools = join(root, 'tools')
  const home = join(root, 'home')
  mkdirSync(tools, { recursive: true })
  mkdirSync(home, { recursive: true })
  const script = join(tools, 'linhome-backup.ps1')
  writeFileSync(script, '# fixture\n')
  return { root, home, script }
}

/** One programmatic child process the fake launcher returns. */
class FakeChild extends EventEmitter {
  readonly stdout = new PassThrough()
  readonly stderr = new PassThrough()
  killed = false
  readonly spawnArgs: { command: string; args: readonly string[]; env: NodeJS.ProcessEnv }

  constructor(command: string, args: readonly string[], env: NodeJS.ProcessEnv) {
    super()
    this.spawnArgs = { command, args, env }
  }

  kill(): boolean {
    this.killed = true
    return true
  }
}

/** Launcher recording every child and letting each test drive its lifecycle. */
function fakeLauncher(): { spawn: SpawnFunction; children: FakeChild[] } {
  const children: FakeChild[] = []
  return {
    children,
    spawn: (command, args, options) => {
      const child = new FakeChild(command, args, options.env)
      children.push(child)
      return child
    },
  }
}

/** Let queued promise continuations and process listeners run. */
function tick(): Promise<void> {
  return new Promise(resolve => setTimeout(resolve, 0))
}

describe('restorePoint configuration', () => {
  it('defaults to disabled with the documented label, keep and timeout', () => {
    expect(resolveConfig({}).restorePoint).toEqual({
      enabled: false,
      label: LABEL,
      keep: 0,
      timeoutMs: 300_000,
    })
  })

  it('resolves every overridable field', () => {
    expect(resolveConfig({
      restorePoint: {
        enabled: true,
        backupScript: 'D:/tools/linhome-backup.ps1',
        snapshotsDir: 'D:/snapshots',
        sourceHome: 'D:/home',
        label: 'pre-compaction',
        keep: 3,
        timeoutMs: 1_000,
        powershell: 'pwsh.exe',
      },
    }).restorePoint).toEqual({
      enabled: true,
      backupScript: 'D:/tools/linhome-backup.ps1',
      snapshotsDir: 'D:/snapshots',
      sourceHome: 'D:/home',
      label: LABEL,
      keep: 3,
      timeoutMs: 1_000,
      powershell: 'pwsh.exe',
    })
  })

  it('rejects an unknown nested key', () => {
    expect(() => resolveConfig({
      restorePoint: { enabled: true, unknown: true } as never,
    })).toThrow(/restorePoint: unknown key "unknown"/)
  })

  it('rejects a non-boolean switch and a negative keep count', () => {
    expect(() => resolveConfig({ restorePoint: { enabled: 'yes' } as never }))
      .toThrow(/restorePoint\.enabled must be a boolean/)
    expect(() => resolveConfig({ restorePoint: { enabled: true, keep: -1 } }))
      .toThrow(/restorePoint\.keep .* must be a non-negative integer/)
  })
})

describe('restore point invocation', () => {
  it('discovers the script from the installation and derives the snapshot store', () => {
    const { root, home, script } = installation()
    const invocation = resolveRestorePointInvocation(settings(), {
      cwd: join(root, 'packages', 'compaction'),
      env: { DSH_HOME: home },
      platform: 'win32',
    })

    expect(invocation.script).toBe(script)
    expect(invocation.home).toBe(home)
    expect(invocation.snapshotsDir).toBe(join(root, 'snapshots', 'linhome-recovery'))
    expect(invocation.executable).toBe('powershell.exe')
    expect(invocation.args).toEqual([
      '-NoProfile', '-NonInteractive', '-ExecutionPolicy', 'Bypass',
      '-File', script,
      '-Source', home,
      '-SnapshotsDir', join(root, 'snapshots', 'linhome-recovery'),
      '-Label', LABEL,
    ])
    expect(invocation.env['DSH_HOME']).toBe(home)
  })

  it('honours explicit paths and passes rotation through', () => {
    const { root, home } = installation()
    const script = join(root, 'elsewhere', 'linhome-backup.ps1')
    mkdirSync(join(root, 'elsewhere'), { recursive: true })
    writeFileSync(script, '# fixture\n')
    const invocation = resolveRestorePointInvocation(settings({
      backupScript: script,
      snapshotsDir: join(root, 'store'),
      sourceHome: home,
      keep: 4,
      powershell: 'powershell.exe',
    }), { env: {}, platform: 'win32' })

    expect(invocation.args).toContain('-Keep')
    expect(invocation.args.slice(-2)).toEqual(['-Keep', '4'])
    expect(invocation.snapshotsDir).toBe(join(root, 'store'))
  })

  it('fails closed on a non-Windows host', () => {
    const { root, home } = installation()
    expect(() => resolveRestorePointInvocation(settings(), {
      cwd: root, env: { DSH_HOME: home }, platform: 'darwin',
    })).toThrow(/requires Windows PowerShell/)
  })

  it('fails closed when the script cannot be found', () => {
    const root = mkdtempSync(join(tmpdir(), 'linhome-no-script-'))
    expect(() => resolveRestorePointInvocation(settings(), {
      cwd: root, env: { DSH_HOME: join(root, 'home') }, platform: 'win32',
    })).toThrow(/linhome-backup\.ps1 was not found/)
  })

  it('fails closed when the snapshot store and the source home overlap', () => {
    const { root, home } = installation()
    expect(() => resolveRestorePointInvocation(settings({ snapshotsDir: join(home, 'snapshots') }), {
      cwd: root, env: { DSH_HOME: home }, platform: 'win32',
    })).toThrow(/must not contain each other/)
  })

  it('returns no runner when disabled or when the emergency switch is set', () => {
    const logs: string[] = []
    expect(createRestorePointRunner(settings({ enabled: false }))).toBeUndefined()
    expect(createRestorePointRunner(settings(), {
      env: { [DISABLE_ENV]: '1' },
      log: message => logs.push(message),
    })).toBeUndefined()
    expect(logs[0]).toContain(DISABLE_ENV)
  })
})

describe('restore point runner', () => {
  it('resolves after a zero exit and reports the verified snapshot line', async () => {
    const { root, home } = installation()
    const launcher = fakeLauncher()
    const logs: string[] = []
    const runner = createRestorePointRunner(settings(), {
      cwd: root,
      env: { DSH_HOME: home },
      platform: 'win32',
      spawn: launcher.spawn,
      log: message => logs.push(message),
    })!

    const attempt = runner.run()
    await tick()
    expect(launcher.children).toHaveLength(1)
    const child = launcher.children[0]!
    expect(child.spawnArgs.command).toBe('powershell.exe')
    expect(child.spawnArgs.env['DSH_HOME']).toBe(home)
    child.stdout.write('linhome-backup: snapshot ready\n')
    child.emit('close', 0, null)

    await expect(attempt).resolves.toBeUndefined()
    expect(logs[0]).toContain('restore point verified')
  })

  it('rejects with the exit code and the last diagnostic line', async () => {
    const { root, home } = installation()
    const launcher = fakeLauncher()
    const runner = createRestorePointRunner(settings(), {
      cwd: root,
      env: { DSH_HOME: home },
      platform: 'win32',
      spawn: launcher.spawn,
    })!

    const attempt = runner.run()
    await tick()
    const child = launcher.children[0]!
    child.stderr.write('linhome-backup: copied file hash mismatch: sessions/a.jsonl\n')
    child.emit('close', 3, null)

    await expect(attempt).rejects.toBeInstanceOf(RestorePointError)
    await expect(attempt).rejects.toThrow(/exit code 3/)
    await expect(attempt).rejects.toThrow(/copied file hash mismatch/)
    await expect(attempt).rejects.toThrow(/no compaction events were written/)
  })

  it('rejects when the executable cannot start', async () => {
    const { root, home } = installation()
    const launcher = fakeLauncher()
    const runner = createRestorePointRunner(settings(), {
      cwd: root,
      env: { DSH_HOME: home },
      platform: 'win32',
      spawn: launcher.spawn,
    })!

    const attempt = runner.run()
    await tick()
    launcher.children[0]!.emit('error', new Error('spawn powershell.exe ENOENT'))

    await expect(attempt).rejects.toThrow(/cannot start powershell\.exe: spawn powershell\.exe ENOENT/)
  })

  it('kills a backup that exceeds the configured timeout', async () => {
    const { root, home, script } = installation()
    const launcher = fakeLauncher()
    const runner = createRestorePointRunner(settings({ timeoutMs: 20 }), {
      cwd: root,
      env: { DSH_HOME: home },
      platform: 'win32',
      spawn: launcher.spawn,
    })!

    const attempt = runner.run()
    await expect(attempt).rejects.toThrow(/did not finish within 20 ms/)
    expect(launcher.children[0]!.spawnArgs.args).toContain(script)
    expect(launcher.children[0]!.killed).toBe(true)
  })

  it('serializes concurrent backups instead of racing the snapshot store', async () => {
    const { root, home } = installation()
    const launcher = fakeLauncher()
    const runner = createRestorePointRunner(settings(), {
      cwd: root,
      env: { DSH_HOME: home },
      platform: 'win32',
      spawn: launcher.spawn,
    })!

    const first = runner.run()
    const second = runner.run()
    await tick()
    expect(launcher.children).toHaveLength(1)

    launcher.children[0]!.emit('close', 0, null)
    await first
    await tick()
    expect(launcher.children).toHaveLength(2)
    launcher.children[1]!.emit('close', 0, null)
    await second
  })

  it.skipIf(process.platform !== 'win32')('takes a real verified snapshot with the recovery script', async () => {
    const repoRoot = fileURLToPath(new URL('../../../../', import.meta.url))
    const script = join(repoRoot, 'tools', 'linhome-backup.ps1')
    expect(existsSync(script)).toBe(true)
    const root = mkdtempSync(join(tmpdir(), 'linhome-real-backup-'))
    const home = join(root, 'home')
    mkdirSync(join(home, 'sessions'), { recursive: true })
    writeFileSync(join(home, 'sessions', 'drill.jsonl'), '{"seq":1}\n')
    const snapshotsDir = join(root, 'snapshots')
    const logs: string[] = []
    const runner = createRestorePointRunner(settings({
      backupScript: script,
      snapshotsDir,
      sourceHome: home,
      timeoutMs: 120_000,
    }), { log: message => logs.push(message) })!
    try {
      await runner.run()
      const serie = JSON.parse(readFileSync(join(snapshotsDir, 'serie.json'), 'utf8')) as {
        lastKnownGood: string
        snapshots: { snapshotId: string; label: string }[]
      }
      expect(serie.snapshots).toHaveLength(1)
      expect(serie.snapshots[0]?.label).toBe(LABEL)
      const snapshotId = serie.lastKnownGood
      const manifest = JSON.parse(
        readFileSync(join(snapshotsDir, snapshotId, 'manifest.json'), 'utf8'),
      ) as { sourcePath: string; files: { path: string }[] }
      expect(manifest.sourcePath).toBe(home)
      expect(manifest.files.map(file => file.path)).toContain('sessions/drill.jsonl')
      expect(logs[0]).toContain('restore point verified')
    } finally {
      rmSync(root, { recursive: true, force: true })
    }
  }, 180_000)
})

describe('manual compaction guard', () => {
  it('aborts compactNow (the /compact engine call) without appending compaction events', async () => {
    const { agent, engine } = await loopHarness()
    await seedHistory(agent)
    const before = agent.session.snapshotEvents().map(event => event.seq)
    engine.guardFailure = new RestorePointError(
      'restore point failed: linhome-backup.ps1 failed with exit code 3: hash mismatch. '
      + 'Manual compaction was aborted and no compaction events were written.',
    )

    await expect(engine.compactNow(agent, SIGNAL)).rejects.toBeInstanceOf(RestorePointError)

    expect(engine.ensureCalls).toBe(1)
    expect(compactionEvents(agent.session)).toEqual([])
    expect(agent.session.snapshotEvents().map(event => event.seq)).toEqual(before)
  })

  it('aborts compactRegion (the compact_checkpoint tool call) without changing the surface', async () => {
    const { agent, engine } = await loopHarness()
    await seedHistory(agent)
    const surface = [...agent.session.surface.nodes]
    const before = agent.session.snapshotEvents().map(event => event.seq)
    engine.guardFailure = new RestorePointError(
      'restore point failed: linhome-backup.ps1 failed with exit code 1: storage failure. '
      + 'Manual compaction was aborted and no compaction events were written.',
    )

    await expect(engine.compactRegion(surface.at(-2)!, surface.at(-1)!, agent, SIGNAL))
      .rejects.toBeInstanceOf(RestorePointError)

    expect(engine.ensureCalls).toBe(1)
    expect(compactionEvents(agent.session)).toEqual([])
    expect(agent.session.snapshotEvents().map(event => event.seq)).toEqual(before)
    expect([...agent.session.surface.nodes]).toEqual(surface)
  })

  it('leaves automatic pressure policy outside the guard', async () => {
    const { agent, engine } = await loopHarness()
    await seedHistory(agent)

    await expect(engine.compactIfNeeded(agent, 'pressure', SIGNAL)).resolves.toBeNull()

    expect(engine.ensureCalls).toBe(0)
  })

  it('compacts normally after a failed restore point and leaves history usable', async () => {
    const { agent, engine } = await loopHarness()
    await seedHistory(agent)
    engine.guardFailure = new RestorePointError('restore point failed: script missing')

    await expect(engine.compactNow(agent, SIGNAL)).rejects.toBeInstanceOf(RestorePointError)
    engine.guardFailure = undefined

    await expect(engine.compactNow(agent, SIGNAL)).resolves.not.toBeNull()
    expect(engine.ensureCalls).toBe(2)
    expect(compactionEvents(agent.session).map(event => event.type))
      .toEqual(['compaction/start', 'compaction/summary', 'compaction/end'])
  })

  it('aborts the real /compact command before any compaction event is written', async () => {
    const { ctx, agent, engine } = await loopHarness()
    await ctx.plugin(CommandRuntime)
    await ctx.plugin(commandCompact)
    await seedHistory(agent)
    const before = agent.session.snapshotEvents().length
    engine.guardFailure = new RestorePointError(
      'restore point failed: linhome-backup.ps1 failed with exit code 4: refused. '
      + 'Manual compaction was aborted and no compaction events were written.',
    )

    await expect(ctx.commands.execute(agent, '/compact', [], SIGNAL))
      .rejects.toBeInstanceOf(RestorePointError)

    expect(engine.ensureCalls).toBe(1)
    expect(compactionEvents(agent.session)).toEqual([])
    // The command runtime still records its own log-only lifecycle pair; the
    // guard refuses before the compaction transaction appends anything.
    expect(agent.session.snapshotEvents().slice(before).map(event => event.type))
      .toEqual(['command/run', 'command/done'])
  })
})
