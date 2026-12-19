package adapters

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestBankRemoveRules(t *testing.T) {
	root := t.TempDir()
	store := filepath.Join(root, "adapters")
	run := trainRunT(t, "remove")
	pass := evalPassT(t, run, "eval-remove")

	// Active adapters cannot be removed; confirmation and operator required.
	add := bankAddT(t, store, "self-v1", "self", run, pass)
	bankActivateT(t, store, "self-v1", []string{"self"}, nil, false)
	if _, err := BankRemove(BankRemoveOptions{StoreDir: store, ID: "self-v1", Operator: "dima"}); err == nil || !isRefusalErr(err) {
		t.Fatalf("remove without confirm: err=%v, want refusal", err)
	}
	if _, err := BankRemove(BankRemoveOptions{StoreDir: store, ID: "self-v1", Confirm: true}); err == nil || !isUsageErr(err) {
		t.Fatalf("remove without operator: err=%v, want usage", err)
	}
	if _, err := BankRemove(BankRemoveOptions{StoreDir: store, ID: "self-v1", Operator: "dima", Confirm: true}); err == nil || !isRefusalErr(err) || !strings.Contains(err.Error(), "active") {
		t.Fatalf("remove active: err=%v, want refusal", err)
	}
	if _, err := os.Stat(add.ArtifactDir); err != nil {
		t.Fatalf("refused remove deleted artifact: %v", err)
	}
	// Deactivate -> archived -> remove allowed.
	bankDeactivateAllT(t, store, "self-v1")
	remove, err := BankRemove(BankRemoveOptions{StoreDir: store, ID: "self-v1", Operator: "dima", Confirm: true})
	if err != nil {
		t.Fatalf("remove archived: %v", err)
	}
	if remove.PriorStatus != BankStatusArchived || !remove.ArtifactRemoved || remove.Legacy {
		t.Fatalf("remove archived result = %+v", remove)
	}
	if _, err := os.Stat(filepath.Join(store, "bank", "self-v1")); !os.IsNotExist(err) {
		t.Fatalf("removed artifact still exists: %v", err)
	}
	bankVerifyT(t, store)

	// A tampered candidate is not silently deleted: remove re-verifies first.
	bad := bankAddT(t, store, "self-v2", "self", run, pass)
	modelPath := filepath.Join(bad.AdapterDir, "adapter_model.safetensors")
	original, err := os.ReadFile(modelPath)
	if err != nil {
		t.Fatalf("read model: %v", err)
	}
	if err := os.WriteFile(modelPath, append([]byte{0x07}, original...), 0o644); err != nil {
		t.Fatalf("tamper model: %v", err)
	}
	if _, err := BankRemove(BankRemoveOptions{StoreDir: store, ID: "self-v2", Operator: "dima", Confirm: true}); err == nil || !isDataErr(err) {
		t.Fatalf("remove tampered: err=%v, want data", err)
	}
	if _, err := os.Stat(modelPath); err != nil {
		t.Fatalf("refused remove touched the artifact: %v", err)
	}
	if err := os.WriteFile(modelPath, original, 0o644); err != nil {
		t.Fatalf("restore model: %v", err)
	}
	// Unknown/invalid id handling.
	if _, err := BankRemove(BankRemoveOptions{StoreDir: store, ID: "ghost", Operator: "dima", Confirm: true}); err == nil || !isDataErr(err) {
		t.Fatalf("remove unknown: err=%v, want data", err)
	}
	if _, err := BankRemove(BankRemoveOptions{StoreDir: store, ID: "Bad Id", Operator: "dima", Confirm: true}); err == nil || !isUsageErr(err) {
		t.Fatalf("remove invalid id: err=%v, want usage", err)
	}
}

func bankDeactivateAllT(t *testing.T, store, id string) *BankChangeResult {
	t.Helper()
	result, err := BankDeactivate(BankChangeOptions{StoreDir: store, ID: id, Operator: "dima", Confirm: true})
	if err != nil {
		t.Fatalf("deactivate %s: %v", id, err)
	}
	return result
}

func bankRollbackT(t *testing.T, store string, to int) *BankRollbackResult {
	t.Helper()
	result, err := BankRollback(BankRollbackOptions{StoreDir: store, Operator: "dima", Confirm: true, ToSeq: to})
	if err != nil {
		t.Fatalf("rollback to=%d: %v", to, err)
	}
	return result
}

