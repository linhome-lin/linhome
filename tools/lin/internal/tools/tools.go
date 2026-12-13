// Package tools implements the six native workshop tools of the M1 harness:
// pwsh, read, write, edit, grep, and glob. Every filesystem operation is
// confined to one workspace directory, and shell commands run under a
// non-interactive approval allowlist. There is deliberately no registry
// waterfall and no plugin surface: the preset is the product.
package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Schema is one tool declaration. Chat projects it onto the gateway wire
// (input_schema) and onto the journal request/header (parameters).
type Schema struct {
	Name        string
	Description string
	Parameters  map[string]any
}

// Result is one tool call's model-facing outcome. A failed tool call is still
// a completed tool invocation: the model receives IsError with Text, and the
// durable journal error metadata names the failure.
type Result struct {
	Text      string
	IsError   bool
	ErrorName string
	ErrorCode string
}

// Registry executes the native tool set for one workspace.
type Registry struct {
	workspace  string
	policy     Policy
	shell      shellProgram
	extensions []Extension
}

// Extension is one extra tool attached to a Registry beyond the six native
// workshop tools. It exists so a feature (the M5 memory tool) can be projected
// onto the same tool protocol without teaching the filesystem preset about it.
type Extension struct {
	Schema  Schema
	Execute func(ctx context.Context, arguments string) Result
}

// NewRegistry creates the native preset for an absolute workspace directory.
func NewRegistry(workspace string, policy Policy) (*Registry, error) {
	if workspace == "" || !filepath.IsAbs(workspace) {
		return nil, fmt.Errorf("tools: workspace must be an absolute path (got %q)", workspace)
	}
	workspace = filepath.Clean(workspace)
	if err := os.MkdirAll(workspace, 0o755); err != nil {
		return nil, fmt.Errorf("tools: create workspace: %w", err)
	}
	resolved, err := filepath.EvalSymlinks(workspace)
	if err == nil {
		workspace = resolved
	}
	shell, err := detectShell()
	if err != nil {
		return nil, err
	}
	if err := policy.compile(); err != nil {
		return nil, err
	}
	return &Registry{workspace: workspace, policy: policy, shell: shell}, nil
}

// Workspace returns the absolute workspace root.
func (registry *Registry) Workspace() string { return registry.workspace }

// AddExtension registers one extra tool. Extension names must not collide with
// the native six or with an already-registered extension; a collision is a
// programming error and panics at startup rather than shadowing a native tool at
// call time.
func (registry *Registry) AddExtension(extension Extension) {
	if extension.Schema.Name == "" || extension.Execute == nil {
		panic("tools: extension needs a schema name and an executor")
	}
	for _, schema := range registry.Schemas() {
		if schema.Name == extension.Schema.Name {
			panic("tools: duplicate tool name " + extension.Schema.Name)
		}
	}
	registry.extensions = append(registry.extensions, extension)
}

// Extensions returns the registered extension schemas in registration order.
func (registry *Registry) Extensions() []Extension {
	out := make([]Extension, len(registry.extensions))
	copy(out, registry.extensions)
	return out
}

// Schemas returns the model-visible tool declarations in stable order.
func (registry *Registry) Schemas() []Schema {
	schemas := []Schema{
		{
			Name:        "pwsh",
			Description: "Execute a PowerShell command in the workshop workspace and return its output. Commands run non-interactively under an approval allowlist: only read-oriented executables are permitted, and output redirection or file mutation is refused. Use it to inspect, search, and run read-only checks.",
			Parameters: objectSchema(map[string]any{
				"description": map[string]any{
					"type":        "string",
					"description": "Clear, concise description of what this command does in active voice, 5-10 words.",
				},
				"command": map[string]any{
					"type":        "string",
					"description": "The PowerShell command to execute.",
				},
				"timeoutMs": map[string]any{
					"type":        "number",
					"description": "Timeout in milliseconds. The default is 60000 and the cap is 300000.",
				},
				"workdir": map[string]any{
					"type":        "string",
					"description": "Working directory for this command. Defaults to the workshop workspace; must resolve inside the workspace.",
				},
			}, "command", "description"),
		},
		{
			Name:        "read",
			Description: "Read a UTF-8 text file inside the workshop workspace and return line-numbered content.",
			Parameters: objectSchema(map[string]any{
				"file_path": map[string]any{
					"type":        "string",
					"description": "Path to read, resolved against the workshop workspace.",
				},
				"offset": map[string]any{
					"type":        "number",
					"description": "1-based first line to return. Defaults to 1.",
				},
				"limit": map[string]any{
					"type":        "number",
					"description": "Maximum number of lines to return. Defaults to 2000.",
				},
			}, "file_path"),
		},
		{
			Name:        "write",
			Description: "Create or fully replace a UTF-8 text file inside the workshop workspace.",
			Parameters: objectSchema(map[string]any{
				"file_path": map[string]any{
					"type":        "string",
					"description": "Path to write, resolved against the workshop workspace.",
				},
				"content": map[string]any{
					"type":        "string",
					"description": "Full UTF-8 text content to write.",
				},
			}, "file_path", "content"),
		},
		{
			Name:        "edit",
			Description: "Edit an existing UTF-8 text file inside the workshop workspace by replacing literal text.",
			Parameters: objectSchema(map[string]any{
				"file_path": map[string]any{
					"type":        "string",
					"description": "Path to edit, resolved against the workshop workspace.",
				},
				"old_string": map[string]any{
					"type":        "string",
					"description": "Literal text to replace.",
				},
				"new_string": map[string]any{
					"type":        "string",
					"description": "Literal replacement text. Use an empty string to delete the match.",
				},
				"replace_all": map[string]any{
					"type":        "boolean",
					"description": "Replace all matches. Defaults to false; when false, old_string must appear exactly once.",
				},
			}, "file_path", "old_string", "new_string"),
		},
		{
			Name:        "grep",
			Description: "Search file contents inside the workshop workspace with a Go regular expression. Returns matching lines with line numbers, grouped by file.",
			Parameters: objectSchema(map[string]any{
				"pattern": map[string]any{
					"type":        "string",
					"description": "Regular expression to search for (Go RE2 syntax).",
				},
				"path": map[string]any{
					"type":        "string",
					"description": "File or directory to search. Defaults to the workshop workspace; a relative path resolves against it.",
				},
				"include": map[string]any{
					"type":        "string",
					"description": "One glob filter for which files to search (e.g. \"*.go\"). Not a list.",
				},
			}, "pattern"),
		},
		{
			Name:        "glob",
			Description: "Find files, not directories, whose workspace-relative paths match a glob pattern (e.g. \"**/*.go\").",
			Parameters: objectSchema(map[string]any{
				"pattern": map[string]any{
					"type":        "string",
					"description": "Glob pattern to match file paths against (e.g. \"**/*.go\", \"internal/*/*.go\"). A pattern without a slash matches a file name at any depth.",
				},
				"path": map[string]any{
					"type":        "string",
					"description": "Directory to search in. Defaults to the workshop workspace; must resolve inside it.",
				},
			}, "pattern"),
		},
	}
	for _, extension := range registry.extensions {
		schemas = append(schemas, extension.Schema)
	}
	return schemas
}

