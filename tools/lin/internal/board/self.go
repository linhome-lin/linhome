package board

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/linhome/lin/internal/journal"
	"github.com/linhome/lin/internal/tui"
)

// M22 "Состояние Лина" (Lin state) social indicator: an honest, optional
// self-report plus a heuristic auto suggestion derived from local metrics. The
// indicator is a friendly signal ("something may be wrong"), not a medical or
// mental-health measurement, not a diagnosis, and not a tool to pressure or
// manipulate anyone. The self-report is what Lin says about itself; the auto
// suggestion is derived only from observable local facts and never invents a
// value. Precedence is per field: the explicit self-report wins, the auto
// suggestion fills only fields the report leaves out (see docs/M22-STATE-INDICATOR.md).
//
// The block lives in board-state.json as the optional "self" object:
//
//	"self": {
//	  "report": {"clarity":"strained","load":62,"health":"degraded","mood":"tired",
//	             "issue":"lost a fact","note":"...","at":"<RFC3339>","source":"self"},
//	  "auto":   {"clarity":"foggy","load":62,"health":"ok","issue":"контекст 62%",
//	             "at":"<RFC3339>","source":"auto","basis":{...}}
//	}
//
// schemaVersion stays 1: the object is additive and optional, old states load
// with no self data, and M19/M20 readers ignore the unknown field.

// Self clarity levels, ordered from clearest to most overloaded.
const (
	SelfClarityClear      = "clear"
	SelfClarityFoggy      = "foggy"
	SelfClarityStrained   = "strained"
	SelfClarityOverloaded = "overloaded"
)

// Self health levels.
const (
	SelfHealthOK       = "ok"
	SelfHealthDegraded = "degraded"
	SelfHealthError    = "error"
)

// Self mood values (valence/energy; optional and self-report only).
const (
	SelfMoodCalm    = "calm"
	SelfMoodFocused = "focused"
	SelfMoodTired   = "tired"
	SelfMoodTense   = "tense"
	SelfMoodHopeful = "hopeful"
	SelfMoodSad     = "sad"
	SelfMoodHappy   = "happy"
)

// Self sources.
const (
	SelfSourceNone  = "none"
	SelfSourceSelf  = "self"
	SelfSourceAuto  = "auto"
	SelfSourceMixed = "mixed"
)

// Self bounds and staleness.
const (
	// MaxSelfIssueBytes bounds the short free-text issue ("lost a fact").
	MaxSelfIssueBytes = 256
	// MaxSelfNoteBytes bounds the one-line human explanation.
	MaxSelfNoteBytes = 512
	// MaxSelfSourceBytes bounds a metrics source label.
	MaxSelfSourceBytes = 64
	// SelfStaleAfter is how old a self-report or auto suggestion may be before
	// the board marks it "(устарел)". An undated report counts as stale.
	SelfStaleAfter = 2 * time.Hour
)

// SelfState is the optional "self" block of board-state.json: the explicit
// self-report (what Lin says) and the auto suggestion (what local metrics imply).
type SelfState struct {
	Report *SelfReport `json:"report,omitempty"`
	Auto   *SelfAuto   `json:"auto,omitempty"`
}

// SelfReport is Lin's explicit self-report. Every field is optional; an omitted
// field falls back to the auto suggestion (mood and note are report-only).
type SelfReport struct {
	Clarity string `json:"clarity,omitempty"` // clear, foggy, strained, overloaded
	Load    *int   `json:"load,omitempty"`    // 0..100 percent, optional
	Health  string `json:"health,omitempty"`  // ok, degraded, error
	Mood    string `json:"mood,omitempty"`    // calm, focused, tired, tense, hopeful, sad, happy
	Issue   string `json:"issue,omitempty"`   // short free text or empty
	Note    string `json:"note,omitempty"`    // one-line human explanation
	At      string `json:"at,omitempty"`      // RFC3339 UTC instant of the report
	Source  string `json:"source,omitempty"`  // always "self"
}

// SelfAuto is the suggested state derived from local metrics. It never carries
// mood or note: those are self-report only.
type SelfAuto struct {
	Clarity string       `json:"clarity,omitempty"`
	Load    *int         `json:"load,omitempty"`
	Health  string       `json:"health,omitempty"`
	Issue   string       `json:"issue,omitempty"`
	At      string       `json:"at,omitempty"`
	Source  string       `json:"source,omitempty"` // always "auto"
	Basis   *SelfMetrics `json:"basis,omitempty"`  // the metrics the suggestion was derived from
}

// SelfMetrics are the local, observable inputs an auto suggestion is derived
// from. Every pointer is optional: nil means "unknown", never zero. The same
// shape is stored as SelfAuto.Basis and accepted as the `--metrics <file>` input
// JSON. Health may be set explicitly by the input; Reachable is never probed by
// the board (it only relays a value the input supplies).
type SelfMetrics struct {
	ContextPercent   *int   `json:"contextPercent,omitempty"` // 0..100
	Compactions      *int   `json:"compactions,omitempty"`    // observed successful compactions
	CompactionActive *bool  `json:"compactionActive,omitempty"`
	Errors           *int   `json:"errors,omitempty"` // observed error signals
	Queue            *int   `json:"queue,omitempty"`  // waiting items
	ActiveTasks      *int   `json:"activeTasks,omitempty"`
	Reachable        *bool  `json:"reachable,omitempty"` // never probed; input only
	Health           string `json:"health,omitempty"`    // explicit ok|degraded|error override
	LastError        string `json:"lastError,omitempty"` // short last-error text
	Source           string `json:"source,omitempty"`    // where the metrics came from
	At               string `json:"at,omitempty"`        // RFC3339 observation time
}

