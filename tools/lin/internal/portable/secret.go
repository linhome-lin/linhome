package portable

import (
	"bytes"
	"regexp"
	"strings"

	"github.com/linhome/lin/internal/journal"
)

// secretNameRule is one filename/path rule for secret-like, DPAPI-like or
// medical files that must never be exported or present in a verified bundle.
type secretNameRule struct {
	name string
	// matches reports whether the rule applies to one path segment (or, for
	// sessions paths, to the basename).
	matches func(segment string) bool
}

func containsAny(value string, needles ...string) bool {
	for _, needle := range needles {
		if strings.Contains(value, needle) {
			return true
		}
	}
	return false
}

// secretNameRules are evaluated on lower-cased path segments. They are
// deliberately conservative around innocent names: "tokenizer.json" is not a
// token store, while "token", "tokens.json", "access-token.txt", ".env" and key
// containers are.
var secretNameRules = []secretNameRule{
	{
		name: "credentials-file",
		matches: func(segment string) bool {
			return containsAny(segment, "credential") || segment == ".env" || strings.HasPrefix(segment, ".env.")
		},
	},
	{
		name: "secret-file",
		matches: func(segment string) bool {
			trimmed := strings.TrimPrefix(segment, ".")
			if trimmed == "secret" || trimmed == "secrets" {
				return true
			}
			for _, suffix := range []string{".secret", ".secrets"} {
				if strings.HasSuffix(trimmed, suffix) || strings.Contains(trimmed, suffix+".") {
					return true
				}
			}
			return strings.HasPrefix(trimmed, "secret.") || strings.HasPrefix(trimmed, "secrets.")
		},
	},
	{
		name: "token-file",
		matches: func(segment string) bool {
			trimmed := strings.TrimPrefix(segment, ".")
			if trimmed == "token" || trimmed == "tokens" {
				return true
			}
			if strings.HasPrefix(trimmed, "token.") || strings.HasPrefix(trimmed, "tokens.") {
				return true
			}
			if strings.HasSuffix(trimmed, ".token") || strings.HasSuffix(trimmed, ".tokens") {
				return true
			}
			return containsAny(trimmed, "access-token", "api-token", "auth-token", "bearer-token")
		},
	},
	{
		name: "private-key-file",
		matches: func(segment string) bool {
			for _, suffix := range []string{".pem", ".key", ".pfx", ".p12", ".jks", ".keystore", ".kdbx", ".gpg", ".asc"} {
				if strings.HasSuffix(segment, suffix) {
					return true
				}
			}
			if strings.HasPrefix(segment, "id_rsa") || strings.HasPrefix(segment, "id_ed25519") || strings.HasPrefix(segment, "id_ecdsa") || strings.HasPrefix(segment, "id_dsa") {
				return true
			}
			return false
		},
	},
	{
		name: "dpapi-file",
		matches: func(segment string) bool {
			return strings.Contains(segment, "dpapi")
		},
	},
	{
		name: "password-file",
		matches: func(segment string) bool {
			return strings.Contains(segment, "password") || strings.Contains(segment, "passwd")
		},
	},
	{
		name: "medical-file",
		matches: func(segment string) bool {
			return strings.Contains(segment, "medical")
		},
	},
}

// nameFindings scans one bundle/home-relative path. sessions/<project>/<session>/
// directory segments are encoded project/session names and are not treated as
// medical or secret file names; adapters/<store>/ entry directory segments are
// adapter ids (a "medical" adapter domain is legitimate) and are likewise
// skipped for the medical rule. Basenames are always checked, and all segments
// are checked for credential/secret/token/DPAPI names.
func nameFindings(relative string) []SecretFinding {
	segments := strings.Split(relative, "/")
	underSessions := len(segments) > 0 && segments[0] == "sessions"
	underAdapters := len(segments) > 0 && segments[0] == AdapterStoreDirName
	findings := make([]SecretFinding, 0)
	seen := map[string]bool{}
	add := func(rule string) {
		key := rule + "\x00" + relative
		if seen[key] {
			return
		}
		seen[key] = true
		findings = append(findings, SecretFinding{Path: relative, Rule: rule})
	}
	for index, segment := range segments {
		lower := strings.ToLower(segment)
		last := index == len(segments)-1
		for _, rule := range secretNameRules {
			if rule.name == "medical-file" {
				if underSessions && !last {
					continue
				}
				if underAdapters && !last {
					continue
				}
			}
			if rule.matches(lower) {
				add(rule.name)
			}
		}
	}
	return findings
}

// secretContentRule is one high-confidence secret pattern. Patterns are
// deliberately narrow (long random-looking payloads, private-key headers,
// bearer headers, named key assignments) so ordinary prose about secrets does
// not trip the scan.
type secretContentRule struct {
	name    string
	pattern *regexp.Regexp
}

