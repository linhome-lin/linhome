package chat

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/linhome/lin/internal/journal"
)

// M3 UI-parity state: the durable rows the shipped DSH web UI reads to list,
// open, and resume a session. Every shape here mirrors the package that declares
// it (core/agent model-selection, interaction/permission-presets,
// sandbox/sandbox-policy, interaction/user-approval, session/session-title) —
// see docs/M3-UI-RESUME.md for the evidence trail.

// DefaultProvider is the model route the web composition registers by default
// (the base bundle's agent-default-model provider) and the route whose Messages
// behavior `lin` reproduces. A home signed in through the DeepSeek account route
// can record that route instead with --provider deepseek-account.
const DefaultProvider = "deepseek-official"

// DefaultAgentPreset is the shipped `@deepseek-ai/dsh-web-app` bundle's
// `agent-preset-registry.default` value: the composition a web session runs
// under unless the user picks another preset.
const DefaultAgentPreset = "standard"

// DefaultPermissionPreset is the shipped web composition's default permission
// preset (base bundle: sandbox-policy mode workspace-write, approval ask).
const DefaultPermissionPreset = "workspace-write"

// Fallback title limits mirror the base bundle's session-title config
// (`fallbackMaxWords: 5`, `fallbackMaxBytes: 40`).
const (
	fallbackTitleMaxWords = 5
	fallbackTitleMaxBytes = 40
)

// permissionPresetSpec is one preset bundle from the base bundle's permission
// table: a sandbox mode plus an approval policy.
type permissionPresetSpec struct {
	sandbox  string
	approval string
}

// permissionPresets is the shipped base-bundle preset table. A lin workshop is
// workspace-confined and has no interactive approver, so the default records the
// workspace-write bundle; an approval request would fail closed exactly as in a
// headless run.
var permissionPresets = map[string]permissionPresetSpec{
	"read-only":          {sandbox: "read-only", approval: "ask"},
	"workspace-write":    {sandbox: "workspace-write", approval: "ask"},
	"danger-full-access": {sandbox: "danger-full-access", approval: "never"},
}

// validPermissionPreset reports whether the preset is one of the shipped names.
func validPermissionPreset(name string) bool {
	_, ok := permissionPresets[name]
	return ok
}

// systemPromptUpdateFor returns the route's system-prompt update mode, matching
// the installed model catalog for the DeepSeek routes `lin` targets. The mode is
// route metadata on request/context only; lin always sends its system prompt as
// the top-level Messages field, which is compatible with either mode.
func systemPromptUpdateFor(provider, model string) string {
	if (provider == "deepseek-official" || provider == "deepseek-account") && model == "deepseek-flash" {
		return "in-history"
	}
	return ""
}

// initialSessionStateEvents returns the durable state batch a fresh session
// carries before its first turn, in the app's subagent-creation row order:
// model/selection, sandbox/mode, approval/policy, permission/preset. It mirrors
// what a DSH-created session pins so the web UI shows the model, permission
// badge, and cwd (from the header) instead of profile fallbacks.
func initialSessionStateEvents(config Config) []journal.Event {
	spec := permissionPresets[config.PermissionPreset]
	return []journal.Event{
		{Type: "model/selection", Data: modelSelectionData{
			Provider:        config.Provider,
			Model:           config.Model,
			ReasoningEffort: config.Effort,
		}},
		{Type: "sandbox/mode", Data: sandboxModeData{Mode: spec.sandbox}},
		{Type: "approval/policy", Data: approvalPolicyData{Policy: spec.approval}},
		{Type: "permission/preset", Data: permissionPresetData{Preset: config.PermissionPreset}},
	}
}

// explicitTitleEvent is an explicit user rename: empty messageSeqs pins the
// title, exactly as the app's rename path writes it.
func explicitTitleEvent(title string) journal.Event {
	return journal.Event{Type: "session/title", Data: sessionTitleData{
		Title:       title,
		MessageSeqs: []int64{},
		Source:      sessionTitleSource{Kind: "user"},
	}}
}

