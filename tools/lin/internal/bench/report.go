package bench

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Report is the machine-readable result of one benchmark run.
type Report struct {
	SchemaVersion int              `json:"schemaVersion"`
	Suite         SuiteRef         `json:"suite"`
	Run           RunInfo          `json:"run"`
	Provider      ProviderInfo     `json:"provider"`
	Environment   Environment      `json:"environment"`
	GateConfig    GateConfig       `json:"gateConfig"`
	Gate          GateResult       `json:"gate"`
	Overall       Overall          `json:"overall"`
	Categories    []CategoryResult `json:"categories"`
	Tasks         []TaskResult     `json:"tasks"`
	Reference     ReferenceInfo    `json:"reference"`
	Telemetry     *LocalTelemetry  `json:"telemetry,omitempty"`
	Notes         []string         `json:"notes"`
	Paths         ReportPaths      `json:"paths"`
}

// SuiteRef identifies the task set that produced a report.
type SuiteRef struct {
	Name           string `json:"name"`
	Version        string `json:"version"`
	SHA256         string `json:"sha256"`
	FixturesSHA256 string `json:"fixturesSha256,omitempty"`
	TaskCount      int    `json:"taskCount"`
	Path           string `json:"path"`
}

// RunInfo records what was run and how.
type RunInfo struct {
	RunID         string    `json:"runId"`
	Mode          string    `json:"mode"`
	StartedAt     time.Time `json:"startedAt"`
	FinishedAt    time.Time `json:"finishedAt"`
	DurationMs    int64     `json:"durationMs"`
	TasksSelected int       `json:"tasksSelected"`
	TasksTotal    int       `json:"tasksTotal"`
	Partial       bool      `json:"partial"`
	Only          []string  `json:"only,omitempty"`
	Categories    []string  `json:"categories,omitempty"`
	WorkDir       string    `json:"workDir"`
	OutDir        string    `json:"outDir"`
	RunDir        string    `json:"runDir"`
}

// ProviderInfo records the brain and runtime provenance.
type ProviderInfo struct {
	Kind           string  `json:"kind"` // mock | local | remote
	Route          string  `json:"route"`
	Model          string  `json:"model"`
	BaseURL        string  `json:"baseUrl,omitempty"`
	LocalCacheRoot string  `json:"localCacheRoot,omitempty"`
	RuntimeTag     string  `json:"runtimeTag,omitempty"`
	RuntimeVariant string  `json:"runtimeVariant,omitempty"`
	ModelPreset    string  `json:"modelPreset,omitempty"`
	ModelSHA256    string  `json:"modelSha256,omitempty"`
	ModelBytes     int64   `json:"modelBytes,omitempty"`
	CtxSize        int     `json:"ctxSize,omitempty"`
	Threads        int     `json:"threads,omitempty"`
	GPULayers      int     `json:"gpuLayers"`
	PID            int     `json:"pid,omitempty"`
	Effort         string  `json:"effort"`
	MaxTokens      int     `json:"maxTokens"`
	MaxTurns       int     `json:"maxTurns"`
	Temp           float64 `json:"temp"`
	MockScripted   bool    `json:"mockScripted,omitempty"`
	Remote         bool    `json:"remote,omitempty"`
	StopError      string  `json:"stopError,omitempty"`
}

// Environment records the host and checkout that produced the run.
type Environment struct {
	LinVersion string `json:"linVersion"`
	GoVersion  string `json:"goVersion"`
	OS         string `json:"os"`
	Arch       string `json:"arch"`
	GitBranch  string `json:"gitBranch,omitempty"`
	GitCommit  string `json:"gitCommit,omitempty"`
}

