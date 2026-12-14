package doctor

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/linhome/lin/internal/journal"
)

// inspectConfig reads the home's AGENTS.md and DSH Cordis profiles. It never
// executes or loads a plugin; it only records what a DSH web fallback would
// need and what a home-only copy would leave behind.
func inspectConfig(home string) ConfigInventory {
	cfg := ConfigInventory{
		AgentsPath:  filepath.Join(home, "AGENTS.md"),
		ProfileRoot: filepath.Join(home, "profiles"),
	}
	if info, err := os.Stat(cfg.AgentsPath); err == nil && info.Mode().IsRegular() {
		cfg.AgentsPresent = true
		cfg.AgentsBytes = info.Size()
	}
	entries, err := os.ReadDir(cfg.ProfileRoot)
	if err != nil {
		return cfg
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		profileDir := filepath.Join(cfg.ProfileRoot, entry.Name())
		profile := Profile{Name: entry.Name()}
		if info, statErr := os.Stat(filepath.Join(profileDir, "cordis.patch.yml")); statErr == nil && info.Mode().IsRegular() {
			profile.HasPatch = true
		}
		if info, statErr := os.Stat(filepath.Join(profileDir, "node_modules")); statErr == nil && info.IsDir() {
			profile.HasNodeModules = true
		}
		packagePath := filepath.Join(profileDir, "package.json")
		if contents, readErr := os.ReadFile(packagePath); readErr == nil {
			profile.HasPackage = true
			var manifest struct {
				Dependencies map[string]string `json:"dependencies"`
				DSH          struct {
					Profile struct {
						Bundles []string `json:"bundles"`
					} `json:"profile"`
				} `json:"dsh"`
			}
			if json.Unmarshal(contents, &manifest) == nil {
				profile.Bundles = append(profile.Bundles, manifest.DSH.Profile.Bundles...)
				keys := make([]string, 0, len(manifest.Dependencies))
				for name := range manifest.Dependencies {
					keys = append(keys, name)
				}
				sort.Strings(keys)
				for _, name := range keys {
					spec := strings.TrimSpace(manifest.Dependencies[name])
					if !strings.HasPrefix(spec, "file:") {
						continue
					}
					raw := strings.TrimPrefix(spec, "file:")
					target := raw
					if !filepath.IsAbs(target) {
						target = filepath.Join(profileDir, target)
					}
					absolute, absErr := filepath.Abs(target)
					if absErr != nil {
						absolute = filepath.Clean(target)
					}
					if !journal.IsPathWithin(absolute, home) {
						profile.ExternalFileDeps = append(profile.ExternalFileDeps, fmt.Sprintf("%s -> %s", name, spec))
					}
				}
			}
		}
		cfg.Profiles = append(cfg.Profiles, profile)
	}
	sort.SliceStable(cfg.Profiles, func(left, right int) bool { return cfg.Profiles[left].Name < cfg.Profiles[right].Name })
	return cfg
}