// fallbackTitleEvent is the deterministic first-prompt fallback: it cites the
// exact human message it summarizes, which the v4 relationships validator
// requires for every non-user title.
func fallbackTitleEvent(title string, messageSeq int64) journal.Event {
	return journal.Event{Type: "session/title", Data: sessionTitleData{
		Title:       title,
		MessageSeqs: []int64{messageSeq},
		Source:      sessionTitleSource{Kind: "fallback"},
	}}
}

// fallbackTitle ports packages/session/session-title `fallbackSessionTitle`
// with the base bundle's limits: strip control/directional characters and
// terminal escape sequences, collapse whitespace, keep the leading
// fallbackTitleMaxWords words, truncate on a code-point boundary to
// fallbackTitleMaxBytes UTF-8 bytes, and trim trailing spaces.
func fallbackTitle(input string) string {
	cleaned := cleanTitleText(input)
	words := strings.Fields(cleaned)
	if len(words) > fallbackTitleMaxWords {
		words = words[:fallbackTitleMaxWords]
	}
	return strings.TrimRight(truncateTitleUTF8(strings.Join(words, " "), fallbackTitleMaxBytes), " ")
}

// cleanTitleText removes the character classes the shipped normalizer removes:
// OSC/CSI/ESC control sequences, non-whitespace C0/C1 controls, and the
// directional/invisible controls, then collapses whitespace runs to one space.
func cleanTitleText(input string) string {
	var builder strings.Builder
	builder.Grow(len(input))
	runes := []rune(input)
	for index := 0; index < len(runes); index++ {
		character := runes[index]
		switch {
		case character == 0x1b:
			// ESC: consume an OSC sequence through BEL/ST, a CSI sequence through its
			// final byte, or one two-character control sequence.
			index += skipEscapeSequence(runes, index)
			continue
		case character == 0x9d:
			index += skipOSC(runes, index+1)
			continue
		case character == 0x9b:
			index += skipCSI(runes, index+1)
			continue
		}
		switch {
		case character == ' ' || character == '\t' || character == '\n' || character == '\v' || character == '\f' || character == '\r':
			builder.WriteByte(' ')
		case character <= 0x1f, character >= 0x7f && character <= 0x9f:
			// Non-whitespace C0/C1 controls.
		case isDirectionalControl(character):
			// Invisible/directional controls.
		default:
			builder.WriteRune(character)
		}
	}
	return strings.Join(strings.Fields(builder.String()), " ")
}

// skipEscapeSequence returns how many runes after an ESC belong to its sequence.
func skipEscapeSequence(runes []rune, escape int) int {
	next := escape + 1
	if next >= len(runes) {
		return 0
	}
	switch runes[next] {
	case ']':
		return 1 + skipOSC(runes, next+1)
	case '[':
		return 1 + skipCSI(runes, next+1)
	}
	return 1
}

// skipOSC consumes an OSC payload through BEL or ST and returns its length.
func skipOSC(runes []rune, start int) int {
	for index := start; index < len(runes); index++ {
		if runes[index] == 0x07 {
			return index - start + 1
		}
		if runes[index] == 0x1b && index+1 < len(runes) && runes[index+1] == '\\' {
			return index - start + 2
		}
	}
	return len(runes) - start
}

// skipCSI consumes a CSI sequence through its final byte and returns its length.
func skipCSI(runes []rune, start int) int {
	for index := start; index < len(runes); index++ {
		if runes[index] >= 0x40 && runes[index] <= 0x7e {
			return index - start + 1
		}
	}
	return len(runes) - start
}

// isDirectionalControl reports the invisible/directional code points the shipped
// normalizer strips.
func isDirectionalControl(character rune) bool {
	switch character {
	case 0x200b, 0x200e, 0x200f, 0x2060, 0x2061, 0x2062, 0x2063, 0x2064, 0xfeff:
		return true
	}
	return character >= 0x202a && character <= 0x202e || character >= 0x2066 && character <= 0x206f
}

