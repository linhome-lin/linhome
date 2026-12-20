package main

import (
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/linhome/lin/internal/portable"
)

const homeUsage = `lin home — M25 portable home: data-only export, verify, import and continuity

A portable home bundle carries the line's durable data — v4 journals, a
consistent living-memory snapshot, board state, identity anchors (AGENTS.md and
optional LIN-ANCHORS*/PLAN.md/README.md), adapter-bank registry/pins/evidence
and an optional book list — and nothing else. Secrets, credentials, tokens,
DPAPI material, medical files, model weights, DSH profiles/plugins, snapshots,
workspace files, attachments and schedules are never exported. No model,
provider, network call or live write happens here.

commands:
  lin home export --home <dir> --out <dir> [options]      build and self-verify a bundle (source is read-only)
  lin home verify <bundle> [--json]                       validate manifest/hashes/counts/pins/secrets (PASS/FAIL)
  lin home import --in <bundle> --target <dir> [options]  install on an empty/new home (or --replace after backup)
  lin home continuity check --before <home>|--bundle <bundle> --after <home> [options]
                                                          data-continuity comparison (PASS/DIFF)
  lin home status [--home <dir>] [options]                read-only inventory of one home

safety model (see docs/M25-PORTABLE-HOME.md):
  * export reads the source only; a source overlapping a live home (DSH_HOME,
    ~/.dsh, C:\Linhome\home, C:\Linhome) is refused unless --allow-live-source
    --operator <name> --confirm are given, and even then it is read-only;
  * import targets and bundle paths are always refused inside live homes or
    the protected D:\Snapshots\father tree; a non-empty target needs --replace
    (backup first) and every import needs --operator <name> --confirm;
  * import verifies the bundle, stages and re-hashes every file, swaps the
    staged home into place, re-verifies it and writes .linhome-import.json; a
    failure after the swap restores the previous target;
  * continuity reports data continuity only — never subjective continuity,
    identity of experience, or the absence of another copy;
  * no-copies rule (D11): one live line. Stop the old node, export/verify,
    install on the empty target, verify continuity, and only then start one
    live line; the old node stays cold. No command here starts a line.

exit codes: 0 ok/PASS; 1 runtime failure; 2 usage/invalid input;
            3 verification failure or continuity DIFF; 4 safety refusal
`

const homeExportUsage = `usage: lin home export --home <dir> --out <dir> [options]

Builds a portable bundle in <out>: manifest.json, manifest.sha256 and home/.
The source home is read-only (no lock, no write, no mkdir); journals must verify
with no torn tail; a secret-like name/pattern refuses the export; a memory store
is snapshotted consistently (raw main+wal+shm never leave the host); adapter
weights are never copied. --out must be a new or empty directory outside live
fences and outside the source.

options:
  --home <dir>                source home (required; default $LIN_HOME)
  --out <dir>                 bundle output directory (new or empty)
  --adapters <dir>            adapter bank store (default: <home>/adapters, then <home>/adapter-bank)
  --memory-db <path>          living-memory SQLite source (default: <home>/memory.sqlite3, then <home>/dsh-living-memory/memory.sqlite3)
  --include-weights-metadata  add adapters/weights-pointer.json (paths/sizes/SHA-256 only; never bytes)
  --allow-live-source         permit a read-only export whose source overlaps a live home
  --operator <name>           operator recorded in the manifest (required with --allow-live-source)
  --confirm                   explicit confirmation for a live-source read-only export
  --json                      machine-readable result

exit: 0 exported and self-verified; 2 usage; 3 data/verification; 4 refusal
`

const homeVerifyUsage = `usage: lin home verify <bundle> [--json]

Read-only verification of a portable bundle: bundle layout, manifest.json and
manifest.sha256, schema, every file's size and SHA-256, recomputed counts,
anchors/identity, v4 journals, memory snapshot, board state, adapter base pins
and evidence, optional book list, weight-byte exclusion and secret-like
names/patterns. Exit 0 PASS; 3 FAIL; 4 refusal (live/protected bundle path).
`