// SelfEffective is the resolved indicator: per field, the self-report value when
// set, else the auto value, else unknown. Source is none, self, auto, or mixed;
// ReportAt/AutoAt are set only for the sources that contributed a displayed field.
type SelfEffective struct {
	Clarity  string `json:"clarity,omitempty"`
	Load     *int   `json:"load,omitempty"`
	Health   string `json:"health,omitempty"`
	Mood     string `json:"mood,omitempty"`
	Issue    string `json:"issue,omitempty"`
	Note     string `json:"note,omitempty"`
	Source   string `json:"source"` // none, self, auto, mixed
	ReportAt string `json:"reportAt,omitempty"`
	AutoAt   string `json:"autoAt,omitempty"`
}

// SelfMetricsInput selects the optional sources for an auto suggestion.
type SelfMetricsInput struct {
	State       *State
	StateExists bool
	Live        *LiveSnapshot
	Input       *SelfMetrics
}

// SelfShow is the complete read model behind `lin board self show [--json]`
// and `lin board status`.
type SelfShow struct {
	StatePath     string        `json:"statePath"`
	StateExists   bool          `json:"stateExists"`
	SchemaVersion int           `json:"schemaVersion"`
	Effective     SelfEffective `json:"effective"`
	Line          string        `json:"line"`
	Issue         string        `json:"issue,omitempty"`
	Source        string        `json:"source"`
	SourceLabel   string        `json:"sourceLabel,omitempty"`
	AgeSeconds    int64         `json:"ageSeconds"`
	Stale         bool          `json:"stale"`
	Report        *SelfReport   `json:"report,omitempty"`
	Auto          *SelfAuto     `json:"auto,omitempty"`
	Note          string        `json:"note,omitempty"`
}

// normalizeSelfEnum canonicalizes a self enum value.
func normalizeSelfEnum(value string) string {
	return strings.ToLower(strings.TrimSpace(value))
}

// normalizeSelfLineText single-lines a short free-text field: CR/LF become
// spaces and the result is trimmed.
func normalizeSelfLineText(value string) string {
	value = strings.ReplaceAll(value, "\r\n", " ")
	value = strings.ReplaceAll(value, "\r", " ")
	value = strings.ReplaceAll(value, "\n", " ")
	return strings.TrimSpace(value)
}

// normalizeSelfReport canonicalizes enum case, free text, timestamp and the
// default source. It does not validate.
func normalizeSelfReport(report SelfReport) SelfReport {
	report.Clarity = normalizeSelfEnum(report.Clarity)
	report.Health = normalizeSelfEnum(report.Health)
	report.Mood = normalizeSelfEnum(report.Mood)
	report.Issue = normalizeSelfLineText(report.Issue)
	report.Note = normalizeSelfLineText(report.Note)
	report.At = canonicalTimestamp(report.At)
	report.Source = normalizeSelfEnum(report.Source)
	if report.Source == "" {
		report.Source = SelfSourceSelf
	}
	return report
}

// normalizeSelfMetrics canonicalizes a metrics block. It does not validate.
func normalizeSelfMetrics(metrics SelfMetrics) SelfMetrics {
	metrics.Health = normalizeSelfEnum(metrics.Health)
	metrics.LastError = normalizeSelfLineText(metrics.LastError)
	metrics.Source = normalizeSelfLineText(metrics.Source)
	metrics.At = canonicalTimestamp(metrics.At)
	return metrics
}

// normalizeSelfAuto canonicalizes enum case, text, timestamp, source and basis.
// It does not validate.
func normalizeSelfAuto(auto SelfAuto) SelfAuto {
	auto.Clarity = normalizeSelfEnum(auto.Clarity)
	auto.Health = normalizeSelfEnum(auto.Health)
	auto.Issue = normalizeSelfLineText(auto.Issue)
	auto.At = canonicalTimestamp(auto.At)
	auto.Source = normalizeSelfEnum(auto.Source)
	if auto.Source == "" {
		auto.Source = SelfSourceAuto
	}
	if auto.Basis != nil {
		basis := normalizeSelfMetrics(*auto.Basis)
		auto.Basis = &basis
	}
	return auto
}

// selfReportEmpty reports whether a report states no field at all (its at/source
// alone do not count).
func selfReportEmpty(report SelfReport) bool {
	return report.Clarity == "" && report.Load == nil && report.Health == "" &&
		report.Mood == "" && report.Issue == "" && report.Note == ""
}

// selfAutoEmpty reports whether an auto suggestion has no suggested value.
func selfAutoEmpty(auto SelfAuto) bool {
	return auto.Clarity == "" && auto.Load == nil && auto.Health == "" && auto.Issue == ""
}

// SelfAutoEmpty reports whether a derived auto suggestion has no suggested value
// (all unknown); such a snapshot is not stored.
func SelfAutoEmpty(auto SelfAuto) bool { return selfAutoEmpty(auto) }

// normalize drops an empty report/auto snapshot and canonicalizes the rest.
func (s *SelfState) normalize() {
	if s.Report != nil {
		report := normalizeSelfReport(*s.Report)
		if selfReportEmpty(report) {
			s.Report = nil
		} else {
			s.Report = &report
		}
	}
	if s.Auto != nil {
		auto := normalizeSelfAuto(*s.Auto)
		if selfAutoEmpty(auto) {
			s.Auto = nil
		} else {
			s.Auto = &auto
		}
	}
}

// normalizeSelf normalizes the optional self block and drops it when it becomes
// empty (so a hand-edited "self": {} is treated as absent).
func (s *State) normalizeSelf() {
	if s.Self == nil {
		return
	}
	s.Self.normalize()
	if s.Self.Report == nil && s.Self.Auto == nil {
		s.Self = nil
	}
}

