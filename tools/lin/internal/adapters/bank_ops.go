package adapters

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/linhome/lin/internal/journal"
)

// BankChangeOptions configures `activate` and `deactivate`.
type BankChangeOptions struct {
	StoreDir string
	ID       string
	Tasks    []string
	Sessions []string
	Replace  bool
	Operator string
	Confirm  bool
	Now      func() time.Time
	LockWait time.Duration
}

// BankChangeResult is the outcome of activate/deactivate.
type BankChangeResult struct {
	SchemaVersion int               `json:"schemaVersion"`
	Tool          string            `json:"tool"`
	ToolVersion   string            `json:"toolVersion"`
	Action        string            `json:"action"`
	Changed       bool              `json:"changed"`
	Migrated      bool              `json:"migrated,omitempty"`
	Adapter       BankAdapterView   `json:"adapter"`
	Tasks         []string          `json:"tasks"`
	Sessions      []string          `json:"sessions"`
	Replaced      map[string]string `json:"replaced,omitempty"`
	Archived      bool              `json:"archived,omitempty"`
	Selection     BankSelection     `json:"selection"`
	Sequence      int               `json:"sequence"`
	HistoryEvent  *BankHistoryEvent `json:"historyEvent,omitempty"`
	Store         string            `json:"store"`
	Message       string            `json:"message,omitempty"`
}

// BankRemoveOptions configures `remove`.
type BankRemoveOptions struct {
	StoreDir string
	ID       string
	Operator string
	Confirm  bool
	Now      func() time.Time
	LockWait time.Duration
}

// BankRemoveResult is the outcome of remove.
type BankRemoveResult struct {
	SchemaVersion   int              `json:"schemaVersion"`
	Tool            string           `json:"tool"`
	ToolVersion     string           `json:"toolVersion"`
	Action          string           `json:"action"`
	ID              string           `json:"id"`
	Name            string           `json:"name,omitempty"`
	PriorStatus     string           `json:"priorStatus"`
	Legacy          bool             `json:"legacy,omitempty"`
	ArtifactRemoved bool             `json:"artifactRemoved"`
	Store           string           `json:"store"`
	BankPath        string           `json:"bankPath"`
	Sequence        int              `json:"sequence"`
	Selection       BankSelection    `json:"selection"`
	HistoryEvent    BankHistoryEvent `json:"historyEvent"`
	Message         string           `json:"message,omitempty"`
}

// BankRollbackOptions configures `rollback`.
type BankRollbackOptions struct {
	StoreDir string
	Operator string
	Confirm  bool
	ToSeq    int
	Now      func() time.Time
	LockWait time.Duration
}

// BankRollbackResult is the outcome of rollback.
type BankRollbackResult struct {
	SchemaVersion int              `json:"schemaVersion"`
	Tool          string           `json:"tool"`
	ToolVersion   string           `json:"toolVersion"`
	Action        string           `json:"action"`
	Store         string           `json:"store"`
	From          BankSelection    `json:"from"`
	To            BankSelection    `json:"to"`
	PrevSeq       int              `json:"prevSeq,omitempty"`
	TargetSeq     int              `json:"targetSeq,omitempty"`
	Sequence      int              `json:"sequence"`
	Event         BankHistoryEvent `json:"event"`
	Message       string           `json:"message,omitempty"`
}

func activateResult(tool, action string, mutation *bankMutation, view BankAdapterView, changed, migrated bool, tasks, sessions []string, replaced map[string]string, archived bool, selection BankSelection, event *BankHistoryEvent, message string) *BankChangeResult {
	return &BankChangeResult{
		SchemaVersion: BankSchemaVersion,
		Tool:          tool,
		ToolVersion:   ToolVersion,
		Action:        action,
		Changed:       changed,
		Migrated:      migrated,
		Adapter:       view,
		Tasks:         tasks,
		Sessions:      sessions,
		Replaced:      replaced,
		Archived:      archived,
		Selection:     selection,
		Sequence:      mutation.bank.Sequence,
		HistoryEvent:  event,
		Store:         mutation.storeDir,
		Message:       message,
	}
}

