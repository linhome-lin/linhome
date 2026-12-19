package adapters

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBankHeuristicClassifier(t *testing.T) {
	cases := []struct {
		name      string
		prompt    string
		wantTag   string
		wantTags  []string
		ambiguous bool
	}{
		{"self-kto-ty", "Кто ты, Лин?", "self", []string{"self"}, false},
		{"self-anchor", "Напомни свой якорь и идентичность", "self", []string{"self"}, false},
		{"self-phrase", "Remember yourself, Lin", "self", []string{"self"}, false},
		{"code-compile", "Fix the Go compile error in this function", "code", []string{"code"}, false},
		{"code-russian", "Помоги отрефакторить этот код и функцию", "code", []string{"code"}, false},
		{"code-golang", "How do I write a unit test in Golang?", "code", []string{"code"}, false},
		{"medical-en", "Explain the medical diagnosis and medication dosage", "medical", []string{"medical"}, false},
		{"medical-ru", "Назначь лекарство пациенту, опиши симптомы", "medical", []string{"medical"}, false},
		{"ambiguous", "Lin пишет код", "", []string{"code", "self"}, true},
		{"none-go-good", "This is a good morning to go outside", "", nil, false},
		{"none-linux", "Linux kernel news", "", nil, false},
		{"none-math", "Посчитай 2+2", "", nil, false},
		{"prefix-not-substring", "кодекс и кодовое слово", "", nil, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			decision := classifyHeuristic(tc.prompt)
			if decision.Tag != tc.wantTag {
				t.Fatalf("tag = %q, want %q (tags=%v matches=%v)", decision.Tag, tc.wantTag, decision.Tags, decision.Matches)
			}
			if !sameStringSlice(decision.Tags, tc.wantTags) {
				t.Fatalf("tags = %v, want %v", decision.Tags, tc.wantTags)
			}
			if decision.Ambiguous != tc.ambiguous {
				t.Fatalf("ambiguous = %t, want %t", decision.Ambiguous, tc.ambiguous)
			}
			if decision.PromptSHA256 != sha256Hex([]byte(tc.prompt)) || decision.PromptRunes != len([]rune(tc.prompt)) {
				t.Fatalf("prompt hash/runes wrong: %+v", decision)
			}
			for tag, keywords := range decision.Matches {
				if len(keywords) == 0 {
					t.Fatalf("tag %q matched with no keywords", tag)
				}
			}
		})
	}
	// "кодекс" must not match the exact keyword "код"; prefix stems are
	// explicit with "*" only (the code table uses exact forms for "код").
	if tags := HeuristicTaskTags(); !sameStringSlice(tags, []string{"code", "medical", "self"}) {
		t.Fatalf("heuristic task tags = %v", tags)
	}
}