// Execute runs one tool call. arguments is the raw model JSON string. Unknown
// tools and invalid tool arguments become model-facing errors, never panics.
func (registry *Registry) Execute(ctx context.Context, name, arguments string) Result {
	args, err := decodeArguments(arguments)
	if err != nil {
		return failed("InvalidArguments", "INVALID_ARGUMENTS", fmt.Sprintf("tool %q: %v", name, err))
	}
	switch name {
	case "read":
		return registry.read(args)
	case "write":
		return registry.write(args)
	case "edit":
		return registry.edit(args)
	case "grep":
		return registry.grep(args)
	case "glob":
		return registry.glob(args)
	case "pwsh":
		return registry.pwsh(ctx, args)
	default:
		for _, extension := range registry.extensions {
			if extension.Schema.Name == name {
				return extension.Execute(ctx, arguments)
			}
		}
		return failed("UnknownTool", "UNKNOWN_TOOL", fmt.Sprintf("tool %q is not available in this workshop preset", name))
	}
}

// CapText bounds one model-facing tool result to the shared 64 KiB budget. It is
// exported for extension tools that build their own text.
func CapText(text string) string { return capText(text) }

// decodeArguments parses the model's raw argument object.
func decodeArguments(raw string) (map[string]json.RawMessage, error) {
	if strings.TrimSpace(raw) == "" {
		return map[string]json.RawMessage{}, nil
	}
	var arguments map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &arguments); err != nil {
		return nil, fmt.Errorf("arguments must be one JSON object: %v", err)
	}
	if arguments == nil {
		return nil, fmt.Errorf("arguments must be one JSON object")
	}
	return arguments, nil
}

func failed(name, code, text string) Result {
	return Result{Text: text, IsError: true, ErrorName: name, ErrorCode: code}
}

func succeeded(text string) Result {
	return Result{Text: capText(text)}
}

func stringArgument(args map[string]json.RawMessage, name string) (string, error) {
	raw, ok := args[name]
	if !ok {
		return "", fmt.Errorf("missing required argument %q", name)
	}
	var value string
	if err := json.Unmarshal(raw, &value); err != nil {
		return "", fmt.Errorf("argument %q must be a string", name)
	}
	return value, nil
}

func optionalStringArgument(args map[string]json.RawMessage, name string) string {
	raw, ok := args[name]
	if !ok {
		return ""
	}
	var value string
	if err := json.Unmarshal(raw, &value); err != nil {
		return ""
	}
	return value
}

func optionalNumberArgument(args map[string]json.RawMessage, name string) (int, bool, error) {
	raw, ok := args[name]
	if !ok {
		return 0, false, nil
	}
	var value float64
	if err := json.Unmarshal(raw, &value); err != nil {
		return 0, false, fmt.Errorf("argument %q must be a number", name)
	}
	return int(value), true, nil
}

func optionalBoolArgument(args map[string]json.RawMessage, name string) (bool, error) {
	raw, ok := args[name]
	if !ok {
		return false, nil
	}
	var value bool
	if err := json.Unmarshal(raw, &value); err != nil {
		return false, fmt.Errorf("argument %q must be a boolean", name)
	}
	return value, nil
}

// objectSchema builds one JSON Schema object with required properties.
func objectSchema(properties map[string]any, required ...string) map[string]any {
	requiredList := make([]any, len(required))
	for index, name := range required {
		requiredList[index] = name
	}
	return map[string]any{
		"type":                 "object",
		"properties":           properties,
		"required":             requiredList,
		"additionalProperties": false,
	}
}