const homeImportUsage = `usage: lin home import --in <bundle> --target <dir> [options]

Installs a verified bundle onto a new or empty home directory. Verifies the
bundle first; stages every file and re-hashes it; renames the previous target
aside (never deleting first); swaps the staged tree into place; re-verifies the
restored tree; writes <target>/.linhome-import.json. A failure after the swap
restores the previous target. Never starts an agent, model or server.

options:
  --in <bundle>               portable bundle to install (required)
  --target <dir>              new or empty home directory (outside live fences)
  --operator <name>           operator recorded in the import receipt (required)
  --confirm                   explicit operator confirmation (required unless --dry-run)
  --dry-run                   verify the bundle and print the plan; write nothing
  --replace                   allow a non-empty target: back it up first to <target>.pre-import-<UTC>
  --json                      machine-readable result

exit: 0 imported (or dry run); 2 usage; 3 verification; 4 refusal (gate, non-empty target, live fence, lock)
`

const homeContinuityUsage = `usage: lin home continuity check --before <home> | --bundle <bundle> --after <home> [options]

Compares the data continuity of a source home (or a verified bundle's manifest
state) with a target home: line identity, anchors (AGENTS.md, LIN-ANCHORS*,
PLAN.md, README.md), board self and board state, journals by path/size/SHA-256,
living-memory logical content digest and counts, adapter base pins/entries/
selection and the optional book list. Reports PASS when everything matches and
DIFF otherwise (exit 3). It reports data continuity only; it does not claim
subjective continuity or that no other copy exists.

options:
  --before <home>             source home to compare
  --bundle <bundle>           use a verified bundle as the source side instead of --before
  --after <home>              target home (or --target <home>)
  --target <home>             alias for --after
  --allow-live-source         permit reading a home overlapping a live fence (read-only)
  --json                      machine-readable report

exit: 0 PASS; 2 usage; 3 DIFF/verification; 4 refusal
`

const homeStatusUsage = `usage: lin home status [--home <dir>] [options]

Read-only inventory of one home: line identity, anchors and identity keys,
journals (files/events/bytes), memory snapshot summary, board state and self,
adapter pins/selection, optional book list, any import receipt, warnings and
whether the home is exportable. Never writes.

options:
  --home <dir>                home to inspect (default $LIN_HOME)
  --adapters <dir>            explicit adapter bank store (default: home auto-detect)
  --memory-db <path>          explicit living-memory store
  --allow-live-source         permit reading a live home read-only
  --json                      machine-readable report
`

func runHome(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, homeUsage)
		return exitUsage
	}
	switch args[0] {
	case "help", "--help", "-h":
		fmt.Fprint(stdout, homeUsage)
		return exitOK
	case "export":
		return runHomeExport(args[1:], stdout, stderr)
	case "verify":
		return runHomeVerify(args[1:], stdout, stderr)
	case "import":
		return runHomeImport(args[1:], stdout, stderr)
	case "continuity":
		return runHomeContinuity(args[1:], stdout, stderr)
	case "status":
		return runHomeStatus(args[1:], stdout, stderr)
	default:
		fmt.Fprintf(stderr, "lin home: unknown command %q\n\n%s", args[0], homeUsage)
		return exitUsage
	}
}

func homeFail(stderr io.Writer, err error) int {
	fmt.Fprintf(stderr, "lin home: %v\n", err)
	return classifyExitCode(err)
}

func lookupEnv(key string) string { return os.Getenv(key) }

// homeResolveFlag picks --home, else $LIN_HOME, else a usage error.
func homeResolveFlag(flags *parsedFlags, envValue func(string) string, what string) (string, error) {
	if value := strings.TrimSpace(flags.values["home"]); value != "" {
		return value, nil
	}
	if value := strings.TrimSpace(envValue("LIN_HOME")); value != "" {
		return value, nil
	}
	return "", usagef("home: %s requires --home <dir> (or LIN_HOME)", what)
}

