// Command lin is the minimal Linhome harness. M0 ships the offline journal
// tooling (inspect, verify, segment, stitch v4 session journals); M1 ships the
// isolated workshop chat (lin chat).
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/linhome/lin/internal/journal"
)

// CLI exit codes, matching tools/journal/segment-journal.ps1.
const (
	exitOK           = 0
	exitRuntime      = 1
	exitUsage        = 2
	exitVerification = 3
	exitRefusal      = 4
)

const rootUsage = `lin ` + journal.Version + ` — minimal Linhome harness (M0 journal tooling, M1 workshop chat, M7 terminal UI, local runtime, M5 memory, M13 migration doctor, M15/M17 distributed line, M18 home/worker boundary, M19/M20 line board, M21 adapter factory, M22 Lin state indicator, M24 adapter bank + router, M25 portable home, M26.0 offline self-edit protocol)

usage:
  lin journal inspect <file> [--json] [--encoding zstd|none]
  lin journal verify <file|archive-dir> [--require-complete] [--encoding zstd|none]
  lin journal segment <file> --out <dir> [--segment-events N] [--segment-bytes N]
                           [--allow-copy] [--allow-torn-tail]
  lin journal stitch <archive-dir> --out <file>
  lin chat [options] [task words...]
  lin tui [options]
  lin board [status|note|task|busy|free|worklog|context|brain|self] [--live [--session <id>]] [options]
  lin compact --session-id <id> [options]
  lin local <list|check|fetch|start|stop|status|test> [options]
  lin doctor --home <dir> [--json] [--local-cache <dir>] [--memory-db <path>]
  lin node <init|status|sync|claim|checkpoint|release|content|key> [options]
  lin worker run --work <work-dir> [--allow <name=path>]... [--json]
  lin dispatch [options]     run one bounded task in an untrusted worker process
  lin adapters <build-dataset|train|eval|promote|rollback|list> [options]
  lin adapters bank <add|import|list|show|activate|deactivate|route|export|rollback|remove|verify|eval|status> [options]
  lin home <export|verify|import|continuity|status> [options]
  lin self <state-note|observer|plan|checkpoint|drift|log|status> [options]
  lin version

exit codes: 0 ok, 1 runtime failure, 2 usage/invalid input,
            3 verification/data failure, 4 safety refusal
`

const journalUsage = `lin journal — offline v4 session journal tooling

commands:
  inspect <file>   print header, frame/event counts, seq range, times, digests
  verify <path>    verify a journal file or a dsh-journal-segments archive
  segment <file>   split a journal into frame-aligned volumes + manifest
  stitch <dir>     verify an archive and rebuild the byte-identical journal

run "lin journal <command> --help" for command options
`

const inspectUsage = `usage: lin journal inspect <file> [--json] [--encoding zstd|none]

Read-only. Prints the session header metadata, complete-frame count, event
count, seq range, first/last event timestamps, container and logical digests,
and any torn final frame.
`

const verifyUsage = `usage: lin journal verify <file|archive-dir> [--require-complete] [--encoding zstd|none]

For a journal file: decodes every complete Zstandard frame, parses every row
envelope, checks the v4 header and seq contiguity, and reports a torn final
frame. For an archive directory: checks the manifest digest, every segment's
size/hash/offset, every segment's decode, contiguous seq ranges, and a fresh
byte-identical stitch plus its event-sequence digest.

--require-complete turns a torn tail into a verification failure.
`

const segmentUsage = `usage: lin journal segment <file> --out <dir> [options]

Splits one logical v4 journal into frame-aligned physical volumes plus
manifest.json / manifest.sha256. The source is never modified.

options:
  --out <dir>            new or empty directory that receives the archive
  --segment-events N     soft events-per-segment target (default 512)
  --segment-bytes N      soft source-bytes-per-segment target (default 4194304)
  --allow-copy           live input: copy first, verify the copy, archive the copy
  --allow-torn-tail      archive only the complete prefix of a torn-tail journal
`

const stitchUsage = `usage: lin journal stitch <archive-dir> --out <file>

Verifies the archive first (manifest, segments, seq ranges, logical sequence
digest), then writes the stitched journal. The output must not exist and must
not be under a live sessions path.
`

// cliError carries an explicit exit code for CLI-side failures.
type cliError struct {
	code    int
	message string
}

func (e *cliError) Error() string { return e.message }

func usagef(format string, args ...any) error {
	return &cliError{code: exitUsage, message: fmt.Sprintf(format, args...)}
}

