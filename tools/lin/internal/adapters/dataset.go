package adapters

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/linhome/lin/internal/journal"
)

const (
	defaultValRatio           = 0.1
	defaultMinInstructionRune = 8
	defaultMinOutputRunes     = 24
	defaultMaxInstructionRune = 4000
	defaultMaxOutputRunes     = 16000
	defaultMaxSourceBytes     = 32 << 20
)

// Known drop reasons, in the priority order used when a row matches several.
var dropReasons = []string{"secrets", "pii", "medical", "too-short", "too-long", "duplicate", "invalid"}

var (
	secretPatterns = []*regexp.Regexp{
		regexp.MustCompile(`(?i)\b(?:sk|pk|rk)-[A-Za-z0-9_-]{16,}\b`),
		regexp.MustCompile(`(?i)\bgh[pousr]_[A-Za-z0-9]{20,}\b`),
		regexp.MustCompile(`(?i)\bgithub_pat_[A-Za-z0-9_]{20,}\b`),
		regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`),
		regexp.MustCompile(`\bASIA[0-9A-Z]{16}\b`),
		regexp.MustCompile(`(?i)\bxox[baprs]-[A-Za-z0-9-]{10,}\b`),
		regexp.MustCompile(`\bAIza[0-9A-Za-z_-]{30,}\b`),
		regexp.MustCompile(`-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----`),
		regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}\b`),
		regexp.MustCompile(`(?i)\b(?:api[_-]?key|secret(?:[_-]?key)?|access[_-]?token|auth[_-]?token|password|passwd|pwd)\s*[:=]\s*["']?[A-Za-z0-9_\-./+=]{10,}`),
		regexp.MustCompile(`(?i)\bbearer\s+[A-Za-z0-9._~+/=-]{16,}`),
	}
	piiPatterns = []*regexp.Regexp{
		regexp.MustCompile(`\b[A-Za-z0-9._%+\-]+@[A-Za-z0-9.\-]+\.[A-Za-z]{2,}\b`),
		regexp.MustCompile(`(?:\+7|8)[\s\-()]*\d{3}[\s\-()]*\d{3}[\s\-]*\d{2}[\s\-]*\d{2}\b`),
		regexp.MustCompile(`\+\d[\d\s\-()]{9,16}\d`),
		regexp.MustCompile(`\b\d{3}-\d{3}-\d{3}[ -]\d{2}\b`),
	}
	cardCandidate = regexp.MustCompile(`\b\d(?:[ -]?\d){12,18}\b`)
	medicalRegex  = regexp.MustCompile(`(?i)(диагноз\w*|диагностик\w*|лекарств\w*|препарат\w*|рецепт\w*|дозировк\w*|таблетк\w*|антибиотик\w*|анализ\w*\s+кров|анализ\w*\s+моч|мрт|узи|онколог\w*|опухол\w*|симптом\w*|госпитал\w*|больниц\w*|пациент\w*|медицин\w*|заболеван\w*|хирург\w*|вакцин\w*|аллерг\w*|хроническ\w*\s+болезн|\b(?:diagnos[ie]s?|prescri(?:ption|bed)|medication|dosage|patient|symptom|oncology|cancer|tumor|tumour|hospital|clinic|medical|therapy|antibiotic|vaccine|allerg\w*|blood\s+test|\bmri\b|ct\s+scan)\b)`)
)

// DatasetOptions configures build-dataset. Zero values are filled with the
// documented defaults; ValRatio 0 explicitly disables the holdout split.
type DatasetOptions struct {
	Sources             []string
	OutDir              string
	ValRatio            float64
	Seed                int64
	MinInstructionRunes int
	MinOutputRunes      int
	MaxInstructionRunes int
	MaxOutputRunes      int
	MaxSourceBytes      int64
	Strict              bool
}

type DatasetSource struct {
	Path   string `json:"path"`
	Kind   string `json:"kind"`
	SHA256 string `json:"sha256"`
	Bytes  int64  `json:"bytes"`
	Rows   int    `json:"rows"`
}

type DatasetOutput struct {
	File   string `json:"file"`
	SHA256 string `json:"sha256"`
	Bytes  int64  `json:"bytes"`
	Rows   int    `json:"rows"`
}

type DroppedRow struct {
	Source string `json:"source"`
	Line   int    `json:"line,omitempty"`
	Reason string `json:"reason"`
	SHA256 string `json:"sha256"`
}