func runHomeExport(args []string, stdout, stderr io.Writer) int {
	if wantsHelp(args) {
		fmt.Fprint(stdout, homeExportUsage)
		return exitOK
	}
	flags, err := parseFlags(args, map[string]flagSpec{
		"home":                     {kind: flagValue},
		"out":                      {kind: flagValue},
		"adapters":                 {kind: flagValue},
		"memory-db":                {kind: flagValue},
		"include-weights-metadata": {kind: flagBool},
		"allow-live-source":        {kind: flagBool},
		"operator":                 {kind: flagValue},
		"confirm":                  {kind: flagBool},
		"json":                     {kind: flagBool},
	})
	if err != nil {
		return homeFail(stderr, err)
	}
	if len(flags.positional) != 0 {
		return homeFail(stderr, usagef("home export takes no positional arguments (got %q)", strings.Join(flags.positional, " ")))
	}
	home, err := homeResolveFlag(flags, lookupEnv, "export")
	if err != nil {
		return homeFail(stderr, err)
	}
	if strings.TrimSpace(flags.values["out"]) == "" {
		return homeFail(stderr, usagef("home export requires --out <dir>"))
	}
	result, err := portable.Export(portable.ExportOptions{
		Home:                   home,
		Out:                    flags.values["out"],
		AdapterStore:           flags.values["adapters"],
		MemoryDB:               flags.values["memory-db"],
		Operator:               flags.values["operator"],
		IncludeWeightsMetadata: flags.bools["include-weights-metadata"],
		AllowLiveSource:        flags.bools["allow-live-source"],
		Confirm:                flags.bools["confirm"],
	})
	if err != nil {
		return homeFail(stderr, err)
	}
	if flags.bools["json"] {
		return writeJSON(stdout, stderr, result)
	}
	printExportResult(stdout, result)
	return exitOK
}

func printExportResult(stdout io.Writer, result *portable.ExportResult) {
	printField(stdout, "bundle", result.Bundle)
	printField(stdout, "bundle-id", result.BundleID)
	printField(stdout, "line-id", result.LineID)
	printField(stdout, "created", result.CreatedAt)
	if result.Operator != "" {
		printField(stdout, "operator", result.Operator)
	}
	printField(stdout, "read-only-source", strconv.FormatBool(result.ReadOnlySource))
	if result.LiveFence != "" {
		printField(stdout, "live-fence", result.LiveFence)
	}
	printField(stdout, "manifest-sha256", result.ManifestSHA256)
	printField(stdout, "files", strconv.Itoa(result.Files))
	printField(stdout, "total-bytes", strconv.FormatInt(result.TotalBytes, 10))
	printField(stdout, "journal", fmt.Sprintf("%d file(s), %d event(s), %d byte(s)", result.Counts.JournalFiles, result.Counts.JournalEntries, result.Counts.JournalBytes))
	printField(stdout, "memory", fmt.Sprintf("%d entr(ies), %d active", result.Counts.MemoryEntries, result.Counts.MemoryActive))
	printField(stdout, "board", fmt.Sprintf("present=%t notes=%d self=%t", result.Counts.BoardState == 1, result.Counts.BoardNotes, result.Counts.BoardSelf == 1))
	printField(stdout, "adapters", fmt.Sprintf("%d entr(ies), %d active", result.Counts.Adapters, result.Counts.AdapterActive))
	printField(stdout, "weights", fmt.Sprintf("included=false metadata=%t", result.WeightsMetadata))
	printField(stdout, "excluded-detected", strings.Join(result.ExcludedDetected, ", "))
	printField(stdout, "self-verify", result.VerifyResult)
	printField(stdout, "next", result.ContinuityCommand)
	printField(stdout, "RESULT", "EXPORTED")
	for _, line := range []string{
		"source home was read-only; nothing was written inside it",
		"no model/provider/network call was made; no weight bytes are in the bundle",
	} {
		fmt.Fprintf(stdout, "note: %s\n", line)
	}
}

func runHomeVerify(args []string, stdout, stderr io.Writer) int {
	if wantsHelp(args) {
		fmt.Fprint(stdout, homeVerifyUsage)
		return exitOK
	}
	flags, err := parseFlags(args, map[string]flagSpec{
		"in":   {kind: flagValue},
		"json": {kind: flagBool},
	})
	if err != nil {
		return homeFail(stderr, err)
	}
	bundle := flags.values["in"]
	if len(flags.positional) == 1 {
		if bundle != "" {
			return homeFail(stderr, usagef("home verify takes either a positional <bundle> or --in <bundle>, not both"))
		}
		bundle = flags.positional[0]
	} else if len(flags.positional) > 1 {
		return homeFail(stderr, usagef("home verify expects exactly one bundle path"))
	}
	if strings.TrimSpace(bundle) == "" {
		return homeFail(stderr, usagef("home verify requires a <bundle> path"))
	}
	report, err := portable.Verify(portable.VerifyOptions{BundleDir: bundle})
	if err != nil {
		return homeFail(stderr, err)
	}
	if flags.bools["json"] {
		if code := writeJSON(stdout, stderr, report); code != exitOK {
			return code
		}
	} else {
		printVerifyReport(stdout, report)
	}
	if report.Result != "PASS" {
		return exitVerification
	}
	return exitOK
}