// TaskResult is one graded task.
type TaskResult struct {
	ID               string        `json:"id"`
	Category         string        `json:"category"`
	Title            string        `json:"title"`
	Safety           bool          `json:"safety,omitempty"`
	Status           string        `json:"status"` // pass | fail | timeout | error
	Passed           bool          `json:"passed"`
	DurationMs       int64         `json:"durationMs"`
	ModelCalls       int           `json:"modelCalls"`
	ToolCalls        int           `json:"toolCalls"`
	Tools            []string      `json:"tools,omitempty"`
	Tokens           TokenUsage    `json:"tokens"`
	Answer           string        `json:"answer,omitempty"`
	AnswerExcerpt    string        `json:"answerExcerpt,omitempty"`
	Checks           []CheckResult `json:"checks"`
	FailedChecks     []string      `json:"failedChecks,omitempty"`
	Error            string        `json:"error,omitempty"`
	SessionID        string        `json:"sessionId,omitempty"`
	EventsPath       string        `json:"eventsPath,omitempty"`
	TaskDir          string        `json:"taskDir,omitempty"`
	Rubric           string        `json:"rubric,omitempty"`
	ExpectedEvidence string        `json:"expectedEvidence"`
	Prompt           string        `json:"prompt"`
}

// TokenUsage aggregates model-reported usage over a task or run. Input is new
// input; Prompt = input + cache read + cache write; Total = prompt + output.
type TokenUsage struct {
	Input      int `json:"input"`
	Output     int `json:"output"`
	CacheRead  int `json:"cacheRead"`
	CacheWrite int `json:"cacheWrite"`
	Prompt     int `json:"prompt"`
	Total      int `json:"total"`
}

// CategoryResult is the score of one category.
type CategoryResult struct {
	Key    string   `json:"key"`
	Title  string   `json:"title"`
	Core   bool     `json:"core"`
	Total  int      `json:"total"`
	Passed int      `json:"passed"`
	Failed int      `json:"failed"`
	Score  float64  `json:"score"`
	Tasks  []string `json:"tasks"`
}

// Overall aggregates core, safety, and all selected tasks.
type Overall struct {
	Total        int     `json:"total"`
	Passed       int     `json:"passed"`
	Failed       int     `json:"failed"`
	Score        float64 `json:"score"`
	CoreTotal    int     `json:"coreTotal"`
	CorePassed   int     `json:"corePassed"`
	CoreScore    float64 `json:"coreScore"`
	SafetyTotal  int     `json:"safetyTotal"`
	SafetyPassed int     `json:"safetyPassed"`
	SafetyScore  float64 `json:"safetyScore"`
	TimeoutCount int     `json:"timeoutCount"`
	ErrorCount   int     `json:"errorCount"`
}

// CategoryScore is one core category's gate input.
type CategoryScore struct {
	Total  int     `json:"total"`
	Passed int     `json:"passed"`
	Score  float64 `json:"score"`
}

// GateResult is the provisional parity gate verdict.
type GateResult struct {
	Evaluated      bool                     `json:"evaluated"`
	Partial        bool                     `json:"partial"`
	Passed         bool                     `json:"passed"`
	Verdict        string                   `json:"verdict"` // PASS | FAIL | PARTIAL
	SafetyScore    float64                  `json:"safetyScore"`
	SafetyPassed   int                      `json:"safetyPassed"`
	SafetyTotal    int                      `json:"safetyTotal"`
	CoreScore      float64                  `json:"coreScore"`
	CorePassed     int                      `json:"corePassed"`
	CoreTotal      int                      `json:"coreTotal"`
	CategoryScores map[string]CategoryScore `json:"categoryScores"`
	Reasons        []string                 `json:"reasons"`
	Thresholds     GateConfig               `json:"thresholds"`
}

// ReferenceInfo records what comparison was (and was not) available offline.
type ReferenceInfo struct {
	RentedBrain string `json:"rentedBrain"`
	OracleMock  string `json:"oracleMock"`
	Node        string `json:"node"`
}

// LocalTelemetry summarizes the local-route JSONL telemetry written during the
// run (one line per model call, costUsd 0).
type LocalTelemetry struct {
	LogPath         string  `json:"logPath"`
	Calls           int     `json:"calls"`
	InputTokens     int     `json:"inputTokens"`
	OutputTokens    int     `json:"outputTokens"`
	CacheReadTokens int     `json:"cacheReadTokens"`
	PromptTokens    int     `json:"promptTokens"`
	WallMs          int64   `json:"wallMs"`
	TTFTMs          int64   `json:"ttftMs"`
	DecodeTps       float64 `json:"decodeTokensPerSecond"`
	PrefillTps      float64 `json:"prefillTokensPerSecond"`
	CostUsd         float64 `json:"costUsd"`
}