// validateSelf checks the structural invariants of the self block.
func (s *State) validateSelf() error {
	if s.Self == nil {
		return nil
	}
	if s.Self.Report != nil {
		if err := validateSelfReport("self.report.", *s.Self.Report); err != nil {
			return err
		}
	}
	if s.Self.Auto != nil {
		if err := validateSelfAuto("self.auto.", *s.Self.Auto); err != nil {
			return err
		}
	}
	return nil
}

// validSelfClarity/Health/Mood report enum membership (the empty value is
// allowed for optional fields and checked by the caller).
func validSelfClarity(value string) bool {
	switch value {
	case SelfClarityClear, SelfClarityFoggy, SelfClarityStrained, SelfClarityOverloaded:
		return true
	default:
		return false
	}
}

func validSelfHealth(value string) bool {
	switch value {
	case SelfHealthOK, SelfHealthDegraded, SelfHealthError:
		return true
	default:
		return false
	}
}

func validSelfMood(value string) bool {
	switch value {
	case SelfMoodCalm, SelfMoodFocused, SelfMoodTired, SelfMoodTense, SelfMoodHopeful, SelfMoodSad, SelfMoodHappy:
		return true
	default:
		return false
	}
}

// validateSelfReport validates one report with the given field prefix.
func validateSelfReport(prefix string, report SelfReport) error {
	if report.Clarity != "" && !validSelfClarity(report.Clarity) {
		return fmt.Errorf("%sclarity %q is not clear, foggy, strained, or overloaded", prefix, report.Clarity)
	}
	if report.Load != nil && (*report.Load < 0 || *report.Load > 100) {
		return fmt.Errorf("%sload %d is not between 0 and 100", prefix, *report.Load)
	}
	if report.Health != "" && !validSelfHealth(report.Health) {
		return fmt.Errorf("%shealth %q is not ok, degraded, or error", prefix, report.Health)
	}
	if report.Mood != "" && !validSelfMood(report.Mood) {
		return fmt.Errorf("%smood %q is not calm, focused, tired, tense, hopeful, sad, or happy", prefix, report.Mood)
	}
	if len(report.Issue) > MaxSelfIssueBytes {
		return fmt.Errorf("%sissue is %d bytes; the limit is %d", prefix, len(report.Issue), MaxSelfIssueBytes)
	}
	if len(report.Note) > MaxSelfNoteBytes {
		return fmt.Errorf("%snote is %d bytes; the limit is %d", prefix, len(report.Note), MaxSelfNoteBytes)
	}
	if report.At != "" && !validTimestamp(report.At) {
		return fmt.Errorf("%sat %q is not an RFC3339 timestamp", prefix, report.At)
	}
	if report.Source != "" && report.Source != SelfSourceSelf {
		return fmt.Errorf("%ssource %q is not self", prefix, report.Source)
	}
	return nil
}

// validateSelfMetrics validates a metrics/basis block with the given prefix.
func validateSelfMetrics(prefix string, metrics SelfMetrics) error {
	if metrics.ContextPercent != nil && (*metrics.ContextPercent < 0 || *metrics.ContextPercent > 100) {
		return fmt.Errorf("%scontextPercent %d is not between 0 and 100", prefix, *metrics.ContextPercent)
	}
	if metrics.Compactions != nil && *metrics.Compactions < 0 {
		return fmt.Errorf("%scompactions %d is negative", prefix, *metrics.Compactions)
	}
	if metrics.Errors != nil && *metrics.Errors < 0 {
		return fmt.Errorf("%serrors %d is negative", prefix, *metrics.Errors)
	}
	if metrics.Queue != nil && *metrics.Queue < 0 {
		return fmt.Errorf("%squeue %d is negative", prefix, *metrics.Queue)
	}
	if metrics.ActiveTasks != nil && *metrics.ActiveTasks < 0 {
		return fmt.Errorf("%sactiveTasks %d is negative", prefix, *metrics.ActiveTasks)
	}
	if metrics.Health != "" && !validSelfHealth(metrics.Health) {
		return fmt.Errorf("%shealth %q is not ok, degraded, or error", prefix, metrics.Health)
	}
	if len(metrics.LastError) > MaxSelfIssueBytes {
		return fmt.Errorf("%slastError is %d bytes; the limit is %d", prefix, len(metrics.LastError), MaxSelfIssueBytes)
	}
	if len(metrics.Source) > MaxSelfSourceBytes {
		return fmt.Errorf("%ssource is %d bytes; the limit is %d", prefix, len(metrics.Source), MaxSelfSourceBytes)
	}
	if metrics.At != "" && !validTimestamp(metrics.At) {
		return fmt.Errorf("%sat %q is not an RFC3339 timestamp", prefix, metrics.At)
	}
	return nil
}

// validateSelfAuto validates one auto suggestion with the given field prefix.
func validateSelfAuto(prefix string, auto SelfAuto) error {
	if auto.Clarity != "" && !validSelfClarity(auto.Clarity) {
		return fmt.Errorf("%sclarity %q is not clear, foggy, strained, or overloaded", prefix, auto.Clarity)
	}
	if auto.Load != nil && (*auto.Load < 0 || *auto.Load > 100) {
		return fmt.Errorf("%sload %d is not between 0 and 100", prefix, *auto.Load)
	}
	if auto.Health != "" && !validSelfHealth(auto.Health) {
		return fmt.Errorf("%shealth %q is not ok, degraded, or error", prefix, auto.Health)
	}
	if len(auto.Issue) > MaxSelfIssueBytes {
		return fmt.Errorf("%sissue is %d bytes; the limit is %d", prefix, len(auto.Issue), MaxSelfIssueBytes)
	}
	if auto.At != "" && !validTimestamp(auto.At) {
		return fmt.Errorf("%sat %q is not an RFC3339 timestamp", prefix, auto.At)
	}
	if auto.Source != "" && auto.Source != SelfSourceAuto {
		return fmt.Errorf("%ssource %q is not auto", prefix, auto.Source)
	}
	if auto.Basis != nil {
		if err := validateSelfMetrics(prefix+"basis.", *auto.Basis); err != nil {
			return err
		}
	}
	return nil
}

