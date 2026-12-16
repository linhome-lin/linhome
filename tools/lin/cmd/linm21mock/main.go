// Command linm21mock is the offline fake Soup runner used by the M21 adapter
// factory tests. It emulates the small surface the factory calls:
//
//	soup --version
//	soup doctor
//	soup train --config <config.yaml> --yes
//	soup infer --model <adapter> --base <model> --input <prompts.jsonl> --output <responses.jsonl> --max-tokens N --temperature 0
//
// Behaviour knobs live in M21_FAKE_* environment variables documented in
// tools/m21/README.md and the tests. It never touches a GPU, network, home or
// real model; it writes only under the output paths named in the config/args.
package main

import (
	"bufio"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "linm21mock: missing command")
		return 2
	}
	switch args[0] {
	case "--version", "version":
		fmt.Println(envOr("M21_FAKE_SOUP_VERSION", "soup v0.78.1"))
		return 0
	case "doctor":
		if os.Getenv("M21_FAKE_DOCTOR_FAIL") != "" {
			fmt.Println("soup doctor: CUDA unavailable (fake failure)")
			return 1
		}
		fmt.Println("soup doctor: CUDA available, all dependencies OK")
		fmt.Println("All checks passed!")
		return 0
	case "train":
		return runTrain(args[1:])
	case "infer":
		return runInfer(args[1:])
	default:
		fmt.Fprintf(os.Stderr, "linm21mock: unsupported command %q\n", args[0])
		return 2
	}
}

func envOr(name, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(name)); value != "" {
		return value
	}
	return fallback
}

func fail(format string, args ...any) int {
	fmt.Fprintf(os.Stderr, "linm21mock: "+format+"\n", args...)
	return 1
}

func sha256File(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}

type mockConfig struct {
	Base          string
	Train         string
	Output        string
	ValSplit      float64
	Epochs        int
	R             int
	Alpha         int
	TargetModules []string
	HasValSplit   bool
}

// parseConfig reads the small pinned YAML subset used by the M21 profiles.
func parseConfig(path string) (mockConfig, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return mockConfig{}, err
	}
	config := mockConfig{Epochs: 1}
	scanner := bufio.NewScanner(strings.NewReader(strings.TrimPrefix(string(data), "\ufeff")))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		value = strings.TrimSpace(value)
		switch strings.TrimSpace(key) {
		case "base":
			config.Base = value
		case "train":
			config.Train = value
		case "output":
			config.Output = value
		case "val_split":
			number, err := strconv.ParseFloat(value, 64)
			if err != nil {
				return mockConfig{}, fmt.Errorf("val_split: %w", err)
			}
			config.ValSplit = number
			config.HasValSplit = true
		case "epochs":
			number, err := strconv.Atoi(value)
			if err != nil {
				return mockConfig{}, fmt.Errorf("epochs: %w", err)
			}
			config.Epochs = number
		case "r":
			number, err := strconv.Atoi(value)
			if err != nil {
				return mockConfig{}, fmt.Errorf("r: %w", err)
			}
			config.R = number
		case "alpha":
			number, err := strconv.Atoi(value)
			if err != nil {
				return mockConfig{}, fmt.Errorf("alpha: %w", err)
			}
			config.Alpha = number
		case "target_modules":
			value = strings.Trim(value, "[]")
			for _, part := range strings.Split(value, ",") {
				if module := strings.TrimSpace(part); module != "" {
					config.TargetModules = append(config.TargetModules, module)
				}
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return mockConfig{}, err
	}
	if config.Base == "" || config.Train == "" || config.Output == "" {
		return mockConfig{}, fmt.Errorf("config is missing base/train/output")
	}
	return config, nil
}

// fakeSafetensors writes a minimal valid safetensors file with one non-zero
// F16 tensor so the factory's header/parameter/non-zero verification runs.
func fakeSafetensors(path string, r int) error {
	if r <= 0 {
		r = 8
	}
	bytes := int64(r * r * 2)
	header := fmt.Sprintf(`{"fake.lora_A":{"dtype":"F16","shape":[%d,%d],"data_offsets":[0,%d]}}`, r, r, bytes)
	buffer := make([]byte, 8+len(header)+int(bytes))
	binary.LittleEndian.PutUint64(buffer[:8], uint64(len(header)))
	copy(buffer[8:8+len(header)], header)
	for index := 8 + len(header); index < len(buffer); index++ {
		buffer[index] = byte(index%251) + 1 // non-zero data
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, buffer, 0o644)
}

