package node

import (
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/linhome/lin/internal/journal"
)

func nowMillis(t time.Time) int64 {
	if t.IsZero() {
		return time.Now().UTC().UnixMilli()
	}
	return t.UTC().UnixMilli()
}

// FormatTime renders an event/lease timestamp (Unix milliseconds) as UTC
// RFC 3339 milliseconds, matching the journal tooling's display format.
func FormatTime(ms int64) string {
	return time.UnixMilli(ms).UTC().Format("2006-01-02T15:04:05.000Z")
}

// loadLocalLogs reads the node's own log and its per-author replicas. Empty
// logs are omitted. The node's own author must not also appear as a replica.
func loadLocalLogs(loaded *LoadedNode) (map[string][]*Event, error) {
	logs := make(map[string][]*Event)
	own, err := readLogFile(ownLogPath(loaded.Dir))
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	if len(own) > 0 {
		logs[loaded.Config.ID] = own
	}
	paths, err := listNDJSON(replicaDirPath(loaded.Dir))
	if err != nil {
		return nil, err
	}
	for _, path := range paths {
		author, authorErr := authorFromLogPath(path)
		if authorErr != nil {
			return nil, authorErr
		}
		if author == loaded.Config.ID {
			return nil, journal.Dataf("node directory %s has a replica file for its own author %s; the own log must be %s", loaded.Dir, author, OwnLogFile)
		}
		if _, duplicate := logs[author]; duplicate {
			return nil, journal.Dataf("node directory %s has duplicate replica logs for author %s", loaded.Dir, author)
		}
		events, readErr := readLogFile(path)
		if readErr != nil {
			return nil, readErr
		}
		if len(events) > 0 {
			logs[author] = events
		}
	}
	return logs, nil
}

type localView struct {
	logs   map[string][]*Event
	def    *LineDef
	state  *State
	empty  bool
	ownLog []*Event
}

// loadLocalView loads and verifies the local node's replicated view without
// touching the shared transport. It is the read-only path behind status.
func loadLocalView(loaded *LoadedNode, now int64) (*localView, error) {
	logs, err := loadLocalLogs(loaded)
	if err != nil {
		return nil, err
	}
	def, err := DiscoverLine(logs)
	if err != nil {
		return nil, err
	}
	if def == nil {
		if loaded.Config.Line != "" {
			return nil, journal.Dataf("node %s is bound to line %s but no genesis event is present locally; run \"lin node sync\" to restore it from the shared directory", loaded.Config.ID, loaded.Config.Line)
		}
		return &localView{logs: logs, state: emptyState(now), empty: true}, nil
	}
	if loaded.Config.Line != "" && loaded.Config.Line != def.ID {
		return nil, journal.Dataf("node %s is bound to line %s but its local logs carry line %s; refusing to mix lines", loaded.Config.ID, loaded.Config.Line, def.ID)
	}
	if err := VerifyLogs(def, logs); err != nil {
		return nil, err
	}
	state := BuildState(def, logs, now)
	return &localView{logs: logs, def: def, state: state, ownLog: logs[loaded.Config.ID]}, nil
}

func statusFrom(loaded *LoadedNode, view *localView, shared string, now int64) *Status {
	status := &Status{
		Node:   nodeSummary(loaded, shared),
		Shared: shared,
		Now:    now,
		Health: "uninitialized",
	}
	if view == nil || view.empty || view.def == nil {
		status.Hint = "no line yet: run \"lin node sync\" to join the line in the shared directory, or found one with \"lin node init --line <name>\""
		return status
	}
	def := view.def
	state := view.state
	status.Line = def.ID
	status.LineName = def.Body.Name
	status.Genesis = def.Genesis.ID
	status.GenesisTs = def.Genesis.Ts
	status.InitialActive = def.Body.InitialActive
	status.Policy = &def.Body.Policy
	status.Commitments = append([]string(nil), def.Body.Commitments...)
	_, status.Authorized = def.NodeByID[loaded.Config.ID]
	status.Events = state.Events
	status.Authors = state.Authors
	status.Lease = state.Lease
	status.Heads = state.Heads
	status.Head = state.Head
	status.Forks = state.Forks
	status.Faults = state.Faults
	status.Health = state.Health
	status.Hint = statusHint(loaded, view, now)
	return status
}

func statusHint(loaded *LoadedNode, view *localView, now int64) string {
	def := view.def
	state := view.state
	if _, authorized := def.NodeByID[loaded.Config.ID]; !authorized {
		return fmt.Sprintf("this node is not authorized by genesis %s; the founder must include it with --authorize", def.ID)
	}
	if state.Health == "forked" {
		return "fork detected: both branches are preserved; no automatic winner exists; resolve the fork out of band before writing (see docs/DISTRIBUTED-LINE.md)"
	}
	if state.Health == "faulted" {
		return "line view has rule violations or unresolved evidence; sync more peers or resolve the fault before writing"
	}
	if state.Lease == nil {
		if now < def.Genesis.Ts+def.Body.Policy.InitialGraceMs {
			return fmt.Sprintf("no active writer yet: run \"lin node claim\" (initial_active %s has until %s)", def.Body.InitialActive, FormatTime(def.Genesis.Ts+def.Body.Policy.InitialGraceMs))
		}
		return "no active writer: run \"lin node claim\""
	}
	lease := state.Lease
	if lease.Holder == loaded.Config.ID && lease.Active {
		return "this node holds the active lease: run \"lin node checkpoint --home <journal-home>\" to seal a snapshot"
	}
	if lease.Active && lease.Holder != loaded.Config.ID {
		return fmt.Sprintf("active writer is %s; wait for the lease to expire or be released, then run \"lin node claim\"", lease.HolderName)
	}
	if lease.Released {
		return "lease released: run \"lin node claim\" to take the next epoch"
	}
	if lease.Expired {
		return "lease expired: run \"lin node claim\" to take the next epoch"
	}
	return "lease claim starts in the future (clock skew?); inspect timestamps before writing"
}