// SetSelfReport replaces the explicit self-report ("Состояние Лина") with the
// supplied fields. Every run is a full replace: an omitted field is cleared
// (and falls back to the auto suggestion when one is stored). The report is
// stamped at now with source "self"; the auto suggestion is left untouched.
func (s *State) SetSelfReport(report SelfReport, now time.Time) error {
	report = normalizeSelfReport(report)
	report.Source = SelfSourceSelf
	report.At = now.UTC().Format(time.RFC3339)
	if selfReportEmpty(report) {
		return journal.Usagef("self report is empty; give at least one of --clarity, --load, --health, --mood, --issue, or --note")
	}
	if err := validateSelfReport("self report ", report); err != nil {
		return journal.Usagef("%v", err)
	}
	if s.Self == nil {
		s.Self = &SelfState{}
	}
	s.Self.Report = &report
	s.touch(now)
	return nil
}

// SetSelfAuto replaces the auto suggestion with derived values (source "auto").
// An empty suggestion is rejected; callers clear the auto suggestion instead.
func (s *State) SetSelfAuto(auto SelfAuto, now time.Time) error {
	auto = normalizeSelfAuto(auto)
	auto.Source = SelfSourceAuto
	if strings.TrimSpace(auto.At) == "" {
		auto.At = now.UTC().Format(time.RFC3339)
	}
	if selfAutoEmpty(auto) {
		return journal.Usagef("auto self suggestion is empty; no local metrics are available")
	}
	if err := validateSelfAuto("self auto ", auto); err != nil {
		return journal.Usagef("%v", err)
	}
	if s.Self == nil {
		s.Self = &SelfState{}
	}
	s.Self.Auto = &auto
	s.touch(now)
	return nil
}

// ClearSelfReport drops the explicit self-report (the auto suggestion, if any,
// stays as the fallback) and reports whether anything changed.
func (s *State) ClearSelfReport(now time.Time) bool {
	if s.Self == nil || s.Self.Report == nil {
		return false
	}
	s.Self.Report = nil
	if s.Self.Auto == nil {
		s.Self = nil
	}
	s.touch(now)
	return true
}

// ClearSelfAuto drops the auto suggestion (the self-report, if any, stays) and
// reports whether anything changed.
func (s *State) ClearSelfAuto(now time.Time) bool {
	if s.Self == nil || s.Self.Auto == nil {
		return false
	}
	s.Self.Auto = nil
	if s.Self.Report == nil {
		s.Self = nil
	}
	s.touch(now)
	return true
}

// ClearSelf drops both the self-report and the auto suggestion and reports
// whether anything changed.
func (s *State) ClearSelf(now time.Time) bool {
	if s.Self == nil {
		return false
	}
	s.Self = nil
	s.touch(now)
	return true
}

// ResolveSelf computes the effective self state for display: per field the
// explicit self-report wins; the auto suggestion fills only the fields the
// report does not set; mood and note come from the report only. The result's
// Source is "none" when nothing is set.
func ResolveSelf(state *State) SelfEffective {
	effective := SelfEffective{Source: SelfSourceNone}
	if state == nil || state.Self == nil {
		return effective
	}
	report := state.Self.Report
	auto := state.Self.Auto
	usedReport, usedAuto := false, false

	if report != nil && report.Clarity != "" {
		effective.Clarity = report.Clarity
		usedReport = true
	} else if auto != nil && auto.Clarity != "" {
		effective.Clarity = auto.Clarity
		usedAuto = true
	}
	if report != nil && report.Load != nil {
		value := *report.Load
		effective.Load = &value
		usedReport = true
	} else if auto != nil && auto.Load != nil {
		value := *auto.Load
		effective.Load = &value
		usedAuto = true
	}
	if report != nil && report.Health != "" {
		effective.Health = report.Health
		usedReport = true
	} else if auto != nil && auto.Health != "" {
		effective.Health = auto.Health
		usedAuto = true
	}
	if report != nil && report.Mood != "" {
		effective.Mood = report.Mood
		usedReport = true
	}
	if report != nil && report.Issue != "" {
		effective.Issue = report.Issue
		usedReport = true
	} else if auto != nil && auto.Issue != "" {
		effective.Issue = auto.Issue
		usedAuto = true
	}
	if report != nil && report.Note != "" {
		effective.Note = report.Note
		usedReport = true
	}

	switch {
	case usedReport && usedAuto:
		effective.Source = SelfSourceMixed
	case usedReport:
		effective.Source = SelfSourceSelf
	case usedAuto:
		effective.Source = SelfSourceAuto
	}
	if usedReport && report != nil {
		effective.ReportAt = report.At
	}
	if usedAuto && auto != nil {
		effective.AutoAt = auto.At
	}
	return effective
}

