package journal

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Version is the tool version recorded in archives and printed by the CLI.
// 0.3.0 (M2) writes the current v4 first-class tool-role message shape:
// tool/result source.callId equals message.toolCallId.
// 0.4.0 (M3) writes the web-UI state layer: header agentPreset, model/selection,
// permission/preset + sandbox/mode + approval/policy, session/title, native
// request/header + request/context shapes, and the app's packed
// assistant/message stream runs (absolute epoch-ms times).
// 0.5.0 (M5) added the read-only living-memory attachment (no journal change).
// 0.6.0 (M6) writes the shipped v4 compaction sequence: compaction/start,
// compaction/summary, the compact-checkpoint surface replacement, and
// compaction/end (see docs/M6-COMPACTION.md).
// 0.7.0 (M7) added the native terminal UI (`lin tui`): same journal, same run
// loop, same durable rows; the TUI reads the committed event stream and adds no
// new durable shape (see docs/M7-TUI.md).
// 0.8.0 (M9) added the local-route context preflight (real /props window,
// /tokenize counting, ordered trimming, clean CONTEXT_PREFLIGHT failures), the
// model/selection backfill on resume, and the checkpoint-continuation framing
// and small-model tier warnings (see docs/M9-PREFLIGHT.md).
// 0.9.0 (M11) added staged (chunked map-reduce) compaction for regions larger
// than the local model window; the durable compaction rows are unchanged (see
// docs/M11-STAGED-COMPACTION.md).
// 0.10.0 (M12) added the local-runtime preflight (`lin local check`, fetch/start
// gating) and the registry compatibility metadata; no journal change (see
// docs/LOCAL-RUNTIME.md section 12).
// 0.11.0 (M13) added the read-only migration-readiness doctor (`lin doctor`):
// journal verification/inventory, memory/tool/schedule/subagent/config/credential
// inspection and readiness gates; no journal change (see docs/MIGRATION-PLAN.md).
// 0.12.0 (M15) added the distributed-line prototype (`lin node`): Ed25519 node
// identities, signed append-only per-author event logs, a single-active-writer
// lease with epochs and failover, signed checkpoints over v4 journals, and
// deterministic fork/fault detection; no v4 journal change (see
// docs/DISTRIBUTED-LINE.md).
// 0.13.0 (M17) adds Stage 1 of the distributed line: encrypted content
// replication bound to signed checkpoints (`lin node checkpoint --replicate`,
// `lin node content ...`) and threshold key backup/recovery (`lin node key ...`);
// no v4 journal change (see docs/M17-STAGE1.md).
// 0.14.0 (M18) adds the home/worker process boundary: a disposable untrusted
// worker (`lin worker run`) runs one allowlisted bounded task in a scrubbed
// environment and returns a hashed outbox; the home (`lin dispatch`) validates
// every file, enforces timeout/size budgets and kills the process tree, never
// writes worker output into memory/journals/keys, and can copy verified
// artifacts only into a reviewed inbox; no v4 journal change (see
// docs/M18-WORKER.md).
// 0.15.0 (M19) adds the minimal line board (`lin board`): one terminal screen
// with a status header (brain route/provider/model/balance, availability) and
// two panes ("Окно для тебя" notes, "Окно для меня" task/worklog/context/route)
// over one atomically written JSON state file; no database, no network call, no
// v4 journal change (see docs/M19-BOARD.md).
// 0.15.0 (M21, developed in parallel from M18) adds the Stage 3 adapter
// factory: curated episodes are sanitized into a train/holdout dataset
// (`lin adapters build-dataset`), a pinned Soup QLoRA profile is planned or run
// locally/on the laptop worker (`lin adapters train`), an M14-subset +
// identity/anchor exam with a holdout loss gate yields a fail-closed verdict
// (`lin adapters eval`), and only a PASS verdict can be promoted into an
// immutable versioned adapter store with rollback (`lin adapters
// promote|rollback`); no v4 journal change (see docs/M21-ADAPTER-FACTORY.md).
// 0.16.0 (M20) adds read-only live observation to the board (`lin board --live`,
// `lin board status --live`): it discovers/reads the newest (or a pinned) v4
// session journal under a home, derives route/title/activity/context/compaction/
// step/tool facts, and polls it by mtime without writing, locking or calling
// the network; the M19 state file stays authoritative for notes, availability,
// task, worklog and explicit overrides. No v4 journal change (see
// docs/M20-BOARD-LIVE.md).
// 0.17.0 (M22) adds the "Состояние Лина" (Lin state) social indicator to the
// board: an optional, additive `self` block in board-state.json (schemaVersion
// stays 1), `lin board self set|show|auto|clear` (explicit self-report over a
// heuristic auto suggestion derived from local metrics; staleness and source
// are shown, unknown stays unknown), and a compact "Лин: ..." TUI header line
// with a highlighted "! issue" line. No network/provider call, no v4 journal
// change, no database (see docs/M22-STATE-INDICATOR.md).
// 0.18.0 (M23) integrates the M21 adapter factory with the M19/M20/M22 board
// line on one branch: `lin adapters ...` and `lin board ...` (including
// `lin board self ...`) coexist, both feature sets keep their fences and
// safety gates, M21 manifests record the unified tool version, and the M22
// `self` block stays additive (schemaVersion 1); no v4 journal change (see
// docs/M23-INTEGRATION.md).
// 0.19.0 (M24) adds the adapter bank + deterministic router on top of the M21
// adapter factory: `lin adapters bank ...` (add/import, list, show, activate,
// deactivate, route, export, rollback, remove, verify, eval, status) keeps
// several eval-gated LoRA adapters for one frozen base with immutable artifact
// bundles, explicit task/session routing, a documented keyword heuristic, an
// append-only history/decision log and a runtime-config export hook. M21
// commands and the single-adapter index.json format are unchanged; no v4
// journal change (see docs/M24-ADAPTER-BANK.md).
// 0.20.0 (M25) adds the portable home: `lin home export|verify|import|
// continuity|status` builds a data-only, hash-verified bundle of the line's
// durable state (v4 journals, consistent living-memory snapshot, board state,
// identity anchors, adapter registry/pins/evidence, optional book list),
// verifies it, installs it on an empty/new home with backup+rollback, and
// checks data continuity (never subjective continuity). Secrets, medical files,
// credentials, DPAPI material and weight bytes are excluded; live-source reads
// are read-only and explicitly gated; no model/provider/network call is made.
// No v4 journal change (see docs/M25-PORTABLE-HOME.md).
// 0.21.0 (M26.0) adds the offline self-edit & continuity protocol tooling:
// `lin self state-note|observer|plan|checkpoint|drift|log|status` writes only
// under <home>/state/, keeps overtones out of logs and default drift output,
// hash-chains notes and the self-edit log (with an external anchor for
// `log verify`), and records plans/checkpoints/decisions; it has no weight
// editor, no model/provider/network call, no line start/stop and no approval of
// any self-edit. No v4 journal change (see docs/M26.0-OFFLINE.md).
const Version = "0.21.0"