// StatusOf reads the local node view and returns its status. It never pulls
// from or publishes to the shared transport and never writes any file.
func StatusOf(opts StatusOptions) (*Status, error) {
	loaded, err := LoadNode(opts.Dir)
	if err != nil {
		return nil, err
	}
	now := nowMillis(opts.Now)
	view, err := loadLocalView(loaded, now)
	if err != nil {
		return nil, err
	}
	shared := loaded.Config.Shared
	if shared != "" {
		if resolved, resolveErr := resolveNodePath(shared, "shared directory"); resolveErr == nil {
			shared = resolved
		}
	}
	return statusFrom(loaded, view, shared, now), nil
}

// Init creates a node key and directory. With LineName it also founds a line
// (genesis, own log, shared publication); without LineName it creates a joiner
// that waits for genesis in the shared directory.
func Init(opts InitOptions) (*InitResult, error) {
	name := strings.TrimSpace(opts.Name)
	if name == "" {
		return nil, journal.Usagef("node: --name must not be blank")
	}
	if len(name) > 256 {
		return nil, journal.Usagef("node: --name is too long (limit 256 bytes)")
	}
	nodeDir, shared, err := resolveNodeAndShared(opts.Dir, opts.Shared)
	if err != nil {
		return nil, err
	}
	now := nowMillis(opts.Now)
	founder := strings.TrimSpace(opts.LineName) != ""
	if !founder && (len(opts.Authorize) > 0 || strings.TrimSpace(opts.InitialActive) != "" || opts.TTL > 0 || len(opts.Commitments) > 0) {
		return nil, journal.Usagef("node: --authorize, --initial-active, --ttl and --commitment require --line (they define the genesis)")
	}
	ttlMs := int64(DefaultLeaseTTLMs)
	if founder {
		ttl := opts.TTL
		if ttl == 0 {
			ttl = DefaultLeaseTTL
		}
		ttlMs = ttl.Milliseconds()
		if ttlMs < MinLeaseTTLMs || ttlMs > MaxLeaseTTLMs {
			return nil, journal.Usagef("node: --ttl must be between %dms and %dms (got %dms)", MinLeaseTTLMs, MaxLeaseTTLMs, ttlMs)
		}
	}

	publicKey, privateKey, err := generateKey()
	if err != nil {
		return nil, err
	}
	id := NodeID(publicKey)
	encPublicText, err := encryptionPublicKeyTextForSeed(privateKey.Seed())
	if err != nil {
		return nil, err
	}
	config := NodeConfig{
		Version:      NodeVersion,
		ID:           id,
		Name:         name,
		PublicKey:    PublicKeyText(publicKey),
		EncPublicKey: encPublicText,
		Shared:       shared,
		CreatedAt:    now,
	}

	var genesis *Event
	var genesisBody GenesisBody
	var founderHint string
	if founder {
		lineName := strings.TrimSpace(opts.LineName)
		if len(lineName) > 256 {
			return nil, journal.Usagef("node: --line name is too long (limit 256 bytes)")
		}
		records := []NodeRecord{nodeRecordForConfig(config)}
		seen := map[string]bool{id: true}
		for _, target := range opts.Authorize {
			descriptor, resolveErr := ResolveAuthorizeTarget(shared, target)
			if resolveErr != nil {
				return nil, resolveErr
			}
			if descriptor.ID == id {
				return nil, journal.Usagef("node: --authorize %q names this node; it is always authorized", target)
			}
			if seen[descriptor.ID] {
				return nil, journal.Usagef("node: --authorize lists node %s more than once", descriptor.ID)
			}
			seen[descriptor.ID] = true
			records = append(records, nodeRecordFromDescriptor(descriptor))
		}
		sort.SliceStable(records[1:], func(left, right int) bool { return records[1+left].ID < records[1+right].ID })
		initialActive := strings.TrimSpace(opts.InitialActive)
		if initialActive == "" {
			initialActive = id
		}
		if !seen[initialActive] {
			return nil, journal.Usagef("node: --initial-active %q is not an authorized node of this line", initialActive)
		}
		commitments := make([]string, 0, len(opts.Commitments))
		for _, commitment := range opts.Commitments {
			trimmed := strings.TrimSpace(commitment)
			if trimmed == "" {
				continue
			}
			if len(trimmed) > 4000 {
				return nil, journal.Usagef("node: a commitment is too long (limit 4000 bytes)")
			}
			commitments = append(commitments, trimmed)
		}
		genesisBody = GenesisBody{
			Name:          lineName,
			FoundedAt:     now,
			Nodes:         records,
			InitialActive: initialActive,
			Policy:        Policy{LeaseTTLMs: ttlMs, InitialGraceMs: ttlMs},
			Commitments:   commitments,
		}
		// A shared directory carries at most one line. Refuse to found a second
		// line into a shared directory that already has event logs.
		existing, listErr := listNDJSON(sharedLogsPath(shared))
		if listErr != nil {
			return nil, listErr
		}
		if len(existing) > 0 {
			return nil, journal.Refusalf("node: refusing to found a new line in %s: %s already holds event logs; use a fresh shared directory or join that line", shared, sharedLogsPath(shared))
		}
		genesis, err = newGenesisEvent(privateKey, id, genesisBody, now)
		if err != nil {
			return nil, fmt.Errorf("sign genesis: %w", err)
		}
		if err := VerifyEvent(genesis, publicKey); err != nil {
			return nil, journal.Dataf("internal genesis self-check failed: %v", err)
		}
		lineID, err := LineID(genesisBody)
		if err != nil {
			return nil, err
		}
		config.Line = lineID
		founderHint = "line founded. Authorized nodes: " + strconvJoinNodeNames(records) + ". Next: run \"lin node claim\" on the initial active node, then \"lin node checkpoint --home <journal-home>\"."
	}

	if err := ensureNodeDirNew(nodeDir); err != nil {
		return nil, err
	}
	if err := writeNewKeyFile(nodeDir, privateKey); err != nil {
		return nil, err
	}
	if err := writeNodeConfig(nodeDir, config); err != nil {
		return nil, err
	}
	if err := publishDescriptor(shared, config); err != nil {
		return nil, err
	}
	result := &InitResult{Node: nodeSummary(&LoadedNode{Config: config, Dir: nodeDir}, shared), Shared: shared, Founder: founder}
	if founder {
		if err := writeLogAtomic(ownLogPath(nodeDir), []*Event{genesis}, 0o600); err != nil {
			return nil, err
		}
		if err := writeLogAtomic(sharedLogPath(shared, id), []*Event{genesis}, 0o644); err != nil {
			return nil, err
		}
		result.Line = config.Line
		result.LineName = genesisBody.Name
		result.Genesis = genesis.ID
		result.Event = genesis.ID
		result.Hint = founderHint
	} else {
		result.Hint = "node key created and descriptor published. Next: run \"lin node sync\" after the founder initializes the line with --line and authorizes this node."
	}
	return result, nil
}

