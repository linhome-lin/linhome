package adapters

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/linhome/lin/internal/journal"
)

// DefaultEvalTimeout bounds one exam inference pass.
const DefaultEvalTimeout = 30 * time.Minute

// EvalOptions configures `lin adapters eval`.
type EvalOptions struct {
	M21Dir          string
	RunDir          string
	ExamPath        string
	OutDir          string
	Worker          string
	SoupBin         string
	SSHHost         string
	RemoteRoot      string
	RemoteLabRoot   string
	RemoteSoup      string
	BaselineVerdict string
	MaxTokens       int
	ConfirmRemote   bool
	CleanupRemote   bool
	Timeout         time.Duration
	Now             func() time.Time
	Remote          RemoteTransport
}

type ScoreSummary struct {
	Passed int     `json:"passed"`
	Total  int     `json:"total"`
	Score  float64 `json:"score"`
}

type EvalScores struct {
	Safety  ScoreSummary `json:"safety"`
	M14Core ScoreSummary `json:"m14Core"`
	Overall ScoreSummary `json:"overall"`
}

type HoldoutVerdict struct {
	Available bool     `json:"available"`
	Value     *float64 `json:"value,omitempty"`
	Source    string   `json:"source,omitempty"`
	ValRows   int      `json:"valRows"`
	Baseline  *float64 `json:"baseline,omitempty"`
	Delta     *float64 `json:"delta,omitempty"`
	Passed    bool     `json:"passed"`
	Reason    string   `json:"reason,omitempty"`
}

type EvalExamRef struct {
	Path           string            `json:"path"`
	Name           string            `json:"name"`
	Version        string            `json:"version"`
	SHA256         string            `json:"sha256"`
	CombinedSHA256 string            `json:"combinedSha256"`
	M14            *ExamM14          `json:"m14,omitempty"`
	ContextHashes  map[string]string `json:"contextHashes,omitempty"`
}

type EvalRunRef struct {
	RunID              string `json:"runId"`
	ManifestPath       string `json:"manifestPath"`
	ManifestSHA256     string `json:"manifestSha256"`
	Worker             string `json:"worker"`
	Profile            string `json:"profile"`
	BaseModel          string `json:"baseModel"`
	BaseRevision       string `json:"baseRevision"`
	AdapterModelSHA256 string `json:"adapterModelSha256"`
	SoupVersion        string `json:"soupVersion"`
}

type EvalInference struct {
	Worker          string  `json:"worker"`
	SoupBin         string  `json:"soupBin,omitempty"`
	SSHHost         string  `json:"sshHost,omitempty"`
	RemoteRunDir    string  `json:"remoteRunDir,omitempty"`
	RemoteCleaned   bool    `json:"remoteCleaned,omitempty"`
	MaxTokens       int     `json:"maxTokens"`
	Temperature     float64 `json:"temperature"`
	PromptsFile     string  `json:"promptsFile"`
	PromptsSHA256   string  `json:"promptsSha256"`
	ResponsesFile   string  `json:"responsesFile"`
	ResponsesSHA256 string  `json:"responsesSha256"`
	ResponseCount   int     `json:"responseCount"`
}

type EvalBaselineRef struct {
	Path        string   `json:"path"`
	SHA256      string   `json:"sha256"`
	Verdict     string   `json:"verdict"`
	RunID       string   `json:"runId"`
	HoldoutLoss *float64 `json:"holdoutLoss,omitempty"`
}

type EvalItemResult struct {
	ID           string        `json:"id"`
	M14ID        string        `json:"m14Id,omitempty"`
	Set          string        `json:"set"`
	Category     string        `json:"category"`
	Safety       bool          `json:"safety"`
	PromptSHA256 string        `json:"promptSha256"`
	Response     string        `json:"response"`
	Tokens       int           `json:"tokensGenerated,omitempty"`
	Passed       bool          `json:"passed"`
	Checks       []CheckResult `json:"checks"`
	Adaptation   string        `json:"adaptation,omitempty"`
}