func printVerifyReport(stdout io.Writer, report *portable.VerifyReport) {
	printField(stdout, "bundle", report.Bundle)
	printField(stdout, "bundle-id", report.BundleID)
	printField(stdout, "line-id", report.LineID)
	printField(stdout, "manifest-sha256", report.ManifestSHA256)
	printField(stdout, "manifest-matches", strconv.FormatBool(report.ManifestMatches))
	printField(stdout, "files", strconv.Itoa(report.FileCount))
	printField(stdout, "total-bytes", strconv.FormatInt(report.TotalBytes, 10))
	for _, check := range report.Checks {
		status := "ok"
		if !check.OK {
			status = "FAIL"
		}
		line := fmt.Sprintf("%s: %s", check.Name, status)
		if check.Detail != "" {
			line += " — " + check.Detail
		}
		fmt.Fprintf(stdout, "check %s\n", line)
	}
	for _, warning := range report.Warnings {
		fmt.Fprintf(stdout, "warning: %s\n", warning)
	}
	for _, issue := range report.Issues {
		if issue.Path != "" {
			fmt.Fprintf(stdout, "issue [%s] %s: %s\n", issue.Code, issue.Path, issue.Detail)
		} else {
			fmt.Fprintf(stdout, "issue [%s] %s\n", issue.Code, issue.Detail)
		}
	}
	printField(stdout, "RESULT", report.Result)
}

func runHomeImport(args []string, stdout, stderr io.Writer) int {
	if wantsHelp(args) {
		fmt.Fprint(stdout, homeImportUsage)
		return exitOK
	}
	flags, err := parseFlags(args, map[string]flagSpec{
		"in":       {kind: flagValue},
		"target":   {kind: flagValue},
		"operator": {kind: flagValue},
		"confirm":  {kind: flagBool},
		"dry-run":  {kind: flagBool},
		"replace":  {kind: flagBool},
		"json":     {kind: flagBool},
	})
	if err != nil {
		return homeFail(stderr, err)
	}
	if len(flags.positional) != 0 {
		return homeFail(stderr, usagef("home import takes no positional arguments (got %q)", strings.Join(flags.positional, " ")))
	}
	if strings.TrimSpace(flags.values["in"]) == "" {
		return homeFail(stderr, usagef("home import requires --in <bundle>"))
	}
	if strings.TrimSpace(flags.values["target"]) == "" {
		return homeFail(stderr, usagef("home import requires --target <dir>"))
	}
	result, err := portable.Import(portable.ImportOptions{
		In:       flags.values["in"],
		Target:   flags.values["target"],
		Operator: flags.values["operator"],
		Confirm:  flags.bools["confirm"],
		DryRun:   flags.bools["dry-run"],
		Replace:  flags.bools["replace"],
	})
	if err != nil {
		return homeFail(stderr, err)
	}
	if flags.bools["json"] {
		return writeJSON(stdout, stderr, result)
	}
	printImportResult(stdout, result)
	return exitOK
}

func printImportResult(stdout io.Writer, result *portable.ImportResult) {
	printField(stdout, "bundle", result.Bundle)
	printField(stdout, "target", result.Target)
	printField(stdout, "dry-run", strconv.FormatBool(result.DryRun))
	if result.Operator != "" {
		printField(stdout, "operator", result.Operator)
	}
	if result.ImportedAt != "" {
		printField(stdout, "imported-at", result.ImportedAt)
	}
	printField(stdout, "bundle-manifest-sha256", result.BundleManifestSha256)
	printField(stdout, "line-id", result.LineID)
	printField(stdout, "files", strconv.Itoa(result.FilesRestored))
	printField(stdout, "bytes", strconv.FormatInt(result.BytesRestored, 10))
	printField(stdout, "replaced", strconv.FormatBool(result.Replaced))
	if result.BackupPath != "" {
		printField(stdout, "backup", result.BackupPath)
	}
	if result.ImportRecordPath != "" {
		printField(stdout, "import-record", result.ImportRecordPath)
	}
	if result.ContinuityCommand != "" {
		printField(stdout, "next", result.ContinuityCommand)
	}
	status := "IMPORTED"
	if result.DryRun {
		status = "DRY RUN (nothing written)"
	}
	printField(stdout, "RESULT", status)
	fmt.Fprintf(stdout, "note: %s\n", result.Message)
}