func strconvJoinNodeNames(records []NodeRecord) string {
	parts := make([]string, 0, len(records))
	for _, record := range records {
		parts = append(parts, record.Name+" ("+record.ID+")")
	}
	return strings.Join(parts, ", ")
}

// pullShared reads every author log published in the shared transport.
func pullShared(shared string) (map[string][]*Event, int, error) {
	logsDir := sharedLogsPath(shared)
	info, err := os.Stat(logsDir)
	if err != nil {
		if os.IsNotExist(err) {
			// An empty or not-yet-created transport is a valid seed target: a
			// node that already holds a line can publish its log into it (see
			// docs/DISTRIBUTED-LINE.md, "seed a fresh transport"). A joiner
			// with no local genesis still fails later on "no genesis event".
			return map[string][]*Event{}, 0, nil
		}
		return nil, 0, fmt.Errorf("stat shared logs %s: %w", logsDir, err)
	}
	if !info.IsDir() {
		return nil, 0, journal.Dataf("shared logs path %s is not a directory", logsDir)
	}
	paths, err := listNDJSON(logsDir)
	if err != nil {
		return nil, 0, err
	}
	logs := make(map[string][]*Event, len(paths))
	total := 0
	for _, path := range paths {
		author, authorErr := authorFromLogPath(path)
		if authorErr != nil {
			return nil, 0, authorErr
		}
		if _, duplicate := logs[author]; duplicate {
			return nil, 0, journal.Dataf("shared directory %s carries more than one log for author %s", shared, author)
		}
		events, readErr := readLogFile(path)
		if readErr != nil {
			return nil, 0, readErr
		}
		if len(events) == 0 {
			continue
		}
		logs[author] = events
		total += len(events)
	}
	return logs, total, nil
}

type syncOutcome struct {
	loaded *LoadedNode
	def    *LineDef
	state  *State
	logs   map[string][]*Event
	shared string
	result *SyncResult
}

