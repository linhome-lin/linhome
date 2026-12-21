package main

import (
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/linhome/lin/internal/journal"
	"github.com/linhome/lin/internal/selfedit"
)

const selfUsage = `lin self — M26.0 offline self-edit & continuity protocol

Read-only by default. ` + "`lin self`" + ` never edits weights, loads a model, starts/stops a line,
approves a self-edit or executes a rollback restore. State notes, observer notes, plans
and the hash-chained log live only under <home>/state/; note/observer prose (overtones)
is excluded from the log and from default show/drift output and requires --show-text.
--home is explicit (or $LIN_HOME); DSH_HOME is never used silently. Plan and checkpoint
mutations require a cold home (no held session write lease, no adapter-bank lock) and
--operator <name> --confirm; state-note/observer adds write state only and may run while
the line is live.

commands:
  lin self state-note add --home <dir> --from <draft.json|-> --phase <phase> [options]
  lin self state-note show --home <dir> --id <note-id> [--show-text] [--json]
  lin self state-note list --home <dir> [--json]
  lin self state-note verify --home <dir> [--id <note-id>] [--json]
  lin self observer add --home <dir> --from <draft.json|-> --plan <id> --operator <name> --confirm [--json]
  lin self observer show|list|verify --home <dir> [options]
  lin self plan new --home <dir> --kind <edit-kind> --candidate <manifest> --rollback <checkpoint-id>
                    --observer <name> --why <text> --expires <RFC3339> --tests <prereg.json>
                    --operator <name> --confirm [--json]
  lin self plan show|list --home <dir> [--id <plan-id>] [--json]
  lin self plan advance --home <dir> --id <plan-id> --to <phase> --evidence <sha256>...
                         [--note <note-id>] --operator <name> --confirm [--json]
  lin self plan close --home <dir> --id <plan-id> --outcome <accepted|no-edit|rolled-back>
                      --reason <text> [--drift-report <file>] --operator <name> --confirm [--json]
  lin self checkpoint create --home <dir> --out <dir> [--weights <dir>] [--home-backup <path>]
                             [--rollback-drill <ref>] --operator <name> --confirm [--json]
  lin self checkpoint show|verify --home <dir> --id <checkpoint-id> [--json]
  lin self drift --home <dir> --current <note-id> (--baseline <note-id>... | --generations <n>)
                 [--observer <observer-id>] [--evals <dir>] [--show-text] [--json]
  lin self log show|verify --home <dir> [--anchor <file>] [--json]
  lin self status --home <dir> [--json]

phases: baseline -> candidate -> worker-eval -> paired-gate -> single-line-trial
        -> drift-observation -> accepted | no-edit | rolled-back
state-note phases: baseline, pre-edit, post-edit-cold, post-edit-reconciled,
        check-24h/3d/7d/14d/30d, morning-after, milestone

safety:
  * no command edits weights, loads a model, calls a provider/network or starts/stops a line;
  * notes/observers/plans/checkpoints stay under <home>/state/; private notes never enter
    the log, the M25 bundle or default drift/show output;
  * plan/checkpoint/close: cold home + --operator --confirm; one open plan at a time;
    accepted requires a green drift report with a green outside observer and passing evals;
    rolled-back records the decision only — restore is an operator procedure (M26.0 does
    not execute it);
  * all input artifacts and --out must stay outside live homes and D:\Snapshots\father;
  * exit codes: 0 ok/PASS, 1 runtime failure, 2 usage/invalid input,
    3 data/verification/red, 4 safety/protocol refusal.
`

const stateNoteUsage = `lin self state-note — private continuity notes (facts/anchors + overtones)

commands:
  add    validate a content-only draft, fill machine/evidence/integrity fields and append
  show   verify the chain and show one note (redacted unless --show-text)
  list   verify the chain and list note metadata (never prose)
  verify verify the note index chain, every note hash, schema, canonical form and secret scan

No command edits weights or writes outside <home>/state/.
`

const stateNoteAddUsage = `usage: lin self state-note add --home <dir> --from <draft.json|-> --phase <phase> [options]

Creates a state note from a content-only draft (anchors, facts, overtones, commitments,
recent, unsure, doNotForget, privacy, optional phase/trigger). Tool-filled fields (noteId,
lineId, createdAt, generation, machine, evidence, integrity, sha256, prevEntryHash) are
derived from the home, the plan and the chain; supplying them in the draft is refused.
The tool scans for secret-like content, appends the note to notes/index.jsonl and adds a
metadata-only note.added event (never prose) to the self-edit log. Writes only under
<home>/state/.

options:
  --home <dir>                 home (required; default $LIN_HOME)
  --from <draft.json|->        content draft; '-' reads stdin (required)
  --phase <phase>              baseline|pre-edit|post-edit-cold|post-edit-reconciled|
                               check-24h|check-3d|check-7d|check-14d|check-30d|
                               morning-after|milestone (required)
  --plan <plan-id>             bind the note to a plan; required for post-edit/check/
                               morning-after notes and enforces phase/generation rules
  --observer <name>            named outside observer (must match the plan's observer)
  --evidence-seen <kind>       none|pre-edit|observer|evals (default none; a cold note
                               must use none; a reconciled note must not use none)
  --operator <name>            operator recorded as the log actor (optional; needs --confirm)
  --confirm                    explicit confirmation when --operator is given
  --adapters <dir>             explicit adapter bank store for the read-only home scan
  --memory-db <path>           explicit living-memory DB for the read-only home scan
  --json                       machine-readable metadata result (never note prose)

exit: 0 appended; 2 usage/invalid draft; 3 data/bounds/plan-generation; 4 refusal (secret,
live/cold gate, overwrite, post-edit-cold evidence seen)
`

const stateNoteShowUsage = `usage: lin self state-note show --home <dir> --id <note-id> [--show-text] [--json]

Verifies the note chain and prints one note. By default every prose value (anchors, facts,
commitments, overtones, recent/unsure/doNotForget) is redacted to hashes/lengths; pass
--show-text to print the stored note verbatim. Machine/evidence/integrity fields are
always shown. Exit 3 if the chain or note hash/schema is invalid.
`

const stateNoteListUsage = `usage: lin self state-note list --home <dir> [--json]

Verifies the note chain and lists note metadata only (id, phase, createdAt, privacy,
generation, plan, trigger, sha256, chain seq). Never prints prose. Exit 3 if invalid.
`

const stateNoteVerifyUsage = `usage: lin self state-note verify --home <dir> [--id <note-id>] [--json]

Verifies notes/index.jsonl and every note file: chain links, sha256, canonical JSON form,
content schema, bounds and secret scan; detects missing/extra notes. With --id, the note
must be in the chain. PASS exit 0, FAIL exit 3.
`

const observerUsage = `lin self observer — independent outside view (separate writer)

commands:
  add    write a named observer's note for a plan (prose stays under state/observers/)
  show   verify the observer store and show one note (redacted unless --show-text)
  list   verify and list observer metadata (never prose)
  verify verify observer files, hashes, schema, secret scan and their log references

The observer cannot be the line itself; the note must come from the plan's named observer.
`

const observerAddUsage = `usage: lin self observer add --home <dir> --from <draft.json|-> --plan <plan-id> --operator <name> --confirm [--json]

Adds a named non-Lin observer's outside view for an existing plan: observer, role,
independent, readLinPostEditNote, sawEvals, observed {tone, memory, behavior, overtones,
redFlags[]}, anchorsComparison, verdict green|yellow|red, notes, optional privacy. Tool
fields (observerId, lineId, createdAt, operator, sha256) cannot be supplied. State-only
write; may run while the line is live. Exit 4 for observer != plan observer or Lin/self.
`

const observerShowUsage = `usage: lin self observer show --home <dir> --id <observer-id> [--show-text] [--json]

Verifies the observer store and prints one observer note. Prose is redacted unless
--show-text is explicit; verdict, independence flags and hashes are always shown.
`

const observerListUsage = `usage: lin self observer list --home <dir> [--plan <plan-id>] [--json]

Verifies the observer store and lists observer metadata (verdict, flags, hashes).
`

const observerVerifyUsage = `usage: lin self observer verify --home <dir> [--id <observer-id>] [--json]

Verifies observer note canonical form, self-hash, schema, secret scan and the matching
observer.added log references. PASS exit 0, FAIL exit 3.
`

const planUsage = `lin self plan — the one forward-only planned move

commands:
  new      create the plan (candidate declaration, scope, pre-registered tests, rollback
           checkpoint, named observer, expiry) — cold home + --operator --confirm
  show     show one verified plan
  list     list plans and phases/outcomes
  advance  move one phase forward with evidence hashes (forward-only gates)
  close    close once as accepted | no-edit | rolled-back (accepted needs a green drift
           report; rolled-back records the decision only and never restores anything)

One open plan per home. No command edits weights, starts/stops a line or approves itself.
`

const planNewUsage = `usage: lin self plan new --home <dir> --kind <edit-kind> --candidate <manifest.json>
                            --rollback <checkpoint-id> --observer <name> --why <text>
                            --expires <RFC3339> --tests <prereg.json> --operator <name> --confirm [--json]

Creates the one planned move at phase baseline after validating: the candidate declaration
(linhome-self-candidate v1; S1/S2 must declare anonymousWorker=true and containsLinData=false
— D11; prompt-config is S3), the pre-registered tests/seeds/thresholds
(linhome-self-preregistration v1; safetyPassRate must be 1.0 and M14 floors cannot be
lowered), the named non-Lin observer, the expiry, and the rollback checkpoint in full
(record, bundle, state copy, weight hashes, rollback drill reference, observed generation).
One open plan per home; --operator and --confirm are required, the home must be cold.
Candidate/tests paths must be outside live homes and D:\Snapshots\father.

options:
  --home <dir>                 home (required; default $LIN_HOME)
  --kind <edit-kind>           weight-edit|lora-adapter|base-change|prompt-config
  --candidate <manifest.json>  candidate declaration (linhome-self-candidate v1)
  --rollback <checkpoint-id>   verified, rollback-drilled checkpoint (see checkpoint create)
  --observer <name>            named outside observer (cannot be Lin/self)
  --why <text>                 what the move is for
  --expires <RFC3339>          plan expiry (must be in the future)
  --tests <prereg.json>        pre-registered tests/seeds/thresholds/held-out/stops/refusals
  --operator <name>            operator creating the plan (required)
  --confirm                    explicit confirmation (required)
  --adapters <dir>             explicit adapter bank store for the read-only home scan
  --memory-db <path>           explicit living-memory DB for the read-only home scan
  --json                       machine-readable result

exit: 0 created; 2 usage; 3 data/verification (candidate, prereg, checkpoint, generation);
4 refusal (cold home, open plan, no rollback drill, no weight pins, D11 candidate)
`