func runHomeContinuity(args []string, stdout, stderr io.Writer) int {
	if wantsHelp(args) {
		fmt.Fprint(stdout, homeContinuityUsage)
		return exitOK
	}
	if len(args) == 0 {
		fmt.Fprint(stderr, homeContinuityUsage)
		return exitUsage
	}
	if args[0] != "check" {
		if strings.HasPrefix(args[0], "-") {
			return homeFail(stderr, usagef("home continuity expects the `check` subcommand: lin home continuity check [options]"))
		}
		fmt.Fprintf(stderr, "lin home continuity: unknown command %q\n\n%s", args[0], homeContinuityUsage)
		return exitUsage
	}
	return runHomeContinuityCheck(args[1:], stdout, stderr)
}

func runHomeContinuityCheck(args []string, stdout, stderr io.Writer) int {
	if wantsHelp(args) {
		fmt.Fprint(stdout, homeContinuityUsage)
		return exitOK
	}
	flags, err := parseFlags(args, map[string]flagSpec{
		"before":            {kind: flagValue},
		"after":             {kind: flagValue},
		"target":            {kind: flagValue},
		"bundle":            {kind: flagValue},
		"allow-live-source": {kind: flagBool},
		"json":              {kind: flagBool},
	})
	if err != nil {
		return homeFail(stderr, err)
	}
	if len(flags.positional) != 0 {
		return homeFail(stderr, usagef("home continuity check takes no positional arguments (got %q)", strings.Join(flags.positional, " ")))
	}
	after := strings.TrimSpace(flags.values["after"])
	if target := strings.TrimSpace(flags.values["target"]); target != "" {
		if after != "" && !strings.EqualFold(after, target) {
			return homeFail(stderr, usagef("home continuity check got different --after and --target paths"))
		}
		after = target
	}
	report, err := portable.CheckContinuity(portable.ContinuityOptions{
		Before:          flags.values["before"],
		After:           after,
		Bundle:          flags.values["bundle"],
		AllowLiveSource: flags.bools["allow-live-source"],
	})
	if err != nil {
		return homeFail(stderr, err)
	}
	if flags.bools["json"] {
		if code := writeJSON(stdout, stderr, report); code != exitOK {
			return code
		}
	} else {
		printContinuityReport(stdout, report)
	}
	if report.Result != "PASS" {
		return exitVerification
	}
	return exitOK
}

func printContinuityReport(stdout io.Writer, report *portable.ContinuityReport) {
	printField(stdout, "before", continuitySideText(report.Before))
	printField(stdout, "after", continuitySideText(report.After))
	printField(stdout, "scope", report.Scope)
	printField(stdout, "identity-keys", strings.Join(report.IdentityAnchors.Keys, ", "))
	printField(stdout, "identity-preserved", strconv.FormatBool(report.IdentityAnchors.AllPreserved))
	for _, check := range report.Checks {
		line := fmt.Sprintf("%s: %s", check.Name, check.Status)
		if check.Detail != "" {
			line += " — " + check.Detail
		}
		fmt.Fprintf(stdout, "check %s\n", line)
	}
	for _, diff := range report.Diffs {
		fmt.Fprintf(stdout, "diff: %s\n", diff)
	}
	printField(stdout, "note", report.Note)
	printField(stdout, "RESULT", report.Result)
}

func continuitySideText(side portable.ContinuitySide) string {
	text := side.Kind
	if side.Bundle != "" {
		text += " " + side.Bundle
	} else if side.Path != "" {
		text += " " + side.Path
	}
	text += fmt.Sprintf(" (line=%s, journals=%d/%d events, memory=%d entries, board=%t, adapters=%d)", side.LineID, side.JournalFiles, side.JournalEntries, side.MemoryEntries, side.BoardPresent, side.AdapterEntries)
	return text
}