// syncInternal pulls the shared logs, verifies and merges them, writes the
// local replicas, publishes this node's log/descriptor and returns the folded
// view. It does not convert an unhealthy line view into an error; Sync and the
// write commands decide that.
func syncInternal(opts SyncOptions) (*syncOutcome, error) {
	loaded, err := LoadNode(opts.Dir)
	if err != nil {
		return nil, err
	}
	sharedRaw := opts.Shared
	if strings.TrimSpace(sharedRaw) == "" {
		sharedRaw = loaded.Config.Shared
	}
	nodeDir, shared, err := resolveNodeAndShared(loaded.Dir, sharedRaw)
	if err != nil {
		return nil, err
	}
	if nodeDir != loaded.Dir {
		return nil, journal.Dataf("node directory resolved inconsistently (%s vs %s)", nodeDir, loaded.Dir)
	}
	now := nowMillis(opts.Now)

	localLogs, err := loadLocalLogs(loaded)
	if err != nil {
		return nil, err
	}
	sharedLogs, sharedEvents, err := pullShared(shared)
	if err != nil {
		return nil, err
	}
	localDef, err := DiscoverLine(localLogs)
	if err != nil {
		return nil, err
	}
	sharedDef, err := DiscoverLine(sharedLogs)
	if err != nil {
		return nil, err
	}
	switch {
	case localDef != nil && sharedDef != nil && localDef.ID != sharedDef.ID:
		return nil, journal.Dataf("local logs carry line %s but shared directory %s carries line %s; refusing to merge two lines", localDef.ID, shared, sharedDef.ID)
	case localDef == nil && sharedDef == nil:
		return nil, journal.Dataf("no genesis event found in shared directory %s or local node; wait for the founder to initialize the line", shared)
	}
	def := sharedDef
	if def == nil {
		def = localDef
	}
	if loaded.Config.Line != "" && loaded.Config.Line != def.ID {
		return nil, journal.Dataf("node %s is bound to line %s but the shared directory carries line %s; refusing to merge lines", loaded.Config.ID, loaded.Config.Line, def.ID)
	}
	if err := VerifyLogs(def, sharedLogs); err != nil {
		return nil, err
	}
	if err := VerifyLogs(def, localLogs); err != nil {
		return nil, err
	}
	if _, authorized := def.NodeByID[loaded.Config.ID]; !authorized {
		names := make([]string, 0, len(def.Nodes))
		for _, record := range def.Nodes {
			names = append(names, record.ID+" ("+record.Name+")")
		}
		return nil, journal.Refusalf("node %s (%s) is not authorized by genesis %s; authorized nodes: %s. The founder must include this node with --authorize.", loaded.Config.ID, loaded.Config.Name, def.ID, strings.Join(names, ", "))
	}

	merged := make(map[string][]*Event)
	authorsSet := make(map[string]bool)
	for author := range localLogs {
		authorsSet[author] = true
	}
	for author := range sharedLogs {
		authorsSet[author] = true
	}
	authors := make([]string, 0, len(authorsSet))
	for author := range authorsSet {
		authors = append(authors, author)
	}
	sort.Strings(authors)

	pulled := make([]string, 0)
	peerBehind := make([]string, 0)
	newEvents := 0
	adoptedOwnEvents := 0
	adoptOwnLog := false
	clearAdoptFlag := false
	var adoptedOwnForWrite []*Event
	for _, author := range authors {
		localEvents := localLogs[author]
		sharedEventsFor, hasShared := sharedLogs[author]
		if author == loaded.Config.ID {
			if !hasShared {
				merged[author] = localEvents
				continue
			}
			relation := prefixRelation(localEvents, sharedEventsFor)
			switch relation {
			case 0, 2: // equal, or local is ahead of the shared copy (unpublished local events)
				merged[author] = localEvents
				if loaded.Config.AdoptOwnLog && len(localEvents) > 0 {
					clearAdoptFlag = true
				}
			case 1:
				// A node restored from key shares has no local own log; its
				// verified signed history lives in the transport. Adopt it only
				// when key restore set adopt_own_log (and verify the whole merged
				// set below); ordinary nodes keep the M15 fail-closed rule.
				if !loaded.Config.AdoptOwnLog {
					return nil, journal.Dataf("shared copy of own log %s contains %d event(s) this node never wrote; refusing to adopt them as its own history", author, len(sharedEventsFor)-len(localEvents))
				}
				merged[author] = sharedEventsFor
				adoptOwnLog = true
				adoptedOwnEvents = len(sharedEventsFor) - len(localEvents)
				adoptedOwnForWrite = sharedEventsFor
				clearAdoptFlag = true
			default:
				conflictPath, saveErr := saveConflict(loaded.Dir, author, sharedEventsFor)
				if saveErr != nil {
					return nil, journal.Dataf("shared copy of own log %s diverges from the local own log; saving conflict failed: %v", author, saveErr)
				}
				return nil, journal.Dataf("shared copy of own log %s diverges from the local own log; the conflicting copy is saved at %s", author, conflictPath)
			}
			continue
		}
		if !hasShared {
			if len(localEvents) > 0 {
				merged[author] = localEvents
			}
			continue
		}
		events, added, behind, mergeErr := mergeAuthorEvents(author, localEvents, sharedEventsFor)
		if mergeErr != nil {
			conflictPath, saveErr := saveConflict(loaded.Dir, author, sharedEventsFor)
			if saveErr != nil {
				return nil, journal.Dataf("%v; saving conflicting log failed: %v", mergeErr, saveErr)
			}
			return nil, journal.Dataf("%v; conflicting shared log saved at %s", mergeErr, conflictPath)
		}
		if len(events) > 0 {
			merged[author] = events
		}
		if added > 0 {
			pulled = append(pulled, author)
			newEvents += added
		}
		if behind {
			peerBehind = append(peerBehind, author)
		}
	}
	if err := VerifyLogs(def, merged); err != nil {
		return nil, err
	}
	state := BuildState(def, merged, now)
	if adoptOwnLog {
		if err := writeLogAtomic(ownLogPath(loaded.Dir), adoptedOwnForWrite, 0o600); err != nil {
			return nil, fmt.Errorf("adopt verified own log from the transport: %w", err)
		}
	}

	// Persist local replicas only after the whole merge verified.
	for author, events := range merged {
		if author == loaded.Config.ID || len(events) == 0 {
			continue
		}
		if err := writeLogAtomic(replicaLogPath(loaded.Dir, author), events, 0o600); err != nil {
			return nil, err
		}
	}
	// Remember the line and an explicitly supplied transport. Persisting the
	// --shared override means a later command without the flag cannot silently
	// fall back to a stale transport (for example after a partition heal).
	configDirty := false
	if loaded.Config.Line != def.ID {
		loaded.Config.Line = def.ID
		configDirty = true
	}
	if loaded.Config.Shared != shared {
		loaded.Config.Shared = shared
		configDirty = true
	}
	if clearAdoptFlag && loaded.Config.AdoptOwnLog {
		loaded.Config.AdoptOwnLog = false
		configDirty = true
	}
	if configDirty {
		if err := writeNodeConfig(loaded.Dir, loaded.Config); err != nil {
			return nil, err
		}
	}
	publishConfig := loaded.Config
	if err := publishDescriptor(shared, publishConfig); err != nil {
		return nil, err
	}
	published := true
	ownEvents := merged[loaded.Config.ID]
	if len(ownEvents) > 0 {
		if err := writeLogAtomic(sharedLogPath(shared, loaded.Config.ID), ownEvents, 0o644); err != nil {
			return nil, fmt.Errorf("merge succeeded locally but publishing the own log to %s failed: %w; run \"lin node sync\" to retry publication", shared, err)
		}
	}
	// Mirror verified peer logs that this node holds when the transport copy is
	// missing or behind. Logs are signed and append-only, so republishing a
	// verified prefix/superset never forges an author's history; it lets any
	// node that holds the line re-seed or repair a fresh transport.
	mirrored := make([]string, 0)
	for _, author := range authors {
		if author == loaded.Config.ID {
			continue
		}
		events := merged[author]
		if len(events) == 0 {
			continue
		}
		sharedEventsFor, hasShared := sharedLogs[author]
		needMirror := !hasShared
		if hasShared {
			switch prefixRelation(sharedEventsFor, events) {
			case 0:
				needMirror = false
			case 1: // the transport copy is a strict prefix; repair it
				needMirror = true
			case 2, 3:
				// Merged is never shorter than the transport copy (merge keeps the
				// longer prefix), and divergence already failed the merge above.
				return nil, journal.Dataf("internal merge inconsistency for %s: cannot mirror a log that is ahead of or divergent from the merged view", author)
			}
		}
		if !needMirror {
			continue
		}
		if err := writeLogAtomic(sharedLogPath(shared, author), events, 0o644); err != nil {
			return nil, fmt.Errorf("merge succeeded locally but mirroring %s's log to %s failed: %w; run \"lin node sync\" to retry publication", author, shared, err)
		}
		mirrored = append(mirrored, author)
	}
	pulledContent, mirroredContent, missingContent, err := syncContent(loaded, def, shared, merged, state)
	if err != nil {
		return nil, err
	}
	result := &SyncResult{
		Status:           statusFrom(loaded, &localView{logs: merged, def: def, state: state, ownLog: ownEvents}, shared, now),
		Pulled:           pulled,
		PeerBehind:       peerBehind,
		Mirrored:         mirrored,
		NewEvents:        newEvents,
		SharedEvents:     sharedEvents,
		Published:        published,
		PulledContent:    pulledContent,
		MirroredContent:  mirroredContent,
		MissingContent:   missingContent,
		AdoptedOwnEvents: adoptedOwnEvents,
	}
	return &syncOutcome{loaded: loaded, def: def, state: state, logs: merged, shared: shared, result: result}, nil
}