// truncateTitleUTF8 returns the longest leading code-point prefix that fits
// maxBytes of UTF-8, matching the shipped truncation rule.
func truncateTitleUTF8(input string, maxBytes int) string {
	if len(input) <= maxBytes {
		return input
	}
	used := 0
	end := 0
	for index, character := range input {
		size := utf8.RuneLen(character)
		if size < 0 {
			size = 1
		}
		if used+size > maxBytes {
			break
		}
		used += size
		end = index + size
	}
	return input[:end]
}

// missingStateRows returns the UI state row types a stored session does not
// carry, in canonical writing order. Only M1/M2 lin sessions can miss the
// permission triple; DSH-authored sessions always pin it, so the backfill never
// rewrites another implementation's session state.
func missingStateRows(events []journal.RawEvent) (hasModel, missingPermission bool) {
	hasModel = false
	missingPermission = true
	for _, event := range events {
		switch event.Type {
		case "model/selection":
			hasModel = true
		case "permission/preset", "sandbox/mode", "approval/policy":
			missingPermission = false
		}
	}
	return hasModel, missingPermission
}

// backfillStateEvents returns the UI state rows a stored session needs so the
// web UI and the shipped session-controller checks can read it:
//
//   - a `model/selection` row whenever the log has none. A DSH session that never
//     reached a model call (permission triple pinned, no request/header) has no
//     selection row, and the M8 soak found a resumed session stayed without one
//     while `lin` appended turns (docs/M8-SOAK.md §5, failure 3). The row is
//     derived from the last `request/header` when the log has one — that is the
//     route the session actually last ran — else from the explicit flags of this
//     run.
//   - the permission triple (sandbox/mode, approval/policy, permission/preset)
//     only when the whole triple is absent, which only an M1/M2 lin log can be.
//     Every DSH-created session pins it at creation, so another implementation's
//     recorded session state is never rewritten.
//
// The backfill only appends when a row type is absent, so it is idempotent: a
// resumed session gains each missing row at most once.
func backfillStateEvents(config Config, state *sessionState, events []journal.RawEvent) []journal.Event {
	hasModel, missingPermission := missingStateRows(events)
	rows := make([]journal.Event, 0, 4)
	if !hasModel {
		rows = append(rows, modelSelectionBackfillEvent(config, state))
	}
	if missingPermission {
		spec := permissionPresets[config.PermissionPreset]
		rows = append(rows,
			journal.Event{Type: "sandbox/mode", Data: sandboxModeData{Mode: spec.sandbox}},
			journal.Event{Type: "approval/policy", Data: approvalPolicyData{Policy: spec.approval}},
			journal.Event{Type: "permission/preset", Data: permissionPresetData{Preset: config.PermissionPreset}},
		)
	}
	return rows
}

// modelSelectionBackfillEvent derives the missing durable model selection from
// the last request/header (the route the session last actually used), falling
// back to the explicit flags of this run. It never invents an empty route name:
// a route the log and the caller both leave blank is recorded as the shipped
// defaults, which is what the session would run with.
func modelSelectionBackfillEvent(config Config, state *sessionState) journal.Event {
	provider := strings.TrimSpace(config.Provider)
	model := strings.TrimSpace(config.Model)
	effort := strings.TrimSpace(config.Effort)
	if state != nil && state.lastRequest != nil {
		header := state.lastRequest.Header.Config
		if trimmed := strings.TrimSpace(header.Provider); trimmed != "" {
			provider = trimmed
		}
		if trimmed := strings.TrimSpace(header.Model); trimmed != "" {
			model = trimmed
		}
		if trimmed := strings.TrimSpace(header.ReasoningEffort); trimmed != "" {
			effort = trimmed
		}
	}
	if provider == "" {
		provider = DefaultProvider
	}
	if model == "" {
		model = DefaultModel
	}
	if effort == "" {
		effort = DefaultEffort
	}
	return journal.Event{Type: "model/selection", Data: modelSelectionData{
		Provider: provider, Model: model, ReasoningEffort: effort,
	}}
}

// validatePermissionPreset is the config-time check for --permission-preset.
func validatePermissionPreset(name string) error {
	if !validPermissionPreset(name) {
		return fmt.Errorf("--permission-preset must be read-only, workspace-write, or danger-full-access (got %q)", name)
	}
	return nil
}
