package adapters

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/linhome/lin/internal/journal"
)

// BankAddOptions configures `lin adapters bank add` / `import`: importing a
// trained M21 run plus its eval verdict into the adapter bank.
type BankAddOptions struct {
	StoreDir     string
	RunDir       string
	EvalDir      string
	ID           string
	Name         string
	Description  string
	Domains      []string
	BaseModel    string
	BaseRevision string
	Operator     string
	Confirm      bool
	Now          func() time.Time
	LockWait     time.Duration
}

// BankAddResult is the outcome of adding one adapter. Status is candidate for
// an eval PASS or rejected for an eval FAIL; a rejected entry is recorded as
// evidence and cannot be activated.
type BankAddResult struct {
	SchemaVersion  int              `json:"schemaVersion"`
	Tool           string           `json:"tool"`
	ToolVersion    string           `json:"toolVersion"`
	Adapter        BankAdapterView  `json:"adapter"`
	Status         string           `json:"status"`
	EvalVerdict    string           `json:"evalVerdict"`
	EvalPassed     bool             `json:"evalPassed"`
	Store          string           `json:"store"`
	BankPath       string           `json:"bankPath"`
	ArtifactDir    string           `json:"artifactDir"`
	AdapterDir     string           `json:"adapterDir"`
	ManifestPath   string           `json:"manifestPath"`
	ManifestSHA256 string           `json:"manifestSha256"`
	Sequence       int              `json:"sequence"`
	Selection      BankSelection    `json:"selection"`
	Migrated       bool             `json:"migrated,omitempty"`
	HistoryEvent   BankHistoryEvent `json:"historyEvent"`
	Next           string           `json:"next,omitempty"`
	Message        string           `json:"message,omitempty"`
}