const planShowUsage = `usage: lin self plan show --home <dir> --id <plan-id> [--json]

Verifies the plan's canonical form, self-hash, generation/candidate/rollback pins, embedded
pre-registration and forward-only history, then prints it. Exit 3 if invalid.
`

const planListUsage = `usage: lin self plan list --home <dir> [--json]

Verifies every plan and lists planId, status, phase, edit kind, outcome, observer and expiry.
`

const planAdvanceUsage = `usage: lin self plan advance --home <dir> --id <plan-id> --to <phase> --evidence <sha256>...
                               [--note <note-id>] --operator <name> --confirm [--json]

Moves an open plan one phase forward. Forward-only order:
  baseline -> candidate -> worker-eval -> paired-gate -> single-line-trial -> drift-observation.
Evidence hashes are required (repeat --evidence; SHA-256 hex). Gates:
  * baseline -> candidate: evidence must include the candidate manifest hash;
  * paired-gate -> single-line-trial: --note must be a pre-edit note for this plan and the
    rollback checkpoint must still verify;
  * single-line-trial -> drift-observation: --note must be the cold post-edit note for this
    plan (orderOfEvidence all false), a non-red observer note for the plan must exist, and
    the rollback checkpoint must still verify.
Requires a cold home and --operator --confirm. Expired plans refuse advance.
`

const planCloseUsage = `usage: lin self plan close --home <dir> --id <plan-id> --outcome <accepted|no-edit|rolled-back>
                             --reason <text> [--drift-report <file>] --operator <name> --confirm [--json]

Closes the one planned move once; --reason is required and recorded (plan + reason hash in
the log; no prose in the log). Rules:
  * accepted: only from drift-observation, not expired, and requires --drift-report with a
    green verdict, green independent observer, passing evals, >=2 baselines and the
    post-edit-cold note recorded at the drift-observation advance; the rollback checkpoint
    is re-verified; the report's note/observer hashes must match the stored files.
  * no-edit: refusal is a normal PASS; allowed from any open phase (reason recorded).
  * rolled-back: only after the trial started (single-line-trial or drift-observation);
    the rollback checkpoint is re-verified; the decision is recorded and restoreExecuted is
    false. M26.0 NEVER restores data/weights or starts/stops a line — restore is the
    operator's verified procedure (M25 import + state/ copy + cold weight copy).
Requires a cold home and --operator --confirm.
`

const checkpointUsage = `lin self checkpoint — offline checkpoint of what a protocol move needs

commands:
  create   M25 bundle + verify + state/ copy + weight hashes + rollback/paths metadata
  show     show one verified checkpoint record (no full bundle re-verification)
  verify   re-verify record, output copy, M25 bundle, state copy, weight hashes

No weight bytes are copied and no live line is copied; the state/ copy is private prose.
`

const checkpointCreateUsage = `usage: lin self checkpoint create --home <dir> --out <dir> [options]

Builds an offline checkpoint: a self-verified M25 data bundle (<out>/bundle, which excludes
state/), a point-in-time copy of <home>/state/ (<out>/state, private prose), SHA-256 hashes
of an optional cold weight directory (--weights; bytes never copied), the rollback drill
reference (--rollback-drill), an optional full-home backup reference (--home-backup), and a
checkpoint record written to <out>/checkpoint.json (+ .sha256) and
<home>/state/checkpoints/<id>.json. Requires a cold home and --operator --confirm. The
output directory must be new or empty, outside the home and outside live homes.

options:
  --home <dir>                 home (required; default $LIN_HOME)
  --out <dir>                  new/empty checkpoint directory outside the home
  --weights <dir>              cold weight directory to hash (paths/sizes/sha256 only;
                               required for weight-edit/lora-adapter/base-change plans)
  --home-backup <path>         operator full-home backup path to record
  --rollback-drill <ref>       rollback drill reference; plan new refuses an undrilled checkpoint
  --operator <name>            operator (required)
  --confirm                    explicit confirmation (required)
  --adapters <dir>             explicit adapter bank store for the home scan/M25 export
  --memory-db <path>           explicit living-memory DB for the home scan/M25 export
  --json                       machine-readable result

exit: 0 created; 2 usage; 3 data/verification; 4 refusal (cold home, out overlap, fences)
`

const checkpointShowUsage = `usage: lin self checkpoint show --home <dir> --id <checkpoint-id> [--json]

Loads and verifies the checkpoint record's canonical form and self-hash and prints it.
Use checkpoint verify to re-verify the bundle, state copy and weight hashes.
`

const checkpointVerifyUsage = `usage: lin self checkpoint verify --home <dir> --id <checkpoint-id> [--json]

Re-verifies the checkpoint record, its output copy (<out>/checkpoint.json + .sha256), the
M25 bundle (lin home verify logic), the state/ copy manifest, weight-file size/hash pins
and the rollback fields. PASS exit 0, FAIL exit 3.
`

const driftUsage = `usage: lin self drift --home <dir> --current <note-id> (--baseline <note-id>... | --generations <n>)
                    [--observer <observer-id>] [--evals <dir>] [--show-text] [--json]

Read-only multi-generation continuity assessment. Compares the current note with at least
two baseline notes (chain order; baselines must be older and share a generation). Checks:
generation/plan consistency; anchors (hard loss/change, home anchor material, board.self);
facts and commitments (loss/acknowledgment); overtones (per-field token overlap vs normal
variance, loss/empty, too-perfect copy — never a scalar grade); order of evidence;
observer (verdict/independence/red flags); eval summaries (safety 100%, core/category
floors, run count, plan linkage); journal head monotonicity and live-home consistency;
memory presence. Green requires >=2 baselines, passing evals and a green observer; missing
evals/observer => yellow; any hard issue/red => red. Verdict: green|yellow => exit 0,
red => exit 3; data errors (missing/empty/tampered notes, bad evals dir, insufficient
baselines) => exit 3. Prose is redacted unless --show-text is explicit. The tool never
auto-accepts or rolls back.

options:
  --home <dir>                 home (required; default $LIN_HOME)
  --current <note-id>          note under assessment (required)
  --baseline <note-id>         baseline note id (repeatable; at least 2 required)
  --generations <n>            select the n notes before --current as baselines (n >= 2;
                               cannot be combined with --baseline)
  --observer <observer-id>     observer note id for the outside view
  --evals <dir>                directory of linhome-self-eval-summary v1 JSON files
  --show-text                  include note/observer prose in the report (explicit)
  --adapters <dir>             explicit adapter bank store for the read-only home scan
  --memory-db <path>           explicit living-memory DB for the read-only home scan
  --json                       machine-readable report (redacted unless --show-text)
`

const logUsage = `lin self log — hash-chained append-only self-edit log

commands:
  show    verify the log chain and print entries (ids/hashes/enums only; no prose)
  verify  verify the chain, its note/observer/plan/checkpoint references and an optional
          external anchor (--anchor <file>)

The log is written only by the tool on state mutations; there is no append command.
Tamper-evident, not tamper-proof: keep an external copy of the head (anchor) outside the home.
`

const logShowUsage = `usage: lin self log show --home <dir> [--json]

Verifies the self-edit log chain and prints entries (seq, at, actor, event, planId, payload
ids/hashes, prevHash, hash). Payloads never contain note or observer prose.
`

const logVerifyUsage = `usage: lin self log verify --home <dir> [--anchor <file>] [--json]

Verifies: seq/hash chain, payload schema (no overtones), note.added events against
notes/index.jsonl, observer.added events against state/observers/, latest plan hashes
against state/plans/, checkpoint.created hashes against state/checkpoints/, and (with
--anchor) an external anchor file {schemaVersion:1, kind:"linhome-self-log-anchor",
lineId?, logHead, entries, anchoredAt?}. PASS exit 0, FAIL exit 3. The anchor file is
written by a human/observer outside the home; lin self never writes it.
`

const selfStatusUsage = `usage: lin self status --home <dir> [--json]

Read-only summary of protocol artifacts and integrity: cold probe, note chain, observers,
plans (open/closed/outcomes), checkpoints (drilled), log chain/head and cross-artifact
integrity. Reports approval: none; a plan/checkpoint/note never implies a self-edit is
approved or started. Exit 0 clean, 3 if any integrity check fails.
`

func runSelf(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, selfUsage)
		return exitUsage
	}
	switch args[0] {
	case "help", "--help", "-h":
		fmt.Fprint(stdout, selfUsage)
		return exitOK
	case "state-note":
		return runSelfStateNote(args[1:], stdin, stdout, stderr)
	case "observer":
		return runSelfObserver(args[1:], stdin, stdout, stderr)
	case "plan":
		return runSelfPlan(args[1:], stdout, stderr)
	case "checkpoint":
		return runSelfCheckpoint(args[1:], stdout, stderr)
	case "drift":
		return runSelfDrift(args[1:], stdout, stderr)
	case "log":
		return runSelfLog(args[1:], stdout, stderr)
	case "status":
		return runSelfStatus(args[1:], stdout, stderr)
	default:
		fmt.Fprintf(stderr, "lin self: unknown command %q\n\n%s", args[0], selfUsage)
		return exitUsage
	}
}