// configCheck gates two different things: the anchors (handover) and the DSH
// web fallback's profile (cutover). The gate is chosen by the failure kind.
func configCheck(cfg ConfigInventory) Check {
	check := newCheck("config_anchors", "Identity anchors and DSH profile", GateCutover, 2)
	if !cfg.AgentsPresent {
		check.Gate = GateHandover
		check.fail("no AGENTS.md in the home: lin reads <home>/AGENTS.md as the line's standing instructions; the constitution and anchors would not load",
			"copy the live home's AGENTS.md with the home; do not run a line home without its anchors")
		check.Workaround = "copy AGENTS.md (and the workspace AGENTS.md if used) into the target home; lin's system prompt injects them read-only"
		return check
	}
	check.Evidence = append(check.Evidence, fmt.Sprintf("AGENTS.md: %s (%s)", cfg.AgentsPath, humanBytes(cfg.AgentsBytes)))
	if len(cfg.Profiles) == 0 {
		check.warn("AGENTS.md present; no DSH Cordis profile under <home>/profiles (lin does not need one, but the DSH web fallback would)",
			"keep the live profiles/web tree + its plugin sources reachable while DSH web is the fallback; lin itself only needs AGENTS.md")
		check.Workaround = "keep the live profile available for the DSH web fallback; a lin home alone has no web UI"
		return check
	}
	external := 0
	for _, profile := range cfg.Profiles {
		line := fmt.Sprintf("profile %s: bundles=%d", profile.Name, len(profile.Bundles))
		if profile.HasPackage {
			line += ", package.json"
		}
		if profile.HasPatch {
			line += ", cordis.patch.yml"
		}
		if profile.HasNodeModules {
			line += ", node_modules"
		}
		if len(profile.Bundles) > 0 {
			line += " [" + strings.Join(profile.Bundles, ", ") + "]"
		}
		check.Evidence = append(check.Evidence, line)
		external += len(profile.ExternalFileDeps)
		for _, dep := range profile.ExternalFileDeps {
			check.Evidence = append(check.Evidence, "external plugin dependency: "+dep)
		}
	}
	if external > 0 {
		check.warn(fmt.Sprintf("AGENTS.md present; %d profile(s) found, but %d bundle dependency(ies) resolve to file: paths outside the home; a home-only copy breaks the DSH web fallback unless those plugin sources stay reachable",
			len(cfg.Profiles), external),
			"keep D:/Lin_projects/_plugins (or a copy of it inside the profile) while DSH web is the fallback; lin does not load Cordis profiles")
		check.Workaround = "keep the live profile + plugin sources for DSH web fallback; lin reads only AGENTS.md and its own flags"
		return check
	}
	check.pass("AGENTS.md present; DSH profile(s) found and self-contained; lin itself does not load Cordis profiles", "")
	return check
}

// parseCredentialShape extracts only the credential store's shape: version,
// record count, and reference names. Secret values are never captured.
func parseCredentialShape(data []byte) (version string, records int, refs []string, valid bool) {
	section := ""
	for _, rawLine := range strings.Split(string(data), "\n") {
		line := strings.TrimRight(rawLine, "\r")
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		indent := len(line) - len(strings.TrimLeft(line, " \t"))
		if indent == 0 {
			if index := strings.IndexByte(trimmed, ':'); index >= 0 {
				name := strings.TrimSpace(trimmed[:index])
				value := strings.TrimSpace(trimmed[index+1:])
				switch name {
				case "version":
					version = value
					section = ""
				case "records":
					section = "records"
				case "refs":
					section = "refs"
				default:
					section = ""
				}
			}
			continue
		}
		if indent != 2 {
			continue
		}
		index := strings.IndexByte(trimmed, ':')
		if index <= 0 {
			continue
		}
		name := strings.TrimSpace(trimmed[:index])
		switch section {
		case "records":
			if name != "" {
				records++
			}
		case "refs":
			if name != "" {
				refs = append(refs, name)
			}
		}
	}
	sort.Strings(refs)
	valid = version != "" || records > 0 || len(refs) > 0
	return version, records, refs, valid
}

// inspectCredentials reads the credential file's shape (never its values) and
// whether lin's only credential input, DEEPSEEK_API_KEY, is present in the
// process environment.
func inspectCredentials(home string, providers map[string]int) CredentialsInventory {
	inventory := CredentialsInventory{
		Path:      filepath.Join(home, ".credentials.yaml"),
		EnvKeySet: strings.TrimSpace(os.Getenv("DEEPSEEK_API_KEY")) != "",
		Providers: providers,
	}
	contents, err := os.ReadFile(inventory.Path)
	if err != nil {
		return inventory
	}
	inventory.Present = true
	inventory.Bytes = int64(len(contents))
	inventory.Version, inventory.Records, inventory.Refs, inventory.ShapeValid = parseCredentialShape(contents)
	return inventory
}

