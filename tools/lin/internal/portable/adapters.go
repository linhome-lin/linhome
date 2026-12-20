package portable

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/linhome/lin/internal/journal"
)

// adapterEvidenceFiles is the fixed allowlist of small evidence/manifest files
// inside one adapter artifact directory (bank/<id>/ or a legacy M21 version
// directory). Weight files and datasets are never copied.
var adapterEvidenceFiles = map[string]string{
	"manifest.json":               KindAdapterManifest,
	"run-manifest.json":           KindAdapterEvidence,
	"eval-verdict.json":           KindAdapterEvidence,
	"eval-verdict.md":             KindAdapterEvidence,
	"soup_run.json":               KindAdapterEvidence,
	"dataset/manifest.json":       KindAdapterEvidence,
	"adapter/adapter_config.json": KindAdapterConfig,
	"adapter/soup_run.json":       KindAdapterConfig,
}

var legacyVersionDirPattern = regexp.MustCompile(`^\d{8}-\d{4}$`)
var bankAdapterIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)

// isWeightFileName reports whether a file name is model weight material that
// must never be included in a portable bundle. The evidence manifests carry
// the hashes; --include-weights-metadata adds pointers only.
func isWeightFileName(name string) bool {
	lower := strings.ToLower(name)
	for _, suffix := range []string{".safetensors", ".bin", ".pt", ".pth", ".gguf", ".onnx", ".ckpt", ".h5", ".msgpack", ".model", ".weights"} {
		if strings.HasSuffix(lower, suffix) {
			return true
		}
	}
	return false
}

// adapterBankRegistry mirrors the M24 adapter-bank.json fields M25 needs for
// pins and continuity. Parsing is tolerant of additive fields: M25 does not
// re-implement M24's full integrity verifier, it transports and pins the
// registry/evidence.
type adapterBankRegistry struct {
	SchemaVersion int                `json:"schemaVersion"`
	Kind          string             `json:"kind"`
	Tool          string             `json:"tool"`
	ToolVersion   string             `json:"toolVersion"`
	Base          *adapterBankBase   `json:"base"`
	Adapters      []adapterBankEntry `json:"adapters"`
	Mappings      map[string]string  `json:"mappings"`
	Sessions      map[string]string  `json:"sessions"`
	Sequence      int                `json:"sequence"`
}

type adapterBankBase struct {
	Model       string `json:"model"`
	Revision    string `json:"revision"`
	Hash        string `json:"hash"`
	Fingerprint string `json:"fingerprint"`
}

type adapterBankFile struct {
	Name     string `json:"name"`
	SHA256   string `json:"sha256"`
	Bytes    int64  `json:"bytes"`
	Required bool   `json:"required"`
}

type adapterBankEntry struct {
	ID     string          `json:"id"`
	Name   string          `json:"name"`
	Status string          `json:"status"`
	Base   adapterBankBase `json:"base"`
	Eval   struct {
		Verdict string `json:"verdict"`
		Passed  bool   `json:"passed"`
	} `json:"eval"`
	Artifact struct {
		Path           string            `json:"path"`
		AdapterPath    string            `json:"adapterPath"`
		ManifestPath   string            `json:"manifestPath"`
		ManifestSHA256 string            `json:"manifestSha256"`
		Files          []adapterBankFile `json:"files"`
	} `json:"artifact"`
	Hashes struct {
		AdapterModelSHA256  string `json:"adapterModelSha256"`
		AdapterConfigSHA256 string `json:"adapterConfigSha256"`
		SoupRunSHA256       string `json:"soupRunSha256"`
		RunManifestSHA256   string `json:"runManifestSha256"`
		EvalVerdictSHA256   string `json:"evalVerdictSha256"`
		ManifestSHA256      string `json:"manifestSha256"`
	} `json:"hashes"`
	Legacy bool `json:"legacy,omitempty"`
}

// adapterLegacyIndex mirrors the M21 index.json selection pointer.
type adapterLegacyIndex struct {
	SchemaVersion int    `json:"schemaVersion"`
	Store         string `json:"store"`
	Current       string `json:"current"`
	Previous      string `json:"previous"`
	Versions      []struct {
		Version        string `json:"version"`
		CreatedAt      string `json:"createdAt"`
		RunID          string `json:"runId"`
		EvalVerdict    string `json:"evalVerdict"`
		BaseModel      string `json:"baseModel"`
		Operator       string `json:"operator"`
		ManifestSHA256 string `json:"manifestSha256"`
	} `json:"versions"`
}