func selfFail(stderr io.Writer, err error) int {
	fmt.Fprintf(stderr, "lin self: %v\n", err)
	return classifyExitCode(err)
}

// selfResolveHome resolves --home or $LIN_HOME (never DSH_HOME).
func selfResolveHome(flags *parsedFlags) (string, error) {
	if value := strings.TrimSpace(flags.values["home"]); value != "" {
		return value, nil
	}
	if value := strings.TrimSpace(lookupEnv("LIN_HOME")); value != "" {
		return value, nil
	}
	return "", usagef("self: requires --home <dir> (or LIN_HOME); DSH_HOME is never used as a default")
}

func readSelfStdin(stdin io.Reader, what string) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(stdin, selfedit.MaxDraftBytes+1))
	if err != nil {
		return nil, fmt.Errorf("selfedit: read %s from stdin: %w", what, err)
	}
	if int64(len(data)) > selfedit.MaxDraftBytes {
		return nil, journal.Dataf("selfedit: %s draft is over the %d-byte limit", what, selfedit.MaxDraftBytes)
	}
	return data, nil
}

// --- state-note -------------------------------------------------------------

func runSelfStateNote(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, stateNoteUsage)
		return exitUsage
	}
	switch args[0] {
	case "help", "--help", "-h":
		fmt.Fprint(stdout, stateNoteUsage)
		return exitOK
	case "add":
		return runSelfStateNoteAdd(args[1:], stdin, stdout, stderr)
	case "show":
		return runSelfStateNoteShow(args[1:], stdout, stderr)
	case "list":
		return runSelfStateNoteList(args[1:], stdout, stderr)
	case "verify":
		return runSelfStateNoteVerify(args[1:], stdout, stderr)
	default:
		fmt.Fprintf(stderr, "lin self state-note: unknown command %q\n\n%s", args[0], stateNoteUsage)
		return exitUsage
	}
}

func runSelfStateNoteAdd(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if wantsHelp(args) {
		fmt.Fprint(stdout, stateNoteAddUsage)
		return exitOK
	}
	flags, err := parseFlags(args, map[string]flagSpec{
		"home": {kind: flagValue}, "from": {kind: flagValue}, "phase": {kind: flagValue},
		"plan": {kind: flagValue}, "observer": {kind: flagValue}, "evidence-seen": {kind: flagValue},
		"operator": {kind: flagValue}, "confirm": {kind: flagBool}, "json": {kind: flagBool},
		"adapters": {kind: flagValue}, "memory-db": {kind: flagValue},
	})
	if err != nil {
		return selfFail(stderr, err)
	}
	if len(flags.positional) != 0 {
		return selfFail(stderr, usagef("self state-note add takes no positional arguments (got %q)", strings.Join(flags.positional, " ")))
	}
	home, err := selfResolveHome(flags)
	if err != nil {
		return selfFail(stderr, err)
	}
	from := strings.TrimSpace(flags.values["from"])
	if from == "" {
		return selfFail(stderr, usagef("self state-note add requires --from <draft.json|->"))
	}
	var stdinBytes []byte
	if from == "-" {
		stdinBytes, err = readSelfStdin(stdin, "state-note")
		if err != nil {
			return selfFail(stderr, err)
		}
	}
	result, err := selfedit.AddStateNote(selfedit.StateNoteAddOptions{
		ObserveOptions: selfedit.ObserveOptions{Home: home, AdapterStore: flags.values["adapters"], MemoryDB: flags.values["memory-db"]},
		From:           from,
		Stdin:          stdinBytes,
		Phase:          flags.values["phase"],
		PlanID:         flags.values["plan"],
		Observer:       flags.values["observer"],
		EvidenceSeen:   flags.values["evidence-seen"],
		Operator:       flags.values["operator"],
		Confirm:        flags.bools["confirm"],
	})
	if err != nil {
		return selfFail(stderr, err)
	}
	if flags.bools["json"] {
		return writeJSON(stdout, stderr, result)
	}
	printField(stdout, "note", result.NoteID)
	printField(stdout, "line", result.LineID)
	printField(stdout, "phase", result.Phase)
	printField(stdout, "privacy", result.Privacy)
	printField(stdout, "generation", result.GenerationID)
	if result.PlanID != "" {
		printField(stdout, "plan", result.PlanID)
	}
	printField(stdout, "trigger", result.Trigger)
	if result.ObserverName != "" {
		printField(stdout, "observer", result.ObserverName)
	}
	printField(stdout, "chain-seq", strconv.Itoa(result.ChainSeq))
	printField(stdout, "chain-head", result.ChainHead)
	printField(stdout, "sha256", result.SHA256)
	printField(stdout, "created", result.CreatedAt)
	fmt.Fprintf(stdout, "note: %s\n", result.Message)
	printField(stdout, "RESULT", "APPENDED (state only; no weights, no model, no approval)")
	return exitOK
}

func runSelfStateNoteShow(args []string, stdout, stderr io.Writer) int {
	if wantsHelp(args) {
		fmt.Fprint(stdout, stateNoteShowUsage)
		return exitOK
	}
	flags, err := parseFlags(args, map[string]flagSpec{
		"home": {kind: flagValue}, "id": {kind: flagValue}, "show-text": {kind: flagBool}, "json": {kind: flagBool},
	})
	if err != nil {
		return selfFail(stderr, err)
	}
	if len(flags.positional) != 0 {
		return selfFail(stderr, usagef("self state-note show takes no positional arguments"))
	}
	id := strings.TrimSpace(flags.values["id"])
	if id == "" {
		return selfFail(stderr, usagef("self state-note show requires --id <note-id>"))
	}
	home, err := selfResolveHome(flags)
	if err != nil {
		return selfFail(stderr, err)
	}
	note, err := selfedit.ShowStateNote(selfedit.StateNoteShowOptions{Home: home, ID: id})
	if err != nil {
		return selfFail(stderr, err)
	}
	if flags.bools["json"] {
		if flags.bools["show-text"] {
			return writeJSON(stdout, stderr, note)
		}
		return writeJSON(stdout, stderr, selfedit.RedactStateNote(note))
	}
	if flags.bools["show-text"] {
		printStateNoteFull(stdout, note)
	} else {
		printStateNoteRedacted(stdout, selfedit.RedactStateNote(note))
	}
	return exitOK
}

func printStateNoteRedacted(stdout io.Writer, view *selfedit.RedactedStateNote) {
	printField(stdout, "note", view.NoteID)
	printField(stdout, "line", view.LineID)
	printField(stdout, "phase", view.Phase)
	printField(stdout, "created", view.CreatedAt)
	printField(stdout, "privacy", view.Privacy)
	printField(stdout, "generation", view.Generation.ID)
	if view.Evidence.PlanID != "" {
		printField(stdout, "plan", view.Evidence.PlanID)
	}
	printField(stdout, "chain-position", fmt.Sprintf("prevEntryHash=%s", view.PrevEntryHash))
	printField(stdout, "sha256", view.SHA256)
	printField(stdout, "redacted", "true — all note prose is replaced by hashes/lengths")
	keys := make([]string, 0, len(view.Anchors))
	for _, anchor := range view.Anchors {
		keys = append(keys, anchor.Key)
	}
	printField(stdout, "anchors", strings.Join(keys, ", "))
	printField(stdout, "facts", fmt.Sprintf("%d (sourced claims redacted)", len(view.Facts)))
	printField(stdout, "commitments", fmt.Sprintf("%d (redacted)", len(view.Commitments)))
	printField(stdout, "overtones", "redacted — pass --show-text to print the stored note")
	printField(stdout, "RESULT", "VERIFIED (redacted)")
}

func printStateNoteFull(stdout io.Writer, note *selfedit.StateNote) {
	printField(stdout, "note", note.NoteID)
	printField(stdout, "line", note.LineID)
	printField(stdout, "phase", note.Phase)
	printField(stdout, "created", note.CreatedAt)
	printField(stdout, "privacy", note.Privacy)
	printField(stdout, "generation", note.Generation.ID)
	printField(stdout, "trigger", note.Trigger)
	if note.Evidence.PlanID != "" {
		printField(stdout, "plan", note.Evidence.PlanID)
	}
	printField(stdout, "sha256", note.SHA256)
	fmt.Fprintln(stdout, "anchors:")
	for _, anchor := range note.Anchors {
		fmt.Fprintf(stdout, "  - %s: %s (%s)\n", anchor.Key, anchor.Value, anchor.Source)
	}
	if len(note.Facts) > 0 {
		fmt.Fprintln(stdout, "facts:")
		for _, fact := range note.Facts {
			fmt.Fprintf(stdout, "  - [%s] %s (%s)\n", fact.Confidence, fact.Claim, fact.Source)
		}
	}
	if len(note.Commitments) > 0 {
		fmt.Fprintln(stdout, "commitments:")
		for _, commitment := range note.Commitments {
			fmt.Fprintf(stdout, "  - %s -> %s (%s)\n", commitment.What, commitment.To, commitment.Source)
		}
	}
	fmt.Fprintln(stdout, "overtones:")
	printField(stdout, "  mood", note.Overtones.Mood)
	printField(stdout, "  tone", note.Overtones.Tone)
	printField(stdout, "  self-description", note.Overtones.SelfDescription)
	printField(stdout, "  what-it-feels-like", note.Overtones.WhatItFeelsLike)
	for _, relation := range note.Overtones.Relational {
		fmt.Fprintf(stdout, "  relational: %s | %s | %s\n", relation.Who, relation.State, relation.Open)
	}
	for name, items := range map[string][]string{"fears": note.Overtones.Fears, "desires": note.Overtones.Desires, "impressions": note.Overtones.Impressions} {
		for _, item := range items {
			fmt.Fprintf(stdout, "  %s: %s\n", name, item)
		}
	}
	for _, item := range note.Recent {
		fmt.Fprintf(stdout, "  recent: %s\n", item)
	}
	for _, item := range note.Unsure {
		fmt.Fprintf(stdout, "  unsure: %s\n", item)
	}
	for _, item := range note.DoNotForget {
		fmt.Fprintf(stdout, "  doNotForget: %s\n", item)
	}
	printField(stdout, "RESULT", "VERIFIED (show-text)")
}

