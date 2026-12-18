package board

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/linhome/lin/internal/tui"
)

// FormatBrain renders the status-header brain segment:
//
//	brain: remote · deepseek/deepseek-flash · balance: 12.50 USD
//	brain: remote · deepseek/deepseek-flash · balance: unknown
//	brain: local · qwen2.5-7b
//	brain: unknown
//
// A local brain never mentions a balance (even if a hand-edited state carries
// one); only a remote/rented brain shows "balance: ...".
func FormatBrain(brain Brain) string {
	return "brain: " + strings.Join(brainParts(brain), " · ")
}

// brainParts returns the display pieces of the brain segment, in order: the
// mode label ("local", "remote", or "unknown"), the provider/model route when
// present, and (remote only) the balance or "balance: unknown". Both
// FormatBrain and the renderer's segment-aware header wrapping use it.
func brainParts(brain Brain) []string {
	mode := normalizeMode(brain.Mode)
	label := "unknown"
	if mode != ModeUnknown {
		label = mode
	}
	parts := []string{label}
	if route := routeLabel(brain); route != "" {
		parts = append(parts, route)
	}
	if mode == ModeRemote {
		if brain.Balance != nil {
			parts = append(parts, "balance: "+FormatBalance(brain.Balance))
		} else {
			parts = append(parts, "balance: unknown")
		}
	}
	return parts
}

// FormatRoute renders the route only (no balance) for "Окно для меня":
// "remote · deepseek/deepseek-flash", "local · qwen2.5-7b", or "unknown".
func FormatRoute(brain Brain) string {
	mode := normalizeMode(brain.Mode)
	label := "unknown"
	if mode != ModeUnknown {
		label = mode
	}
	parts := []string{label}
	if route := routeLabel(brain); route != "" {
		parts = append(parts, route)
	}
	return strings.Join(parts, " · ")
}

// routeLabel joins provider and model for display. A local brain is already
// labelled "local", so its route is the model when one is known (a literal
// provider "local" is not repeated); remote and unknown routes keep
// provider/model.
func routeLabel(brain Brain) string {
	provider := strings.TrimSpace(brain.Provider)
	model := strings.TrimSpace(brain.Model)
	if normalizeMode(brain.Mode) == ModeLocal {
		if model != "" {
			return model
		}
		if provider != "" && !strings.EqualFold(provider, ModeLocal) {
			return provider
		}
		return ""
	}
	switch {
	case provider != "" && model != "":
		return provider + "/" + model
	case provider != "":
		return provider
	default:
		return model
	}
}

// FormatBalance renders the remaining account amount with two decimals and the
// currency code when one was recorded. A nil balance is "unknown".
func FormatBalance(balance *Balance) string {
	if balance == nil {
		return "unknown"
	}
	amount := strconv.FormatFloat(balance.Remaining, 'f', 2, 64)
	if currency := strings.TrimSpace(balance.Currency); currency != "" {
		return amount + " " + currency
	}
	return amount
}

// FormatContext renders the context/compaction status parts:
// "working · 34% · 12k/32k", "compacting", "ok", or "" when nothing is set.
func FormatContext(contextState Context) string {
	parts := make([]string, 0, 3)
	if phase := strings.TrimSpace(contextState.Phase); phase != "" {
		parts = append(parts, phase)
	}
	if contextState.Percent != nil {
		parts = append(parts, fmt.Sprintf("%d%%", *contextState.Percent))
	}
	if note := strings.TrimSpace(contextState.Note); note != "" {
		parts = append(parts, note)
	}
	return strings.Join(parts, " · ")
}

// FormatAvailability renders the header availability line:
//
//	Свободен
//	Занят до 14:30 — Работаю. Можешь писать
//	Занят до 16.12 14:30 — <note>     (deadline on another local day)
//	Занят — <note>                    (busy without a deadline)
//
// A busy state whose Until has passed renders as "Свободен": the header shows
// the effective availability at now, not the stale stored flag. The note is
// terminal-sanitized and single-lined.
func FormatAvailability(availability Availability, now time.Time, loc *time.Location) string {
	text, _ := availabilityDisplay(availability, now, loc)
	return text
}

// availabilityDisplay is FormatAvailability plus whether the effective state is
// busy, which the renderer uses for styling.
func availabilityDisplay(availability Availability, now time.Time, loc *time.Location) (string, bool) {
	if loc == nil {
		loc = time.Local
	}
	if now.IsZero() {
		now = time.Now()
	}
	note := strings.TrimSpace(tui.SanitizeTerminalLine(availability.Note))
	suffix := ""
	if note != "" {
		suffix = " — " + note
	}
	if strings.EqualFold(strings.TrimSpace(availability.State), AvailabilityBusy) {
		if raw := strings.TrimSpace(availability.Until); raw != "" {
			if until, err := ParseUntil(raw, now, loc); err == nil {
				if until.After(now) {
					return "Занят до " + FormatUntil(until, now, loc) + suffix, true
				}
				return "Свободен", false
			}
		}
		return "Занят" + suffix, true
	}
	return "Свободен", false
}

// FormatUntil renders a deadline as HH:MM on the same local day, or
// "02.01 15:04" when it falls on another local day.
func FormatUntil(until, now time.Time, loc *time.Location) string {
	if loc == nil {
		loc = time.Local
	}
	if now.IsZero() {
		now = time.Now()
	}
	target := until.In(loc)
	current := now.In(loc)
	if target.Year() == current.Year() && target.YearDay() == current.YearDay() {
		return target.Format("15:04")
	}
	return target.Format("02.01 15:04")
}