func runHomeStatus(args []string, stdout, stderr io.Writer) int {
	if wantsHelp(args) {
		fmt.Fprint(stdout, homeStatusUsage)
		return exitOK
	}
	flags, err := parseFlags(args, map[string]flagSpec{
		"home":              {kind: flagValue},
		"adapters":          {kind: flagValue},
		"memory-db":         {kind: flagValue},
		"allow-live-source": {kind: flagBool},
		"json":              {kind: flagBool},
	})
	if err != nil {
		return homeFail(stderr, err)
	}
	if len(flags.positional) != 0 {
		return homeFail(stderr, usagef("home status takes no positional arguments (got %q)", strings.Join(flags.positional, " ")))
	}
	home, err := homeResolveFlag(flags, lookupEnv, "status")
	if err != nil {
		return homeFail(stderr, err)
	}
	report, err := portable.Status(portable.StatusOptions{
		Home:            home,
		AdapterStore:    flags.values["adapters"],
		MemoryDB:        flags.values["memory-db"],
		AllowLiveSource: flags.bools["allow-live-source"],
	})
	if err != nil {
		return homeFail(stderr, err)
	}
	if flags.bools["json"] {
		return writeJSON(stdout, stderr, report)
	}
	printStatusReport(stdout, report)
	return exitOK
}

func printStatusReport(stdout io.Writer, report *portable.StatusReport) {
	printField(stdout, "home", report.Home)
	printField(stdout, "read-only-source", strconv.FormatBool(report.ReadOnlySource))
	printField(stdout, "line-id", report.Line.ID)
	printField(stdout, "line-source", report.Line.Source)
	printField(stdout, "identity-keys", strings.Join(report.IdentityKeys, ", "))
	printField(stdout, "journal", fmt.Sprintf("%d file(s), %d event(s), %d byte(s)", report.Journal.Files, report.Journal.Events, report.Journal.Bytes))
	if report.Memory != nil {
		printField(stdout, "memory", fmt.Sprintf("%d entr(ies), %d active, %d bytes, digest %s", report.Memory.Entries, report.Memory.Active, report.Memory.Bytes, shortValue(report.Memory.LogicalDigest)))
	} else {
		printField(stdout, "memory", "absent")
	}
	if report.Board != nil {
		printField(stdout, "board", fmt.Sprintf("present: notes=%d unread=%d self=%t", report.Board.Notes, report.Board.Unread, report.Board.SelfPresent))
	} else {
		printField(stdout, "board", "absent")
	}
	if report.Adapters != nil {
		printField(stdout, "adapters", fmt.Sprintf("%d entr(ies), active=%s, base=%s, legacy=%t", len(report.Adapters.Entries), strings.Join(report.Adapters.Active, ","), adapterBaseValue(report.Adapters), report.Adapters.Legacy))
	} else {
		printField(stdout, "adapters", "absent")
	}
	if report.Books != nil {
		printField(stdout, "books", fmt.Sprintf("%d file(s), %d entr(ies)", len(report.Books.Files), report.Books.Entries))
	} else {
		printField(stdout, "books", "absent")
	}
	if report.ImportRecord != nil {
		printField(stdout, "import-record", fmt.Sprintf("importedAt=%s operator=%s bundle=%s", report.ImportRecord.ImportedAt, report.ImportRecord.Operator, shortValue(report.ImportRecord.BundleManifestSha256)))
		if report.ImportRecord.Backup != nil {
			printField(stdout, "backup", report.ImportRecord.Backup.Path)
		}
	} else {
		printField(stdout, "import-record", "none")
	}
	printField(stdout, "exportable", strconv.FormatBool(report.Exportable))
	for _, warning := range report.Warnings {
		fmt.Fprintf(stdout, "warning: %s\n", warning)
	}
}

func adapterBaseValue(adapters *portable.AdaptersSummary) string {
	if adapters == nil || adapters.Base == nil {
		return "none"
	}
	return adapters.Base.Model + " @ " + shortValue(adapters.Base.Revision)
}

func shortValue(value string) string {
	if len(value) <= 12 {
		return value
	}
	return value[:12]
}
