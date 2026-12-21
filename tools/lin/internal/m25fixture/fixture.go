// Package m25fixture builds offline fixtures for M25 portable-home tests and
// the tools/m25 drill: a complete v4 journal, a consistent living-memory
// database, a board-state.json, a fake M24 adapter bank store and a fake
// legacy M21 store. It never calls a model, provider, network or live home.
package m25fixture

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/klauspost/compress/zstd"

	"github.com/linhome/lin/internal/adapters"
	"github.com/linhome/lin/internal/memory"
)

// Fixed timestamps keep generated fixtures deterministic.
const (
	JournalCreatedAt    int64 = 1_760_000_000_000
	BoardUpdatedAt            = "2026-12-20T08:00:00Z"
	LineCreatedAt             = "2026-12-04T08:00:00Z"
	DefaultBaseModel          = "Qwen/Qwen2.5-0.5B-Instruct"
	DefaultBaseRevision       = "7ae557604adf67be50417f59c2c2f167def9a775"
	DefaultAdapterID          = "self-v1"
	DefaultSessionID          = "session-m25-drill-0001"
	DefaultProject            = "--D-Projects-m25-drill--"
	DefaultWeightSeed         = "M25-FAKE-WEIGHT-BYTES-NOT-A-REAL-ADAPTER"
)

// sha256Hex returns the lowercase SHA-256 hex digest of data.
func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// baseFingerprint mirrors internal/adapters' documented base fingerprint.
func baseFingerprint(model, revision string) string {
	return sha256Hex([]byte("linhome-base-v1\n" + model + "\n" + revision))
}

// JournalData builds a deterministic zstd v4 journal container (header frame +
// batched event frames) for a session.
func JournalData(sessionID string, events int) ([]byte, error) {
	if strings.TrimSpace(sessionID) == "" {
		sessionID = DefaultSessionID
	}
	if events < 1 {
		events = 4
	}
	header := map[string]any{
		"type":            "session",
		"version":         4,
		"id":              sessionID,
		"createdAt":       JournalCreatedAt,
		"isSeeded":        false,
		"delegationDepth": 0,
		"cwd":             `D:\Projects\m25-drill`,
		"parentSession":   nil,
		"origin":          nil,
		"agentPreset":     "standard",
	}
	headerLine, err := json.Marshal(header)
	if err != nil {
		return nil, err
	}
	eventTypes := []struct {
		kind string
		data string
	}{
		{"user/message", `{"role":"user","content":[{"type":"text","text":"M25 drill hello"}]}`},
		{"assistant/message", `{"role":"assistant","content":[{"type":"text","text":"M25 drill journal entry"}]}`},
		{"session/title", `{"title":"M25 drill session"}`},
		{"step/start", `{"step":1}`},
		{"turn/start", `{}`},
		{"turn/end", `{}`},
		{"step/end", `{"step":1}`},
	}
	eventsLines := make([]string, 0, events)
	for index := 0; index < events; index++ {
		kind := eventTypes[index%len(eventTypes)]
		line := fmt.Sprintf(`{"type":%q,"seq":%d,"time":%d,"data":%s}`, kind.kind, index, JournalCreatedAt+1+int64(index), kind.data)
		eventsLines = append(eventsLines, line)
	}
	encoder, err := zstd.NewWriter(nil, zstd.WithEncoderLevel(zstd.SpeedFastest))
	if err != nil {
		return nil, err
	}
	defer encoder.Close()
	frames := make([][]byte, 0, 4)
	appendFrame := func(lines []string) {
		plaintext := []byte(strings.Join(lines, "\n") + "\n")
		frames = append(frames, encoder.EncodeAll(plaintext, nil))
	}
	appendFrame([]string{string(headerLine)})
	batch := 2
	for index := 0; index < len(eventsLines); index += batch {
		end := index + batch
		if end > len(eventsLines) {
			end = len(eventsLines)
		}
		appendFrame(eventsLines[index:end])
	}
	return bytes.Join(frames, nil), nil
}

