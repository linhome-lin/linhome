package tools

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func newTestRegistry(t *testing.T) *Registry {
	t.Helper()
	registry, err := NewRegistry(t.TempDir(), DefaultPolicy())
	if err != nil {
		t.Fatalf("new registry: %v", err)
	}
	return registry
}

func run(t *testing.T, registry *Registry, name string, arguments any) Result {
	t.Helper()
	var raw string
	if text, ok := arguments.(string); ok {
		raw = text
	} else {
		encoded, err := json.Marshal(arguments)
		if err != nil {
			t.Fatalf("marshal arguments: %v", err)
		}
		raw = string(encoded)
	}
	return registry.Execute(context.Background(), name, raw)
}

func TestSchemasAreTheSixNativeTools(t *testing.T) {
	registry := newTestRegistry(t)
	schemas := registry.Schemas()
	var names []string
	for _, schema := range schemas {
		names = append(names, schema.Name)
		if schema.Description == "" || schema.Parameters == nil {
			t.Fatalf("schema %q is incomplete", schema.Name)
		}
		if schema.Parameters["type"] != "object" {
			t.Fatalf("schema %q parameters are not an object schema", schema.Name)
		}
	}
	want := "pwsh,read,write,edit,grep,glob"
	if strings.Join(names, ",") != want {
		t.Fatalf("tools = %v, want %s", names, want)
	}
}

func TestWriteReadEditRoundTrip(t *testing.T) {
	registry := newTestRegistry(t)
	if result := run(t, registry, "write", map[string]any{"file_path": "notes/hello.txt", "content": "alpha\nbeta\n"}); result.IsError {
		t.Fatalf("write: %s", result.Text)
	}
	if _, err := os.Stat(filepath.Join(registry.Workspace(), "notes", "hello.txt")); err != nil {
		t.Fatalf("file not written when its parent was created: %v", err)
	}
	read := run(t, registry, "read", map[string]any{"file_path": "notes/hello.txt"})
	if read.IsError || !strings.Contains(read.Text, "1: alpha") || !strings.Contains(read.Text, "2: beta") {
		t.Fatalf("read = %+v", read)
	}
	edit := run(t, registry, "edit", map[string]any{"file_path": "notes/hello.txt", "old_string": "alpha", "new_string": "gamma"})
	if edit.IsError {
		t.Fatalf("edit: %s", edit.Text)
	}
	contents, err := os.ReadFile(filepath.Join(registry.Workspace(), "notes", "hello.txt"))
	if err != nil {
		t.Fatalf("read edited file: %v", err)
	}
	if string(contents) != "gamma\nbeta\n" {
		t.Fatalf("edited contents = %q", contents)
	}
	missing := run(t, registry, "edit", map[string]any{"file_path": "notes/hello.txt", "old_string": "absent", "new_string": "x"})
	if !missing.IsError || missing.ErrorCode != "EDIT_FAILED" {
		t.Fatalf("missing old_string = %+v", missing)
	}
	ambiguous := run(t, registry, "write", map[string]any{"file_path": "twice.txt", "content": "x x"})
	_ = ambiguous
	ambiguous = run(t, registry, "edit", map[string]any{"file_path": "twice.txt", "old_string": "x", "new_string": "y"})
	if !ambiguous.IsError || !strings.Contains(ambiguous.Text, "appears 2 times") {
		t.Fatalf("ambiguous edit = %+v", ambiguous)
	}
	replaced := run(t, registry, "edit", map[string]any{"file_path": "twice.txt", "old_string": "x", "new_string": "y", "replace_all": true})
	if replaced.IsError {
		t.Fatalf("replace_all: %s", replaced.Text)
	}
}

