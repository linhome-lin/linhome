package adapters

import (
	"os"
	"path/filepath"
	"testing"
)

// TestBankRegistryRoundtrip checks that adapter-bank.json survives a
// load -> re-marshal cycle byte-for-byte and that the derived selection/views
// are stable.
func TestBankRegistryRoundtrip(t *testing.T) {
	root := t.TempDir()
	store := filepath.Join(root, "adapters")
	run := trainRunT(t, "roundtrip")
	pass := evalPassT(t, run, "eval-roundtrip")
	bankAddT(t, store, "self-v1", "self", run, pass)
	bankAddT(t, store, "code-v1", "code", run, pass)
	bankActivateT(t, store, "self-v1", []string{"self", "identity"}, []string{"sess-1"}, false)
	bankActivateT(t, store, "code-v1", []string{"code"}, nil, false)

	path := filepath.Join(store, BankFileName)
	original, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read bank: %v", err)
	}
	bank, info, err := LoadBank(store)
	if err != nil {
		t.Fatalf("load bank: %v", err)
	}
	if !info.Exists || info.Legacy || info.BankSHA256 == "" {
		t.Fatalf("load info = %+v", info)
	}
	tmpPath := filepath.Join(root, "roundtrip.json")
	if err := writeJSONFile(tmpPath, bank); err != nil {
		t.Fatalf("re-marshal bank: %v", err)
	}
	roundtripped, err := os.ReadFile(tmpPath)
	if err != nil {
		t.Fatalf("read roundtrip: %v", err)
	}
	if string(roundtripped) != string(original) {
		t.Fatalf("adapter-bank.json did not roundtrip byte-for-byte:\noriginal:\n%s\nroundtrip:\n%s", original, roundtripped)
	}
	// History roundtrip: parse every line and compare with the events we wrote.
	history, err := ReadBankHistory(store)
	if err != nil {
		t.Fatalf("read history: %v", err)
	}
	if len(history) != 4 || history[0].Action != "add" || history[1].Action != "add" || history[2].Action != "activate" || history[3].Action != "activate" {
		t.Fatalf("history = %+v", history)
	}
	for index, event := range history {
		if event.Seq != index+1 || event.Operator != "dima" || event.At == "" {
			t.Fatalf("history event %d = %+v", index, event)
		}
	}
	if !sameSelection(selectionFor(bank), BankSelection{
		Active:   []string{"code-v1", "self-v1"},
		Mappings: map[string]string{"self": "self-v1", "identity": "self-v1", "code": "code-v1"},
		Sessions: map[string]string{"sess-1": "self-v1"},
	}) {
		t.Fatalf("selection = %+v", selectionFor(bank))
	}
	// The loaded entry's hashes still match the artifact directory.
	bankVerifyT(t, store)
}

// TestBankHeuristicKeywordTableGolden pins the documented keyword table in
// tools/m24/heuristic-keywords.json to the compiled classifier table.
func TestBankHeuristicKeywordTableGolden(t *testing.T) {
	path := filepath.Join(repoRootT(t), "tools", "m24", "heuristic-keywords.json")
	var doc struct {
		SchemaVersion int                 `json:"schemaVersion"`
		Name          string              `json:"name"`
		Description   string              `json:"description"`
		TaskTags      []string            `json:"taskTags"`
		Keywords      map[string][]string `json:"keywords"`
	}
	readJSONT(t, path, &doc)
	if doc.SchemaVersion != 1 || doc.Name != "m24-heuristic-keywords-v1" || doc.Description == "" {
		t.Fatalf("heuristic keywords doc header invalid: %+v", doc)
	}
	if !sameStringSlice(doc.TaskTags, HeuristicTaskTags()) {
		t.Fatalf("heuristic doc task tags %v != compiled %v", doc.TaskTags, HeuristicTaskTags())
	}
	if len(doc.Keywords) != len(heuristicTaskKeywords) {
		t.Fatalf("heuristic doc defines %d tags, compiled table has %d", len(doc.Keywords), len(heuristicTaskKeywords))
	}
	for tag, keywords := range heuristicTaskKeywords {
		if !sameStringSlice(doc.Keywords[tag], keywords) {
			t.Fatalf("heuristic doc keywords for %q differ from compiled table:\ndoc:      %v\ncompiled: %v", tag, doc.Keywords[tag], keywords)
		}
	}
}