func TestBankRoutePrecedenceAndOverrides(t *testing.T) {
	root := t.TempDir()
	store := filepath.Join(root, "adapters")
	run := trainRunT(t, "router")
	pass := evalPassT(t, run, "eval-router-pass")
	fail := evalFailT(t, run, "eval-router-fail")
	bankAddT(t, store, "self-v1", "self", run, pass)
	bankAddT(t, store, "code-v1", "code", run, pass)
	bankAddT(t, store, "candidate-v1", "other", run, pass)
	bankAddT(t, store, "bad-v1", "code", run, fail)
	bankActivateT(t, store, "self-v1", []string{"self"}, nil, false)
	bankActivateT(t, store, "code-v1", []string{"code"}, nil, false)

	mustRoute := func(opts RouteOptions) *RouteDecision {
		t.Helper()
		decision, err := Route(opts)
		if err != nil {
			t.Fatalf("route %+v: %v", opts, err)
		}
		return decision
	}
	// Explicit task mappings.
	if d := mustRoute(RouteOptions{StoreDir: store, Task: "self"}); d.AdapterID != "self-v1" || d.Decision != "task" {
		t.Fatalf("route self = %+v", d)
	}
	if d := mustRoute(RouteOptions{StoreDir: store, Task: "code"}); d.AdapterID != "code-v1" || d.Decision != "task" {
		t.Fatalf("route code = %+v", d)
	}
	// Per-request override wins over task tag.
	if d := mustRoute(RouteOptions{StoreDir: store, Task: "code", Override: "self-v1"}); d.AdapterID != "self-v1" || d.Decision != "override" {
		t.Fatalf("override = %+v", d)
	}
	if d := mustRoute(RouteOptions{StoreDir: store, Task: "self", Override: "base"}); d.Selected != "base" || d.Decision != "override" || d.AdapterID != "" {
		t.Fatalf("override base = %+v", d)
	}
	// Unknown override id is a data error, not a silent fallback.
	if _, err := Route(RouteOptions{StoreDir: store, Override: "ghost", NoLog: true}); err == nil || !isDataErr(err) {
		t.Fatalf("unknown override: err=%v, want data", err)
	}
	// Candidate and rejected adapters cannot be overridden.
	if _, err := Route(RouteOptions{StoreDir: store, Override: "candidate-v1", NoLog: true}); err == nil || !isRefusalErr(err) {
		t.Fatalf("override candidate: err=%v, want refusal", err)
	}
	if _, err := Route(RouteOptions{StoreDir: store, Override: "bad-v1", NoLog: true}); err == nil || !isRefusalErr(err) {
		t.Fatalf("override rejected: err=%v, want refusal", err)
	}

	// Session binding: set, precedence over task, override over session.
	bankActivateT(t, store, "self-v1", nil, []string{"sess-A"}, false)
	if d := mustRoute(RouteOptions{StoreDir: store, Session: "sess-A", Task: "code"}); d.AdapterID != "self-v1" || d.Decision != "session" {
		t.Fatalf("session route = %+v", d)
	}
	if d := mustRoute(RouteOptions{StoreDir: store, Session: "sess-A", Task: "code", Override: "code-v1"}); d.AdapterID != "code-v1" || d.Decision != "override" {
		t.Fatalf("override over session = %+v", d)
	}
	if d := mustRoute(RouteOptions{StoreDir: store, Session: "sess-unknown", Task: "code"}); d.AdapterID != "code-v1" || d.Decision != "task" {
		t.Fatalf("unknown session should fall through to task = %+v", d)
	}
	// Session conflict without --replace, then with --replace.
	if _, err := BankActivate(BankChangeOptions{StoreDir: store, ID: "code-v1", Sessions: []string{"sess-A"}, Operator: "dima", Confirm: true}); err == nil || !isRefusalErr(err) {
		t.Fatalf("session conflict: err=%v, want refusal", err)
	}
	bankActivateT(t, store, "code-v1", nil, []string{"sess-A"}, true)
	if d := mustRoute(RouteOptions{StoreDir: store, Session: "sess-A"}); d.AdapterID != "code-v1" || d.Decision != "session" {
		t.Fatalf("replaced session route = %+v", d)
	}
	// Task conflict without --replace, then with --replace; old adapter stays
	// active but loses the tag.
	if _, err := BankActivate(BankChangeOptions{StoreDir: store, ID: "code-v1", Tasks: []string{"self"}, Operator: "dima", Confirm: true}); err == nil || !isRefusalErr(err) {
		t.Fatalf("task conflict: err=%v, want refusal", err)
	}
	replaced := bankActivateT(t, store, "code-v1", []string{"self"}, nil, true)
	if replaced.Replaced["task:self"] != "self-v1" {
		t.Fatalf("replace record = %+v", replaced.Replaced)
	}
	if d := mustRoute(RouteOptions{StoreDir: store, Task: "self"}); d.AdapterID != "code-v1" {
		t.Fatalf("replaced task route = %+v", d)
	}
	if d := mustRoute(RouteOptions{StoreDir: store, Task: "self", Override: "self-v1"}); d.AdapterID != "self-v1" {
		t.Fatalf("old adapter still reachable by override = %+v", d)
	}

	// Deactivate one task binding: adapter stays active, mapping disappears.
	deact, err := BankDeactivate(BankChangeOptions{StoreDir: store, ID: "code-v1", Tasks: []string{"self"}, Operator: "dima", Confirm: true})
	if err != nil {
		t.Fatalf("deactivate task: %v", err)
	}
	if deact.Archived || deact.Adapter.Status != BankStatusActive || sameStringSlice(deact.Tasks, []string{"self"}) == false {
		t.Fatalf("deactivate task result = %+v", deact)
	}
	if d := mustRoute(RouteOptions{StoreDir: store, Task: "self"}); d.Selected != "base" || d.Decision != "fallback" {
		t.Fatalf("task after unmapping = %+v", d)
	}
	// Deactivate all: archive + remove all bindings; override now refuses.
	all, err := BankDeactivate(BankChangeOptions{StoreDir: store, ID: "self-v1", Operator: "dima", Confirm: true})
	if err != nil {
		t.Fatalf("deactivate all: %v", err)
	}
	if !all.Archived || all.Adapter.Status != BankStatusArchived || len(all.Tasks) != 0 || len(all.Sessions) != 0 {
		t.Fatalf("deactivate all result = %+v", all)
	}
	if _, err := Route(RouteOptions{StoreDir: store, Override: "self-v1", NoLog: true}); err == nil || !isRefusalErr(err) {
		t.Fatalf("override archived: err=%v, want refusal", err)
	}
	// Deactivating an inactive adapter is refused.
	if _, err := BankDeactivate(BankChangeOptions{StoreDir: store, ID: "self-v1", Operator: "dima", Confirm: true}); err == nil || !isRefusalErr(err) {
		t.Fatalf("deactivate archived: err=%v, want refusal", err)
	}
	// Deactivate a mapping that is not bound is a data error.
	if _, err := BankDeactivate(BankChangeOptions{StoreDir: store, ID: "code-v1", Tasks: []string{"self"}, Operator: "dima", Confirm: true}); err == nil || !isDataErr(err) {
		t.Fatalf("deactivate unmapped task: err=%v, want data", err)
	}
	// Archived adapter can be reactivated after verification and re-bound.
	bankActivateT(t, store, "self-v1", []string{"self"}, nil, false)
	// Deactivate a mapping that belongs to another adapter is a refusal.
	if _, err := BankDeactivate(BankChangeOptions{StoreDir: store, ID: "code-v1", Tasks: []string{"self"}, Operator: "dima", Confirm: true}); err == nil || !isRefusalErr(err) {
		t.Fatalf("deactivate mapping owned by another adapter: err=%v, want refusal", err)
	}

	// Invalid tags/options are usage errors.
	if _, err := Route(RouteOptions{StoreDir: store, Task: "Bad Tag!", NoLog: true}); err == nil || !isUsageErr(err) {
		t.Fatalf("invalid task tag: err=%v, want usage", err)
	}
	if _, err := Route(RouteOptions{StoreDir: store, Prompt: "hello", NoLog: true}); err == nil || !isUsageErr(err) {
		t.Fatalf("prompt without heuristic: err=%v, want usage", err)
	}
	if _, err := Route(RouteOptions{StoreDir: store, Heuristic: true, NoLog: true}); err == nil || !isUsageErr(err) {
		t.Fatalf("heuristic without prompt: err=%v, want usage", err)
	}
	if _, err := BankActivate(BankChangeOptions{StoreDir: store, ID: "code-v1", Tasks: []string{"Bad Tag!"}, Operator: "dima", Confirm: true}); err == nil || !isUsageErr(err) {
		t.Fatalf("invalid activate tag: err=%v, want usage", err)
	}
	if _, err := BankActivate(BankChangeOptions{StoreDir: store, ID: "code-v1", Tasks: []string{"code"}, Operator: "dima"}); err == nil || !isRefusalErr(err) {
		t.Fatalf("activate without confirm: err=%v, want refusal", err)
	}
	if _, err := BankDeactivate(BankChangeOptions{StoreDir: store, ID: "code-v1", Operator: "dima"}); err == nil || !isRefusalErr(err) {
		t.Fatalf("deactivate without confirm: err=%v, want refusal", err)
	}
}