// adapterVersionManifest mirrors the M21 per-version manifest subset.
type adapterVersionManifest struct {
	SchemaVersion int    `json:"schemaVersion"`
	Version       string `json:"version"`
	CreatedAt     string `json:"createdAt"`
	Adapter       struct {
		BaseModel          string            `json:"baseModel"`
		BaseRevision       string            `json:"baseRevision"`
		BaseRevisionSource string            `json:"baseRevisionSource"`
		SoupRunID          string            `json:"soupRunId"`
		Files              []adapterBankFile `json:"files"`
	} `json:"adapter"`
	Eval struct {
		Verdict string `json:"verdict"`
	} `json:"eval"`
	Files map[string]string `json:"files"`
}

// adapterScan collects one adapter store's allowlisted evidence and summary.
type adapterScan struct {
	Summary *AdaptersSummary
	Files   []ScannedFile
	Pointer *WeightsPointer
}

// basePinFromRegistry normalises a base pin, computing the documented
// fingerprint when a legacy manifest does not record one.
func basePinFromRegistry(base adapterBankBase) *AdapterBasePin {
	model := strings.TrimSpace(base.Model)
	revision := strings.TrimSpace(base.Revision)
	if model == "" && revision == "" {
		return nil
	}
	pin := &AdapterBasePin{Model: model, Revision: revision, Hash: strings.TrimSpace(base.Hash), Fingerprint: strings.TrimSpace(base.Fingerprint)}
	if pin.Hash == "" {
		pin.Hash = revision
	}
	if pin.Fingerprint == "" && model != "" && revision != "" {
		pin.Fingerprint = sha256Hex([]byte("linhome-base-v1\n" + model + "\n" + revision))
	}
	return pin
}

// adapterAllowlisted reports whether a store-relative path is in the adapter
// export allowlist (registry/history/log or artifact evidence/config).
func adapterAllowlisted(relative string) (string, bool) {
	switch relative {
	case "adapter-bank.json", "index.json":
		return KindAdapterRegistry, true
	case "history.jsonl", "bank-history.jsonl":
		return KindAdapterHistory, true
	case "route-log.jsonl":
		return KindAdapterLog, true
	}
	entryKind, sub := adapterArtifactPath(relative)
	if entryKind == "" {
		return "", false
	}
	if classified, ok := adapterEvidenceFiles[sub]; ok {
		return classified, true
	}
	return "", false
}

// scanAdapterStore reads the adapter store's allowlisted registry/evidence
// files and returns the summary plus a data-only weight pointer when requested.
func scanAdapterStore(storeDir, sourceKind string, includeWeightsMetadata bool, now func() time.Time) (*adapterScan, error) {
	storeAbs := filepath.Clean(storeDir)
	if err := requireRealDir(storeAbs, "adapter store"); err != nil {
		return nil, err
	}
	collected := make(map[string][]byte)
	skippedWeights := make([]SkippedFile, 0)
	skippedOther := 0
	walkErr := filepath.WalkDir(storeAbs, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			return nil
		}
		relative, relErr := filepath.Rel(storeAbs, path)
		if relErr != nil {
			return relErr
		}
		slashRelative := normalizeSlash(relative)
		if entry.Type()&os.ModeSymlink != 0 {
			return journal.Refusalf("portable: refusing symlink in adapter store: %s", slashRelative)
		}
		if !entry.Type().IsRegular() {
			skippedOther++
			return nil
		}
		info, infoErr := entry.Info()
		if infoErr != nil {
			return infoErr
		}
		if !safeRelativePath(slashRelative) {
			return journal.Dataf("portable: adapter store path %q is not a safe relative path", slashRelative)
		}
		if _, allowed := adapterAllowlisted(slashRelative); !allowed {
			if isWeightFileName(filepath.Base(slashRelative)) {
				skippedWeights = append(skippedWeights, SkippedFile{Path: slashRelative, Bytes: info.Size()})
			} else {
				skippedOther++
			}
			return nil
		}
		if info.Size() > MaxFileBytes {
			return journal.Dataf("portable: adapter evidence file %s is %d bytes, over the %d-byte per-file limit", slashRelative, info.Size(), MaxFileBytes)
		}
		data, readErr := os.ReadFile(path)
		if readErr != nil {
			return fmt.Errorf("portable: read adapter file %s: %w", slashRelative, readErr)
		}
		collected[slashRelative] = data
		return nil
	})
	if walkErr != nil {
		if journal.IsData(walkErr) || journal.IsRefusal(walkErr) || journal.IsUsage(walkErr) {
			return nil, walkErr
		}
		return nil, journal.Dataf("portable: collect adapter store %s: %v", storeAbs, walkErr)
	}
	sort.Slice(skippedWeights, func(left, right int) bool { return skippedWeights[left].Path < skippedWeights[right].Path })
	summary, pointerEntries, err := analyzeAdapterFiles(collected)
	if err != nil {
		return nil, err
	}
	sort.Slice(skippedWeights, func(left, right int) bool { return skippedWeights[left].Path < skippedWeights[right].Path })
	summary.StorePath = AdapterStoreDirName
	summary.Source = sourceKind
	summary.SkippedWeightFiles = skippedWeights
	summary.SkippedOtherFiles = skippedOther
	summary.Note = WeightsNote
	summary.Files = len(collected)
	result := &adapterScan{Summary: summary, Files: make([]ScannedFile, 0, len(collected))}
	for relative, data := range collected {
		kind, _ := adapterAllowlisted(relative)
		result.Files = append(result.Files, ScannedFile{Path: relative, Kind: kind, Bytes: int64(len(data)), Sha256: sha256Hex(data), Data: data})
	}
	sort.Slice(result.Files, func(left, right int) bool { return result.Files[left].Path < result.Files[right].Path })
	if includeWeightsMetadata {
		pointer := buildWeightsPointer(summary.Base, pointerEntries, now)
		result.Pointer = pointer
		summary.WeightsMetadata = true
		summary.WeightsPointer = AdapterStoreDirName + "/" + WeightsPointerFileName
		summary.Files++
	}
	return result, nil
}