// credentialsCheck reports whether lin can authenticate a remote route and
// whether the DSH account login survives a fallback. lin reads only the
// environment variable; the account route's header is not implemented.
func credentialsCheck(inventory CredentialsInventory) Check {
	check := newCheck("credentials_auth", "Credentials and route authentication", GateHandover, 2)
	hasRef := false
	for _, ref := range inventory.Refs {
		if ref == "DEEPSEEK_API_KEY" {
			hasRef = true
		}
	}
	account := inventory.Providers["deepseek-account"]
	accountNote := ""
	if account > 0 {
		accountNote = fmt.Sprintf("; %d journal(s) record provider deepseek-account (DSH account login): lin's gateway only sends API-key Bearer auth and does not implement the account route", account)
	}
	if inventory.Present {
		if !inventory.ShapeValid {
			check.warn(fmt.Sprintf(".credentials.yaml present (%s) but its version/records/refs shape was not recognised; lin does not read it and cannot use it either", humanBytes(inventory.Bytes)),
				"keep the file for DSH fallback; export DEEPSEEK_API_KEY for lin or use the local route")
			check.Workaround = "DSH fallback keeps the credential store; lin needs DEEPSEEK_API_KEY in its environment (never in the home/journal)"
			return check
		}
		shape := fmt.Sprintf(".credentials.yaml present (version %s, %d record(s), refs: %s)", inventory.Version, inventory.Records, strings.Join(inventory.Refs, ", "))
		if hasRef {
			shape += "; ref DEEPSEEK_API_KEY exists"
		}
		if inventory.EnvKeySet {
			check.pass(shape+"; DEEPSEEK_API_KEY is set in the environment (lin's only credential input; lin never reads .credentials.yaml)"+accountNote, "")
			return check
		}
		check.warn(shape+"; DEEPSEEK_API_KEY is NOT set in the environment: lin reads only that variable and never the credential file, so a remote lin turn cannot authenticate until it is exported"+accountNote,
			"export DEEPSEEK_API_KEY for the lin process (never write it into the home or journal), or run the local route, which needs no key")
		check.Workaround = "export DEEPSEEK_API_KEY per invocation for remote turns; keep .credentials.yaml for DSH fallback; the account route needs a gateway extension"
		if account > 0 {
			check.Evidence = append(check.Evidence, "live sessions use provider deepseek-account; lin records --provider as route metadata but sends only `authorization: Bearer <DEEPSEEK_API_KEY>` for a non-loopback endpoint")
		}
		return check
	}
	if inventory.EnvKeySet {
		check.warn("no .credentials.yaml under --home; DEEPSEEK_API_KEY is set for lin; a DSH web fallback would need a credential store/login"+accountNote,
			"keep the live .credentials.yaml with the DSH fallback home; lin only needs the environment key")
		check.Workaround = "keep DSH's credential file for fallback; lin uses the environment key"
		return check
	}
	check.warn("no .credentials.yaml under --home and no DEEPSEEK_API_KEY in the environment: the remote route cannot authenticate; only the local route works without a key"+accountNote,
		"export DEEPSEEK_API_KEY for remote turns, or provision the local route; keep the live credential store for DSH fallback")
	check.Workaround = "stage the live .credentials.yaml only if DSH fallback is needed; export DEEPSEEK_API_KEY for lin; local route needs no key"
	return check
}

// scheduleFile mirrors the subset of the DSH schedule store (unit schedule v2)
// the doctor needs: task status, target, and delivery timestamps.
type scheduleFile struct {
	Unit struct {
		Name    string `json:"name"`
		Version int    `json:"version"`
	} `json:"unit"`
	Tables struct {
		Tasks map[string]scheduleTask `json:"tasks"`
	} `json:"tables"`
}

type scheduleTask struct {
	Record struct {
		ID          string `json:"id"`
		Kind        string `json:"kind"`
		Title       string `json:"title"`
		Prompt      string `json:"prompt"`
		RRule       string `json:"rrule"`
		ScheduledAt string `json:"scheduledAt"`
	} `json:"record"`
	Status    string `json:"status"`
	CreatedAt string `json:"createdAt"`
	UpdatedAt string `json:"updatedAt"`
	Target    struct {
		Kind      string `json:"kind"`
		SessionID string `json:"sessionId"`
	} `json:"target"`
	LastDelivery *struct {
		ScheduledAt string `json:"scheduledAt"`
		DeliveredAt string `json:"deliveredAt"`
	} `json:"lastDelivery"`
}