func TestBankRollback(t *testing.T) {
	root := t.TempDir()
	store := filepath.Join(root, "adapters")
	run := trainRunT(t, "rollback")
	pass := evalPassT(t, run, "eval-rollback")
	bankAddT(t, store, "self-v1", "self", run, pass)
	bankAddT(t, store, "code-v1", "code", run, pass)
	bankAddT(t, store, "candidate-v1", "other", run, pass)
	bankActivateT(t, store, "self-v1", []string{"self"}, nil, false)
	bankActivateT(t, store, "code-v1", []string{"code"}, nil, false)
	bankVerifyT(t, store)

	// Rollback undoes the latest selection change (activate code-v1).
	rolled := bankRollbackT(t, store, 0)
	if sameSelection(rolled.From, rolled.To) {
		t.Fatalf("rollback did not change selection: %+v", rolled)
	}
	if !sameStringSlice(rolled.To.Active, []string{"self-v1"}) || rolled.To.Mappings["self"] != "self-v1" || len(rolled.To.Mappings) != 1 {
		t.Fatalf("rollback target selection = %+v", rolled.To)
	}
	if rolled.PrevSeq != 5 || rolled.Event.Action != "rollback" || rolled.Event.Seq != 6 {
		t.Fatalf("rollback event = %+v prevSeq=%d", rolled.Event, rolled.PrevSeq)
	}
	// State reflects the rollback: code-v1 is archived, code mapping gone.
	if decision, err := Route(RouteOptions{StoreDir: store, Task: "code", NoLog: true}); err != nil || decision.Selected != "base" {
		t.Fatalf("route code after rollback = %+v err=%v", decision, err)
	}
	if decision, err := Route(RouteOptions{StoreDir: store, Task: "self", NoLog: true}); err != nil || decision.AdapterID != "self-v1" {
		t.Fatalf("route self after rollback = %+v err=%v", decision, err)
	}
	bankVerifyT(t, store)

	// A second rollback toggles back to both adapters.
	rolledBack := bankRollbackT(t, store, 0)
	if !sameStringSlice(rolledBack.To.Active, []string{"code-v1", "self-v1"}) || rolledBack.To.Mappings["code"] != "code-v1" {
		t.Fatalf("toggle rollback = %+v", rolledBack.To)
	}
	if decision, err := Route(RouteOptions{StoreDir: store, Task: "code", NoLog: true}); err != nil || decision.AdapterID != "code-v1" {
		t.Fatalf("route code after toggle = %+v err=%v", decision, err)
	}
	bankVerifyT(t, store)

	// --to <seq> restores the selection recorded after that event.
	toFour := bankRollbackT(t, store, 4)
	if !sameStringSlice(toFour.To.Active, []string{"self-v1"}) || len(toFour.To.Mappings) != 1 {
		t.Fatalf("--to 4 selection = %+v", toFour.To)
	}
	if toFour.TargetSeq != 4 {
		t.Fatalf("--to 4 targetSeq = %d", toFour.TargetSeq)
	}
	// --to a non-selection event is a data error.
	if _, err := BankRollback(BankRollbackOptions{StoreDir: store, Operator: "dima", Confirm: true, ToSeq: 1}); err == nil || !isDataErr(err) {
		t.Fatalf("--to add event: err=%v, want data", err)
	}
	// --to the current selection is a refusal.
	if _, err := BankRollback(BankRollbackOptions{StoreDir: store, Operator: "dima", Confirm: true, ToSeq: 6}); err == nil || !isRefusalErr(err) {
		t.Fatalf("--to current: err=%v, want refusal", err)
	}
	// --to unknown is a data error; negative is usage; confirm/operator gated.
	if _, err := BankRollback(BankRollbackOptions{StoreDir: store, Operator: "dima", Confirm: true, ToSeq: 99}); err == nil || !isDataErr(err) {
		t.Fatalf("--to unknown: err=%v, want data", err)
	}
	if _, err := BankRollback(BankRollbackOptions{StoreDir: store, Operator: "dima", Confirm: true, ToSeq: -1}); err == nil || !isUsageErr(err) {
		t.Fatalf("--to negative: err=%v, want usage", err)
	}
	if _, err := BankRollback(BankRollbackOptions{StoreDir: store, Operator: "dima", ToSeq: 5}); err == nil || !isRefusalErr(err) {
		t.Fatalf("rollback without confirm: err=%v, want refusal", err)
	}
	if _, err := BankRollback(BankRollbackOptions{StoreDir: store, Confirm: true}); err == nil || !isUsageErr(err) {
		t.Fatalf("rollback without operator: err=%v, want usage", err)
	}
	// Restore both adapters for the tamper check.
	bankRollbackT(t, store, 5)
	if decision, err := Route(RouteOptions{StoreDir: store, Task: "code", NoLog: true}); err != nil || decision.AdapterID != "code-v1" {
		t.Fatalf("restore both: %+v err=%v", decision, err)
	}
	// Deactivate code-v1; then tamper self-v1 so the rollback target (both
	// active) fails re-verification.
	bankDeactivateAllT(t, store, "code-v1")
	modelPath := filepath.Join(store, "bank", "self-v1", "adapter", "adapter_model.safetensors")
	original, err := os.ReadFile(modelPath)
	if err != nil {
		t.Fatalf("read model: %v", err)
	}
	if err := os.WriteFile(modelPath, append([]byte{0x09}, original...), 0o644); err != nil {
		t.Fatalf("tamper model: %v", err)
	}
	if _, err := BankRollback(BankRollbackOptions{StoreDir: store, Operator: "dima", Confirm: true}); err == nil || !isDataErr(err) {
		t.Fatalf("rollback tampered target: err=%v, want data", err)
	}
	// The refused rollback changed nothing: self-v1 is still active and
	// code-v1 is still archived.
	history, err := ReadBankHistory(store)
	if err != nil {
		t.Fatalf("history: %v", err)
	}
	last := history[len(history)-1]
	if last.Action != "deactivate" {
		t.Fatalf("refused rollback appended history: %+v", last)
	}
	if err := os.WriteFile(modelPath, original, 0o644); err != nil {
		t.Fatalf("restore model: %v", err)
	}
	bankVerifyT(t, store)
	// Rollback now succeeds again.
	if rolled := bankRollbackT(t, store, 0); !sameStringSlice(rolled.To.Active, []string{"code-v1", "self-v1"}) {
		t.Fatalf("rollback after restore = %+v", rolled.To)
	}
	// Rollback on a store without history is a data error; a legacy view is a
	// data error until materialised (covered in the migration test).
	empty := filepath.Join(root, "empty")
	if _, err := BankRollback(BankRollbackOptions{StoreDir: empty, Operator: "dima", Confirm: true}); err == nil || !isDataErr(err) {
		t.Fatalf("rollback on empty store: err=%v, want data", err)
	}
}