var secretContentRules = []secretContentRule{
	{name: "private-key-block", pattern: regexp.MustCompile(`-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----`)},
	{name: "sk-api-key", pattern: regexp.MustCompile(`\bsk-(?:ant-|proj-)?[A-Za-z0-9_-]{20,}\b`)},
	{name: "github-token", pattern: regexp.MustCompile(`\b(?:ghp|gho|ghu|ghs|ghr)_[A-Za-z0-9]{20,}\b|\bgithub_pat_[A-Za-z0-9_]{20,}\b`)},
	{name: "aws-access-key", pattern: regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`)},
	{name: "google-api-key", pattern: regexp.MustCompile(`\bAIza[0-9A-Za-z_-]{30,}\b`)},
	{name: "slack-token", pattern: regexp.MustCompile(`\bxox[baprs]-[A-Za-z0-9-]{10,}\b`)},
	{name: "bearer-token", pattern: regexp.MustCompile(`(?i)authorization\s*:\s*bearer\s+[A-Za-z0-9._~+/=-]{20,}`)},
	{name: "secret-env-assignment", pattern: regexp.MustCompile(`(?i)\b(?:DEEPSEEK_API_KEY|OPENAI_API_KEY|ANTHROPIC_API_KEY|API_KEY|ACCESS_TOKEN|SECRET_KEY|AUTH_TOKEN)\s*[=:]\s*["']?[A-Za-z0-9_\-]{20,}`)},
	{name: "jwt-token", pattern: regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}\b`)},
}

// SecretRuleNames returns the documented rule names (stable order) for
// manifests and tests.
func SecretRuleNames() []string {
	names := make([]string, 0, len(secretContentRules)+len(secretNameRules))
	for _, rule := range secretNameRules {
		names = append(names, "name:"+rule.name)
	}
	for _, rule := range secretContentRules {
		names = append(names, "content:"+rule.name)
	}
	return names
}

// ScanSecretText scans one decoded text blob with the M25 high-confidence
// secret content rules and returns findings by relative path and rule name;
// matched values are never returned. It is additive for M26.0 note/observer
// secret scanning and changes no M25 behavior.
func ScanSecretText(relative string, text []byte) []SecretFinding {
	findings := make([]SecretFinding, 0)
	seen := map[string]bool{}
	scanTextFindings(relative, text, &findings, seen)
	return findings
}

// scanTextFindings scans one decoded text chunk (line by line) and appends the
// first finding per rule. The matched text is never returned.
func scanTextFindings(relative string, text []byte, findings *[]SecretFinding, seen map[string]bool) {
	for _, rule := range secretContentRules {
		key := rule.name + "\x00" + relative
		if seen[key] {
			continue
		}
		if rule.pattern.Match(text) {
			seen[key] = true
			*findings = append(*findings, SecretFinding{Path: relative, Rule: rule.name})
		}
	}
}

// scanContentFindings scans one collected file. Journals are decoded frame by
// frame (each Zstandard frame is independent) and scanned as text so a secret
// inside compressed history is found; other files are scanned as raw bytes and,
// when they look like zstd, also frame-decoded.
func scanContentFindings(relative, kind string, data []byte) ([]SecretFinding, error) {
	findings := make([]SecretFinding, 0)
	seen := map[string]bool{}
	if hasZstdMagic(data) {
		frames, tornStart, err := journal.ScanZstdFrames(data)
		if err != nil {
			return nil, err
		}
		if tornStart >= 0 {
			// A torn journal is refused elsewhere; scan the complete prefix only.
			_ = tornStart
		}
		for _, frame := range frames {
			plain, decodeErr := journal.DecodeFrame(data, frame)
			if decodeErr != nil {
				return nil, decodeErr
			}
			scanTextFindings(relative, plain, &findings, seen)
			if len(findings) == len(secretContentRules) {
				break
			}
		}
		return findings, nil
	}
	_ = kind
	scanTextFindings(relative, data, &findings, seen)
	return findings, nil
}

func hasZstdMagic(data []byte) bool {
	return len(data) >= 4 && data[0] == 0x28 && data[1] == 0xB5 && data[2] == 0x2F && data[3] == 0xFD
}

// scanCollectedSecrets runs name and content rules over every collected file
// and returns unique findings plus the number of files scanned. Duplicate
// findings (same path and rule) are collapsed; findings are deterministic
// (path order, then rule order).
func scanCollectedSecrets(files []ScannedFile) ([]SecretFinding, int, error) {
	findings := make([]SecretFinding, 0)
	seen := map[string]bool{}
	add := func(finding SecretFinding) {
		key := finding.Path + "\x00" + finding.Rule
		if seen[key] {
			return
		}
		seen[key] = true
		findings = append(findings, finding)
	}
	scanned := 0
	for _, file := range files {
		scanned++
		for _, finding := range nameFindings(file.Path) {
			add(finding)
		}
		contentFindings, err := scanContentFindings(file.Path, file.Kind, file.Data)
		if err != nil {
			return nil, scanned, journal.Dataf("portable: secret scan of %s failed: %v", file.Path, err)
		}
		for _, finding := range contentFindings {
			add(finding)
		}
	}
	return findings, scanned, nil
}

// formatFindings renders findings as "path (rule)" without any matched value.
func formatFindings(findings []SecretFinding) string {
	parts := make([]string, 0, len(findings))
	for _, finding := range findings {
		parts = append(parts, finding.Path+" ("+finding.Rule+")")
	}
	return strings.Join(parts, ", ")
}

// containsSecretPattern reports whether text carries a secret-like pattern
// (used by tests to assert that exported files never contain a planted value).
func containsSecretPattern(text string) bool {
	for _, rule := range secretContentRules {
		if rule.pattern.MatchString(text) {
			return true
		}
	}
	return false
}

// bytesContains reports whether any of the needles appears in data.
func bytesContains(data []byte, needles ...string) bool {
	for _, needle := range needles {
		if bytes.Contains(data, []byte(needle)) {
			return true
		}
	}
	return false
}