func rejectedReason(entry *BankAdapter) string {
	reasons := strings.Join(entry.Eval.Reasons, "; ")
	if reasons == "" {
		reasons = entry.RejectionReason
	}
	if reasons == "" {
		reasons = "no reasons recorded"
	}
	return reasons
}

// BankActivate marks an evaluated adapter active and optionally binds task tags
// and/or session ids to it. It re-verifies the eval PASS verdict, base pin,
// artifact hashes and provenance before changing state; it refuses rejected
// entries and refuses to move an existing binding unless --replace is given.
func BankActivate(opts BankChangeOptions) (*BankChangeResult, error) {
	operator, err := normalizeBankOperator(opts.Operator)
	if err != nil {
		return nil, err
	}
	if !opts.Confirm {
		return nil, journal.Refusalf("adapters: bank activate requires explicit operator confirmation (--confirm)")
	}
	id, err := normalizeBankID(opts.ID)
	if err != nil {
		return nil, err
	}
	tasks, err := normalizeBankTags(opts.Tasks, "task", false, 0)
	if err != nil {
		return nil, err
	}
	sessions, err := normalizeBankSessions(opts.Sessions)
	if err != nil {
		return nil, err
	}
	mutation, err := beginBankMutation(opts.StoreDir, opts.LockWait)
	if err != nil {
		return nil, err
	}
	defer mutation.close()
	index := -1
	for i := range mutation.bank.Adapters {
		if mutation.bank.Adapters[i].ID == id {
			index = i
			break
		}
	}
	if index < 0 {
		return nil, journal.Dataf("adapters: adapter %q is not in the bank", id)
	}
	entry := &mutation.bank.Adapters[index]
	if entry.Status == BankStatusRejected {
		return nil, journal.Refusalf("adapters: adapter %q was rejected by the eval gate (%s); it cannot be activated", id, rejectedReason(entry))
	}
	if problems := verifyBankEntry(mutation.storeDir, mutation.bank, entry); len(problems) > 0 {
		if entry.Eval.Verdict != "PASS" {
			return nil, journal.Refusalf("adapters: adapter %q does not have an eval PASS verdict; it cannot be activated", id)
		}
		return nil, journal.Dataf("adapters: refusing to activate adapter %q: verification failed: %s", id, strings.Join(problems, "; "))
	}
	now := nowUTC(opts.Now)
	before := selectionFor(mutation.bank)
	newMappings := copyStringMap(mutation.bank.Mappings)
	newSessions := copyStringMap(mutation.bank.Sessions)
	replaced := map[string]string{}
	changed := false
	for _, task := range tasks {
		current, exists := newMappings[task]
		if exists && current == id {
			continue
		}
		if exists && !opts.Replace {
			return nil, journal.Refusalf("adapters: task tag %q is already mapped to adapter %q; pass --replace to move it", task, current)
		}
		if exists {
			replaced["task:"+task] = current
		}
		newMappings[task] = id
		changed = true
	}
	for _, session := range sessions {
		current, exists := newSessions[session]
		if exists && current == id {
			continue
		}
		if exists && !opts.Replace {
			return nil, journal.Refusalf("adapters: session %q is already bound to adapter %q; pass --replace to move it", session, current)
		}
		if exists {
			replaced["session:"+session] = current
		}
		newSessions[session] = id
		changed = true
	}
	statusChanged := entry.Status != BankStatusActive
	if statusChanged {
		changed = true
	}
	if !changed && !mutation.info.Legacy {
		view := bankAdapterView(mutation.bank, mutation.storeDir, entry)
		return activateResult("lin adapters bank activate", "activate", mutation, view, false, false, tasks, sessions, replaced, false, before, nil, "adapter is already active with the requested bindings; nothing changed"), nil
	}
	migrated, migrateEvent := mutation.materialize(operator, now, before)
	if statusChanged {
		entry.Status = BankStatusActive
		entry.UpdatedAt = now
	}
	mutation.bank.Mappings = newMappings
	mutation.bank.Sessions = newSessions
	var eventPtr *BankHistoryEvent
	if changed {
		event := mutation.recordEvent(now, BankHistoryEvent{
			Action:          "activate",
			Operator:        operator,
			AdapterID:       id,
			Tasks:           append([]string{}, tasks...),
			Sessions:        append([]string{}, sessions...),
			Replaced:        replaced,
			SelectionBefore: selectionPtr(before),
			SelectionAfter:  selectionPtr(selectionFor(mutation.bank)),
		})
		eventPtr = &event
	} else if migrated {
		eventPtr = &migrateEvent
	}
	if err := mutation.commit(now); err != nil {
		return nil, err
	}
	view := bankAdapterView(mutation.bank, mutation.storeDir, entry)
	message := "adapter activated; one adapter is selected per request and no weights are merged"
	return activateResult("lin adapters bank activate", "activate", mutation, view, changed, migrated, tasks, sessions, replaced, false, selectionFor(mutation.bank), eventPtr, message), nil
}