func main() {
	os.Exit(runWithInput(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	return runWithInput(args, os.Stdin, stdout, stderr)
}

func runWithInput(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, rootUsage)
		return exitUsage
	}
	switch args[0] {
	case "version", "--version", "-v":
		fmt.Fprintf(stdout, "lin %s\n", journal.Version)
		return exitOK
	case "help", "--help", "-h":
		fmt.Fprint(stdout, rootUsage)
		return exitOK
	case "journal":
		return runJournal(args[1:], stdout, stderr)
	case "chat":
		return runChat(args[1:], stdin, stdout, stderr)
	case "tui":
		return runTUI(args[1:], stdin, stdout, stderr)
	case "board":
		return runBoard(args[1:], stdin, stdout, stderr)
	case "compact":
		return runCompact(args[1:], stdout, stderr)
	case "local":
		return runLocal(args[1:], stdout, stderr)
	case "doctor":
		return runDoctor(args[1:], stdout, stderr)
	case "node":
		return runNode(args[1:], stdout, stderr)
	case "worker":
		return runWorker(args[1:], stdout, stderr)
	case "dispatch":
		return runDispatch(args[1:], stdout, stderr)
	case "adapters":
		return runAdapters(args[1:], stdout, stderr)
	case "home":
		return runHome(args[1:], stdout, stderr)
	case "self":
		return runSelf(args[1:], stdin, stdout, stderr)
	default:
		fmt.Fprintf(stderr, "lin: unknown command %q\n\n%s", args[0], rootUsage)
		return exitUsage
	}
}

func runJournal(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, journalUsage)
		return exitUsage
	}
	switch args[0] {
	case "help", "--help", "-h":
		fmt.Fprint(stdout, journalUsage)
		return exitOK
	case "inspect":
		return runInspect(args[1:], stdout, stderr)
	case "verify":
		return runVerify(args[1:], stdout, stderr)
	case "segment":
		return runSegment(args[1:], stdout, stderr)
	case "stitch":
		return runStitch(args[1:], stdout, stderr)
	default:
		fmt.Fprintf(stderr, "lin journal: unknown command %q\n\n%s", args[0], journalUsage)
		return exitUsage
	}
}

// classifyExitCode maps an error onto the shared CLI exit contract: 1 runtime,
// 2 usage/invalid input, 3 verification/data, 4 safety refusal.
func classifyExitCode(err error) int {
	code := exitRuntime
	var commandError *cliError
	switch {
	case errors.As(err, &commandError):
		code = commandError.code
	case journal.IsUsage(err):
		code = exitUsage
	case journal.IsData(err):
		code = exitVerification
	case journal.IsRefusal(err):
		code = exitRefusal
	}
	return code
}

// fail prints err and returns the matching exit code.
func fail(stderr io.Writer, err error) int {
	code := classifyExitCode(err)
	fmt.Fprintf(stderr, "lin journal: %v\n", err)
	return code
}

type flagKind int

const (
	flagBool flagKind = iota
	flagValue
)

type flagSpec struct {
	kind flagKind
}

type parsedFlags struct {
	values     map[string]string
	multi      map[string][]string
	bools      map[string]bool
	positional []string
}

// parseFlags accepts --name value, --name=value, and boolean --name flags in
// any position. Unknown options are usage errors.
func parseFlags(args []string, spec map[string]flagSpec) (*parsedFlags, error) {
	parsed := &parsedFlags{
		values: make(map[string]string),
		multi:  make(map[string][]string),
		bools:  make(map[string]bool),
	}
	for index := 0; index < len(args); index++ {
		token := args[index]
		if token == "--" {
			parsed.positional = append(parsed.positional, args[index+1:]...)
			break
		}
		if len(token) > 1 && token[0] == '-' {
			name := strings.TrimLeft(token, "-")
			inlineValue := ""
			hasInlineValue := false
			if equals := strings.IndexByte(name, '='); equals >= 0 {
				inlineValue = name[equals+1:]
				name = name[:equals]
				hasInlineValue = true
			}
			definition, known := spec[name]
			if !known {
				return nil, usagef("unknown option %q", token)
			}
			if definition.kind == flagBool {
				if hasInlineValue {
					return nil, usagef("option %q does not take a value", token)
				}
				parsed.bools[name] = true
				continue
			}
			if hasInlineValue {
				parsed.values[name] = inlineValue
				parsed.multi[name] = append(parsed.multi[name], inlineValue)
				continue
			}
			if index+1 >= len(args) || (len(args[index+1]) > 1 && args[index+1][0] == '-') {
				return nil, usagef("option %q requires a value", token)
			}
			parsed.values[name] = args[index+1]
			parsed.multi[name] = append(parsed.multi[name], args[index+1])
			index++
			continue
		}
		parsed.positional = append(parsed.positional, token)
	}
	return parsed, nil
}

