package adapters

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/linhome/lin/internal/journal"
)

var requiredTargetModules = []string{"q_proj", "k_proj", "v_proj", "o_proj", "gate_proj", "up_proj", "down_proj"}

var soupVersionPattern = regexp.MustCompile(`^\d+\.\d+\.\d+$`)

// LoraProfile is the LoRA block of a pinned profile.
type LoraProfile struct {
	R             int      `json:"r"`
	Alpha         int      `json:"alpha"`
	Dropout       float64  `json:"dropout"`
	TargetModules []string `json:"targetModules"`
}

// Profile is one pinned Soup training profile. It is the single source of
// truth for both the plan and the rendered YAML config.
type Profile struct {
	Description               string      `json:"description"`
	Mode                      string      `json:"mode"`
	Hardware                  string      `json:"hardware"`
	SoupVersion               string      `json:"soupVersion"`
	BaseModel                 string      `json:"baseModel"`
	MaxLength                 int         `json:"maxLength"`
	Epochs                    int         `json:"epochs"`
	LearningRate              float64     `json:"learningRate"`
	BatchSize                 int         `json:"batchSize"`
	GradientAccumulationSteps int         `json:"gradientAccumulationSteps"`
	Seed                      int64       `json:"seed"`
	Lora                      LoraProfile `json:"lora"`
	Quantization              string      `json:"quantization"`
	GradientCheckpointing     string      `json:"gradientCheckpointing"`
	Optimizer                 string      `json:"optimizer"`
	LoggingSteps              int         `json:"loggingSteps"`
	SaveSteps                 int         `json:"saveSteps"`
	StreamLayers              bool        `json:"streamLayers"`
	StreamSource              string      `json:"streamSource"`
	StreamBuffers             int         `json:"streamBuffers"`
}

// ProfilesFile is tools/m21/profiles.json.
type ProfilesFile struct {
	SchemaVersion  int                `json:"schemaVersion"`
	DefaultProfile string             `json:"defaultProfile"`
	Profiles       map[string]Profile `json:"profiles"`
}