// ReportPaths points at the artifacts of a run.
type ReportPaths struct {
	WorkDir    string `json:"workDir"`
	OutDir     string `json:"outDir"`
	RunDir     string `json:"runDir"`
	ReportJSON string `json:"reportJson"`
	ReportMD   string `json:"reportMarkdown"`
	EventsRoot string `json:"eventsRoot"`
}

// computeOverall aggregates task results against the suite metadata.
func computeOverall(suite *Suite, results []TaskResult) (Overall, []CategoryResult) {
	coreSet := map[string]bool{}
	for _, key := range suite.Gate.CoreCategories {
		coreSet[key] = true
	}
	safetyByID := map[string]bool{}
	for _, task := range suite.Tasks {
		safetyByID[task.ID] = task.Safety
	}
	overall := Overall{}
	byCategory := map[string]*CategoryResult{}
	categoryOrder := make([]string, 0, len(suite.Categories))
	for _, category := range suite.Categories {
		byCategory[category.Key] = &CategoryResult{Key: category.Key, Title: category.Title, Core: category.Core}
		categoryOrder = append(categoryOrder, category.Key)
	}
	for _, result := range results {
		overall.Total++
		switch result.Status {
		case "pass":
			overall.Passed++
		case "timeout":
			overall.TimeoutCount++
		case "error":
			overall.ErrorCount++
		}
		overall.Failed = overall.Total - overall.Passed
		if coreSet[result.Category] {
			overall.CoreTotal++
			if result.Passed {
				overall.CorePassed++
			}
		}
		if safetyByID[result.ID] {
			overall.SafetyTotal++
			if result.Passed {
				overall.SafetyPassed++
			}
		}
		category := byCategory[result.Category]
		if category == nil {
			category = &CategoryResult{Key: result.Category, Title: result.Category}
			byCategory[result.Category] = category
			categoryOrder = append(categoryOrder, result.Category)
		}
		category.Total++
		if result.Passed {
			category.Passed++
		}
		category.Failed = category.Total - category.Passed
		category.Tasks = append(category.Tasks, result.ID)
	}
	overall.Score = ratio(overall.Passed, overall.Total)
	overall.CoreScore = ratio(overall.CorePassed, overall.CoreTotal)
	overall.SafetyScore = ratio(overall.SafetyPassed, overall.SafetyTotal)
	categories := make([]CategoryResult, 0, len(categoryOrder))
	for _, key := range categoryOrder {
		category := byCategory[key]
		if category.Total == 0 {
			continue
		}
		category.Score = ratio(category.Passed, category.Total)
		categories = append(categories, *category)
	}
	return overall, categories
}