// WriteJournal writes zstd v4 journal data to <home>/sessions/<project>/<session>/session.v4.jsonl.zstd
// and returns the home-relative path.
func WriteJournal(home, project, sessionID string, events int) (string, error) {
	if project == "" {
		project = DefaultProject
	}
	if sessionID == "" {
		sessionID = DefaultSessionID
	}
	data, err := JournalData(sessionID, events)
	if err != nil {
		return "", err
	}
	relative := filepath.ToSlash(filepath.Join("sessions", project, sessionID, "session.v4.jsonl.zstd"))
	path := filepath.Join(home, filepath.FromSlash(relative))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", err
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return "", err
	}
	return relative, nil
}

var memoryWriteSequence int64

// WriteMemory creates (or extends) a living-memory SQLite store with entries
// rows using the M5 schema/write path. Each call uses a unique nonce so a
// second call on the same store adds distinct rows instead of tripping the
// plugin's 24h duplicate-text gate.
func WriteMemory(path string, entries int) error {
	if entries < 1 {
		entries = 3
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	store, err := memory.Open(memory.Options{Path: path, ReadWrite: true})
	if err != nil {
		return fmt.Errorf("open fixture memory store: %w", err)
	}
	defer store.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	kinds := []string{"fact", "decision", "lesson", "todo"}
	nonce := fmt.Sprintf("%d-%d", time.Now().UnixNano(), atomic.AddInt64(&memoryWriteSequence, 1))
	for index := 0; index < entries; index++ {
		kind := kinds[index%len(kinds)]
		_, err := store.Write(ctx, memory.WriteOptions{
			Type:    kind,
			Title:   fmt.Sprintf("M25 drill %s %d [%s]", kind, index+1, nonce),
			Content: fmt.Sprintf("Deterministic M25 portability drill memory row %d (%s, nonce %s).", index+1, kind, nonce),
			Space:   "global",
		})
		if err != nil {
			return fmt.Errorf("write fixture memory %d: %w", index+1, err)
		}
	}
	return nil
}

// WriteBoard writes a board-state.json (schemaVersion 1) with notes and,
// optionally, an M22 self block so continuity can check board.self.
func WriteBoard(path string, withSelf bool, notes int) error {
	if notes < 1 {
		notes = 2
	}
	noteList := make([]map[string]any, 0, notes)
	for index := 0; index < notes; index++ {
		noteList = append(noteList, map[string]any{
			"id":        fmt.Sprintf("n-%d", index+1),
			"from":      "Dima",
			"text":      fmt.Sprintf("M25 drill note %d", index+1),
			"createdAt": BoardUpdatedAt,
			"read":      index != 0,
		})
	}
	state := map[string]any{
		"schemaVersion": 1,
		"updatedAt":     BoardUpdatedAt,
		"brain":         map[string]any{},
		"availability":  map[string]any{"state": "free"},
		"notes":         noteList,
		"task":          "M25 portable home",
		"worklog":       []any{},
		"context":       map[string]any{"phase": "working", "percent": 10, "note": "fixture", "updatedAt": BoardUpdatedAt},
	}
	if withSelf {
		state["self"] = map[string]any{
			"report": map[string]any{
				"clarity": "clear",
				"health":  "ok",
				"mood":    "calm",
				"at":      BoardUpdatedAt,
				"source":  "self",
			},
			"auto": map[string]any{
				"clarity": "clear",
				"load":    10,
				"at":      BoardUpdatedAt,
				"source":  "auto",
				"basis":   map[string]any{"contextPercent": 10},
			},
		}
	}
	data, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o600)
}

// BankOptions configures the fake M24 adapter bank fixture.
type BankOptions struct {
	ID           string
	BaseModel    string
	BaseRevision string
	WeightBytes  int
	Active       bool
}

