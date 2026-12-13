package tools

import (
	"fmt"
	"strings"
)

// Policy is the non-interactive approval policy of an isolated workshop: no
// human is present to approve a call, so the allowlist decides. Anything not
// proven read-oriented is denied and returned to the model as an
// APPROVAL_DENIED tool error.
type Policy struct {
	// ShellAllowlist is the set of permitted first executable tokens. Case
	// insensitive; a token with a path separator is never allowed.
	ShellAllowlist []string
	allowlist      map[string]struct{}
	compiled       bool
}

// DefaultPolicy returns the M1 read-oriented shell allowlist. It is
// deliberately narrow: adding a command is a deliberate policy change.
func DefaultPolicy() Policy {
	return Policy{ShellAllowlist: []string{
		"echo", "write-output", "write-host",
		"get-content", "get-childitem", "get-item", "get-location", "get-date",
		"get-command", "get-filehash", "get-process", "test-path",
		"select-string", "select-object", "where-object", "sort-object",
		"measure-object", "format-table", "format-list", "out-string",
		"cat", "type", "dir", "ls", "pwd", "head", "tail", "wc", "grep",
		"findstr", "where", "which", "whoami", "hostname",
		"sha256sum", "printf", "print",
	}}
}

// denyTokens are substrings that would let an allowed command mutate files, run
// a nested process, or reach the network. They are refused even when the first
// token is allowlisted.
var denyTokens = []string{
	">", "out-file", "set-content", "add-content", "clear-content",
	"new-item", "remove-item", "move-item", "copy-item", "rename-item",
	"set-item", "start-process", "invoke-expression", "iex",
	"invoke-webrequest", "invoke-restmethod", "curl", "wget",
	"downloadstring", "start-job", "&{", "& {", "cmd /c", "cmd.exe",
	"bash -c", "sh -c", "sudo", "chmod", "chown", "rm ", "del ", "rd ",
	"reg add", "schtasks", "netsh", "wmic", "mshta", "rundll32",
	"python -c", "python3 -c", "node -e",
}

func (policy *Policy) compile() error {
	if policy.compiled {
		return nil
	}
	policy.allowlist = make(map[string]struct{}, len(policy.ShellAllowlist))
	for _, command := range policy.ShellAllowlist {
		normalized := strings.ToLower(strings.TrimSpace(command))
		if normalized == "" {
			continue
		}
		policy.allowlist[normalized] = struct{}{}
	}
	if len(policy.allowlist) == 0 {
		return fmt.Errorf("tools: shell allowlist is empty")
	}
	policy.compiled = true
	return nil
}

// checkShellCommand validates one command string against the allowlist. It
// splits the command into statement/pipeline segments outside quotes and
// requires every segment's first token to be allowlisted.
func (policy *Policy) checkShellCommand(command string) error {
	if err := policy.compile(); err != nil {
		return err
	}
	trimmed := strings.TrimSpace(command)
	if trimmed == "" {
		return fmt.Errorf("approval denied: empty command")
	}
	lowered := strings.ToLower(trimmed)
	for _, token := range denyTokens {
		if strings.Contains(lowered, token) {
			return fmt.Errorf("approval denied: the workshop shell allowlist refuses %q (file mutation, nested execution, or network access)", token)
		}
	}
	segments := splitShellSegments(trimmed)
	if len(segments) == 0 {
		return fmt.Errorf("approval denied: empty command")
	}
	for _, segment := range segments {
		fields := strings.Fields(segment)
		if len(fields) == 0 {
			continue
		}
		first := strings.ToLower(fields[0])
		if first == "(" || strings.HasPrefix(first, "(") || strings.HasPrefix(first, "{") || strings.HasPrefix(first, "$") {
			return fmt.Errorf("approval denied: expression or variable execution is outside the workshop shell allowlist")
		}
		if strings.ContainsAny(first, `/\`) {
			return fmt.Errorf("approval denied: invoking a command by path is outside the workshop shell allowlist")
		}
		if _, allowed := policy.allowlist[first]; !allowed {
			return fmt.Errorf("approval denied: %q is not in the workshop shell allowlist; only read-oriented commands are permitted non-interactively", first)
		}
	}
	return nil
}

// splitShellSegments splits a command on statement and pipeline separators that
// appear outside single and double quotes.
func splitShellSegments(command string) []string {
	var (
		segments []string
		current  strings.Builder
		quote    rune
	)
	flush := func() {
		segment := strings.TrimSpace(current.String())
		if segment != "" {
			segments = append(segments, segment)
		}
		current.Reset()
	}
	runes := []rune(command)
	for index := 0; index < len(runes); index++ {
		character := runes[index]
		if quote != 0 {
			current.WriteRune(character)
			if character == quote {
				quote = 0
			}
			continue
		}
		switch character {
		case '\'', '"':
			quote = character
			current.WriteRune(character)
		case '|', ';', '\n':
			flush()
		case '&':
			if index+1 < len(runes) && runes[index+1] == '&' {
				flush()
				index++
				continue
			}
			current.WriteRune(character)
		default:
			current.WriteRune(character)
		}
	}
	flush()
	return segments
}