// BankDeactivate removes bindings and/or archives an active adapter. With no
// --task/--session flags it removes every binding of the adapter and marks it
// archived; with flags it removes only those bindings and keeps the adapter
// active. It never deletes an artifact.
func BankDeactivate(opts BankChangeOptions) (*BankChangeResult, error) {
	operator, err := normalizeBankOperator(opts.Operator)
	if err != nil {
		return nil, err
	}
	if !opts.Confirm {
		return nil, journal.Refusalf("adapters: bank deactivate requires explicit operator confirmation (--confirm)")
	}
	id, err := normalizeBankID(opts.ID)
	if err != nil {
		return nil, err
	}
	tasks, err := normalizeBankTags(opts.Tasks, "task", false, 0)
	if err != nil {
		return nil, err
	}
	sessions, err := normalizeBankSessions(opts.Sessions)
	if err != nil {
		return nil, err
	}
	mutation, err := beginBankMutation(opts.StoreDir, opts.LockWait)
	if err != nil {
		return nil, err
	}
	defer mutation.close()
	index := -1
	for i := range mutation.bank.Adapters {
		if mutation.bank.Adapters[i].ID == id {
			index = i
			break
		}
	}
	if index < 0 {
		return nil, journal.Dataf("adapters: adapter %q is not in the bank", id)
	}
	entry := &mutation.bank.Adapters[index]
	now := nowUTC(opts.Now)
	before := selectionFor(mutation.bank)
	removedTasks := []string{}
	removedSessions := []string{}
	archive := false
	newMappings := copyStringMap(mutation.bank.Mappings)
	newSessions := copyStringMap(mutation.bank.Sessions)
	if len(tasks) == 0 && len(sessions) == 0 {
		if entry.Status != BankStatusActive {
			return nil, journal.Refusalf("adapters: adapter %q is not active (status %s); only an active adapter can be deactivated", id, entry.Status)
		}
		archive = true
		for _, task := range sortedMapKeys(newMappings) {
			if newMappings[task] == id {
				delete(newMappings, task)
				removedTasks = append(removedTasks, task)
			}
		}
		for _, session := range sortedMapKeys(newSessions) {
			if newSessions[session] == id {
				delete(newSessions, session)
				removedSessions = append(removedSessions, session)
			}
		}
	} else {
		for _, task := range tasks {
			current, exists := newMappings[task]
			if !exists {
				return nil, journal.Dataf("adapters: task tag %q is not mapped to any adapter", task)
			}
			if current != id {
				return nil, journal.Refusalf("adapters: task tag %q is mapped to adapter %q, not %q", task, current, id)
			}
			delete(newMappings, task)
			removedTasks = append(removedTasks, task)
		}
		for _, session := range sessions {
			current, exists := newSessions[session]
			if !exists {
				return nil, journal.Dataf("adapters: session %q is not bound to any adapter", session)
			}
			if current != id {
				return nil, journal.Refusalf("adapters: session %q is bound to adapter %q, not %q", session, current, id)
			}
			delete(newSessions, session)
			removedSessions = append(removedSessions, session)
		}
	}
	migrated, _ := mutation.materialize(operator, now, before)
	if archive {
		entry.Status = BankStatusArchived
		entry.UpdatedAt = now
	}
	mutation.bank.Mappings = newMappings
	mutation.bank.Sessions = newSessions
	event := mutation.recordEvent(now, BankHistoryEvent{
		Action:          "deactivate",
		Operator:        operator,
		AdapterID:       id,
		Tasks:           append([]string{}, removedTasks...),
		Sessions:        append([]string{}, removedSessions...),
		Archived:        archive,
		SelectionBefore: selectionPtr(before),
		SelectionAfter:  selectionPtr(selectionFor(mutation.bank)),
	})
	if err := mutation.commit(now); err != nil {
		return nil, err
	}
	view := bankAdapterView(mutation.bank, mutation.storeDir, entry)
	message := "bindings removed; adapter remains active and reachable only by explicit override"
	if archive {
		message = "adapter archived and all its bindings removed; its artifact is kept and can be re-activated after re-verification"
	}
	return activateResult("lin adapters bank deactivate", "deactivate", mutation, view, true, migrated, removedTasks, removedSessions, nil, archive, selectionFor(mutation.bank), &event, message), nil
}

