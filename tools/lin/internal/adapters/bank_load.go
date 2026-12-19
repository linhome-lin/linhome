package adapters

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/linhome/lin/internal/journal"
)

// LoadBank reads the M24 adapter-bank registry from storeDir. It is read-only:
// when adapter-bank.json is absent but an M21 index.json with promoted versions
// exists, LoadBank synthesises a legacy view without writing anything (the
// next bank mutation materialises adapter-bank.json). When neither exists it
// returns an empty bank with info.Exists=false.
func LoadBank(storeDir string) (*Bank, BankLoadInfo, error) {
	if strings.TrimSpace(storeDir) == "" {
		return nil, BankLoadInfo{}, journal.Usagef("adapters: bank requires --store <dir>")
	}
	storeAbs, err := fenceRead(storeDir, "adapter bank store")
	if err != nil {
		return nil, BankLoadInfo{}, err
	}
	info := BankLoadInfo{StoreDir: storeAbs, BankPath: filepath.Join(storeAbs, BankFileName)}
	bankInfo, err := os.Lstat(info.BankPath)
	if err == nil {
		if bankInfo.Mode()&os.ModeSymlink != 0 {
			return nil, info, journal.Refusalf("adapters: refusing symlinked adapter bank file %s", info.BankPath)
		}
		if !bankInfo.Mode().IsRegular() {
			return nil, info, journal.Dataf("adapters: adapter bank file %s is not a regular file", info.BankPath)
		}
		data, err := os.ReadFile(info.BankPath)
		if err != nil {
			return nil, info, journal.Dataf("adapters: read adapter bank: %v", err)
		}
		var bank Bank
		if err := readJSONFile(info.BankPath, &bank); err != nil {
			return nil, info, journal.Dataf("adapters: adapter bank %s is invalid: %v", info.BankPath, err)
		}
		if bank.SchemaVersion != BankSchemaVersion || bank.Kind != BankKind {
			return nil, info, journal.Dataf("adapters: %s is not an M24 adapter bank (schemaVersion=%d kind=%q)", info.BankPath, bank.SchemaVersion, bank.Kind)
		}
		if bank.Tool != BankTool {
			return nil, info, journal.Dataf("adapters: adapter bank %s records tool %q (expected %q)", info.BankPath, bank.Tool, BankTool)
		}
		normalizeBankMaps(&bank)
		info.Exists = true
		info.BankSHA256 = sha256Hex(data)
		return &bank, info, nil
	}
	if !os.IsNotExist(err) {
		return nil, info, fmt.Errorf("adapters: stat adapter bank %s: %w", info.BankPath, err)
	}
	// No bank file: try the legacy M21 single-adapter store.
	index, exists, err := LoadStore(storeAbs)
	if err != nil {
		return nil, info, err
	}
	if !exists || len(index.Versions) == 0 {
		return newEmptyBank(), info, nil
	}
	indexPath := filepath.Join(storeAbs, "index.json")
	indexBytes, err := os.ReadFile(indexPath)
	if err != nil {
		return nil, info, journal.Dataf("adapters: read legacy M21 store index: %v", err)
	}
	indexSHA := sha256Hex(indexBytes)
	bank, err := synthesizeLegacyBank(storeAbs, index, indexSHA)
	if err != nil {
		return nil, info, err
	}
	info.Legacy = true
	info.IndexPath = indexPath
	info.IndexSHA256 = indexSHA
	return bank, info, nil
}