func TestPathConfinement(t *testing.T) {
	registry := newTestRegistry(t)
	outside := t.TempDir()
	outsideFile := filepath.Join(outside, "escape.txt")
	if err := os.WriteFile(outsideFile, []byte("outside"), 0o600); err != nil {
		t.Fatalf("write outside fixture: %v", err)
	}
	cases := []any{
		map[string]any{"file_path": "../escape.txt"},
		map[string]any{"file_path": `..\escape.txt`},
		map[string]any{"file_path": outsideFile},
		map[string]any{"file_path": `C:\Windows\win.ini`},
	}
	for _, arguments := range cases {
		result := run(t, registry, "read", arguments)
		if !result.IsError || result.ErrorCode != "PATH_DENIED" {
			t.Fatalf("read %v = %+v, want PATH_DENIED", arguments, result)
		}
	}
	if result := run(t, registry, "write", map[string]any{"file_path": outsideFile, "content": "x"}); !result.IsError {
		t.Fatalf("write outside workspace was allowed: %+v", result)
	}
	if result := run(t, registry, "grep", map[string]any{"pattern": "outside", "path": outside}); !result.IsError {
		t.Fatalf("grep outside workspace was allowed: %+v", result)
	}
}

func TestGrepAndGlob(t *testing.T) {
	registry := newTestRegistry(t)
	files := map[string]string{
		"a.txt":     "alpha needle\n",
		"b.go":      "package b // needle\n",
		"sub/c.txt": "gamma needle\n",
	}
	for name, content := range files {
		if result := run(t, registry, "write", map[string]any{"file_path": name, "content": content}); result.IsError {
			t.Fatalf("write %s: %s", name, result.Text)
		}
	}
	grep := run(t, registry, "grep", map[string]any{"pattern": "needle", "include": "*.txt"})
	if grep.IsError {
		t.Fatalf("grep: %s", grep.Text)
	}
	if !strings.Contains(grep.Text, "a.txt:1:") || !strings.Contains(grep.Text, "sub/c.txt:1:") {
		t.Fatalf("grep results = %s", grep.Text)
	}
	if strings.Contains(grep.Text, "b.go") {
		t.Fatalf("include filter failed: %s", grep.Text)
	}
	glob := run(t, registry, "glob", map[string]any{"pattern": "**/*.txt"})
	if glob.IsError {
		t.Fatalf("glob: %s", glob.Text)
	}
	for _, want := range []string{"a.txt", "sub/c.txt"} {
		if !strings.Contains(glob.Text, want) {
			t.Fatalf("glob %q missing %q: %s", "**/*.txt", want, glob.Text)
		}
	}
	basenameGlob := run(t, registry, "glob", map[string]any{"pattern": "*.go"})
	if !strings.Contains(basenameGlob.Text, "b.go") {
		t.Fatalf("basename glob = %s", basenameGlob.Text)
	}
}

func TestShellAllowlistPolicy(t *testing.T) {
	policy := DefaultPolicy()
	allowed := []string{
		"echo hi",
		"Write-Output M1",
		"Get-Content notes.txt",
		"Get-ChildItem | Select-String needle",
		"cat a.txt; ls",
	}
	for _, command := range allowed {
		if err := policy.checkShellCommand(command); err != nil {
			t.Fatalf("command %q unexpectedly denied: %v", command, err)
		}
	}
	denied := []string{
		"",
		"Remove-Item -Recurse .",
		"Set-Content out.txt data",
		"echo hi > out.txt",
		"echo hi >> out.txt",
		"& { echo hi }",
		"Invoke-Expression 'echo hi'",
		"cmd /c echo hi",
		"curl https://example.com",
		"Invoke-WebRequest https://example.com",
		"./script.ps1",
		"C:\\Windows\\System32\\calc.exe",
		"$x = Get-Content a.txt",
		"python -c 'print(1)'",
	}
	for _, command := range denied {
		if err := policy.checkShellCommand(command); err == nil {
			t.Fatalf("command %q was allowed, want denial", command)
		}
	}
}