// BankRemove drops a non-active adapter from the registry. Active adapters must
// be deactivated first. It re-verifies the entry before touching anything; a
// bank-owned artifact directory is re-verified, moved aside and removed, while
// a legacy M21 version directory is never deleted (only the bank entry goes).
func BankRemove(opts BankRemoveOptions) (*BankRemoveResult, error) {
	operator, err := normalizeBankOperator(opts.Operator)
	if err != nil {
		return nil, err
	}
	if !opts.Confirm {
		return nil, journal.Refusalf("adapters: bank remove requires explicit operator confirmation (--confirm)")
	}
	id, err := normalizeBankID(opts.ID)
	if err != nil {
		return nil, err
	}
	mutation, err := beginBankMutation(opts.StoreDir, opts.LockWait)
	if err != nil {
		return nil, err
	}
	defer mutation.close()
	index := -1
	for i := range mutation.bank.Adapters {
		if mutation.bank.Adapters[i].ID == id {
			index = i
			break
		}
	}
	if index < 0 {
		return nil, journal.Dataf("adapters: adapter %q is not in the bank", id)
	}
	entry := mutation.bank.Adapters[index]
	if entry.Status == BankStatusActive {
		return nil, journal.Refusalf("adapters: cannot remove active adapter %q; deactivate it first", id)
	}
	for task, adapterID := range mutation.bank.Mappings {
		if adapterID == id {
			return nil, journal.Dataf("adapters: cannot remove adapter %q while task tag %q is still mapped to it", id, task)
		}
	}
	for session, adapterID := range mutation.bank.Sessions {
		if adapterID == id {
			return nil, journal.Dataf("adapters: cannot remove adapter %q while session %q is still bound to it", id, session)
		}
	}
	if problems := verifyBankEntry(mutation.storeDir, mutation.bank, &entry); len(problems) > 0 {
		return nil, journal.Dataf("adapters: refusing to remove adapter %q: verification failed: %s", id, strings.Join(problems, "; "))
	}
	now := nowUTC(opts.Now)
	before := selectionFor(mutation.bank)
	artifactRemoved := false
	trashDir := ""
	if !entry.Legacy {
		artifactDir, err := resolveStoreRelative(mutation.storeDir, entry.Artifact.Path)
		if err != nil {
			return nil, journal.Dataf("adapters: resolve artifact path: %v", err)
		}
		expected := filepath.Join(mutation.storeDir, BankArtifactsDirName, id)
		if !strings.EqualFold(filepath.Clean(artifactDir), filepath.Clean(expected)) {
			return nil, journal.Dataf("adapters: refusing to remove unexpected artifact path %s (expected %s)", artifactDir, expected)
		}
		trashDir = filepath.Join(mutation.storeDir, BankArtifactsDirName, ".removed-"+id+"-"+randomSuffix())
		if err := os.Rename(artifactDir, trashDir); err != nil {
			return nil, fmt.Errorf("adapters: stage adapter artifact directory for removal: %w", err)
		}
	}
	releaseArtifact := func() {
		if trashDir != "" {
			_ = os.Rename(trashDir, filepath.Join(mutation.storeDir, BankArtifactsDirName, id))
		}
	}
	_, _ = mutation.materialize(operator, now, before)
	mutation.bank.Adapters = append(mutation.bank.Adapters[:index], mutation.bank.Adapters[index+1:]...)
	event := mutation.recordEvent(now, BankHistoryEvent{
		Action:    "remove",
		Operator:  operator,
		AdapterID: id,
		Name:      entry.Name,
		Status:    entry.Status,
		Removed:   true,
		Note:      "removed from the bank registry; legacy M21 version directory preserved=" + fmt.Sprintf("%t", entry.Legacy),
	})
	if err := mutation.commit(now); err != nil {
		releaseArtifact()
		return nil, err
	}
	if trashDir != "" {
		if err := os.RemoveAll(trashDir); err != nil {
			return nil, fmt.Errorf("adapters: adapter %q was removed from the registry, but cleaning artifact backup %s failed: %w", id, trashDir, err)
		}
		artifactRemoved = true
	}
	message := "adapter removed from the bank registry; its artifact directory was deleted"
	if entry.Legacy {
		message = "adapter removed from the bank registry; the legacy M21 version directory was left untouched"
	}
	return &BankRemoveResult{
		SchemaVersion:   BankSchemaVersion,
		Tool:            "lin adapters bank remove",
		ToolVersion:     ToolVersion,
		Action:          "remove",
		ID:              id,
		Name:            entry.Name,
		PriorStatus:     entry.Status,
		Legacy:          entry.Legacy,
		ArtifactRemoved: artifactRemoved,
		Store:           mutation.storeDir,
		BankPath:        filepath.Join(mutation.storeDir, BankFileName),
		Sequence:        mutation.bank.Sequence,
		Selection:       selectionFor(mutation.bank),
		HistoryEvent:    event,
		Message:         message,
	}, nil
}

