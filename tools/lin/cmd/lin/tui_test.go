package main

import (
	"strings"
	"testing"

	"github.com/linhome/lin/internal/chat"
	"github.com/linhome/lin/internal/local"
)

// runTUICLI invokes the CLI with an explicit stdin.
func runTUICLI(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var stdout, stderr strings.Builder
	code := runWithInput(append([]string{"tui"}, args...), strings.NewReader(""), &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

func TestTUIHelp(t *testing.T) {
	code, stdout, _ := runTUICLI(t, "--help")
	if code != exitOK {
		t.Fatalf("tui --help: code=%d", code)
	}
	for _, want := range []string{"lin tui", "/sessions", "/provider [local|remote]", "/local [start|stop|status]", "/compact", "ctrl+c", "--turn-timeout"} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("tui usage does not mention %q", want)
		}
	}
}

func TestTUIConfigurationFailures(t *testing.T) {
	// Unknown flag.
	if code, _, stderr := runTUICLI(t, "--bogus"); code != exitUsage || !strings.Contains(stderr, "unknown option") {
		t.Fatalf("unknown flag: code=%d stderr=%q", code, stderr)
	}
	// A positional task is a REPL/headless concept; the TUI takes prompts inside.
	if code, _, stderr := runTUICLI(t, "do the thing"); code != exitUsage || !strings.Contains(stderr, "unexpected arguments") {
		t.Fatalf("positional task: code=%d stderr=%q", code, stderr)
	}
	// The remote route needs the environment key, exactly like lin chat.
	t.Setenv("DEEPSEEK_API_KEY", "")
	t.Setenv("DEEPSEEK_BASE_URL", "")
	if code, _, stderr := runTUICLI(t, "--home", t.TempDir()); code != exitUsage || !strings.Contains(stderr, "DEEPSEEK_API_KEY") {
		t.Fatalf("missing key: code=%d stderr=%q", code, stderr)
	}
	// A local route needs a loopback base URL.
	if code, _, stderr := runTUICLI(t, "--provider", "local", "--home", t.TempDir()); code != exitUsage || !strings.Contains(stderr, "loopback") {
		t.Fatalf("non-loopback local route: code=%d stderr=%q", code, stderr)
	}
	// The live home is refused before the UI starts.
	t.Setenv("DEEPSEEK_API_KEY", "test-key")
	if code, _, stderr := runTUICLI(t, "--home", `C:\Linhome\home`); code != exitRefusal || !strings.Contains(stderr, "refusing") {
		t.Fatalf("live home: code=%d stderr=%q", code, stderr)
	}
	// Flag parsing of the TUI-only deadline.
	if code, _, stderr := runTUICLI(t, "--home", t.TempDir(), "--turn-timeout", "soon"); code != exitUsage || !strings.Contains(stderr, "turn-timeout") {
		t.Fatalf("bad timeout: code=%d stderr=%q", code, stderr)
	}
}

// TestBuildChatConfigShared pins the flag -> runner projection both surfaces use.
func TestBuildChatConfigShared(t *testing.T) {
	t.Setenv("DEEPSEEK_API_KEY", "test-key")
	flags, err := parseFlags([]string{
		"--home", t.TempDir(),
		"--model", "deepseek-pro",
		"--effort", "low",
		"--max-turns", "3",
	}, chatFlagSpecs())
	if err != nil {
		t.Fatalf("parse flags: %v", err)
	}
	config, setup, err := buildChatConfig(flags)
	if err != nil {
		t.Fatalf("build config: %v", err)
	}
	if config.Model != "deepseek-pro" || config.Effort != "low" || config.MaxSteps != 3 {
		t.Fatalf("config projection = %+v", config)
	}
	if config.Provider != chat.DefaultProvider || config.APIKey != "test-key" {
		t.Fatalf("remote provider/key = %q/%q", config.Provider, config.APIKey)
	}
	if setup.localRoute || setup.remoteBaseURL == "" || setup.fallback != nil {
		t.Fatalf("remote setup = %+v", setup)
	}

	// The local route normalizes the provider name, clears the credential, and
	// records the loopback base URL with its cache root.
	flags, err = parseFlags([]string{
		"--home", t.TempDir(),
		"--provider", "local",
		"--base-url", "http://127.0.0.1:8080",
		"--local-cache-root", t.TempDir(),
	}, chatFlagSpecs())
	if err != nil {
		t.Fatalf("parse local flags: %v", err)
	}
	config, setup, err = buildChatConfig(flags)
	if err != nil {
		t.Fatalf("build local config: %v", err)
	}
	if !setup.localRoute || config.Provider != local.LocalRouteName || config.APIKey != "" {
		t.Fatalf("local config = %+v setup=%+v", config, setup)
	}
	if config.Local == nil || config.HealthCheck == nil {
		t.Fatalf("local route missing telemetry/health: %+v", config)
	}
	if setup.remoteProvider != chat.DefaultProvider || !strings.HasPrefix(setup.remoteBaseURL, "https://") {
		t.Fatalf("local setup remote route = %+v", setup)
	}
	if setup.cacheRoot == "" {
		t.Fatalf("local setup cache root is empty")
	}
}