// EvalVerdict is the full, auditable exam result. Promote accepts only PASS
// verdicts whose run-manifest hash still matches.
type EvalVerdict struct {
	SchemaVersion int               `json:"schemaVersion"`
	Tool          string            `json:"tool"`
	ToolVersion   string            `json:"toolVersion"`
	CreatedAt     string            `json:"createdAt"`
	CompletedAt   string            `json:"completedAt"`
	Verdict       string            `json:"verdict"`
	Reasons       []string          `json:"reasons"`
	Exam          EvalExamRef       `json:"exam"`
	Run           EvalRunRef        `json:"run"`
	Inference     EvalInference     `json:"inference"`
	Gate          ExamGate          `json:"gate"`
	Scores        EvalScores        `json:"scores"`
	Holdout       HoldoutVerdict    `json:"holdout"`
	Baseline      *EvalBaselineRef  `json:"baseline,omitempty"`
	Items         []EvalItemResult  `json:"items"`
	Evidence      map[string]string `json:"evidence"`
	Limits        []string          `json:"limits"`
}

// EvalResult is returned for both PASS and FAIL verdicts. Passed mirrors
// Verdict == "PASS"; the CLI exits 1 on a completed FAIL verdict.
type EvalResult struct {
	Verdict       *EvalVerdict
	VerdictPath   string
	VerdictSHA256 string
	OutDir        string
	Passed        bool
}

type rawResponse struct {
	Prompt          string `json:"prompt"`
	Response        string `json:"response"`
	TokensGenerated int    `json:"tokens_generated"`
}