func TestBankRouteHeuristicFallbackAndStrict(t *testing.T) {
	root := t.TempDir()
	store := filepath.Join(root, "adapters")
	run := trainRunT(t, "heuristic")
	pass := evalPassT(t, run, "eval-heuristic")
	bankAddT(t, store, "code-v1", "code", run, pass)
	bankActivateT(t, store, "code-v1", []string{"code"}, nil, false)

	// Heuristic maps keyword -> task tag -> explicit mapping.
	decision, err := Route(RouteOptions{StoreDir: store, Heuristic: true, Prompt: "Fix the Golang compile error in this function"})
	if err != nil {
		t.Fatalf("heuristic route: %v", err)
	}
	if decision.AdapterID != "code-v1" || decision.Decision != "heuristic" || decision.Heuristic == nil || decision.Heuristic.Tag != "code" {
		t.Fatalf("heuristic decision = %+v heuristic=%+v", decision, decision.Heuristic)
	}
	if !strings.Contains(decision.Reason, "heuristic matched task tag") {
		t.Fatalf("heuristic reason = %q", decision.Reason)
	}
	// Ambiguous prompt falls back to base; strict refuses.
	ambiguous, err := Route(RouteOptions{StoreDir: store, Heuristic: true, Prompt: "Lin пишет код", NoLog: true})
	if err != nil {
		t.Fatalf("ambiguous heuristic: %v", err)
	}
	if ambiguous.Selected != "base" || ambiguous.Decision != "fallback" || ambiguous.Heuristic == nil || !ambiguous.Heuristic.Ambiguous {
		t.Fatalf("ambiguous decision = %+v heuristic=%+v", ambiguous, ambiguous.Heuristic)
	}
	if _, err := Route(RouteOptions{StoreDir: store, Heuristic: true, Prompt: "Lin пишет код", Strict: true, NoLog: true}); err == nil || !isRefusalErr(err) {
		t.Fatalf("strict ambiguous: err=%v, want refusal", err)
	}
	// Prompt matching a tag with no mapping ("self" is not mapped here) falls
	// back to base, even though the tag is known to the classifier.
	unmapped, err := Route(RouteOptions{StoreDir: store, Heuristic: true, Prompt: "Кто ты, Лин?", NoLog: true})
	if err != nil {
		t.Fatalf("unmapped heuristic: %v", err)
	}
	if unmapped.Selected != "base" || unmapped.Heuristic == nil || unmapped.Heuristic.Tag != "self" {
		t.Fatalf("unmapped decision = %+v", unmapped)
	}
	if !strings.Contains(unmapped.Reason, "no mapping exists") {
		t.Fatalf("unmapped reason = %q", unmapped.Reason)
	}
	if _, err := Route(RouteOptions{StoreDir: store, Heuristic: true, Prompt: "Кто ты, Лин?", Strict: true, NoLog: true}); err == nil || !isRefusalErr(err) {
		t.Fatalf("strict unmapped heuristic: err=%v, want refusal", err)
	}
	// No known keyword -> base / strict refusal.
	none, err := Route(RouteOptions{StoreDir: store, Heuristic: true, Prompt: "Посчитай 2+2", NoLog: true})
	if err != nil || none.Selected != "base" || none.Heuristic == nil || len(none.Heuristic.Tags) != 0 {
		t.Fatalf("no-match heuristic: %+v err=%v", none, err)
	}
	if _, err := Route(RouteOptions{StoreDir: store, Heuristic: true, Prompt: "Посчитай 2+2", Strict: true, NoLog: true}); err == nil || !isRefusalErr(err) {
		t.Fatalf("strict no-match: err=%v, want refusal", err)
	}
	// Explicit task wins over a heuristic prompt.
	explicit, err := Route(RouteOptions{StoreDir: store, Task: "code", Heuristic: true, Prompt: "Кто ты, Лин?"})
	if err != nil {
		t.Fatalf("explicit over heuristic: %v", err)
	}
	if explicit.Decision != "task" || explicit.AdapterID != "code-v1" || explicit.Heuristic != nil {
		t.Fatalf("explicit-over-heuristic = %+v", explicit)
	}
	// No selector -> base; strict refuses.
	noSelector, err := Route(RouteOptions{StoreDir: store, NoLog: true})
	if err != nil || noSelector.Selected != "base" || noSelector.Decision != "fallback" {
		t.Fatalf("no selector: %+v err=%v", noSelector, err)
	}
	if _, err := Route(RouteOptions{StoreDir: store, Strict: true, NoLog: true}); err == nil || !isRefusalErr(err) {
		t.Fatalf("strict no selector: err=%v, want refusal", err)
	}
	// The route log stores prompt hash/length, never prompt text.
	records, err := ReadBankRouteLog(store)
	if err != nil {
		t.Fatalf("read route log: %v", err)
	}
	if len(records) == 0 {
		t.Fatalf("no route log records")
	}
	loggedPrompt := false
	for _, record := range records {
		if record["promptSha256"] != nil && record["promptSha256"] != "" {
			loggedPrompt = true
		}
		raw, _ := json.Marshal(record)
		if strings.Contains(string(raw), "Golang compile") || strings.Contains(string(raw), "Lin пишет") {
			t.Fatalf("route log leaked prompt text: %s", raw)
		}
	}
	if !loggedPrompt {
		t.Fatalf("route log did not record promptSha256: %+v", records)
	}
}