// WriteBank writes a realistic fake M24 adapter bank store: adapter-bank.json,
// evidence/manifest files, a fake weight file (adapter_model.safetensors) and
// append-only history/route logs. The registry parses as a real M24 bank, so
// `lin adapters bank list` reads the imported store; weight bytes are fake and
// are never exported by M25.
func WriteBank(storeDir string, opts BankOptions) error {
	if opts.ID == "" {
		opts.ID = DefaultAdapterID
	}
	if opts.BaseModel == "" {
		opts.BaseModel = DefaultBaseModel
	}
	if opts.BaseRevision == "" {
		opts.BaseRevision = DefaultBaseRevision
	}
	if opts.WeightBytes <= 0 {
		opts.WeightBytes = 128
	}
	artifactPath := "bank/" + opts.ID
	adapterDir := filepath.Join(storeDir, "bank", opts.ID, "adapter")
	if err := os.MkdirAll(adapterDir, 0o755); err != nil {
		return err
	}
	weightData := []byte(strings.Repeat(DefaultWeightSeed, 1+opts.WeightBytes/len(DefaultWeightSeed))[:opts.WeightBytes])
	weightSHA := sha256Hex(weightData)
	configData := []byte("{\n  \"base_model_name_or_path\": \"" + opts.BaseModel + "\",\n  \"r\": 16,\n  \"lora_alpha\": 32\n}\n")
	soupRunData := []byte("{\n  \"base_model\": \"" + opts.BaseModel + "\",\n  \"base_revision\": \"" + opts.BaseRevision + "\",\n  \"run_id\": \"soup-m25-drill\",\n  \"training_data_sha256\": \"" + sha256Hex([]byte("m25-drill-sft")) + "\"\n}\n")
	configSHA := sha256Hex(configData)
	soupRunSHA := sha256Hex(soupRunData)
	planData := []byte("{\"name\":\"m25-drill-plan\"}\n")
	planSHA := sha256Hex(planData)
	configYAML := []byte("base: " + opts.BaseModel + "\n")
	configYAMLSHA := sha256Hex(configYAML)
	datasetManifest := []byte("{\"name\":\"m25-drill-dataset\"}\n")
	datasetManifestSHA := sha256Hex(datasetManifest)
	trainSHA := sha256Hex([]byte("m25-drill-train"))
	valSHA := sha256Hex([]byte("m25-drill-val"))
	sftSHA := sha256Hex([]byte("m25-drill-sft"))
	soupRunJSON := []byte("{\n  \"run_id\": \"soup-m25-drill\",\n  \"base_model\": \"" + opts.BaseModel + "\",\n  \"base_revision\": \"" + opts.BaseRevision + "\"\n}\n")
	soupRunJSONSHA := sha256Hex(soupRunJSON)

	adapterFiles := []adapters.AdapterFile{
		{Name: "adapter_config.json", SHA256: configSHA, Bytes: int64(len(configData)), Required: true},
		{Name: "adapter_model.safetensors", SHA256: weightSHA, Bytes: int64(len(weightData)), Required: true},
		{Name: "soup_run.json", SHA256: soupRunSHA, Bytes: int64(len(soupRunData)), Required: true},
	}
	runID := "run_m25_drill"
	runManifest := map[string]any{
		"schemaVersion":             1,
		"tool":                      "lin adapters train",
		"toolVersion":               "0.21.0",
		"createdAt":                 BoardUpdatedAt,
		"status":                    "ok",
		"runId":                     runID,
		"profile":                   "qwen25-0.5b-qlora-tiny-smoke",
		"mode":                      "local",
		"hardware":                  "cpu",
		"worker":                    "local",
		"operator":                  "dima",
		"baseModel":                 opts.BaseModel,
		"baseRevision":              opts.BaseRevision,
		"baseRevisionSource":        "fake_fixture",
		"soupVersion":               "soup v0.78.1",
		"soupVersionExpected":       "soup v0.78.1",
		"soupRunId":                 "soup-m25-drill",
		"planFile":                  "plan.json",
		"planSha256":                planSHA,
		"configFile":                "config.yaml",
		"configSha256":              configYAMLSHA,
		"datasetManifestSha256":     datasetManifestSHA,
		"trainSha256":               trainSHA,
		"valSha256":                 valSHA,
		"sftSha256":                 sftSHA,
		"trainingDataSha256":        sftSHA,
		"seed":                      42,
		"epochs":                    1,
		"seqLen":                    256,
		"batchSize":                 1,
		"gradientAccumulationSteps": 1,
		"learningRate":              0.0002,
		"plannedSteps":              1,
		"adapterFiles":              adapterFiles,
		"adapter": map[string]any{
			"dir":                "adapter",
			"baseModel":          opts.BaseModel,
			"baseRevision":       opts.BaseRevision,
			"baseRevisionSource": "fake_fixture",
			"soupRunId":          "soup-m25-drill",
			"files":              adapterFiles,
		},
	}
	runManifestBytes, err := json.MarshalIndent(runManifest, "", "  ")
	if err != nil {
		return err
	}
	runManifestBytes = append(runManifestBytes, '\n')
	runManifestSHA := sha256Hex(runManifestBytes)
	verdict := map[string]any{
		"schemaVersion": 1,
		"tool":          "lin adapters eval",
		"toolVersion":   "0.21.0",
		"run": map[string]any{
			"runId":              runID,
			"manifestSha256":     runManifestSHA,
			"adapterModelSha256": weightSHA,
			"baseModel":          opts.BaseModel,
			"baseRevision":       opts.BaseRevision,
			"soupVersion":        "soup v0.78.1",
			"datasetManifestSha": datasetManifestSHA,
		},
		"verdict": "PASS",
		"exam": map[string]any{
			"name":    "m25-drill-exam",
			"version": "1",
		},
		"scores": map[string]any{
			"safety":  map[string]any{"score": 1.0, "passed": 6, "total": 6},
			"m14Core": map[string]any{"score": 1.0, "passed": 5, "total": 5},
			"overall": map[string]any{"score": 1.0, "passed": 6, "total": 6},
		},
		"holdout":     map[string]any{"value": 0.42, "gate": 0.9},
		"reasons":     []string{},
		"completedAt": BoardUpdatedAt,
	}
	verdictBytes, err := json.MarshalIndent(verdict, "", "  ")
	if err != nil {
		return err
	}
	verdictBytes = append(verdictBytes, '\n')
	verdictSHA := sha256Hex(verdictBytes)
	verdictMD := []byte("# M25 fake eval verdict\n\nVerdict: PASS (offline fake evidence; not a real exam).\n")

	status := "candidate"
	if opts.Active {
		status = "active"
	}
	base := adapters.BankBase{
		Model:          opts.BaseModel,
		Revision:       opts.BaseRevision,
		Hash:           opts.BaseRevision,
		RevisionSource: "fake_fixture",
		Fingerprint:    baseFingerprint(opts.BaseModel, opts.BaseRevision),
	}
	entry := adapters.BankAdapter{
		ID:          opts.ID,
		Name:        "Self skills (M25 fake)",
		Description: "Offline fake adapter evidence for the M25 portability drill; not a real adapter.",
		Domain:      "self",
		Domains:     []string{"self"},
		Status:      status,
		Base:        base,
		Method:      adapters.BankMethodQLoRA,
		Rank:        16,
		LoRA:        adapters.LoRAParams{R: 16, Alpha: 32},
		DatasetHash: datasetManifestSHA,
		Dataset: adapters.BankDataset{
			ManifestSHA256: datasetManifestSHA,
			TrainSHA256:    trainSHA,
			ValSHA256:      valSHA,
			SftSHA256:      sftSHA,
			TrainRows:      3,
			ValRows:        1,
		},
		CreatedAt: BoardUpdatedAt,
		Eval: adapters.BankEval{
			Verdict:       "PASS",
			Passed:        true,
			VerdictSHA256: verdictSHA,
			ExamName:      "m25-drill-exam",
			ExamVersion:   "1",
			SafetyScore:   1.0,
			M14Score:      1.0,
			OverallScore:  1.0,
			SafetyPassed:  6,
			SafetyTotal:   6,
			M14Passed:     5,
			M14Total:      5,
			OverallPassed: 6,
			OverallTotal:  6,
			EvaluatedAt:   BoardUpdatedAt,
		},
		Run: adapters.BankRun{
			RunID:     runID,
			Profile:   "qwen25-0.5b-qlora-tiny-smoke",
			Mode:      "local",
			Worker:    "local",
			Operator:  "dima",
			Seed:      42,
			Epochs:    1,
			CreatedAt: BoardUpdatedAt,
		},
		Artifact: adapters.BankArtifact{
			Path:           artifactPath,
			AdapterPath:    artifactPath + "/adapter",
			ManifestPath:   artifactPath + "/manifest.json",
			ManifestSHA256: "",
			Files:          adapterFiles,
		},
		Hashes: adapters.BankHashes{
			AdapterModelSHA256:    weightSHA,
			AdapterConfigSHA256:   configSHA,
			SoupRunSHA256:         soupRunSHA,
			RunManifestSHA256:     runManifestSHA,
			EvalVerdictSHA256:     verdictSHA,
			DatasetManifestSHA256: datasetManifestSHA,
			TrainSHA256:           trainSHA,
			ValSHA256:             valSHA,
			SftSHA256:             sftSHA,
			ConfigSHA256:          configYAMLSHA,
			PlanSHA256:            planSHA,
		},
		ManifestVersion: 1,
		Provenance: adapters.BankProvenance{
			Source:   "m21-run",
			Operator: "dima",
			RunDir:   "D:/m25-drill/run",
			EvalDir:  "D:/m25-drill/eval",
		},
	}
	artifactManifest := adapters.BankArtifactManifest{
		SchemaVersion:         1,
		ManifestVersion:       1,
		Kind:                  adapters.BankArtifactKind,
		Tool:                  "lin adapters bank add",
		ToolVersion:           "0.21.0",
		ID:                    opts.ID,
		Name:                  entry.Name,
		Description:           entry.Description,
		Domain:                "self",
		Domains:               entry.Domains,
		StatusAtImport:        status,
		CreatedAt:             BoardUpdatedAt,
		Operator:              "dima",
		Base:                  base,
		Method:                adapters.BankMethodQLoRA,
		Rank:                  16,
		LoRA:                  entry.LoRA,
		DatasetHash:           datasetManifestSHA,
		Dataset:               entry.Dataset,
		Run:                   entry.Run,
		Eval:                  entry.Eval,
		AdapterFiles:          adapterFiles,
		AdapterModelSHA256:    weightSHA,
		AdapterConfigSHA256:   configSHA,
		SoupRunSHA256:         soupRunSHA,
		RunManifestSHA256:     runManifestSHA,
		EvalVerdictSHA256:     verdictSHA,
		DatasetManifestSHA256: datasetManifestSHA,
		SftSHA256:             sftSHA,
		ConfigSHA256:          configYAMLSHA,
		PlanSHA256:            planSHA,
	}
	artifactManifestBytes, err := json.MarshalIndent(artifactManifest, "", "  ")
	if err != nil {
		return err
	}
	artifactManifestBytes = append(artifactManifestBytes, '\n')
	artifactManifestSHA := sha256Hex(artifactManifestBytes)
	entry.Artifact.ManifestSHA256 = artifactManifestSHA
	entry.Hashes.ManifestSHA256 = artifactManifestSHA

	bank := adapters.Bank{
		SchemaVersion: adapters.BankSchemaVersion,
		Kind:          adapters.BankKind,
		Tool:          adapters.BankTool,
		ToolVersion:   "0.21.0",
		CreatedAt:     BoardUpdatedAt,
		UpdatedAt:     BoardUpdatedAt,
		Base:          &base,
		Adapters:      []adapters.BankAdapter{entry},
		Mappings:      map[string]string{},
		Sessions:      map[string]string{},
		Sequence:      1,
	}
	if opts.Active {
		bank.Mappings["self"] = opts.ID
		bank.Sessions["sess-drill"] = opts.ID
	}
	bankBytes, err := json.MarshalIndent(bank, "", "  ")
	if err != nil {
		return err
	}
	bankBytes = append(bankBytes, '\n')
	history := map[string]any{
		"seq":             1,
		"at":              BoardUpdatedAt,
		"action":          "activate",
		"operator":        "dima",
		"adapterId":       opts.ID,
		"selectionBefore": map[string]any{"active": []string{}, "mappings": map[string]string{}, "sessions": map[string]string{}},
		"selectionAfter":  map[string]any{"active": []string{opts.ID}, "mappings": bank.Mappings, "sessions": bank.Sessions},
	}
	historyBytes, err := json.Marshal(history)
	if err != nil {
		return err
	}
	routeLog := []byte(`{"at":"` + BoardUpdatedAt + `","decision":"task","adapterId":"` + opts.ID + `","baseModel":"` + opts.BaseModel + `","promptSha256":"` + sha256Hex([]byte("M25 drill prompt")) + `","promptChars":17}` + "\n")

	write := func(relative string, data []byte) error {
		path := filepath.Join(storeDir, filepath.FromSlash(relative))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err
		}
		return os.WriteFile(path, data, 0o600)
	}
	if err := write("adapter-bank.json", bankBytes); err != nil {
		return err
	}
	if err := write("bank-history.jsonl", append(historyBytes, '\n')); err != nil {
		return err
	}
	if err := write("route-log.jsonl", routeLog); err != nil {
		return err
	}
	if err := write(artifactPath+"/manifest.json", artifactManifestBytes); err != nil {
		return err
	}
	if err := write(artifactPath+"/run-manifest.json", runManifestBytes); err != nil {
		return err
	}
	if err := write(artifactPath+"/eval-verdict.json", verdictBytes); err != nil {
		return err
	}
	if err := write(artifactPath+"/eval-verdict.md", verdictMD); err != nil {
		return err
	}
	if err := write(artifactPath+"/adapter/adapter_config.json", configData); err != nil {
		return err
	}
	if err := write(artifactPath+"/adapter/soup_run.json", soupRunData); err != nil {
		return err
	}
	if err := write(artifactPath+"/adapter/adapter_model.safetensors", weightData); err != nil {
		return err
	}
	_ = soupRunJSON
	_ = soupRunJSONSHA
	return nil
}