type DatasetPolicy struct {
	Sanitizer           string  `json:"sanitizer"`
	ValRatio            float64 `json:"valRatio"`
	Seed                int64   `json:"seed"`
	MinInstructionRunes int     `json:"minInstructionRunes"`
	MinOutputRunes      int     `json:"minOutputRunes"`
	MaxInstructionRunes int     `json:"maxInstructionRunes"`
	MaxOutputRunes      int     `json:"maxOutputRunes"`
	MaxSourceBytes      int64   `json:"maxSourceBytes"`
	Strict              bool    `json:"strict"`
}

type DatasetCounts struct {
	RowsRead int `json:"rowsRead"`
	Dropped  int `json:"dropped"`
	Kept     int `json:"kept"`
	Train    int `json:"train"`
	Val      int `json:"val"`
}

// DatasetSplit records the deterministic grouped holdout split and the exact
// Soup val_split value that reproduces it. Soup slices the validation rows
// from the positional tail of `sft.jsonl` (train first, holdout last); the
// value (valRows - 0.375) / total keeps int(total * (1 - val_split)) equal to
// trainRows even with float rounding.
type DatasetSplit struct {
	Method        string  `json:"method"`
	ValRatio      float64 `json:"valRatio"`
	Seed          int64   `json:"seed"`
	Groups        int     `json:"groups"`
	TrainRows     int     `json:"trainRows"`
	ValRows       int     `json:"valRows"`
	SoupFile      string  `json:"soupFile"`
	SoupValSplit  float64 `json:"soupValSplit"`
	Formula       string  `json:"formula"`
	TailInvariant string  `json:"tailInvariant"`
}

type DatasetManifest struct {
	SchemaVersion int                      `json:"schemaVersion"`
	Tool          string                   `json:"tool"`
	ToolVersion   string                   `json:"toolVersion"`
	CreatedAt     string                   `json:"createdAt"`
	Policy        DatasetPolicy            `json:"policy"`
	Sources       []DatasetSource          `json:"sources"`
	Counts        DatasetCounts            `json:"counts"`
	Dropped       map[string]int           `json:"dropped"`
	DroppedRows   []DroppedRow             `json:"droppedRows"`
	Outputs       map[string]DatasetOutput `json:"outputs"`
	Split         DatasetSplit             `json:"split"`
	Notes         []string                 `json:"notes,omitempty"`
}

type episode struct {
	Instruction string
	Input       string
	Output      string
	Group       string
	Source      string
	Line        int
	RawHash     string
}

type rawMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type rawEpisode struct {
	Instruction *string      `json:"instruction"`
	Input       *string      `json:"input"`
	Output      *string      `json:"output"`
	Prompt      *string      `json:"prompt"`
	Response    *string      `json:"response"`
	Messages    []rawMessage `json:"messages"`
	Group       string       `json:"group"`
	ID          string       `json:"id"`
}

type outputRow struct {
	Instruction string `json:"instruction"`
	Input       string `json:"input"`
	Output      string `json:"output"`
}

func resolveDatasetPolicy(opts DatasetOptions) (DatasetPolicy, error) {
	policy := DatasetPolicy{
		Sanitizer:           SanitizerVersion,
		ValRatio:            opts.ValRatio,
		Seed:                opts.Seed,
		MinInstructionRunes: opts.MinInstructionRunes,
		MinOutputRunes:      opts.MinOutputRunes,
		MaxInstructionRunes: opts.MaxInstructionRunes,
		MaxOutputRunes:      opts.MaxOutputRunes,
		MaxSourceBytes:      opts.MaxSourceBytes,
		Strict:              opts.Strict,
	}
	if policy.ValRatio < 0 || policy.ValRatio > 0.5 {
		return policy, journal.Usagef("adapters: --val-ratio must be between 0 and 0.5 (got %v)", policy.ValRatio)
	}
	if policy.Seed < 0 {
		return policy, journal.Usagef("adapters: --seed must be >= 0 (got %d)", policy.Seed)
	}
	if policy.MinInstructionRunes <= 0 {
		return policy, journal.Usagef("adapters: --min-instruction-runes must be > 0")
	}
	if policy.MinOutputRunes <= 0 {
		return policy, journal.Usagef("adapters: --min-output-runes must be > 0")
	}
	if policy.MaxInstructionRunes < policy.MinInstructionRunes {
		return policy, journal.Usagef("adapters: --max-instruction-runes must be >= --min-instruction-runes")
	}
	if policy.MaxOutputRunes < policy.MinOutputRunes {
		return policy, journal.Usagef("adapters: --max-output-runes must be >= --min-output-runes")
	}
	if policy.MaxSourceBytes <= 0 {
		return policy, journal.Usagef("adapters: --max-source-bytes must be > 0")
	}
	return policy, nil
}