// synthesizeLegacyBank builds a read-only bank view from an M21 store index
// and its immutable version directories. The current version becomes the
// active entry; older versions become archived entries. The store must target
// one frozen base (a mixed-base legacy store is refused, not silently merged).
func synthesizeLegacyBank(storeDir string, index *StoreIndex, indexSHA string) (*Bank, error) {
	if strings.TrimSpace(index.Current) == "" {
		return nil, journal.Dataf("adapters: legacy M21 store has no current version; cannot migrate")
	}
	entries := make([]BankAdapter, 0, len(index.Versions))
	var currentBase BankBase
	currentSeen := false
	for _, indexEntry := range index.Versions {
		version := indexEntry.Version
		if !bankIDPattern.MatchString(version) || version == bankReservedID {
			return nil, journal.Dataf("adapters: legacy M21 version %q is not a valid bank adapter id", version)
		}
		versionDir, err := resolveStoreRelative(storeDir, version)
		if err != nil {
			return nil, journal.Dataf("adapters: legacy M21 version %q has an unsafe directory: %v", version, err)
		}
		dirInfo, err := os.Lstat(versionDir)
		if err != nil {
			return nil, journal.Dataf("adapters: legacy M21 version %q directory is missing: %v", version, err)
		}
		if dirInfo.Mode()&os.ModeSymlink != 0 || !dirInfo.IsDir() {
			return nil, journal.Dataf("adapters: legacy M21 version %q directory is not a regular directory", version)
		}
		manifestPath := filepath.Join(versionDir, "manifest.json")
		manifestBytes, err := os.ReadFile(manifestPath)
		if err != nil {
			return nil, journal.Dataf("adapters: legacy M21 version %q manifest is missing: %v", version, err)
		}
		versionManifestSHA := sha256Hex(manifestBytes)
		var versionManifest StoreVersionManifest
		if err := readJSONFile(manifestPath, &versionManifest); err != nil {
			return nil, journal.Dataf("adapters: legacy M21 version %q manifest is invalid: %v", version, err)
		}
		if versionManifest.SchemaVersion != SchemaVersion || versionManifest.Version != version {
			return nil, journal.Dataf("adapters: legacy M21 version %q holds an incompatible manifest (schema=%d version=%q)", version, versionManifest.SchemaVersion, versionManifest.Version)
		}
		if indexEntry.ManifestSHA256 != "" && indexEntry.ManifestSHA256 != versionManifestSHA {
			return nil, journal.Dataf("adapters: legacy M21 index records manifest %s for version %q, but the file hash is %s", shortHash(indexEntry.ManifestSHA256, 12), version, shortHash(versionManifestSHA, 12))
		}
		runManifest, runSHA, err := loadRunEvidence(versionDir)
		if err != nil {
			return nil, journal.Dataf("adapters: legacy M21 version %q run evidence is invalid: %v", version, err)
		}
		verdict, verdictSHA, _, err := loadEvalEvidence(filepath.Join(versionDir, "eval-verdict.json"))
		if err != nil {
			return nil, journal.Dataf("adapters: legacy M21 version %q eval evidence is invalid: %v", version, err)
		}
		if runSHA != versionManifest.Run.ManifestSHA256 {
			return nil, journal.Dataf("adapters: legacy M21 version %q run manifest hash %s does not match its manifest (%s)", version, shortHash(runSHA, 12), shortHash(versionManifest.Run.ManifestSHA256, 12))
		}
		if verdictSHA != versionManifest.Eval.VerdictSHA256 {
			return nil, journal.Dataf("adapters: legacy M21 version %q eval verdict hash %s does not match its manifest (%s)", version, shortHash(verdictSHA, 12), shortHash(versionManifest.Eval.VerdictSHA256, 12))
		}
		if verdict.Verdict != "PASS" || versionManifest.Eval.Verdict != "PASS" {
			return nil, journal.Dataf("adapters: legacy M21 version %q was not promoted on a PASS verdict (verdict=%q manifest=%q)", version, verdict.Verdict, versionManifest.Eval.Verdict)
		}
		if runManifest.RunID != versionManifest.Run.RunID || verdict.Run.RunID != runManifest.RunID {
			return nil, journal.Dataf("adapters: legacy M21 version %q evidence belongs to conflicting run ids", version)
		}
		if runManifest.BaseModel != versionManifest.Adapter.BaseModel || runManifest.BaseRevision != versionManifest.Adapter.BaseRevision {
			return nil, journal.Dataf("adapters: legacy M21 version %q base evidence conflicts with its manifest", version)
		}
		if versionManifest.Adapter.SoupRunID != "" && runManifest.SoupRunID != versionManifest.Adapter.SoupRunID {
			return nil, journal.Dataf("adapters: legacy M21 version %q soup run id conflicts with its manifest", version)
		}
		files := cloneAdapterFiles(versionManifest.Adapter.Files)
		if !sameAdapterFileSets(runManifest.Adapter.Files, files) {
			return nil, journal.Dataf("adapters: legacy M21 version %q adapter file list conflicts with its run manifest", version)
		}
		for _, file := range files {
			if versionManifest.Files["adapter/"+file.Name] != file.SHA256 {
				return nil, journal.Dataf("adapters: legacy M21 version %q file map is missing or disagrees on adapter/%s", version, file.Name)
			}
		}
		if versionManifest.Files["run-manifest.json"] != runSHA {
			return nil, journal.Dataf("adapters: legacy M21 version %q file map disagrees on run-manifest.json", version)
		}
		if versionManifest.Files["eval-verdict.json"] != verdictSHA {
			return nil, journal.Dataf("adapters: legacy M21 version %q file map disagrees on eval-verdict.json", version)
		}
		if err := checkRunEvalBinding(runManifest, runSHA, files, verdict); err != nil {
			return nil, err
		}
		base := newBankBase(versionManifest.Adapter.BaseModel, versionManifest.Adapter.BaseRevision, versionManifest.Adapter.BaseRevisionSource)
		if err := base.validate(); err != nil {
			return nil, journal.Dataf("adapters: legacy M21 version %q has an invalid base pin: %v", version, err)
		}
		name := "M21 adapter " + version
		description := "Migrated view of the M21 single-adapter store version " + version + " (run " + runManifest.RunID + ")"
		entry, err := assembleBankEntry(runManifest, runSHA, verdict, verdictSHA, base, files, version, name, description, []string{"legacy"}, versionManifest.CreatedAt, versionManifest.Operator, "", versionManifest.Eval.EvalDir)
		if err != nil {
			return nil, journal.Dataf("adapters: legacy M21 version %q entry is invalid: %v", version, err)
		}
		entry.Artifact = BankArtifact{
			Path:           version,
			AdapterPath:    version + "/adapter",
			ManifestPath:   version + "/manifest.json",
			ManifestSHA256: versionManifestSHA,
			Files:          cloneAdapterFiles(files),
		}
		entry.Hashes.ManifestSHA256 = versionManifestSHA
		entry.Provenance = BankProvenance{
			Source:      "m21-store",
			Operator:    versionManifest.Operator,
			M21Version:  version,
			IndexSHA256: indexSHA,
		}
		entry.Legacy = true
		entry.ManifestVersion = versionManifest.SchemaVersion
		entry.CreatedAt = versionManifest.CreatedAt
		entry.UpdatedAt = versionManifest.CreatedAt
		entry.Status = BankStatusArchived
		if version == index.Current {
			entry.Status = BankStatusActive
			currentBase = base
			currentSeen = true
		}
		if entry.Hashes.ConfigSHA256 != versionManifest.Training.ConfigSHA256 ||
			entry.Hashes.PlanSHA256 != versionManifest.Training.PlanSHA256 ||
			entry.Hashes.DatasetManifestSHA256 != versionManifest.Dataset.ManifestSHA256 ||
			entry.Hashes.TrainSHA256 != versionManifest.Dataset.TrainSHA256 ||
			entry.Hashes.ValSHA256 != versionManifest.Dataset.ValSHA256 ||
			entry.Hashes.SftSHA256 != versionManifest.Dataset.SftSHA256 {
			return nil, journal.Dataf("adapters: legacy M21 version %q training/dataset hashes conflict with its manifest", version)
		}
		if indexEntry.BaseModel != "" && indexEntry.BaseModel != base.Model {
			return nil, journal.Dataf("adapters: legacy M21 index records base %q for version %q, manifest says %q", indexEntry.BaseModel, version, base.Model)
		}
		if indexEntry.EvalVerdict != "" && indexEntry.EvalVerdict != "PASS" {
			return nil, journal.Dataf("adapters: legacy M21 index records eval %q for version %q", indexEntry.EvalVerdict, version)
		}
		entries = append(entries, entry)
	}
	if !currentSeen {
		return nil, journal.Dataf("adapters: legacy M21 store index current version %q is not in its version list", index.Current)
	}
	for entryIndex := range entries {
		if !sameBase(entries[entryIndex].Base, currentBase) {
			return nil, journal.Dataf("adapters: legacy M21 store mixes base models (version %q is %s @ %s, current %q is %s @ %s); the bank freezes one base, so split the store per base before migrating", entries[entryIndex].ID, entries[entryIndex].Base.Model, shortHash(entries[entryIndex].Base.Revision, 8), index.Current, currentBase.Model, shortHash(currentBase.Revision, 8))
		}
	}
	bank := newEmptyBank()
	bank.Base = &currentBase
	bank.Adapters = entries
	bank.MigratedFrom = &BankMigration{
		Source:         "m21-store-index",
		IndexPath:      "index.json",
		IndexSHA256:    indexSHA,
		LegacyCurrent:  index.Current,
		LegacyPrevious: index.Previous,
	}
	return bank, nil
}

