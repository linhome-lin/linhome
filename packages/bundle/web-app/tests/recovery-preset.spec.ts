/**
 * The shipped recovery preset: the degraded-installation fallback. It must
 * declare only base-plane host services, keep exactly one platform-gated shell
 * row, carry its operating instructions in the persona, and never replace the
 * deployment default. The Web composition test
 * (`apps/cli/tests/web-agent-presets.e2e.ts`) proves the full host mounts it;
 * this suite pins the declaration itself so a future row cannot quietly add an
 * optional dependency to the one preset meant to survive missing plugins.
 */
import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { fileURLToPath } from 'node:url'
import { loadOverlayPatches, composeEntries } from '@deepseek-ai/dsh-app-boot'
import { evaluate } from '@deepseek-ai/cordis-plugin-loader'
import { expect, it } from 'vitest'

const PRESET_FILE = fileURLToPath(new URL('../presets/recovery.patch.yml', import.meta.url))
const WEB_ROOT = fileURLToPath(new URL('..', import.meta.url))
const BASE_PATCH = fileURLToPath(new URL('../../base/cordis.patch.yml', import.meta.url))

/** One Loader row of the declaration, reduced to the fields these checks read. */
interface Row {
  id?: string
  name?: string
  disabled?: unknown
  config?: unknown
}

/** One `@deepseek-ai/dsh-agent-preset` declaration. */
interface Definition {
  id: string
  name?: string
  description?: string
  order?: number
  plugins: Row[]
}

/** The declared preset row, after the bundle patch layer applies. */
function preset(): Definition {
  const patches = loadOverlayPatches('recovery-preset', PRESET_FILE)
  const row = patches.flatMap(patch => patch.insert ?? []).find(entry => entry.id === 'preset-recovery')
  if (row === undefined) throw new Error('recovery.patch.yml declares no preset-recovery row')
  expect(row.name).toBe('@deepseek-ai/dsh-agent-preset')
  return row.config as Definition
}

/**
 * Effective disabled state of one row on a platform; a `!!js` expression
 * evaluates with a platform-scoped `process`, so both outcomes pin on any host.
 */
function disabledOn(row: Row, platform: 'win32' | 'linux'): boolean {
  const value = row.disabled
  if (value !== null && typeof value === 'object' && '__jsExpr' in value) {
    return Boolean(evaluate({ process: { platform } }, (value as { __jsExpr: string }).__jsExpr))
  }
  return value === true
}

it('declares exactly the base-plane rows, in a stable order', () => {
  const definition = preset()
  expect(definition.id).toBe('recovery')
  expect(definition.order).toBe(5)
  // A shipped preset that publishes no copy resolves through the client locale
  // dictionaries; recovery publishes its own English copy without touching
  // client code, so it lands in the roster's authored group.
  expect(definition.name).toEqual(expect.any(String))
  expect(definition.description).toEqual(expect.any(String))
  expect(definition.plugins.map(row => row.id)).toEqual(['persona', 'tool-bash', 'tool-pwsh', 'tool-fs', 'tool-jobs'])
  expect(definition.plugins.map(row => row.name)).toEqual([
    '@deepseek-ai/dsh-persona',
    '@deepseek-ai/dsh-tool-bash',
    '@deepseek-ai/dsh-tool-pwsh',
    '@deepseek-ai/dsh-tool-fs',
    '@deepseek-ai/dsh-tool-jobs',
  ])
})

it('mounts one shell for each platform and no other conditional row', () => {
  const plugins = new Map(preset().plugins.map(row => [row.id, row]))
  const bash = plugins.get('tool-bash')!
  const pwsh = plugins.get('tool-pwsh')!
  expect(disabledOn(bash, 'win32')).toBe(true)
  expect(disabledOn(bash, 'linux')).toBe(false)
  expect(disabledOn(pwsh, 'win32')).toBe(false)
  expect(disabledOn(pwsh, 'linux')).toBe(true)
  // No other row carries a platform or environment condition: the fallback's
  // row set must be the same on every host.
  for (const id of ['persona', 'tool-fs', 'tool-jobs']) {
    expect(plugins.get(id)!.disabled, `${id} must stay unconditional`).toBeUndefined()
  }
  // File access is explicit rather than inherited from a mutable default.
  expect(plugins.get('tool-fs')!.config).toEqual({ read: true, write: true, edit: true })
})

it('carries the recovery procedure and tool locations in the persona', () => {
  const persona = preset().plugins.find(row => row.id === 'persona')!
  const prefix = (persona.config as { prefix: string }).prefix
  for (const fact of ['linhome-backup.ps1', 'linhome-restore.ps1', 'DSH_HOME', 'RECOVERY.md', 'server']) {
    expect(prefix, `persona must name ${fact}`).toContain(fact)
  }
  // Correctability guidance rather than an open-ended role: the chat states
  // what it cannot do instead of implying the full Standard toolset.
  expect(prefix).toContain('no skills')
  expect(prefix).toContain('restore')
  // The prefix is rendered as a prompt section template; it declares no
  // placeholder the prompt registry would have to resolve.
  expect(prefix).not.toContain('{{')
})

it('is on the bundle patch list and never becomes the deployment default', () => {
  const manifest = JSON.parse(readFileSync(join(WEB_ROOT, 'package.json'), 'utf8')) as {
    files?: string[]
    dsh: { bundle: { patch: string[] } }
  }
  expect(manifest.dsh.bundle.patch).toContain('./presets/recovery.patch.yml')
  expect(manifest.files).toContain('presets/recovery.patch.yml')
  // Compose the shipped Web surface the way a profile boot does: the base host
  // patch, then the Web bundle's own layers in manifest order.
  const rows = composeEntries([
    loadOverlayPatches('recovery-preset', BASE_PATCH),
    ...manifest.dsh.bundle.patch.map(file => loadOverlayPatches('recovery-preset', join(WEB_ROOT, file))),
  ])
  expect(rows.filter(row => row.id === 'preset-recovery')).toHaveLength(1)
  const registry = rows.find(row => row.id === 'agent-preset-registry')
  expect(registry?.config).toEqual({ default: 'standard' })
})