func TestShellExecutesReadOnlyCommand(t *testing.T) {
	registry := newTestRegistry(t)
	result := run(t, registry, "pwsh", map[string]any{
		"command":     "Write-Output M1_TOOL_MARKER",
		"description": "Print the workshop marker.",
	})
	if result.IsError {
		t.Fatalf("pwsh marker command failed: %s", result.Text)
	}
	if !strings.Contains(result.Text, "M1_TOOL_MARKER") {
		t.Fatalf("pwsh output = %s", result.Text)
	}
	if !strings.Contains(result.Text, "exit code: 0") {
		t.Fatalf("pwsh output has no exit code: %s", result.Text)
	}
	denied := run(t, registry, "pwsh", map[string]any{
		"command":     "Remove-Item important.txt",
		"description": "Try to delete a file.",
	})
	if !denied.IsError || denied.ErrorCode != "APPROVAL_DENIED" {
		t.Fatalf("denied command = %+v", denied)
	}
}

func TestShellEnvironmentIsScrubbed(t *testing.T) {
	registry := newTestRegistry(t)
	t.Setenv("DEEPSEEK_API_KEY", "super-secret-test-key")
	result := run(t, registry, "pwsh", map[string]any{
		"command":     `Write-Output "key=[$env:DEEPSEEK_API_KEY]"`,
		"description": "Print the API key variable.",
	})
	if result.IsError {
		t.Fatalf("pwsh env command failed: %s", result.Text)
	}
	if strings.Contains(result.Text, "super-secret-test-key") {
		t.Fatalf("tool subprocess leaked DEEPSEEK_API_KEY: %s", result.Text)
	}
	if !strings.Contains(result.Text, "key=[]") {
		t.Fatalf("expected empty key variable, got: %s", result.Text)
	}
}

func TestInvalidToolArgumentsAndUnknownTool(t *testing.T) {
	registry := newTestRegistry(t)
	invalid := run(t, registry, "read", `{not json`)
	if !invalid.IsError || invalid.ErrorCode != "INVALID_ARGUMENTS" {
		t.Fatalf("invalid arguments = %+v", invalid)
	}
	missing := run(t, registry, "read", map[string]any{})
	if !missing.IsError || missing.ErrorCode != "INVALID_ARGUMENTS" {
		t.Fatalf("missing argument = %+v", missing)
	}
	unknown := run(t, registry, "vs_build", map[string]any{})
	if !unknown.IsError || unknown.ErrorCode != "UNKNOWN_TOOL" {
		t.Fatalf("unknown tool = %+v", unknown)
	}
}

func TestRegistryExtensionTools(t *testing.T) {
	registry := newTestRegistry(t)
	native := len(registry.Schemas())
	executed := 0
	registry.AddExtension(Extension{
		Schema: Schema{Name: "memory", Description: "test extension", Parameters: objectSchema(map[string]any{})},
		Execute: func(_ context.Context, arguments string) Result {
			executed++
			return Result{Text: "extension:" + arguments}
		},
	})
	if got, want := len(registry.Schemas()), native+1; got != want {
		t.Fatalf("schemas = %d, want %d", got, want)
	}
	if extensions := registry.Extensions(); len(extensions) != 1 || extensions[0].Schema.Name != "memory" {
		t.Fatalf("extensions = %+v", extensions)
	}
	result := registry.Execute(context.Background(), "memory", `{"x":1}`)
	if result.IsError || result.Text != `extension:{"x":1}` {
		t.Fatalf("extension result = %+v", result)
	}
	if executed != 1 {
		t.Fatalf("extension executed %d times", executed)
	}
	// Unknown tools still fail even with an extension registry.
	unknown := registry.Execute(context.Background(), "nope", `{}`)
	if !unknown.IsError || unknown.ErrorCode != "UNKNOWN_TOOL" {
		t.Fatalf("unknown tool result = %+v", unknown)
	}
	// A duplicate name is a startup programming error, not a silent shadow.
	duplicate := func() {
		registry.AddExtension(Extension{
			Schema:  Schema{Name: "memory"},
			Execute: func(context.Context, string) Result { return Result{} },
		})
	}
	assertPanic(t, "duplicate extension name", duplicate)
}

func assertPanic(t *testing.T, name string, fn func()) {
	t.Helper()
	defer func() {
		if recover() == nil {
			t.Fatalf("%s did not panic", name)
		}
	}()
	fn()
}