// BankRollback restores a previous selection (active set + task/session
// mappings) from bank history, after re-verifying every adapter it would
// activate. With no --to it restores the selection before the latest
// selection-changing event (so rolling back twice toggles); with --to <seq> it
// restores the selection recorded after that history event. Artifacts are
// never deleted or rewritten.
func BankRollback(opts BankRollbackOptions) (*BankRollbackResult, error) {
	operator, err := normalizeBankOperator(opts.Operator)
	if err != nil {
		return nil, err
	}
	if !opts.Confirm {
		return nil, journal.Refusalf("adapters: bank rollback requires explicit operator confirmation (--confirm)")
	}
	if opts.ToSeq < 0 {
		return nil, journal.Usagef("adapters: bank rollback --to must be a positive history sequence number (got %d)", opts.ToSeq)
	}
	mutation, err := beginBankMutation(opts.StoreDir, opts.LockWait)
	if err != nil {
		return nil, err
	}
	defer mutation.close()
	if !mutation.info.Exists {
		return nil, journal.Dataf("adapters: no adapter bank file at %s; nothing to roll back (legacy M21 stores have no bank history until a bank mutation materialises the bank)", mutation.storeDir)
	}
	events, err := ReadBankHistory(mutation.storeDir)
	if err != nil {
		return nil, err
	}
	if len(events) != mutation.bank.Sequence {
		return nil, journal.Dataf("adapters: refusing to roll back: history has %d event(s) but the bank sequence is %d", len(events), mutation.bank.Sequence)
	}
	var lastSelection *BankHistoryEvent
	for index := range events {
		if events[index].Seq != index+1 {
			return nil, journal.Dataf("adapters: refusing to roll back: history event %d has seq %d", index+1, events[index].Seq)
		}
		if events[index].SelectionAfter != nil {
			lastSelection = &events[index]
		}
	}
	current := selectionFor(mutation.bank)
	if lastSelection == nil {
		return nil, journal.Dataf("adapters: refusing to roll back: bank history has no selection event")
	}
	if !sameSelection(current, *lastSelection.SelectionAfter) {
		return nil, journal.Dataf("adapters: refusing to roll back: current selection differs from the last recorded selection event (seq %d); the bank was edited outside `lin adapters bank`", lastSelection.Seq)
	}
	var target BankSelection
	var prevSeq, targetSeq int
	if opts.ToSeq > 0 {
		found := false
		for index := range events {
			if events[index].Seq == opts.ToSeq {
				if events[index].SelectionAfter == nil {
					return nil, journal.Dataf("adapters: history event seq %d is not a selection event", opts.ToSeq)
				}
				target = *events[index].SelectionAfter
				targetSeq = events[index].Seq
				found = true
				break
			}
		}
		if !found {
			return nil, journal.Dataf("adapters: history event seq %d does not exist", opts.ToSeq)
		}
	} else {
		prevSeq = lastSelection.Seq
		if lastSelection.SelectionBefore == nil {
			return nil, journal.Dataf("adapters: no previous selection to roll back to (event seq %d is the migration baseline); pass --to <seq>", lastSelection.Seq)
		}
		target = *lastSelection.SelectionBefore
	}
	if sameSelection(current, target) {
		return nil, journal.Refusalf("adapters: rollback target selection is already the current selection")
	}
	if problems := validateRollbackTarget(mutation.storeDir, mutation.bank, target); len(problems) > 0 {
		return nil, journal.Dataf("adapters: refusing to roll back: %s", strings.Join(problems, "; "))
	}
	now := nowUTC(opts.Now)
	activeSet := map[string]bool{}
	for _, id := range target.Active {
		activeSet[id] = true
	}
	for index := range mutation.bank.Adapters {
		entry := &mutation.bank.Adapters[index]
		if activeSet[entry.ID] {
			if entry.Status != BankStatusActive {
				entry.Status = BankStatusActive
				entry.UpdatedAt = now
			}
		} else if entry.Status == BankStatusActive {
			entry.Status = BankStatusArchived
			entry.UpdatedAt = now
		}
	}
	mutation.bank.Mappings = copyStringMap(target.Mappings)
	mutation.bank.Sessions = copyStringMap(target.Sessions)
	if !sameSelection(selectionFor(mutation.bank), target) {
		return nil, journal.Dataf("adapters: rollback produced an inconsistent selection; no changes written")
	}
	note := fmt.Sprintf("rolled back selection to the state before history seq %d", prevSeq)
	if targetSeq > 0 {
		note = fmt.Sprintf("rolled back selection to the state after history seq %d", targetSeq)
	}
	event := mutation.recordEvent(now, BankHistoryEvent{
		Action:          "rollback",
		Operator:        operator,
		Note:            note,
		SelectionBefore: selectionPtr(current),
		SelectionAfter:  selectionPtr(selectionFor(mutation.bank)),
	})
	if err := mutation.commit(now); err != nil {
		return nil, err
	}
	message := "selection rolled back; adapter artifacts were re-verified and left untouched"
	return &BankRollbackResult{
		SchemaVersion: BankSchemaVersion,
		Tool:          "lin adapters bank rollback",
		ToolVersion:   ToolVersion,
		Action:        "rollback",
		Store:         mutation.storeDir,
		From:          current,
		To:            selectionFor(mutation.bank),
		PrevSeq:       prevSeq,
		TargetSeq:     targetSeq,
		Sequence:      mutation.bank.Sequence,
		Event:         event,
		Message:       message,
	}, nil
}