func wantsHelp(args []string) bool {
	for _, arg := range args {
		if arg == "--help" || arg == "-h" {
			return true
		}
	}
	return false
}

func parsePositiveInteger(name, value string) (int64, error) {
	number, err := strconv.ParseInt(value, 10, 64)
	if err != nil || number < 1 {
		return 0, usagef("option %s must be a positive integer (got %q)", name, value)
	}
	return number, nil
}

func writeJSON(stdout, stderr io.Writer, value any) int {
	encoder := json.NewEncoder(stdout)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return fail(stderr, err)
	}
	return exitOK
}

func printField(writer io.Writer, name, value string) {
	fmt.Fprintf(writer, "%-24s %s\n", name+":", value)
}

func optionalBoolText(value *bool) string {
	if value == nil {
		return "<none>"
	}
	return strconv.FormatBool(*value)
}

func optionalIntegerText(value *int64) string {
	if value == nil {
		return "<none>"
	}
	return strconv.FormatInt(*value, 10)
}

func optionalStringText(value *string) string {
	if value == nil {
		return "<none>"
	}
	return *value
}

func seqRangeText(first, last *int64) string {
	if first == nil || last == nil {
		return "<none>"
	}
	return fmt.Sprintf("%d..%d", *first, *last)
}

func timestampText(value *int64) string {
	if value == nil {
		return "<none>"
	}
	return fmt.Sprintf("%d (%s)", *value, journal.FormatTimestamp(*value))
}

func tornTailText(offset *int64, totalBytes int64) string {
	if offset == nil {
		return "none"
	}
	return fmt.Sprintf("yes offset=%d bytes=%d", *offset, totalBytes-*offset)
}

func tornTailTextFromRecord(torn *journal.TornTail) string {
	if torn == nil {
		return "none"
	}
	return fmt.Sprintf("yes offset=%d bytes=%d", torn.Offset, torn.Bytes)
}

func headerSummary(header *journal.Header) string {
	if header == nil {
		return "<none>"
	}
	return fmt.Sprintf("type=%s version=%d id=%s createdAt=%d (%s) isSeeded=%s delegationDepth=%s",
		header.Type, header.Version, header.ID, header.CreatedAt, journal.FormatTimestamp(header.CreatedAt),
		optionalBoolText(header.IsSeeded), optionalIntegerText(header.DelegationDepth))
}

func runInspect(args []string, stdout, stderr io.Writer) int {
	if wantsHelp(args) {
		fmt.Fprint(stdout, inspectUsage)
		return exitOK
	}
	flags, err := parseFlags(args, map[string]flagSpec{
		"json":     {kind: flagBool},
		"encoding": {kind: flagValue},
	})
	if err != nil {
		return fail(stderr, err)
	}
	if len(flags.positional) != 1 {
		return fail(stderr, usagef("inspect expects exactly one journal file path"))
	}
	decoded, path, err := journal.LoadJournal(flags.positional[0], flags.values["encoding"])
	if err != nil {
		return fail(stderr, err)
	}
	if flags.bools["json"] {
		return writeJSON(stdout, stderr, decoded)
	}
	printField(stdout, "file", path)
	printField(stdout, "encoding", decoded.Encoding)
	printField(stdout, "bytes", strconv.FormatInt(decoded.Bytes, 10))
	printField(stdout, "sha256", decoded.Sha256)
	printField(stdout, "complete-bytes", strconv.FormatInt(decoded.CompleteBytes, 10))
	printField(stdout, "complete-sha256", decoded.CompleteSha256)
	printField(stdout, "torn-tail", tornTailText(decoded.TornStart, decoded.Bytes))
	if decoded.Encoding == journal.EncodingZstd {
		printField(stdout, "frame-count", strconv.FormatInt(decoded.FrameCount, 10))
	} else {
		printField(stdout, "line-count", strconv.FormatInt(decoded.LineCount, 10))
	}
	printField(stdout, "header", headerSummary(decoded.Header))
	if decoded.Header != nil {
		printField(stdout, "header-cwd", optionalStringText(decoded.Header.Cwd))
		printField(stdout, "header-parent-session", optionalStringText(decoded.Header.ParentSession))
		printField(stdout, "header-origin", optionalStringText(decoded.Header.Origin))
		printField(stdout, "header-agent-preset", optionalStringText(decoded.Header.AgentPreset))
		printField(stdout, "header-line-sha256", decoded.HeaderLineSha256)
	}
	printField(stdout, "events", strconv.FormatInt(decoded.EventCount, 10))
	printField(stdout, "seq-range", seqRangeText(decoded.FirstSeq, decoded.LastSeq))
	printField(stdout, "first-event-time", timestampText(decoded.FirstEventTime))
	printField(stdout, "last-event-time", timestampText(decoded.LastEventTime))
	printField(stdout, "event-sequence-sha256", decoded.EventSequenceSha256)
	return exitOK
}

