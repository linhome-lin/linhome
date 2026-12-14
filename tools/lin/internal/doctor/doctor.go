package doctor

import (
	"fmt"
	"math"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/linhome/lin/internal/journal"
	"github.com/linhome/lin/internal/local"
)

// stageOrder is the migration ladder. A FAIL check blocks its own gate and
// every later one.
var stageOrder = map[string]int{
	GateShadow:   0,
	GateHandover: 1,
	GateCutover:  2,
}

var gateStages = []struct {
	Key   string
	Label string
}{
	{GateShadow, "parallel read-only clock"},
	{GateHandover, "single-session handover under lease"},
	{GateCutover, "full home cutover"},
}

// Run inspects one home and returns the complete read-only report. The only
// error it returns is an unusable home argument (missing/not a directory);
// everything else is reported as checks and inventory.
func Run(opts Options) (*Report, error) {
	if strings.TrimSpace(opts.Home) == "" {
		return nil, fmt.Errorf("doctor: --home <dir> is required")
	}
	home, err := filepath.Abs(opts.Home)
	if err != nil {
		return nil, fmt.Errorf("doctor: resolve home %q: %w", opts.Home, err)
	}
	home = filepath.Clean(home)
	info, err := os.Stat(home)
	if err != nil {
		return nil, fmt.Errorf("doctor: home %s: %w", home, err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("doctor: home %s is not a directory", home)
	}
	now := time.Now
	if opts.Now != nil {
		now = opts.Now
	}
	liveHomes := opts.LiveHomes
	if liveHomes == nil {
		liveHomes = local.LiveHomes()
	}
	liveHomes = dedupePaths(liveHomes)

	records, sessions := scanSessions(home)
	tools := summarizeTools(records)
	sessionIDs := make(map[string]bool, len(records))
	for _, record := range records {
		if record.ID != "" {
			sessionIDs[record.ID] = true
		}
	}
	memoryCheckResult, memoryInventory := memoryCheck(opts, home, liveHomes)
	config := inspectConfig(home)
	credentials := inspectCredentials(home, sessions.Providers)
	schedules := inspectSchedule(home, sessionIDs)
	workspaces := inspectWorkspace(home, sessionIDs)
	localRuntime := inspectLocalRuntime(opts, liveHomes)
	livePort := probeLivePort(opts)

	checks := []Check{
		homeFenceCheck(home, liveHomes),
		sessionCheck(sessions),
		livePortCheck(livePort),
		memoryCheckResult,
		configCheck(config),
		credentialsCheck(credentials),
		toolSurfaceCheck(tools, sessions),
		subagentJobsCheck(sessions, tools),
		scheduleCheck(schedules),
		workspaceCheck(workspaces),
		localCheck(localRuntime),
	}

	report := &Report{
		Tool:        ToolName,
		Version:     journal.Version,
		Home:        home,
		ReadOnly:    true,
		GeneratedAt: now().UTC().Format(time.RFC3339),
		Checks:      checks,
		Inventory: Inventory{
			Sessions:          sessions,
			Memory:            memoryInventory,
			Schedules:         schedules,
			Tools:             tools,
			Config:            config,
			Credentials:       credentials,
			LocalRuntime:      localRuntime,
			LivePort:          livePort,
			WorkspaceRegistry: workspaces,
		},
	}
	report.Score, report.Weight, report.Readiness = scoreChecks(checks)
	report.Gates = computeGates(checks)
	report.Blockers = collectIssues(checks, StatusFail)
	report.Warnings = collectIssues(checks, StatusWarn)
	report.Result = ResultReady
	if len(report.Blockers) > 0 {
		report.Result = ResultNotReady
	}
	return report, nil
}

func newCheck(id, title, gate string, weight int) Check {
	return Check{ID: id, Title: title, Gate: gate, Weight: weight, Status: StatusPass}
}

func (check *Check) pass(detail, workaround string) {
	check.Status = StatusPass
	check.Detail = detail
	if workaround != "" {
		check.Workaround = workaround
	}
}

func (check *Check) warn(detail, workaround string) {
	check.Status = StatusWarn
	check.Detail = detail
	if workaround != "" {
		check.Workaround = workaround
	}
}

func (check *Check) fail(detail, workaround string) {
	check.Status = StatusFail
	check.Detail = detail
	if workaround != "" {
		check.Workaround = workaround
	}
}

// scoreChecks computes the weighted readiness: PASS=full weight, WARN=half,
// FAIL=zero. The percentage is a staging gauge, not a promise of parity.
func scoreChecks(checks []Check) (score, weight float64, readiness int) {
	for _, check := range checks {
		weight += float64(check.Weight)
		switch check.Status {
		case StatusPass:
			score += float64(check.Weight)
		case StatusWarn:
			score += 0.5 * float64(check.Weight)
		}
	}
	if weight > 0 {
		readiness = int(math.Round(100 * score / weight))
	}
	return score, weight, readiness
}

// computeGates marks which migration stages are open: a FAIL check blocks its
// own gate and every later one.
func computeGates(checks []Check) []Gate {
	gates := make([]Gate, 0, len(gateStages))
	for _, stage := range gateStages {
		blockers := make([]string, 0, len(checks))
		for _, check := range checks {
			if check.Status != StatusFail {
				continue
			}
			if stageOrder[check.Gate] <= stageOrder[stage.Key] {
				blockers = append(blockers, check.ID)
			}
		}
		gates = append(gates, Gate{
			Stage:    stage.Key,
			Label:    stage.Label,
			Ready:    len(blockers) == 0,
			Blockers: blockers,
		})
	}
	return gates
}

func collectIssues(checks []Check, status string) []Issue {
	issues := make([]Issue, 0, len(checks))
	for _, check := range checks {
		if check.Status != status {
			continue
		}
		issues = append(issues, Issue{
			ID:         check.ID,
			Title:      check.Title,
			Gate:       check.Gate,
			Status:     check.Status,
			Detail:     check.Detail,
			Workaround: check.Workaround,
		})
	}
	return issues
}

// homeFenceCheck enforces lin's live-home rule for the target home. Doctor can
// read the live home, but lin refuses it as --home in every mode, so a live
// home is a handover blocker until it is copied.
func homeFenceCheck(home string, liveHomes []string) Check {
	check := newCheck("home_fence", "Target home isolated from live DSH homes", GateHandover, 2)
	check.Evidence = append(check.Evidence, "live fences checked: "+strings.Join(liveHomes, ", "))
	if overlap := overlapPath(home, liveHomes); overlap != "" {
		check.fail(fmt.Sprintf("target home %s overlaps the live home %s. Doctor read it read-only, but lin refuses this path as --home; a copy outside the live fences is required before handover", home, overlap),
			"stage a copy outside C:\\Linhome, DSH_HOME and ~/.dsh (e.g. D:\\Linhome-lab\\home); re-run doctor on the copy")
		check.Workaround = "work only on a copy; keep the live home serving DSH until the cutover stage"
		return check
	}
	check.pass(fmt.Sprintf("target home %s is outside every live home fence", home), "")
	return check
}

// probeLivePort checks whether the live DSH web port is listening. It is a
// loopback TCP connect only; no HTTP request, no data.
func probeLivePort(opts Options) LivePortInventory {
	port := opts.Port
	if port == 0 {
		port = local.LiveWebPort
	}
	listening := false
	if opts.PortListening != nil {
		listening = opts.PortListening(port)
	} else {
		listening = defaultPortListening(port)
	}
	return LivePortInventory{
		Port:      port,
		Address:   "127.0.0.1:" + strconv.Itoa(port),
		Listening: listening,
	}
}

func defaultPortListening(port int) bool {
	connection, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), 400*time.Millisecond)
	if err != nil {
		return false
	}
	_ = connection.Close()
	return true
}