// validateRollbackTarget checks that a historical selection snapshot can be
// restored: every referenced adapter exists, is not rejected, and passes full
// verification; every mapping/session points at an adapter in the target's
// active set.
func validateRollbackTarget(storeDir string, bank *Bank, target BankSelection) []string {
	var problems []string
	add := func(format string, args ...any) { problems = append(problems, fmt.Sprintf(format, args...)) }
	activeSet := map[string]bool{}
	for _, id := range target.Active {
		if activeSet[id] {
			add("target active set repeats adapter %q", id)
			continue
		}
		activeSet[id] = true
		if _, err := findBankEntry(bank, id); err != nil {
			add("target active adapter %q no longer exists", id)
			continue
		}
	}
	for index := range bank.Adapters {
		entry := &bank.Adapters[index]
		if !activeSet[entry.ID] {
			continue
		}
		if entry.Status == BankStatusRejected {
			add("target active adapter %q is rejected (eval FAIL) and cannot be activated", entry.ID)
			continue
		}
		for _, problem := range verifyBankEntry(storeDir, bank, entry) {
			add("target active adapter %q: %s", entry.ID, problem)
		}
	}
	for task, id := range target.Mappings {
		if !bankTagPattern.MatchString(task) || task == bankReservedID {
			add("target mapping key %q is invalid", task)
		}
		if !activeSet[id] {
			add("target mapping %q points at %q, which is not in the target active set", task, id)
		}
	}
	for session, id := range target.Sessions {
		if !bankSessionPattern.MatchString(session) {
			add("target session key %q is invalid", session)
		}
		if !activeSet[id] {
			add("target session %q points at %q, which is not in the target active set", session, id)
		}
	}
	return problems
}