// createdAtLayout matches the .NET round-trip ("o") format used by the
// PowerShell archiver for manifest.createdAt.
const createdAtLayout = "2006-01-02T15:04:05.0000000Z"

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func sha256File(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	hasher := sha256.New()
	if _, err := io.Copy(hasher, file); err != nil {
		return "", err
	}
	return hex.EncodeToString(hasher.Sum(nil)), nil
}

func int64ptr(value int64) *int64 { return &value }

// DetectEncoding derives the journal encoding from the file suffix, the same
// rule the PowerShell archiver uses.
func DetectEncoding(path string) (string, error) {
	name := strings.ToLower(filepath.Base(path))
	switch {
	case strings.HasSuffix(name, ".jsonl.zstd"):
		return EncodingZstd, nil
	case strings.HasSuffix(name, ".jsonl"):
		return EncodingNone, nil
	}
	return "", usagef("input is not a v4 session journal (expected *.jsonl or *.jsonl.zstd): %s", filepath.Base(path))
}

// FormatTimestamp renders an epoch-millisecond timestamp as RFC 3339 in UTC.
func FormatTimestamp(ms int64) string {
	return time.UnixMilli(ms).UTC().Format("2006-01-02T15:04:05.000Z")
}

// writeFileDurable writes a file and fsyncs it before returning.
func writeFileDurable(path string, data []byte, perm os.FileMode) error {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, perm)
	if err != nil {
		return err
	}
	if _, err := file.Write(data); err != nil {
		file.Close()
		return err
	}
	if err := file.Sync(); err != nil {
		file.Close()
		return err
	}
	return file.Close()
}

// copyFile copies src to a new file dst (which must not exist) and fsyncs it.
func copyFile(src, dst string) error {
	input, err := os.Open(src)
	if err != nil {
		return err
	}
	defer input.Close()
	output, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	if _, err := io.Copy(output, input); err != nil {
		output.Close()
		return err
	}
	if err := output.Sync(); err != nil {
		output.Close()
		return err
	}
	return output.Close()
}