// BankAdd imports a trained M21 run and its eval verdict into an immutable
// bank-owned artifact bundle. An eval PASS becomes a candidate; an eval FAIL
// becomes a rejected entry (auditable, never activatable). It refuses stale or
// mismatched evidence, tampered adapter files, a base mismatch against the
// bank pin, an existing id/artifact directory and stores overlapping a live
// home.
func BankAdd(opts BankAddOptions) (*BankAddResult, error) {
	operator, err := normalizeBankOperator(opts.Operator)
	if err != nil {
		return nil, err
	}
	if !opts.Confirm {
		return nil, journal.Refusalf("adapters: bank add requires explicit operator confirmation (--confirm); agents must not add adapters")
	}
	id, err := normalizeBankID(opts.ID)
	if err != nil {
		return nil, err
	}
	name, err := normalizeBankText(opts.Name, "name", maxBankName, true)
	if err != nil {
		return nil, err
	}
	description, err := normalizeBankText(opts.Description, "description", maxBankDesc, false)
	if err != nil {
		return nil, err
	}
	domains, err := normalizeBankTags(opts.Domains, "domain", true, maxBankDomains)
	if err != nil {
		return nil, err
	}
	storeAbs, err := fenceWrite(opts.StoreDir, "adapter bank store")
	if err != nil {
		return nil, err
	}
	runAbs, err := fenceRead(opts.RunDir, "run directory")
	if err != nil {
		return nil, err
	}
	evalAbs, err := fenceRead(opts.EvalDir, "eval evidence")
	if err != nil {
		return nil, err
	}
	if journal.IsPathWithin(storeAbs, runAbs) || journal.IsPathWithin(runAbs, storeAbs) ||
		journal.IsPathWithin(storeAbs, evalAbs) || journal.IsPathWithin(evalAbs, storeAbs) {
		return nil, journal.Usagef("adapters: bank store %s must not overlap the run or eval directory", storeAbs)
	}
	manifest, runSHA, err := loadRunEvidence(runAbs)
	if err != nil {
		return nil, err
	}
	verdict, verdictSHA, verdictPath, err := loadEvalEvidence(evalAbs)
	if err != nil {
		return nil, err
	}
	files, err := verifyRunAdapterFiles(manifest, runAbs)
	if err != nil {
		return nil, err
	}
	if err := checkRunEvalBinding(manifest, runSHA, files, verdict); err != nil {
		return nil, err
	}
	base := newBankBase(manifest.BaseModel, manifest.BaseRevision, manifest.BaseRevisionSource)
	if err := base.validate(); err != nil {
		return nil, journal.Dataf("adapters: run does not pin a usable base: %v", err)
	}
	if expected := strings.TrimSpace(opts.BaseModel); expected != "" && expected != base.Model {
		return nil, journal.Dataf("adapters: run base model %q does not match expected --base-model %q", base.Model, expected)
	}
	if expected := strings.TrimSpace(opts.BaseRevision); expected != "" && expected != base.Revision {
		return nil, journal.Dataf("adapters: run base revision %s does not match expected --base-revision %s", shortHash(base.Revision, 12), shortHash(expected, 12))
	}
	now := nowUTC(opts.Now)
	entry, err := assembleBankEntry(manifest, runSHA, verdict, verdictSHA, base, files, id, name, description, domains, now, operator, runAbs, evalAbs)
	if err != nil {
		return nil, err
	}
	entry.Artifact.Path = bankArtifactRelPath(id)
	entry.Artifact.AdapterPath = bankAdapterRelPath(id)
	entry.Artifact.ManifestPath = bankManifestRelPath(id)

	mutation, err := beginBankMutation(storeAbs, opts.LockWait)
	if err != nil {
		return nil, err
	}
	defer mutation.close()
	if !mutation.info.Exists && !mutation.info.Legacy {
		if err := ensureAdoptableBankStore(mutation.storeDir); err != nil {
			return nil, err
		}
	}
	for _, existing := range mutation.bank.Adapters {
		if existing.ID == id {
			return nil, journal.Refusalf("adapters: adapter %q already exists in the bank", id)
		}
	}
	if mutation.bank.Base != nil && !sameBase(*mutation.bank.Base, base) {
		return nil, journal.Refusalf("adapters: refusing to add adapter %q: base %s @ %s does not match the pinned bank base %s @ %s", id, base.Model, shortHash(base.Revision, 12), mutation.bank.Base.Model, shortHash(mutation.bank.Base.Revision, 12))
	}
	targetDir := filepath.Join(mutation.storeDir, BankArtifactsDirName, id)
	if _, statErr := os.Lstat(targetDir); statErr == nil {
		return nil, journal.Refusalf("adapters: refusing to overwrite existing adapter artifact directory %s", targetDir)
	} else if !os.IsNotExist(statErr) {
		return nil, fmt.Errorf("adapters: stat adapter artifact directory: %w", statErr)
	}
	manifestSHA, err := publishBankArtifact(mutation.storeDir, id, &entry, runAbs, verdictPath, runSHA, verdictSHA, operator)
	if err != nil {
		return nil, err
	}
	entry.Hashes.ManifestSHA256 = manifestSHA
	entry.Artifact.ManifestSHA256 = manifestSHA
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.RemoveAll(targetDir)
		}
	}()
	if mutation.bank.Base == nil {
		mutation.bank.Base = &base
	}
	probe := *mutation.bank
	probe.Adapters = append(append([]BankAdapter{}, mutation.bank.Adapters...), entry)
	probe.Adapters[len(probe.Adapters)-1].Hashes.ManifestSHA256 = manifestSHA
	probe.Adapters[len(probe.Adapters)-1].Artifact.ManifestSHA256 = manifestSHA
	if problems := bankStructureProblems(&probe); len(problems) > 0 {
		return nil, journal.Dataf("adapters: imported evidence failed verification: %s", strings.Join(problems, "; "))
	}
	if problems := verifyBankEntry(mutation.storeDir, &probe, &probe.Adapters[len(probe.Adapters)-1]); len(problems) > 0 {
		return nil, journal.Dataf("adapters: imported evidence failed verification: %s", strings.Join(problems, "; "))
	}
	before := selectionFor(mutation.bank)
	migrated, _ := mutation.materialize(operator, now, before)
	if mutation.bank.Base == nil {
		mutation.bank.Base = &base
	}
	if mutation.bank.CreatedAt == "" {
		mutation.bank.CreatedAt = now
	}
	mutation.bank.Adapters = append(mutation.bank.Adapters, entry)
	event := mutation.recordEvent(now, BankHistoryEvent{
		Action:                 "add",
		Operator:               operator,
		AdapterID:              id,
		Name:                   name,
		Status:                 entry.Status,
		EvalVerdict:            entry.Eval.Verdict,
		ArtifactManifestSHA256: manifestSHA,
	})
	if err := mutation.commit(now); err != nil {
		_ = os.RemoveAll(targetDir)
		cleanup = false
		return nil, err
	}
	cleanup = false
	view := bankAdapterView(mutation.bank, mutation.storeDir, &mutation.bank.Adapters[len(mutation.bank.Adapters)-1])
	result := &BankAddResult{
		SchemaVersion:  BankSchemaVersion,
		Tool:           "lin adapters bank add",
		ToolVersion:    ToolVersion,
		Adapter:        view,
		Status:         entry.Status,
		EvalVerdict:    entry.Eval.Verdict,
		EvalPassed:     entry.Eval.Verdict == "PASS",
		Store:          mutation.storeDir,
		BankPath:       filepath.Join(mutation.storeDir, BankFileName),
		ArtifactDir:    view.ArtifactDir,
		AdapterDir:     view.AdapterDir,
		ManifestPath:   view.ManifestFile,
		ManifestSHA256: manifestSHA,
		Sequence:       mutation.bank.Sequence,
		Selection:      selectionFor(mutation.bank),
		Migrated:       migrated,
		HistoryEvent:   event,
	}
	if entry.Eval.Verdict == "PASS" {
		result.Next = "lin adapters bank activate " + id + " --task <tag> --store " + mutation.storeDir + " --operator <name> --confirm"
		result.Message = "adapter imported as candidate; activation requires operator confirmation"
	} else {
		result.Message = "adapter recorded as rejected (eval FAIL); it cannot be activated"
	}
	return result, nil
}