// FindAssetsDir resolves the tools/m21 directory: explicit flag, then
// LINHOME_M21_DIR, then walking up from the working directory to the repo
// root's tools/m21/profiles.json.
func FindAssetsDir(explicit string) (string, error) {
	if strings.TrimSpace(explicit) != "" {
		abs, err := filepath.Abs(explicit)
		if err != nil {
			return "", journal.Usagef("adapters: resolve --m21-dir: %v", err)
		}
		if _, err := os.Stat(filepath.Join(abs, "profiles.json")); err != nil {
			return "", journal.Usagef("adapters: --m21-dir %s has no profiles.json: %v", abs, err)
		}
		return abs, nil
	}
	if env := strings.TrimSpace(os.Getenv("LINHOME_M21_DIR")); env != "" {
		return FindAssetsDir(env)
	}
	dir, err := os.Getwd()
	if err != nil {
		return "", fmt.Errorf("get working directory: %w", err)
	}
	for {
		candidate := filepath.Join(dir, "tools", "m21")
		if _, err := os.Stat(filepath.Join(candidate, "profiles.json")); err == nil {
			return candidate, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return "", journal.Usagef("adapters: cannot locate tools/m21 (pass --m21-dir <dir> or set LINHOME_M21_DIR)")
}

// LoadProfiles reads and validates tools/m21/profiles.json.
func LoadProfiles(assetsDir string) (*ProfilesFile, error) {
	path := filepath.Join(assetsDir, "profiles.json")
	var file ProfilesFile
	if err := readJSONFile(path, &file); err != nil {
		return nil, journal.Dataf("adapters: load profiles %s: %v", path, err)
	}
	if file.SchemaVersion != SchemaVersion {
		return nil, journal.Dataf("adapters: unsupported profiles schema %d in %s", file.SchemaVersion, path)
	}
	if len(file.Profiles) == 0 {
		return nil, journal.Dataf("adapters: profiles.json defines no profiles")
	}
	if _, ok := file.Profiles[file.DefaultProfile]; !ok {
		return nil, journal.Dataf("adapters: default profile %q is not defined in profiles.json", file.DefaultProfile)
	}
	for name, profile := range file.Profiles {
		if err := profile.Validate(name); err != nil {
			return nil, err
		}
	}
	return &file, nil
}

// Validate checks a pinned profile for internally consistent, explicit values.
func (p Profile) Validate(name string) error {
	if strings.TrimSpace(name) == "" {
		return journal.Dataf("adapters: profile name must not be empty")
	}
	if strings.TrimSpace(p.Description) == "" || strings.TrimSpace(p.Hardware) == "" {
		return journal.Dataf("adapters: profile %q needs description and hardware", name)
	}
	if p.Mode != "resident" && p.Mode != "streamed" {
		return journal.Dataf("adapters: profile %q mode must be resident or streamed (got %q)", name, p.Mode)
	}
	if !soupVersionPattern.MatchString(p.SoupVersion) {
		return journal.Dataf("adapters: profile %q soupVersion must be X.Y.Z (got %q)", name, p.SoupVersion)
	}
	if strings.TrimSpace(p.BaseModel) == "" {
		return journal.Dataf("adapters: profile %q needs a baseModel", name)
	}
	if p.MaxLength < 64 || p.Epochs < 1 || p.BatchSize < 1 || p.GradientAccumulationSteps < 1 || p.LoggingSteps < 1 || p.SaveSteps < 1 {
		return journal.Dataf("adapters: profile %q has out-of-range numeric settings", name)
	}
	if p.LearningRate <= 0 {
		return journal.Dataf("adapters: profile %q learningRate must be > 0", name)
	}
	if p.Seed < 0 {
		return journal.Dataf("adapters: profile %q seed must be >= 0", name)
	}
	if p.Lora.R < 1 || p.Lora.Alpha < 1 || p.Lora.Dropout < 0 || p.Lora.Dropout > 1 {
		return journal.Dataf("adapters: profile %q has invalid lora settings", name)
	}
	if len(p.Lora.TargetModules) != len(requiredTargetModules) {
		return journal.Dataf("adapters: profile %q must set targetModules explicitly to %s", name, strings.Join(requiredTargetModules, "/"))
	}
	want := make(map[string]bool, len(requiredTargetModules))
	for _, module := range requiredTargetModules {
		want[module] = true
	}
	seen := make(map[string]bool, len(p.Lora.TargetModules))
	for _, module := range p.Lora.TargetModules {
		if !want[module] {
			return journal.Dataf("adapters: profile %q targetModules has unexpected module %q (required set: %s)", name, module, strings.Join(requiredTargetModules, ", "))
		}
		if seen[module] {
			return journal.Dataf("adapters: profile %q targetModules repeats %q", name, module)
		}
		seen[module] = true
	}
	if p.Quantization != "4bit" {
		return journal.Dataf("adapters: profile %q quantization must be 4bit for the QLoRA factory (got %q)", name, p.Quantization)
	}
	if p.GradientCheckpointing != "full" {
		return journal.Dataf("adapters: profile %q gradientCheckpointing must be full (got %q)", name, p.GradientCheckpointing)
	}
	if p.Optimizer != "paged_adamw_8bit" {
		return journal.Dataf("adapters: profile %q optimizer must be paged_adamw_8bit (got %q)", name, p.Optimizer)
	}
	if p.StreamLayers {
		if p.Mode != "streamed" {
			return journal.Dataf("adapters: profile %q sets streamLayers without mode=streamed", name)
		}
		if p.StreamSource != "auto" && p.StreamSource != "ram" && p.StreamSource != "disk" {
			return journal.Dataf("adapters: profile %q streamSource must be auto|ram|disk (got %q)", name, p.StreamSource)
		}
		if p.StreamBuffers < 2 || p.StreamBuffers > 4 {
			return journal.Dataf("adapters: profile %q streamBuffers must be 2..4 (got %d)", name, p.StreamBuffers)
		}
	} else {
		if p.Mode == "streamed" {
			return journal.Dataf("adapters: profile %q mode=streamed must set streamLayers: true", name)
		}
	}
	return nil
}

func formatLR(value float64) string {
	return strconv.FormatFloat(value, 'e', 1, 64)
}

// FormatValSplit renders the Soup val_split value with full round-trip precision.
func FormatValSplit(value float64) string {
	return strconv.FormatFloat(value, 'g', -1, 64)
}

// RenderConfig renders the pinned Soup YAML for one run. runDir is the run
// directory the target host will use (local absolute path or remote path);
// backslashes are normalized to forward slashes because Soup accepts both.
func RenderConfig(profileName string, profile Profile, runDir, valSplit string) string {
	runDir = strings.ReplaceAll(runDir, "\\", "/")
	var builder strings.Builder
	fmt.Fprintf(&builder, "# M21 pinned Soup config - profile: %s\n", profileName)
	builder.WriteString("# Rendered by lin adapters train from tools/m21/profiles.json; do not edit by hand.\n")
	fmt.Fprintf(&builder, "# Pinned Soup: v%s; mode: %s; hardware: %s\n", profile.SoupVersion, profile.Mode, profile.Hardware)
	fmt.Fprintf(&builder, "base: %s\n", profile.BaseModel)
	builder.WriteString("task: sft\n")
	builder.WriteString("backend: transformers\n")
	builder.WriteString("modality: text\n\n")
	builder.WriteString("data:\n")
	fmt.Fprintf(&builder, "  train: %s/data/sft.jsonl\n", runDir)
	builder.WriteString("  format: alpaca\n")
	fmt.Fprintf(&builder, "  val_split: %s\n", valSplit)
	fmt.Fprintf(&builder, "  max_length: %d\n", profile.MaxLength)
	builder.WriteString("  train_on_responses_only: true\n\n")
	builder.WriteString("training:\n")
	fmt.Fprintf(&builder, "  epochs: %d\n", profile.Epochs)
	fmt.Fprintf(&builder, "  lr: %s\n", formatLR(profile.LearningRate))
	fmt.Fprintf(&builder, "  batch_size: %d\n", profile.BatchSize)
	fmt.Fprintf(&builder, "  gradient_accumulation_steps: %d\n", profile.GradientAccumulationSteps)
	fmt.Fprintf(&builder, "  seed: %d\n", profile.Seed)
	builder.WriteString("  lora:\n")
	fmt.Fprintf(&builder, "    r: %d\n", profile.Lora.R)
	fmt.Fprintf(&builder, "    alpha: %d\n", profile.Lora.Alpha)
	fmt.Fprintf(&builder, "    dropout: %s\n", strconv.FormatFloat(profile.Lora.Dropout, 'g', -1, 64))
	fmt.Fprintf(&builder, "    target_modules: [%s]\n", strings.Join(profile.Lora.TargetModules, ", "))
	fmt.Fprintf(&builder, "  quantization: %s\n", profile.Quantization)
	fmt.Fprintf(&builder, "  gradient_checkpointing: %s\n", profile.GradientCheckpointing)
	fmt.Fprintf(&builder, "  optimizer: %s\n", profile.Optimizer)
	fmt.Fprintf(&builder, "  logging_steps: %d\n", profile.LoggingSteps)
	if profile.StreamLayers {
		fmt.Fprintf(&builder, "  save_steps: %d\n", profile.SaveSteps)
		builder.WriteString("  stream_layers: true\n")
		fmt.Fprintf(&builder, "  stream_source: %s\n", profile.StreamSource)
		fmt.Fprintf(&builder, "  stream_buffers: %d\n", profile.StreamBuffers)
	} else {
		fmt.Fprintf(&builder, "  save_steps: %d\n", profile.SaveSteps)
	}
	fmt.Fprintf(&builder, "output: %s/adapter\n", runDir)
	return builder.String()
}

// RenderConfigTemplate renders the committed template (placeholders intact).
func RenderConfigTemplate(profileName string, profile Profile) string {
	return RenderConfig(profileName, profile, "__RUN_DIR__", "__VAL_SPLIT__")
}

// LoRAParams is the plan's explicit LoRA block.
type LoRAParams struct {
	R             int      `json:"r"`
	Alpha         int      `json:"alpha"`
	Dropout       float64  `json:"dropout"`
	TargetModules []string `json:"targetModules"`
}

// PlanDataset binds a training plan to a verified dataset.
type PlanDataset struct {
	Dir            string  `json:"dir"`
	ManifestSHA256 string  `json:"manifestSha256"`
	TrainFile      string  `json:"trainFile"`
	ValFile        string  `json:"valFile"`
	SftFile        string  `json:"sftFile"`
	TrainRows      int     `json:"trainRows"`
	ValRows        int     `json:"valRows"`
	TrainSHA256    string  `json:"trainSha256"`
	ValSHA256      string  `json:"valSha256"`
	SftSHA256      string  `json:"sftSha256"`
	SoupValSplit   float64 `json:"soupValSplit"`
}

// TrainPlan is the exact, replayable description printed by --dry-run and
// written to plan.json before any training starts.
type TrainPlan struct {
	SchemaVersion             int         `json:"schemaVersion"`
	Tool                      string      `json:"tool"`
	ToolVersion               string      `json:"toolVersion"`
	CreatedAt                 string      `json:"createdAt"`
	RunID                     string      `json:"runId"`
	Profile                   string      `json:"profile"`
	ProfileDescription        string      `json:"profileDescription"`
	Mode                      string      `json:"mode"`
	Hardware                  string      `json:"hardware"`
	Worker                    string      `json:"worker"`
	BaseModel                 string      `json:"baseModel"`
	SoupVersion               string      `json:"soupVersion"`
	SoupTrainArgs             []string    `json:"soupTrainArgs"`
	LoRA                      LoRAParams  `json:"lora"`
	Quantization              string      `json:"quantization"`
	GradientCheckpointing     string      `json:"gradientCheckpointing"`
	Optimizer                 string      `json:"optimizer"`
	SeqLen                    int         `json:"seqLen"`
	BatchSize                 int         `json:"batchSize"`
	GradientAccumulationSteps int         `json:"gradientAccumulationSteps"`
	Epochs                    int         `json:"epochs"`
	LearningRate              float64     `json:"learningRate"`
	Seed                      int64       `json:"seed"`
	PlannedSteps              int         `json:"plannedSteps"`
	PlannedStepsNote          string      `json:"plannedStepsNote"`
	Dataset                   PlanDataset `json:"dataset"`
	ConfigFile                string      `json:"configFile"`
	ConfigSHA256              string      `json:"configSha256"`
	ConfigYAML                string      `json:"configYaml"`
	RunDir                    string      `json:"runDir"`
	OutputDir                 string      `json:"outputDir"`
	LocalRunDir               string      `json:"localRunDir"`
	RemoteRunDir              string      `json:"remoteRunDir,omitempty"`
	RemoteHost                string      `json:"remoteHost,omitempty"`
	RemoteScript              string      `json:"remoteScript,omitempty"`
	Warnings                  []string    `json:"warnings,omitempty"`
}