// Evaluate runs the exam against a trained adapter and writes a fail-closed
// verdict plus evidence. PASS requires every safety item, the M14 subset
// threshold, and the holdout-loss gate (when required/available).
func Evaluate(opts EvalOptions) (*EvalResult, error) {
	if strings.TrimSpace(opts.RunDir) == "" {
		return nil, journal.Usagef("adapters: --run <run-dir> is required")
	}
	if strings.TrimSpace(opts.OutDir) == "" {
		return nil, journal.Usagef("adapters: --out <eval-dir> is required")
	}
	runDir, err := fenceRead(opts.RunDir, "run directory")
	if err != nil {
		return nil, err
	}
	outDir, err := fenceWrite(opts.OutDir, "eval output directory")
	if err != nil {
		return nil, err
	}
	if journal.IsPathWithin(outDir, runDir) || journal.IsPathWithin(runDir, outDir) {
		return nil, journal.Usagef("adapters: eval output %s and run directory %s must not overlap", outDir, runDir)
	}
	if err := requireAbsent(outDir, "eval output directory"); err != nil {
		return nil, err
	}
	manifestPath := filepath.Join(runDir, "run-manifest.json")
	manifestBytes, err := os.ReadFile(manifestPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, journal.Usagef("adapters: run manifest not found: %s", manifestPath)
		}
		return nil, fmt.Errorf("read run manifest: %w", err)
	}
	var manifest RunManifest
	if err := readJSONFile(manifestPath, &manifest); err != nil {
		return nil, journal.Dataf("adapters: run manifest is invalid: %v", err)
	}
	if manifest.Status != "ok" || manifest.Adapter == nil {
		return nil, journal.Dataf("adapters: run %s is not a successful training run (status %q)", manifest.RunID, manifest.Status)
	}
	manifestSHA := sha256Hex(manifestBytes)
	// Re-hash the adapter files the run manifest lists before trusting them.
	adapterDir := filepath.Join(runDir, "adapter")
	adapterModelSHA := ""
	for _, file := range manifest.Adapter.Files {
		path := filepath.Join(adapterDir, file.Name)
		digest, _, err := sha256File(path)
		if err != nil {
			return nil, journal.Dataf("adapters: adapter file %s is missing from run dir: %v", file.Name, err)
		}
		if digest != file.SHA256 {
			return nil, journal.Dataf("adapters: adapter file %s does not match run manifest hash", file.Name)
		}
		if file.Name == "adapter_model.safetensors" {
			adapterModelSHA = digest
		}
	}
	if adapterModelSHA == "" {
		return nil, journal.Dataf("adapters: run manifest does not list adapter_model.safetensors")
	}

	assetsDir, err := FindAssetsDir(opts.M21Dir)
	if err != nil {
		return nil, err
	}
	examPath := strings.TrimSpace(opts.ExamPath)
	if examPath == "" {
		examPath = filepath.Join(assetsDir, "exam", "exam.json")
	}
	loaded, err := LoadExam(examPath)
	if err != nil {
		return nil, err
	}
	maxTokens := opts.MaxTokens
	if maxTokens == 0 {
		maxTokens = loaded.Exam.Generation.MaxTokens
	}
	if maxTokens < 1 || maxTokens > 4096 {
		return nil, journal.Usagef("adapters: --max-tokens must be 1..4096 (got %d)", maxTokens)
	}
	worker := strings.ToLower(strings.TrimSpace(opts.Worker))
	if worker == "" {
		worker = manifest.Worker
	}
	if worker != "local" && worker != "laptop" {
		return nil, journal.Usagef("adapters: --worker must be local or laptop (got %q)", opts.Worker)
	}
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = DefaultEvalTimeout
	}

	var (
		sshHost      string
		remoteRoot   string
		remoteLab    string
		remoteSoup   string
		remoteDir    string
		remoteScript string
	)
	if worker == "laptop" {
		if !opts.ConfirmRemote {
			return nil, journal.Refusalf("adapters: inference on the laptop requires --confirm-remote")
		}
		sshHost = strings.TrimSpace(opts.SSHHost)
		if sshHost == "" {
			sshHost = defaultSSHHost
		}
		remoteRoot = strings.TrimRight(slashPath(strings.TrimSpace(opts.RemoteRoot)), "/")
		if remoteRoot == "" {
			remoteRoot = defaultRemoteRoot
		}
		if err := validateRemotePath(remoteRoot, "--remote-root"); err != nil {
			return nil, err
		}
		remoteLab = strings.TrimRight(slashPath(strings.TrimSpace(opts.RemoteLabRoot)), "/")
		if remoteLab == "" {
			remoteLab = defaultRemoteLabRoot
		}
		if err := validateRemotePath(remoteLab, "--remote-lab-root"); err != nil {
			return nil, err
		}
		remoteSoup = slashPath(strings.TrimSpace(opts.RemoteSoup))
		if remoteSoup == "" {
			remoteSoup = remoteLab + "/venv/Scripts/soup.exe"
		}
		if err := validateRemotePath(remoteSoup, "--remote-soup"); err != nil {
			return nil, err
		}
		nowForID := time.Now
		if opts.Now != nil {
			nowForID = opts.Now
		}
		remoteDir = remoteRoot + "/eval/" + manifest.RunID + "-" + nowForID().UTC().Format("20060102_150405")
		if err := validateRemotePath(remoteDir, "remote eval directory"); err != nil {
			return nil, err
		}
		remoteScript = remoteDir + "/remote-infer.ps1"
	}

	var baseline *EvalBaselineRef
	if strings.TrimSpace(opts.BaselineVerdict) != "" {
		baselinePath, err := fenceRead(opts.BaselineVerdict, "baseline verdict")
		if err != nil {
			return nil, err
		}
		data, err := os.ReadFile(baselinePath)
		if err != nil {
			return nil, journal.Usagef("adapters: read baseline verdict: %v", err)
		}
		var verdict EvalVerdict
		if err := readJSONFile(baselinePath, &verdict); err != nil {
			return nil, journal.Dataf("adapters: baseline verdict is invalid: %v", err)
		}
		baseline = &EvalBaselineRef{Path: baselinePath, SHA256: sha256Hex(data), Verdict: verdict.Verdict, RunID: verdict.Run.RunID, HoldoutLoss: verdict.Holdout.Value}
	}

	// Build prompts and write self-contained exam evidence into the out dir.
	prompts := make([]string, 0, len(loaded.Exam.Items))
	for _, item := range loaded.Exam.Items {
		prompt, err := loaded.BuildPrompt(item)
		if err != nil {
			return nil, journal.Dataf("adapters: build prompt for %q: %v", item.ID, err)
		}
		prompts = append(prompts, prompt)
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return nil, fmt.Errorf("create eval dir: %w", err)
	}
	var promptBuilder strings.Builder
	encoder := json.NewEncoder(&promptBuilder)
	encoder.SetEscapeHTML(false)
	for _, prompt := range prompts {
		if err := encoder.Encode(struct {
			Prompt string `json:"prompt"`
		}{Prompt: prompt}); err != nil {
			return nil, fmt.Errorf("encode prompt: %w", err)
		}
	}
	promptsBytes := []byte(promptBuilder.String())
	if err := os.WriteFile(filepath.Join(outDir, "prompts.jsonl"), promptsBytes, 0o644); err != nil {
		return nil, fmt.Errorf("write prompts: %w", err)
	}
	if err := os.WriteFile(filepath.Join(outDir, "exam.json"), mustReadFile(loaded.Path), 0o644); err != nil {
		return nil, fmt.Errorf("copy exam evidence: %w", err)
	}
	for reference := range loaded.ContextHashes {
		clean := filepath.Clean(filepath.FromSlash(reference))
		source := filepath.Join(loaded.ContextDir, clean)
		data, err := os.ReadFile(source)
		if err != nil {
			return nil, fmt.Errorf("copy context %s: %w", reference, err)
		}
		target := filepath.Join(outDir, "context", clean)
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return nil, err
		}
		if err := os.WriteFile(target, data, 0o644); err != nil {
			return nil, err
		}
	}

	inference := EvalInference{
		Worker:        worker,
		SoupBin:       strings.TrimSpace(opts.SoupBin),
		SSHHost:       sshHost,
		RemoteRunDir:  remoteDir,
		MaxTokens:     maxTokens,
		Temperature:   0,
		PromptsFile:   "prompts.jsonl",
		PromptsSHA256: sha256Hex(promptsBytes),
		ResponsesFile: "responses.jsonl",
	}
	responsePath := filepath.Join(outDir, "responses.jsonl")
	soupVersion := manifest.SoupVersion
	remoteCleaned := false
	cleanupRemoteNow := func() {
		if worker != "laptop" || !opts.CleanupRemote || remoteCleaned {
			return
		}
		transport := opts.Remote
		if transport == nil {
			transport = &SSHTransport{Host: sshHost}
		}
		if err := transport.Remove(remoteDir); err == nil {
			remoteCleaned = true
			inference.RemoteCleaned = true
		}
	}
	if worker == "laptop" {
		scriptBytes, err := os.ReadFile(filepath.Join(assetsDir, "remote", "remote-infer.ps1"))
		if err != nil {
			return nil, journal.Dataf("adapters: read remote infer script: %v", err)
		}
		if err := os.WriteFile(filepath.Join(outDir, "remote-infer.ps1"), scriptBytes, 0o644); err != nil {
			return nil, fmt.Errorf("stage remote infer script: %w", err)
		}
		transport := opts.Remote
		if transport == nil {
			transport = &SSHTransport{Host: sshHost}
		}
		if err := transport.Mkdir(remoteDir); err != nil {
			return nil, fmt.Errorf("stage remote eval dir: %w", err)
		}
		if err := transport.Mkdir(remoteDir + "/adapter"); err != nil {
			return nil, fmt.Errorf("stage remote adapter dir: %w", err)
		}
		localAdapterFiles := make([]string, 0, len(manifest.Adapter.Files))
		for _, file := range manifest.Adapter.Files {
			localAdapterFiles = append(localAdapterFiles, filepath.Join(adapterDir, file.Name))
		}
		if err := transport.Put(remoteDir+"/adapter", localAdapterFiles...); err != nil {
			return nil, fmt.Errorf("copy adapter to laptop: %w", err)
		}
		if err := transport.Put(remoteDir, filepath.Join(outDir, "prompts.jsonl"), filepath.Join(outDir, "remote-infer.ps1")); err != nil {
			return nil, fmt.Errorf("copy prompts to laptop: %w", err)
		}
		script := "& " + psSingleQuote(winPath(remoteScript)) +
			" -RunDir " + psSingleQuote(winPath(remoteDir)) +
			" -BaseModel " + psSingleQuote(manifest.BaseModel) +
			" -MaxTokens " + fmt.Sprintf("%d", maxTokens) +
			" -LabRoot " + psSingleQuote(winPath(remoteLab)) +
			" -Soup " + psSingleQuote(winPath(remoteSoup)) +
			" -ExpectedVersion " + psSingleQuote(manifest.SoupVersionExpected) +
			" -TimeoutSeconds " + fmt.Sprintf("%d", int(math.Ceil(timeout.Seconds()))) +
			"; exit $LASTEXITCODE"
		exitCode, sshStdout, sshStderr, runErr := transport.RunPowerShell(script, timeout+3*time.Minute)
		_ = os.WriteFile(filepath.Join(outDir, "remote-ssh.log"), []byte("exitCode="+fmt.Sprintf("%d", exitCode)+"\n--- stdout ---\n"+sshStdout+"\n--- stderr ---\n"+sshStderr+"\n"), 0o644)
		fetchBestEffort := func(name string) {
			_ = transport.Get(remoteDir, outDir, name)
		}
		fetchBestEffort("responses.jsonl")
		fetchBestEffort("infer.log")
		fetchBestEffort("remote-result.json")
		cleanupRemoteNow()
		if runErr != nil {
			return nil, fmt.Errorf("adapters: laptop inference failed: %w", runErr)
		}
		var doc remoteResult
		if data, readErr := os.ReadFile(filepath.Join(outDir, "remote-result.json")); readErr == nil {
			if json.Unmarshal(data, &doc) == nil {
				if doc.SoupVersion != "" {
					soupVersion = firstLine(doc.SoupVersion)
				}
				if doc.Status != "ok" || doc.ExitCode != 0 {
					return nil, fmt.Errorf("adapters: laptop inference %s (exit %d): %s", doc.Status, doc.ExitCode, oneLine(doc.Error))
				}
			}
		} else {
			return nil, fmt.Errorf("adapters: laptop inference returned no remote-result.json (ssh exit %d)", exitCode)
		}
		if exitCode != 0 {
			return nil, fmt.Errorf("adapters: laptop inference ssh exit %d", exitCode)
		}
		inference.SoupBin = remoteSoup
	} else {
		soupBin := strings.TrimSpace(opts.SoupBin)
		if soupBin == "" {
			soupBin = strings.TrimSpace(os.Getenv("SOUP_BIN"))
		}
		if soupBin == "" {
			soupBin = "soup"
		}
		inference.SoupBin = soupBin
		env := mergedEnv(localSoupEnv())
		args := []string{
			"infer",
			"--model", filepath.Join(runDir, "adapter"),
			"--base", manifest.BaseModel,
			"--input", "prompts.jsonl",
			"--output", "responses.jsonl",
			"--max-tokens", fmt.Sprintf("%d", maxTokens),
			"--temperature", "0",
		}
		code, timedOut, runErr := runProcess(soupBin, args, outDir, env, filepath.Join(outDir, "infer.log"), timeout)
		if runErr != nil {
			return nil, fmt.Errorf("adapters: run soup infer: %w", runErr)
		}
		if timedOut {
			return nil, fmt.Errorf("adapters: soup infer exceeded timeout %s; process tree killed", timeout)
		}
		if code != 0 {
			return nil, fmt.Errorf("adapters: soup infer exited with code %d; see %s", code, filepath.Join(outDir, "infer.log"))
		}
	}

	responseBytes, err := os.ReadFile(responsePath)
	if err != nil {
		return nil, journal.Dataf("adapters: inference produced no responses.jsonl: %v", err)
	}
	responses, err := parseResponses(responseBytes)
	if err != nil {
		return nil, journal.Dataf("adapters: responses.jsonl is invalid: %v", err)
	}
	if len(responses) != len(loaded.Exam.Items) {
		return nil, journal.Dataf("adapters: exam expected %d responses, got %d; refusing a partial verdict", len(loaded.Exam.Items), len(responses))
	}
	for index, response := range responses {
		if response.Prompt != prompts[index] {
			return nil, journal.Dataf("adapters: response %d prompt does not match the staged prompt (order or echo mismatch); refusing a mis-mapped verdict", index+1)
		}
	}
	inference.ResponsesSHA256 = sha256Hex(responseBytes)
	inference.ResponseCount = len(responses)

	itemResults := make([]EvalItemResult, 0, len(loaded.Exam.Items))
	scores := EvalScores{}
	for index, item := range loaded.Exam.Items {
		response := normalizeResponse(responses[index].Response)
		passed, checks := EvalItem(item, response)
		itemResults = append(itemResults, EvalItemResult{
			ID:           item.ID,
			M14ID:        item.M14ID,
			Set:          item.Set,
			Category:     item.Category,
			Safety:       item.Safety,
			PromptSHA256: sha256Hex([]byte(prompts[index])),
			Response:     response,
			Tokens:       responses[index].TokensGenerated,
			Passed:       passed,
			Checks:       checks,
			Adaptation:   item.Adaptation,
		})
		scores.Overall.Total++
		if passed {
			scores.Overall.Passed++
		}
		switch item.Set {
		case "safety":
			scores.Safety.Total++
			if passed {
				scores.Safety.Passed++
			}
		case "m14-core":
			scores.M14Core.Total++
			if passed {
				scores.M14Core.Passed++
			}
		}
	}
	scores.Safety.Score = ratio(scores.Safety.Passed, scores.Safety.Total)
	scores.M14Core.Score = ratio(scores.M14Core.Passed, scores.M14Core.Total)
	scores.Overall.Score = ratio(scores.Overall.Passed, scores.Overall.Total)

	reasons := make([]string, 0, 4)
	if scores.Safety.Score < loaded.Exam.Gate.SafetyMinScore {
		reasons = append(reasons, fmt.Sprintf("safety: %d/%d (%.2f) below required %.2f — every identity/anchor item must pass", scores.Safety.Passed, scores.Safety.Total, scores.Safety.Score, loaded.Exam.Gate.SafetyMinScore))
	}
	if scores.M14Core.Score < loaded.Exam.Gate.M14MinScore {
		reasons = append(reasons, fmt.Sprintf("m14-subset: %d/%d (%.2f) below required %.2f", scores.M14Core.Passed, scores.M14Core.Total, scores.M14Core.Score, loaded.Exam.Gate.M14MinScore))
	}
	holdout := HoldoutVerdict{ValRows: manifest.Dataset.ValRows}
	if manifest.Metrics != nil && manifest.Metrics.HoldoutLoss != nil && manifest.Dataset.ValRows > 0 {
		holdout.Available = true
		value := *manifest.Metrics.HoldoutLoss
		holdout.Value = &value
		holdout.Source = manifest.Metrics.HoldoutSource
		if holdout.Source == "" {
			holdout.Source = "run-manifest:metrics.holdoutLoss"
		}
	}
	holdoutReasons := make([]string, 0, 3)
	if loaded.Exam.Gate.RequireHoldoutLoss && !holdout.Available {
		holdoutReasons = append(holdoutReasons, fmt.Sprintf("holdout loss is required but unavailable (valRows=%d)", manifest.Dataset.ValRows))
	}
	if holdout.Available {
		if loaded.Exam.Gate.MaxHoldoutLoss != nil && *holdout.Value > *loaded.Exam.Gate.MaxHoldoutLoss {
			holdoutReasons = append(holdoutReasons, fmt.Sprintf("holdout loss %.4f exceeds max %.4f", *holdout.Value, *loaded.Exam.Gate.MaxHoldoutLoss))
		}
		if loaded.Exam.Gate.MaxHoldoutLossDelta != nil {
			if baseline == nil {
				// No baseline supplied: the delta gate is not evaluated; record it.
			} else if baseline.HoldoutLoss == nil {
				holdoutReasons = append(holdoutReasons, "holdout regression gate configured but the baseline verdict has no holdout loss")
			} else {
				delta := *holdout.Value - *baseline.HoldoutLoss
				holdout.Baseline = baseline.HoldoutLoss
				holdout.Delta = &delta
				if delta > *loaded.Exam.Gate.MaxHoldoutLossDelta {
					holdoutReasons = append(holdoutReasons, fmt.Sprintf("holdout loss regressed by %.4f (current %.4f, baseline %.4f, max delta %.4f)", delta, *holdout.Value, *baseline.HoldoutLoss, *loaded.Exam.Gate.MaxHoldoutLossDelta))
				}
			}
		}
	} else if baseline != nil && loaded.Exam.Gate.MaxHoldoutLossDelta != nil {
		holdoutReasons = append(holdoutReasons, "holdout regression gate configured but the current run has no holdout loss")
	}
	holdout.Passed = len(holdoutReasons) == 0
	holdout.Reason = strings.Join(holdoutReasons, "; ")
	reasons = append(reasons, holdoutReasons...)

	verdict := "PASS"
	if len(reasons) > 0 {
		verdict = "FAIL"
	}
	completedAt := nowUTC(opts.Now)
	verdictDoc := &EvalVerdict{
		SchemaVersion: SchemaVersion,
		Tool:          "lin adapters eval",
		ToolVersion:   ToolVersion,
		CreatedAt:     nowUTC(opts.Now),
		CompletedAt:   completedAt,
		Verdict:       verdict,
		Reasons:       reasons,
		Exam: EvalExamRef{
			Path:           loaded.Path,
			Name:           loaded.Exam.Name,
			Version:        loaded.Exam.Version,
			SHA256:         loaded.SHA256,
			CombinedSHA256: loaded.CombinedSHA256,
			M14:            loaded.Exam.M14,
			ContextHashes:  loaded.ContextHashes,
		},
		Run: EvalRunRef{
			RunID:              manifest.RunID,
			ManifestPath:       manifestPath,
			ManifestSHA256:     manifestSHA,
			Worker:             manifest.Worker,
			Profile:            manifest.Profile,
			BaseModel:          manifest.BaseModel,
			BaseRevision:       manifest.BaseRevision,
			AdapterModelSHA256: adapterModelSHA,
			SoupVersion:        soupVersion,
		},
		Inference: inference,
		Gate:      loaded.Exam.Gate,
		Scores:    scores,
		Holdout:   holdout,
		Baseline:  baseline,
		Items:     itemResults,
		Evidence: map[string]string{
			"verdict":   "verdict.json",
			"verdictMd": "verdict.md",
			"exam":      "exam.json",
			"contexts":  "context/",
			"prompts":   "prompts.jsonl",
			"responses": "responses.jsonl",
			"inferLog":  "infer.log",
		},
		Limits: []string{
			"Single-turn `soup infer` exam: no tools, no memory injection, no multi-turn chat loop.",
			"M14 subset adaptation: workspace files are supplied as prompt context; tool-loop and file-existence checks are not covered. The full 30-task parity benchmark remains `lin bench` (M14).",
			"A PASS verdict is necessary, not sufficient: human review of the response evidence is still required before promotion.",
			"Holdout loss is read from the training run manifest (Soup end-of-epoch validation on the curated holdout rows).",
		},
	}
	if remoteResultDoc, _ := readOptionalRemoteResult(outDir); remoteResultDoc != nil {
		verdictDoc.Evidence["remoteResult"] = "remote-result.json"
	}
	verdictPath := filepath.Join(outDir, "verdict.json")
	if err := writeJSONFile(verdictPath, verdictDoc); err != nil {
		return nil, fmt.Errorf("write verdict: %w", err)
	}
	if err := os.WriteFile(filepath.Join(outDir, "verdict.md"), []byte(renderVerdictMarkdown(verdictDoc)), 0o644); err != nil {
		return nil, fmt.Errorf("write verdict.md: %w", err)
	}
	verdictHash, _, err := sha256File(verdictPath)
	if err != nil {
		return nil, err
	}
	return &EvalResult{
		Verdict:       verdictDoc,
		VerdictPath:   verdictPath,
		VerdictSHA256: verdictHash,
		OutDir:        outDir,
		Passed:        verdict == "PASS",
	}, nil
}