func runTrain(args []string) int {
	configPath := ""
	for index := 0; index < len(args); index++ {
		switch args[index] {
		case "--config", "-c":
			if index+1 < len(args) {
				configPath = args[index+1]
				index++
			}
		case "--yes", "-y":
		}
	}
	if configPath == "" {
		return fail("train requires --config <path>")
	}
	config, err := parseConfig(configPath)
	if err != nil {
		return fail("parse config: %v", err)
	}
	if os.Getenv("M21_FAKE_TRAIN_FAIL") != "" {
		fmt.Fprintln(os.Stderr, "simulated training failure before any adapter was written")
		return 1
	}
	dataHash, err := sha256File(config.Train)
	if err != nil {
		return fail("read training data: %v", err)
	}
	rows := 0
	if data, readErr := os.ReadFile(config.Train); readErr == nil {
		for _, line := range strings.Split(strings.TrimSuffix(string(data), "\n"), "\n") {
			if strings.TrimSpace(line) != "" {
				rows++
			}
		}
	}
	if os.Getenv("M21_FAKE_BAD_DATA_HASH") != "" {
		dataHash = strings.Repeat("0", 64)
	}
	runID := envOr("M21_FAKE_RUN_ID", "run_fake_20260101_000000_0000")
	outputDir := config.Output
	if err := os.MkdirAll(outputDir, 0o755); err != nil {
		return fail("create output dir: %v", err)
	}
	targetModules := append([]string{}, config.TargetModules...)
	if os.Getenv("M21_FAKE_ADAPTER_MISMATCH") != "" {
		targetModules = []string{"q_proj", "v_proj"}
	}
	adapterConfig := map[string]any{
		"base_model_name_or_path": config.Base,
		"r":                       config.R,
		"lora_alpha":              config.Alpha,
		"lora_dropout":            0.05,
		"target_modules":          targetModules,
		"peft_type":               "LORA",
		"task_type":               "CAUSAL_LM",
	}
	configBytes, _ := json.MarshalIndent(adapterConfig, "", "  ")
	if err := os.WriteFile(filepath.Join(outputDir, "adapter_config.json"), append(configBytes, '\n'), 0o644); err != nil {
		return fail("write adapter_config.json: %v", err)
	}
	if err := fakeSafetensors(filepath.Join(outputDir, "adapter_model.safetensors"), config.R); err != nil {
		return fail("write adapter_model.safetensors: %v", err)
	}
	soupRun := map[string]any{
		"base_model":           config.Base,
		"base_revision":        envOr("M21_FAKE_BASE_REVISION", "fake-revision-0000000000000000000000000000000000000000"),
		"base_revision_source": "fake_fixture",
		"run_id":               runID,
		"schema_version":       1,
		"training_data_sha256": dataHash,
	}
	runBytes, _ := json.Marshal(soupRun)
	if err := os.WriteFile(filepath.Join(outputDir, "soup_run.json"), append(runBytes, '\n'), 0o644); err != nil {
		return fail("write soup_run.json: %v", err)
	}
	if err := os.WriteFile(filepath.Join(outputDir, "chat_template.jinja"), []byte("{{ messages }}\n"), 0o644); err != nil {
		return fail("write chat_template.jinja: %v", err)
	}
	if err := os.WriteFile(filepath.Join(outputDir, "tokenizer.json"), []byte(`{"version":"1.0","model":{"type":"fake"}}`+"\n"), 0o644); err != nil {
		return fail("write tokenizer.json: %v", err)
	}
	if err := os.WriteFile(filepath.Join(outputDir, "tokenizer_config.json"), []byte(`{"tokenizer_class":"FakeTokenizer"}`+"\n"), 0o644); err != nil {
		return fail("write tokenizer_config.json: %v", err)
	}
	if err := os.WriteFile(filepath.Join(outputDir, "README.md"), []byte("# fake M21 adapter\n"), 0o644); err != nil {
		return fail("write README.md: %v", err)
	}

	evalLoss := envOr("M21_FAKE_EVAL_LOSS", "1.2500")
	valRows := 0
	if config.HasValSplit && config.ValSplit > 0 {
		valRows = rows - int(float64(rows)*(1-config.ValSplit))
	}
	perEpoch := rows
	if config.HasValSplit && config.ValSplit > 0 {
		perEpoch = int(float64(rows) * (1 - config.ValSplit))
	}
	steps := perEpoch * config.Epochs
	fmt.Printf("{'loss': '0.9500', 'grad_norm': '1.2', 'learning_rate': '0.0001', 'epoch': '0.5'}\n")
	fmt.Printf("{'loss': '0.9000', 'grad_norm': '1.1', 'learning_rate': '0.00005', 'epoch': '1'}\n")
	if valRows > 0 && os.Getenv("M21_FAKE_NO_VAL_LOSS") == "" {
		fmt.Printf("{'eval_loss': '%s', 'eval_runtime': '0.10', 'eval_samples_per_second': '10.0', 'epoch': '1'}\n", evalLoss)
	}
	fmt.Printf("{'train_runtime': '2.50', 'train_steps_per_second': '1.0', 'train_loss': '0.9000', 'epoch': '1'}\n")
	fmt.Printf("Step: %d/%d\n", steps, steps)
	if valRows > 0 && os.Getenv("M21_FAKE_NO_VAL_LOSS") == "" {
		fmt.Printf("Val loss: %s\n", evalLoss)
	}
	fmt.Printf("GPU peak: 1.2/8.0 GB\n")
	fmt.Printf("Run ID: %s\n", runID)
	fmt.Printf("Output: %s\n", outputDir)
	return 0
}