// analyzeAdapterFiles builds the registry/pin/selection summary from the
// collected allowlisted adapter files. It is shared by export, verify, status
// and continuity so every command derives the same pins.
func analyzeAdapterFiles(collected map[string][]byte) (*AdaptersSummary, []WeightPointerEntry, error) {
	summary := &AdaptersSummary{
		Included:        true,
		Entries:         []AdapterEntryPin{},
		WeightsIncluded: false,
		Mappings:        nil,
		Sessions:        nil,
	}
	pointerEntries := make([]WeightPointerEntry, 0)
	registryBytes, hasBank := collected["adapter-bank.json"]
	indexBytes, hasIndex := collected["index.json"]
	switch {
	case hasBank:
		var registry adapterBankRegistry
		if err := json.Unmarshal(registryBytes, &registry); err != nil {
			return nil, nil, journal.Dataf("portable: adapter-bank.json is invalid: %v", err)
		}
		if registry.SchemaVersion != 1 || registry.Kind != "linhome-adapter-bank" || registry.Tool != "lin adapters bank" {
			return nil, nil, journal.Dataf("portable: adapter-bank.json is not an M24 adapter bank (schemaVersion=%d kind=%q tool=%q)", registry.SchemaVersion, registry.Kind, registry.Tool)
		}
		var basePin *AdapterBasePin
		if registry.Base != nil {
			basePin = basePinFromRegistry(*registry.Base)
		}
		if basePin == nil && len(registry.Adapters) > 0 {
			return nil, nil, journal.Dataf("portable: adapter-bank.json has %d entries but no frozen base pin", len(registry.Adapters))
		}
		if basePin != nil && (strings.TrimSpace(basePin.Model) == "" || strings.TrimSpace(basePin.Revision) == "") {
			return nil, nil, journal.Dataf("portable: adapter-bank.json base pin is incomplete (model=%q revision=%q)", basePin.Model, basePin.Revision)
		}
		summary.Base = basePin
		summary.RegistryPath = "adapter-bank.json"
		summary.RegistrySha256 = sha256Hex(registryBytes)
		for _, entry := range registry.Adapters {
			if strings.TrimSpace(entry.ID) == "" {
				return nil, nil, journal.Dataf("portable: adapter-bank.json has an entry without an id")
			}
			entryBase := basePinFromRegistry(entry.Base)
			if entryBase != nil && basePin != nil && (entryBase.Model != basePin.Model || entryBase.Revision != basePin.Revision) {
				return nil, nil, journal.Dataf("portable: adapter %q base %s @ %s disagrees with the bank base pin %s @ %s", entry.ID, entryBase.Model, entryBase.Revision, basePin.Model, basePin.Revision)
			}
			adapterModelSha := entry.Hashes.AdapterModelSHA256
			if adapterModelSha == "" {
				for _, file := range entry.Artifact.Files {
					if file.Name == "adapter_model.safetensors" {
						adapterModelSha = file.SHA256
					}
				}
			}
			artifactPath := entry.Artifact.Path
			if artifactPath != "" && !safeRelativePath(artifactPath) {
				return nil, nil, journal.Dataf("portable: adapter %q artifact path %q is not a safe store-relative path", entry.ID, artifactPath)
			}
			summary.Entries = append(summary.Entries, AdapterEntryPin{
				ID:                 entry.ID,
				Status:             entry.Status,
				EvalVerdict:        entry.Eval.Verdict,
				EvalPassed:         entry.Eval.Passed,
				AdapterModelSha256: adapterModelSha,
				ArtifactPath:       artifactPath,
				Legacy:             entry.Legacy,
			})
			pointerEntries = append(pointerEntries, buildWeightPointerEntry(entry.ID, artifactPath, adapterModelSha, entry.Base, entry.Artifact.Files, nil))
		}
		summary.Active = activeAdapterIDs(summary.Entries)
		summary.Mappings = copyStringMap(registry.Mappings)
		summary.Sessions = copyStringMap(registry.Sessions)
	case hasIndex:
		var index adapterLegacyIndex
		if err := json.Unmarshal(indexBytes, &index); err != nil {
			return nil, nil, journal.Dataf("portable: index.json is invalid: %v", err)
		}
		if index.SchemaVersion != 1 {
			return nil, nil, journal.Dataf("portable: index.json schemaVersion %d is not supported", index.SchemaVersion)
		}
		if strings.TrimSpace(index.Current) == "" {
			return nil, nil, journal.Dataf("portable: legacy adapter store index.json has no current version")
		}
		seenCurrent := false
		var basePin *AdapterBasePin
		for _, version := range index.Versions {
			if !legacyVersionDirPattern.MatchString(version.Version) {
				return nil, nil, journal.Dataf("portable: legacy adapter version %q is not a YYYYMMDD-HHMM directory", version.Version)
			}
			manifestBytes, ok := collected[version.Version+"/manifest.json"]
			if !ok {
				return nil, nil, journal.Dataf("portable: legacy adapter version %q has no manifest.json in its store", version.Version)
			}
			var manifest adapterVersionManifest
			if err := json.Unmarshal(manifestBytes, &manifest); err != nil {
				return nil, nil, journal.Dataf("portable: legacy adapter version %q manifest.json is invalid: %v", version.Version, err)
			}
			if manifest.SchemaVersion != 1 || manifest.Version != version.Version {
				return nil, nil, journal.Dataf("portable: legacy adapter version %q manifest schema/version mismatch", version.Version)
			}
			versionBase := basePinFromRegistry(adapterBankBase{Model: manifest.Adapter.BaseModel, Revision: manifest.Adapter.BaseRevision})
			if versionBase == nil || strings.TrimSpace(versionBase.Model) == "" || strings.TrimSpace(versionBase.Revision) == "" {
				return nil, nil, journal.Dataf("portable: legacy adapter version %q has no base pin", version.Version)
			}
			entry := AdapterEntryPin{
				ID:           version.Version,
				Status:       "archived",
				EvalVerdict:  manifest.Eval.Verdict,
				EvalPassed:   manifest.Eval.Verdict == "PASS",
				ArtifactPath: version.Version,
				Legacy:       true,
			}
			for _, file := range manifest.Adapter.Files {
				if file.Name == "adapter_model.safetensors" {
					entry.AdapterModelSha256 = file.SHA256
				}
			}
			if version.Version == index.Current {
				entry.Status = "active"
				seenCurrent = true
				basePin = versionBase
			} else if basePin == nil {
				basePin = versionBase
			}
			summary.Entries = append(summary.Entries, entry)
			pointerEntries = append(pointerEntries, buildWeightPointerEntry(entry.ID, version.Version, entry.AdapterModelSha256, adapterBankBase{Model: manifest.Adapter.BaseModel, Revision: manifest.Adapter.BaseRevision}, manifest.Adapter.Files, nil))
		}
		if !seenCurrent {
			return nil, nil, journal.Dataf("portable: legacy adapter store current version %q is not in its version list", index.Current)
		}
		summary.Legacy = true
		summary.Base = basePin
		summary.RegistryPath = "index.json"
		summary.RegistrySha256 = sha256Hex(indexBytes)
		summary.Active = []string{index.Current}
	default:
		return nil, nil, journal.Dataf("portable: adapter store has neither adapter-bank.json nor index.json; refusing to treat an unknown store as an adapter bank")
	}
	sort.Slice(summary.Entries, func(left, right int) bool { return summary.Entries[left].ID < summary.Entries[right].ID })
	sort.Slice(pointerEntries, func(left, right int) bool { return pointerEntries[left].ID < pointerEntries[right].ID })
	return summary, pointerEntries, nil
}