func defaultDatasetOptions() DatasetOptions {
	return DatasetOptions{
		ValRatio:            defaultValRatio,
		Seed:                42,
		MinInstructionRunes: defaultMinInstructionRune,
		MinOutputRunes:      defaultMinOutputRunes,
		MaxInstructionRunes: defaultMaxInstructionRune,
		MaxOutputRunes:      defaultMaxOutputRunes,
		MaxSourceBytes:      defaultMaxSourceBytes,
	}
}

// BuildDataset turns explicit JSONL and Markdown episode notes into sanitized
// train.jsonl / val.jsonl / sft.jsonl plus manifest.json. Sources are read
// only when named; live-home paths and symlinks are refused.
func BuildDataset(opts DatasetOptions) (*DatasetManifest, error) {
	if len(opts.Sources) == 0 {
		return nil, journal.Usagef("adapters: at least one --source is required")
	}
	if strings.TrimSpace(opts.OutDir) == "" {
		return nil, journal.Usagef("adapters: --out is required")
	}
	policy, err := resolveDatasetPolicy(opts)
	if err != nil {
		return nil, err
	}
	outDir, err := fenceWrite(opts.OutDir, "dataset output directory")
	if err != nil {
		return nil, err
	}
	if err := requireAbsent(outDir, "dataset output directory"); err != nil {
		return nil, err
	}

	files, err := collectSourceFiles(opts.Sources)
	if err != nil {
		return nil, err
	}
	if len(files) == 0 {
		return nil, journal.Usagef("adapters: no .jsonl or .md sources found")
	}

	var (
		episodes  []episode
		sources   []DatasetSource
		dropped   = make(map[string]int, len(dropReasons))
		droppedAt []DroppedRow
		rowsRead  int
		seen      = make(map[string]struct{})
	)
	for _, reason := range dropReasons {
		dropped[reason] = 0
	}
	drop := func(source string, line int, reason, rawHash string) {
		dropped[reason]++
		droppedAt = append(droppedAt, DroppedRow{Source: source, Line: line, Reason: reason, SHA256: rawHash})
	}

	for _, file := range files {
		raw, err := os.ReadFile(file.path)
		if err != nil {
			return nil, fmt.Errorf("read source %s: %w", file.path, err)
		}
		digest := sha256Hex(raw)
		source := DatasetSource{Path: file.path, Kind: file.kind, SHA256: digest, Bytes: int64(len(raw))}
		if file.kind == "jsonl" {
			parsed, invalidLines := parseJSONLSource(file.path, raw)
			source.Rows = parsed.read
			rowsRead += parsed.read
			for _, item := range parsed.rows {
				if reason := classifyRow(item.instruction, item.input, item.output, policy, seen); reason != "" {
					drop(file.path, item.line, reason, item.rawHash)
					continue
				}
				episodes = append(episodes, episode{
					Instruction: item.instruction,
					Input:       item.input,
					Output:      item.output,
					Group:       item.group,
					Source:      file.path,
					Line:        item.line,
					RawHash:     item.rawHash,
				})
			}
			for _, bad := range invalidLines {
				drop(file.path, bad.line, "invalid", bad.rawHash)
			}
		} else {
			sections := parseNotesSource(raw)
			source.Rows = len(sections)
			rowsRead += len(sections)
			for _, section := range sections {
				rawHash := sha256Hex([]byte(section.instruction + "\x00" + section.body))
				if reason := classifyRow(section.instruction, "", section.body, policy, seen); reason != "" {
					drop(file.path, section.line, reason, rawHash)
					continue
				}
				episodes = append(episodes, episode{
					Instruction: section.instruction,
					Output:      section.body,
					Source:      file.path,
					Line:        section.line,
					RawHash:     rawHash,
				})
			}
		}
		sources = append(sources, source)
	}

	// Strict mode is a refusal, not a filter: any secret/PII/medical row means
	// the operator must review the sources before a dataset may exist.
	if policy.Strict && (dropped["secrets"]+dropped["pii"]+dropped["medical"]) > 0 {
		return nil, journal.Refusalf("adapters: --strict refused the build: %d secret, %d PII, %d medical row(s) would be dropped; review the sources and rerun", dropped["secrets"], dropped["pii"], dropped["medical"])
	}
	if len(episodes) == 0 {
		return nil, journal.Dataf("adapters: no usable rows after sanitization (read %d, dropped %d)", rowsRead, len(droppedAt))
	}

	train, val, groups, err := splitEpisodes(episodes, policy)
	if err != nil {
		return nil, err
	}
	sftpSplit := 0.0
	total := len(train) + len(val)
	if len(val) > 0 {
		sftpSplit = (float64(len(val)) - 0.375) / float64(total)
	}
	if len(val) > 0 {
		check := int(float64(total) * (1 - sftpSplit))
		if check != len(train) {
			return nil, fmt.Errorf("adapters: internal split error: soup split index %d != train rows %d (val=%d, total=%d)", check, len(train), len(val), total)
		}
	}

	outputs := make(map[string]DatasetOutput, 3)
	trainBytes := encodeRows(train)
	valBytes := encodeRows(val)
	sftBytes := append(append([]byte{}, trainBytes...), valBytes...)
	outputs["train"] = DatasetOutput{File: "train.jsonl", SHA256: sha256Hex(trainBytes), Bytes: int64(len(trainBytes)), Rows: len(train)}
	outputs["val"] = DatasetOutput{File: "val.jsonl", SHA256: sha256Hex(valBytes), Bytes: int64(len(valBytes)), Rows: len(val)}
	outputs["sft"] = DatasetOutput{File: "sft.jsonl", SHA256: sha256Hex(sftBytes), Bytes: int64(len(sftBytes)), Rows: total}

	manifest := &DatasetManifest{
		SchemaVersion: SchemaVersion,
		Tool:          "lin adapters build-dataset",
		ToolVersion:   ToolVersion,
		CreatedAt:     nowUTC(nil),
		Policy:        policy,
		Sources:       sources,
		Counts: DatasetCounts{
			RowsRead: rowsRead,
			Dropped:  len(droppedAt),
			Kept:     len(episodes),
			Train:    len(train),
			Val:      len(val),
		},
		Dropped:     dropped,
		DroppedRows: droppedAt,
		Outputs:     outputs,
		Split: DatasetSplit{
			Method:        "grouped-sha256(seed||group)",
			ValRatio:      policy.ValRatio,
			Seed:          policy.Seed,
			Groups:        groups,
			TrainRows:     len(train),
			ValRows:       len(val),
			SoupFile:      "sft.jsonl",
			SoupValSplit:  sftpSplit,
			Formula:       "soupValSplit = (valRows - 0.375) / (trainRows + valRows)",
			TailInvariant: "sft.jsonl = train.jsonl + val.jsonl; Soup slices int(N*(1-val_split)) training rows and evaluates the remaining val rows",
		},
		Notes: []string{
			"Dropped rows are recorded by source, line and content SHA-256 only; dropped text is never written to the manifest.",
			"Sources are explicit; no home, journal, memory database or credential store is read implicitly.",
		},
	}

	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return nil, fmt.Errorf("create dataset dir: %w", err)
	}
	cleanup := func() { _ = os.RemoveAll(outDir) }
	write := func(name string, data []byte) error {
		if err := os.WriteFile(filepath.Join(outDir, name), data, 0o644); err != nil {
			return fmt.Errorf("write %s: %w", name, err)
		}
		return nil
	}
	for _, item := range []struct {
		name string
		data []byte
	}{{"train.jsonl", trainBytes}, {"val.jsonl", valBytes}, {"sft.jsonl", sftBytes}} {
		if err := write(item.name, item.data); err != nil {
			cleanup()
			return nil, err
		}
	}
	if err := writeJSONFile(filepath.Join(outDir, "manifest.json"), manifest); err != nil {
		cleanup()
		return nil, fmt.Errorf("write manifest: %w", err)
	}
	return manifest, nil
}

