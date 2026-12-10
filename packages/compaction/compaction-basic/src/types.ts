/**
 * Configuration vocabulary for the replay-aware basic compaction backend.
 *
 * @module @deepseek-ai/dsh-compaction-basic/types
 */

declare module '@deepseek-ai/dsh-llm/types' {
  interface LlmRequestPurposeMap {
    'compaction': true
  }
}

import type { LlmCallConfig } from '@deepseek-ai/dsh-llm'

/** Policy fields shared by the default policy and exact model overrides. */
export interface CompactionPolicyConfig {
  /** Window fraction for pressure; capped at context window minus reserved output and `headroomTokens`. Defaults to `0.8`. */
  thresholdRatio?: number
  /** Additional pressure headroom beyond the routed output reservation. Non-negative integer; defaults to `65536`. */
  headroomTokens?: number
  /** Recent context retained as a fraction of context window minus reserved output tokens. Defaults to `0.16`. */
  retainRatio?: number
  /** Absolute recent-context budget; mutually exclusive with `retainRatio`. */
  retainTokens?: number
  /** Summary provider; set together with `summarizationModel`, or inherit the conversation target. */
  summarizationProvider?: string
  /** Summary model; set together with `summarizationProvider`, or inherit the conversation target. */
  summarizationModel?: string
  /** Provider generation cap for summarization. Defaults to the resolved `headroomTokens`; an explicit cap must be positive. */
  maxTokens?: number
  /** Extra attempts after the first compaction when pressure remains above threshold. Defaults to `1`. */
  compactionRetries?: number
  /** Maximum retries after canonical context overflow; `0` disables recovery. Defaults to `1`. */
  maxOverflowRetries?: number
}

/** Exact provider/model override merged over the default compaction policy. */
export interface ModelCompactPolicyConfig extends CompactionPolicyConfig {
  /** Registered provider route to match. */
  provider: string
  /** Exact routed model id to match within `provider`. */
  model: string
}

/**
 * Verified filesystem restore point taken before a manual compaction starts.
 *
 * The guard is provider-local: `/compact`, the model's `compact_now`/
 * `compact_checkpoint` tools, and the Compaction panel all reach
 * {@link BasicCompactionEngine.compactNow} or
 * {@link BasicCompactionEngine.compactRegion}, so one check in those methods
 * covers every manual path. Automatic pressure and overflow compaction is a
 * safety net and does not take a snapshot.
 */
export interface RestorePointConfig {
  /** Run a verified backup before every manual compaction. Defaults to `false`. */
  enabled?: boolean
  /** Absolute path to `linhome-backup.ps1`; discovered from the installation when omitted. */
  backupScript?: string
  /** Snapshot store; defaults to `<installation>/snapshots/linhome-recovery`. */
  snapshotsDir?: string
  /** Home copied into the snapshot; defaults to the live Harness home (`$DSH_HOME`, then `~/.dsh`). */
  sourceHome?: string
  /** Manifest label recorded by the script. Defaults to `pre-compaction`. */
  label?: string
  /** Snapshots the script keeps after success; `0` keeps every snapshot. Defaults to `0`. */
  keep?: number
  /** Maximum backup runtime in milliseconds. Defaults to `300000`. */
  timeoutMs?: number
  /** PowerShell executable; defaults to `powershell.exe`. */
  powershell?: string
}

/** Basic compaction configuration with an optional exact-target policy table. */
export interface BasicCompactionConfig extends CompactionPolicyConfig {
  /** Exact provider/model overrides; duplicate targets fail plugin load. */
  modelPolicies?: ModelCompactPolicyConfig[]
  /** Enable automatic step-boundary pressure and overflow-recovery listeners. Defaults to `true`. */
  auto?: boolean
  /** Verified restore point required before each manual compaction. */
  restorePoint?: RestorePointConfig
}

/** Exactly one validated retention form. */
export type ResolvedRetention =
  | { readonly retainRatio: number; readonly retainTokens?: never }
  | { readonly retainRatio?: never; readonly retainTokens: number }

/** Validated policy fields shared before and after exact-target matching. */
interface ResolvedPolicyFields {
  readonly thresholdRatio: number
  readonly headroomTokens: number
  readonly summarizationProvider: string
  readonly summarizationModel: string
  readonly maxTokens: number
  readonly compactionRetries: number
  readonly maxOverflowRetries: number
}

/** Validated immutable restore-point configuration. */
export interface ResolvedRestorePoint {
  readonly enabled: boolean
  readonly backupScript?: string
  readonly snapshotsDir?: string
  readonly sourceHome?: string
  readonly label: string
  readonly keep: number
  readonly timeoutMs: number
  readonly powershell?: string
}

/** Validated immutable config whose target-specific defaults remain unresolved. */
export type ResolvedConfig = ResolvedPolicyFields & ResolvedRetention & {
  readonly modelPolicies: readonly Readonly<ModelCompactPolicyConfig>[]
  readonly auto: boolean
  readonly restorePoint: ResolvedRestorePoint
}

/** Fully merged policy for one routed conversation target, before capacity scaling. */
export type ResolvedTargetPolicy = ResolvedPolicyFields & ResolvedRetention & {
  readonly target: Pick<LlmCallConfig, 'provider' | 'model'>
}

/** One routed model's concrete pressure and retention budget. */
export type ResolvedCompactSpec = Omit<ResolvedTargetPolicy, 'retainRatio' | 'retainTokens' | 'headroomTokens'> & {
  /** Adapter-declared full window; token budgets below exclude reserved output tokens. */
  readonly contextWindow: number
  readonly thresholdTokens: number
  readonly retainTokens: number
}