func TestBankRouteBaseFallbackWithoutBank(t *testing.T) {
	root := t.TempDir()
	missingStore := filepath.Join(root, "not-created")
	// No store, no base pin -> usage error.
	if _, err := Route(RouteOptions{StoreDir: missingStore, NoLog: true}); err == nil || !isUsageErr(err) {
		t.Fatalf("no base pin: err=%v, want usage", err)
	}
	if _, err := Route(RouteOptions{StoreDir: missingStore, BaseModel: "Qwen/Qwen2.5-0.5B-Instruct", NoLog: true}); err == nil || !isUsageErr(err) {
		t.Fatalf("missing base revision: err=%v, want usage", err)
	}
	// Explicit base fallback works without creating a store, and does not log
	// when there is no store directory to log into.
	decision, err := Route(RouteOptions{StoreDir: missingStore, BaseModel: "Qwen/Qwen2.5-0.5B-Instruct", BaseRevision: "rev-1234"})
	if err != nil {
		t.Fatalf("explicit base route: %v", err)
	}
	if decision.Selected != "base" || decision.AdapterID != "" || decision.Path != "" || decision.Base.Model != "Qwen/Qwen2.5-0.5B-Instruct" || decision.Base.Revision != "rev-1234" || decision.Base.Hash != "rev-1234" || decision.Base.Fingerprint == "" {
		t.Fatalf("explicit base decision = %+v", decision)
	}
	if decision.Logged || decision.RouteLog != "" {
		t.Fatalf("route logged without a store: %+v", decision)
	}
	if _, err := os.Stat(missingStore); !os.IsNotExist(err) {
		t.Fatalf("base-only route created the store directory")
	}
	// A non-empty directory that is not a bank is not adopted by route either.
	unknownStore := filepath.Join(root, "unknown")
	if err := os.MkdirAll(unknownStore, 0o755); err != nil {
		t.Fatalf("mkdir unknown: %v", err)
	}
	if err := os.WriteFile(filepath.Join(unknownStore, "unrelated.txt"), []byte("x\n"), 0o644); err != nil {
		t.Fatalf("write unknown file: %v", err)
	}
	if _, err := Route(RouteOptions{StoreDir: unknownStore, BaseModel: "Qwen/Qwen2.5-0.5B-Instruct", BaseRevision: "rev-1234"}); err == nil || !isDataErr(err) || !strings.Contains(err.Error(), "unknown store") {
		t.Fatalf("route from unknown store: err=%v, want data", err)
	}
	if _, err := os.Stat(filepath.Join(unknownStore, BankRouteLogFileName)); !os.IsNotExist(err) {
		t.Fatalf("route from unknown store wrote a route log")
	}
	// --no-log on an existing store writes no route log.
	store := filepath.Join(root, "store")
	if err := os.MkdirAll(store, 0o755); err != nil {
		t.Fatalf("mkdir store: %v", err)
	}
	if _, err := Route(RouteOptions{StoreDir: store, BaseModel: "Qwen/Qwen2.5-0.5B-Instruct", BaseRevision: "rev-1234", NoLog: true}); err != nil {
		t.Fatalf("no-log route: %v", err)
	}
	if _, err := os.Stat(filepath.Join(store, BankRouteLogFileName)); !os.IsNotExist(err) {
		t.Fatalf("--no-log wrote route-log.jsonl")
	}
	// A bank base pin rejects conflicting --base-model/--base-revision flags.
	run := trainRunT(t, "baseflags")
	pass := evalPassT(t, run, "eval-baseflags")
	bankAddT(t, store, "self-v1", "self", run, pass)
	if _, err := Route(RouteOptions{StoreDir: store, BaseModel: "other/model", NoLog: true}); err == nil || !isUsageErr(err) {
		t.Fatalf("base-model mismatch: err=%v, want usage", err)
	}
	if _, err := Route(RouteOptions{StoreDir: store, BaseRevision: "rev-other", NoLog: true}); err == nil || !isUsageErr(err) {
		t.Fatalf("base-revision mismatch: err=%v, want usage", err)
	}
}

