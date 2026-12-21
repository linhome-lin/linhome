package selfedit

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/linhome/lin/internal/journal"
	"github.com/linhome/lin/internal/portable"
)

// ObserveOptions selects the home and the optional M25 read-only scan inputs.
// AdapterStore/MemoryDB mirror `lin home status|export`; they are read-only and
// may point at a live external store (e.g. the DSH living-memory DB) because
// state notes may be written while the line is live.
type ObserveOptions struct {
	Home         string
	AdapterStore string
	MemoryDB     string
}

// observedHome is the read-only snapshot of one home used to fill state-note
// machine fields, plan/checkpoint generation pins and drift's live checks.
type observedHome struct {
	Home            string
	LiveFence       string
	LineID          string
	ReadOnlySource  bool
	ContactSheet    string
	Generation      Generation
	AnchorsSHA256   string
	BoardSelfHash   string
	JournalHead     *JournalHead
	MemoryDigest    string
	HomeDigest      string
	MemoryEntries   int
	JournalFiles    int
	JournalEvents   int64
	JournalSessions []portable.SessionInfo
}

func resolveObserveInput(raw, what string) (string, error) {
	if strings.TrimSpace(raw) == "" {
		return "", nil
	}
	resolved, _, err := portable.ResolvePath(raw, what, true)
	return resolved, err
}

// observeHome runs the M25 read-only home scan (no writes to the home; the
// memory snapshot is a temp copy outside every fence) and derives the observed
// generation, anchor hash and journal head.
func observeHome(opts ObserveOptions, now func() time.Time) (*observedHome, error) {
	home, liveFence, err := resolveHome(opts.Home)
	if err != nil {
		return nil, err
	}
	adapterStore, err := resolveObserveInput(opts.AdapterStore, "adapter store")
	if err != nil {
		return nil, err
	}
	memoryDB, err := resolveObserveInput(opts.MemoryDB, "memory database")
	if err != nil {
		return nil, err
	}
	report, err := portable.Status(portable.StatusOptions{
		Home:            home,
		AdapterStore:    adapterStore,
		MemoryDB:        memoryDB,
		AllowLiveSource: true,
		Now:             now,
	})
	if err != nil {
		return nil, err
	}
	observed := &observedHome{
		Home:           report.Home,
		LiveFence:      report.LiveFence,
		LineID:         report.Line.ID,
		ReadOnlySource: report.ReadOnlySource || liveFence != "",
		ContactSheet:   "M26.0 observes the home read-only (M25 scan); it never writes journals, memory, board, anchors or weights",
	}
	observed.AnchorsSHA256 = anchorsSHA256(report.Anchors)
	if report.Board != nil {
		observed.BoardSelfHash = report.Board.SelfSha256
	}
	if report.Memory != nil {
		observed.MemoryDigest = report.Memory.LogicalDigest
		observed.MemoryEntries = report.Memory.Entries
	}
	observed.JournalFiles = report.Journal.Files
	observed.JournalEvents = report.Journal.Events
	observed.JournalSessions = append([]portable.SessionInfo(nil), report.Journal.Sessions...)
	observed.JournalHead = latestJournalHead(report.Journal.Sessions)
	observed.Generation = generationFromReport(report)
	observed.HomeDigest = homeDigest(report, observed)
	return observed, nil
}

// requireIdentity refuses state operations on a home that does not carry the
// line's identity anchors (AGENTS.md and a line id); such a home cannot produce
// meaningful anchors/facts or a stable line binding.
func (h *observedHome) requireIdentity() error {
	if h.LineID == "" || h.AnchorsSHA256 == "" {
		return journal.Dataf("selfedit: home %s has no line identity (AGENTS.md identity anchors and a lineId are required)", h.Home)
	}
	return nil
}

func anchorsSHA256(anchors portable.Anchors) string {
	if anchors.Agents == nil {
		return ""
	}
	builder := strings.Builder{}
	builder.WriteString("linhome-self-anchors-v1\nAGENTS.md\n")
	builder.WriteString(anchors.Agents.Sha256)
	builder.WriteString("\n")
	linAnchors := append([]portable.AnchorFile(nil), anchors.LinAnchors...)
	sort.Slice(linAnchors, func(left, right int) bool { return linAnchors[left].Path < linAnchors[right].Path })
	for _, anchor := range linAnchors {
		builder.WriteString(anchor.Path + "\n" + anchor.Sha256 + "\n")
	}
	return sha256Hex([]byte(builder.String()))
}

func latestJournalHead(sessions []portable.SessionInfo) *JournalHead {
	if len(sessions) == 0 {
		return nil
	}
	sorted := append([]portable.SessionInfo(nil), sessions...)
	sort.Slice(sorted, func(left, right int) bool {
		if sorted[left].CreatedAt != sorted[right].CreatedAt {
			return sorted[left].CreatedAt > sorted[right].CreatedAt
		}
		if sorted[left].LastSeq != sorted[right].LastSeq {
			return sorted[left].LastSeq > sorted[right].LastSeq
		}
		return sorted[left].Path > sorted[right].Path
	})
	head := sorted[0]
	return &JournalHead{Path: head.Path, Seq: head.LastSeq, SHA256: head.Sha256}
}

