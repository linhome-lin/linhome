package portable

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// ContinuityOptions configures `lin home continuity check`.
type ContinuityOptions struct {
	// Before is the source home to compare. It is ignored when Bundle is set.
	Before string
	// After is the target home to compare (required).
	After string
	// Bundle, when set, uses the verified bundle's manifest state as the
	// "before" side instead of a source home.
	Bundle string
	// AllowLiveSource permits reading homes that overlap live fences (read-only;
	// never-fences are still refused).
	AllowLiveSource bool
	Now             func() time.Time
}

// CheckContinuity compares the data continuity of a source/bundle and a target
// home. It reports PASS when every compared datum matches and DIFF otherwise.
// It is strictly data continuity: it does not claim subjective continuity,
// identity of experience, or absence of another copy.
func CheckContinuity(opts ContinuityOptions) (*ContinuityReport, error) {
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	if strings.TrimSpace(opts.After) == "" {
		return nil, usageError("continuity check requires --after <home> (or --target <home>)")
	}
	if strings.TrimSpace(opts.Before) != "" && strings.TrimSpace(opts.Bundle) != "" {
		return nil, usageError("continuity check takes either --before <home> or --bundle <bundle>, not both")
	}
	if strings.TrimSpace(opts.Before) == "" && strings.TrimSpace(opts.Bundle) == "" {
		return nil, usageError("continuity check requires --before <home> or --bundle <bundle> as the source side")
	}

	afterPath, _, err := resolvePath(opts.After, "after home", opts.AllowLiveSource)
	if err != nil {
		return nil, err
	}
	if err := requireRealDir(afterPath, "after home"); err != nil {
		return nil, err
	}
	afterScan, err := scanHome(ScanOptions{Home: afterPath, Now: now})
	if err != nil {
		return nil, err
	}

	var beforeState HomeState
	beforeSide := ContinuitySide{Kind: "home"}
	if strings.TrimSpace(opts.Bundle) != "" {
		bundle, _, resolveErr := resolvePath(opts.Bundle, "bundle", false)
		if resolveErr != nil {
			return nil, resolveErr
		}
		if err := requireRealDir(bundle, "bundle"); err != nil {
			return nil, err
		}
		report, verifyErr := Verify(VerifyOptions{BundleDir: bundle, Now: now})
		if verifyErr != nil {
			return nil, verifyErr
		}
		if report.Result != "PASS" {
			return nil, dataError("continuity check: bundle failed verification: " + summarizeIssues(report.Issues))
		}
		manifest, _, err := readVerifiedManifest(bundle)
		if err != nil {
			return nil, err
		}
		beforeState = HomeState{
			Line:     manifest.Line,
			Anchors:  manifest.Anchors,
			Journal:  manifest.Journal,
			Memory:   manifest.Memory,
			Board:    manifest.Board,
			Adapters: manifest.Adapters,
			Books:    manifest.Books,
		}
		beforeSide = ContinuitySide{Kind: "bundle-home", Bundle: bundle, Path: filepath.Join(bundle, HomeDirName)}
	} else {
		beforePath, _, resolveErr := resolvePath(opts.Before, "before home", opts.AllowLiveSource)
		if resolveErr != nil {
			return nil, resolveErr
		}
		if err := requireRealDir(beforePath, "before home"); err != nil {
			return nil, err
		}
		beforeScan, scanErr := scanHome(ScanOptions{Home: beforePath, Now: now})
		if scanErr != nil {
			return nil, scanErr
		}
		beforeState = beforeScan.State
		beforeSide.Path = beforePath
	}
	afterSide := ContinuitySide{Kind: "home", Path: afterPath}

	afterState := afterScan.State
	checks, diffs, anchors := compareContinuityStates(beforeState, afterState)
	beforeSide = fillContinuitySide(beforeSide, beforeState)
	afterSide = fillContinuitySide(afterSide, afterState)
	report := &ContinuityReport{
		SchemaVersion:   SchemaVersion,
		Kind:            Kind,
		Tool:            Tool,
		ToolVersion:     ToolVersion,
		Action:          "continuity check",
		Scope:           "data-only (not subjective continuity)",
		Result:          "PASS",
		Before:          beforeSide,
		After:           afterSide,
		IdentityAnchors: anchors,
		Checks:          checks,
		Diffs:           diffs,
		Note:            ContinuityScope,
		CheckedAt:       nowUTC(now),
	}
	if len(diffs) > 0 {
		report.Result = "DIFF"
	}
	return report, nil
}

