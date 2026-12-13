package tui

import (
	"fmt"
	"strconv"
	"strings"
)

// CommandKind identifies one slash command.
type CommandKind string

const (
	// CommandHelp shows the keybinding and command overlay.
	CommandHelp CommandKind = "help"
	// CommandQuit ends the TUI.
	CommandQuit CommandKind = "quit"
	// CommandNew starts a fresh session under the same home.
	CommandNew CommandKind = "new"
	// CommandSessions opens the session picker.
	CommandSessions CommandKind = "sessions"
	// CommandResume resumes a stored session by id, or opens the picker.
	CommandResume CommandKind = "resume"
	// CommandModel shows or changes the model id on the current route.
	CommandModel CommandKind = "model"
	// CommandProvider switches between the remote and local routes.
	CommandProvider CommandKind = "provider"
	// CommandLocal controls the loopback local runtime.
	CommandLocal CommandKind = "local"
	// CommandCompact runs one manual context compaction.
	CommandCompact CommandKind = "compact"
	// CommandMemory reads the attached living-memory store.
	CommandMemory CommandKind = "memory"
)

// Command is one parsed slash-command invocation.
type Command struct {
	Kind CommandKind
	// Args are the whitespace-separated arguments after the command name.
	Args []string
	// Raw is the full trimmed command line, kept for history recall.
	Raw string
}

// commandSpec is the per-command arity/choice contract.
type commandSpec struct {
	kind CommandKind
	// usage is the one-line synopsis shown by /help.
	usage string
	// summary is the human description shown by /help.
	summary string
}

// commandSpecs is the slash-command table, keyed by the command name without the
// leading slash. Aliases are listed separately.
var commandSpecs = map[string]commandSpec{
	"help":     {kind: CommandHelp, usage: "/help", summary: "show keybindings and commands"},
	"quit":     {kind: CommandQuit, usage: "/quit", summary: "exit the TUI (also /exit)"},
	"new":      {kind: CommandNew, usage: "/new", summary: "start a new session in this home"},
	"sessions": {kind: CommandSessions, usage: "/sessions", summary: "pick a stored session to resume"},
	"resume":   {kind: CommandResume, usage: "/resume [<id>]", summary: "resume a stored session by id, or open the picker"},
	"model":    {kind: CommandModel, usage: "/model [<id>]", summary: "show or change the model id"},
	"provider": {kind: CommandProvider, usage: "/provider [local|remote]", summary: "show or switch the model route"},
	"local":    {kind: CommandLocal, usage: "/local [start|stop|status]", summary: "control the loopback llama.cpp runtime"},
	"compact":  {kind: CommandCompact, usage: "/compact [--dry-run]", summary: "compact the context into a checkpoint"},
	"memory":   {kind: CommandMemory, usage: "/memory [stats|search <q>|timeline [n]|get <id>|board]", summary: "read the attached living-memory store"},
}

// commandAliases maps alternate spellings onto the canonical table key.
var commandAliases = map[string]string{
	"exit": "quit",
	"q":    "quit",
	"?":    "help",
}

// ParseCommand parses one input line. ok reports whether the line is a slash
// command at all; err reports a malformed or unknown command, which the TUI
// renders as a notice without submitting a prompt. Ordinary prompt text returns
// ok=false and a nil error. A prompt whose first character must be a literal
// slash cannot be expressed on this surface (the REPL has the same rule for
// /exit); every other prompt is ordinary text.
func ParseCommand(line string) (command Command, ok bool, err error) {
	trimmed := strings.TrimSpace(line)
	if !strings.HasPrefix(trimmed, "/") {
		return Command{}, false, nil
	}
	fields := strings.Fields(trimmed)
	if len(fields) == 0 || fields[0] == "/" {
		return Command{}, true, fmt.Errorf("empty command; try /help")
	}
	name := strings.ToLower(strings.TrimPrefix(fields[0], "/"))
	args := fields[1:]
	canonical := name
	if alias, found := commandAliases[name]; found {
		canonical = alias
	}
	spec, known := commandSpecs[canonical]
	if !known {
		return Command{}, true, fmt.Errorf("unknown command %q; try /help", name)
	}
	if validationErr := validateCommandArgs(spec.kind, args); validationErr != nil {
		return Command{}, true, validationErr
	}
	return Command{Kind: spec.kind, Args: args, Raw: trimmed}, true, nil
}