// BankAdapterViews returns the derived view of every registry entry in order.
func BankAdapterViews(bank *Bank, storeDir string) []BankAdapterView {
	views := make([]BankAdapterView, 0, len(bank.Adapters))
	for index := range bank.Adapters {
		views = append(views, bankAdapterView(bank, storeDir, &bank.Adapters[index]))
	}
	return views
}

// BankCounts returns entry counts by status plus a total.
func BankCounts(bank *Bank) map[string]int {
	return bankCounts(bank)
}

// BankCurrentSelection returns the current active set and mappings.
func BankCurrentSelection(bank *Bank) BankSelection {
	return selectionFor(bank)
}

// BankAdapterDetail returns one entry's view (with derived bindings and paths).
func BankAdapterDetail(storeDir, id string) (*BankAdapterView, *BankLoadInfo, error) {
	bank, info, err := LoadBank(storeDir)
	if err != nil {
		return nil, nil, err
	}
	if !info.Exists && !info.Legacy {
		return nil, &info, journal.Dataf("adapters: no adapter bank or legacy M21 store at %s", info.StoreDir)
	}
	entry, err := findBankEntry(bank, id)
	if err != nil {
		return nil, &info, err
	}
	view := bankAdapterView(bank, info.StoreDir, entry)
	return &view, &info, nil
}

// BankListResult is the JSON/human projection of `lin adapters bank list`.
type BankListResult struct {
	SchemaVersion     int               `json:"schemaVersion"`
	Tool              string            `json:"tool"`
	ToolVersion       string            `json:"toolVersion"`
	Store             string            `json:"store"`
	Exists            bool              `json:"exists"`
	BankExists        bool              `json:"bankExists"`
	Legacy            bool              `json:"legacy,omitempty"`
	LegacyIndexSHA256 string            `json:"legacyIndexSha256,omitempty"`
	Sequence          int               `json:"sequence"`
	Base              *BankBase         `json:"base,omitempty"`
	Counts            map[string]int    `json:"counts"`
	Selection         BankSelection     `json:"selection"`
	Adapters          []BankAdapterView `json:"adapters"`
}