// fillContinuitySide adds the summary fields to one side descriptor.
func fillContinuitySide(side ContinuitySide, state HomeState) ContinuitySide {
	side.LineID = state.Line.ID
	side.JournalFiles = state.Journal.Files
	side.JournalEntries = state.Journal.Events
	side.BoardPresent = state.Board != nil
	side.AdapterEntries = 0
	if state.Adapters != nil {
		side.AdapterEntries = len(state.Adapters.Entries)
	}
	if state.Memory != nil {
		side.MemoryEntries = state.Memory.Entries
	}
	side.AnchorKeys = append([]string(nil), state.Anchors.IdentityKeys...)
	return side
}

// compareContinuityStates compares two home states and returns checks, human
// diff lines and the identity-anchor report.
func compareContinuityStates(before, after HomeState) ([]ContinuityCheck, []string, IdentityAnchorReport) {
	checks := make([]ContinuityCheck, 0, 16)
	diffs := make([]string, 0)
	add := func(name, status, beforeValue, afterValue, detail string) {
		checks = append(checks, ContinuityCheck{Name: name, Status: status, Before: beforeValue, After: afterValue, Detail: detail})
		if status != "match" {
			line := name + ": " + detail
			if detail == "" {
				line = name + ": differs"
			}
			diffs = append(diffs, line)
		}
	}
	match := func(name, beforeValue, afterValue, detail string) {
		add(name, "match", beforeValue, afterValue, detail)
	}
	diff := func(name, beforeValue, afterValue, detail string) {
		add(name, "diff", beforeValue, afterValue, detail)
	}

	// 1. Line identity.
	if before.Line.ID == "" || after.Line.ID == "" || before.Line.ID != after.Line.ID {
		detail := fmt.Sprintf("line id differs (before %q, after %q)", before.Line.ID, after.Line.ID)
		if before.Line.ID == "" {
			detail = "before side has no line id (missing line.json and anchors)"
		} else if after.Line.ID == "" {
			detail = "after side has no line id (missing line.json and anchors)"
		}
		diff("line.identity", before.Line.ID, after.Line.ID, detail)
	} else if before.Line.Name != after.Line.Name || before.Line.CreatedAt != after.Line.CreatedAt {
		diff("line.identity", before.Line.ID, after.Line.ID, fmt.Sprintf("line id matches but name/createdAt differ (before %q/%q, after %q/%q)", before.Line.Name, before.Line.CreatedAt, after.Line.Name, after.Line.CreatedAt))
	} else {
		match("line.identity", before.Line.ID, after.Line.ID, "line id, name and createdAt match")
	}

	// 2. Anchors (AGENTS.md required; LIN-ANCHORS*, PLAN.md, README.md optional).
	agentsPreserved := false
	switch {
	case before.Anchors.Agents == nil && after.Anchors.Agents == nil:
		diff("anchors.agents", "absent", "absent", "AGENTS.md is missing on both sides; identity anchors are not present")
	case before.Anchors.Agents == nil:
		diff("anchors.agents", "absent", after.Anchors.Agents.Sha256, "before side has no AGENTS.md identity anchor")
	case after.Anchors.Agents == nil:
		diff("anchors.agents", before.Anchors.Agents.Sha256, "absent", "after side is missing AGENTS.md; identity anchors were lost")
	case after.Anchors.Agents.Sha256 != before.Anchors.Agents.Sha256 || after.Anchors.Agents.Bytes != before.Anchors.Agents.Bytes:
		diff("anchors.agents", before.Anchors.Agents.Sha256, after.Anchors.Agents.Sha256, "AGENTS.md content differs; identity anchors changed")
	default:
		agentsPreserved = true
		match("anchors.agents", before.Anchors.Agents.Sha256, after.Anchors.Agents.Sha256, "AGENTS.md present and byte-identical")
	}

	linPreserved := compareAnchorList("anchors.lin-anchors", "LIN-ANCHORS*", before.Anchors.LinAnchors, after.Anchors.LinAnchors, add, match, diff)
	planPreserved := compareAnchorSingle("anchors.plan", "PLAN.md", before.Anchors.Plan, after.Anchors.Plan, add, match, diff)
	readmePreserved := compareAnchorSingle("anchors.readme", "README.md", before.Anchors.Readme, after.Anchors.Readme, add, match, diff)

	// 3. Board self (identity anchor key) and board state.
	boardSelfPreserved := false
	switch {
	case before.Anchors.BoardSelf && after.Anchors.BoardSelf:
		if before.Anchors.BoardSelfSha256 == after.Anchors.BoardSelfSha256 {
			boardSelfPreserved = true
			match("identity.board-self", before.Anchors.BoardSelfSha256, after.Anchors.BoardSelfSha256, "board self block present and identical")
		} else {
			diff("identity.board-self", before.Anchors.BoardSelfSha256, after.Anchors.BoardSelfSha256, "board self block changed (self report/auto differs)")
		}
	case before.Anchors.BoardSelf && !after.Anchors.BoardSelf:
		diff("identity.board-self", before.Anchors.BoardSelfSha256, "absent", "board self block was lost after the move")
	case !before.Anchors.BoardSelf && after.Anchors.BoardSelf:
		diff("identity.board-self", "absent", after.Anchors.BoardSelfSha256, "a board self block appeared after the move (not present before)")
	default:
		match("identity.board-self", "absent", "absent", "board self block is not present in either side")
	}

	switch {
	case before.Board == nil && after.Board == nil:
		match("board", "absent", "absent", "board-state.json is absent on both sides")
	case before.Board == nil:
		diff("board", "absent", after.Board.Sha256, "board-state.json appeared after the move")
	case after.Board == nil:
		diff("board", before.Board.Sha256, "absent", "board-state.json is missing after the move")
	case before.Board.Sha256 == after.Board.Sha256:
		match("board", before.Board.Sha256, after.Board.Sha256, fmt.Sprintf("board-state.json is byte-identical (%d note(s), self=%t)", after.Board.Notes, after.Board.SelfPresent))
	default:
		fields := make([]string, 0, 4)
		if before.Board.Notes != after.Board.Notes || before.Board.Unread != after.Board.Unread {
			fields = append(fields, fmt.Sprintf("notes %d→%d", before.Board.Notes, after.Board.Notes))
		}
		if before.Board.Worklog != after.Board.Worklog {
			fields = append(fields, fmt.Sprintf("worklog %d→%d", before.Board.Worklog, after.Board.Worklog))
		}
		if before.Board.Availability != after.Board.Availability {
			fields = append(fields, fmt.Sprintf("availability %q→%q", before.Board.Availability, after.Board.Availability))
		}
		if before.Board.SelfPresent != after.Board.SelfPresent || before.Board.SelfSha256 != after.Board.SelfSha256 {
			fields = append(fields, "self block differs")
		}
		detail := "board-state.json differs"
		if len(fields) > 0 {
			detail += " (" + strings.Join(fields, ", ") + ")"
		}
		diff("board", before.Board.Sha256, after.Board.Sha256, detail)
	}

	// 4. Journals: per-file path, sha, events; counts.
	compareJournals(before.Journal, after.Journal, match, diff)

	// 5. Living memory: logical content digest and counts.
	switch {
	case before.Memory == nil && after.Memory == nil:
		match("memory", "absent", "absent", "no living-memory store on either side")
	case before.Memory == nil:
		diff("memory", "absent", fmt.Sprintf("%d entries", after.Memory.Entries), "a memory store appeared after the move")
	case after.Memory == nil:
		diff("memory", fmt.Sprintf("%d entries", before.Memory.Entries), "absent", "the memory store is missing after the move")
	default:
		mismatches := make([]string, 0, 4)
		if before.Memory.LogicalDigest != after.Memory.LogicalDigest {
			mismatches = append(mismatches, "logical content digest differs")
		}
		if before.Memory.Entries != after.Memory.Entries || before.Memory.Active != after.Memory.Active {
			mismatches = append(mismatches, fmt.Sprintf("entries %d→%d, active %d→%d", before.Memory.Entries, after.Memory.Entries, before.Memory.Active, after.Memory.Active))
		}
		if before.Memory.Entities != after.Memory.Entities || before.Memory.Edges != after.Memory.Edges || before.Memory.Boards != after.Memory.Boards || before.Memory.FTSRows != after.Memory.FTSRows {
			mismatches = append(mismatches, "graph/board/FTS counts differ")
		}
		if len(mismatches) > 0 {
			diff("memory", before.Memory.LogicalDigest, after.Memory.LogicalDigest, strings.Join(mismatches, "; "))
		} else {
			detail := fmt.Sprintf("%d memories (%d active), graph=%d/%d, boards=%d; logical content digest matches", after.Memory.Entries, after.Memory.Active, after.Memory.Entities, after.Memory.Edges, after.Memory.Boards)
			if before.Memory.Sha256 != after.Memory.Sha256 {
				detail += " (snapshot file bytes differ; content matches)"
			}
			match("memory", before.Memory.LogicalDigest, after.Memory.LogicalDigest, detail)
		}
	}

	// 6. Adapter pins and selection.
	adapterPresenceMatch := (before.Adapters == nil) == (after.Adapters == nil)
	switch {
	case before.Adapters == nil && after.Adapters == nil:
		match("adapters.base", "absent", "absent", "no adapter bank store on either side")
		match("adapters.entries", "absent", "absent", "no adapter entries on either side")
		match("adapters.selection", "absent", "absent", "no adapter selection on either side")
	case before.Adapters == nil:
		diff("adapters.base", "absent", adapterBaseText(after.Adapters.Base), "an adapter bank appeared after the move")
		diff("adapters.entries", "absent", fmt.Sprintf("%d entries", len(after.Adapters.Entries)), "adapter entries appeared after the move")
		diff("adapters.selection", "absent", "present", "adapter selection appeared after the move")
	case after.Adapters == nil:
		diff("adapters.base", adapterBaseText(before.Adapters.Base), "absent", "the adapter bank store is missing after the move")
		diff("adapters.entries", fmt.Sprintf("%d entries", len(before.Adapters.Entries)), "absent", "adapter entries are missing after the move")
		diff("adapters.selection", "present", "absent", "adapter selection is missing after the move")
	default:
		if before.Adapters.Base == nil && after.Adapters.Base == nil {
			match("adapters.base", "no base pin", "no base pin", "empty adapter bank on both sides (no frozen base pin)")
		} else if before.Adapters.Base != nil && after.Adapters.Base != nil &&
			before.Adapters.Base.Model == after.Adapters.Base.Model &&
			before.Adapters.Base.Revision == after.Adapters.Base.Revision &&
			(before.Adapters.Base.Fingerprint == "" || after.Adapters.Base.Fingerprint == "" || before.Adapters.Base.Fingerprint == after.Adapters.Base.Fingerprint) {
			match("adapters.base", adapterBaseText(before.Adapters.Base), adapterBaseText(after.Adapters.Base), "frozen base pin matches")
		} else {
			diff("adapters.base", adapterBaseText(before.Adapters.Base), adapterBaseText(after.Adapters.Base), "frozen base pin differs")
		}
		compareAdapterEntries(before.Adapters, after.Adapters, match, diff)
		selectionDiff := compareAdapterSelection(before.Adapters, after.Adapters)
		if selectionDiff == "" {
			match("adapters.selection", strings.Join(before.Adapters.Active, ","), strings.Join(after.Adapters.Active, ","), "active set, task mappings and session bindings match")
		} else {
			diff("adapters.selection", strings.Join(before.Adapters.Active, ","), strings.Join(after.Adapters.Active, ","), selectionDiff)
		}
	}
	_ = adapterPresenceMatch

	// 7. Optional book list.
	switch {
	case before.Books == nil && after.Books == nil:
		match("books", "absent", "absent", "no book list on either side")
	case before.Books == nil:
		diff("books", "absent", fmt.Sprintf("%d file(s)", len(after.Books.Files)), "a book list appeared after the move")
	case after.Books == nil:
		diff("books", fmt.Sprintf("%d file(s)", len(before.Books.Files)), "absent", "the book list is missing after the move")
	case booksSummariesEqual(*before.Books, *after.Books):
		match("books", fmt.Sprintf("%d file(s)", len(before.Books.Files)), fmt.Sprintf("%d file(s)", len(after.Books.Files)), fmt.Sprintf("book list matches (%d file(s), %d entr(ies))", len(after.Books.Files), after.Books.Entries))
	default:
		diff("books", fmt.Sprintf("%d file(s)/%d B", len(before.Books.Files), before.Books.Bytes), fmt.Sprintf("%d file(s)/%d B", len(after.Books.Files), after.Books.Bytes), "book list files/bytes/entries differ")
	}

	// 8. Identity anchor report.
	keys := append([]string(nil), after.Anchors.IdentityKeys...)
	identity := IdentityAnchorReport{
		AgentsPresent:     after.Anchors.Agents != nil,
		LinAnchorsPresent: len(after.Anchors.LinAnchors) > 0,
		BoardSelfPresent:  after.Anchors.BoardSelf,
		Keys:              keys,
		AllPreserved:      agentsPreserved && linPreserved && planPreserved && readmePreserved && boardSelfPreserved,
	}
	if after.Anchors.Agents != nil {
		identity.AgentsSha256 = after.Anchors.Agents.Sha256
	}
	if len(after.Anchors.LinAnchors) > 0 {
		var builder strings.Builder
		for _, anchor := range after.Anchors.LinAnchors {
			fmt.Fprintf(&builder, "%s=%s\n", anchor.Path, anchor.Sha256)
		}
		identity.LinAnchorsSha256 = sha256Hex([]byte(builder.String()))
	}
	if after.Anchors.BoardSelf {
		identity.BoardSelfSha256 = after.Anchors.BoardSelfSha256
	}
	return checks, diffs, identity
}