// MergeSelfMetrics builds the metrics an auto suggestion is derived from. The
// sources, lowest precedence first, are:
//
//  1. the board state (when the state file exists): an explicit
//     context.percent, queue = unread notes, activeTasks = 1 when "Сейчас:" is
//     set (the board has no separate task queue, so these are the available
//     queue-like facts);
//  2. the M20 journal view (when --live is used and a journal is found):
//     context percent when the state does not override it, the compaction
//     count/active flag, and the error signals (a last turn that ended with
//     "error" and a compaction error; the last error text is carried along);
//  3. an explicit metrics input JSON, which overrides any field it sets.
//
// A nil pointer stays unknown. The result's Source lists the contributors
// (e.g. "state+live", "state+metrics+prepare").
func MergeSelfMetrics(input SelfMetricsInput) SelfMetrics {
	metrics := SelfMetrics{}
	contributors := make([]string, 0, 4)
	state := input.State
	if state != nil && input.StateExists {
		if state.Context.Percent != nil {
			value := *state.Context.Percent
			metrics.ContextPercent = &value
		}
		queue := UnreadCount(state.Notes)
		metrics.Queue = &queue
		active := 0
		if strings.TrimSpace(state.Task) != "" {
			active = 1
		}
		metrics.ActiveTasks = &active
		contributors = append(contributors, "state")
	}
	if input.Live != nil && input.Live.Found {
		live := input.Live
		if metrics.ContextPercent == nil && live.Context.Percent != nil {
			value := *live.Context.Percent
			metrics.ContextPercent = &value
		}
		compactions := live.Compaction.Count
		metrics.Compactions = &compactions
		compactionActive := live.Compaction.Active
		metrics.CompactionActive = &compactionActive
		errors := 0
		lastError := ""
		if strings.EqualFold(strings.TrimSpace(live.Compaction.Phase), SelfHealthError) || strings.TrimSpace(live.Compaction.Error) != "" {
			errors++
			lastError = "ошибка компакции"
			if detail := strings.TrimSpace(tui.SanitizeTerminalLine(live.Compaction.Error)); detail != "" {
				lastError += ": " + clipSelfText(detail, MaxSelfIssueBytes-len("ошибка компакции: "))
			}
		}
		if strings.EqualFold(strings.TrimSpace(live.Status), SelfHealthError) || strings.EqualFold(strings.TrimSpace(live.LastTurnReason), SelfHealthError) {
			errors++
			if lastError == "" {
				lastError = "ход завершился с ошибкой"
			}
		}
		metrics.Errors = &errors
		if lastError != "" {
			metrics.LastError = lastError
		}
		contributors = append(contributors, "live")
	}
	if input.Input != nil {
		in := normalizeSelfMetrics(*input.Input)
		if in.ContextPercent != nil {
			value := *in.ContextPercent
			metrics.ContextPercent = &value
		}
		if in.Compactions != nil {
			value := *in.Compactions
			metrics.Compactions = &value
		}
		if in.CompactionActive != nil {
			value := *in.CompactionActive
			metrics.CompactionActive = &value
		}
		if in.Errors != nil {
			value := *in.Errors
			metrics.Errors = &value
		}
		if in.Queue != nil {
			value := *in.Queue
			metrics.Queue = &value
		}
		if in.ActiveTasks != nil {
			value := *in.ActiveTasks
			metrics.ActiveTasks = &value
		}
		if in.Reachable != nil {
			value := *in.Reachable
			metrics.Reachable = &value
		}
		if in.Health != "" {
			metrics.Health = in.Health
		}
		if in.LastError != "" {
			metrics.LastError = in.LastError
		}
		if in.At != "" {
			metrics.At = in.At
		}
		token := "metrics"
		if in.Source != "" {
			token = in.Source
		}
		contributors = appendUniqueStrings(contributors, token)
	}
	metrics.Source = strings.Join(contributors, "+")
	return metrics
}

// DeriveSelfAuto turns merged metrics into a suggested self state. Every rule is
// deterministic and documented in docs/M22-STATE-INDICATOR.md; a rule only fires
// when its input is known, so missing data stays unknown:
//
//   - clarity: overloaded if context >= 85 or errors >= 3 or (compaction active
//     and context >= 70); strained if context >= 70 or errors >= 1 or compaction
//     active; foggy if context >= 50 or compactions >= 1; clear otherwise. It is
//     unknown when none of context/compactions/errors/compaction-active is known.
//   - load: max of the known candidates — context percent, and a coarse
//     queue/task level of 10 per queued item + 20 per active task (capped 100),
//     used only when it is above zero or the context percent is known.
//   - health: an explicit metrics health wins; else reachable=false -> error,
//     reachable=true -> ok unless errors >= 1 -> degraded; else errors >= 3 ->
//     error, errors >= 1 -> degraded, errors == 0 -> ok; else unknown. The board
//     never probes the backend; "ok" means no recorded error signals.
//   - issue: lastError text, else "ошибки: N", else "компакция идёт", else
//     "контекст N%" at >= 70, else "очередь: N" at >= 5, else empty.
//
// The observation time is the metrics' at when the input supplied one, else now.
func DeriveSelfAuto(metrics SelfMetrics, now time.Time) SelfAuto {
	metrics = normalizeSelfMetrics(metrics)
	if now.IsZero() {
		now = time.Now()
	}
	if metrics.At == "" {
		metrics.At = now.UTC().Format(time.RFC3339)
	}
	return SelfAuto{
		Clarity: deriveSelfClarity(metrics),
		Load:    deriveSelfLoad(metrics),
		Health:  deriveSelfHealth(metrics),
		Issue:   deriveSelfIssue(metrics),
		At:      metrics.At,
		Source:  SelfSourceAuto,
		Basis:   &metrics,
	}
}

