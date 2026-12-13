package chat

import (
	"encoding/json"
	"math"

	"github.com/linhome/lin/internal/gateway"
)

// DSH-compatible context budget and token estimation.
//
// The numbers here reproduce the fixed-density heuristic of the shipped
// @deepseek-ai/dsh-token-meter package (packages/llm/token-meter/src/estimate.ts):
// four UTF-16 characters per token, four tokens of structural overhead per
// content block, four tokens of role framing per message. Keeping the same
// estimator matters twice: `compaction/summary.shadowedTokenCount` is the
// shadow price the DSH surface-token projection subtracts on replay, and the
// auto threshold must mean the same thing in both engines.

const (
	// charsPerToken is the fixed text density of the DSH estimator.
	charsPerToken = 4
	// blockOverhead is the per-block JSON framing price.
	blockOverhead = 4
	// roleOverhead is the per-message role framing price.
	roleOverhead = 4
)

// Compaction policy defaults, matching compaction-basic config.ts:
// DEFAULT_THRESHOLD_RATIO (0.8), headroomTokens default (65536),
// DEFAULT_RETAIN_RATIO (0.16). `lin` defaults to manual compaction; these
// numbers only decide when `--compact-auto` fires and how much tail survives.
const (
	DefaultThresholdRatio = 0.8
	DefaultHeadroomTokens = 65536
	DefaultRetainRatio    = 0.16
)

// utf16Length is JavaScript's String.length: UTF-16 code units, so an astral
// code point counts as two. The DSH estimator is defined over that length.
func utf16Length(text string) int {
	length := 0
	for _, character := range text {
		if character > 0xffff {
			length += 2
		} else {
			length++
		}
	}
	return length
}

// estimateTokens prices plain text at the DSH fixed density.
func estimateTokens(text string) int {
	return (utf16Length(text) + charsPerToken - 1) / charsPerToken
}

// estimateTextBlock prices one text or reasoning block: content plus block overhead.
func estimateTextBlock(text string) int {
	return estimateTokens(text) + blockOverhead
}

// estimateStructuralBlock prices a block this harness does not price by type,
// mirroring the DSH fallback: structural JSON at the fixed density.
func estimateStructuralBlock(block messageContentBlock) int {
	encoded, err := json.Marshal(block)
	if err != nil {
		return blockOverhead
	}
	return blockOverhead + estimateTokens(string(encoded))
}

// estimateContentBlocks prices one durable content array with the DSH rules:
// text/reasoning by text density, tool-call by name plus arguments, unknown
// blocks structurally, every block plus its framing overhead.
func estimateContentBlocks(blocks []messageContentBlock) int {
	tokens := 0
	for _, block := range blocks {
		switch block.Type {
		case "text", "reasoning":
			tokens += estimateTextBlock(block.Text)
		case "tool-call":
			tokens += estimateTokens(block.Name) + estimateTokens(block.Arguments) + blockOverhead
		default:
			tokens += estimateStructuralBlock(block)
		}
	}
	return tokens
}

// estimateSystemPrompt prices a rendered system prompt the way
// estimateSystemMessage does: joined text density plus role framing, no
// per-block overhead.
func estimateSystemPrompt(prompt string) int {
	if prompt == "" {
		return 0
	}
	return estimateTokens(prompt) + roleOverhead
}

// estimateTools prices the request header's tool schemas
// (estimateToolsTokens: compact JSON at the fixed density plus block overhead).
func estimateTools(schemas []gateway.ToolSchema) int {
	if len(schemas) == 0 {
		return 0
	}
	encoded, err := json.Marshal(schemas)
	if err != nil {
		return 0
	}
	return estimateTokens(string(encoded)) + blockOverhead
}

// BudgetSpec is the unresolved pressure/retention policy for one run.
type BudgetSpec struct {
	// Window is the routed model's context window in tokens; 0 falls back to
	// the log's last request/context row, then to the harness default.
	Window int
	// ReservedOutput is the routed request's completion reservation; 0 falls
	// back to the last request/header maxTokens, then to the harness default.
	ReservedOutput int
	// HeadroomTokens is the extra pressure headroom below the window.
	HeadroomTokens int
	// ThresholdRatio is the fraction of the window that triggers auto compaction.
	ThresholdRatio float64
	// RetainRatio is the fraction of the message budget kept verbatim.
	RetainRatio float64
	// RetainTokens is an absolute verbatim-tail budget; it wins over RetainRatio.
	RetainTokens int
}

// resolvedBudget is one concrete pressure and retention budget.
type resolvedBudget struct {
	Window          int
	ReservedOutput  int
	HeadroomTokens  int
	ThresholdRatio  float64
	ThresholdTokens int
	RetainTokens    int
}

// budgetReport is the machine-readable context-pressure measurement of one run.
type budgetReport struct {
	Window          int     `json:"window"`
	ReservedOutput  int     `json:"reservedOutput"`
	HeadroomTokens  int     `json:"headroomTokens"`
	ThresholdRatio  float64 `json:"thresholdRatio"`
	ThresholdTokens int     `json:"thresholdTokens"`
	RetainTokens    int     `json:"retainTokens"`
	// EstimatedTokens is the pressure estimate the policy compares against the
	// threshold: heuristic surface price, or the gateway-observed prompt count
	// when that is larger.
	EstimatedTokens int `json:"estimatedTokens"`
	SurfaceTokens   int `json:"surfaceTokens"`
	SystemTokens    int `json:"systemTokens"`
	ToolTokens      int `json:"toolTokens"`
	// ObservedPromptTokens is the billed prompt size of the last settled model
	// call (input + cache read + cache write) when a usage row exists.
	ObservedPromptTokens int    `json:"observedPromptTokens,omitempty"`
	Source               string `json:"source"`
	OverThreshold        bool   `json:"overThreshold"`
}