func compareAnchorSingle(name, label string, before, after *AnchorFile, add func(string, string, string, string, string), match func(string, string, string, string), diff func(string, string, string, string)) bool {
	switch {
	case before == nil && after == nil:
		match(name, "absent", "absent", label+" is not present on either side")
		return true
	case before == nil:
		diff(name, "absent", after.Sha256, label+" appeared after the move")
		return false
	case after == nil:
		diff(name, before.Sha256, "absent", label+" was lost after the move")
		return false
	case before.Sha256 == after.Sha256 && before.Bytes == after.Bytes:
		match(name, before.Sha256, after.Sha256, label+" present and byte-identical")
		return true
	default:
		diff(name, before.Sha256, after.Sha256, label+" content differs")
		return false
	}
}

func compareAnchorList(name, label string, before, after []AnchorFile, add func(string, string, string, string, string), match func(string, string, string, string), diff func(string, string, string, string)) bool {
	beforeMap := make(map[string]AnchorFile, len(before))
	for _, anchor := range before {
		beforeMap[anchor.Path] = anchor
	}
	afterMap := make(map[string]AnchorFile, len(after))
	for _, anchor := range after {
		afterMap[anchor.Path] = anchor
	}
	paths := make([]string, 0, len(beforeMap)+len(afterMap))
	seen := map[string]bool{}
	for path := range beforeMap {
		if !seen[path] {
			seen[path] = true
			paths = append(paths, path)
		}
	}
	for path := range afterMap {
		if !seen[path] {
			seen[path] = true
			paths = append(paths, path)
		}
	}
	sort.Strings(paths)
	problems := make([]string, 0)
	preserved := true
	for _, path := range paths {
		beforeAnchor, beforeOK := beforeMap[path]
		afterAnchor, afterOK := afterMap[path]
		switch {
		case beforeOK && !afterOK:
			problems = append(problems, path+" lost")
			preserved = false
		case !beforeOK && afterOK:
			problems = append(problems, path+" added")
			preserved = false
		case beforeAnchor.Sha256 != afterAnchor.Sha256 || beforeAnchor.Bytes != afterAnchor.Bytes:
			problems = append(problems, path+" changed")
			preserved = false
		}
	}
	if len(problems) > 0 {
		diff(name, fmt.Sprintf("%d file(s)", len(before)), fmt.Sprintf("%d file(s)", len(after)), label+": "+strings.Join(problems, ", "))
		return preserved
	}
	if len(before) == 0 && len(after) == 0 {
		match(name, "absent", "absent", label+" is not present on either side")
	} else {
		match(name, fmt.Sprintf("%d file(s)", len(before)), fmt.Sprintf("%d file(s)", len(after)), label+" present and byte-identical")
	}
	return true
}