// deriveSelfClarity maps context pressure, compactions and error signals onto
// the clarity scale; unknown when no clarity signal is known.
func deriveSelfClarity(metrics SelfMetrics) string {
	known := false
	overloaded, strained, foggy := false, false, false
	if metrics.ContextPercent != nil {
		known = true
		percent := *metrics.ContextPercent
		if percent >= 85 {
			overloaded = true
		}
		if percent >= 70 {
			strained = true
		}
		if percent >= 50 {
			foggy = true
		}
	}
	if metrics.CompactionActive != nil {
		known = true
		if *metrics.CompactionActive {
			strained = true
			if metrics.ContextPercent != nil && *metrics.ContextPercent >= 70 {
				overloaded = true
			}
		}
	}
	if metrics.Errors != nil {
		known = true
		if *metrics.Errors >= 3 {
			overloaded = true
		}
		if *metrics.Errors >= 1 {
			strained = true
		}
	}
	if metrics.Compactions != nil {
		known = true
		if *metrics.Compactions >= 1 {
			foggy = true
		}
	}
	if !known {
		return ""
	}
	switch {
	case overloaded:
		return SelfClarityOverloaded
	case strained:
		return SelfClarityStrained
	case foggy:
		return SelfClarityFoggy
	default:
		return SelfClarityClear
	}
}

// deriveSelfLoad estimates a 0..100 load from context used, queue and active
// tasks. Queue/active tasks use a coarse documented level (10 per queued item,
// 20 per active task); a zero level is ignored unless a context percent is known
// so an unknown context is not reported as "0% loaded".
func deriveSelfLoad(metrics SelfMetrics) *int {
	candidates := make([]int, 0, 2)
	if metrics.ContextPercent != nil {
		candidates = append(candidates, *metrics.ContextPercent)
	}
	if metrics.Queue != nil || metrics.ActiveTasks != nil {
		queue := 0
		if metrics.Queue != nil {
			queue = *metrics.Queue
		}
		active := 0
		if metrics.ActiveTasks != nil {
			active = *metrics.ActiveTasks
		}
		load := 10*queue + 20*active
		if load > 100 {
			load = 100
		}
		if load > 0 || metrics.ContextPercent != nil {
			candidates = append(candidates, load)
		}
	}
	if len(candidates) == 0 {
		return nil
	}
	best := candidates[0]
	for _, candidate := range candidates[1:] {
		if candidate > best {
			best = candidate
		}
	}
	return &best
}

// deriveSelfHealth maps explicit health, reachability and recorded error
// signals onto ok/degraded/error; unknown when none is known.
func deriveSelfHealth(metrics SelfMetrics) string {
	if metrics.Health != "" {
		return metrics.Health
	}
	if metrics.Reachable != nil {
		if !*metrics.Reachable {
			return SelfHealthError
		}
		if metrics.Errors != nil && *metrics.Errors >= 1 {
			return SelfHealthDegraded
		}
		return SelfHealthOK
	}
	if metrics.Errors != nil {
		switch {
		case *metrics.Errors >= 3:
			return SelfHealthError
		case *metrics.Errors >= 1:
			return SelfHealthDegraded
		default:
			return SelfHealthOK
		}
	}
	return ""
}

// deriveSelfIssue picks the most salient short auto issue, or "" when nothing
// warrants one. An explicit lastError wins and is shown verbatim (clipped).
func deriveSelfIssue(metrics SelfMetrics) string {
	if lastError := strings.TrimSpace(metrics.LastError); lastError != "" {
		return clipSelfText(lastError, MaxSelfIssueBytes)
	}
	if metrics.Errors != nil && *metrics.Errors >= 1 {
		return fmt.Sprintf("ошибки: %d", *metrics.Errors)
	}
	if metrics.CompactionActive != nil && *metrics.CompactionActive {
		return "компакция идёт"
	}
	if metrics.ContextPercent != nil && *metrics.ContextPercent >= 70 {
		return fmt.Sprintf("контекст %d%%", *metrics.ContextPercent)
	}
	if metrics.Queue != nil && *metrics.Queue >= 5 {
		return fmt.Sprintf("очередь: %d", *metrics.Queue)
	}
	return ""
}

// ParseSelfMetrics parses and validates the `--metrics <file>` JSON input. Every
// field is optional; unknown JSON fields are ignored (forward-tolerant), while
// malformed JSON, wrong types, unknown enum values and out-of-range numbers are
// data errors (CLI exit 3).
func ParseSelfMetrics(data []byte) (SelfMetrics, error) {
	// Tolerate a UTF-8 byte-order mark: Windows PowerShell 5's `Set-Content
	// -Encoding UTF8` writes one, and a local input file should not fail on it.
	data = bytes.TrimPrefix(data, []byte{0xef, 0xbb, 0xbf})
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return SelfMetrics{}, journal.Dataf("metrics input is empty")
	}
	if bytes.Equal(trimmed, []byte("null")) {
		return SelfMetrics{}, journal.Dataf("metrics input is null; expected a JSON object")
	}
	var metrics SelfMetrics
	decoder := json.NewDecoder(bytes.NewReader(data))
	if err := decoder.Decode(&metrics); err != nil {
		return SelfMetrics{}, journal.Dataf("metrics input is not a valid metrics JSON object: %v", err)
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		if err == nil {
			return SelfMetrics{}, journal.Dataf("metrics input has trailing JSON after the object")
		}
		return SelfMetrics{}, journal.Dataf("metrics input has trailing data: %v", err)
	}
	metrics = normalizeSelfMetrics(metrics)
	if err := validateSelfMetrics("metrics.", metrics); err != nil {
		return SelfMetrics{}, journal.Dataf("metrics input: %v", err)
	}
	return metrics, nil
}