type sourceFile struct {
	path string
	kind string
}

// collectSourceFiles expands explicit --source values. Directories are walked
// in lexical order for .jsonl / .md / .markdown files; symlinks anywhere are
// refused, and every path is fenced against live homes before it is opened.
func collectSourceFiles(raw []string) ([]sourceFile, error) {
	seen := make(map[string]struct{})
	var files []sourceFile
	add := func(path, kind string) error {
		key := path
		if _, exists := seen[key]; exists {
			return journal.Usagef("adapters: source listed twice: %s", path)
		}
		seen[key] = struct{}{}
		files = append(files, sourceFile{path: path, kind: kind})
		return nil
	}
	for _, item := range raw {
		if strings.TrimSpace(item) == "" {
			return nil, journal.Usagef("adapters: --source must not be blank")
		}
		fenced, err := fenceRead(item, "dataset source")
		if err != nil {
			return nil, err
		}
		info, err := requireRegularNoSymlink(fenced, "dataset source")
		if err != nil {
			return nil, err
		}
		if !info.IsDir() {
			kind, err := sourceKind(fenced)
			if err != nil {
				return nil, err
			}
			if err := add(fenced, kind); err != nil {
				return nil, err
			}
			continue
		}
		entries := make([]string, 0)
		err = filepath.WalkDir(fenced, func(path string, entry os.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if path == fenced {
				return nil
			}
			if entry.Type()&os.ModeSymlink != 0 {
				return journal.Refusalf("adapters: refusing symlink inside source directory: %s", path)
			}
			if entry.IsDir() {
				return nil
			}
			if _, err := sourceKind(path); err != nil {
				return nil // ignore unrelated files in an explicit directory
			}
			entries = append(entries, path)
			return nil
		})
		if err != nil {
			return nil, err
		}
		sort.Strings(entries)
		for _, path := range entries {
			kind, _ := sourceKind(path)
			if err := add(path, kind); err != nil {
				return nil, err
			}
		}
	}
	sort.SliceStable(files, func(i, j int) bool { return files[i].path < files[j].path })
	return files, nil
}