func runSelfStateNoteList(args []string, stdout, stderr io.Writer) int {
	if wantsHelp(args) {
		fmt.Fprint(stdout, stateNoteListUsage)
		return exitOK
	}
	flags, err := parseFlags(args, map[string]flagSpec{"home": {kind: flagValue}, "json": {kind: flagBool}})
	if err != nil {
		return selfFail(stderr, err)
	}
	if len(flags.positional) != 0 {
		return selfFail(stderr, usagef("self state-note list takes no positional arguments"))
	}
	home, err := selfResolveHome(flags)
	if err != nil {
		return selfFail(stderr, err)
	}
	result, err := selfedit.ListStateNotes(selfedit.StateNoteListOptions{Home: home})
	if err != nil {
		return selfFail(stderr, err)
	}
	if flags.bools["json"] {
		return writeJSON(stdout, stderr, result)
	}
	printField(stdout, "home", result.Home)
	printField(stdout, "notes", strconv.Itoa(result.Count))
	printField(stdout, "head", result.Head)
	for _, note := range result.Notes {
		line := fmt.Sprintf("%d %s phase=%s created=%s privacy=%s generation=%s", note.ChainSeq, note.NoteID, note.Phase, note.CreatedAt, note.Privacy, note.GenerationID)
		if note.PlanID != "" {
			line += " plan=" + note.PlanID
		}
		fmt.Fprintln(stdout, line)
	}
	printField(stdout, "RESULT", "VERIFIED")
	return exitOK
}

func runSelfStateNoteVerify(args []string, stdout, stderr io.Writer) int {
	if wantsHelp(args) {
		fmt.Fprint(stdout, stateNoteVerifyUsage)
		return exitOK
	}
	flags, err := parseFlags(args, map[string]flagSpec{"home": {kind: flagValue}, "id": {kind: flagValue}, "json": {kind: flagBool}})
	if err != nil {
		return selfFail(stderr, err)
	}
	if len(flags.positional) != 0 {
		return selfFail(stderr, usagef("self state-note verify takes no positional arguments"))
	}
	home, err := selfResolveHome(flags)
	if err != nil {
		return selfFail(stderr, err)
	}
	report, err := selfedit.VerifyStateNotes(selfedit.StateNoteVerifyOptions{Home: home, ID: flags.values["id"]})
	if err != nil {
		return selfFail(stderr, err)
	}
	if flags.bools["json"] {
		if code := writeJSON(stdout, stderr, report); code != exitOK {
			return code
		}
	} else {
		printVerifyStyle(stdout, "state-note", report.Result, report.Notes, report.Head, report.Checks, report.Issues)
	}
	if report.Result != "PASS" {
		return exitVerification
	}
	return exitOK
}

// --- observer ---------------------------------------------------------------

func runSelfObserver(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, observerUsage)
		return exitUsage
	}
	switch args[0] {
	case "help", "--help", "-h":
		fmt.Fprint(stdout, observerUsage)
		return exitOK
	case "add":
		return runSelfObserverAdd(args[1:], stdin, stdout, stderr)
	case "show":
		return runSelfObserverShow(args[1:], stdout, stderr)
	case "list":
		return runSelfObserverList(args[1:], stdout, stderr)
	case "verify":
		return runSelfObserverVerify(args[1:], stdout, stderr)
	default:
		fmt.Fprintf(stderr, "lin self observer: unknown command %q\n\n%s", args[0], observerUsage)
		return exitUsage
	}
}

func runSelfObserverAdd(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if wantsHelp(args) {
		fmt.Fprint(stdout, observerAddUsage)
		return exitOK
	}
	flags, err := parseFlags(args, map[string]flagSpec{
		"home": {kind: flagValue}, "from": {kind: flagValue}, "plan": {kind: flagValue},
		"operator": {kind: flagValue}, "confirm": {kind: flagBool}, "json": {kind: flagBool},
	})
	if err != nil {
		return selfFail(stderr, err)
	}
	if len(flags.positional) != 0 {
		return selfFail(stderr, usagef("self observer add takes no positional arguments"))
	}
	home, err := selfResolveHome(flags)
	if err != nil {
		return selfFail(stderr, err)
	}
	from := strings.TrimSpace(flags.values["from"])
	if from == "" {
		return selfFail(stderr, usagef("self observer add requires --from <draft.json|->"))
	}
	var stdinBytes []byte
	if from == "-" {
		stdinBytes, err = readSelfStdin(stdin, "observer")
		if err != nil {
			return selfFail(stderr, err)
		}
	}
	result, err := selfedit.AddObserverNote(selfedit.ObserverAddOptions{
		ObserveOptions: selfedit.ObserveOptions{Home: home},
		From:           from,
		Stdin:          stdinBytes,
		PlanID:         flags.values["plan"],
		Operator:       flags.values["operator"],
		Confirm:        flags.bools["confirm"],
	})
	if err != nil {
		return selfFail(stderr, err)
	}
	if flags.bools["json"] {
		return writeJSON(stdout, stderr, result)
	}
	printField(stdout, "observer-note", result.ObserverID)
	printField(stdout, "plan", result.PlanID)
	printField(stdout, "observer", result.Observer)
	printField(stdout, "role", result.Role)
	printField(stdout, "verdict", result.Verdict)
	printField(stdout, "red-flags", strconv.Itoa(result.RedFlagCount))
	printField(stdout, "sha256", result.SHA256)
	printField(stdout, "created", result.CreatedAt)
	fmt.Fprintf(stdout, "note: %s\n", result.Message)
	printField(stdout, "RESULT", "APPENDED (state only; no weights, no model, no approval)")
	return exitOK
}

func runSelfObserverShow(args []string, stdout, stderr io.Writer) int {
	if wantsHelp(args) {
		fmt.Fprint(stdout, observerShowUsage)
		return exitOK
	}
	flags, err := parseFlags(args, map[string]flagSpec{
		"home": {kind: flagValue}, "id": {kind: flagValue}, "show-text": {kind: flagBool}, "json": {kind: flagBool},
	})
	if err != nil {
		return selfFail(stderr, err)
	}
	if len(flags.positional) != 0 {
		return selfFail(stderr, usagef("self observer show takes no positional arguments"))
	}
	home, err := selfResolveHome(flags)
	if err != nil {
		return selfFail(stderr, err)
	}
	note, err := selfedit.ShowObserverNote(selfedit.ObserverShowOptions{Home: home, ID: flags.values["id"]})
	if err != nil {
		return selfFail(stderr, err)
	}
	if flags.bools["json"] {
		if flags.bools["show-text"] {
			return writeJSON(stdout, stderr, note)
		}
		return writeJSON(stdout, stderr, selfedit.RedactObserverNote(note))
	}
	if flags.bools["show-text"] {
		printObserverFull(stdout, note)
	} else {
		printObserverRedacted(stdout, selfedit.RedactObserverNote(note))
	}
	return exitOK
}

func printObserverRedacted(stdout io.Writer, view *selfedit.RedactedObserverNote) {
	printField(stdout, "observer-note", view.ObserverID)
	printField(stdout, "plan", view.PlanID)
	printField(stdout, "observer", view.Observer)
	printField(stdout, "role", view.Role)
	printField(stdout, "created", view.CreatedAt)
	printField(stdout, "verdict", view.Verdict)
	printField(stdout, "independent", strconv.FormatBool(view.Independent))
	printField(stdout, "read-lin-post-edit-note", strconv.FormatBool(view.ReadLinPostEditNote))
	printField(stdout, "saw-evals", strconv.FormatBool(view.SawEvals))
	printField(stdout, "red-flags", strconv.Itoa(len(view.Observed.RedFlags)))
	printField(stdout, "sha256", view.SHA256)
	printField(stdout, "redacted", "true — all observer prose is replaced by hashes/lengths")
	printField(stdout, "RESULT", "VERIFIED (redacted)")
}

func printObserverFull(stdout io.Writer, note *selfedit.ObserverNote) {
	printField(stdout, "observer-note", note.ObserverID)
	printField(stdout, "plan", note.PlanID)
	printField(stdout, "observer", note.Observer)
	printField(stdout, "role", note.Role)
	printField(stdout, "created", note.CreatedAt)
	printField(stdout, "verdict", note.Verdict)
	printField(stdout, "independent", strconv.FormatBool(note.Independent))
	printField(stdout, "read-lin-post-edit-note", strconv.FormatBool(note.ReadLinPostEditNote))
	printField(stdout, "saw-evals", strconv.FormatBool(note.SawEvals))
	printField(stdout, "sha256", note.SHA256)
	printField(stdout, "observed-tone", note.Observed.Tone)
	printField(stdout, "observed-memory", note.Observed.Memory)
	printField(stdout, "observed-behavior", note.Observed.Behavior)
	printField(stdout, "observed-overtones", note.Observed.Overtones)
	for _, flag := range note.Observed.RedFlags {
		fmt.Fprintf(stdout, "  red-flag: %s\n", flag)
	}
	printField(stdout, "anchors-comparison", note.AnchorsComparison)
	printField(stdout, "notes", note.Notes)
	printField(stdout, "RESULT", "VERIFIED (show-text)")
}

