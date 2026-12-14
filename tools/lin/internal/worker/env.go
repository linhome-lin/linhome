package worker

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/linhome/lin/internal/journal"
	"github.com/linhome/lin/internal/local"
)

// Environment variable names the home sets for a worker and the worker passes
// (minus its own bearer token) to an allowlisted harness.
const (
	EnvToken     = "LIN_WORKER_TOKEN"
	EnvTaskID    = "LIN_WORKER_TASK_ID"
	EnvWorkDir   = "LIN_WORKER_WORKDIR"
	EnvTaskFile  = "LIN_WORKER_TASK_FILE"
	EnvOutbox    = "LIN_WORKER_OUTBOX"
	EnvArtifacts = "LIN_WORKER_ARTIFACTS"
	EnvInputDir  = "LIN_WORKER_INPUT_DIR"
)

// systemEnvAllowlist is the only host environment a worker inherits: the bare
// minimum the platform runtime and the harness may need. Everything else
// (credentials, profiles, tool installs, user paths) is dropped.
var systemEnvAllowlist = []string{
	"SystemRoot", "SystemDrive", "windir", "ComSpec", "PATHEXT", "OS",
	"NUMBER_OF_PROCESSORS", "PROCESSOR_ARCHITECTURE", "PROCESSOR_IDENTIFIER",
	"LANG", "LC_ALL", "LC_CTYPE", "TZ",
}

// homeEnvKeys are redirected to a disposable fake home inside the work
// directory. The worker refuses a HOME/USERPROFILE outside its work directory.
var homeEnvKeys = []string{"HOME", "USERPROFILE", "APPDATA", "LOCALAPPDATA"}

// tempEnvKeys are redirected to a disposable temp directory inside the work
// directory.
var tempEnvKeys = []string{"TEMP", "TMP", "TMPDIR"}

// workerEnvKeys are the per-task variables the home sets for the worker.
var workerEnvKeys = []string{
	EnvToken, EnvTaskID, EnvWorkDir, EnvTaskFile, EnvOutbox, EnvArtifacts, EnvInputDir,
}

// liveFences returns the paths a worker path must never overlap: the DSH home,
// the user's ~/.dsh and this line's documented live home. It mirrors
// internal/local.LiveHomes and is the same fence used by lin local and node.
func liveFences() []string {
	return local.LiveHomes()
}

// fenceOverlap reports which live fence path overlaps, if any.
func fenceOverlap(path string, fences []string) string {
	for _, fence := range fences {
		if strings.TrimSpace(fence) == "" {
			continue
		}
		if journal.IsPathWithin(path, fence) || journal.IsPathWithin(fence, path) {
			return fence
		}
	}
	return ""
}

// resolveWorkPath resolves raw to an absolute, symlink-resolved path and
// refuses any path overlapping a live home fence. Symlinks are followed before
// the fence check so a link into the home cannot bypass it.
func resolveWorkPath(raw, what string) (string, error) {
	return resolveWorkPathWithFences(raw, what, liveFences())
}

// resolveWorkPathWithFences is resolveWorkPath with an explicit fence list.
func resolveWorkPathWithFences(raw, what string, fences []string) (string, error) {
	if strings.TrimSpace(raw) == "" {
		return "", journal.Usagef("worker: %s path must not be blank", what)
	}
	absolute, err := filepath.Abs(raw)
	if err != nil {
		return "", journal.Usagef("worker: resolve %s %q: %v", what, raw, err)
	}
	absolute = filepath.Clean(absolute)
	resolved, err := resolveRealPath(absolute)
	if err != nil {
		return "", journal.Usagef("worker: resolve %s %q: %v", what, raw, err)
	}
	for _, candidate := range []string{absolute, resolved} {
		if fence := fenceOverlap(candidate, fences); fence != "" {
			return "", journal.Refusalf("worker: refusing %s %s: it overlaps the live home %s; the worker must stay outside home paths", what, candidate, fence)
		}
	}
	return resolved, nil
}