// livePortCheck reports the live DSH web listener as a fence, not a target:
// lin never binds or calls port 5363.
func livePortCheck(inventory LivePortInventory) Check {
	check := newCheck("live_port", "Live DSH web port fence", GateShadow, 1)
	if inventory.Listening {
		check.pass(fmt.Sprintf("live DSH web is listening on %s; lin refuses port %d and never binds or calls it; doctor starts no content request", inventory.Address, inventory.Port), "")
		return check
	}
	check.warn(fmt.Sprintf("%s is not listening: the live DSH web is stopped or runs elsewhere; confirm that before any handover or cutover (lin's port fence is unchanged)", inventory.Address),
		"if DSH is stopped on purpose, continue; before cutover confirm no second DSH writes the home; lin refuses port 5363 by design")
	check.Workaround = "start/verify the live DSH web if a web-UI fallback is expected; do not bind 5363 for lin"
	return check
}

// overlapPath returns the first root that overlaps path (either direction), or
// the empty string. Paths are compared case-insensitively on Windows through
// journal.IsPathWithin.
func overlapPath(path string, roots []string) string {
	absolute, err := filepath.Abs(path)
	if err != nil {
		absolute = filepath.Clean(path)
	}
	for _, root := range roots {
		trimmed := strings.TrimSpace(root)
		if trimmed == "" {
			continue
		}
		rootAbsolute, rootErr := filepath.Abs(trimmed)
		if rootErr != nil {
			rootAbsolute = filepath.Clean(trimmed)
		}
		if journal.IsPathWithin(absolute, rootAbsolute) || journal.IsPathWithin(rootAbsolute, absolute) {
			return rootAbsolute
		}
	}
	return ""
}