func sourceKind(path string) (string, error) {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".jsonl":
		return "jsonl", nil
	case ".md", ".markdown":
		return "notes", nil
	default:
		return "", journal.Usagef("adapters: unsupported source type %q (expected .jsonl, .md or .markdown): %s", filepath.Ext(path), path)
	}
}

type jsonlRow struct {
	instruction string
	input       string
	output      string
	group       string
	line        int
	rawHash     string
}

type jsonlParse struct {
	read int
	rows []jsonlRow
}

type badLine struct {
	line    int
	rawHash string
}

// parseJSONLSource returns valid rows and invalid lines. Invalid lines are
// counted as rows read and dropped as "invalid" by the caller.
func parseJSONLSource(path string, raw []byte) (jsonlParse, []badLine) {
	var (
		result jsonlParse
		bad    []badLine
	)
	text := strings.TrimPrefix(string(raw), "\ufeff")
	lines := strings.Split(text, "\n")
	for index, line := range lines {
		lineNo := index + 1
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		result.read++
		rawHash := sha256Hex([]byte(line))
		var parsed rawEpisode
		if err := json.Unmarshal([]byte(trimmed), &parsed); err != nil {
			bad = append(bad, badLine{line: lineNo, rawHash: rawHash})
			continue
		}
		instruction, input, output, ok := extractEpisode(parsed)
		if !ok {
			bad = append(bad, badLine{line: lineNo, rawHash: rawHash})
			continue
		}
		group := strings.TrimSpace(parsed.Group)
		if group == "" {
			group = strings.TrimSpace(parsed.ID)
		}
		result.rows = append(result.rows, jsonlRow{
			instruction: instruction,
			input:       input,
			output:      output,
			group:       group,
			line:        lineNo,
			rawHash:     rawHash,
		})
	}
	return result, bad
}

// extractEpisode accepts alpaca rows, prompt/response rows, or a plain
// user/assistant messages list. Rows with tool/system/other roles are refused
// (invalid) so tool context is never silently discarded.
func extractEpisode(raw rawEpisode) (instruction, input, output string, ok bool) {
	if len(raw.Messages) > 0 {
		var userParts []string
		var assistant string
		for _, message := range raw.Messages {
			switch strings.ToLower(strings.TrimSpace(message.Role)) {
			case "user":
				userParts = append(userParts, message.Content)
			case "assistant":
				assistant = message.Content
			default:
				return "", "", "", false
			}
		}
		if len(userParts) == 0 || strings.TrimSpace(assistant) == "" {
			return "", "", "", false
		}
		return strings.Join(userParts, "\n\n"), "", assistant, true
	}
	if raw.Instruction != nil || raw.Input != nil || raw.Output != nil {
		if raw.Instruction == nil || raw.Output == nil {
			return "", "", "", false
		}
		inputValue := ""
		if raw.Input != nil {
			inputValue = *raw.Input
		}
		return *raw.Instruction, inputValue, *raw.Output, true
	}
	if raw.Prompt != nil || raw.Response != nil {
		if raw.Prompt == nil || raw.Response == nil {
			return "", "", "", false
		}
		return *raw.Prompt, "", *raw.Response, true
	}
	return "", "", "", false
}