// buildWeightsPointer renders the data-only weight pointer document.
func buildWeightsPointer(base *AdapterBasePin, entries []WeightPointerEntry, now func() time.Time) *WeightsPointer {
	sorted := append([]WeightPointerEntry(nil), entries...)
	sort.Slice(sorted, func(left, right int) bool { return sorted[left].ID < sorted[right].ID })
	return &WeightsPointer{
		SchemaVersion: 1,
		Kind:          WeightsPointerKind,
		Tool:          Tool,
		ToolVersion:   ToolVersion,
		CreatedAt:     nowUTC(now),
		Note:          "Weight-file pointers only (path, expected size and SHA-256 from evidence). No weight bytes are included. Re-fetch or re-attach the files at these paths before running an adapter; verify hashes against the evidence.",
		Base:          base,
		Entries:       sorted,
	}
}

// adapterArtifactPath classifies a store-relative path as belonging to an
// artifact directory (bank/<id>/... or <YYYYMMDD-HHMM>/...), returning the
// entry kind ("bank"|"version") and the sub-path inside it. Root files and
// unrelated paths return "".
func adapterArtifactPath(relative string) (string, string) {
	parts := strings.Split(relative, "/")
	if len(parts) < 2 {
		return "", ""
	}
	if parts[0] == "bank" {
		if len(parts) < 3 || !bankAdapterIDPattern.MatchString(parts[1]) {
			return "", ""
		}
		return "bank", strings.Join(parts[2:], "/")
	}
	if legacyVersionDirPattern.MatchString(parts[0]) {
		return "version", strings.Join(parts[1:], "/")
	}
	return "", ""
}