// liveFencesForWorker returns the live fences that apply to a worker process.
// In a properly scrubbed worker, HOME/USERPROFILE point at the disposable fake
// home inside the work directory; the `~/.dsh` entry derived from that fake
// home is not a real live home and must not make the work directory overlap
// itself. All other fences (the documented live tree, DSH_HOME if somehow set,
// and a real user's ~/.dsh when the worker was started manually) stay active.
func liveFencesForWorker(workDir string) []string {
	fences := liveFences()
	candidates := []string{filepath.Clean(workDir)}
	if absolute, err := filepath.Abs(workDir); err == nil {
		candidates = append(candidates, filepath.Clean(absolute))
		if resolved, err := resolveRealPath(absolute); err == nil {
			candidates = append(candidates, resolved)
		}
	}
	filtered := make([]string, 0, len(fences))
	for _, fence := range fences {
		if fence == "" {
			continue
		}
		workerOwned := false
		for _, work := range candidates {
			if pathWithinDir(fence, work) {
				// A fence inside the disposable work directory is the fake
				// home tree created for this worker, not a live home. (A real
				// live home can never be inside a work directory: dispatch
				// refuses that, and the worker env audit would refuse DSH_HOME.)
				workerOwned = true
				break
			}
		}
		if workerOwned {
			continue
		}
		filtered = append(filtered, fence)
	}
	return filtered
}

// resolveRealPath follows symlinks on the deepest existing ancestor of path and
// rejoins the non-existing remainder, so a symlinked parent into the home is
// seen before the directory is created.
func resolveRealPath(path string) (string, error) {
	existing := path
	var remainder []string
	for {
		if _, err := os.Lstat(existing); err == nil {
			break
		} else if !os.IsNotExist(err) {
			return "", err
		}
		parent := filepath.Dir(existing)
		if parent == existing {
			break
		}
		remainder = append([]string{filepath.Base(existing)}, remainder...)
		existing = parent
	}
	resolved, err := filepath.EvalSymlinks(existing)
	if err != nil {
		return "", err
	}
	parts := append([]string{resolved}, remainder...)
	return filepath.Clean(filepath.Join(parts...)), nil
}

// normalizeForFence renders a path-ish string for substring fence matching:
// separators unified, trailing separators dropped, lower-cased on Windows.
func normalizeForFence(text string) string {
	text = strings.ReplaceAll(text, "\\", "/")
	text = strings.TrimRight(text, "/")
	if runtime.GOOS == "windows" {
		text = strings.ToLower(text)
	}
	return text
}

// fenceNeedles returns the normalized strings that must not appear in a task
// field or environment value.
func fenceNeedles(fences []string) []string {
	needles := make([]string, 0, len(fences)+2)
	seen := make(map[string]struct{}, len(fences))
	add := func(value string) {
		normalized := normalizeForFence(value)
		if len(normalized) < 4 {
			return
		}
		if _, duplicate := seen[normalized]; duplicate {
			return
		}
		seen[normalized] = struct{}{}
		needles = append(needles, normalized)
	}
	for _, fence := range fences {
		add(fence)
	}
	// An environment may carry forward-slash spellings; the DSH home fence is
	// already covered by liveFences, but the documented live tree should match
	// regardless of slash direction.
	add(`C:\Linhome\home`)
	add(`C:\Linhome`)
	return needles
}

// containsHomePath reports the first live-home fence mentioned in text, if any.
// It is used to refuse tasks and environment values that name home paths.
func containsHomePath(text string, fences []string) string {
	normalized := normalizeForFence(text)
	if normalized == "" {
		return ""
	}
	for _, needle := range fenceNeedles(fences) {
		if strings.Contains(normalized, needle) {
			return needle
		}
	}
	return ""
}

