package doctor

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/linhome/lin/internal/journal"
)

// sessionRecord is one decoded v4 journal. The exported inventory is derived
// from these records; the records themselves never leave the package.
type sessionRecord struct {
	ID         string
	Path       string
	Project    string
	Cwd        string
	Parent     string
	Origin     string
	Preset     string
	Title      string
	Provider   string
	Model      string
	Effort     string
	Permission string
	Depth      int
	Bytes      int64
	Events     int64
	LastEvent  int64
	Torn       bool
	Verified   bool
	Err        string

	ToolCalls        map[string]int
	JobEvents        int
	SubagentCatalogs int
	Compactions      int
	LastHeader       *headerRecord
}

type headerRecord struct {
	Provider    string
	Model       string
	Effort      string
	ToolCount   int
	SchemaBytes int
}

var nativeToolSet = func() map[string]bool {
	set := make(map[string]bool, len(NativeTools))
	for _, name := range NativeTools {
		set[name] = true
	}
	return set
}()

// scanSessions walks <home>/sessions and verifies every v4 journal it finds.
// It never opens a journal for writing and takes no lease.
func scanSessions(home string) ([]sessionRecord, SessionsInventory) {
	root := journal.SessionsRoot(home)
	inventory := SessionsInventory{Root: root}
	info, err := os.Stat(root)
	if err != nil || !info.IsDir() {
		return nil, inventory
	}
	inventory.Present = true
	projects, err := os.ReadDir(root)
	if err != nil {
		inventory.Failures = append(inventory.Failures, fmt.Sprintf("read sessions root: %v", err))
		return nil, inventory
	}
	var records []sessionRecord
	for _, project := range projects {
		if !project.IsDir() {
			continue
		}
		inventory.Projects = append(inventory.Projects, project.Name())
		projectDir := filepath.Join(root, project.Name())
		entries, readErr := os.ReadDir(projectDir)
		if readErr != nil {
			inventory.Failures = append(inventory.Failures, fmt.Sprintf("%s: %v", project.Name(), readErr))
			continue
		}
		for _, entry := range entries {
			if !entry.IsDir() {
				continue
			}
			path := discoverJournal(filepath.Join(projectDir, entry.Name()))
			if path == "" {
				continue
			}
			record := scanJournalFile(path, project.Name(), entry.Name())
			records = append(records, record)
		}
	}
	return records, summarizeSessions(records, inventory)
}

// discoverJournal returns the v4 log artifact inside one session directory.
// The current name is zstd; a plain JSONL artifact is accepted for older homes.
func discoverJournal(dir string) string {
	for _, name := range []string{journal.LogFilename, "session.v4.jsonl"} {
		path := filepath.Join(dir, name)
		info, err := os.Stat(path)
		if err == nil && info.Mode().IsRegular() {
			return path
		}
	}
	return ""
}

// scanJournalFile verifies one journal and walks its event rows for the
// inventory counters. A torn final frame is reported, not treated as corruption:
// lin repairs it on resume, and the complete prefix still verifies.
func scanJournalFile(path, project, dirName string) sessionRecord {
	record := sessionRecord{
		ID:        dirName,
		Path:      path,
		Project:   project,
		ToolCalls: map[string]int{},
		Verified:  true,
	}
	contents, err := os.ReadFile(path)
	if err != nil {
		record.Err = fmt.Sprintf("read journal: %v", err)
		record.Verified = false
		return record
	}
	record.Bytes = int64(len(contents))
	encoding, err := journal.DetectEncoding(path)
	if err != nil {
		record.Err = err.Error()
		record.Verified = false
		return record
	}
	analyzed, err := journal.Analyze(contents, encoding, journal.AnalyzeOptions{})
	if err != nil {
		record.Err = err.Error()
		record.Verified = false
		return record
	}
	record.Verified = true
	record.Events = analyzed.EventCount
	record.Torn = analyzed.TornStart != nil
	if analyzed.LastEventTime != nil {
		record.LastEvent = *analyzed.LastEventTime
	}
	if analyzed.Header == nil {
		record.Err = "journal has no session header"
		record.Verified = false
		return record
	}
	header := analyzed.Header
	record.ID = header.ID
	if header.Cwd != nil {
		record.Cwd = *header.Cwd
	}
	if header.ParentSession != nil {
		record.Parent = *header.ParentSession
	}
	if header.Origin != nil {
		record.Origin = *header.Origin
	}
	if header.AgentPreset != nil {
		record.Preset = *header.AgentPreset
	}
	if header.DelegationDepth != nil {
		record.Depth = int(*header.DelegationDepth)
	}
	complete := contents
	if analyzed.TornStart != nil {
		complete = contents[:analyzed.CompleteBytes]
	}
	if err := walkEventRows(complete, encoding, record.consumeEvent); err != nil {
		record.Err = fmt.Sprintf("event rows: %v", err)
		record.Verified = false
	}
	return record
}