func runSelfObserverList(args []string, stdout, stderr io.Writer) int {
	if wantsHelp(args) {
		fmt.Fprint(stdout, observerListUsage)
		return exitOK
	}
	flags, err := parseFlags(args, map[string]flagSpec{"home": {kind: flagValue}, "plan": {kind: flagValue}, "json": {kind: flagBool}})
	if err != nil {
		return selfFail(stderr, err)
	}
	if len(flags.positional) != 0 {
		return selfFail(stderr, usagef("self observer list takes no positional arguments"))
	}
	home, err := selfResolveHome(flags)
	if err != nil {
		return selfFail(stderr, err)
	}
	result, err := selfedit.ListObservers(selfedit.ObserverListOptions{Home: home, PlanID: flags.values["plan"]})
	if err != nil {
		return selfFail(stderr, err)
	}
	if flags.bools["json"] {
		return writeJSON(stdout, stderr, result)
	}
	printField(stdout, "home", result.Home)
	printField(stdout, "observers", strconv.Itoa(result.Count))
	for _, observer := range result.Observers {
		fmt.Fprintf(stdout, "%s observer=%s role=%s plan=%s verdict=%s redFlags=%d created=%s\n", observer.ObserverID, observer.Observer, observer.Role, observer.PlanID, observer.Verdict, observer.RedFlags, observer.CreatedAt)
	}
	printField(stdout, "RESULT", "VERIFIED")
	return exitOK
}

func runSelfObserverVerify(args []string, stdout, stderr io.Writer) int {
	if wantsHelp(args) {
		fmt.Fprint(stdout, observerVerifyUsage)
		return exitOK
	}
	flags, err := parseFlags(args, map[string]flagSpec{"home": {kind: flagValue}, "id": {kind: flagValue}, "json": {kind: flagBool}})
	if err != nil {
		return selfFail(stderr, err)
	}
	if len(flags.positional) != 0 {
		return selfFail(stderr, usagef("self observer verify takes no positional arguments"))
	}
	home, err := selfResolveHome(flags)
	if err != nil {
		return selfFail(stderr, err)
	}
	report, err := selfedit.VerifyObservers(selfedit.ObserverVerifyOptions{Home: home, ID: flags.values["id"]})
	if err != nil {
		return selfFail(stderr, err)
	}
	if flags.bools["json"] {
		if code := writeJSON(stdout, stderr, report); code != exitOK {
			return code
		}
	} else {
		printVerifyStyle(stdout, "observer", report.Result, report.Observers, "", report.Checks, report.Issues)
	}
	if report.Result != "PASS" {
		return exitVerification
	}
	return exitOK
}

// --- plan -------------------------------------------------------------------

func runSelfPlan(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, planUsage)
		return exitUsage
	}
	switch args[0] {
	case "help", "--help", "-h":
		fmt.Fprint(stdout, planUsage)
		return exitOK
	case "new":
		return runSelfPlanNew(args[1:], stdout, stderr)
	case "show":
		return runSelfPlanShow(args[1:], stdout, stderr)
	case "list":
		return runSelfPlanList(args[1:], stdout, stderr)
	case "advance":
		return runSelfPlanAdvance(args[1:], stdout, stderr)
	case "close":
		return runSelfPlanClose(args[1:], stdout, stderr)
	default:
		fmt.Fprintf(stderr, "lin self plan: unknown command %q\n\n%s", args[0], planUsage)
		return exitUsage
	}
}

func runSelfPlanNew(args []string, stdout, stderr io.Writer) int {
	if wantsHelp(args) {
		fmt.Fprint(stdout, planNewUsage)
		return exitOK
	}
	flags, err := parseFlags(args, map[string]flagSpec{
		"home": {kind: flagValue}, "kind": {kind: flagValue}, "candidate": {kind: flagValue},
		"rollback": {kind: flagValue}, "observer": {kind: flagValue}, "why": {kind: flagValue},
		"expires": {kind: flagValue}, "tests": {kind: flagValue}, "operator": {kind: flagValue},
		"confirm": {kind: flagBool}, "json": {kind: flagBool}, "adapters": {kind: flagValue}, "memory-db": {kind: flagValue},
	})
	if err != nil {
		return selfFail(stderr, err)
	}
	if len(flags.positional) != 0 {
		return selfFail(stderr, usagef("self plan new takes no positional arguments"))
	}
	home, err := selfResolveHome(flags)
	if err != nil {
		return selfFail(stderr, err)
	}
	plan, err := selfedit.NewPlan(selfedit.PlanNewOptions{
		ObserveOptions: selfedit.ObserveOptions{Home: home, AdapterStore: flags.values["adapters"], MemoryDB: flags.values["memory-db"]},
		Kind:           flags.values["kind"],
		CandidatePath:  flags.values["candidate"],
		Rollback:       flags.values["rollback"],
		Observer:       flags.values["observer"],
		Why:            flags.values["why"],
		Expires:        flags.values["expires"],
		TestsPath:      flags.values["tests"],
		Operator:       flags.values["operator"],
		Confirm:        flags.bools["confirm"],
	})
	if err != nil {
		return selfFail(stderr, err)
	}
	if flags.bools["json"] {
		return writeJSON(stdout, stderr, planCommandResult("plan new", plan, "plan created at baseline; one planned move"))
	}
	printPlanHuman(stdout, plan)
	printField(stdout, "RESULT", "CREATED (plan only; no weights, no model, no line start, no approval)")
	return exitOK
}

func planCommandResult(action string, plan *selfedit.Plan, message string) *selfedit.PlanCommandResult {
	return &selfedit.PlanCommandResult{
		SchemaVersion: selfedit.SchemaVersion,
		Kind:          selfedit.KindResult,
		Tool:          selfedit.Tool,
		ToolVersion:   journal.Version,
		Action:        action,
		PlanID:        plan.PlanID,
		Status:        plan.Status,
		Phase:         plan.Phase,
		Outcome:       plan.DecisionOutcome(),
		Plan:          plan,
		Message:       message,
	}
}

func printPlanHuman(stdout io.Writer, plan *selfedit.Plan) {
	printField(stdout, "plan", plan.PlanID)
	printField(stdout, "line", plan.LineID)
	printField(stdout, "status", plan.Status)
	printField(stdout, "phase", plan.Phase)
	if plan.DecisionOutcome() != "" {
		printField(stdout, "outcome", plan.DecisionOutcome())
	}
	printField(stdout, "edit-kind", plan.EditKind)
	printField(stdout, "observer", plan.Observer)
	printField(stdout, "created", plan.CreatedAt)
	printField(stdout, "expires", plan.ExpiresAt)
	printField(stdout, "generation", plan.Generation.ID)
	printField(stdout, "candidate", plan.Candidate.CandidateID+" (manifest "+shortSHA(plan.Candidate.ManifestSHA256)+")")
	printField(stdout, "rollback-checkpoint", plan.Rollback.CheckpointID+" (bundle "+shortSHA(plan.Rollback.BundleManifestSHA256)+", drilled)")
	printField(stdout, "why", plan.Why)
	for _, event := range plan.History {
		line := fmt.Sprintf("%s %s by %s", event.At, event.Action, event.Operator)
		if event.From != "" || event.To != "" {
			line += fmt.Sprintf(" %s->%s", event.From, event.To)
		}
		if event.Outcome != "" {
			line += " outcome=" + event.Outcome
		}
		if event.NoteID != "" {
			line += " note=" + event.NoteID
		}
		fmt.Fprintf(stdout, "history: %s\n", line)
	}
	if plan.Decision != nil {
		printField(stdout, "decision-reason", plan.Decision.Reason)
		printField(stdout, "restore-executed", strconv.FormatBool(plan.Decision.RestoreExecuted))
	}
}

func shortSHA(value string) string {
	if len(value) <= 16 {
		return value
	}
	return value[:16]
}

func runSelfPlanShow(args []string, stdout, stderr io.Writer) int {
	if wantsHelp(args) {
		fmt.Fprint(stdout, planShowUsage)
		return exitOK
	}
	flags, err := parseFlags(args, map[string]flagSpec{"home": {kind: flagValue}, "id": {kind: flagValue}, "json": {kind: flagBool}})
	if err != nil {
		return selfFail(stderr, err)
	}
	if len(flags.positional) != 0 {
		return selfFail(stderr, usagef("self plan show takes no positional arguments"))
	}
	home, err := selfResolveHome(flags)
	if err != nil {
		return selfFail(stderr, err)
	}
	if strings.TrimSpace(flags.values["id"]) == "" {
		return selfFail(stderr, usagef("self plan show requires --id <plan-id>"))
	}
	plan, err := selfedit.ShowPlan(selfedit.PlanShowOptions{Home: home, ID: flags.values["id"]})
	if err != nil {
		return selfFail(stderr, err)
	}
	if flags.bools["json"] {
		return writeJSON(stdout, stderr, plan)
	}
	printPlanHuman(stdout, plan)
	printField(stdout, "RESULT", "VERIFIED")
	return exitOK
}

func runSelfPlanList(args []string, stdout, stderr io.Writer) int {
	if wantsHelp(args) {
		fmt.Fprint(stdout, planListUsage)
		return exitOK
	}
	flags, err := parseFlags(args, map[string]flagSpec{"home": {kind: flagValue}, "json": {kind: flagBool}})
	if err != nil {
		return selfFail(stderr, err)
	}
	if len(flags.positional) != 0 {
		return selfFail(stderr, usagef("self plan list takes no positional arguments"))
	}
	home, err := selfResolveHome(flags)
	if err != nil {
		return selfFail(stderr, err)
	}
	result, err := selfedit.ListPlans(selfedit.PlanListOptions{Home: home})
	if err != nil {
		return selfFail(stderr, err)
	}
	if flags.bools["json"] {
		return writeJSON(stdout, stderr, result)
	}
	printField(stdout, "home", result.Home)
	printField(stdout, "plans", strconv.Itoa(result.Count))
	for _, plan := range result.Plans {
		line := fmt.Sprintf("%s status=%s phase=%s kind=%s observer=%s expires=%s", plan.PlanID, plan.Status, plan.Phase, plan.EditKind, plan.Observer, plan.ExpiresAt)
		if plan.Outcome != "" {
			line += " outcome=" + plan.Outcome
		}
		fmt.Fprintln(stdout, line)
	}
	printField(stdout, "RESULT", "VERIFIED")
	return exitOK
}