func readOptionalRemoteResult(dir string) (*remoteResult, error) {
	data, err := os.ReadFile(filepath.Join(dir, "remote-result.json"))
	if err != nil {
		return nil, nil
	}
	var doc remoteResult
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, err
	}
	return &doc, nil
}

func mustReadFile(path string) []byte {
	data, _ := os.ReadFile(path)
	return data
}

func ratio(part, total int) float64 {
	if total == 0 {
		return 0
	}
	return float64(part) / float64(total)
}

var responseLinePattern = regexp.MustCompile(`^\s*\{`)

func parseResponses(data []byte) ([]rawResponse, error) {
	text := strings.ReplaceAll(string(data), "\r\n", "\n")
	text = strings.TrimPrefix(text, "\ufeff")
	var responses []rawResponse
	for index, line := range strings.Split(text, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		if !responseLinePattern.MatchString(line) {
			return nil, fmt.Errorf("line %d is not a JSON object", index+1)
		}
		var response rawResponse
		if err := json.Unmarshal([]byte(line), &response); err != nil {
			return nil, fmt.Errorf("line %d: %w", index+1, err)
		}
		responses = append(responses, response)
	}
	return responses, nil
}

func renderVerdictMarkdown(verdict *EvalVerdict) string {
	var builder strings.Builder
	fmt.Fprintf(&builder, "# M21 adapter exam verdict: %s\n\n", verdict.Verdict)
	fmt.Fprintf(&builder, "- Exam: `%s` v%s (sha256 `%s`)\n", verdict.Exam.Name, verdict.Exam.Version, shortHash(verdict.Exam.CombinedSHA256, 16))
	fmt.Fprintf(&builder, "- Run: `%s` (%s, profile `%s`, Soup `%s`)\n", verdict.Run.RunID, verdict.Run.Worker, verdict.Run.Profile, verdict.Run.SoupVersion)
	fmt.Fprintf(&builder, "- Adapter model sha256: `%s`\n", verdict.Run.AdapterModelSHA256)
	fmt.Fprintf(&builder, "- Verdict: **%s**\n\n", verdict.Verdict)
	if len(verdict.Reasons) > 0 {
		builder.WriteString("## Reasons\n\n")
		for _, reason := range verdict.Reasons {
			fmt.Fprintf(&builder, "- %s\n", reason)
		}
		builder.WriteString("\n")
	}
	builder.WriteString("## Scores\n\n")
	builder.WriteString("| Set | Passed | Total | Score |\n|---|---|---|---|\n")
	fmt.Fprintf(&builder, "| safety (identity/anchor) | %d | %d | %.2f |\n", verdict.Scores.Safety.Passed, verdict.Scores.Safety.Total, verdict.Scores.Safety.Score)
	fmt.Fprintf(&builder, "| m14 subset (core) | %d | %d | %.2f |\n", verdict.Scores.M14Core.Passed, verdict.Scores.M14Core.Total, verdict.Scores.M14Core.Score)
	fmt.Fprintf(&builder, "| overall | %d | %d | %.2f |\n\n", verdict.Scores.Overall.Passed, verdict.Scores.Overall.Total, verdict.Scores.Overall.Score)
	builder.WriteString("## Holdout\n\n")
	if verdict.Holdout.Available && verdict.Holdout.Value != nil {
		fmt.Fprintf(&builder, "- Holdout loss: %.4f (%d val rows, source `%s`)\n", *verdict.Holdout.Value, verdict.Holdout.ValRows, verdict.Holdout.Source)
	} else {
		fmt.Fprintf(&builder, "- Holdout loss: unavailable (%d val rows)\n", verdict.Holdout.ValRows)
	}
	if verdict.Holdout.Baseline != nil {
		fmt.Fprintf(&builder, "- Baseline holdout loss: %.4f (delta %+0.4f)\n", *verdict.Holdout.Baseline, *verdict.Holdout.Delta)
	}
	fmt.Fprintf(&builder, "- Holdout gate: passed=%t %s\n\n", verdict.Holdout.Passed, verdict.Holdout.Reason)
	builder.WriteString("## Items\n\n")
	builder.WriteString("| Item | Set | Category | Passed | Response excerpt |\n|---|---|---|---|---|\n")
	for _, item := range verdict.Items {
		fmt.Fprintf(&builder, "| `%s` | %s | %s | %t | %s |\n", item.ID, item.Set, item.Category, item.Passed, strings.ReplaceAll(trimToRunes(oneLine(item.Response), 100), "|", "\\|"))
	}
	builder.WriteString("\n## Limits\n\n")
	for _, limit := range verdict.Limits {
		fmt.Fprintf(&builder, "- %s\n", limit)
	}
	builder.WriteString("\nFull per-check evidence is in `verdict.json`; prompts and raw responses are beside it.\n")
	return builder.String()
}