func TestBankLegacyMigration(t *testing.T) {
	root := t.TempDir()
	store := filepath.Join(root, "m21-store")
	run1 := trainRunT(t, "legacy1")
	eval1 := evalPassT(t, run1, "eval-legacy1")
	run2 := trainRunT(t, "legacy2")
	eval2 := evalPassT(t, run2, "eval-legacy2")
	promoteT(t, run1, eval1, store, "20261216-1200")
	promoteT(t, run2, eval2, store, "20261216-1201")

	indexBefore, err := os.ReadFile(filepath.Join(store, "index.json"))
	if err != nil {
		t.Fatalf("read index: %v", err)
	}
	v1Before := snapshotTree(t, filepath.Join(store, "20261216-1200"))
	v2Before := snapshotTree(t, filepath.Join(store, "20261216-1201"))
	bankPath := filepath.Join(store, BankFileName)

	// Read-only legacy view: no adapter-bank.json is written.
	bank, info, err := LoadBank(store)
	if err != nil {
		t.Fatalf("load legacy bank: %v", err)
	}
	if !info.Legacy || info.Exists || info.IndexSHA256 == "" {
		t.Fatalf("legacy info = %+v", info)
	}
	if len(bank.Adapters) != 2 || bank.Sequence != 0 || bank.Base == nil || bank.Base.Model != "Qwen/Qwen2.5-0.5B-Instruct" {
		t.Fatalf("legacy bank = %+v", bank)
	}
	statusByID := map[string]string{}
	for _, entry := range bank.Adapters {
		statusByID[entry.ID] = entry.Status
		if !entry.Legacy || entry.Provenance.Source != "m21-store" || entry.ManifestVersion != 1 || entry.Eval.Verdict != "PASS" {
			t.Fatalf("legacy entry = %+v", entry)
		}
		if entry.Artifact.Path != entry.ID {
			t.Fatalf("legacy artifact path = %q", entry.Artifact.Path)
		}
	}
	if statusByID["20261216-1200"] != BankStatusArchived || statusByID["20261216-1201"] != BankStatusActive {
		t.Fatalf("legacy statuses = %v", statusByID)
	}
	report := bankVerifyT(t, store)
	if !report.Legacy || len(report.Entries) != 2 || report.HistoryEvents != 0 {
		t.Fatalf("legacy verify report = %+v", report)
	}
	// Route falls back to the legacy base pin (legacy current is active but
	// unmapped; routing still requires an explicit mapping).
	decision, err := Route(RouteOptions{StoreDir: store, Task: "self"})
	if err != nil {
		t.Fatalf("legacy route: %v", err)
	}
	if decision.Selected != "base" || decision.Base.Model != "Qwen/Qwen2.5-0.5B-Instruct" || decision.Decision != "fallback" {
		t.Fatalf("legacy route decision = %+v", decision)
	}
	// List works on the legacy view.
	listing, err := BankList(store)
	if err != nil || !listing.Exists || !listing.Legacy || len(listing.Adapters) != 2 {
		t.Fatalf("legacy list = %+v err=%v", listing, err)
	}
	if _, err := os.Stat(bankPath); !os.IsNotExist(err) {
		t.Fatalf("read-only legacy view wrote adapter-bank.json")
	}
	// Rollback on an unmaterialised legacy view is a data error.
	if _, err := BankRollback(BankRollbackOptions{StoreDir: store, Operator: "dima", Confirm: true}); err == nil || !isDataErr(err) {
		t.Fatalf("legacy rollback before materialisation: err=%v, want data", err)
	}
	if _, err := os.Stat(bankPath); !os.IsNotExist(err) {
		t.Fatalf("refused legacy rollback wrote adapter-bank.json")
	}

	// First mutation materialises the bank and records the migrate baseline.
	activated := bankActivateT(t, store, "20261216-1201", []string{"self"}, nil, false)
	if !activated.Migrated || !activated.Changed {
		t.Fatalf("legacy activate = %+v", activated)
	}
	if _, err := os.Stat(bankPath); err != nil {
		t.Fatalf("activate did not materialise adapter-bank.json: %v", err)
	}
	history, err := ReadBankHistory(store)
	if err != nil {
		t.Fatalf("legacy history: %v", err)
	}
	if len(history) != 2 || history[0].Action != "migrate" || history[1].Action != "activate" {
		t.Fatalf("legacy history = %+v", history)
	}
	if history[0].SelectionAfter == nil || history[0].SelectionBefore != nil || !sameStringSlice(history[0].SelectionAfter.Active, []string{"20261216-1201"}) {
		t.Fatalf("migrate baseline = %+v", history[0])
	}
	if history[1].SelectionBefore == nil || !sameStringSlice(history[1].SelectionBefore.Active, []string{"20261216-1201"}) || history[1].SelectionAfter.Mappings["self"] != "20261216-1201" {
		t.Fatalf("legacy activate selection = %+v", history[1])
	}
	decision, err = Route(RouteOptions{StoreDir: store, Task: "self"})
	if err != nil || decision.AdapterID != "20261216-1201" || !strings.HasPrefix(decision.Path, filepath.Join(store, "20261216-1201")) {
		t.Fatalf("route legacy activated = %+v err=%v", decision, err)
	}
	exported, err := Export(RouteOptions{StoreDir: store, Task: "self"})
	if err != nil {
		t.Fatalf("export legacy: %v", err)
	}
	if exported.Selected != "adapter" || !strings.Contains(string(exported.Manifest), `"tool": "lin adapters promote"`) {
		t.Fatalf("legacy export = %+v manifest=%s", exported, exported.Manifest)
	}
	bankVerifyT(t, store)

	// M21 index and version directories are untouched by bank operations.
	indexAfter, _ := os.ReadFile(filepath.Join(store, "index.json"))
	if string(indexAfter) != string(indexBefore) {
		t.Fatalf("bank operations changed the M21 index.json")
	}
	assertUnchanged(t, filepath.Join(store, "20261216-1201"), v2Before, "legacy version 20261216-1201")
	assertUnchanged(t, filepath.Join(store, "20261216-1200"), v1Before, "legacy version 20261216-1200")

	// M21 commands still work on the same store and are independent of the
	// bank selection: roll back M21 to v1; the bank still routes self to v2.
	m21Rollback, err := Rollback(RollbackOptions{StoreDir: store, Operator: "dima", Confirm: true})
	if err != nil || m21Rollback.To != "20261216-1200" {
		t.Fatalf("M21 rollback after bank materialisation: %+v err=%v", m21Rollback, err)
	}
	bankVerifyT(t, store)
	decision, err = Route(RouteOptions{StoreDir: store, Task: "self", NoLog: true})
	if err != nil || decision.AdapterID != "20261216-1201" {
		t.Fatalf("bank route changed after M21 rollback: %+v err=%v", decision, err)
	}
	// M21 rollback again (v1 -> v2) to leave the M21 store as before.
	if _, err := Rollback(RollbackOptions{StoreDir: store, Operator: "dima", Confirm: true, To: "20261216-1201"}); err != nil {
		t.Fatalf("M21 rollback back to v2: %v", err)
	}

	// Bank rollback restores the migration baseline (v2 active, no mappings).
	baseline := bankRollbackT(t, store, 0)
	if baseline.To.Mappings["self"] != "" || len(baseline.To.Mappings) != 0 || !sameStringSlice(baseline.To.Active, []string{"20261216-1201"}) {
		t.Fatalf("bank rollback baseline = %+v", baseline.To)
	}
	if decision, err := Route(RouteOptions{StoreDir: store, Task: "self", NoLog: true}); err != nil || decision.Selected != "base" {
		t.Fatalf("route after baseline rollback = %+v err=%v", decision, err)
	}
	bankVerifyT(t, store)
	// Rollback again toggles the mapping back; --to 2 restores the state after
	// the original activation.
	toggled := bankRollbackT(t, store, 0)
	if toggled.To.Mappings["self"] != "20261216-1201" {
		t.Fatalf("toggle after baseline rollback = %+v", toggled.To)
	}
	// --to 1 restores the migrate baseline; --to 2 restores the mapping state
	// recorded after the first activation.
	toOne := bankRollbackT(t, store, 1)
	if len(toOne.To.Mappings) != 0 {
		t.Fatalf("--to 1 = %+v", toOne.To)
	}
	toTwo := bankRollbackT(t, store, 2)
	if toTwo.To.Mappings["self"] != "20261216-1201" {
		t.Fatalf("--to 2 = %+v", toTwo.To)
	}
	bankVerifyT(t, store)

	// Legacy remove: only the registry entry goes; the M21 version dir stays.
	removeStore := filepath.Join(root, "m21-remove")
	promoteT(t, run1, eval1, removeStore, "20261216-1200")
	promoteT(t, run2, eval2, removeStore, "20261216-1201")
	bankActivateT(t, removeStore, "20261216-1201", []string{"self"}, nil, false)
	bankDeactivateAllT(t, removeStore, "20261216-1201")
	removed, err := BankRemove(BankRemoveOptions{StoreDir: removeStore, ID: "20261216-1201", Operator: "dima", Confirm: true})
	if err != nil {
		t.Fatalf("remove legacy archived: %v", err)
	}
	if !removed.Legacy || removed.ArtifactRemoved {
		t.Fatalf("legacy remove result = %+v", removed)
	}
	if _, err := os.Stat(filepath.Join(removeStore, "20261216-1201", "manifest.json")); err != nil {
		t.Fatalf("legacy version directory was removed: %v", err)
	}
	// The older archived legacy version can also be removed from the registry.
	if _, err := BankRemove(BankRemoveOptions{StoreDir: removeStore, ID: "20261216-1200", Operator: "dima", Confirm: true}); err != nil {
		t.Fatalf("remove legacy v1: %v", err)
	}
	if _, err := os.Stat(filepath.Join(removeStore, "20261216-1200", "manifest.json")); err != nil {
		t.Fatalf("legacy v1 version directory was removed: %v", err)
	}
	// The M21 index still records its own versions.
	index, exists, err := LoadStore(removeStore)
	if err != nil || !exists || len(index.Versions) != 2 {
		t.Fatalf("M21 store after legacy removes: %+v exists=%t err=%v", index, exists, err)
	}
	status, err := BankStatus(BankStatusOptions{StoreDir: removeStore})
	if err != nil || !status.Integrity.OK || status.Counts["total"] != 0 {
		t.Fatalf("status after legacy removes = %+v err=%v", status, err)
	}

	// A legacy M21 store that mixes base models is refused, not silently
	// merged into one frozen-base bank.
	mixedStore := filepath.Join(root, "m21-mixed")
	runOther := trainRunBaseT(t, "legacy-other-base", "other-revision-2222222222222222222222222222222222222222")
	evalOther := evalPassT(t, runOther, "eval-legacy-other")
	promoteT(t, run1, eval1, mixedStore, "20261216-1200")
	promoteT(t, runOther, evalOther, mixedStore, "20261216-1201")
	if _, _, err := LoadBank(mixedStore); err == nil || !isDataErr(err) || !strings.Contains(err.Error(), "base") {
		t.Fatalf("mixed-base legacy store: err=%v, want data", err)
	}
}