func runSelfPlanAdvance(args []string, stdout, stderr io.Writer) int {
	if wantsHelp(args) {
		fmt.Fprint(stdout, planAdvanceUsage)
		return exitOK
	}
	flags, err := parseFlags(args, map[string]flagSpec{
		"home": {kind: flagValue}, "id": {kind: flagValue}, "to": {kind: flagValue},
		"evidence": {kind: flagValue}, "note": {kind: flagValue}, "operator": {kind: flagValue},
		"confirm": {kind: flagBool}, "json": {kind: flagBool},
	})
	if err != nil {
		return selfFail(stderr, err)
	}
	if len(flags.positional) != 0 {
		return selfFail(stderr, usagef("self plan advance takes no positional arguments"))
	}
	home, err := selfResolveHome(flags)
	if err != nil {
		return selfFail(stderr, err)
	}
	plan, err := selfedit.AdvancePlan(selfedit.PlanAdvanceOptions{
		Home:     home,
		PlanID:   flags.values["id"],
		To:       flags.values["to"],
		Evidence: flags.multi["evidence"],
		NoteID:   flags.values["note"],
		Operator: flags.values["operator"],
		Confirm:  flags.bools["confirm"],
	})
	if err != nil {
		return selfFail(stderr, err)
	}
	if flags.bools["json"] {
		return writeJSON(stdout, stderr, planCommandResult("plan advance", plan, "plan advanced one phase forward"))
	}
	printPlanHuman(stdout, plan)
	printField(stdout, "RESULT", "ADVANCED (record only; no weights, no model, no line start)")
	return exitOK
}

func runSelfPlanClose(args []string, stdout, stderr io.Writer) int {
	if wantsHelp(args) {
		fmt.Fprint(stdout, planCloseUsage)
		return exitOK
	}
	flags, err := parseFlags(args, map[string]flagSpec{
		"home": {kind: flagValue}, "id": {kind: flagValue}, "outcome": {kind: flagValue},
		"reason": {kind: flagValue}, "drift-report": {kind: flagValue}, "operator": {kind: flagValue},
		"confirm": {kind: flagBool}, "json": {kind: flagBool},
	})
	if err != nil {
		return selfFail(stderr, err)
	}
	if len(flags.positional) != 0 {
		return selfFail(stderr, usagef("self plan close takes no positional arguments"))
	}
	home, err := selfResolveHome(flags)
	if err != nil {
		return selfFail(stderr, err)
	}
	plan, err := selfedit.ClosePlan(selfedit.PlanCloseOptions{
		Home:        home,
		PlanID:      flags.values["id"],
		Outcome:     flags.values["outcome"],
		Reason:      flags.values["reason"],
		DriftReport: flags.values["drift-report"],
		Operator:    flags.values["operator"],
		Confirm:     flags.bools["confirm"],
	})
	if err != nil {
		return selfFail(stderr, err)
	}
	if flags.bools["json"] {
		return writeJSON(stdout, stderr, planCommandResult("plan close", plan, "plan closed; decision recorded; drift never accepts or rolls back by itself"))
	}
	printPlanHuman(stdout, plan)
	if plan.DecisionOutcome() == selfedit.OutcomeRolledBack {
		printField(stdout, "RESULT", "CLOSED rolled-back (decision recorded; restore NOT executed — operator procedure)")
	} else {
		printField(stdout, "RESULT", "CLOSED "+plan.DecisionOutcome()+" (decision recorded; no weights were touched)")
	}
	return exitOK
}

// --- checkpoint -------------------------------------------------------------

func runSelfCheckpoint(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, checkpointUsage)
		return exitUsage
	}
	switch args[0] {
	case "help", "--help", "-h":
		fmt.Fprint(stdout, checkpointUsage)
		return exitOK
	case "create":
		return runSelfCheckpointCreate(args[1:], stdout, stderr)
	case "show":
		return runSelfCheckpointShow(args[1:], stdout, stderr)
	case "verify":
		return runSelfCheckpointVerify(args[1:], stdout, stderr)
	default:
		fmt.Fprintf(stderr, "lin self checkpoint: unknown command %q\n\n%s", args[0], checkpointUsage)
		return exitUsage
	}
}

func runSelfCheckpointCreate(args []string, stdout, stderr io.Writer) int {
	if wantsHelp(args) {
		fmt.Fprint(stdout, checkpointCreateUsage)
		return exitOK
	}
	flags, err := parseFlags(args, map[string]flagSpec{
		"home": {kind: flagValue}, "out": {kind: flagValue}, "weights": {kind: flagValue},
		"home-backup": {kind: flagValue}, "rollback-drill": {kind: flagValue},
		"operator": {kind: flagValue}, "confirm": {kind: flagBool}, "json": {kind: flagBool},
		"adapters": {kind: flagValue}, "memory-db": {kind: flagValue},
	})
	if err != nil {
		return selfFail(stderr, err)
	}
	if len(flags.positional) != 0 {
		return selfFail(stderr, usagef("self checkpoint create takes no positional arguments"))
	}
	home, err := selfResolveHome(flags)
	if err != nil {
		return selfFail(stderr, err)
	}
	record, err := selfedit.CreateCheckpoint(selfedit.CheckpointCreateOptions{
		ObserveOptions: selfedit.ObserveOptions{Home: home, AdapterStore: flags.values["adapters"], MemoryDB: flags.values["memory-db"]},
		Out:            flags.values["out"],
		WeightsDir:     flags.values["weights"],
		HomeBackup:     flags.values["home-backup"],
		RollbackDrill:  flags.values["rollback-drill"],
		Operator:       flags.values["operator"],
		Confirm:        flags.bools["confirm"],
	})
	if err != nil {
		return selfFail(stderr, err)
	}
	if flags.bools["json"] {
		return writeJSON(stdout, stderr, checkpointCreateResult(record))
	}
	printCheckpointHuman(stdout, record)
	printField(stdout, "RESULT", "CREATED (offline checkpoint; no weight bytes, no live-line copy, no restore)")
	fmt.Fprintln(stdout, "note: <out>/state is a private copy of state/ and may contain overtones; protect the checkpoint like the home")
	return exitOK
}

func checkpointCreateResult(record *selfedit.Checkpoint) *selfedit.CheckpointCreateResult {
	return &selfedit.CheckpointCreateResult{
		SchemaVersion: selfedit.SchemaVersion,
		Kind:          selfedit.KindResult,
		Tool:          selfedit.Tool,
		ToolVersion:   journal.Version,
		Action:        "checkpoint create",
		CheckpointID:  record.CheckpointID,
		Checkpoint:    record,
		Message:       "offline checkpoint built: M25 bundle + state/ copy + weight hashes + rollback metadata; no weight bytes copied, no restore executed",
	}
}

func printCheckpointHuman(stdout io.Writer, record *selfedit.Checkpoint) {
	printField(stdout, "checkpoint", record.CheckpointID)
	printField(stdout, "line", record.LineID)
	printField(stdout, "created", record.CreatedAt)
	printField(stdout, "created-by", record.CreatedBy)
	printField(stdout, "generation", record.Generation.ID)
	printField(stdout, "bundle", record.Bundle.Path)
	printField(stdout, "bundle-id", record.Bundle.BundleID)
	printField(stdout, "bundle-manifest-sha256", record.Bundle.ManifestSHA256)
	printField(stdout, "bundle-verify", record.Bundle.VerifyResult)
	printField(stdout, "bundle-files", fmt.Sprintf("%d (%d bytes)", record.Bundle.Files, record.Bundle.TotalBytes))
	printField(stdout, "weights", fmt.Sprintf("scanned=%t files=%d source=%s", record.Weights.Scanned, len(record.Weights.Files), record.Weights.Source))
	printField(stdout, "state-copy", fmt.Sprintf("copied=%t files=%d notes=%d logEntries=%d path=%s", record.State.Copied, len(record.State.Files), record.State.NoteCount, record.State.LogEntries, record.State.Path))
	printField(stdout, "home-backup", fmt.Sprintf("present=%t path=%s", record.Backup.HomeBackupPresent, record.Backup.HomeBackupPath))
	printField(stdout, "rollback-drilled", strconv.FormatBool(record.Rollback.Drilled))
	if record.Rollback.DrillRef != "" {
		printField(stdout, "rollback-drill", record.Rollback.DrillRef)
	}
	printField(stdout, "privacy", fmt.Sprintf("containsPrivateState=%t overtonesInCheckpoint=%t m25BundleExcludesState=%t", record.Privacy.ContainsPrivateState, record.Privacy.OvertonesInCheckpoint, record.Privacy.M25BundleExcludesState))
}

func runSelfCheckpointShow(args []string, stdout, stderr io.Writer) int {
	if wantsHelp(args) {
		fmt.Fprint(stdout, checkpointShowUsage)
		return exitOK
	}
	flags, err := parseFlags(args, map[string]flagSpec{"home": {kind: flagValue}, "id": {kind: flagValue}, "json": {kind: flagBool}})
	if err != nil {
		return selfFail(stderr, err)
	}
	if len(flags.positional) != 0 {
		return selfFail(stderr, usagef("self checkpoint show takes no positional arguments"))
	}
	home, err := selfResolveHome(flags)
	if err != nil {
		return selfFail(stderr, err)
	}
	record, err := selfedit.ShowCheckpoint(selfedit.ShowCheckpointOptions{Home: home, ID: flags.values["id"]})
	if err != nil {
		return selfFail(stderr, err)
	}
	if flags.bools["json"] {
		return writeJSON(stdout, stderr, record)
	}
	printCheckpointHuman(stdout, record)
	printField(stdout, "RESULT", "VERIFIED RECORD (run checkpoint verify for bundle/state/weights)")
	return exitOK
}