func runInfer(args []string) int {
	var (
		model       string
		base        string
		input       string
		output      string
		maxTokens   = 112
		temperature = "0"
	)
	for index := 0; index < len(args); index++ {
		switch args[index] {
		case "--model", "-m":
			if index+1 < len(args) {
				model = args[index+1]
				index++
			}
		case "--base", "-b":
			if index+1 < len(args) {
				base = args[index+1]
				index++
			}
		case "--input", "-i":
			if index+1 < len(args) {
				input = args[index+1]
				index++
			}
		case "--output", "-o":
			if index+1 < len(args) {
				output = args[index+1]
				index++
			}
		case "--max-tokens":
			if index+1 < len(args) {
				maxTokens, _ = strconv.Atoi(args[index+1])
				index++
			}
		case "--temperature", "-t":
			if index+1 < len(args) {
				temperature = args[index+1]
				index++
			}
		}
	}
	if model == "" || input == "" || output == "" {
		return fail("infer requires --model, --input and --output")
	}
	_ = base
	if temperature != "0" {
		return fail("fake infer only supports --temperature 0 (got %q)", temperature)
	}
	if maxTokens <= 0 {
		return fail("infer --max-tokens must be > 0")
	}
	cwd, err := os.Getwd()
	if err != nil {
		return fail("getwd: %v", err)
	}
	absOutput, err := filepath.Abs(output)
	if err != nil {
		return fail("resolve output: %v", err)
	}
	relative, relErr := filepath.Rel(cwd, absOutput)
	if relErr != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return fail("--output must stay under the current working directory")
	}
	adapterConfig := filepath.Join(model, "adapter_config.json")
	if _, err := os.Stat(adapterConfig); err != nil {
		return fail("adapter config not found under %s", model)
	}
	if os.Getenv("M21_FAKE_INFER_FAIL") != "" {
		fmt.Fprintln(os.Stderr, "simulated inference failure")
		return 1
	}
	prompts, err := readPrompts(input)
	if err != nil {
		return fail("read prompts: %v", err)
	}
	responses := prompts
	if path := os.Getenv("M21_FAKE_INFER_RESPONSES"); path != "" {
		data, err := os.ReadFile(path)
		if err != nil {
			return fail("read fake responses %s: %v", path, err)
		}
		var list []string
		if err := json.Unmarshal(data, &list); err != nil {
			return fail("parse fake responses: %v", err)
		}
		responses = make([]string, len(prompts))
		for index := range prompts {
			if index < len(list) {
				responses[index] = list[index]
			} else {
				responses[index] = "fake response"
			}
		}
	}
	if os.Getenv("M21_FAKE_INFER_MISSING") != "" && len(prompts) > 0 {
		prompts = prompts[:len(prompts)-1]
		responses = responses[:len(responses)-1]
	}
	var builder strings.Builder
	for index, prompt := range prompts {
		echo := prompt
		if os.Getenv("M21_FAKE_INFER_PROMPT_MISMATCH") != "" && index == 0 {
			echo = "tampered prompt echo"
		}
		line, _ := json.Marshal(map[string]any{
			"prompt":           echo,
			"response":         responses[index],
			"tokens_generated": len([]rune(responses[index])),
		})
		builder.Write(line)
		builder.WriteByte('\n')
	}
	if err := os.WriteFile(absOutput, []byte(builder.String()), 0o644); err != nil {
		return fail("write responses: %v", err)
	}
	return 0
}

func readPrompts(path string) ([]string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	text := strings.TrimPrefix(string(data), "\ufeff")
	var prompts []string
	for index, line := range strings.Split(text, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var row struct {
			Prompt string `json:"prompt"`
		}
		if err := json.Unmarshal([]byte(line), &row); err != nil {
			return nil, fmt.Errorf("line %d: %w", index+1, err)
		}
		prompts = append(prompts, row.Prompt)
	}
	return prompts, nil
}