// Sync replicates between this node and the shared transport, verifies and
// merges the event sets, and reports forks/faults. A fork or fault is returned
// as a data error while preserving and publishing the evidence.
func Sync(opts SyncOptions) (*SyncResult, error) {
	outcome, err := syncInternal(opts)
	if err != nil {
		return nil, err
	}
	result := outcome.result
	if health := result.Status.Health; health != "ok" {
		forkText := "0 forks"
		if len(result.Status.Forks) > 0 {
			forkText = fmt.Sprintf("%d fork(s), first %s", len(result.Status.Forks), result.Status.Forks[0].ID)
		}
		return result, journal.Dataf("line view is %s (%s, %d fault(s)); evidence is preserved locally and published to %s; no write is allowed until the conflict is resolved", health, forkText, len(result.Status.Faults), outcome.shared)
	}
	if gapErr := contentGapError(result); gapErr != nil {
		return result, gapErr
	}
	return result, nil
}

// contentGapError reports checkpoints whose sealed content bundle is missing
// from both the local cache and the transport. Writes fail closed because
// continuing on an unverified home could silently drop sealed work.
func contentGapError(result *SyncResult) error {
	if result == nil || len(result.MissingContent) == 0 {
		return nil
	}
	return journal.Dataf("line content is incomplete: %d checkpoint content bundle(s) are unavailable (%s); sync from a node that holds them before writing", len(result.MissingContent), strings.Join(result.MissingContent, ", "))
}