func runVerify(args []string, stdout, stderr io.Writer) int {
	if wantsHelp(args) {
		fmt.Fprint(stdout, verifyUsage)
		return exitOK
	}
	flags, err := parseFlags(args, map[string]flagSpec{
		"require-complete": {kind: flagBool},
		"encoding":         {kind: flagValue},
	})
	if err != nil {
		return fail(stderr, err)
	}
	if len(flags.positional) != 1 {
		return fail(stderr, usagef("verify expects exactly one journal file or archive directory path"))
	}
	target := flags.positional[0]
	info, err := os.Stat(target)
	if err != nil {
		if os.IsNotExist(err) {
			return fail(stderr, usagef("path does not exist: %s", target))
		}
		return fail(stderr, fmt.Errorf("stat %s: %w", target, err))
	}
	if info.IsDir() {
		if flags.values["encoding"] != "" {
			return fail(stderr, usagef("--encoding applies to journal files, not archive directories"))
		}
		verified, err := journal.VerifyArchive(target, "")
		if err != nil {
			return fail(stderr, err)
		}
		printField(stdout, "archive", verified.Dir)
		printField(stdout, "manifest-sha256", "ok "+verified.ManifestSha256)
		printField(stdout, "format", fmt.Sprintf("%s v%d", verified.Format, verified.FormatVersion))
		printField(stdout, "source-encoding", verified.Encoding)
		printField(stdout, "source-bytes", strconv.FormatInt(verified.SourceBytes, 10))
		printField(stdout, "source-sha256", verified.SourceSha256)
		printField(stdout, "torn-tail", tornTailTextFromRecord(verified.TornTail))
		printField(stdout, "segments", fmt.Sprintf("%d (size, sha256, source offset ok)", verified.SegmentCount))
		printField(stdout, "decode", "ok (every segment complete; header only in segment 1)")
		printField(stdout, "seq-contiguity", fmt.Sprintf("ok %s (%d events)", seqRangeText(verified.FirstSeq, verified.LastSeq), verified.EventCount))
		printField(stdout, "stitch-mode", verified.StitchMode)
		printField(stdout, "stitch-bytes", strconv.FormatInt(verified.StitchedBytes, 10))
		printField(stdout, "stitch-sha256", verified.StitchedSha256)
		printField(stdout, "event-sequence-sha256", verified.EventSequenceSha256)
		printField(stdout, "RESULT", "VERIFIED")
		return exitOK
	}
	decoded, path, err := journal.VerifyJournal(target, flags.values["encoding"], flags.bools["require-complete"])
	if err != nil {
		return fail(stderr, err)
	}
	printField(stdout, "file", path)
	printField(stdout, "encoding", decoded.Encoding)
	printField(stdout, "bytes", strconv.FormatInt(decoded.Bytes, 10))
	printField(stdout, "sha256", decoded.Sha256)
	if decoded.Encoding == journal.EncodingZstd {
		printField(stdout, "frames", fmt.Sprintf("%d complete", decoded.FrameCount))
	} else {
		printField(stdout, "lines", fmt.Sprintf("%d complete", decoded.LineCount))
	}
	printField(stdout, "torn-tail", tornTailText(decoded.TornStart, decoded.Bytes))
	printField(stdout, "header", headerSummary(decoded.Header))
	printField(stdout, "seq-contiguity", fmt.Sprintf("ok %s (%d events)", seqRangeText(decoded.FirstSeq, decoded.LastSeq), decoded.EventCount))
	printField(stdout, "event-sequence-sha256", decoded.EventSequenceSha256)
	if decoded.TornStart != nil {
		printField(stdout, "RESULT", "VERIFIED WITH TORN TAIL")
	} else {
		printField(stdout, "RESULT", "VERIFIED")
	}
	return exitOK
}