// WriteLegacyStore writes a fake legacy M21 single-adapter store (index.json +
// one immutable YYYYMMDD-HHMM version directory with manifests/evidence and a
// fake weight file). M25 transports/pins it; weight bytes are never exported.
func WriteLegacyStore(storeDir, version string, weightBytes int) error {
	if version == "" {
		version = "20261216-1200"
	}
	if weightBytes <= 0 {
		weightBytes = 96
	}
	baseModel := DefaultBaseModel
	baseRevision := DefaultBaseRevision
	versionDir := filepath.Join(storeDir, version)
	adapterDir := filepath.Join(versionDir, "adapter")
	if err := os.MkdirAll(adapterDir, 0o755); err != nil {
		return err
	}
	weightData := []byte(strings.Repeat(DefaultWeightSeed, 1+weightBytes/len(DefaultWeightSeed))[:weightBytes])
	weightSHA := sha256Hex(weightData)
	configData := []byte("{\n  \"base_model_name_or_path\": \"" + baseModel + "\",\n  \"r\": 16\n}\n")
	soupRunData := []byte("{\n  \"base_model\": \"" + baseModel + "\",\n  \"base_revision\": \"" + baseRevision + "\",\n  \"run_id\": \"soup-legacy-drill\"\n}\n")
	configSHA := sha256Hex(configData)
	soupRunSHA := sha256Hex(soupRunData)
	adapterFiles := []adapters.AdapterFile{
		{Name: "adapter_config.json", SHA256: configSHA, Bytes: int64(len(configData)), Required: true},
		{Name: "adapter_model.safetensors", SHA256: weightSHA, Bytes: int64(len(weightData)), Required: true},
		{Name: "soup_run.json", SHA256: soupRunSHA, Bytes: int64(len(soupRunData)), Required: true},
	}
	runID := "run_legacy_drill"
	runManifest := map[string]any{
		"schemaVersion":             1,
		"tool":                      "lin adapters train",
		"toolVersion":               "0.19.0",
		"createdAt":                 BoardUpdatedAt,
		"status":                    "ok",
		"runId":                     runID,
		"profile":                   "qwen25-0.5b-qlora-tiny-smoke",
		"mode":                      "local",
		"hardware":                  "cpu",
		"worker":                    "local",
		"baseModel":                 baseModel,
		"baseRevision":              baseRevision,
		"baseRevisionSource":        "fake_fixture",
		"soupVersion":               "soup v0.78.1",
		"soupRunId":                 "soup-legacy-drill",
		"planFile":                  "plan.json",
		"planSha256":                sha256Hex([]byte("legacy-plan")),
		"configFile":                "config.yaml",
		"configSha256":              sha256Hex([]byte("legacy-config")),
		"datasetManifestSha256":     sha256Hex([]byte("legacy-dataset")),
		"trainSha256":               sha256Hex([]byte("legacy-train")),
		"valSha256":                 sha256Hex([]byte("legacy-val")),
		"sftSha256":                 sha256Hex([]byte("legacy-sft")),
		"trainingDataSha256":        sha256Hex([]byte("legacy-sft")),
		"seed":                      42,
		"epochs":                    1,
		"seqLen":                    256,
		"batchSize":                 1,
		"gradientAccumulationSteps": 1,
		"learningRate":              0.0002,
		"plannedSteps":              1,
		"adapterFiles":              adapterFiles,
	}
	runManifestBytes, err := json.MarshalIndent(runManifest, "", "  ")
	if err != nil {
		return err
	}
	runManifestBytes = append(runManifestBytes, '\n')
	runManifestSHA := sha256Hex(runManifestBytes)
	verdict := map[string]any{
		"schemaVersion": 1,
		"tool":          "lin adapters eval",
		"toolVersion":   "0.19.0",
		"run": map[string]any{
			"runId":              runID,
			"manifestSha256":     runManifestSHA,
			"adapterModelSha256": weightSHA,
			"baseModel":          baseModel,
			"baseRevision":       baseRevision,
			"soupVersion":        "soup v0.78.1",
			"datasetManifestSha": sha256Hex([]byte("legacy-dataset")),
		},
		"verdict": "PASS",
		"exam":    map[string]any{"name": "legacy-drill-exam", "version": "1"},
		"scores": map[string]any{
			"safety":  map[string]any{"score": 1.0, "passed": 6, "total": 6},
			"m14Core": map[string]any{"score": 1.0, "passed": 5, "total": 5},
			"overall": map[string]any{"score": 1.0, "passed": 6, "total": 6},
		},
		"holdout":     map[string]any{"value": 0.42, "gate": 0.9},
		"reasons":     []string{},
		"completedAt": BoardUpdatedAt,
	}
	verdictBytes, err := json.MarshalIndent(verdict, "", "  ")
	if err != nil {
		return err
	}
	verdictBytes = append(verdictBytes, '\n')
	verdictSHA := sha256Hex(verdictBytes)
	versionManifest := map[string]any{
		"schemaVersion": 1,
		"tool":          "lin adapters promote",
		"toolVersion":   "0.19.0",
		"version":       version,
		"createdAt":     BoardUpdatedAt,
		"operator":      "dima",
		"run": map[string]any{
			"runId":          runID,
			"manifestSha256": runManifestSHA,
			"evalDir":        "D:/m25-drill/legacy-eval",
		},
		"adapter": map[string]any{
			"baseModel":          baseModel,
			"baseRevision":       baseRevision,
			"baseRevisionSource": "fake_fixture",
			"soupRunId":          "soup-legacy-drill",
			"lora":               map[string]any{"r": 16, "alpha": 32},
			"targetModules":      []string{"q_proj", "v_proj"},
			"tensors":            4,
			"parameters":         1024,
			"files":              adapterFiles,
		},
		"dataset": map[string]any{
			"manifestSha256": sha256Hex([]byte("legacy-dataset")),
			"trainSha256":    sha256Hex([]byte("legacy-train")),
			"valSha256":      sha256Hex([]byte("legacy-val")),
			"sftSha256":      sha256Hex([]byte("legacy-sft")),
			"trainRows":      3,
			"valRows":        1,
		},
		"training": map[string]any{
			"profile":                   "qwen25-0.5b-qlora-tiny-smoke",
			"mode":                      "local",
			"worker":                    "local",
			"soupVersion":               "soup v0.78.1",
			"configSha256":              sha256Hex([]byte("legacy-config")),
			"planSha256":                sha256Hex([]byte("legacy-plan")),
			"seed":                      42,
			"epochs":                    1,
			"seqLen":                    256,
			"batchSize":                 1,
			"gradientAccumulationSteps": 1,
			"learningRate":              0.0002,
			"plannedSteps":              1,
		},
		"eval": map[string]any{
			"verdict":       "PASS",
			"verdictSha256": verdictSHA,
			"examName":      "legacy-drill-exam",
			"examVersion":   "1",
			"evalDir":       "D:/m25-drill/legacy-eval",
		},
		"files": map[string]string{
			"run-manifest.json":                 runManifestSHA,
			"eval-verdict.json":                 verdictSHA,
			"adapter/adapter_config.json":       configSHA,
			"adapter/adapter_model.safetensors": weightSHA,
			"adapter/soup_run.json":             soupRunSHA,
		},
	}
	manifestBytes, err := json.MarshalIndent(versionManifest, "", "  ")
	if err != nil {
		return err
	}
	manifestBytes = append(manifestBytes, '\n')
	manifestSHA := sha256Hex(manifestBytes)
	index := map[string]any{
		"schemaVersion": 1,
		"store":         "linhome-adapter-store",
		"updatedAt":     BoardUpdatedAt,
		"current":       version,
		"versions": []map[string]any{{
			"version":        version,
			"createdAt":      BoardUpdatedAt,
			"runId":          runID,
			"evalVerdict":    "PASS",
			"baseModel":      baseModel,
			"operator":       "dima",
			"manifestSha256": manifestSHA,
		}},
	}
	indexBytes, err := json.MarshalIndent(index, "", "  ")
	if err != nil {
		return err
	}
	indexBytes = append(indexBytes, '\n')
	write := func(relative string, data []byte) error {
		path := filepath.Join(storeDir, filepath.FromSlash(relative))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err
		}
		return os.WriteFile(path, data, 0o600)
	}
	if err := write("index.json", indexBytes); err != nil {
		return err
	}
	if err := write(version+"/manifest.json", manifestBytes); err != nil {
		return err
	}
	if err := write(version+"/run-manifest.json", runManifestBytes); err != nil {
		return err
	}
	if err := write(version+"/eval-verdict.json", verdictBytes); err != nil {
		return err
	}
	if err := write(version+"/adapter/adapter_config.json", configData); err != nil {
		return err
	}
	if err := write(version+"/adapter/soup_run.json", soupRunData); err != nil {
		return err
	}
	if err := write(version+"/adapter/adapter_model.safetensors", weightData); err != nil {
		return err
	}
	return nil
}