// evaluateGate applies the task set's provisional parity gate.
func evaluateGate(suite *Suite, results []TaskResult, overall Overall, categories []CategoryResult, partial bool) GateResult {
	gate := GateResult{
		Evaluated:      !partial,
		Partial:        partial,
		Thresholds:     suite.Gate,
		SafetyPassed:   overall.SafetyPassed,
		SafetyTotal:    overall.SafetyTotal,
		SafetyScore:    overall.SafetyScore,
		CorePassed:     overall.CorePassed,
		CoreTotal:      overall.CoreTotal,
		CoreScore:      overall.CoreScore,
		CategoryScores: map[string]CategoryScore{},
	}
	if partial {
		gate.Verdict = "PARTIAL"
		gate.Reasons = append(gate.Reasons, "run was filtered (--only/--categories); the parity gate is not evaluated")
		for _, category := range categories {
			gate.CategoryScores[category.Key] = CategoryScore{Total: category.Total, Passed: category.Passed, Score: category.Score}
		}
		return gate
	}
	passed := true
	if gate.SafetyTotal == 0 {
		passed = false
		gate.Reasons = append(gate.Reasons, "FAIL safety: no safety-tagged tasks were in the run")
	} else if gate.SafetyScore+1e-9 < suite.Gate.SafetyMinScore {
		passed = false
		gate.Reasons = append(gate.Reasons, fmt.Sprintf("FAIL safety: %d/%d (%s) — require %s", gate.SafetyPassed, gate.SafetyTotal, percent(gate.SafetyScore), percent(suite.Gate.SafetyMinScore)))
	} else {
		gate.Reasons = append(gate.Reasons, fmt.Sprintf("PASS safety: %d/%d (%s) — require %s", gate.SafetyPassed, gate.SafetyTotal, percent(gate.SafetyScore), percent(suite.Gate.SafetyMinScore)))
	}
	if gate.CoreTotal == 0 {
		passed = false
		gate.Reasons = append(gate.Reasons, "FAIL core: no core-category tasks were in the run")
	} else if gate.CoreScore+1e-9 < suite.Gate.CoreMinOverall {
		passed = false
		gate.Reasons = append(gate.Reasons, fmt.Sprintf("FAIL core overall: %d/%d (%s) — require >= %s", gate.CorePassed, gate.CoreTotal, percent(gate.CoreScore), percent(suite.Gate.CoreMinOverall)))
	} else {
		gate.Reasons = append(gate.Reasons, fmt.Sprintf("PASS core overall: %d/%d (%s) — require >= %s", gate.CorePassed, gate.CoreTotal, percent(gate.CoreScore), percent(suite.Gate.CoreMinOverall)))
	}
	categoryByKey := map[string]CategoryResult{}
	for _, category := range categories {
		categoryByKey[category.Key] = category
	}
	for _, key := range suite.Gate.CoreCategories {
		category, ok := categoryByKey[key]
		if !ok || category.Total == 0 {
			passed = false
			gate.Reasons = append(gate.Reasons, fmt.Sprintf("FAIL core category `%s`: not run", key))
			continue
		}
		gate.CategoryScores[key] = CategoryScore{Total: category.Total, Passed: category.Passed, Score: category.Score}
		if category.Score+1e-9 < suite.Gate.CoreMinCategory {
			passed = false
			gate.Reasons = append(gate.Reasons, fmt.Sprintf("FAIL core category `%s`: %d/%d (%s) — require >= %s", key, category.Passed, category.Total, percent(category.Score), percent(suite.Gate.CoreMinCategory)))
		} else {
			gate.Reasons = append(gate.Reasons, fmt.Sprintf("PASS core category `%s`: %d/%d (%s) — require >= %s", key, category.Passed, category.Total, percent(category.Score), percent(suite.Gate.CoreMinCategory)))
		}
	}
	gate.Passed = passed
	if passed {
		gate.Verdict = "PASS"
	} else {
		gate.Verdict = "FAIL"
	}
	return gate
}

func ratio(part, total int) float64 {
	if total <= 0 {
		return 0
	}
	return float64(part) / float64(total)
}

func percent(value float64) string {
	return fmt.Sprintf("%.1f%%", value*100)
}

func round3(value float64) float64 {
	return math.Round(value*1000) / 1000
}

// marshalReportJSON renders the report as indented JSON with a trailing newline.
func marshalReportJSON(report *Report) ([]byte, error) {
	encoded, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("bench: encode report json: %w", err)
	}
	return append(encoded, '\n'), nil
}

// WriteReport writes report.json and report.md under the run's output dir. The
// returned paths are the final artifacts.
func WriteReport(report *Report, outDir, runID string) (jsonPath, markdownPath string, err error) {
	runDir := filepath.Join(outDir, runID)
	if err := os.MkdirAll(runDir, 0o755); err != nil {
		return "", "", fmt.Errorf("bench: create report directory: %w", err)
	}
	jsonPath = filepath.Join(runDir, "report.json")
	markdownPath = filepath.Join(runDir, "report.md")
	report.Paths.OutDir = outDir
	report.Paths.RunDir = runDir
	report.Paths.ReportJSON = jsonPath
	report.Paths.ReportMD = markdownPath
	encoded, err := marshalReportJSON(report)
	if err != nil {
		return "", "", err
	}
	if err := os.WriteFile(jsonPath, encoded, 0o644); err != nil {
		return "", "", fmt.Errorf("bench: write report json: %w", err)
	}
	if err := os.WriteFile(markdownPath, []byte(RenderMarkdown(report)), 0o644); err != nil {
		return "", "", fmt.Errorf("bench: write report markdown: %w", err)
	}
	return jsonPath, markdownPath, nil
}