func runSegment(args []string, stdout, stderr io.Writer) int {
	if wantsHelp(args) {
		fmt.Fprint(stdout, segmentUsage)
		return exitOK
	}
	flags, err := parseFlags(args, map[string]flagSpec{
		"out":             {kind: flagValue},
		"segment-events":  {kind: flagValue},
		"segment-bytes":   {kind: flagValue},
		"allow-copy":      {kind: flagBool},
		"allow-torn-tail": {kind: flagBool},
	})
	if err != nil {
		return fail(stderr, err)
	}
	if len(flags.positional) != 1 {
		return fail(stderr, usagef("segment expects exactly one journal file path"))
	}
	outputDir := flags.values["out"]
	if outputDir == "" {
		return fail(stderr, usagef("missing required option --out"))
	}
	segmentEvents := int64(journal.DefaultSegmentEvents)
	if value, present := flags.values["segment-events"]; present {
		segmentEvents, err = parsePositiveInteger("--segment-events", value)
		if err != nil {
			return fail(stderr, err)
		}
	}
	segmentBytes := int64(journal.DefaultSegmentBytes)
	if value, present := flags.values["segment-bytes"]; present {
		segmentBytes, err = parsePositiveInteger("--segment-bytes", value)
		if err != nil {
			return fail(stderr, err)
		}
	}
	result, err := journal.Segment(flags.positional[0], journal.SegmentOptions{
		OutputDir:     outputDir,
		SegmentEvents: segmentEvents,
		SegmentBytes:  segmentBytes,
		AllowLiveCopy: flags.bools["allow-copy"],
		AllowTornTail: flags.bools["allow-torn-tail"],
	})
	if err != nil {
		return fail(stderr, err)
	}
	printField(stdout, "source", result.SourcePath)
	printField(stdout, "encoding", result.Encoding)
	printField(stdout, "source-bytes", strconv.FormatInt(result.SourceBytes, 10))
	printField(stdout, "source-sha256", result.SourceSha256)
	if result.ArchivedCopy != "" {
		printField(stdout, "source-copy", fmt.Sprintf("%s (copy sha256 %s equals the pre-copy source sha256)", result.ArchivedCopy, result.ArchivedCopySha256))
	}
	printField(stdout, "torn-tail", tornTailTextFromRecord(result.TornTail))
	printField(stdout, "events", fmt.Sprintf("%d (%s)", result.EventCount, seqRangeText(result.FirstSeq, result.LastSeq)))
	printField(stdout, "segments", strconv.Itoa(result.Segments))
	printField(stdout, "archive", result.OutputDir)
	printField(stdout, "manifest-sha256", result.ManifestSha256)
	printField(stdout, "stitch-mode", result.StitchMode)
	printField(stdout, "stitch-bytes", strconv.FormatInt(result.StitchBytes, 10))
	printField(stdout, "stitch-sha256", result.StitchSha256)
	printField(stdout, "event-sequence-sha256", result.EventSequenceSha256)
	if result.ArchivedCopy != "" {
		if result.SourceAppended {
			printField(stdout, "source-unchanged", "live session appended after the verified copy; archive is from the copy")
		} else {
			printField(stdout, "source-unchanged", "yes (verified copy sha256 "+result.SourceSha256+")")
		}
	} else {
		printField(stdout, "source-unchanged", "yes (re-hashed after archiving: sha256 "+result.SourceSha256+")")
	}
	printField(stdout, "RESULT", "ARCHIVED")
	return exitOK
}

func runStitch(args []string, stdout, stderr io.Writer) int {
	if wantsHelp(args) {
		fmt.Fprint(stdout, stitchUsage)
		return exitOK
	}
	flags, err := parseFlags(args, map[string]flagSpec{
		"out": {kind: flagValue},
	})
	if err != nil {
		return fail(stderr, err)
	}
	if len(flags.positional) != 1 {
		return fail(stderr, usagef("stitch expects exactly one archive directory path"))
	}
	outputPath := flags.values["out"]
	if outputPath == "" {
		return fail(stderr, usagef("missing required option --out"))
	}
	verified, err := journal.VerifyArchive(flags.positional[0], outputPath)
	if err != nil {
		return fail(stderr, err)
	}
	printField(stdout, "archive", verified.Dir)
	printField(stdout, "manifest-sha256", "ok "+verified.ManifestSha256)
	printField(stdout, "segments", fmt.Sprintf("%d verified", verified.SegmentCount))
	printField(stdout, "stitch-mode", verified.StitchMode)
	printField(stdout, "stitch-bytes", strconv.FormatInt(verified.StitchedBytes, 10))
	printField(stdout, "stitch-sha256", verified.StitchedSha256)
	printField(stdout, "event-sequence-sha256", verified.EventSequenceSha256)
	printField(stdout, "output", verified.OutputPath)
	if verified.StitchMode == "byte-identical" {
		printField(stdout, "RESULT", "STITCHED (byte-identical to the source journal)")
	} else {
		printField(stdout, "RESULT", "STITCHED (byte-identical to the complete source prefix)")
	}
	return exitOK
}