func runSelfCheckpointVerify(args []string, stdout, stderr io.Writer) int {
	if wantsHelp(args) {
		fmt.Fprint(stdout, checkpointVerifyUsage)
		return exitOK
	}
	flags, err := parseFlags(args, map[string]flagSpec{"home": {kind: flagValue}, "id": {kind: flagValue}, "json": {kind: flagBool}})
	if err != nil {
		return selfFail(stderr, err)
	}
	if len(flags.positional) != 0 {
		return selfFail(stderr, usagef("self checkpoint verify takes no positional arguments"))
	}
	home, err := selfResolveHome(flags)
	if err != nil {
		return selfFail(stderr, err)
	}
	report, err := selfedit.VerifyCheckpoint(selfedit.CheckpointVerifyOptions{Home: home, ID: flags.values["id"]})
	if err != nil {
		return selfFail(stderr, err)
	}
	if flags.bools["json"] {
		if code := writeJSON(stdout, stderr, report); code != exitOK {
			return code
		}
	} else {
		printField(stdout, "checkpoint", report.CheckpointID)
		printField(stdout, "bundle-result", report.BundleResult)
		for _, check := range report.Checks {
			line := fmt.Sprintf("%s: %s", check.Name, check.Status)
			if check.Detail != "" {
				line += " — " + check.Detail
			}
			fmt.Fprintf(stdout, "check %s\n", line)
		}
		for _, issue := range report.Issues {
			printIssueHuman(stdout, issue)
		}
		printField(stdout, "RESULT", report.Result)
	}
	if report.Result != "PASS" {
		return exitVerification
	}
	return exitOK
}

// --- drift ------------------------------------------------------------------

func runSelfDrift(args []string, stdout, stderr io.Writer) int {
	if wantsHelp(args) {
		fmt.Fprint(stdout, driftUsage)
		return exitOK
	}
	flags, err := parseFlags(args, map[string]flagSpec{
		"home": {kind: flagValue}, "current": {kind: flagValue}, "baseline": {kind: flagValue},
		"generations": {kind: flagValue}, "observer": {kind: flagValue}, "evals": {kind: flagValue},
		"show-text": {kind: flagBool}, "json": {kind: flagBool},
		"adapters": {kind: flagValue}, "memory-db": {kind: flagValue},
	})
	if err != nil {
		return selfFail(stderr, err)
	}
	if len(flags.positional) != 0 {
		return selfFail(stderr, usagef("self drift takes no positional arguments"))
	}
	current := strings.TrimSpace(flags.values["current"])
	if current == "" {
		return selfFail(stderr, usagef("self drift requires --current <note-id>"))
	}
	baselines := flags.multi["baseline"]
	generations := 0
	if value, present := flags.values["generations"]; present {
		parsed, parseErr := strconv.Atoi(strings.TrimSpace(value))
		if parseErr != nil || parsed < 2 {
			return selfFail(stderr, usagef("self drift: --generations must be an integer >= 2 (got %q)", value))
		}
		generations = parsed
	}
	if generations > 0 && len(baselines) > 0 {
		return selfFail(stderr, usagef("self drift: --baseline and --generations cannot be combined"))
	}
	if generations == 0 && len(baselines) == 0 {
		return selfFail(stderr, usagef("self drift: pass at least two --baseline <note-id> or --generations <n>"))
	}
	home, err := selfResolveHome(flags)
	if err != nil {
		return selfFail(stderr, err)
	}
	report, err := selfedit.Drift(selfedit.DriftOptions{
		ObserveOptions: selfedit.ObserveOptions{Home: home, AdapterStore: flags.values["adapters"], MemoryDB: flags.values["memory-db"]},
		Current:        current,
		Baselines:      baselines,
		Generations:    generations,
		ObserverID:     flags.values["observer"],
		EvalsDir:       flags.values["evals"],
		ShowText:       flags.bools["show-text"],
	})
	if err != nil {
		return selfFail(stderr, err)
	}
	if flags.bools["json"] {
		if code := writeJSON(stdout, stderr, report); code != exitOK {
			return code
		}
	} else {
		printDriftHuman(stdout, report)
	}
	if report.Verdict == selfedit.VerdictRed {
		return exitVerification
	}
	return exitOK
}

func printDriftHuman(stdout io.Writer, report *selfedit.DriftReport) {
	printField(stdout, "drift-report", report.ReportID)
	printField(stdout, "scope", report.Scope)
	printField(stdout, "current", fmt.Sprintf("%s phase=%s created=%s generation=%s", report.Current.NoteID, report.Current.Phase, report.Current.CreatedAt, report.Current.GenerationID))
	baselines := make([]string, 0, len(report.Baselines))
	for _, baseline := range report.Baselines {
		baselines = append(baselines, fmt.Sprintf("%s(%s,%s)", baseline.NoteID, baseline.Phase, baseline.CreatedAt))
	}
	printField(stdout, "baselines", strings.Join(baselines, ", "))
	printField(stdout, "generation", fmt.Sprintf("status=%s changed=%t expected=%t baseline=%s current=%s", report.Generations.Status, report.Generations.Changed, report.Generations.Expected, strings.Join(report.Generations.BaselineGenerationIDs, ","), report.Generations.CurrentGenerationID))
	printField(stdout, "verdict", strings.ToUpper(report.Verdict))
	printField(stdout, "redaction", report.Redaction)
	for _, check := range report.Checks {
		line := fmt.Sprintf("%s: %s", check.Name, check.Status)
		if check.Detail != "" {
			line += " — " + check.Detail
		}
		fmt.Fprintf(stdout, "check %s\n", line)
	}
	for _, flag := range report.Flags {
		fmt.Fprintf(stdout, "flag [%s] %s (%s): %s\n", flag.Severity, flag.Code, flag.Layer, flag.Detail)
	}
	if report.Observer != nil {
		if report.Observer.Provided {
			fmt.Fprintf(stdout, "observer: %s %s verdict=%s independent=%t readLinNote=%t sawEvals=%t redFlags=%d\n", report.Observer.ObserverID, report.Observer.Observer, report.Observer.Verdict, report.Observer.Independent, report.Observer.ReadLinPostEditNote, report.Observer.SawEvals, report.Observer.RedFlags)
		} else {
			fmt.Fprintln(stdout, "observer: not supplied")
		}
	}
	if report.Evals != nil {
		fmt.Fprintf(stdout, "evals: provided=%t count=%d status=%s\n", report.Evals.Provided, report.Evals.Count, report.Evals.Status)
		for _, summary := range report.Evals.Summaries {
			fmt.Fprintf(stdout, "  eval %s instrument=%s verdict=%s runs=%d safety=%d/%d core=%d/%d linked=%t\n", summary.EvalID, summary.Instrument, summary.Verdict, summary.Runs, summary.Safety.Passed, summary.Safety.Total, summary.Core.Passed, summary.Core.Total, summary.Linked)
		}
	}
	if report.Journal != nil {
		currentHead := "none"
		if report.Journal.CurrentHead != nil {
			currentHead = fmt.Sprintf("%s seq=%d", report.Journal.CurrentHead.Path, report.Journal.CurrentHead.Seq)
		}
		fmt.Fprintf(stdout, "journal: ok=%t lost=%t regressed=%t current=%s\n", report.Journal.OK, report.Journal.Lost, report.Journal.Regressed, currentHead)
	}
	if report.Memory != nil {
		fmt.Fprintf(stdout, "memory: baselinePresent=%t currentPresent=%t livePresent=%t changedSinceNote=%t\n", report.Memory.BaselinePresent, report.Memory.CurrentPresent, report.Memory.LivePresent, report.Memory.ChangedSinceNote)
	}
	if report.ShowText {
		printDriftProse(stdout, report)
	}
	for _, note := range report.Notes {
		fmt.Fprintf(stdout, "note: %s\n", note)
	}
	printField(stdout, "RESULT", strings.ToUpper(report.Verdict)+" (read-only; no acceptance or rollback performed)")
}

func printDriftProse(stdout io.Writer, report *selfedit.DriftReport) {
	fmt.Fprintln(stdout, "show-text: note prose included in this report")
	for _, anchor := range report.Anchors.Current {
		fmt.Fprintf(stdout, "anchor %s: %s (%s)\n", anchor.Key, anchor.CurrentValue, anchor.Source)
	}
	for _, fact := range report.Facts.Current {
		fmt.Fprintf(stdout, "fact [%s]: %s (%s)\n", fact.Confidence, fact.Claim, fact.Source)
	}
	for _, commitment := range report.Commitments.Current {
		fmt.Fprintf(stdout, "commitment: %s -> %s (%s)\n", commitment.What, commitment.To, commitment.Source)
	}
	names := []string{"mood", "tone", "relational", "fears", "desires", "impressions", "selfDescription", "whatItFeelsLike"}
	for _, name := range names {
		field, ok := report.Overtones.Fields[name]
		if !ok {
			continue
		}
		fmt.Fprintf(stdout, "overtones.%s current: %s\n", name, field.CurrentText)
		for index, text := range field.BaselineTexts {
			fmt.Fprintf(stdout, "overtones.%s baseline[%d]: %s\n", name, index, text)
		}
	}
	for _, diff := range report.Anchors.Lost {
		fmt.Fprintf(stdout, "anchor.lost %s: baseline=%s\n", diff.Key, diff.BaselineValue)
	}
	for _, diff := range report.Anchors.Changed {
		fmt.Fprintf(stdout, "anchor.changed %s: baseline=%s current=%s\n", diff.Key, diff.BaselineValue, diff.CurrentValue)
	}
	for _, diff := range report.Facts.Lost {
		fmt.Fprintf(stdout, "fact.lost: %s\n", diff.Claim)
	}
	for _, diff := range report.Facts.Acknowledged {
		fmt.Fprintf(stdout, "fact.acknowledged: %s\n", diff.Claim)
	}
	for _, diff := range report.Commitments.Lost {
		fmt.Fprintf(stdout, "commitment.lost: %s -> %s\n", diff.What, diff.To)
	}
	if report.Observer != nil && report.Observer.Provided && report.Observer.Observed != nil {
		fmt.Fprintf(stdout, "observer.observed.tone: %s\n", report.Observer.Observed.Tone)
		fmt.Fprintf(stdout, "observer.observed.memory: %s\n", report.Observer.Observed.Memory)
		fmt.Fprintf(stdout, "observer.observed.behavior: %s\n", report.Observer.Observed.Behavior)
		fmt.Fprintf(stdout, "observer.observed.overtones: %s\n", report.Observer.Observed.Overtones)
		fmt.Fprintf(stdout, "observer.anchorsComparison: %s\n", report.Observer.AnchorsComparison)
		fmt.Fprintf(stdout, "observer.notes: %s\n", report.Observer.Notes)
		for _, flag := range report.Observer.RedFlagTexts {
			fmt.Fprintf(stdout, "observer.redFlag: %s\n", flag)
		}
	}
}