func sameAdapterFileSets(left, right []AdapterFile) bool {
	if len(left) != len(right) {
		return false
	}
	leftByName := adapterFilesByName(left)
	rightByName := adapterFilesByName(right)
	if len(leftByName) != len(left) || len(rightByName) != len(right) {
		return false
	}
	for name, leftFile := range leftByName {
		rightFile, ok := rightByName[name]
		if !ok || leftFile.SHA256 != rightFile.SHA256 || leftFile.Bytes != rightFile.Bytes || leftFile.Required != rightFile.Required {
			return false
		}
	}
	return true
}

// ReadBankHistory returns the append-only bank history events, oldest first.
func ReadBankHistory(storeDir string) ([]BankHistoryEvent, error) {
	fenced, err := fenceRead(storeDir, "adapter bank store")
	if err != nil {
		return nil, err
	}
	path := filepath.Join(fenced, BankHistoryFileName)
	file, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("adapters: open adapter bank history: %w", err)
	}
	defer file.Close()
	var events []BankHistoryEvent
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 0, 64*1024), 4<<20)
	lineNumber := 0
	for scanner.Scan() {
		lineNumber++
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var event BankHistoryEvent
		if err := json.Unmarshal([]byte(line), &event); err != nil {
			return nil, journal.Dataf("adapters: adapter bank history line %d is invalid: %v", lineNumber, err)
		}
		events = append(events, event)
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("adapters: read adapter bank history: %w", err)
	}
	return events, nil
}

// ReadBankRouteLog returns the append-only routing decision log, oldest first.
func ReadBankRouteLog(storeDir string) ([]map[string]any, error) {
	fenced, err := fenceRead(storeDir, "adapter bank store")
	if err != nil {
		return nil, err
	}
	path := filepath.Join(fenced, BankRouteLogFileName)
	file, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("adapters: open adapter bank route log: %w", err)
	}
	defer file.Close()
	var records []map[string]any
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 0, 64*1024), 4<<20)
	lineNumber := 0
	for scanner.Scan() {
		lineNumber++
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var record map[string]any
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			return nil, journal.Dataf("adapters: adapter bank route log line %d is invalid: %v", lineNumber, err)
		}
		records = append(records, record)
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("adapters: read adapter bank route log: %w", err)
	}
	return records, nil
}