// LoadSelfMetrics reads and parses a metrics input file. A read failure is a
// runtime error; invalid content is a data error. Callers fence the path before
// calling this (the CLI refuses any live-home/live-journal path first).
func LoadSelfMetrics(path string) (SelfMetrics, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return SelfMetrics{}, fmt.Errorf("read metrics file %s: %w", path, err)
	}
	return ParseSelfMetrics(data)
}

// selfClarityDots maps the clarity scale onto four indicator dots (clear=4,
// foggy=3, strained=2, overloaded=1); an unknown clarity is a dash.
func selfClarityDots(clarity string) string {
	switch clarity {
	case SelfClarityClear:
		return "●●●●"
	case SelfClarityFoggy:
		return "●●●○"
	case SelfClarityStrained:
		return "●●○○"
	case SelfClarityOverloaded:
		return "●○○○"
	default:
		return "—"
	}
}

// selfLoadText renders a load percent, or a dash when unknown.
func selfLoadText(load *int) string {
	if load == nil {
		return "—"
	}
	return fmt.Sprintf("%d%%", *load)
}

// selfHealthText renders the health value, or a dash when unknown.
func selfHealthText(health string) string {
	if health == "" {
		return "—"
	}
	return health
}

// selfAgeText renders "<base> <age>" and whether the timestamp is stale; an
// undated/unparseable timestamp renders "(время неизвестно)" and counts stale.
func selfAgeText(base, at string, now time.Time) (string, int64, bool, bool) {
	instant, ok := parseInstant(at)
	if !ok {
		return base + " (время неизвестно)", 0, false, true
	}
	age := now.Sub(instant)
	if age < 0 {
		age = 0
	}
	seconds := int64(age / time.Second)
	stale := age > SelfStaleAfter
	text := base + " " + FormatAge(age)
	if stale {
		text += " (устарел)"
	}
	return text, seconds, true, stale
}

// selfSourceInfo returns the precedence/staleness suffix for the sources that
// contributed displayed fields ("самоотчёт 2 ч назад (устарел) + авто 5 мин
// назад"), the conservative (oldest) age in seconds, whether any age is known,
// and whether any contributing source is stale or undated.
func selfSourceInfo(effective SelfEffective, now time.Time) (string, int64, bool, bool) {
	if now.IsZero() {
		now = time.Now()
	}
	parts := make([]string, 0, 2)
	var ageSeconds int64
	ageKnown := false
	stale := false
	add := func(base, at string) {
		text, seconds, known, sourceStale := selfAgeText(base, at, now)
		parts = append(parts, text)
		if known {
			ageKnown = true
			if seconds > ageSeconds {
				ageSeconds = seconds
			}
		}
		if sourceStale {
			stale = true
		}
	}
	switch effective.Source {
	case SelfSourceSelf:
		add("самоотчёт", effective.ReportAt)
	case SelfSourceAuto:
		add("авто", effective.AutoAt)
	case SelfSourceMixed:
		add("самоотчёт", effective.ReportAt)
		add("авто", effective.AutoAt)
	}
	return strings.Join(parts, " + "), ageSeconds, ageKnown, stale
}

// FormatSelfSource renders the precedence/staleness suffix for an effective
// self state: "самоотчёт 2 ч назад (устарел)", "авто только что", or the mixed
// "самоотчёт ... + авто ..."; "" when nothing is set.
func FormatSelfSource(effective SelfEffective, now time.Time) string {
	label, _, _, _ := selfSourceInfo(effective, now)
	return label
}

// SelfIsStale reports whether any contributing self-report/auto snapshot is
// older than SelfStaleAfter (or undated).
func SelfIsStale(effective SelfEffective, now time.Time) bool {
	_, _, _, stale := selfSourceInfo(effective, now)
	return stale
}

// FormatSelfSourceName renders the source enum for humans: "самоотчёт",
// "авто", "самоотчёт + авто", or "none".
func FormatSelfSourceName(source string) string {
	switch source {
	case SelfSourceSelf:
		return "самоотчёт"
	case SelfSourceAuto:
		return "авто"
	case SelfSourceMixed:
		return "самоотчёт + авто"
	default:
		return "none"
	}
}

// selfLineParts builds the indicator line pieces in fixed order: clarity,
// load, health, optional mood, source/age suffix, optional note. The "! issue"
// marker is a separate highlighted line (FormatSelfIssue).
func selfLineParts(effective SelfEffective, now time.Time) []string {
	parts := []string{
		"ясность " + selfClarityDots(effective.Clarity),
		"нагрузка " + selfLoadText(effective.Load),
		"самочувствие " + selfHealthText(effective.Health),
	}
	if mood := strings.TrimSpace(tui.SanitizeTerminalLine(effective.Mood)); mood != "" {
		parts = append(parts, "настроение "+mood)
	}
	if label := FormatSelfSource(effective, now); label != "" {
		parts = append(parts, label)
	}
	if note := strings.TrimSpace(tui.SanitizeTerminalLine(effective.Note)); note != "" {
		parts = append(parts, note)
	}
	return parts
}

// FormatSelfLine renders the effective indicator line (without the issue):
//
//	Лин: ясность ●●●○ · нагрузка 62% · самочувствие ok · настроение focused · самоотчёт 1 мин назад
//	Лин: состояние не сообщалось
//
// Unknown fields are a dash; nothing is invented. The result is
// terminal-sanitized.
func FormatSelfLine(effective SelfEffective, now time.Time) string {
	if effective.Source == "" || effective.Source == SelfSourceNone {
		return "Лин: состояние не сообщалось"
	}
	return tui.SanitizeTerminalLine("Лин: " + strings.Join(selfLineParts(effective, now), " · "))
}