func TestBankExportTamperAndNoLog(t *testing.T) {
	root := t.TempDir()
	store := filepath.Join(root, "adapters")
	run := trainRunT(t, "export")
	pass := evalPassT(t, run, "eval-export")
	add := bankAddT(t, store, "self-v1", "self", run, pass)
	bankActivateT(t, store, "self-v1", []string{"self"}, nil, false)

	exported, err := Export(RouteOptions{StoreDir: store, Task: "self"})
	if err != nil {
		t.Fatalf("export: %v", err)
	}
	if exported.Selected != "adapter" || exported.AdapterID != "self-v1" || exported.Verified != true || exported.Logged != true {
		t.Fatalf("export = %+v", exported)
	}
	if exported.ManifestSHA256 != add.ManifestSHA256 || exported.AdapterModelSHA256 != add.Adapter.Hashes.AdapterModelSHA256 {
		t.Fatalf("export hashes = %+v", exported)
	}
	// The embedded manifest must be the exact on-disk artifact manifest.
	onDisk, err := os.ReadFile(filepath.Join(add.ArtifactDir, "manifest.json"))
	if err != nil {
		t.Fatalf("read manifest: %v", err)
	}
	if strings.TrimSpace(string(exported.Manifest)) != strings.TrimSpace(string(onDisk)) {
		t.Fatalf("exported manifest differs from on-disk manifest")
	}
	// --no-log records nothing.
	before, _ := os.ReadFile(filepath.Join(store, BankRouteLogFileName))
	if _, err := Export(RouteOptions{StoreDir: store, Task: "self", NoLog: true}); err != nil {
		t.Fatalf("export no-log: %v", err)
	}
	after, _ := os.ReadFile(filepath.Join(store, BankRouteLogFileName))
	if string(before) != string(after) {
		t.Fatalf("--no-log appended to route log")
	}
	// Tampered artifact makes export refuse (no path handed out).
	modelPath := filepath.Join(add.AdapterDir, "adapter_model.safetensors")
	original, err := os.ReadFile(modelPath)
	if err != nil {
		t.Fatalf("read model: %v", err)
	}
	if err := os.WriteFile(modelPath, append([]byte{0x05}, original...), 0o644); err != nil {
		t.Fatalf("tamper model: %v", err)
	}
	if _, err := Export(RouteOptions{StoreDir: store, Task: "self", NoLog: true}); err == nil || !isDataErr(err) {
		t.Fatalf("export tampered: err=%v, want data", err)
	}
	if err := os.WriteFile(modelPath, original, 0o644); err != nil {
		t.Fatalf("restore model: %v", err)
	}
	// Export with no selector exports the base with no manifest/path.
	base, err := Export(RouteOptions{StoreDir: store, NoLog: true})
	if err != nil {
		t.Fatalf("export base: %v", err)
	}
	if base.Selected != "base" || len(base.Manifest) != 0 || base.Path != "" || base.Eval != nil || base.Verified || base.Base.Model == "" {
		t.Fatalf("export base = %+v", base)
	}
}