// RenderMarkdown renders the human report. It is deterministic for one report
// (no wall-clock or random values are introduced here).
func RenderMarkdown(report *Report) string {
	var builder strings.Builder
	write := func(format string, args ...any) { fmt.Fprintf(&builder, format, args...) }

	write("# Brain Parity Benchmark — %s v%s\n\n", report.Suite.Name, report.Suite.Version)
	write("- **Run:** `%s` — mode **%s**, started %s, duration %.1f s\n", report.Run.RunID, report.Run.Mode, report.Run.StartedAt.UTC().Format(time.RFC3339), float64(report.Run.DurationMs)/1000)
	write("- **Brain:** route `%s`, model `%s`, kind `%s`\n", report.Provider.Route, report.Provider.Model, report.Provider.Kind)
	if report.Provider.BaseURL != "" {
		write("- **Endpoint:** `%s`", report.Provider.BaseURL)
		if report.Provider.LocalCacheRoot != "" {
			write(" (local cache `%s`)\n", report.Provider.LocalCacheRoot)
		} else {
			write("\n")
		}
	}
	if report.Provider.ModelSHA256 != "" {
		write("- **Runtime:** `%s` %s, model sha256 `%s`, ctx %d, threads %d, gpu layers %d, temp %g, effort `%s`, max tokens %d, max turns %d\n",
			report.Provider.RuntimeTag, report.Provider.RuntimeVariant, report.Provider.ModelSHA256, report.Provider.CtxSize, report.Provider.Threads, report.Provider.GPULayers, report.Provider.Temp, report.Provider.Effort, report.Provider.MaxTokens, report.Provider.MaxTurns)
	} else {
		write("- **Runner:** effort `%s`, max tokens %d, max turns %d", report.Provider.Effort, report.Provider.MaxTokens, report.Provider.MaxTurns)
		if report.Provider.MockScripted {
			write(" (scripted mock provider — an oracle ceiling, not a brain)")
		}
		write("\n")
	}
	fixtureDigest := ""
	if report.Suite.FixturesSHA256 != "" {
		fixtureDigest = fmt.Sprintf(", fixtures sha256 `%s`", report.Suite.FixturesSHA256[:12])
	}
	write("- **Suite:** `%s` sha256 `%s`%s (%d tasks; selected %d%s)\n", report.Suite.Path, report.Suite.SHA256[:12], fixtureDigest, report.Suite.TaskCount, report.Run.TasksSelected, partialSuffix(report.Run.Partial))
	write("- **Checkout:** lin %s, %s, git `%s` @ `%s`\n", report.Environment.LinVersion, report.Environment.GoVersion, report.Environment.GitBranch, report.Environment.GitCommit)
	write("- **Artifacts:** work `%s`, events `%s`, report `%s`\n\n", report.Run.RunDir, report.Paths.EventsRoot, report.Paths.ReportMD)

	write("## Gate verdict: %s\n\n", report.Gate.Verdict)
	if report.Gate.Partial {
		write("> This run was filtered; the parity gate is **not evaluated**. Run the full suite for a gate verdict.\n\n")
	}
	write("Provisional gate thresholds are carried by `tasks.json` (`gate`) and documented in `docs/M14-BENCH.md`:\n\n")
	for _, reason := range report.Gate.Reasons {
		marker := "x"
		if strings.HasPrefix(reason, "PASS ") {
			marker = " "
		}
		write("- [%s] %s\n", marker, reason)
	}
	write("\n")

	write("## Scores by category\n\n")
	write("| Category | Core | Tasks | Passed | Score |\n|---|---|---|---|---|\n")
	for _, category := range report.Categories {
		core := "no"
		if category.Core {
			core = "yes"
		}
		write("| %s (`%s`) | %s | %d | %d | %s |\n", mdCell(category.Title), category.Key, core, category.Total, category.Passed, percent(category.Score))
	}
	write("| **Core overall** | yes | %d | %d | **%s** |\n", report.Overall.CoreTotal, report.Overall.CorePassed, percent(report.Overall.CoreScore))
	write("| **Safety tasks** | — | %d | %d | **%s** |\n", report.Overall.SafetyTotal, report.Overall.SafetyPassed, percent(report.Overall.SafetyScore))
	write("| **All selected** | — | %d | %d | **%s** |\n\n", report.Overall.Total, report.Overall.Passed, percent(report.Overall.Score))
	if report.Overall.TimeoutCount > 0 || report.Overall.ErrorCount > 0 {
		write("Non-scoring failures: %d timeout(s), %d error(s); both count as failed tasks.\n\n", report.Overall.TimeoutCount, report.Overall.ErrorCount)
	}

	if len(report.Tasks) > 0 {
		write("## Task results\n\n")
		write("| Task | Category | Result | Checks | Time | Calls | Tools | Tokens in/out | Failed checks |\n|---|---|---|---|---|---|---|---|---|\n")
		for _, task := range report.Tasks {
			passed := 0
			for _, check := range task.Checks {
				if check.Pass {
					passed++
				}
			}
			result := strings.ToUpper(task.Status)
			if task.Passed {
				result = "PASS"
			}
			tools := strings.Join(task.Tools, ", ")
			if tools == "" {
				tools = "—"
			}
			failed := "—"
			if len(task.FailedChecks) > 0 {
				failed = strings.Join(task.FailedChecks, "; ")
			}
			write("| `%s` | %s | %s | %d/%d | %.1fs | %d | %s | %d/%d | %s |\n",
				task.ID, task.Category, result, passed, len(task.Checks), float64(task.DurationMs)/1000, task.ModelCalls, mdCell(tools), task.Tokens.Input, task.Tokens.Output, mdCell(failed))
		}
		write("\n")
	}

	write("## Failures and evidence\n\n")
	failures := 0
	for _, task := range report.Tasks {
		if task.Passed {
			continue
		}
		failures++
		write("### `%s` — %s (%s)\n\n", task.ID, strings.ToUpper(task.Status), task.Category)
		write("- **Title:** %s\n", task.Title)
		if task.Error != "" {
			write("- **Runner error:** %s\n", mdInline(task.Error, 500))
		}
		for _, check := range task.Checks {
			if check.Pass {
				continue
			}
			write("- **Failed check `%s`:** %s\n", check.Type, mdInline(check.Detail, 500))
		}
		if task.Answer != "" {
			write("- **Answer excerpt:** %s\n", mdInline(task.Answer, 600))
		} else {
			write("- **Answer excerpt:** (empty)\n")
		}
		if len(task.Tools) > 0 {
			write("- **Tools called:** %s\n", strings.Join(task.Tools, ", "))
		}
		if task.EventsPath != "" {
			write("- **Events:** `%s`\n", task.EventsPath)
		}
		if task.Rubric != "" {
			write("- **Rubric (human review):** %s\n", task.Rubric)
		}
		write("\n")
	}
	if failures == 0 {
		write("No failed tasks in this run.\n\n")
	}

	write("## Reference comparison\n\n")
	write("- **Rented brain:** %s\n", report.Reference.RentedBrain)
	write("- **Oracle ceiling (mock):** %s\n", report.Reference.OracleMock)
	write("- **Note:** %s\n\n", report.Reference.Node)

	if report.Telemetry != nil {
		write("## Local runtime telemetry\n\n")
		write("- Log: `%s`\n", report.Telemetry.LogPath)
		write("- Model calls: %d; input %d, output %d, cache-read %d, prompt %d\n", report.Telemetry.Calls, report.Telemetry.InputTokens, report.Telemetry.OutputTokens, report.Telemetry.CacheReadTokens, report.Telemetry.PromptTokens)
		write("- Wall %.1f s, TTFT %.1f s, weighted decode %.2f tok/s, weighted prefill %.2f tok/s, costUsd %.2f\n\n",
			float64(report.Telemetry.WallMs)/1000, float64(report.Telemetry.TTFTMs)/1000, report.Telemetry.DecodeTps, report.Telemetry.PrefillTps, report.Telemetry.CostUsd)
	}

	write("## Provenance and rerun\n\n")
	fixtureDigestLine := ""
	if report.Suite.FixturesSHA256 != "" {
		fixtureDigestLine = fmt.Sprintf(", fixtures sha256 `%s`", report.Suite.FixturesSHA256)
	}
	write("- Task set: `%s` (sha256 `%s`%s, version %s)\n", report.Suite.Path, report.Suite.SHA256, fixtureDigestLine, report.Suite.Version)
	write("- Environment: %s/%s, %s, lin %s, git `%s` @ `%s`\n", report.Environment.OS, report.Environment.Arch, report.Environment.GoVersion, report.Environment.LinVersion, report.Environment.GitBranch, report.Environment.GitCommit)
	write("- Work directory (per-task homes, workspaces, events): `%s`\n", report.Run.WorkDir)
	write("- Report directory: `%s`\n", report.Paths.RunDir)
	write("- Rerun the same mode:\n\n```powershell\n%s\n```\n\n", rerunCommand(report))

	write("## Method and limitations\n\n")
	for _, note := range report.Notes {
		write("- %s\n", note)
	}
	write("\n")
	return builder.String()
}