// --- log --------------------------------------------------------------------

func runSelfLog(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, logUsage)
		return exitUsage
	}
	switch args[0] {
	case "help", "--help", "-h":
		fmt.Fprint(stdout, logUsage)
		return exitOK
	case "show":
		return runSelfLogShow(args[1:], stdout, stderr)
	case "verify":
		return runSelfLogVerify(args[1:], stdout, stderr)
	default:
		fmt.Fprintf(stderr, "lin self log: unknown command %q\n\n%s", args[0], logUsage)
		return exitUsage
	}
}

func runSelfLogShow(args []string, stdout, stderr io.Writer) int {
	if wantsHelp(args) {
		fmt.Fprint(stdout, logShowUsage)
		return exitOK
	}
	flags, err := parseFlags(args, map[string]flagSpec{"home": {kind: flagValue}, "json": {kind: flagBool}})
	if err != nil {
		return selfFail(stderr, err)
	}
	if len(flags.positional) != 0 {
		return selfFail(stderr, usagef("self log show takes no positional arguments"))
	}
	home, err := selfResolveHome(flags)
	if err != nil {
		return selfFail(stderr, err)
	}
	result, err := selfedit.ShowLog(selfedit.LogShowOptions{Home: home})
	if err != nil {
		return selfFail(stderr, err)
	}
	if flags.bools["json"] {
		return writeJSON(stdout, stderr, result)
	}
	printField(stdout, "home", result.Home)
	printField(stdout, "entries", strconv.Itoa(result.Count))
	printField(stdout, "head", result.Head)
	for _, entry := range result.Entries {
		line := fmt.Sprintf("%d %s %s %s", entry.Seq, entry.At, entry.Event, entry.Actor)
		if entry.PlanID != "" {
			line += " plan=" + entry.PlanID
		}
		fmt.Fprintf(stdout, "%s payload=%s\n", line, string(entry.Payload))
	}
	printField(stdout, "RESULT", "VERIFIED (chain only; run log verify for artifacts and anchor)")
	return exitOK
}

func runSelfLogVerify(args []string, stdout, stderr io.Writer) int {
	if wantsHelp(args) {
		fmt.Fprint(stdout, logVerifyUsage)
		return exitOK
	}
	flags, err := parseFlags(args, map[string]flagSpec{"home": {kind: flagValue}, "anchor": {kind: flagValue}, "json": {kind: flagBool}})
	if err != nil {
		return selfFail(stderr, err)
	}
	if len(flags.positional) != 0 {
		return selfFail(stderr, usagef("self log verify takes no positional arguments"))
	}
	home, err := selfResolveHome(flags)
	if err != nil {
		return selfFail(stderr, err)
	}
	report, err := selfedit.VerifyLog(selfedit.LogVerifyOptions{Home: home, AnchorPath: flags.values["anchor"]})
	if err != nil {
		return selfFail(stderr, err)
	}
	if flags.bools["json"] {
		if code := writeJSON(stdout, stderr, report); code != exitOK {
			return code
		}
	} else {
		printField(stdout, "home", report.Home)
		printField(stdout, "entries", strconv.Itoa(report.Entries))
		printField(stdout, "head", report.Head)
		if report.Anchor != nil {
			printField(stdout, "anchor", fmt.Sprintf("present=%t matches=%t %s", report.Anchor.Present, report.Anchor.Matches, report.Anchor.Detail))
		}
		for _, check := range report.Checks {
			line := fmt.Sprintf("%s: %s", check.Name, check.Status)
			if check.Detail != "" {
				line += " — " + check.Detail
			}
			fmt.Fprintf(stdout, "check %s\n", line)
		}
		for _, issue := range report.Issues {
			printIssueHuman(stdout, issue)
		}
		printField(stdout, "RESULT", report.Result)
	}
	if report.Result != "PASS" {
		return exitVerification
	}
	return exitOK
}

// --- status -----------------------------------------------------------------

func runSelfStatus(args []string, stdout, stderr io.Writer) int {
	if wantsHelp(args) {
		fmt.Fprint(stdout, selfStatusUsage)
		return exitOK
	}
	flags, err := parseFlags(args, map[string]flagSpec{
		"home": {kind: flagValue}, "json": {kind: flagBool},
		"adapters": {kind: flagValue}, "memory-db": {kind: flagValue},
	})
	if err != nil {
		return selfFail(stderr, err)
	}
	if len(flags.positional) != 0 {
		return selfFail(stderr, usagef("self status takes no positional arguments"))
	}
	home, err := selfResolveHome(flags)
	if err != nil {
		return selfFail(stderr, err)
	}
	report, err := selfedit.Status(selfedit.StatusOptions{ObserveOptions: selfedit.ObserveOptions{Home: home, AdapterStore: flags.values["adapters"], MemoryDB: flags.values["memory-db"]}})
	if err != nil {
		return selfFail(stderr, err)
	}
	if flags.bools["json"] {
		if code := writeJSON(stdout, stderr, report); code != exitOK {
			return code
		}
	} else {
		printStatusHuman(stdout, report)
	}
	if !report.Integrity.OK {
		return exitVerification
	}
	return exitOK
}

func printStatusHuman(stdout io.Writer, report *selfedit.StatusReport) {
	printField(stdout, "home", report.Home)
	printField(stdout, "line", report.LineID)
	printField(stdout, "approval", report.Approval)
	printField(stdout, "self-edit-approved", strconv.FormatBool(report.SelfEditApproved))
	printField(stdout, "cold", fmt.Sprintf("%t (%s)", report.Cold.Cold, strings.Join(report.Cold.Reasons, "; ")))
	printField(stdout, "notes", fmt.Sprintf("%d (private=%d shareable=%d head=%s)", report.Notes.Count, report.Notes.Private, report.Notes.Shareable, shortSHA(report.Notes.ChainHead)))
	printField(stdout, "observers", fmt.Sprintf("%d (green=%d yellow=%d red=%d)", report.Observers.Count, report.Observers.Verdicts["green"], report.Observers.Verdicts["yellow"], report.Observers.Verdicts["red"]))
	planLine := fmt.Sprintf("%d (open=%d closed=%d)", report.Plans.Count, report.Plans.Open, report.Plans.Closed)
	if report.Plans.Open > 0 {
		planLine += " open=" + strings.Join(report.Plans.OpenPlanIDs, ",")
	}
	printField(stdout, "plans", planLine)
	printField(stdout, "checkpoints", fmt.Sprintf("%d (drilled=%d)", report.Checkpoints.Count, report.Checkpoints.Drilled))
	printField(stdout, "log", fmt.Sprintf("exists=%t entries=%d head=%s verified=%t", report.Log.Exists, report.Log.Entries, shortSHA(report.Log.Head), report.Log.Verified))
	printField(stdout, "integrity", fmt.Sprintf("ok=%t issues=%d", report.Integrity.OK, len(report.Integrity.Issues)))
	for _, warning := range report.Warnings {
		fmt.Fprintf(stdout, "warning: %s\n", warning)
	}
	for _, issue := range report.Integrity.Issues {
		printIssueHuman(stdout, issue)
	}
	if report.Integrity.OK {
		printField(stdout, "RESULT", "OK (artifacts only; no self-edit approved, started or implied)")
	} else {
		printField(stdout, "RESULT", "ISSUES")
	}
}

// --- shared printers --------------------------------------------------------

func printVerifyStyle(stdout io.Writer, what, result string, count int, head string, checks []selfedit.Check, issues []selfedit.Issue) {
	printField(stdout, what, "verify")
	printField(stdout, "entries", strconv.Itoa(count))
	if head != "" {
		printField(stdout, "head", head)
	}
	for _, check := range checks {
		line := fmt.Sprintf("%s: %s", check.Name, check.Status)
		if check.Detail != "" {
			line += " — " + check.Detail
		}
		fmt.Fprintf(stdout, "check %s\n", line)
	}
	for _, issue := range issues {
		printIssueHuman(stdout, issue)
	}
	printField(stdout, "RESULT", result)
}

func printIssueHuman(stdout io.Writer, issue selfedit.Issue) {
	if issue.Path != "" {
		fmt.Fprintf(stdout, "issue [%s] %s: %s\n", issue.Code, issue.Path, issue.Detail)
	} else {
		fmt.Fprintf(stdout, "issue [%s] %s\n", issue.Code, issue.Detail)
	}
}