// FormatWhen renders a note/worklog timestamp: HH:MM on the same local day,
// "02.01 15:04" otherwise, and "" when the timestamp is absent or unparseable.
func FormatWhen(raw string, now time.Time, loc *time.Location) string {
	instant, ok := parseInstant(raw)
	if !ok {
		return ""
	}
	if loc == nil {
		loc = time.Local
	}
	if now.IsZero() {
		now = time.Now()
	}
	local := instant.In(loc)
	current := now.In(loc)
	if local.Year() == current.Year() && local.YearDay() == current.YearDay() {
		return local.Format("15:04")
	}
	return local.Format("02.01 15:04")
}

// Status is the machine-readable summary `lin board status --json` emits: the
// state document plus the computed display text the TUI paints.
type Status struct {
	StatePath        string         `json:"statePath"`
	StateExists      bool           `json:"stateExists"`
	SchemaVersion    int            `json:"schemaVersion"`
	UpdatedAt        string         `json:"updatedAt,omitempty"`
	Brain            Brain          `json:"brain"`
	BrainText        string         `json:"brainText"`
	RouteText        string         `json:"routeText"`
	Availability     Availability   `json:"availability"`
	AvailabilityText string         `json:"availabilityText"`
	Task             string         `json:"task,omitempty"`
	Context          Context        `json:"context"`
	ContextText      string         `json:"contextText"`
	Notes            []Note         `json:"notes"`
	Unread           int            `json:"unread"`
	Worklog          []WorklogEntry `json:"worklog"`
	// Self is the raw M22 state block (nil when nothing was reported or
	// derived); SelfEffective is the resolved indicator (report over auto),
	// SelfText the painted "Лин: ..." line, SelfIssue the highlighted issue
	// text, SelfSourceLabel the source/age suffix and SelfStale its staleness.
	Self            *SelfState    `json:"self,omitempty"`
	SelfEffective   SelfEffective `json:"selfEffective"`
	SelfText        string        `json:"selfText"`
	SelfIssue       string        `json:"selfIssue,omitempty"`
	SelfSourceLabel string        `json:"selfSourceLabel,omitempty"`
	SelfStale       bool          `json:"selfStale"`
	// Live is the read-only journal observation in live mode (M20); nil for
	// the M19 snapshot-only board. Brain/Context remain the raw state fields;
	// BrainText/RouteText/ContextText are the effective (state-override or
	// live-derived) display values.
	Live *LiveSnapshot `json:"live,omitempty"`
}

// BuildStatus projects a loaded state into the status summary. A nil state is
// treated as the default (missing-file) state.
func BuildStatus(state *State, statePath string, exists bool, now time.Time, loc *time.Location) Status {
	return BuildStatusWithLive(state, statePath, exists, now, loc, nil)
}

// BuildStatusWithLive projects a state plus an optional live journal snapshot
// into the status summary. A non-nil live enables live-mode precedence: an
// explicit state brain/context wins, the live journal supplies the route (when
// no state brain is set) and the context (when no state context is set), and
// the derived live facts are carried in Status.Live. A nil live reproduces the
// M19 snapshot-only status exactly.
func BuildStatusWithLive(state *State, statePath string, exists bool, now time.Time, loc *time.Location, live *LiveSnapshot) Status {
	if state == nil {
		state = Default()
	}
	if loc == nil {
		loc = time.Local
	}
	if now.IsZero() {
		now = time.Now()
	}
	availabilityText, _ := availabilityDisplay(state.Availability, now, loc)
	brain := state.Brain
	contextText := tui.SanitizeTerminalLine(FormatContext(state.Context))
	if live != nil {
		brain = liveEffectiveBrain(state, live)
		contextText = tui.SanitizeTerminalLine(FormatContext(liveEffectiveContext(state, live)))
		if contextText == "" {
			contextText = "unknown"
		}
	}
	notes := state.Notes
	if notes == nil {
		notes = []Note{}
	}
	worklog := state.Worklog
	if worklog == nil {
		worklog = []WorklogEntry{}
	}
	schemaVersion := state.SchemaVersion
	if schemaVersion == 0 {
		schemaVersion = SchemaVersion
	}
	effectiveSelf := ResolveSelf(state)
	selfSourceLabel, _, _, selfStale := selfSourceInfo(effectiveSelf, now)
	if effectiveSelf.Source == SelfSourceNone {
		selfSourceLabel = ""
		selfStale = false
	}
	return Status{
		StatePath:        statePath,
		StateExists:      exists,
		SchemaVersion:    schemaVersion,
		UpdatedAt:        state.UpdatedAt,
		Brain:            state.Brain,
		BrainText:        tui.SanitizeTerminalLine(FormatBrain(brain)),
		RouteText:        tui.SanitizeTerminalLine(FormatRoute(brain)),
		Availability:     state.Availability,
		AvailabilityText: availabilityText,
		Task:             state.Task,
		Context:          state.Context,
		ContextText:      contextText,
		Notes:            notes,
		Unread:           UnreadCount(notes),
		Worklog:          worklog,
		Self:             state.Self,
		SelfEffective:    effectiveSelf,
		SelfText:         FormatSelfLine(effectiveSelf, now),
		SelfIssue:        effectiveSelf.Issue,
		SelfSourceLabel:  selfSourceLabel,
		SelfStale:        selfStale,
		Live:             live,
	}
}