// checkTaskPaths refuses a task whose strings name a live home path. The task
// prompt is checked too: the worker must never be told to reach into the home.
func checkTaskPaths(task *Task, fences []string) error {
	if fence := containsHomePath(task.Prompt, fences); fence != "" {
		return journal.Refusalf("worker: refusing task: the prompt names a live home path (%s); dispatch the content as an input instead", fence)
	}
	for index, arg := range task.Args {
		if fence := containsHomePath(arg, fences); fence != "" {
			return journal.Refusalf("worker: refusing task: argument %d names a live home path (%s)", index+1, fence)
		}
	}
	if fence := containsHomePath(task.Program, fences); fence != "" {
		return journal.Refusalf("worker: refusing task: the program name names a live home path (%s)", fence)
	}
	if fence := containsHomePath(task.Profile, fences); fence != "" {
		return journal.Refusalf("worker: refusing task: the profile name names a live home path (%s)", fence)
	}
	for _, input := range task.Inputs {
		if fence := containsHomePath(input.Name, fences); fence != "" {
			return journal.Refusalf("worker: refusing task: input %q names a live home path (%s)", input.Name, fence)
		}
	}
	return nil
}

// parseEnv turns an environment slice into a map. Later entries win, as in a
// normal process environment. Keys are matched case-insensitively for auditing.
func parseEnv(env []string) map[string]string {
	parsed := make(map[string]string, len(env))
	for _, entry := range env {
		equals := strings.IndexByte(entry, '=')
		if equals <= 0 {
			continue
		}
		parsed[strings.ToUpper(entry[:equals])] = entry[equals+1:]
	}
	return parsed
}

func envValue(parsed map[string]string, key string) (string, bool) {
	value, ok := parsed[strings.ToUpper(key)]
	return value, ok
}

// envIsAllowed reports whether key is one of the clean shapes: an allowlisted
// system variable, a redirected home/temp variable, PATH, or a LIN_WORKER_*
// variable the home sets for the task.
func envIsAllowed(key string) bool {
	upper := strings.ToUpper(key)
	if upper == "PATH" {
		return true
	}
	for _, name := range systemEnvAllowlist {
		if strings.ToUpper(name) == upper {
			return true
		}
	}
	for _, name := range homeEnvKeys {
		if strings.ToUpper(name) == upper {
			return true
		}
	}
	for _, name := range tempEnvKeys {
		if strings.ToUpper(name) == upper {
			return true
		}
	}
	for _, name := range workerEnvKeys {
		if strings.ToUpper(name) == upper {
			return true
		}
	}
	return false
}