// ensureAdoptableBankStore refuses to create adapter-bank.json inside a
// non-empty directory that is neither an M21 store nor a bank. The transient
// lock and an existing route log are the only files a fresh bank store may
// already contain.
func ensureAdoptableBankStore(storeDir string) error {
	name, err := firstUnknownBankStoreEntry(storeDir)
	if err != nil {
		return fmt.Errorf("adapters: read adapter bank store: %w", err)
	}
	if name != "" {
		return journal.Dataf("adapters: store %s already contains %q but has no adapter-bank.json or M21 index; refusing to adopt an unknown store", storeDir, name)
	}
	return nil
}

// firstUnknownBankStoreEntry returns the first entry in storeDir that is not a
// transient lock or a route log. A missing directory has no unknown entries.
func firstUnknownBankStoreEntry(storeDir string) (string, error) {
	entries, err := os.ReadDir(storeDir)
	if err != nil {
		if os.IsNotExist(err) {
			return "", nil
		}
		return "", err
	}
	for _, entry := range entries {
		switch entry.Name() {
		case BankLockFileName, BankRouteLogFileName:
			continue
		}
		return entry.Name(), nil
	}
	return "", nil
}

// BankImport is an explicit alias for BankAdd (the CLI accepts both spellings).
func BankImport(opts BankAddOptions) (*BankAddResult, error) {
	return BankAdd(opts)
}