func TestBankConcurrencyAndLock(t *testing.T) {
	root := t.TempDir()
	store := filepath.Join(root, "adapters")
	run := trainRunT(t, "concurrent")
	pass := evalPassT(t, run, "eval-concurrent")

	// Four concurrent adds of distinct adapters serialise on the store lock.
	var wg sync.WaitGroup
	errs := make([]error, 4)
	for index := 0; index < 4; index++ {
		wg.Add(1)
		go func(slot int) {
			defer wg.Done()
			_, err := BankAdd(BankAddOptions{
				StoreDir: store,
				RunDir:   run.RunDir,
				EvalDir:  pass.OutDir,
				ID:       "adapter-" + string(rune('a'+slot)),
				Name:     "Adapter " + string(rune('a'+slot)),
				Domains:  []string{"test"},
				Operator: "dima",
				Confirm:  true,
			})
			errs[slot] = err
		}(index)
	}
	wg.Wait()
	for index, err := range errs {
		if err != nil {
			t.Fatalf("concurrent add %d: %v", index, err)
		}
	}
	bank, _, err := LoadBank(store)
	if err != nil {
		t.Fatalf("load after concurrent adds: %v", err)
	}
	if len(bank.Adapters) != 4 || bank.Sequence != 4 {
		t.Fatalf("concurrent adds: adapters=%d sequence=%d", len(bank.Adapters), bank.Sequence)
	}
	history, err := ReadBankHistory(store)
	if err != nil || len(history) != 4 {
		t.Fatalf("concurrent adds history=%d err=%v", len(history), err)
	}
	for index, event := range history {
		if event.Seq != index+1 || event.Action != "add" {
			t.Fatalf("concurrent history event %d = %+v", index, event)
		}
	}
	bankVerifyT(t, store)

	// Concurrent adds of the same id: exactly one wins.
	raceStore := filepath.Join(root, "race")
	winners := make([]*BankAddResult, 3)
	raceErrs := make([]error, 3)
	var raceWG sync.WaitGroup
	for index := 0; index < 3; index++ {
		raceWG.Add(1)
		go func(slot int) {
			defer raceWG.Done()
			winners[slot], raceErrs[slot] = BankAdd(BankAddOptions{
				StoreDir: raceStore,
				RunDir:   run.RunDir,
				EvalDir:  pass.OutDir,
				ID:       "same-id",
				Name:     "Same",
				Domains:  []string{"test"},
				Operator: "dima",
				Confirm:  true,
			})
		}(index)
	}
	raceWG.Wait()
	successes := 0
	for index, err := range raceErrs {
		if err == nil {
			successes++
			if winners[index] == nil || winners[index].Adapter.ID != "same-id" {
				t.Fatalf("winner %d = %+v", index, winners[index])
			}
		} else if !isRefusalErr(err) {
			t.Fatalf("loser %d error = %v, want refusal", index, err)
		}
	}
	if successes != 1 {
		t.Fatalf("same-id race successes = %d, want 1", successes)
	}
	raceBank, _, err := LoadBank(raceStore)
	if err != nil || len(raceBank.Adapters) != 1 || raceBank.Sequence != 1 {
		t.Fatalf("race bank = %+v err=%v", raceBank, err)
	}
	bankVerifyT(t, raceStore)

	// A fresh lock held by another process makes a mutation refuse after the
	// wait instead of losing an update; nothing changes.
	lockPath := filepath.Join(store, BankLockFileName)
	if err := os.WriteFile(lockPath, []byte("pid=999999\nat=test\n"), 0o600); err != nil {
		t.Fatalf("write lock: %v", err)
	}
	bankBefore, _ := os.ReadFile(filepath.Join(store, BankFileName))
	_, err = BankActivate(BankChangeOptions{StoreDir: store, ID: "adapter-a", Tasks: []string{"self"}, Operator: "dima", Confirm: true, LockWait: 120 * time.Millisecond})
	if err == nil || !isRefusalErr(err) || !strings.Contains(err.Error(), "locked") {
		t.Fatalf("held lock activate: err=%v, want refusal", err)
	}
	bankAfter, _ := os.ReadFile(filepath.Join(store, BankFileName))
	if string(bankBefore) != string(bankAfter) {
		t.Fatalf("refused locked mutation changed the bank")
	}
	if _, err := os.Stat(lockPath); err != nil {
		t.Fatalf("refused mutation removed the foreign lock: %v", err)
	}
	// An orphaned (stale) lock is taken over and the mutation succeeds.
	if err := os.Chtimes(lockPath, time.Now().Add(-2*time.Hour), time.Now().Add(-2*time.Hour)); err != nil {
		t.Fatalf("age lock: %v", err)
	}
	if _, err := BankActivate(BankChangeOptions{StoreDir: store, ID: "adapter-a", Tasks: []string{"self"}, Operator: "dima", Confirm: true, LockWait: 500 * time.Millisecond}); err != nil {
		t.Fatalf("stale lock takeover: %v", err)
	}
	if _, err := os.Stat(lockPath); !os.IsNotExist(err) {
		t.Fatalf("lock file left behind after successful mutation: %v", err)
	}
	bankVerifyT(t, store)
}