func generationFromReport(report *portable.StatusReport) Generation {
	generation := Generation{
		Base:    GenerationBase{Quantization: "unknown"},
		Adapter: GenerationAdapter{Kind: "none"},
		Runtime: GenerationRuntime{Engine: "lin", Version: journal.Version, ContextWindow: 0},
	}
	if report.Anchors.Agents != nil {
		generation.Prompt.ConstitutionSHA256 = report.Anchors.Agents.Sha256
	}
	if len(report.Anchors.LinAnchors) > 0 {
		linAnchors := append([]portable.AnchorFile(nil), report.Anchors.LinAnchors...)
		sort.Slice(linAnchors, func(left, right int) bool { return linAnchors[left].Path < linAnchors[right].Path })
		parts := make([]string, 0, len(linAnchors))
		for _, anchor := range linAnchors {
			parts = append(parts, anchor.Path+"="+anchor.Sha256)
		}
		generation.Prompt.PersonaHash = sha256Hex([]byte("linhome-self-persona-v1\n" + strings.Join(parts, "\n")))
	}
	if report.Adapters != nil {
		if report.Adapters.Base != nil {
			generation.Base = GenerationBase{
				Model:         report.Adapters.Base.Model,
				Revision:      report.Adapters.Base.Revision,
				WeightsSHA256: report.Adapters.Base.Hash,
				Quantization:  "unknown",
			}
		}
		active := append([]string(nil), report.Adapters.Active...)
		sort.Strings(active)
		if len(active) > 0 {
			byID := map[string]portable.AdapterEntryPin{}
			for _, entry := range report.Adapters.Entries {
				byID[entry.ID] = entry
			}
			if len(active) == 1 {
				entry := byID[active[0]]
				generation.Adapter = GenerationAdapter{Kind: EditLoRAAdapter, ID: active[0], SHA256: entry.AdapterModelSha256}
			} else {
				parts := make([]string, 0, len(active))
				for _, id := range active {
					parts = append(parts, id+"="+byID[id].AdapterModelSha256)
				}
				generation.Adapter = GenerationAdapter{
					Kind:   EditLoRAAdapter,
					ID:     strings.Join(active, ","),
					SHA256: sha256Hex([]byte("linhome-self-active-adapters-v1\n" + strings.Join(parts, "\n"))),
				}
			}
		}
	}
	generation.ID = generationID(generation)
	return generation
}

// generationID is a content hash of the observed bearer pins (excluding the id
// field): base, adapter, prompt and runtime. Any change to those pins changes
// the generation id.
func generationID(generation Generation) string {
	body, err := canonicalJSON(map[string]any{
		"base":    generation.Base,
		"adapter": generation.Adapter,
		"prompt":  generation.Prompt,
		"runtime": generation.Runtime,
	})
	if err != nil {
		return "gen-unknown"
	}
	return "gen-" + sha256Hex(body)[:12]
}

func homeDigest(report *portable.StatusReport, observed *observedHome) string {
	var memoryDigest string
	if report.Memory != nil {
		memoryDigest = report.Memory.LogicalDigest
	}
	var boardSha, boardSelf string
	if report.Board != nil {
		boardSha = report.Board.Sha256
		boardSelf = report.Board.SelfSha256
	}
	var adapterRegistry string
	var active []string
	if report.Adapters != nil {
		adapterRegistry = report.Adapters.RegistrySha256
		active = append([]string(nil), report.Adapters.Active...)
		sort.Strings(active)
	}
	body, err := canonicalJSON(map[string]any{
		"lineId":          report.Line.ID,
		"anchorsSha256":   observed.AnchorsSHA256,
		"journalDigest":   report.Journal.Digest,
		"memoryDigest":    memoryDigest,
		"boardSha256":     boardSha,
		"boardSelfSha256": boardSelf,
		"adapterRegistry": adapterRegistry,
		"activeAdapters":  active,
	})
	if err != nil {
		return ""
	}
	return sha256Hex([]byte("linhome-self-home-v1\n" + string(body)))
}

// homeStateHash is the observed-home hash used by drift to detect anchor
// changes since the current note was written.
func (h *observedHome) anchorMaterial() string {
	return h.AnchorsSHA256
}

// noteObservedFields maps observed home state onto note machine fields.
func (h *observedHome) noteObservedFields(previousNoteID string, order OrderOfEvidence) NoteMachine {
	machine := NoteMachine{
		HomeDigest:      h.HomeDigest,
		MemoryDigest:    h.MemoryDigest,
		BoardSelfHash:   h.BoardSelfHash,
		AnchorsSHA256:   h.AnchorsSHA256,
		PreviousNoteID:  previousNoteID,
		OrderOfEvidence: order,
	}
	if h.JournalHead != nil {
		copied := *h.JournalHead
		machine.JournalHead = &copied
	}
	return machine
}

// stateRelativePath normalizes a home-relative path to forward slashes.
func stateRelativePath(home, path string) string {
	rel, err := filepath.Rel(home, path)
	if err != nil {
		return filepath.ToSlash(path)
	}
	return filepath.ToSlash(rel)
}

var _ = fmt.Sprintf