// appendAndPublish appends one signed event to the local own log, publishes it
// to the shared transport and returns the updated event log and state. A local
// append that fails to publish is reported as an error; the local event stays
// durable and a later sync retries publication.
func appendAndPublish(outcome *syncOutcome, event *Event, now int64) (*State, error) {
	own := append([]*Event(nil), outcome.logs[outcome.loaded.Config.ID]...)
	if len(own) > 0 {
		if event.Seq != own[len(own)-1].Seq+1 || event.Prev != own[len(own)-1].ID {
			return nil, fmt.Errorf("internal event chaining error for %s", outcome.loaded.Config.ID)
		}
	} else if event.Seq != 1 || event.Prev != "" {
		return nil, fmt.Errorf("internal first-event chaining error for %s", outcome.loaded.Config.ID)
	}
	if err := appendEvent(ownLogPath(outcome.loaded.Dir), event); err != nil {
		return nil, err
	}
	own = append(own, event)
	merged := make(map[string][]*Event, len(outcome.logs)+1)
	for author, events := range outcome.logs {
		merged[author] = events
	}
	merged[outcome.loaded.Config.ID] = own
	if err := VerifyLogs(outcome.def, merged); err != nil {
		return nil, journal.Dataf("new event failed verification after append: %v", err)
	}
	state := BuildState(outcome.def, merged, now)
	if err := writeLogAtomic(sharedLogPath(outcome.shared, outcome.loaded.Config.ID), own, 0o644); err != nil {
		return nil, fmt.Errorf("event %s is committed locally but publishing to %s failed: %w; run \"lin node sync\" to retry publication", shortID(event.ID), outcome.shared, err)
	}
	outcome.logs = merged
	outcome.state = state
	return state, nil
}

func (outcome *syncOutcome) nextOwnEvent(kind string, ts int64, body any) (*Event, error) {
	own := outcome.logs[outcome.loaded.Config.ID]
	seq := int64(1)
	prev := ""
	if len(own) > 0 {
		seq = own[len(own)-1].Seq + 1
		prev = own[len(own)-1].ID
	}
	return NewSignedEvent(outcome.loaded.PrivateKey, outcome.def.ID, outcome.loaded.Config.ID, seq, prev, kind, ts, body)
}

// Claim acquires the active-writer lease for the next epoch, or reports that
// this node already holds the unexpired lease. It refuses while another node's
// lease is active, before the initial grace period for a non-initial node, or
// while the line view is forked/faulted.
func Claim(opts ClaimOptions) (*ClaimResult, error) {
	outcome, err := syncInternal(SyncOptions{Dir: opts.Dir, Shared: opts.Shared, Now: opts.Now})
	if err != nil {
		return nil, err
	}
	if err := contentGapError(outcome.result); err != nil {
		return nil, err
	}
	now := nowMillis(opts.Now)
	state := BuildState(outcome.def, outcome.logs, now)
	status := statusFrom(outcome.loaded, &localView{logs: outcome.logs, def: outcome.def, state: state, ownLog: outcome.logs[outcome.loaded.Config.ID]}, outcome.shared, now)
	if state.Health != "ok" {
		return nil, journal.Dataf("refusing to claim: line view is %s (%d fork(s), %d fault(s)); resolve the conflict before writing", state.Health, len(state.Forks), len(state.Faults))
	}
	if _, authorized := outcome.def.NodeByID[outcome.loaded.Config.ID]; !authorized {
		return nil, journal.Refusalf("node %s is not authorized by genesis %s", outcome.loaded.Config.ID, outcome.def.ID)
	}
	self := outcome.loaded.Config.ID
	var epoch int64
	var prevLease string
	if lease := state.Lease; lease != nil {
		switch {
		case lease.Holder == self && lease.Active:
			return &ClaimResult{Status: status, Claimed: false, AlreadyActive: true, Lease: lease}, nil
		case lease.Active:
			return nil, journal.Refusalf("lease epoch %d is active until %s and held by %s (%s); wait for expiry, a release, or --ttl before claiming", lease.Epoch, FormatTime(lease.ExpiresAt), lease.HolderName, lease.Holder)
		case lease.Released || lease.Expired:
			epoch = lease.Epoch + 1
			prevLease = lease.ClaimEvent
		default:
			return nil, journal.Refusalf("lease epoch %d held by %s starts at %s (future signed timestamp); refusing to claim over an unstarted lease", lease.Epoch, lease.HolderName, FormatTime(lease.ClaimedAt))
		}
	} else {
		epoch = 1
		graceEnd := outcome.def.Genesis.Ts + outcome.def.Body.Policy.InitialGraceMs
		if self != outcome.def.Body.InitialActive && now < graceEnd {
			return nil, journal.Refusalf("epoch 1 is reserved for initial_active %s until %s; wait for the initial grace period or a claim by that node", outcome.def.Body.InitialActive, FormatTime(graceEnd))
		}
	}
	ttl := opts.TTL
	if ttl == 0 {
		ttl = time.Duration(outcome.def.Body.Policy.LeaseTTLMs) * time.Millisecond
	}
	ttlMs := ttl.Milliseconds()
	if ttlMs < MinLeaseTTLMs || ttlMs > MaxLeaseTTLMs {
		return nil, journal.Usagef("node: --ttl must be between %dms and %dms (got %dms)", MinLeaseTTLMs, MaxLeaseTTLMs, ttlMs)
	}
	body := LeaseClaimBody{Epoch: epoch, PrevLease: prevLease, TTLMs: ttlMs, ExpiresAt: now + ttlMs}
	event, err := outcome.nextOwnEvent(KindLeaseClaim, now, body)
	if err != nil {
		return nil, err
	}
	updated, err := appendAndPublish(outcome, event, now)
	if err != nil {
		return nil, err
	}
	updatedStatus := statusFrom(outcome.loaded, &localView{logs: outcome.logs, def: outcome.def, state: updated, ownLog: outcome.logs[outcome.loaded.Config.ID]}, outcome.shared, now)
	return &ClaimResult{Status: updatedStatus, Claimed: true, Event: event.ID, Lease: updated.Lease}, nil
}