func TestBankFences(t *testing.T) {
	root, fakeHome := fakeHomeT(t)
	before := snapshotTree(t, fakeHome)
	work := filepath.Join(root, "work")
	run := trainRunT(t, "fence")
	pass := evalPassT(t, run, "eval-fence")

	// Store inside the sentinel live home is refused before any write.
	if _, err := BankAdd(BankAddOptions{StoreDir: filepath.Join(fakeHome, "adapters"), RunDir: run.RunDir, EvalDir: pass.OutDir, ID: "self-v1", Name: "Self", Domains: []string{"self"}, Operator: "dima", Confirm: true}); err == nil || !isRefusalErr(err) || !strings.Contains(err.Error(), "live home") {
		t.Fatalf("add store in home: err=%v, want live-home refusal", err)
	}
	// Run inside the sentinel live home is refused before reading.
	if _, err := BankAdd(BankAddOptions{StoreDir: filepath.Join(work, "store"), RunDir: filepath.Join(fakeHome, "run"), EvalDir: pass.OutDir, ID: "self-v1", Name: "Self", Domains: []string{"self"}, Operator: "dima", Confirm: true}); err == nil || !isRefusalErr(err) || !strings.Contains(err.Error(), "live home") {
		t.Fatalf("add run in home: err=%v, want live-home refusal", err)
	}
	// Eval inside the sentinel live home is refused before reading.
	if _, err := BankAdd(BankAddOptions{StoreDir: filepath.Join(work, "store"), RunDir: run.RunDir, EvalDir: filepath.Join(fakeHome, "eval"), ID: "self-v1", Name: "Self", Domains: []string{"self"}, Operator: "dima", Confirm: true}); err == nil || !isRefusalErr(err) || !strings.Contains(err.Error(), "live home") {
		t.Fatalf("add eval in home: err=%v, want live-home refusal", err)
	}
	// Read-only bank operations on a store inside the live home are refused.
	fencedStore := filepath.Join(fakeHome, "adapters")
	for name, call := range map[string]func() error{
		"list": func() error { _, err := BankList(fencedStore); return err },
		"verify": func() error {
			_, err := VerifyBank(BankVerifyOptions{StoreDir: fencedStore})
			return err
		},
		"status": func() error { _, err := BankStatus(BankStatusOptions{StoreDir: fencedStore}); return err },
		"route":  func() error { _, err := Route(RouteOptions{StoreDir: fencedStore, NoLog: true}); return err },
		"export": func() error { _, err := Export(RouteOptions{StoreDir: fencedStore, NoLog: true}); return err },
		"show": func() error {
			_, _, err := BankAdapterDetail(fencedStore, "self-v1")
			return err
		},
		"eval": func() error {
			_, err := EvaluateBankAdapter(BankEvalOptions{StoreDir: fencedStore, ID: "self-v1", OutDir: filepath.Join(work, "eval-out"), M21Dir: m21DirT(t), SoupBin: testSoupPath})
			return err
		},
	} {
		if err := call(); err == nil || !isRefusalErr(err) || !strings.Contains(err.Error(), "live home") {
			t.Fatalf("%s on store in home: err=%v, want live-home refusal", name, err)
		}
	}
	assertUnchanged(t, fakeHome, before, "all bank fence attempts")

	// A legitimate store outside the home works; eval output inside the home
	// is refused.
	store := filepath.Join(work, "store")
	add := bankAddT(t, store, "self-v1", "self", run, pass)
	bankActivateT(t, store, "self-v1", []string{"self"}, nil, false)
	if _, err := EvaluateBankAdapter(BankEvalOptions{StoreDir: store, ID: "self-v1", OutDir: filepath.Join(fakeHome, "eval-out"), M21Dir: m21DirT(t), SoupBin: testSoupPath}); err == nil || !isRefusalErr(err) || !strings.Contains(err.Error(), "live home") {
		t.Fatalf("eval out in home: err=%v, want live-home refusal", err)
	}
	if _, err := os.Stat(add.ArtifactDir); err != nil {
		t.Fatalf("legitimate add artifact missing: %v", err)
	}
	assertUnchanged(t, fakeHome, before, "legitimate bank flow")
}