func compareJournals(before, after JournalSummary, match func(string, string, string, string), diff func(string, string, string, string)) {
	beforeMap := make(map[string]SessionInfo, len(before.Sessions))
	for _, session := range before.Sessions {
		beforeMap[session.Path] = session
	}
	afterMap := make(map[string]SessionInfo, len(after.Sessions))
	for _, session := range after.Sessions {
		afterMap[session.Path] = session
	}
	paths := make([]string, 0, len(beforeMap)+len(afterMap))
	seen := map[string]bool{}
	for path := range beforeMap {
		if !seen[path] {
			seen[path] = true
			paths = append(paths, path)
		}
	}
	for path := range afterMap {
		if !seen[path] {
			seen[path] = true
			paths = append(paths, path)
		}
	}
	sort.Strings(paths)
	problems := make([]string, 0)
	for _, path := range paths {
		beforeSession, beforeOK := beforeMap[path]
		afterSession, afterOK := afterMap[path]
		switch {
		case beforeOK && !afterOK:
			problems = append(problems, "missing "+path)
		case !beforeOK && afterOK:
			problems = append(problems, "extra "+path)
		case beforeSession.Sha256 != afterSession.Sha256 || beforeSession.Events != afterSession.Events || beforeSession.LastSeq != afterSession.LastSeq:
			problems = append(problems, fmt.Sprintf("changed %s (events %d→%d, sha %s→%s)", path, beforeSession.Events, afterSession.Events, shortHex(beforeSession.Sha256, 8), shortHex(afterSession.Sha256, 8)))
		}
	}
	beforeText := fmt.Sprintf("%d file(s), %d event(s)", before.Files, before.Events)
	afterText := fmt.Sprintf("%d file(s), %d event(s)", after.Files, after.Events)
	if len(problems) > 0 {
		diff("journals", beforeText, afterText, strings.Join(problems, "; "))
		return
	}
	match("journals", beforeText, afterText, fmt.Sprintf("%d journal(s) and %d event(s) match by path, size and SHA-256", after.Files, after.Events))
}