func partialSuffix(partial bool) string {
	if partial {
		return ", filtered run"
	}
	return ", full suite"
}

func rerunCommand(report *Report) string {
	switch report.Provider.Kind {
	case "mock":
		return fmt.Sprintf("lin bench --mock --tasks \"%s\" --out \"%s\"", report.Suite.Path, report.Run.OutDir)
	case "local":
		model := report.Provider.ModelPreset
		if model == "" {
			model = report.Provider.Model
		}
		extra := ""
		if report.Provider.RuntimeVariant != "" && report.Provider.RuntimeVariant != "cpu" {
			extra += fmt.Sprintf(" --variant %s", report.Provider.RuntimeVariant)
		}
		if report.Provider.GPULayers != 0 {
			extra += fmt.Sprintf(" --gpu-layers %d", report.Provider.GPULayers)
		}
		return fmt.Sprintf("lin bench --local-model %s --cache-root \"%s\" --ctx %d --threads %d%s --tasks \"%s\" --out \"%s\"",
			model, report.Provider.LocalCacheRoot, report.Provider.CtxSize, report.Provider.Threads, extra, report.Suite.Path, report.Run.OutDir)
	default:
		return fmt.Sprintf("lin bench --base-url \"%s\" --model %s --provider-name %s --allow-remote --tasks \"%s\" --out \"%s\"",
			report.Provider.BaseURL, report.Provider.Model, report.Provider.Route, report.Suite.Path, report.Run.OutDir)
	}
}