// consumeEvent folds one event row into the record counters.
func (record *sessionRecord) consumeEvent(eventType string, data json.RawMessage) error {
	switch eventType {
	case "tool/call":
		var payload struct {
			Name string `json:"name"`
		}
		if err := json.Unmarshal(data, &payload); err != nil {
			return err
		}
		if payload.Name != "" {
			record.ToolCalls[payload.Name]++
		}
	case "job/registered":
		record.JobEvents++
	case "subagent/catalog":
		record.SubagentCatalogs++
	case "compaction/start":
		record.Compactions++
	case "session/title":
		var payload struct {
			Title string `json:"title"`
		}
		if err := json.Unmarshal(data, &payload); err != nil {
			return err
		}
		if strings.TrimSpace(payload.Title) != "" {
			record.Title = payload.Title
		}
	case "model/selection":
		var payload struct {
			Provider        string `json:"provider"`
			Model           string `json:"model"`
			ReasoningEffort string `json:"reasoningEffort"`
		}
		if err := json.Unmarshal(data, &payload); err != nil {
			return err
		}
		if payload.Provider != "" {
			record.Provider = payload.Provider
		}
		if payload.Model != "" {
			record.Model = payload.Model
		}
		if payload.ReasoningEffort != "" {
			record.Effort = payload.ReasoningEffort
		}
	case "permission/preset":
		var payload struct {
			Preset string `json:"preset"`
		}
		if err := json.Unmarshal(data, &payload); err != nil {
			return err
		}
		if payload.Preset != "" {
			record.Permission = payload.Preset
		}
	case "request/header":
		var payload struct {
			Header struct {
				Config struct {
					Provider        string `json:"provider"`
					Model           string `json:"model"`
					ReasoningEffort string `json:"reasoningEffort"`
				} `json:"config"`
				Tools []json.RawMessage `json:"tools"`
			} `json:"header"`
		}
		if err := json.Unmarshal(data, &payload); err != nil {
			return err
		}
		schemaBytes := 2
		for index, tool := range payload.Header.Tools {
			schemaBytes += len(tool)
			if index > 0 {
				schemaBytes++
			}
		}
		record.LastHeader = &headerRecord{
			Provider:    payload.Header.Config.Provider,
			Model:       payload.Header.Config.Model,
			Effort:      payload.Header.Config.ReasoningEffort,
			ToolCount:   len(payload.Header.Tools),
			SchemaBytes: schemaBytes,
		}
	}
	return nil
}

// walkEventRows decodes every complete event row in file order and calls fn.
// The header row is skipped. Analyze has already validated the container; this
// walk is the read-only second pass used for counters.
func walkEventRows(contents []byte, encoding string, fn func(eventType string, data json.RawMessage) error) error {
	switch encoding {
	case journal.EncodingZstd:
		frames, tornStart, err := journal.ScanZstdFrames(contents)
		if err != nil {
			return err
		}
		if tornStart >= 0 {
			return fmt.Errorf("unexpected torn frame at %d in complete prefix", tornStart)
		}
		for index, frame := range frames {
			plaintext, err := journal.DecodeFrame(contents, frame)
			if err != nil {
				return err
			}
			if index == 0 {
				// The first frame is exactly the session header line.
				continue
			}
			for _, row := range splitJSONLines(plaintext) {
				if err := consumeRow(row, fn); err != nil {
					return err
				}
			}
		}
		return nil
	case journal.EncodingNone:
		rows := splitJSONLines(contents)
		for index, row := range rows {
			if index == 0 {
				continue // header line
			}
			if err := consumeRow(row, fn); err != nil {
				return err
			}
		}
		return nil
	default:
		return fmt.Errorf("unsupported encoding %q", encoding)
	}
}