func adapterBaseText(base *AdapterBasePin) string {
	if base == nil {
		return "no base pin"
	}
	return base.Model + " @ " + shortHex(base.Revision, 12)
}

func compareAdapterEntries(before, after *AdaptersSummary, match func(string, string, string, string), diff func(string, string, string, string)) {
	beforeMap := make(map[string]AdapterEntryPin, len(before.Entries))
	for _, entry := range before.Entries {
		beforeMap[entry.ID] = entry
	}
	afterMap := make(map[string]AdapterEntryPin, len(after.Entries))
	for _, entry := range after.Entries {
		afterMap[entry.ID] = entry
	}
	ids := make([]string, 0, len(beforeMap)+len(afterMap))
	seen := map[string]bool{}
	for id := range beforeMap {
		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	for id := range afterMap {
		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	problems := make([]string, 0)
	for _, id := range ids {
		beforeEntry, beforeOK := beforeMap[id]
		afterEntry, afterOK := afterMap[id]
		switch {
		case beforeOK && !afterOK:
			problems = append(problems, id+" missing")
		case !beforeOK && afterOK:
			problems = append(problems, id+" extra")
		case beforeEntry != afterEntry:
			problems = append(problems, fmt.Sprintf("%s changed (status %q→%q, eval %q→%q, model sha %s→%s)", id, beforeEntry.Status, afterEntry.Status, beforeEntry.EvalVerdict, afterEntry.EvalVerdict, shortHex(beforeEntry.AdapterModelSha256, 8), shortHex(afterEntry.AdapterModelSha256, 8)))
		}
	}
	if len(problems) > 0 {
		diff("adapters.entries", fmt.Sprintf("%d entries", len(before.Entries)), fmt.Sprintf("%d entries", len(after.Entries)), strings.Join(problems, "; "))
		return
	}
	match("adapters.entries", fmt.Sprintf("%d entries", len(before.Entries)), fmt.Sprintf("%d entries", len(after.Entries)), "adapter ids, statuses, eval verdicts, artifact paths and model hashes match")
}

func compareAdapterSelection(before, after *AdaptersSummary) string {
	problems := make([]string, 0)
	if !sameStrings(before.Active, after.Active) {
		problems = append(problems, fmt.Sprintf("active %v→%v", before.Active, after.Active))
	}
	if !sameStringMap(before.Mappings, after.Mappings) {
		problems = append(problems, "task mappings differ")
	}
	if !sameStringMap(before.Sessions, after.Sessions) {
		problems = append(problems, "session bindings differ")
	}
	if before.Legacy != after.Legacy {
		problems = append(problems, fmt.Sprintf("legacy flag %t→%t", before.Legacy, after.Legacy))
	}
	if before.RegistrySha256 != after.RegistrySha256 {
		problems = append(problems, "registry file hash differs")
	}
	return strings.Join(problems, "; ")
}