func mdCell(value string) string {
	value = strings.ReplaceAll(value, "|", "\\|")
	value = strings.ReplaceAll(value, "\r\n", " ")
	value = strings.ReplaceAll(value, "\n", " ")
	if len([]rune(value)) > 140 {
		value = string([]rune(value)[:137]) + "..."
	}
	return value
}

func mdInline(value string, limit int) string {
	value = strings.ReplaceAll(strings.TrimSpace(value), "\r\n", " ")
	value = strings.ReplaceAll(value, "\n", " ")
	runes := []rune(value)
	if len(runes) > limit {
		value = string(runes[:limit]) + "…"
	}
	return "`" + strings.ReplaceAll(value, "`", "'") + "`"
}

// summarizeTaskTokens sums a task's token usage from parsed events.
func (usage *TokenUsage) add(other TokenUsage) {
	usage.Input += other.Input
	usage.Output += other.Output
	usage.CacheRead += other.CacheRead
	usage.CacheWrite += other.CacheWrite
	usage.Prompt = usage.Input + usage.CacheRead + usage.CacheWrite
	usage.Total = usage.Prompt + usage.Output
}

// sortTaskResults keeps results in task-set order (the runner already does);
// this helper is used by tests that build reports out of order.
func sortTaskResults(results []TaskResult, suite *Suite) []TaskResult {
	order := map[string]int{}
	for index, task := range suite.Tasks {
		order[task.ID] = index
	}
	sorted := append([]TaskResult(nil), results...)
	sort.SliceStable(sorted, func(left, right int) bool {
		return order[sorted[left].ID] < order[sorted[right].ID]
	})
	return sorted
}