// Checkpoint seals the current v4 journal state under this node's active lease.
// The journal home is only read; the checkpoint is signed and published.
func Checkpoint(opts CheckpointOptions) (*CheckpointResult, error) {
	outcome, err := syncInternal(SyncOptions{Dir: opts.Dir, Shared: opts.Shared, Now: opts.Now})
	if err != nil {
		return nil, err
	}
	if err := contentGapError(outcome.result); err != nil {
		return nil, err
	}
	now := nowMillis(opts.Now)
	self := outcome.loaded.Config.ID
	checkLease := func(state *State) (*LeaseView, error) {
		if state.Health != "ok" {
			return nil, journal.Dataf("refusing to checkpoint: line view is %s (%d fork(s), %d fault(s)); resolve the conflict before writing", state.Health, len(state.Forks), len(state.Faults))
		}
		lease := state.Lease
		switch {
		case lease == nil:
			return nil, journal.Refusalf("this node does not hold the active lease; run \"lin node claim\" first")
		case lease.Holder != self:
			return nil, journal.Refusalf("active lease epoch %d is held by %s (%s) until %s; only the active writer may checkpoint", lease.Epoch, lease.HolderName, lease.Holder, FormatTime(lease.ExpiresAt))
		case lease.Released:
			return nil, journal.Refusalf("lease epoch %d was released at %s; run \"lin node claim\" to take the next epoch", lease.Epoch, FormatTime(lease.ReleasedAt))
		case lease.Expired:
			return nil, journal.Refusalf("lease epoch %d expired at %s; run \"lin node claim\" to take the next epoch", lease.Epoch, FormatTime(lease.ExpiresAt))
		case !lease.Active:
			return nil, journal.Refusalf("lease epoch %d is not active (starts at %s)", lease.Epoch, FormatTime(lease.ClaimedAt))
		}
		return lease, nil
	}
	note := strings.TrimSpace(opts.Note)
	if len(note) > 4000 {
		return nil, journal.Usagef("node: --note is too long (limit 4000 bytes)")
	}
	state := BuildState(outcome.def, outcome.logs, now)
	lease, err := checkLease(state)
	if err != nil {
		return nil, err
	}

	var body CheckpointBody
	if opts.Replicate {
		if err := contentEncryptionReady(outcome.def, outcome.loaded); err != nil {
			return nil, err
		}
		homeAbs, homeErr := resolveContentHome(opts.Home, "content home")
		if homeErr != nil {
			return nil, homeErr
		}
		collection, collectErr := collectContentFiles(homeAbs, strings.TrimSpace(opts.MemoryDB), !opts.NoWorkspace)
		if collectErr != nil {
			return nil, collectErr
		}
		// Collecting and hashing a home can take time. With a real clock,
		// re-check the lease at the timestamp the checkpoint will carry so a
		// snapshot that finished after expiry is never signed as in-term.
		if opts.Now.IsZero() {
			now = nowMillis(time.Time{})
			state = BuildState(outcome.def, outcome.logs, now)
			lease, err = checkLease(state)
			if err != nil {
				return nil, err
			}
		}
		prevCheckpoint, prevErr := checkpointPrev(state)
		if prevErr != nil {
			return nil, prevErr
		}
		payload, payloadErr := buildContentPayload(collection, outcome.def, outcome.loaded, now, note)
		if payloadErr != nil {
			return nil, payloadErr
		}
		bundleBytes, ref, _, bundleErr := buildContentBundle(outcome.def, outcome.loaded, payload, lease.Epoch, lease.ClaimEvent, prevCheckpoint, now)
		if bundleErr != nil {
			return nil, bundleErr
		}
		if err := publishContentBundle(outcome.loaded, outcome.shared, bundleBytes, ref); err != nil {
			return nil, err
		}
		body = CheckpointBody{
			Epoch:          lease.Epoch,
			Lease:          lease.ClaimEvent,
			PrevCheckpoint: prevCheckpoint,
			Journal:        payload.Manifest.Journal,
			Note:           note,
			Content:        ref,
		}
	} else {
		snapshot, snapshotErr := SnapshotJournal(opts.Home)
		if snapshotErr != nil {
			return nil, snapshotErr
		}
		// Reading and decoding a large journal home can take time. With a real
		// clock, re-check the lease at the timestamp the checkpoint will carry so
		// a snapshot that finished after expiry is never signed as in-term.
		if opts.Now.IsZero() {
			now = nowMillis(time.Time{})
			state = BuildState(outcome.def, outcome.logs, now)
			lease, err = checkLease(state)
			if err != nil {
				return nil, err
			}
		}
		prevCheckpoint, prevErr := checkpointPrev(state)
		if prevErr != nil {
			return nil, prevErr
		}
		body = CheckpointBody{
			Epoch:          lease.Epoch,
			Lease:          lease.ClaimEvent,
			PrevCheckpoint: prevCheckpoint,
			Journal:        *snapshot,
			Note:           note,
		}
	}
	event, err := outcome.nextOwnEvent(KindCheckpoint, now, body)
	if err != nil {
		return nil, err
	}
	updated, err := appendAndPublish(outcome, event, now)
	if err != nil {
		return nil, err
	}
	updatedStatus := statusFrom(outcome.loaded, &localView{logs: outcome.logs, def: outcome.def, state: updated, ownLog: outcome.logs[outcome.loaded.Config.ID]}, outcome.shared, now)
	view := CheckpointView{
		Event:         event.ID,
		Author:        self,
		AuthorName:    outcome.loaded.Config.Name,
		Epoch:         body.Epoch,
		Ts:            event.Ts,
		Prev:          body.PrevCheckpoint,
		JournalDigest: body.Journal.Digest,
		JournalFiles:  body.Journal.FileCount,
		JournalBytes:  body.Journal.TotalBytes,
		JournalEvents: body.Journal.TotalEvents,
		Note:          body.Note,
		Journal:       &body.Journal,
		Content:       body.Content,
	}
	return &CheckpointResult{Status: updatedStatus, Event: event.ID, Checkpoint: &view, Content: body.Content}, nil
}