// resolveBudget turns a spec plus the log's route facts into concrete numbers,
// validating the same relationships compaction-basic validates at load time.
func resolveBudget(spec BudgetSpec, state *sessionState) (resolvedBudget, error) {
	window := spec.Window
	if window <= 0 && state != nil {
		window = state.contextWindow()
	}
	if window <= 0 {
		window = defaultContextWindow
	}
	reserved := spec.ReservedOutput
	if reserved <= 0 && state != nil {
		reserved = state.headerMaxTokens()
	}
	if reserved <= 0 {
		reserved = DefaultMaxTokens
	}
	headroom := spec.HeadroomTokens
	if headroom < 0 {
		headroom = DefaultHeadroomTokens
	}
	ratio := spec.ThresholdRatio
	if ratio <= 0 {
		ratio = DefaultThresholdRatio
	}
	retainRatio := spec.RetainRatio
	if retainRatio <= 0 {
		retainRatio = DefaultRetainRatio
	}
	messageBudget := window - reserved
	if messageBudget <= 0 {
		return resolvedBudget{}, &compactPolicyError{message: "compaction: the routed request reserves no message budget"}
	}
	pressureBudget := messageBudget - headroom
	if pressureBudget <= 0 {
		return resolvedBudget{}, &compactPolicyError{message: "compaction: headroom tokens leave no pressure budget"}
	}
	threshold := int(math.Floor(math.Min(float64(window)*ratio, float64(pressureBudget))))
	retain := spec.RetainTokens
	if retain <= 0 {
		retain = int(math.Floor(float64(messageBudget) * retainRatio))
	}
	if retain >= threshold {
		return resolvedBudget{}, &compactPolicyError{message: "compaction: retainTokens must be less than threshold tokens"}
	}
	return resolvedBudget{
		Window:          window,
		ReservedOutput:  reserved,
		HeadroomTokens:  headroom,
		ThresholdRatio:  ratio,
		ThresholdTokens: threshold,
		RetainTokens:    retain,
	}, nil
}

// contextWindow returns the routed window recorded by the last request/context row.
func (state *sessionState) contextWindow() int {
	if state == nil || state.lastRequestContext == nil {
		return 0
	}
	return state.lastRequestContext.ContextWindow
}

// headerMaxTokens returns the completion cap recorded by the last request header.
func (state *sessionState) headerMaxTokens() int {
	if state == nil || state.lastRequest == nil {
		return 0
	}
	return state.lastRequest.Header.Config.MaxTokens
}

// estimatePressure prices the next request this session would send: the
// non-system surface nodes, the current system prompt, and the tool schemas.
// The gateway-observed prompt count is used when it is larger, because usage is
// exact for the request it measured while the heuristic is an approximation.
func estimatePressure(state *sessionState, systemPrompt string, tools []gateway.ToolSchema, budget resolvedBudget) budgetReport {
	surfaceTokens := 0
	if state != nil {
		for _, node := range state.surface {
			if node.Kind == "system/message" {
				continue
			}
			surfaceTokens += node.Tokens
		}
	}
	systemTokens := estimateSystemPrompt(systemPrompt)
	toolTokens := estimateTools(tools)
	heuristic := surfaceTokens + systemTokens + toolTokens
	observed := 0
	if state != nil {
		observed = state.observedPromptTokens()
	}
	estimated := heuristic
	source := "heuristic"
	if observed > estimated {
		estimated = observed
		source = "usage"
	}
	return budgetReport{
		Window:               budget.Window,
		ReservedOutput:       budget.ReservedOutput,
		HeadroomTokens:       budget.HeadroomTokens,
		ThresholdRatio:       budget.ThresholdRatio,
		ThresholdTokens:      budget.ThresholdTokens,
		RetainTokens:         budget.RetainTokens,
		EstimatedTokens:      estimated,
		SurfaceTokens:        surfaceTokens,
		SystemTokens:         systemTokens,
		ToolTokens:           toolTokens,
		ObservedPromptTokens: observed,
		Source:               source,
		OverThreshold:        estimated >= budget.ThresholdTokens,
	}
}

// observedPromptTokens is the billed prompt size of the last settled model call.
func (state *sessionState) observedPromptTokens() int {
	if state == nil || state.lastUsage == nil {
		return 0
	}
	usage := state.lastUsage
	total := usage.InputTokens + intValue(usage.CacheReadTokens) + intValue(usage.CacheWriteTokens)
	return total
}

// compactPolicyError is a configuration/policy failure that the CLI maps to a
// usage or refusal exit code instead of a runtime failure.
type compactPolicyError struct {
	message string
}

func (err *compactPolicyError) Error() string { return err.message }

// IsCompactPolicyError reports whether err is a compaction policy/configuration failure.
func IsCompactPolicyError(err error) bool {
	_, ok := err.(*compactPolicyError)
	return ok
}