func splitJSONLines(data []byte) [][]byte {
	rows := make([][]byte, 0, 16)
	for len(data) > 0 {
		index := bytes.IndexByte(data, '\n')
		if index < 0 {
			break
		}
		row := bytes.TrimSuffix(data[:index], []byte{'\r'})
		data = data[index+1:]
		if len(row) == 0 {
			continue
		}
		rows = append(rows, row)
	}
	return rows
}

func consumeRow(row []byte, fn func(eventType string, data json.RawMessage) error) error {
	var envelope struct {
		Type string          `json:"type"`
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(row, &envelope); err != nil {
		return err
	}
	if envelope.Type == "" {
		return fmt.Errorf("event row has no type")
	}
	if len(envelope.Data) == 0 {
		envelope.Data = json.RawMessage("{}")
	}
	return fn(envelope.Type, envelope.Data)
}

// summarizeSessions folds the decoded records into the inventory.
func summarizeSessions(records []sessionRecord, inventory SessionsInventory) SessionsInventory {
	inventory.Total = len(records)
	inventory.Presets = map[string]int{}
	inventory.Providers = map[string]int{}
	inventory.Models = map[string]int{}
	children := map[string]int{}
	for _, record := range records {
		if record.Parent != "" {
			children[record.Parent]++
		}
	}
	sort.SliceStable(records, func(left, right int) bool {
		if records[left].LastEvent != records[right].LastEvent {
			return records[left].LastEvent > records[right].LastEvent
		}
		return records[left].ID < records[right].ID
	})
	for _, record := range records {
		if record.Err != "" || !record.Verified {
			inventory.Corrupt++
			detail := record.Path
			if record.Err != "" {
				detail += ": " + record.Err
			}
			inventory.Failures = append(inventory.Failures, detail)
			continue
		}
		inventory.Verified++
		inventory.Resumable++
		inventory.Events += record.Events
		inventory.Bytes += record.Bytes
		inventory.Compactions += record.Compactions
		inventory.SubagentCatalogs += record.SubagentCatalogs
		inventory.JobRegistrations += record.JobEvents
		if record.Torn {
			inventory.Torn++
		}
		if record.Preset != "" {
			inventory.Presets[record.Preset]++
		}
		if record.Provider != "" {
			inventory.Providers[record.Provider]++
		}
		if record.Model != "" {
			inventory.Models[record.Model]++
		}
		topLevel := record.Depth == 0 && record.Parent == ""
		if topLevel {
			inventory.TopLevel++
			inventory.ResumableTopLevel++
			nonNative := 0
			totalCalls := 0
			for name, count := range record.ToolCalls {
				totalCalls += count
				if !nativeToolSet[name] {
					nonNative += count
				}
			}
			inventory.TopLevelSessions = append(inventory.TopLevelSessions, TopLevelSession{
				ID:               record.ID,
				Title:            record.Title,
				Events:           record.Events,
				Bytes:            record.Bytes,
				Torn:             record.Torn,
				Provider:         record.Provider,
				Model:            record.Model,
				Permission:       record.Permission,
				ToolCalls:        totalCalls,
				NonNativeCalls:   nonNative,
				LinSafe:          nonNative == 0,
				SubagentChildren: children[record.ID],
			})
		} else {
			inventory.Subagents++
			inventory.SubagentHistory++
		}
	}
	if len(inventory.Presets) == 0 {
		inventory.Presets = nil
	}
	if len(inventory.Providers) == 0 {
		inventory.Providers = nil
	}
	if len(inventory.Models) == 0 {
		inventory.Models = nil
	}
	sort.SliceStable(inventory.TopLevelSessions, func(left, right int) bool {
		if inventory.TopLevelSessions[left].Events != inventory.TopLevelSessions[right].Events {
			return inventory.TopLevelSessions[left].Events > inventory.TopLevelSessions[right].Events
		}
		return inventory.TopLevelSessions[left].ID < inventory.TopLevelSessions[right].ID
	})
	return inventory
}

// summarizeTools compares recorded tool calls with lin's tool surface.
func summarizeTools(records []sessionRecord) ToolsInventory {
	inventory := ToolsInventory{
		NativeTools: append([]string(nil), NativeTools...),
		ByTool:      map[string]int{},
	}
	headline := func(record sessionRecord) *HeaderInventory {
		if record.LastHeader == nil {
			return nil
		}
		return &HeaderInventory{
			Session:     record.ID,
			Provider:    record.LastHeader.Provider,
			Model:       record.LastHeader.Model,
			Effort:      record.LastHeader.Effort,
			ToolCount:   record.LastHeader.ToolCount,
			SchemaBytes: record.LastHeader.SchemaBytes,
		}
	}
	var latestHeader *HeaderInventory
	var latestHeaderTime int64 = -1
	groups := map[string]int{}
	for _, record := range records {
		if record.Verified && record.LastHeader != nil && record.LastEvent > latestHeaderTime {
			latestHeader = headline(record)
			latestHeaderTime = record.LastEvent
		}
		topLevel := record.Depth == 0 && record.Parent == ""
		topLevelNonNative := 0
		for name, count := range record.ToolCalls {
			inventory.TotalCalls += count
			inventory.ByTool[name] += count
			if nativeToolSet[name] {
				inventory.NativeCalls += count
				continue
			}
			inventory.NonNativeCalls += count
			topLevelNonNative += count
			groups[toolGroup(name)] += count
		}
		if topLevel {
			inventory.TopLevelNonNativeCalls += topLevelNonNative
			if topLevelNonNative == 0 {
				inventory.LinSafeTopLevel = append(inventory.LinSafeTopLevel, record.ID)
			}
		}
	}
	if inventory.TotalCalls > 0 {
		inventory.NativeCoveragePct = round1(100 * float64(inventory.NativeCalls) / float64(inventory.TotalCalls))
	}
	for group, calls := range groups {
		inventory.NonNativeGroups = append(inventory.NonNativeGroups, ToolGroup{Group: group, Calls: calls})
	}
	sort.SliceStable(inventory.NonNativeGroups, func(left, right int) bool {
		if inventory.NonNativeGroups[left].Calls != inventory.NonNativeGroups[right].Calls {
			return inventory.NonNativeGroups[left].Calls > inventory.NonNativeGroups[right].Calls
		}
		return inventory.NonNativeGroups[left].Group < inventory.NonNativeGroups[right].Group
	})
	sort.Strings(inventory.LinSafeTopLevel)
	if len(inventory.ByTool) == 0 {
		inventory.ByTool = nil
	}
	inventory.LastRequestHeader = latestHeader
	return inventory
}

// toolGroup names the capability gap a non-native tool belongs to. It is used
// for the compact evidence lines, not for pass/fail logic.
func toolGroup(name string) string {
	switch {
	case name == "apply_patch":
		return "apply_patch"
	case name == "plugin_manager":
		return "plugin_manager"
	case strings.HasPrefix(name, "vs_") || strings.HasPrefix(name, "mcp__vs__"):
		return "vs_* (C++ toolset)"
	case strings.HasPrefix(name, "memory_") || strings.HasPrefix(name, "board_"):
		return "memory_*/board_* (separate plugin tools)"
	case strings.HasPrefix(name, "schedule_"):
		return "schedule_*"
	case name == "subagent" || name == "subagent_fork" || name == "list_agents" || name == "wait_agent" || name == "send_message":
		return "subagent/delegation"
	case strings.HasPrefix(name, "job_"):
		return "job_*"
	case strings.HasPrefix(name, "web_"):
		return "web_*"
	case strings.HasPrefix(name, "gmail_") || strings.HasPrefix(name, "gws_"):
		return "mail (historical)"
	case strings.HasPrefix(name, "mcp__"):
		return "other MCP (historical)"
	case strings.HasPrefix(name, "compact_") || strings.HasPrefix(name, "context_") || name == "compaction_log":
		return "compaction/context helpers"
	default:
		return "other"
	}
}

// toolCallsFor returns the total calls of the named tools.
func toolCallsFor(byTool map[string]int, names ...string) int {
	total := 0
	for _, name := range names {
		total += byTool[name]
	}
	return total
}

// sessionCheck is the journal integrity gate. It is the only check that can
// fail the shadow read-only clock.
func sessionCheck(inventory SessionsInventory) Check {
	check := newCheck("sessions", "Session journals verified", GateShadow, 3)
	if !inventory.Present {
		check.fail(fmt.Sprintf("no sessions directory under the home (%s)", inventory.Root),
			"stage a copy of the live sessions tree (or a backup/snapshot) into <home>/sessions before running the clock")
		check.Workaround = "copy the live <home>/sessions tree (or restore a verified snapshot); do not point lin at the live home"
		return check
	}
	if inventory.Corrupt > 0 {
		check.fail(fmt.Sprintf("%d of %d journal(s) failed verification", inventory.Corrupt, inventory.Total),
			"restore the affected journals from a snapshot/backup; a corrupt log is not resumable by either engine")
		check.Evidence = append(check.Evidence, inventory.Failures...)
		check.Workaround = "restore from C:\\Linhome\\snapshots or D:\\Snapshots; do not hand over a corrupt home"
		return check
	}
	if inventory.Total == 0 {
		check.fail("the sessions directory is present but holds no v4 journals",
			"verify the copy included the project/session directories (session.v4.jsonl.zstd)")
		check.Workaround = "re-copy the sessions tree; an empty sessions root is not a migration of the line's history"
		return check
	}
	summary := fmt.Sprintf("%d journal(s) verified: %d top-level, %d subagent; %d events; %s; %d project key(s); %d torn; resumable %d (top-level %d, subagent history %d)",
		inventory.Total, inventory.TopLevel, inventory.Subagents, inventory.Events, humanBytes(inventory.Bytes),
		len(inventory.Projects), inventory.Torn, inventory.Resumable, inventory.ResumableTopLevel, inventory.SubagentHistory)
	if inventory.Torn > 0 {
		check.warn(summary, "torn final frame(s) are reported, not repaired; lin repairs a torn tail on resume and discards the in-flight batch (DSH may recover more of it)")
		check.Workaround = "re-run doctor on a quiesced copy (DSH stopped or idle) before handover; all complete prefixes already verify"
		return check
	}
	check.pass(summary, "")
	return check
}

// toolSurfaceCheck compares the line's historical tool habit with lin's tool
// surface. It blocks the full cutover, not the read-only clock or a single
// session handover.
func toolSurfaceCheck(tools ToolsInventory, sessions SessionsInventory) Check {
	check := newCheck("tool_surface", "Tool-surface parity", GateCutover, 3)
	if tools.TotalCalls == 0 {
		if sessions.Total == 0 {
			check.warn("no journals to compare: no tool calls recorded", "")
		} else {
			check.pass("no tool calls recorded in the journals; nothing to compare", "")
		}
		return check
	}
	if tools.NonNativeCalls == 0 {
		check.pass(fmt.Sprintf("all %d recorded tool call(s) name tools lin provides (%s)",
			tools.TotalCalls, strings.Join(tools.NativeTools, ", ")), "")
		return check
	}
	groups := make([]string, 0, len(tools.NonNativeGroups))
	for index, group := range tools.NonNativeGroups {
		if index >= 8 {
			break
		}
		groups = append(groups, fmt.Sprintf("%s=%d", group.Group, group.Calls))
	}
	lead := fmt.Sprintf("%d recorded tool call(s): %d (%.1f%%) name lin's native tools or memory; %d call(s) name %d tool(s) lin does not provide. Gaps: %s",
		tools.TotalCalls, tools.NativeCalls, tools.NativeCoveragePct, tools.NonNativeCalls, len(tools.ByTool)-countNative(tools.ByTool), strings.Join(groups, "; "))
	check.fail(lead, "keep sessions that use vs_*/apply_patch/full shell on DSH; hand over only a lin-safe session (or a new lin session); build the missing tool sidecars before cutover")
	if len(tools.LinSafeTopLevel) > 0 {
		check.Evidence = append(check.Evidence, "lin-safe top-level session(s): "+strings.Join(tools.LinSafeTopLevel, ", "))
	} else {
		check.Evidence = append(check.Evidence, "no top-level session is lin-safe: every top-level journal calls at least one tool lin lacks")
	}
	for _, top := range sessions.TopLevelSessions {
		if top.NonNativeCalls > 0 {
			check.Evidence = append(check.Evidence, fmt.Sprintf("%s (%d events, title %q): %d non-native call(s) of %d", top.ID, top.Events, top.Title, top.NonNativeCalls, top.ToolCalls))
		}
	}
	if tools.LastRequestHeader != nil {
		check.Evidence = append(check.Evidence,
			fmt.Sprintf("latest request/header (%s): %d tools, schema ~%d B, provider %s, model %s",
				tools.LastRequestHeader.Session, tools.LastRequestHeader.ToolCount, tools.LastRequestHeader.SchemaBytes,
				tools.LastRequestHeader.Provider, tools.LastRequestHeader.Model))
	}
	check.Workaround = "keep the Lead session on DSH for vs_*/apply_patch/free-shell work; use lin for read/analysis sessions; a lin-safe session (or new session) can be handed over now"
	return check
}

func countNative(byTool map[string]int) int {
	count := 0
	for name := range byTool {
		if nativeToolSet[name] {
			count++
		}
	}
	return count
}

// subagentJobsCheck reports the delegation/background-job capability gap. The
// journals remain readable history; the live engine facilities are absent.
func subagentJobsCheck(sessions SessionsInventory, tools ToolsInventory) Check {
	check := newCheck("subagents_jobs", "Subagent and background-job parity", GateCutover, 2)
	subagentCalls := toolCallsFor(tools.ByTool, "subagent", "subagent_fork", "list_agents", "wait_agent", "send_message")
	jobCalls := toolCallsFor(tools.ByTool, "job_output", "job_kill", "job_list")
	if sessions.Subagents == 0 && sessions.JobRegistrations == 0 && sessions.SubagentCatalogs == 0 {
		check.pass("no subagent journals or job registrations recorded; nothing to lose at cutover", "")
		return check
	}
	detail := fmt.Sprintf("%d subagent journal(s) (%d events), %d job registration(s), %d subagent/catalog event(s), %d delegation call(s), %d job-control call(s); lin has no subagent or background-job engine",
		sessions.Subagents, subagentJournalEvents(sessions), sessions.JobRegistrations, sessions.SubagentCatalogs, subagentCalls, jobCalls)
	check.fail(detail, "keep delegation and background jobs on DSH; do not hand over the Lead session; migrate after a continuable subagent/job engine exists or drop the capability explicitly")
	check.Workaround = "the subagent journals stay readable history; run new delegation/job work on DSH while lin handles single-session work"
	check.Evidence = append(check.Evidence,
		fmt.Sprintf("%d subagent journal(s) are preserved as readable history; they cannot be spawned, continued as a delegation, or listed through lin", sessions.Subagents),
		fmt.Sprintf("%d job/registered row(s) are journal history; lin has no job registry, output stream, or kill path", sessions.JobRegistrations))
	return check
}

// subagentJournalEvents is the number of events in verified subagent journals.
// The inventory keeps only aggregates, so derive it from the difference between
// total events and top-level events where possible; when unavailable it reports
// the subagent journal count only. To keep the number honest, the check reports
// the subagent session count and the total recorded job/subagent events instead.
func subagentJournalEvents(sessions SessionsInventory) int64 {
	var topLevel int64
	for _, top := range sessions.TopLevelSessions {
		topLevel += top.Events
	}
	if topLevel > sessions.Events {
		return 0
	}
	return sessions.Events - topLevel
}