// publishBankArtifact copies the verified run/eval evidence into an immutable
// bundle (<store>/bank/<id>/), writes its manifest and renames the temp dir
// into place. It never overwrites an existing artifact directory.
func publishBankArtifact(storeAbs, id string, entry *BankAdapter, runAbs, verdictPath, runSHA, verdictSHA, operator string) (string, error) {
	artifactsRoot := filepath.Join(storeAbs, BankArtifactsDirName)
	if err := os.MkdirAll(artifactsRoot, 0o755); err != nil {
		return "", fmt.Errorf("adapters: create bank artifacts directory: %w", err)
	}
	targetDir := filepath.Join(artifactsRoot, id)
	if _, err := os.Lstat(targetDir); err == nil {
		return "", journal.Refusalf("adapters: refusing to overwrite existing adapter artifact directory %s", targetDir)
	} else if !os.IsNotExist(err) {
		return "", fmt.Errorf("adapters: stat adapter artifact directory: %w", err)
	}
	tmpDir, err := os.MkdirTemp(artifactsRoot, ".tmp-"+id+"-")
	if err != nil {
		return "", fmt.Errorf("adapters: create temporary artifact directory: %w", err)
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.RemoveAll(tmpDir)
		}
	}()
	for _, file := range entry.Artifact.Files {
		source := filepath.Join(runAbs, "adapter", file.Name)
		copied, err := copyFileVerified(source, filepath.Join(tmpDir, "adapter", file.Name), file.SHA256)
		if err != nil {
			return "", journal.Dataf("adapters: copy adapter file %s: %v", file.Name, err)
		}
		copied.Required = file.Required
	}
	if _, err := copyFileVerified(filepath.Join(runAbs, "run-manifest.json"), filepath.Join(tmpDir, "run-manifest.json"), runSHA); err != nil {
		return "", journal.Dataf("adapters: copy run manifest: %v", err)
	}
	if _, err := copyFileVerified(verdictPath, filepath.Join(tmpDir, "eval-verdict.json"), verdictSHA); err != nil {
		return "", journal.Dataf("adapters: copy eval verdict: %v", err)
	}
	artifactManifest := BankArtifactManifest{
		SchemaVersion:         BankSchemaVersion,
		ManifestVersion:       BankManifestVersion,
		Kind:                  BankArtifactKind,
		Tool:                  "lin adapters bank add",
		ToolVersion:           ToolVersion,
		ID:                    entry.ID,
		Name:                  entry.Name,
		Description:           entry.Description,
		Domain:                entry.Domain,
		Domains:               append([]string{}, entry.Domains...),
		StatusAtImport:        entry.Status,
		CreatedAt:             entry.CreatedAt,
		Operator:              operator,
		Base:                  entry.Base,
		Method:                entry.Method,
		Rank:                  entry.Rank,
		LoRA:                  cloneLoRA(entry.LoRA),
		DatasetHash:           entry.DatasetHash,
		Dataset:               entry.Dataset,
		Run:                   entry.Run,
		Eval:                  entry.Eval,
		AdapterFiles:          cloneAdapterFiles(entry.Artifact.Files),
		AdapterModelSHA256:    entry.Hashes.AdapterModelSHA256,
		AdapterConfigSHA256:   entry.Hashes.AdapterConfigSHA256,
		SoupRunSHA256:         entry.Hashes.SoupRunSHA256,
		RunManifestSHA256:     entry.Hashes.RunManifestSHA256,
		EvalVerdictSHA256:     entry.Hashes.EvalVerdictSHA256,
		DatasetManifestSHA256: entry.Hashes.DatasetManifestSHA256,
		SftSHA256:             entry.Hashes.SftSHA256,
		ConfigSHA256:          entry.Hashes.ConfigSHA256,
		PlanSHA256:            entry.Hashes.PlanSHA256,
	}
	if err := writeJSONFile(filepath.Join(tmpDir, "manifest.json"), &artifactManifest); err != nil {
		return "", fmt.Errorf("adapters: write artifact manifest: %w", err)
	}
	manifestSHA, _, err := sha256File(filepath.Join(tmpDir, "manifest.json"))
	if err != nil {
		return "", err
	}
	if _, err := os.Lstat(targetDir); err == nil {
		return "", journal.Refusalf("adapters: refusing to overwrite existing adapter artifact directory %s", targetDir)
	} else if !os.IsNotExist(err) {
		return "", fmt.Errorf("adapters: stat adapter artifact directory: %w", err)
	}
	if err := os.Rename(tmpDir, targetDir); err != nil {
		return "", fmt.Errorf("adapters: publish adapter artifact directory: %w", err)
	}
	cleanup = false
	return manifestSHA, nil
}
