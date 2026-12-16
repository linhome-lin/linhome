package adapters

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/linhome/lin/internal/journal"
)

func TestPinnedConfigTemplatesMatchRenderer(t *testing.T) {
	assets := m21DirT(t)
	profiles, err := LoadProfiles(assets)
	if err != nil {
		t.Fatalf("LoadProfiles: %v", err)
	}
	if len(profiles.Profiles) != 3 {
		t.Fatalf("profiles = %d, want 3", len(profiles.Profiles))
	}
	for name, profile := range profiles.Profiles {
		rendered := RenderConfigTemplate(name, profile)
		path := filepath.Join(assets, "configs", name+".yaml")
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read template %s: %v", path, err)
		}
		if string(data) != rendered {
			t.Fatalf("pinned config %s differs from the renderer (run `lin adapters train --dry-run` to inspect); template:\n%s\nrendered:\n%s", path, string(data), rendered)
		}
		for _, module := range requiredTargetModules {
			if !strings.Contains(rendered, module) {
				t.Fatalf("profile %s config does not name target module %s", name, module)
			}
		}
		if !strings.Contains(rendered, "val_split: __VAL_SPLIT__") || !strings.Contains(rendered, "train: __RUN_DIR__/data/sft.jsonl") || !strings.Contains(rendered, "output: __RUN_DIR__/adapter") {
			t.Fatalf("profile %s template is missing placeholders", name)
		}
		if strings.Contains(rendered, "target_modules: auto") {
			t.Fatalf("profile %s still uses target_modules: auto", name)
		}
		if profile.StreamLayers {
			if !strings.Contains(rendered, "stream_layers: true") || !strings.Contains(rendered, "stream_source: auto") || !strings.Contains(rendered, "stream_buffers: 2") {
				t.Fatalf("streamed profile %s is missing its streaming block", name)
			}
		} else if strings.Contains(rendered, "stream_layers") {
			t.Fatalf("resident profile %s unexpectedly has stream_layers", name)
		}
	}
	// The default profile is the 48 GB resident default.
	if profiles.DefaultProfile != "qwen25-7b-qlora-resident-48gb" {
		t.Fatalf("default profile = %q, want qwen25-7b-qlora-resident-48gb", profiles.DefaultProfile)
	}
}

func TestProfileValidationRejectsLooseSettings(t *testing.T) {
	assets := m21DirT(t)
	profiles, err := LoadProfiles(assets)
	if err != nil {
		t.Fatalf("LoadProfiles: %v", err)
	}
	base := profiles.Profiles["qwen25-7b-qlora-resident-48gb"]
	cases := []struct {
		name   string
		edit   func(*Profile)
		needle string
	}{
		{"automatic target modules", func(p *Profile) { p.Lora.TargetModules = []string{"q_proj", "v_proj"} }, "targetModules"},
		{"stream blocks without stream mode", func(p *Profile) { p.StreamLayers = true; p.StreamSource = "ram"; p.StreamBuffers = 2 }, "stream mode"},
		{"unpinned soup", func(p *Profile) { p.SoupVersion = "latest" }, "soupVersion"},
		{"full fine-tune switch", func(p *Profile) { p.Quantization = "none" }, "4bit"},
		{"no holdout unrelated", func(p *Profile) { p.Lora.R = 0 }, "lora"},
	}
	for _, testCase := range cases {
		profile := base
		profile.Lora.TargetModules = append([]string{}, base.Lora.TargetModules...)
		testCase.edit(&profile)
		err := profile.Validate(testCase.name)
		if err == nil || !strings.Contains(err.Error(), testCase.needle) {
			t.Fatalf("%s: error = %v, want mention of %q", testCase.name, err, testCase.needle)
		}
	}
	if _, err := LoadProfiles(t.TempDir()); err == nil || !journal.IsData(err) {
		t.Fatalf("LoadProfiles on empty dir = %v, want data error", err)
	}
}

func TestFindAssetsDir(t *testing.T) {
	assets := m21DirT(t)
	found, err := FindAssetsDir(assets)
	if err != nil || found != assets {
		t.Fatalf("FindAssetsDir(explicit) = %q, %v", found, err)
	}
	t.Setenv("LINHOME_M21_DIR", assets)
	found, err = FindAssetsDir("")
	if err != nil || found != assets {
		t.Fatalf("FindAssetsDir(env) = %q, %v", found, err)
	}
	t.Setenv("LINHOME_M21_DIR", "")
	// Walking up from the package directory must find the repo's tools/m21.
	found, err = FindAssetsDir("")
	if err != nil || found != assets {
		t.Fatalf("FindAssetsDir(walk up) = %q, %v", found, err)
	}
	if _, err := FindAssetsDir(t.TempDir()); err == nil || !journal.IsUsage(err) {
		t.Fatalf("FindAssetsDir(bogus) = %v, want usage error", err)
	}
}
