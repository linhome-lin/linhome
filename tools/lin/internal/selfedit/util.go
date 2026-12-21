package selfedit

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/linhome/lin/internal/journal"
	"github.com/linhome/lin/internal/portable"
)

// GenesisHash is the prevHash/prevEntryHash of the first chain row.
const GenesisHash = "0000000000000000000000000000000000000000000000000000000000000000"

var (
	safeIDPattern    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{2,127}$`)
	anchorKeyPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
	hexSHA256Pattern = regexp.MustCompile(`^[0-9a-f]{64}$`)
	drillRefPattern  = regexp.MustCompile(`^[^\x00-\x1f\x7f]{1,256}$`)
)

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func hashString(prefix, body string) string {
	return sha256Hex([]byte(prefix + "\n" + body))
}

// canonicalJSON renders compact deterministic JSON (encoding/json sorts map
// keys and preserves struct field order).
func canonicalJSON(value any) ([]byte, error) {
	data, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	return data, nil
}

// canonicalFileBytes renders the canonical on-disk JSON form: two-space
// indented JSON plus a trailing newline.
func canonicalFileBytes(value any) ([]byte, error) {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

// readRegularFileBounded reads one regular, non-symlink file with a size cap.
func readRegularFileBounded(path, what string, max int64) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, journal.Dataf("selfedit: %s %s does not exist", what, path)
		}
		return nil, fmt.Errorf("selfedit: stat %s %s: %w", what, path, err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return nil, journal.Refusalf("selfedit: refusing %s %s: it is a symlink/reparse point", what, path)
	}
	if !info.Mode().IsRegular() {
		return nil, journal.Dataf("selfedit: %s %s is not a regular file", what, path)
	}
	if info.Size() > max {
		return nil, journal.Dataf("selfedit: %s %s is %d bytes, over the %d-byte limit", what, path, info.Size(), max)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("selfedit: read %s %s: %w", what, path, err)
	}
	return data, nil
}

// decodeStrictJSON rejects unknown fields, trailing values and non-JSON input.
func decodeStrictJSON(data []byte, dest any, what string) error {
	decoder := json.NewDecoder(strings.NewReader(string(data)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(dest); err != nil {
		return journal.Usagef("selfedit: invalid %s JSON: %v", what, err)
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		return journal.Usagef("selfedit: invalid %s JSON: unexpected trailing content", what)
	}
	return nil
}

// decodeDataJSON is decodeStrictJSON for stored artifacts (data errors, exit 3).
func decodeDataJSON(data []byte, dest any, what string) error {
	decoder := json.NewDecoder(strings.NewReader(string(data)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(dest); err != nil {
		return journal.Dataf("selfedit: invalid %s JSON: %v", what, err)
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		return journal.Dataf("selfedit: invalid %s JSON: unexpected trailing content", what)
	}
	return nil
}

// atomicWriteBytes writes data to path via a sibling temp file and rename.
// With overwrite=false an existing destination is refused before writing.
func atomicWriteBytes(path string, data []byte, overwrite bool, what string) error {
	if !overwrite {
		if _, err := os.Lstat(path); err == nil {
			return journal.Refusalf("selfedit: refusing to overwrite existing %s %s", what, path)
		} else if !os.IsNotExist(err) {
			return fmt.Errorf("selfedit: stat %s %s: %w", what, path, err)
		}
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("selfedit: create directory for %s: %w", what, err)
	}
	temp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return fmt.Errorf("selfedit: create temp for %s: %w", what, err)
	}
	tempName := temp.Name()
	cleanup := func() {
		_ = temp.Close()
		_ = os.Remove(tempName)
	}
	if _, err := temp.Write(data); err != nil {
		cleanup()
		return fmt.Errorf("selfedit: write %s: %w", what, err)
	}
	if err := temp.Chmod(0o600); err != nil {
		cleanup()
		return fmt.Errorf("selfedit: chmod %s: %w", what, err)
	}
	if err := temp.Sync(); err != nil {
		cleanup()
		return fmt.Errorf("selfedit: sync %s: %w", what, err)
	}
	if err := temp.Close(); err != nil {
		_ = os.Remove(tempName)
		return fmt.Errorf("selfedit: close %s: %w", what, err)
	}
	if err := os.Rename(tempName, path); err != nil {
		_ = os.Remove(tempName)
		return fmt.Errorf("selfedit: replace %s: %w", what, err)
	}
	return nil
}

func writeCanonicalFile(path string, value any, overwrite bool, what string) ([]byte, error) {
	data, err := canonicalFileBytes(value)
	if err != nil {
		return nil, fmt.Errorf("selfedit: encode %s: %w", what, err)
	}
	if err := atomicWriteBytes(path, data, overwrite, what); err != nil {
		return nil, err
	}
	return data, nil
}

// appendLine appends one canonical JSON line to a JSONL file (created 0600).
func appendLine(path string, value any) error {
	data, err := canonicalJSON(value)
	if err != nil {
		return fmt.Errorf("selfedit: encode append line: %w", err)
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("selfedit: create directory for append: %w", err)
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return fmt.Errorf("selfedit: open append file %s: %w", path, err)
	}
	defer file.Close()
	if _, err := file.Write(append(data, '\n')); err != nil {
		return fmt.Errorf("selfedit: append %s: %w", path, err)
	}
	if err := file.Sync(); err != nil {
		return fmt.Errorf("selfedit: sync %s: %w", path, err)
	}
	return nil
}

// nowUTC normalizes an optional clock and returns UTC time.
func nowUTC(now func() time.Time) time.Time {
	if now == nil {
		now = time.Now
	}
	return now().UTC()
}

func formatUTC(t time.Time) string { return t.UTC().Format(time.RFC3339) }

func utcStamp(t time.Time) string { return t.UTC().Format("20060102T150405Z") }

func parseRFC3339(value, what string) (time.Time, error) {
	parsed, err := time.Parse(time.RFC3339, strings.TrimSpace(value))
	if err != nil {
		return time.Time{}, journal.Usagef("selfedit: %s must be RFC3339 (got %q)", what, value)
	}
	return parsed.UTC(), nil
}

func parseStoredTime(value, what string) (time.Time, error) {
	parsed, err := time.Parse(time.RFC3339, strings.TrimSpace(value))
	if err != nil {
		return time.Time{}, journal.Dataf("selfedit: %s has an invalid RFC3339 time %q", what, value)
	}
	return parsed.UTC(), nil
}

func makeID(prefix string, at time.Time, preimage string) string {
	return prefix + "-" + utcStamp(at) + "-" + sha256Hex([]byte(preimage))[:12]
}

func validSafeID(id string) bool { return safeIDPattern.MatchString(id) }

func validSHA256(value string) bool { return hexSHA256Pattern.MatchString(value) }

// validPinHash allows a base/model pin hash that is not necessarily a 64-hex
// SHA-256 (M24 base pins may carry a 40-hex revision hash); empty is allowed
// where the field is optional.
func validPinHash(value string) bool {
	if value == "" {
		return true
	}
	if len(value) < 8 || len(value) > 128 {
		return false
	}
	for _, r := range value {
		if !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'f') || (r >= 'A' && r <= 'F')) {
			return false
		}
	}
	return true
}

// normalizeName trims a short human/tool name.
func normalizeName(value string) string { return strings.TrimSpace(value) }

// validateOperatorName validates the explicit-act operator label.
func validateOperatorName(name string) (string, error) {
	normalized := normalizeName(name)
	if normalized == "" {
		return "", journal.Refusalf("selfedit: --operator <name> is required for this mutation")
	}
	if len(normalized) > 64 || strings.ContainsAny(normalized, "\r\n\t") {
		return "", journal.Usagef("selfedit: --operator must be 1..64 printable characters")
	}
	if isLinSelfName(normalized) {
		return "", journal.Refusalf("selfedit: operator %q cannot be the line itself; an operator is Dima or an explicitly authorised process", normalized)
	}
	return normalized, nil
}

// validateObserverName validates a named outside observer; the line cannot be
// its own observer.
func validateObserverName(name string) (string, error) {
	normalized := normalizeName(name)
	if normalized == "" {
		return "", journal.Usagef("selfedit: --observer <name> is required")
	}
	if len(normalized) > 64 || strings.ContainsAny(normalized, "\r\n\t") {
		return "", journal.Usagef("selfedit: observer name must be 1..64 printable characters")
	}
	if isLinSelfName(normalized) {
		return "", journal.Refusalf("selfedit: refusing observer %q: the line cannot be its own outside observer", normalized)
	}
	return normalized, nil
}

func isLinSelfName(name string) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	switch lower {
	case "lin", "лин", "self", "me", "assistant", "model", "linhome":
		return true
	}
	return strings.HasPrefix(lower, "lin ") || strings.HasPrefix(lower, "лин ")
}

func sameName(left, right string) bool {
	return strings.EqualFold(strings.TrimSpace(left), strings.TrimSpace(right))
}

// operatorConfirm validates the explicit-act pair. If operator is empty and
// confirm is true, that is a refusal: a confirmation without an actor is not
// an explicit act.
func operatorConfirm(operator string, confirm bool, required bool) (string, error) {
	if strings.TrimSpace(operator) == "" {
		if required {
			return "", journal.Refusalf("selfedit: this mutation requires --operator <name> and --confirm")
		}
		if confirm {
			return "", journal.Refusalf("selfedit: --confirm requires --operator <name>")
		}
		return "", nil
	}
	name, err := validateOperatorName(operator)
	if err != nil {
		return "", err
	}
	if !confirm {
		return "", journal.Refusalf("selfedit: --operator %s requires --confirm (explicit act)", name)
	}
	return name, nil
}

// statePaths holds the fixed <home>/state/ layout.
type statePaths struct {
	home        string
	state       string
	notes       string
	observers   string
	plans       string
	checkpoints string
	noteIndex   string
	log         string
	lock        string
}

func newStatePaths(home string) statePaths {
	state := filepath.Join(home, StateDirName)
	return statePaths{
		home:        home,
		state:       state,
		notes:       filepath.Join(state, NotesDirName),
		observers:   filepath.Join(state, ObserversDirName),
		plans:       filepath.Join(state, PlansDirName),
		checkpoints: filepath.Join(state, CheckpointsDirName),
		noteIndex:   filepath.Join(state, NotesDirName, NoteIndexFileName),
		log:         filepath.Join(state, SelfEditLogName),
		lock:        filepath.Join(state, StateLockName),
	}
}

func (paths statePaths) noteFile(noteID string) string {
	return filepath.Join(paths.notes, noteID+".json")
}

func (paths statePaths) observerFile(observerID string) string {
	return filepath.Join(paths.observers, observerID+".json")
}

func (paths statePaths) planFile(planID string) string {
	return filepath.Join(paths.plans, planID+".json")
}

func (paths statePaths) checkpointFile(checkpointID string) string {
	return filepath.Join(paths.checkpoints, checkpointID+".json")
}

// resolveHome resolves --home (or $LIN_HOME) read-only, allowing a live-fenced
// home: state notes may be written while the line is live, and plan/checkpoint
// mutations are gated by the cold-home check instead. The protected never-fence
// is always refused.
func resolveHome(raw string) (string, string, error) {
	if strings.TrimSpace(raw) == "" {
		return "", "", journal.Usagef("selfedit: --home <dir> is required (or set LIN_HOME)")
	}
	resolved, liveFence, err := portable.ResolvePath(raw, "home", true)
	if err != nil {
		return "", "", err
	}
	info, err := os.Lstat(resolved)
	if err != nil {
		if os.IsNotExist(err) {
			return "", "", journal.Dataf("selfedit: home %s does not exist", resolved)
		}
		return "", "", fmt.Errorf("selfedit: stat home %s: %w", resolved, err)
	}
	if !info.IsDir() {
		return "", "", journal.Dataf("selfedit: home %s is not a directory", resolved)
	}
	return resolved, liveFence, nil
}

// resolveInput resolves a read-only input path outside live homes and the
// protected never-fence.
func resolveInput(raw, what string) (string, error) {
	resolved, _, err := portable.ResolvePath(raw, what, false)
	return resolved, err
}

// resolveOutputNew resolves a new write path outside live homes and the
// protected never-fence.
func resolveOutputNew(raw, what string) (string, error) {
	resolved, _, err := portable.ResolvePath(raw, what, false)
	return resolved, err
}

func pathOverlaps(left, right string) bool {
	if strings.TrimSpace(left) == "" || strings.TrimSpace(right) == "" {
		return false
	}
	return journal.IsPathWithin(left, right) || journal.IsPathWithin(right, left)
}

func isVolumeRoot(path string) bool {
	cleaned := filepath.Clean(path)
	parent := filepath.Dir(cleaned)
	if parent == cleaned {
		return true
	}
	return len(cleaned) == 3 && cleaned[1] == ':' && (cleaned[2] == '\\' || cleaned[2] == '/')
}

// dirIsEmpty reports whether dir has no entries (an absent dir is empty for
// output-path planning; callers distinguish existence separately).
func dirIsEmpty(dir string) (bool, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false, err
	}
	return len(entries) == 0, nil
}

// walkRegularFiles lists regular files under root (relative slash paths, sorted)
// and refuses symlinks/reparse points. It is used for weight hashing, state
// copying and eval-directory scans.
func walkRegularFiles(root string, maxFiles int) ([]string, error) {
	info, err := os.Lstat(root)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, journal.Dataf("selfedit: %s does not exist", root)
		}
		return nil, err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return nil, journal.Refusalf("selfedit: refusing symlink/reparse point %s", root)
	}
	if !info.IsDir() {
		return nil, journal.Dataf("selfedit: %s is not a directory", root)
	}
	relative := make([]string, 0)
	err = filepath.WalkDir(root, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if path == root {
			return nil
		}
		if entry.Type()&os.ModeSymlink != 0 {
			return journal.Refusalf("selfedit: refusing symlink/reparse point %s", path)
		}
		if entry.IsDir() {
			return nil
		}
		if !entry.Type().IsRegular() {
			return journal.Dataf("selfedit: %s is not a regular file", path)
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		relative = append(relative, filepath.ToSlash(rel))
		if maxFiles > 0 && len(relative) > maxFiles {
			return journal.Dataf("selfedit: %s has more than %d files", root, maxFiles)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Strings(relative)
	return relative, nil
}

// hashFileStreaming hashes one regular non-symlink file without loading it.
func hashFileStreaming(path string) (int64, string, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return 0, "", err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return 0, "", journal.Refusalf("selfedit: refusing symlink/reparse point %s", path)
	}
	if !info.Mode().IsRegular() {
		return 0, "", journal.Dataf("selfedit: %s is not a regular file", path)
	}
	file, err := os.Open(path)
	if err != nil {
		return 0, "", err
	}
	defer file.Close()
	hasher := sha256.New()
	written, err := io.Copy(hasher, file)
	if err != nil {
		return 0, "", err
	}
	return written, hex.EncodeToString(hasher.Sum(nil)), nil
}

// stateDirSize sums regular file sizes under the state dir (bounded walk).
func stateDirSize(stateDir string) (int64, error) {
	var total int64
	err := filepath.WalkDir(stateDir, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			if os.IsNotExist(walkErr) {
				return nil
			}
			return walkErr
		}
		if entry.IsDir() {
			return nil
		}
		if entry.Type()&os.ModeSymlink != 0 {
			return journal.Dataf("selfedit: state contains a symlink/reparse point: %s", path)
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		total += info.Size()
		return nil
	})
	if err != nil {
		if os.IsNotExist(err) {
			return 0, nil
		}
		return 0, err
	}
	return total, nil
}

// ensureStateBudget refuses a write that would push state/ over its cap.
func ensureStateBudget(home string, extra int64) error {
	total, err := stateDirSize(filepath.Join(home, StateDirName))
	if err != nil {
		return err
	}
	if total+extra > MaxStateDirBytes {
		return journal.Dataf("selfedit: state/ would be %d bytes, over the %d-byte cap; archive/prune old state first", total+extra, MaxStateDirBytes)
	}
	return nil
}

// fileBytes returns the bytes of a regular non-symlink file, if it exists.
func fileBytes(path string) ([]byte, bool, error) {
	info, err := os.Lstat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, false, nil
		}
		return nil, false, err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return nil, false, journal.Refusalf("selfedit: refusing symlink/reparse point %s", path)
	}
	if !info.Mode().IsRegular() {
		return nil, false, journal.Dataf("selfedit: %s is not a regular file", path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, false, err
	}
	return data, true, nil
}

// linesOf splits JSONL bytes into non-empty lines.
func linesOf(data []byte) []string {
	text := strings.ReplaceAll(string(data), "\r\n", "\n")
	raw := strings.Split(text, "\n")
	lines := make([]string, 0, len(raw))
	for _, line := range raw {
		line = strings.TrimSpace(line)
		if line != "" {
			lines = append(lines, line)
		}
	}
	return lines
}

func sortedUnique(values []string) []string {
	seen := make(map[string]bool, len(values))
	out := make([]string, 0, len(values))
	for _, value := range values {
		if value == "" || seen[value] {
			continue
		}
		seen[value] = true
		out = append(out, value)
	}
	sort.Strings(out)
	return out
}

func fileSHA256(path string) (string, error) {
	_, sum, err := hashFileStreaming(path)
	return sum, err
}

func formatEvidenceList(values []string) []string {
	if values == nil {
		return []string{}
	}
	return values
}

// unusedGuard keeps errors imported for platform-specific helpers.
var _ = errors.Is