// FormatSelfIssue renders the issue as the highlighted "! <issue>" line body,
// or "" when no issue is set. The result is terminal-sanitized.
func FormatSelfIssue(effective SelfEffective) string {
	issue := strings.TrimSpace(tui.SanitizeTerminalLine(effective.Issue))
	if issue == "" {
		return ""
	}
	return "! " + issue
}

// FormatSelfReport renders a report summary for `self show`/`self set` human
// output: "clarity=strained load=62% health=degraded ..." (empty when the report
// states nothing). Free text is Go-quoted, so control bytes cannot reach the
// terminal raw.
func FormatSelfReport(report SelfReport) string {
	parts := make([]string, 0, 8)
	if report.Clarity != "" {
		parts = append(parts, "clarity="+report.Clarity)
	}
	if report.Load != nil {
		parts = append(parts, fmt.Sprintf("load=%d%%", *report.Load))
	}
	if report.Health != "" {
		parts = append(parts, "health="+report.Health)
	}
	if report.Mood != "" {
		parts = append(parts, "mood="+report.Mood)
	}
	if report.Issue != "" {
		parts = append(parts, "issue="+strconv.Quote(report.Issue))
	}
	if report.Note != "" {
		parts = append(parts, "note="+strconv.Quote(report.Note))
	}
	if report.At != "" {
		parts = append(parts, "at="+report.At)
	}
	return strings.Join(parts, " ")
}

// FormatSelfAuto renders an auto suggestion summary for human output.
func FormatSelfAuto(auto SelfAuto) string {
	parts := make([]string, 0, 6)
	if auto.Clarity != "" {
		parts = append(parts, "clarity="+auto.Clarity)
	}
	if auto.Load != nil {
		parts = append(parts, fmt.Sprintf("load=%d%%", *auto.Load))
	}
	if auto.Health != "" {
		parts = append(parts, "health="+auto.Health)
	}
	if auto.Issue != "" {
		parts = append(parts, "issue="+strconv.Quote(auto.Issue))
	}
	if auto.At != "" {
		parts = append(parts, "at="+auto.At)
	}
	return strings.Join(parts, " ")
}

// FormatSelfBasis renders the metrics used for an auto suggestion: only known
// values are printed ("contextPercent=62 compactions=1 errors=0 queue=1 ...").
func FormatSelfBasis(metrics SelfMetrics) string {
	parts := make([]string, 0, 11)
	if metrics.ContextPercent != nil {
		parts = append(parts, fmt.Sprintf("contextPercent=%d", *metrics.ContextPercent))
	}
	if metrics.Compactions != nil {
		parts = append(parts, fmt.Sprintf("compactions=%d", *metrics.Compactions))
	}
	if metrics.CompactionActive != nil {
		parts = append(parts, "compactionActive="+strconv.FormatBool(*metrics.CompactionActive))
	}
	if metrics.Errors != nil {
		parts = append(parts, fmt.Sprintf("errors=%d", *metrics.Errors))
	}
	if metrics.Queue != nil {
		parts = append(parts, fmt.Sprintf("queue=%d", *metrics.Queue))
	}
	if metrics.ActiveTasks != nil {
		parts = append(parts, fmt.Sprintf("activeTasks=%d", *metrics.ActiveTasks))
	}
	if metrics.Reachable != nil {
		parts = append(parts, "reachable="+strconv.FormatBool(*metrics.Reachable))
	}
	if metrics.Health != "" {
		parts = append(parts, "health="+metrics.Health)
	}
	if metrics.LastError != "" {
		parts = append(parts, "lastError="+strconv.Quote(metrics.LastError))
	}
	if metrics.Source != "" {
		parts = append(parts, "source="+tui.SanitizeTerminalLine(metrics.Source))
	}
	if metrics.At != "" {
		parts = append(parts, "at="+metrics.At)
	}
	return strings.Join(parts, " ")
}

// BuildSelfShow projects a loaded state into the `self show` read model.
func BuildSelfShow(state *State, statePath string, exists bool, now time.Time, loc *time.Location) SelfShow {
	if state == nil {
		state = Default()
	}
	if now.IsZero() {
		now = time.Now()
	}
	effective := ResolveSelf(state)
	schemaVersion := state.SchemaVersion
	if schemaVersion == 0 {
		schemaVersion = SchemaVersion
	}
	show := SelfShow{
		StatePath:     statePath,
		StateExists:   exists,
		SchemaVersion: schemaVersion,
		Effective:     effective,
		Line:          FormatSelfLine(effective, now),
		Issue:         effective.Issue,
		Source:        effective.Source,
		Note:          effective.Note,
	}
	if effective.Source != "" && effective.Source != SelfSourceNone {
		label, ageSeconds, _, stale := selfSourceInfo(effective, now)
		show.SourceLabel = label
		show.AgeSeconds = ageSeconds
		show.Stale = stale
	}
	if state.Self != nil {
		show.Report = state.Self.Report
		show.Auto = state.Self.Auto
	}
	return show
}

// clipSelfText bounds a derived text to at most limit bytes on a UTF-8 boundary,
// marking a cut with "…". Used for journal-derived error text, never for CLI
// input (an oversize CLI/input value is an error, not a silent clip).
func clipSelfText(text string, limit int) string {
	text = strings.TrimSpace(text)
	if len(text) <= limit {
		return text
	}
	if limit <= len("…") {
		return ""
	}
	cut := limit - len("…")
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	return strings.TrimRight(text[:cut], " ") + "…"
}

// appendUniqueStrings appends value unless it is already present, preserving
// order.
func appendUniqueStrings(values []string, value string) []string {
	for _, existing := range values {
		if existing == value {
			return values
		}
	}
	return append(values, value)
}