// samePath compares two cleaned absolute paths.
func samePath(left, right string) bool {
	leftPath, leftErr := filepath.Abs(left)
	if leftErr != nil {
		leftPath = filepath.Clean(left)
	}
	rightPath, rightErr := filepath.Abs(right)
	if rightErr != nil {
		rightPath = filepath.Clean(right)
	}
	return strings.EqualFold(filepath.Clean(leftPath), filepath.Clean(rightPath))
}

// safeTempDir creates a scratch directory that overlaps neither the inspected
// home nor any live home, so a temporary memory copy can never write inside one.
func safeTempDir(home string, liveHomes []string) (string, error) {
	temp, err := os.MkdirTemp("", "lin-doctor-*")
	if err != nil {
		return "", fmt.Errorf("create temporary directory: %w", err)
	}
	absolute, err := filepath.Abs(temp)
	if err != nil {
		absolute = filepath.Clean(temp)
	}
	roots := append([]string{home}, liveHomes...)
	for _, root := range roots {
		trimmed := strings.TrimSpace(root)
		if trimmed == "" {
			continue
		}
		rootAbsolute, rootErr := filepath.Abs(trimmed)
		if rootErr != nil {
			rootAbsolute = filepath.Clean(trimmed)
		}
		if journal.IsPathWithin(absolute, rootAbsolute) || journal.IsPathWithin(rootAbsolute, absolute) {
			_ = os.RemoveAll(temp)
			return "", fmt.Errorf("temporary directory %s overlaps %s; set TEMP outside the home and live fences", absolute, rootAbsolute)
		}
	}
	return absolute, nil
}

func round1(value float64) float64 {
	return math.Round(value*10) / 10
}

// humanBytes renders a byte count for evidence and detail strings.
func humanBytes(bytes int64) string {
	if bytes <= 0 {
		return "0 B"
	}
	const unit = int64(1024)
	if bytes < unit {
		return fmt.Sprintf("%d B", bytes)
	}
	value := float64(bytes)
	units := []string{"KiB", "MiB", "GiB", "TiB"}
	index := -1
	for value >= float64(unit) && index < len(units)-1 {
		value /= float64(unit)
		index++
	}
	return fmt.Sprintf("%.1f %s", value, units[index])
}