// validateCommandArgs enforces each command's argument contract.
func validateCommandArgs(kind CommandKind, args []string) error {
	fail := func(usage string) error { return fmt.Errorf("usage: %s", usage) }
	switch kind {
	case CommandHelp, CommandQuit, CommandNew, CommandSessions:
		if len(args) != 0 {
			return fail(commandSpecs[canonicalCommandName(kind)].usage)
		}
	case CommandResume, CommandModel:
		if len(args) > 1 {
			return fail(commandSpecs[canonicalCommandName(kind)].usage)
		}
	case CommandProvider:
		if len(args) > 1 {
			return fail("/provider [local|remote]")
		}
		if len(args) == 1 {
			switch strings.ToLower(args[0]) {
			case "local", "remote", "status":
			default:
				return fmt.Errorf("unknown route %q; use /provider local or /provider remote", args[0])
			}
		}
	case CommandLocal:
		if len(args) > 1 {
			return fail("/local [start|stop|status]")
		}
		if len(args) == 1 {
			switch strings.ToLower(args[0]) {
			case "start", "stop", "status":
			default:
				return fmt.Errorf("unknown local action %q; use /local start, /local stop, or /local status", args[0])
			}
		}
	case CommandCompact:
		if len(args) > 1 || (len(args) == 1 && args[0] != "--dry-run") {
			return fail("/compact [--dry-run]")
		}
	case CommandMemory:
		return validateMemoryArgs(args)
	}
	return nil
}

// validateMemoryArgs validates the /memory subcommand grammar.
func validateMemoryArgs(args []string) error {
	if len(args) == 0 {
		return nil
	}
	switch strings.ToLower(args[0]) {
	case "stats":
		if len(args) != 1 {
			return fmt.Errorf("usage: /memory stats")
		}
	case "search":
		if len(args) < 2 {
			return fmt.Errorf("usage: /memory search <query>")
		}
	case "timeline":
		if len(args) > 2 {
			return fmt.Errorf("usage: /memory timeline [n]")
		}
		if len(args) == 2 {
			if _, err := strconv.Atoi(args[1]); err != nil {
				return fmt.Errorf("usage: /memory timeline [n]")
			}
		}
	case "get":
		if len(args) != 2 {
			return fmt.Errorf("usage: /memory get <id>")
		}
		if _, err := strconv.ParseInt(args[1], 10, 64); err != nil {
			return fmt.Errorf("usage: /memory get <id>")
		}
	case "board":
		if len(args) != 1 {
			return fmt.Errorf("usage: /memory board")
		}
	default:
		return fmt.Errorf("unknown memory action %q; use stats, search, timeline, get, or board", args[0])
	}
	return nil
}

// canonicalCommandName maps a kind back onto its table key.
func canonicalCommandName(kind CommandKind) string {
	for name, spec := range commandSpecs {
		if spec.kind == kind {
			return name
		}
	}
	return string(kind)
}

// CommandNames returns the canonical command names in help order.
func CommandNames() []string {
	return []string{"help", "new", "sessions", "resume", "model", "provider", "local", "compact", "memory", "quit"}
}

// CommandSpecOf returns the help spec for a canonical command name.
func CommandSpecOf(name string) (commandSpec, bool) {
	spec, ok := commandSpecs[strings.ToLower(name)]
	return spec, ok
}

// CompleteCommand returns the slash-command completion for the current input:
// when the value starts with "/" and is a prefix of exactly one command (or a
// command plus a space), it returns the completed value. ok is false when there
// is nothing deterministic to complete.
func CompleteCommand(value string) (completed string, ok bool) {
	if !strings.HasPrefix(value, "/") || strings.ContainsAny(value, " \t\n") {
		return value, false
	}
	prefix := strings.ToLower(strings.TrimPrefix(value, "/"))
	if prefix == "" {
		return value, false
	}
	match := ""
	for name := range commandSpecs {
		if !strings.HasPrefix(name, prefix) {
			continue
		}
		if match != "" && match != name {
			return value, false
		}
		match = name
	}
	// Aliases complete to their canonical name too, but only when no canonical
	// name already matches the prefix.
	if match == "" {
		for alias, target := range commandAliases {
			if strings.HasPrefix(alias, prefix) {
				if match != "" && match != target {
					return value, false
				}
				match = target
			}
		}
	}
	if match == "" {
		return value, false
	}
	return "/" + match + " ", true
}