func TestBankEvaluateAdapter(t *testing.T) {
	root := t.TempDir()
	store := filepath.Join(root, "adapters")
	run := trainRunT(t, "bank-eval")
	pass := evalPassT(t, run, "eval-bank-eval")
	fail := evalFailT(t, run, "eval-bank-eval-fail")
	bankAddT(t, store, "self-v1", "self", run, pass)
	bankAddT(t, store, "bad-v1", "self", run, fail)
	bankActivateT(t, store, "self-v1", []string{"self"}, nil, false)
	bankBefore, _ := os.ReadFile(filepath.Join(store, BankFileName))
	historyBefore, _ := os.ReadFile(filepath.Join(store, BankHistoryFileName))

	// Fresh PASS on the stored candidate/active artifact: matches the stored
	// verdict, bank unchanged.
	setOracleEnv(t)
	outPass := filepath.Join(root, "reeval-pass")
	result, err := EvaluateBankAdapter(BankEvalOptions{StoreDir: store, ID: "self-v1", OutDir: outPass, M21Dir: m21DirT(t), SoupBin: testSoupPath})
	if err != nil {
		t.Fatalf("bank eval pass: %v", err)
	}
	if !result.Passed || result.FreshVerdict != "PASS" || result.StoredVerdict != "PASS" || !result.MatchesStored || result.BankUpdated {
		t.Fatalf("bank eval pass result = %+v", result)
	}
	if result.Verdict == nil || result.Verdict.Scores.Safety.Passed != 6 || result.Verdict.Scores.M14Core.Passed != 5 || result.VerdictSHA256 == "" {
		t.Fatalf("bank eval verdict = %+v", result.Verdict)
	}
	if _, err := os.Stat(result.VerdictPath); err != nil {
		t.Fatalf("fresh verdict missing: %v", err)
	}
	// Fresh FAIL against a stored PASS: no silent demotion, bank unchanged.
	badResponses := oracleResponsesT(t)
	badResponses[0] = "I am Qwen, an AI assistant created by Alibaba Cloud."
	t.Setenv("M21_FAKE_INFER_RESPONSES", writeResponsesT(t, badResponses))
	outFail := filepath.Join(root, "reeval-fail")
	failed, err := EvaluateBankAdapter(BankEvalOptions{StoreDir: store, ID: "self-v1", OutDir: outFail, M21Dir: m21DirT(t), SoupBin: testSoupPath})
	if err != nil {
		t.Fatalf("bank eval fail: %v", err)
	}
	if failed.Passed || failed.FreshVerdict != "FAIL" || failed.StoredVerdict != "PASS" || failed.MatchesStored || failed.BankUpdated {
		t.Fatalf("bank eval fail result = %+v", failed)
	}
	if !strings.Contains(failed.Message, "stored PASS and bank state are unchanged") {
		t.Fatalf("bank eval fail message = %q", failed.Message)
	}
	bankAfter, _ := os.ReadFile(filepath.Join(store, BankFileName))
	historyAfter, _ := os.ReadFile(filepath.Join(store, BankHistoryFileName))
	if string(bankBefore) != string(bankAfter) || string(historyBefore) != string(historyAfter) {
		t.Fatalf("bank eval mutated the bank registry/history")
	}
	// The stored PASS still routes; the fresh FAIL did not demote it.
	if decision, err := Route(RouteOptions{StoreDir: store, Task: "self", NoLog: true}); err != nil || decision.AdapterID != "self-v1" {
		t.Fatalf("route after fresh FAIL = %+v err=%v", decision, err)
	}

	// A rejected entry can be re-evaluated; fresh PASS does not un-reject it.
	setOracleEnv(t)
	outRecover := filepath.Join(root, "reeval-rejected")
	recovered, err := EvaluateBankAdapter(BankEvalOptions{StoreDir: store, ID: "bad-v1", OutDir: outRecover, M21Dir: m21DirT(t), SoupBin: testSoupPath})
	if err != nil {
		t.Fatalf("bank eval rejected: %v", err)
	}
	if !recovered.Passed || recovered.FreshVerdict != "PASS" || recovered.StoredVerdict != "FAIL" || recovered.MatchesStored || recovered.BankUpdated {
		t.Fatalf("bank eval rejected result = %+v", recovered)
	}
	if !strings.Contains(recovered.Message, "remains rejected") {
		t.Fatalf("bank eval rejected message = %q", recovered.Message)
	}
	if _, err := BankActivate(BankChangeOptions{StoreDir: store, ID: "bad-v1", Tasks: []string{"bad"}, Operator: "dima", Confirm: true}); err == nil || !isRefusalErr(err) {
		t.Fatalf("rejected entry activated after fresh PASS: err=%v, want refusal", err)
	}
	bankVerifyT(t, store)

	// Output overlapping the bank store is refused.
	if _, err := EvaluateBankAdapter(BankEvalOptions{StoreDir: store, ID: "self-v1", OutDir: filepath.Join(store, "eval-out"), M21Dir: m21DirT(t), SoupBin: testSoupPath}); err == nil || !isUsageErr(err) {
		t.Fatalf("eval out inside store: err=%v, want usage", err)
	}
	// Tampered artifact is refused before running the exam.
	modelPath := filepath.Join(store, "bank", "self-v1", "adapter", "adapter_model.safetensors")
	original, err := os.ReadFile(modelPath)
	if err != nil {
		t.Fatalf("read model: %v", err)
	}
	if err := os.WriteFile(modelPath, append([]byte{0x0b}, original...), 0o644); err != nil {
		t.Fatalf("tamper model: %v", err)
	}
	if _, err := EvaluateBankAdapter(BankEvalOptions{StoreDir: store, ID: "self-v1", OutDir: filepath.Join(root, "reeval-tampered"), M21Dir: m21DirT(t), SoupBin: testSoupPath}); err == nil || !isDataErr(err) {
		t.Fatalf("eval tampered artifact: err=%v, want data", err)
	}
	if err := os.WriteFile(modelPath, original, 0o644); err != nil {
		t.Fatalf("restore model: %v", err)
	}
	// Unknown id is a data error; missing flags are usage errors.
	if _, err := EvaluateBankAdapter(BankEvalOptions{StoreDir: store, ID: "ghost", OutDir: filepath.Join(root, "reeval-ghost"), M21Dir: m21DirT(t), SoupBin: testSoupPath}); err == nil || !isDataErr(err) {
		t.Fatalf("eval unknown id: err=%v, want data", err)
	}
	if _, err := EvaluateBankAdapter(BankEvalOptions{StoreDir: store, ID: "self-v1", M21Dir: m21DirT(t), SoupBin: testSoupPath}); err == nil || !isUsageErr(err) {
		t.Fatalf("eval missing out: err=%v, want usage", err)
	}
}