// workerEnvAudit is the worker's own startup check. It refuses to run when the
// environment is not the clean shape the home builds: unknown variables (which
// is how DSH_HOME, provider keys and home tooling would leak in), values that
// mention a live home path, home/temp directories outside the work directory,
// or a missing per-task token.
func workerEnvAudit(env []string, workDir string) error {
	parsed := parseEnv(env)
	fences := liveFencesForWorker(workDir)
	// Values must not mention any live home path.
	for key, value := range parsed {
		if value == "" {
			continue
		}
		if fence := containsHomePath(value, fences); fence != "" {
			return journal.Refusalf("worker: refusing to run: environment variable %s names a live home path (%s); launch the worker through lin dispatch", key, fence)
		}
	}
	// Only allowlisted variables may be present. This is deliberately strict:
	// there is no blocklist to maintain for secrets, and a home shell cannot
	// accidentally hand the worker its DSH_HOME, key or tool environment.
	for _, entry := range env {
		equals := strings.IndexByte(entry, '=')
		if equals <= 0 {
			continue
		}
		key := entry[:equals]
		if !envIsAllowed(key) {
			return journal.Refusalf("worker: refusing to run: environment variable %s is not permitted in a worker; launch the worker through lin dispatch with a clean environment", key)
		}
	}
	if token, _ := envValue(parsed, EnvToken); strings.TrimSpace(token) == "" {
		return journal.Refusalf("worker: refusing to run: %s is missing; the worker only runs as a child of lin dispatch with a per-task token", EnvToken)
	}
	// HOME-ish variables must be redirected inside the work directory.
	for _, key := range homeEnvKeys {
		value, present := envValue(parsed, key)
		if !present {
			continue
		}
		if strings.TrimSpace(value) == "" {
			return journal.Refusalf("worker: refusing to run: %s is empty; it must point inside the work directory", key)
		}
		if !pathWithinDir(value, workDir) {
			return journal.Refusalf("worker: refusing to run: %s=%s is outside the work directory %s; the worker must not run with a home directory", key, value, workDir)
		}
	}
	if _, hasHome := envValue(parsed, "HOME"); !hasHome {
		if _, hasProfile := envValue(parsed, "USERPROFILE"); !hasProfile {
			return journal.Refusalf("worker: refusing to run: neither HOME nor USERPROFILE is set; the worker requires a fake home inside the work directory")
		}
	}
	// TEMP-ish variables must be redirected inside the work directory too.
	tempInside := false
	for _, key := range tempEnvKeys {
		value, present := envValue(parsed, key)
		if !present {
			continue
		}
		if strings.TrimSpace(value) == "" {
			return journal.Refusalf("worker: refusing to run: %s is empty; it must point inside the work directory", key)
		}
		if !pathWithinDir(value, workDir) {
			return journal.Refusalf("worker: refusing to run: %s=%s is outside the work directory %s; the worker must not use the host temp directory", key, value, workDir)
		}
		tempInside = true
	}
	if !tempInside {
		return journal.Refusalf("worker: refusing to run: no TEMP, TMP or TMPDIR is set inside the work directory")
	}
	if drive, present := envValue(parsed, "HOMEDRIVE"); present && strings.TrimSpace(drive) != "" {
		return journal.Refusalf("worker: refusing to run: HOMEDRIVE is not permitted; point HOME/USERPROFILE inside the work directory instead")
	}
	if path, present := envValue(parsed, "HOMEPATH"); present && strings.TrimSpace(path) != "" {
		return journal.Refusalf("worker: refusing to run: HOMEPATH is not permitted; point HOME/USERPROFILE inside the work directory instead")
	}
	return nil
}

// pathWithinDir reports whether value is a clean absolute path inside dir.
func pathWithinDir(value, dir string) bool {
	if !filepath.IsAbs(value) {
		return false
	}
	return journal.IsPathWithin(filepath.Clean(value), filepath.Clean(dir))
}

// fakeDirs returns the disposable home and temp directories inside a work
// directory. Both are created by the home before the worker starts.
func fakeDirs(workDir string) (homeDir, tmpDir string) {
	scratch := ScratchPath(workDir)
	return filepath.Join(scratch, "home"), filepath.Join(scratch, "tmp")
}

// ScratchPath returns the harness working directory inside a work root.
func ScratchPath(workDir string) string { return filepath.Join(workDir, ScratchDir) }

// OutboxPath returns the worker output directory inside a work root.
func OutboxPath(workDir string) string { return filepath.Join(workDir, OutboxDir) }

// TaskPath returns the task document path inside a work root.
func TaskPath(workDir string) string { return filepath.Join(workDir, TaskFile) }

// InputPath returns the home-copied input directory inside a work root.
func InputPath(workDir string) string { return filepath.Join(workDir, InputDir) }

// ArtifactsPath returns the artifacts directory inside a work root's outbox.
func ArtifactsPath(workDir string) string {
	return filepath.Join(OutboxPath(workDir), ArtifactsDir)
}

// ResultPath returns the result document path inside a work root's outbox.
func ResultPath(workDir string) string {
	return filepath.Join(OutboxPath(workDir), ResultFile)
}

// ManifestPath returns the manifest path inside a work root's outbox.
func ManifestPath(workDir string) string {
	return filepath.Join(OutboxPath(workDir), ManifestFile)
}