// activeAdapterIDs returns the sorted active entry ids.
func activeAdapterIDs(entries []AdapterEntryPin) []string {
	active := make([]string, 0)
	for _, entry := range entries {
		if entry.Status == "active" {
			active = append(active, entry.ID)
		}
	}
	sort.Strings(active)
	return active
}

func copyStringMap(values map[string]string) map[string]string {
	if len(values) == 0 {
		return nil
	}
	out := make(map[string]string, len(values))
	for key, value := range values {
		out[key] = value
	}
	return out
}

// buildWeightPointerEntry turns one adapter's evidence file list into a data-only
// weight pointer entry. Only weight-like files are listed; never bytes.
func buildWeightPointerEntry(id, artifactPath, adapterModelSha string, base adapterBankBase, files []adapterBankFile, skipped []SkippedFile) WeightPointerEntry {
	entry := WeightPointerEntry{
		ID:                 id,
		ArtifactPath:       artifactPath,
		AdapterModelSha256: adapterModelSha,
		Base:               basePinFromRegistry(base),
		Files:              make([]WeightFile, 0),
	}
	seen := map[string]bool{}
	for _, file := range files {
		if !isWeightFileName(file.Name) {
			continue
		}
		path := strings.TrimSuffix(artifactPath+"/adapter/"+file.Name, "/")
		if artifactPath == "" {
			path = "adapter/" + file.Name
		}
		seen[path] = true
		entry.Files = append(entry.Files, WeightFile{
			Path:   path,
			Bytes:  file.Bytes,
			Sha256: file.SHA256,
			Note:   "expected weight file from evidence; not included in this bundle",
		})
	}
	for _, skippedFile := range skipped {
		if seen[skippedFile.Path] {
			continue
		}
		if artifactPath != "" && !strings.HasPrefix(skippedFile.Path, artifactPath+"/") {
			continue
		}
		seen[skippedFile.Path] = true
		entry.Files = append(entry.Files, WeightFile{
			Path:  skippedFile.Path,
			Bytes: skippedFile.Bytes,
			Note:  "weight file observed in the source store; not included in this bundle (no evidence hash recorded)",
		})
	}
	sort.Slice(entry.Files, func(left, right int) bool { return entry.Files[left].Path < entry.Files[right].Path })
	return entry
}