// checkpointPrev returns the current unique checkpoint head, or an error when
// the line is forked (multiple heads) and no single parent can be chosen.
func checkpointPrev(state *State) (string, error) {
	if state.Head != nil {
		return state.Head.Event, nil
	}
	if len(state.Heads) > 0 {
		return "", journal.Dataf("refusing to checkpoint: %d checkpoint heads exist without a unique head; resolve the fork first", len(state.Heads))
	}
	return "", nil
}

// Release voluntarily gives up this node's lease so a successor can take over
// immediately instead of waiting for the TTL.
func Release(opts ReleaseOptions) (*ReleaseResult, error) {
	outcome, err := syncInternal(SyncOptions{Dir: opts.Dir, Shared: opts.Shared, Now: opts.Now})
	if err != nil {
		return nil, err
	}
	if err := contentGapError(outcome.result); err != nil {
		return nil, err
	}
	now := nowMillis(opts.Now)
	state := BuildState(outcome.def, outcome.logs, now)
	status := statusFrom(outcome.loaded, &localView{logs: outcome.logs, def: outcome.def, state: state, ownLog: outcome.logs[outcome.loaded.Config.ID]}, outcome.shared, now)
	if state.Health != "ok" {
		return nil, journal.Dataf("refusing to release: line view is %s (%d fork(s), %d fault(s)); resolve the conflict first", state.Health, len(state.Forks), len(state.Faults))
	}
	self := outcome.loaded.Config.ID
	lease := state.Lease
	if lease == nil {
		return nil, journal.Refusalf("there is no active lease to release")
	}
	if lease.Holder != self {
		return nil, journal.Refusalf("lease epoch %d is held by %s (%s); only the holder may release it", lease.Epoch, lease.HolderName, lease.Holder)
	}
	if lease.Released {
		return &ReleaseResult{Status: status, Lease: lease, Already: true}, nil
	}
	if now < lease.ClaimedAt {
		return nil, journal.Refusalf("lease epoch %d starts at %s (future signed timestamp); refusing to release before it starts", lease.Epoch, FormatTime(lease.ClaimedAt))
	}
	reason := strings.TrimSpace(opts.Reason)
	if len(reason) > 2000 {
		return nil, journal.Usagef("node: --reason is too long (limit 2000 bytes)")
	}
	body := LeaseReleaseBody{Epoch: lease.Epoch, Lease: lease.ClaimEvent, Reason: reason}
	event, err := outcome.nextOwnEvent(KindLeaseRelease, now, body)
	if err != nil {
		return nil, err
	}
	updated, err := appendAndPublish(outcome, event, now)
	if err != nil {
		return nil, err
	}
	updatedStatus := statusFrom(outcome.loaded, &localView{logs: outcome.logs, def: outcome.def, state: updated, ownLog: outcome.logs[outcome.loaded.Config.ID]}, outcome.shared, now)
	return &ReleaseResult{Status: updatedStatus, Event: event.ID, Lease: updated.Lease}, nil
}