// buildSystemEnv copies the allowlisted platform variables from sourceEnv and
// appends a minimal PATH. No user path, credential, profile or DSH variable is
// copied.
func buildSystemEnv(sourceEnv []string) []string {
	source := parseEnv(sourceEnv)
	built := make([]string, 0, len(systemEnvAllowlist)+1)
	for _, key := range systemEnvAllowlist {
		value, present := envValue(source, key)
		if !present || strings.TrimSpace(value) == "" {
			continue
		}
		built = append(built, key+"="+value)
	}
	built = append(built, "PATH="+minimalPath(source))
	return built
}

// minimalPath returns a system-only PATH: no user directories and no entry
// under a home fence. It is built from SystemRoot on Windows and fixed system
// directories elsewhere.
func minimalPath(source map[string]string) string {
	if runtime.GOOS == "windows" {
		root, _ := envValue(source, "SystemRoot")
		root = strings.TrimSpace(root)
		if root == "" {
			root = `C:\Windows`
		}
		return filepath.Join(root, "System32") + ";" + root
	}
	return "/usr/local/bin:/usr/bin:/bin"
}

// buildFakeHomeEnv returns the redirected HOME/USERPROFILE/APPDATA/TEMP entries
// inside the work directory.
func buildFakeHomeEnv(workDir string) []string {
	homeDir, tmpDir := fakeDirs(workDir)
	appData := filepath.Join(homeDir, "AppData", "Roaming")
	localAppData := filepath.Join(homeDir, "AppData", "Local")
	return []string{
		"HOME=" + homeDir,
		"USERPROFILE=" + homeDir,
		"APPDATA=" + appData,
		"LOCALAPPDATA=" + localAppData,
		"TEMP=" + tmpDir,
		"TMP=" + tmpDir,
		"TMPDIR=" + tmpDir,
	}
}

// buildWorkerEnv is the home-side environment for the worker process: clean
// system variables, fake home/temp inside the work directory, the per-task
// token and the task paths. Nothing else from the home environment crosses.
func buildWorkerEnv(sourceEnv []string, workDir, taskID, token string) []string {
	env := buildSystemEnv(sourceEnv)
	env = append(env, buildFakeHomeEnv(workDir)...)
	env = append(env,
		EnvToken+"="+token,
		EnvTaskID+"="+taskID,
		EnvWorkDir+"="+workDir,
		EnvTaskFile+"="+TaskPath(workDir),
		EnvOutbox+"="+OutboxPath(workDir),
		EnvArtifacts+"="+ArtifactsPath(workDir),
		EnvInputDir+"="+InputPath(workDir),
	)
	return env
}

// buildHarnessEnv is the worker-side environment for an allowlisted harness or
// the DSH adapter. It is rebuilt from the worker's own already-clean
// environment and never includes the per-task token.
func buildHarnessEnv(sourceEnv []string, workDir, taskID string) []string {
	env := buildSystemEnv(sourceEnv)
	env = append(env, buildFakeHomeEnv(workDir)...)
	env = append(env,
		EnvTaskID+"="+taskID,
		EnvWorkDir+"="+workDir,
		EnvTaskFile+"="+TaskPath(workDir),
		EnvOutbox+"="+OutboxPath(workDir),
		EnvArtifacts+"="+ArtifactsPath(workDir),
		EnvInputDir+"="+InputPath(workDir),
	)
	return env
}

// redactEnv returns a key/value view of an environment for diagnostics with
// the per-task token value replaced.
func redactEnv(env []string) map[string]string {
	parsed := parseEnv(env)
	view := make(map[string]string, len(parsed))
	for key, value := range parsed {
		if key == EnvToken {
			view[key] = "<redacted>"
			continue
		}
		view[key] = value
	}
	return view
}

// checkHomePathInValue is used by the home to refuse --task, --arg, --profile
// and --worker-arg values that name a live home path before any worker starts.
func checkHomePathInValue(value, what string, fences []string) error {
	if fence := containsHomePath(value, fences); fence != "" {
		return journal.Refusalf("worker: refusing %s that names a live home path (%s); copy the content into an input or pass only non-home data", what, fence)
	}
	return nil
}