// inspectSchedule decodes the DSH schedule store read-only.
func inspectSchedule(home string, sessionIDs map[string]bool) SchedulesInventory {
	inventory := SchedulesInventory{Path: filepath.Join(home, "storages", "schedule.json")}
	contents, err := os.ReadFile(inventory.Path)
	if err != nil {
		return inventory
	}
	inventory.Present = true
	var file scheduleFile
	if err := json.Unmarshal(contents, &file); err != nil {
		inventory.ParseError = err.Error()
		return inventory
	}
	inventory.Unit = file.Unit.Name
	inventory.Version = file.Unit.Version
	ids := make([]string, 0, len(file.Tables.Tasks))
	for id := range file.Tables.Tasks {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, mapID := range ids {
		task := file.Tables.Tasks[mapID]
		inventory.Total++
		switch task.Status {
		case "active":
			inventory.Active++
		case "ended":
			inventory.Ended++
		default:
			inventory.Other++
		}
		if task.Status != "active" {
			continue
		}
		taskID := task.Record.ID
		if taskID == "" {
			taskID = mapID
		}
		entry := ScheduleTask{
			ID:            taskID,
			Title:         task.Record.Title,
			Kind:          task.Record.Kind,
			TargetKind:    task.Target.Kind,
			TargetSession: task.Target.SessionID,
			ScheduledAt:   task.Record.ScheduledAt,
		}
		if entry.TargetSession != "" && !sessionIDs[entry.TargetSession] {
			entry.TargetMissing = true
			inventory.TargetMissing++
		}
		if task.LastDelivery != nil {
			entry.LastDeliveredAt = task.LastDelivery.DeliveredAt
		}
		inventory.ActiveTasks = append(inventory.ActiveTasks, entry)
	}
	sort.SliceStable(inventory.ActiveTasks, func(left, right int) bool {
		if inventory.ActiveTasks[left].ScheduledAt != inventory.ActiveTasks[right].ScheduledAt {
			return inventory.ActiveTasks[left].ScheduledAt < inventory.ActiveTasks[right].ScheduledAt
		}
		return inventory.ActiveTasks[left].ID < inventory.ActiveTasks[right].ID
	})
	return inventory
}

// scheduleCheck gates the cutover: lin has no scheduler, so any active task
// would silently stop delivering.
func scheduleCheck(inventory SchedulesInventory) Check {
	check := newCheck("schedule", "Scheduled-task continuity", GateCutover, 2)
	if !inventory.Present {
		check.pass("no schedule store in this home; nothing would stop delivering at cutover", "")
		return check
	}
	if inventory.ParseError != "" {
		check.warn(fmt.Sprintf("schedule store %s could not be parsed (%s); lin has no scheduler and DSH cannot load it either", inventory.Path, inventory.ParseError),
			"restore schedulestore from a snapshot/backup before treating the schedule position as known")
		check.Workaround = "restore schedule.json from backup; lin has no scheduler regardless"
		return check
	}
	if inventory.Active == 0 {
		check.pass(fmt.Sprintf("%d task(s), none active (%d ended); history is inert at cutover", inventory.Total, inventory.Ended), "")
		return check
	}
	targets := map[string]bool{}
	for _, task := range inventory.ActiveTasks {
		if task.TargetSession != "" {
			targets[task.TargetSession] = true
		}
	}
	check.fail(fmt.Sprintf("%d active scheduled task(s) (%d ended) target %s; lin has no scheduler, so delivery would stop at handover/cutover",
		inventory.Active, inventory.Ended, strings.Join(mapKeys(targets), ", ")),
		"keep DSH as the only schedule deliverer; do not copy schedule.json into a lin-owned home, or park the tasks explicitly; export the active tasks as a manual checklist until lin's scheduler exists")
	check.Workaround = "leave schedule.json + delivery with DSH; exclude it from the lin home; run reminders manually until a lin scheduler lands"
	for _, task := range inventory.ActiveTasks {
		line := fmt.Sprintf("%s | %s | %s target %s", task.ID, task.Title, task.TargetKind, task.TargetSession)
		if task.ScheduledAt != "" {
			line += " | next " + task.ScheduledAt
		}
		if task.LastDeliveredAt != "" {
			line += " | last " + task.LastDeliveredAt
		}
		if task.TargetMissing {
			line += " | TARGET JOURNAL ABSENT"
		}
		check.Evidence = append(check.Evidence, line)
	}
	return check
}

// workspaceFile mirrors the subset of the DSH workspace registry (unit
// workspace v2) the doctor cross-checks against journals on disk.
type workspaceFile struct {
	Global struct {
		DefaultWorkspaceID string   `json:"defaultWorkspaceId"`
		ArchivedSessionIDs []string `json:"archivedSessionIds"`
		PinnedSessionIDs   []string `json:"pinnedSessionIds"`
	} `json:"global"`
	Tables struct {
		Workspaces map[string]struct {
			Path       string   `json:"path"`
			Title      string   `json:"title"`
			SessionIDs []string `json:"sessionIds"`
		} `json:"workspaces"`
	} `json:"tables"`
}

// inspectWorkspace compares the DSH workspace registry's session references
// with the journals actually present in the home.
func inspectWorkspace(home string, sessionIDs map[string]bool) WorkspaceRegistryInventory {
	inventory := WorkspaceRegistryInventory{Path: filepath.Join(home, "storages", "workspace.json")}
	contents, err := os.ReadFile(inventory.Path)
	if err != nil {
		return inventory
	}
	inventory.Present = true
	var file workspaceFile
	if err := json.Unmarshal(contents, &file); err != nil {
		inventory.ParseError = err.Error()
		return inventory
	}
	inventory.Workspaces = len(file.Tables.Workspaces)
	inventory.DefaultID = file.Global.DefaultWorkspaceID
	seen := map[string]bool{}
	for _, workspace := range file.Tables.Workspaces {
		for _, sessionID := range workspace.SessionIDs {
			if sessionID == "" || seen[sessionID] {
				continue
			}
			seen[sessionID] = true
			inventory.SessionRefs++
			if sessionIDs[sessionID] {
				inventory.OnDisk++
			} else {
				inventory.MissingRefs = append(inventory.MissingRefs, sessionID)
			}
		}
	}
	inventory.Missing = len(inventory.MissingRefs)
	sort.Strings(inventory.MissingRefs)
	return inventory
}

// workspaceCheck warns about registry entries lin cannot open: DSH keeps
// their metadata, but there is no journal to read in this home.
func workspaceCheck(inventory WorkspaceRegistryInventory) Check {
	check := newCheck("workspace_registry", "Workspace registry vs journals on disk", GateCutover, 1)
	if !inventory.Present {
		check.pass("no workspace registry in this home; lin derives its session list from journals", "")
		return check
	}
	if inventory.ParseError != "" {
		check.warn(fmt.Sprintf("workspace registry %s could not be parsed: %s", inventory.Path, inventory.ParseError),
			"restore workspace.json from backup; lin does not need it, DSH web does")
		check.Workaround = "keep/restore the registry for DSH web fallback; lin ignores it"
		return check
	}
	if inventory.Missing == 0 {
		check.pass(fmt.Sprintf("%d workspace(s), %d session reference(s): every referenced session has a journal in this home",
			inventory.Workspaces, inventory.SessionRefs), "")
		return check
	}
	check.warn(fmt.Sprintf("%d workspace(s), %d session reference(s): %d have journals in this home, %d have none. DSH's workspace list shows the missing refs; lin can only open journals that exist",
		inventory.Workspaces, inventory.SessionRefs, inventory.OnDisk, inventory.Missing),
		"keep workspace.json for DSH fallback; do not promise migration of sessions that only exist as registry refs; confirm missing history with Dima")
	check.Workaround = "treat refs without journals as lost/missing metadata; lin derives its list from the journals that exist"
	for index, sessionID := range inventory.MissingRefs {
		if index >= 12 {
			check.Evidence = append(check.Evidence, fmt.Sprintf("... and %d more missing ref(s)", inventory.Missing-len(check.Evidence)))
			break
		}
		check.Evidence = append(check.Evidence, "missing journal: "+sessionID)
	}
	return check
}

func mapKeys(values map[string]bool) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}