// BankList loads the bank and returns its listing projection. An empty store
// (no bank, no legacy M21 index) is valid and returns Exists=false.
func BankList(storeDir string) (*BankListResult, error) {
	bank, info, err := LoadBank(storeDir)
	if err != nil {
		return nil, err
	}
	result := &BankListResult{
		SchemaVersion:     BankSchemaVersion,
		Tool:              "lin adapters bank list",
		ToolVersion:       ToolVersion,
		Store:             info.StoreDir,
		Exists:            info.Exists || info.Legacy,
		BankExists:        info.Exists,
		Legacy:            info.Legacy,
		LegacyIndexSHA256: info.IndexSHA256,
		Sequence:          bank.Sequence,
		Counts:            bankCounts(bank),
		Selection:         selectionFor(bank),
		Adapters:          BankAdapterViews(bank, info.StoreDir),
	}
	if bank.Base != nil {
		baseCopy := *bank.Base
		result.Base = &baseCopy
	}
	return result, nil
}

// BankStatusOptions configures `lin adapters bank status`.
type BankStatusOptions struct {
	StoreDir string
	Now      func() time.Time
}

// BankIntegrity is the verification summary embedded in status output.
type BankIntegrity struct {
	OK       bool     `json:"ok"`
	Problems []string `json:"problems,omitempty"`
}

// BankStatusReport is the integration-hook status document.
type BankStatusReport struct {
	SchemaVersion     int               `json:"schemaVersion"`
	Tool              string            `json:"tool"`
	ToolVersion       string            `json:"toolVersion"`
	Store             string            `json:"store"`
	BankPath          string            `json:"bankPath"`
	BankExists        bool              `json:"bankExists"`
	Legacy            bool              `json:"legacy,omitempty"`
	LegacyIndexSHA256 string            `json:"legacyIndexSha256,omitempty"`
	Base              *BankBase         `json:"base,omitempty"`
	Counts            map[string]int    `json:"counts"`
	Active            []string          `json:"active"`
	Mappings          map[string]string `json:"mappings"`
	Sessions          map[string]string `json:"sessions"`
	Selection         BankSelection     `json:"selection"`
	Sequence          int               `json:"sequence"`
	HistoryEvents     int               `json:"historyEvents"`
	Integrity         BankIntegrity     `json:"integrity"`
	MigratedFrom      *BankMigration    `json:"migratedFrom,omitempty"`
	Adapters          []BankAdapterView `json:"adapters"`
	CheckedAt         string            `json:"checkedAt"`
}

// BankStatus returns the bank status plus a full read-only integrity check. A
// store with no bank/legacy index is a data error; integrity problems are
// reported in Integrity and the CLI exits 3.
func BankStatus(opts BankStatusOptions) (*BankStatusReport, error) {
	report, err := VerifyBank(BankVerifyOptions{StoreDir: opts.StoreDir, Now: opts.Now})
	if err != nil {
		return nil, err
	}
	bank, info, err := LoadBank(opts.StoreDir)
	if err != nil {
		return nil, err
	}
	result := &BankStatusReport{
		SchemaVersion:     BankSchemaVersion,
		Tool:              "lin adapters bank status",
		ToolVersion:       ToolVersion,
		Store:             info.StoreDir,
		BankPath:          info.BankPath,
		BankExists:        info.Exists,
		Legacy:            info.Legacy,
		LegacyIndexSHA256: info.IndexSHA256,
		Counts:            bankCounts(bank),
		Mappings:          copyStringMap(bank.Mappings),
		Sessions:          copyStringMap(bank.Sessions),
		Selection:         selectionFor(bank),
		Sequence:          bank.Sequence,
		HistoryEvents:     report.HistoryEvents,
		Adapters:          BankAdapterViews(bank, info.StoreDir),
		CheckedAt:         report.VerifiedAt,
	}
	if bank.Base != nil {
		baseCopy := *bank.Base
		result.Base = &baseCopy
	}
	result.Active = append([]string{}, result.Selection.Active...)
	if bank.MigratedFrom != nil {
		migrated := *bank.MigratedFrom
		result.MigratedFrom = &migrated
	}
	problems := append([]string{}, report.Problems...)
	for _, entry := range report.Entries {
		for _, problem := range entry.Problems {
			problems = append(problems, fmt.Sprintf("adapter %s: %s", entry.ID, problem))
		}
	}
	result.Integrity = BankIntegrity{OK: report.OK, Problems: problems}
	return result, nil
}