type noteSection struct {
	instruction string
	body        string
	line        int
}

// parseNotesSource reads "episode notes": each H2 heading is an instruction
// and the text below it (until the next H2) is the expected response. Text
// before the first H2 is ignored.
func parseNotesSource(raw []byte) []noteSection {
	text := strings.ReplaceAll(strings.TrimPrefix(string(raw), "\ufeff"), "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	lines := strings.Split(text, "\n")
	var (
		sections []noteSection
		current  *noteSection
		body     []string
	)
	flush := func() {
		if current == nil {
			return
		}
		current.body = strings.Join(body, "\n")
		sections = append(sections, *current)
		current = nil
		body = nil
	}
	for index, line := range lines {
		if strings.HasPrefix(line, "## ") {
			flush()
			current = &noteSection{instruction: strings.TrimSpace(strings.TrimPrefix(line, "## ")), line: index + 1}
			continue
		}
		if current != nil {
			body = append(body, line)
		}
	}
	flush()
	return sections
}

// normalizeText removes BOM, normalizes newlines and strips control characters
// other than newline and tab.
func normalizeText(value string) string {
	value = strings.TrimPrefix(value, "\ufeff")
	value = strings.ReplaceAll(value, "\r\n", "\n")
	value = strings.ReplaceAll(value, "\r", "\n")
	var builder strings.Builder
	builder.Grow(len(value))
	for _, r := range value {
		switch {
		case r == '\n' || r == '\t':
			builder.WriteRune(r)
		case r < 0x20 || r == 0x7f:
			// drop other control characters
		default:
			builder.WriteRune(r)
		}
	}
	return strings.TrimSpace(builder.String())
}

func luhnValid(digits string) bool {
	if len(digits) < 13 || len(digits) > 19 {
		return false
	}
	sum := 0
	double := false
	for index := len(digits) - 1; index >= 0; index-- {
		ch := digits[index]
		if ch < '0' || ch > '9' {
			return false
		}
		value := int(ch - '0')
		if double {
			value *= 2
			if value > 9 {
				value -= 9
			}
		}
		sum += value
		double = !double
	}
	return sum%10 == 0
}

func matchSecret(text string) bool {
	for _, pattern := range secretPatterns {
		if pattern.MatchString(text) {
			return true
		}
	}
	return false
}

func matchPII(text string) bool {
	for _, pattern := range piiPatterns {
		if pattern.MatchString(text) {
			return true
		}
	}
	for _, candidate := range cardCandidate.FindAllString(text, -1) {
		digits := strings.NewReplacer(" ", "", "-", "").Replace(candidate)
		if luhnValid(digits) {
			return true
		}
	}
	return false
}

func matchMedical(text string) bool {
	return medicalRegex.MatchString(text)
}

// classifyContent applies the drop rules in priority order and returns the
// drop reason, or "" when the row is acceptable.
func classifyContent(instruction, input, output string, policy DatasetPolicy) string {
	instruction = normalizeText(instruction)
	input = normalizeText(input)
	output = normalizeText(output)
	combined := instruction + "\n" + input + "\n" + output
	switch {
	case matchSecret(combined):
		return "secrets"
	case matchPII(combined):
		return "pii"
	case matchMedical(combined):
		return "medical"
	}
	instructionRunes := utf8.RuneCountInString(instruction)
	inputRunes := utf8.RuneCountInString(input)
	outputRunes := utf8.RuneCountInString(output)
	if instructionRunes < policy.MinInstructionRunes || outputRunes < policy.MinOutputRunes {
		return "too-short"
	}
	if instructionRunes+inputRunes > policy.MaxInstructionRunes || outputRunes > policy.MaxOutputRunes {
		return "too-long"
	}
	return ""
}

// classifyRow normalizes fields, applies drop rules, and records duplicates.
func classifyRow(instruction, input, output string, policy DatasetPolicy, seen map[string]struct{}) string {
	if reason := classifyContent(instruction, input, output, policy); reason != "" {
		return reason
	}
	instruction = normalizeText(instruction)
	input = normalizeText(input)
	output = normalizeText(output)
	key := sha256Hex([]byte(instruction + "\x00" + input + "\x00" + output))
	if _, exists := seen[key]; exists {
		return "duplicate"
	}
	seen[key] = struct{}{}
	return ""
}

func contentKey(row episode) string {
	return sha256Hex([]byte(normalizeText(row.Instruction) + "\x00" + normalizeText(row.Input) + "\x00" + normalizeText(row.Output)))
}

// splitEpisodes assigns whole groups (explicit group/id, else the row content
// key) to train/val by a seeded SHA-256 score, so duplicate or related rows
// never straddle the holdout boundary.
func splitEpisodes(rows []episode, policy DatasetPolicy) (train, val []episode, groupCount int, err error) {
	total := len(rows)
	if policy.ValRatio == 0 {
		return rows, nil, 0, nil
	}
	if total < 2 {
		return nil, nil, 0, journal.Usagef("adapters: cannot create a holdout split from %d kept row(s); add episodes or pass --val-ratio 0", total)
	}
	groups := make(map[string][]int)
	groupKeyFor := func(row episode) string {
		if group := strings.TrimSpace(row.Group); group != "" {
			return "group:" + group
		}
		return "row:" + contentKey(row)
	}
	for index, row := range rows {
		key := groupKeyFor(row)
		groups[key] = append(groups[key], index)
	}
	target := int(math.Round(float64(total) * policy.ValRatio))
	if target < 1 {
		target = 1
	}
	maxVal := total / 2
	if target > maxVal {
		target = maxVal
	}
	type scoredGroup struct {
		key   string
		score string
		rows  []int
	}
	scored := make([]scoredGroup, 0, len(groups))
	for key, indices := range groups {
		scored = append(scored, scoredGroup{key: key, score: sha256Hex([]byte(strconv.FormatInt(policy.Seed, 10) + "\x00" + key)), rows: indices})
	}
	sort.Slice(scored, func(i, j int) bool {
		if scored[i].score == scored[j].score {
			return scored[i].key < scored[j].key
		}
		return scored[i].score < scored[j].score
	})
	valSet := make(map[int]bool)
	valCount := 0
	for _, group := range scored {
		if valCount >= target {
			break
		}
		size := len(group.rows)
		if valCount+size > maxVal {
			continue
		}
		if valCount > 0 && valCount+size > target {
			continue
		}
		for _, index := range group.rows {
			valSet[index] = true
		}
		valCount += size
	}
	if valCount == 0 {
		return nil, nil, 0, journal.Usagef("adapters: cannot split %d row(s): one group holds too many rows to keep a holdout; add independent episodes or pass --val-ratio 0", total)
	}
	for index, row := range rows {
		if valSet[index] {
			val = append(val, row)
		} else {
			train = append(train, row)
		}
	}
	if len(train) == 0 {
		return nil, nil, 0, journal.Usagef("adapters: split left no training rows; lower --val-ratio")
	}
	return train, val, len(groups), nil
}

func encodeRows(rows []episode) []byte {
	if len(rows) == 0 {
		return nil
	}
	var builder strings.Builder
	encoder := json.NewEncoder(&builder)
	encoder.SetEscapeHTML(false)
	for _, row := range rows {
		_ = encoder.Encode(outputRow{
			Instruction: normalizeText(row.Instruction),
			Input:       normalizeText(row.Input),
			Output:      normalizeText(row.Output),
		})
	}
	return []byte(builder.String())
}

// LoadDataset verifies a built dataset directory and returns its manifest and
// file hash. It re-hashes the outputs, checks counts and the tail invariant,
// and re-scans every emitted row for secrets/PII/medical content so a tampered
// or hand-written dataset cannot reach training. It reads only the named
// directory (fenced against live homes).
func LoadDataset(dir string) (*DatasetManifest, string, error) {
	if strings.TrimSpace(dir) == "" {
		return nil, "", journal.Usagef("adapters: dataset directory is required")
	}
	fenced, err := fenceRead(dir, "dataset directory")
	if err != nil {
		return nil, "", err
	}
	manifestPath := filepath.Join(fenced, "manifest.json")
	manifestBytes, err := os.ReadFile(manifestPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, "", journal.Usagef("adapters: dataset manifest not found: %s (run `lin adapters build-dataset` first)", manifestPath)
		}
		return nil, "", fmt.Errorf("read dataset manifest: %w", err)
	}
	var manifest DatasetManifest
	if err := readJSONFile(manifestPath, &manifest); err != nil {
		return nil, "", journal.Dataf("adapters: dataset manifest is invalid: %v", err)
	}
	if manifest.SchemaVersion != SchemaVersion {
		return nil, "", journal.Dataf("adapters: unsupported dataset manifest schema %d", manifest.SchemaVersion)
	}
	if manifest.Policy.Sanitizer != SanitizerVersion {
		return nil, "", journal.Dataf("adapters: dataset sanitizer %q is not %q", manifest.Policy.Sanitizer, SanitizerVersion)
	}
	expectedFiles := map[string]string{"train": "train.jsonl", "val": "val.jsonl", "sft": "sft.jsonl"}
	fileBytes := make(map[string][]byte, 3)
	for key, name := range expectedFiles {
		output, ok := manifest.Outputs[key]
		if !ok {
			return nil, "", journal.Dataf("adapters: dataset manifest is missing output %q", key)
		}
		if output.File != name {
			return nil, "", journal.Dataf("adapters: dataset output %q names %q, want %q", key, output.File, name)
		}
		path := filepath.Join(fenced, name)
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, "", journal.Dataf("adapters: dataset file %s is missing: %v", name, err)
		}
		digest := sha256Hex(data)
		if digest != output.SHA256 || int64(len(data)) != output.Bytes {
			return nil, "", journal.Dataf("adapters: dataset file %s does not match its manifest (hash/size mismatch)", name)
		}
		fileBytes[key] = data
	}
	trainRows, err := parseAlpacaLines(fileBytes["train"])
	if err != nil {
		return nil, "", journal.Dataf("adapters: train.jsonl is invalid: %v", err)
	}
	valRows, err := parseAlpacaLines(fileBytes["val"])
	if err != nil {
		return nil, "", journal.Dataf("adapters: val.jsonl is invalid: %v", err)
	}
	if len(trainRows) != manifest.Counts.Train || len(valRows) != manifest.Counts.Val {
		return nil, "", journal.Dataf("adapters: dataset row counts do not match manifest (train %d/%d, val %d/%d)", len(trainRows), manifest.Counts.Train, len(valRows), manifest.Counts.Val)
	}
	if !bytesEqual(fileBytes["sft"], append(append([]byte{}, fileBytes["train"]...), fileBytes["val"]...)) {
		return nil, "", journal.Dataf("adapters: sft.jsonl is not train.jsonl followed by val.jsonl; refusing to train")
	}
	if len(valRows) > 0 {
		wantSplit := (float64(len(valRows)) - 0.375) / float64(len(trainRows)+len(valRows))
		if math.Abs(manifest.Split.SoupValSplit-wantSplit) > 1e-12 {
			return nil, "", journal.Dataf("adapters: dataset soupValSplit %.17g does not match rows (want %.17g)", manifest.Split.SoupValSplit, wantSplit)
		}
	}
	for _, row := range append(append([]outputRow{}, trainRows...), valRows...) {
		if reason := classifyContent(row.Instruction, row.Input, row.Output, manifest.Policy); reason == "secrets" || reason == "pii" || reason == "medical" {
			return nil, "", journal.Refusalf("adapters: refusing dataset %s: a %s row is present in the emitted files; rebuild with build-dataset", fenced, reason)
		}
	}
	return &manifest, sha256Hex(manifestBytes), nil
}

func parseAlpacaLines(data []byte) ([]outputRow, error) {
	var rows []outputRow
	for index, line := range strings.Split(strings.TrimSuffix(string(data), "\n"), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var row outputRow
		decoder := json.NewDecoder(strings.NewReader(line))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&row); err != nil {
			return nil, fmt.Errorf("line %d: %w", index+1, err)
		}
		rows = append(rows, row)
	}
	return rows, nil
}

func bytesEqual(a, b []byte) bool {
	if len(a) != len(b) {
		return false
	}
	for index := range a {
		if a[index] != b[index] {
			return false
		}
	}
	return true
}
