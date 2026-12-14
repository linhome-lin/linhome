package main

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/linhome/lin/internal/doctor"
)

const doctorUsage = `usage: lin doctor --home <dir> [--json] [--local-cache <dir>] [--memory-db <path>]

Read-only migration-readiness diagnostic for taking a home over with lin. It
verifies every session journal, inspects the living-memory store through a
temporary copy, inventories schedules, tools, configuration, credentials and the
local runtime/GPU, and checks the live-home and live-port fences. It never
creates, modifies, or deletes a file under --home.

options:
  --home <dir>          harness home to inspect (required). The live home may be
                        read for inventory; doctor reports it as a fence blocker
                        and lin refuses it as a workspace home.
  --json                machine-readable report on stdout (same report, exit code)
  --local-cache <dir>   local-runtime cache root (default $LIN_LOCAL_CACHE, else
                        the repository cache)
  --memory-db <path>    memory store to inspect instead of discovery (a copy; the
                        live plugin path is refused by lin's memory client)

exit codes: 0 READY (no blockers), 1 NOT_READY (blockers remain; the report is
still complete — read its gates), 2 usage, 3 home/data error.
`

func runDoctor(args []string, stdout, stderr io.Writer) int {
	if wantsHelp(args) {
		fmt.Fprint(stdout, doctorUsage)
		return exitOK
	}
	flags, err := parseFlags(args, map[string]flagSpec{
		"home":        {kind: flagValue},
		"json":        {kind: flagBool},
		"local-cache": {kind: flagValue},
		"memory-db":   {kind: flagValue},
	})
	if err != nil {
		return doctorFail(stderr, err)
	}
	if len(flags.positional) != 0 {
		return doctorFail(stderr, usagef("doctor takes no positional arguments (got %q)", strings.Join(flags.positional, " ")))
	}
	home := strings.TrimSpace(flags.values["home"])
	if home == "" {
		return doctorFail(stderr, usagef("doctor requires --home <dir>"))
	}
	report, err := doctor.Run(doctor.Options{
		Home:       home,
		LocalCache: flags.values["local-cache"],
		MemoryDB:   flags.values["memory-db"],
	})
	if err != nil {
		fmt.Fprintf(stderr, "lin doctor: %v\n", err)
		return exitVerification
	}
	if flags.bools["json"] {
		encoder := json.NewEncoder(stdout)
		encoder.SetEscapeHTML(false)
		if err := encoder.Encode(report); err != nil {
			return doctorFail(stderr, err)
		}
	} else {
		printDoctorReport(stdout, report)
	}
	if report.Result == doctor.ResultReady {
		return exitOK
	}
	return exitRuntime
}

// doctorFail keeps the command prefix consistent with the other subcommands.
func doctorFail(stderr io.Writer, err error) int {
	code := classifyExitCode(err)
	fmt.Fprintf(stderr, "lin doctor: %v\n", err)
	return code
}

func printDoctorReport(writer io.Writer, report *doctor.Report) {
	fmt.Fprintln(writer, "lin doctor — read-only migration readiness")
	printField(writer, "home", report.Home)
	printField(writer, "version", report.Version)
	printField(writer, "read-only", "yes (no file under the home is created or modified; memory is inspected from a temp copy)")
	printField(writer, "result", report.Result)
	pass, warn, failed := 0, 0, 0
	for _, check := range report.Checks {
		switch check.Status {
		case doctor.StatusPass:
			pass++
		case doctor.StatusWarn:
			warn++
		case doctor.StatusFail:
			failed++
		}
	}
	printField(writer, "readiness", fmt.Sprintf("%d%% (%.1f / %.1f weight; %d pass, %d warn, %d fail)",
		report.Readiness, report.Score, report.Weight, pass, warn, failed))
	fmt.Fprintln(writer, "gates:")
	for _, gate := range report.Gates {
		state := "OPEN"
		if !gate.Ready {
			state = "BLOCKED (" + strings.Join(gate.Blockers, ", ") + ")"
		}
		fmt.Fprintf(writer, "  %-36s %s\n", gate.Label, state)
	}
	fmt.Fprintln(writer, "checks:")
	for _, check := range report.Checks {
		fmt.Fprintf(writer, "  %-4s %-18s %s\n", check.Status, check.ID, check.Detail)
		if check.Status != doctor.StatusPass {
			for _, line := range check.Evidence {
				fmt.Fprintf(writer, "         %s\n", line)
			}
		}
	}
	fmt.Fprintln(writer, "blockers:")
	if len(report.Blockers) == 0 {
		fmt.Fprintln(writer, "  (none)")
	}
	for _, blocker := range report.Blockers {
		fmt.Fprintf(writer, "  - [%s] %s (%s): %s\n", blocker.Gate, blocker.ID, blocker.Title, blocker.Detail)
		if blocker.Workaround != "" {
			fmt.Fprintf(writer, "    interim: %s\n", blocker.Workaround)
		}
	}
	fmt.Fprintln(writer, "warnings:")
	if len(report.Warnings) == 0 {
		fmt.Fprintln(writer, "  (none)")
	}
	for _, warning := range report.Warnings {
		fmt.Fprintf(writer, "  - [%s] %s (%s): %s\n", warning.Gate, warning.ID, warning.Title, warning.Detail)
		if warning.Workaround != "" {
			fmt.Fprintf(writer, "    interim: %s\n", warning.Workaround)
		}
	}
	fmt.Fprintln(writer, "inventory:")
	printDoctorInventory(writer, report.Inventory)
	printField(writer, "RESULT", report.Result)
	if report.Result != doctor.ResultReady {
		fmt.Fprintln(writer, "note: exit code 1 while blockers remain; the report above is complete and the gates show what is safe now.")
	}
}

func printDoctorInventory(writer io.Writer, inventory doctor.Inventory) {
	sessions := inventory.Sessions
	fmt.Fprintf(writer, "  sessions:  %d journal(s): %d top-level, %d subagent; %d events; %s; verified=%d; torn=%d; corrupt=%d",
		sessions.Total, sessions.TopLevel, sessions.Subagents, sessions.Events, humanBytesForCLI(sessions.Bytes),
		sessions.Verified, sessions.Torn, sessions.Corrupt)
	if len(sessions.Projects) > 0 {
		fmt.Fprintf(writer, "; project key(s): %s", strings.Join(sessions.Projects, ", "))
	}
	fmt.Fprintln(writer)
	for _, top := range sessions.TopLevelSessions {
		fmt.Fprintf(writer, "             top-level %s: %d events, %s, %d tool call(s), %d non-native, lin-safe=%t, title %q\n",
			top.ID, top.Events, humanBytesForCLI(top.Bytes), top.ToolCalls, top.NonNativeCalls, top.LinSafe, top.Title)
	}
	if inventory.Memory != nil {
		memory := inventory.Memory
		if memory.Inspected {
			fmt.Fprintf(writer, "  memory:    %s: %s — %d active (%d total); FTS rows=%d; edges=%d; entities=%d; boards=%d; unsupported write types=%d\n",
				memory.Location, memory.Path, memory.Active, memory.Total, memory.FTSRows, memory.Edges, memory.Entities, memory.Boards, memory.UnsupportedCount)
		} else {
			fmt.Fprintf(writer, "  memory:    %s: %s (%s)\n", memory.Location, memory.Path, firstNonEmpty(memory.Error, "not inspected"))
		}
	}
	schedules := inventory.Schedules
	fmt.Fprintf(writer, "  schedules: %d task(s): %d active, %d ended", schedules.Total, schedules.Active, schedules.Ended)
	if schedules.Present {
		fmt.Fprintf(writer, " (%s)", schedules.Path)
	}
	fmt.Fprintln(writer)
	for _, task := range schedules.ActiveTasks {
		fmt.Fprintf(writer, "             active %s | %s | target %s | next %s | last %s\n",
			task.ID, task.Title, task.TargetSession, task.ScheduledAt, task.LastDeliveredAt)
	}
	tools := inventory.Tools
	fmt.Fprintf(writer, "  tools:     %d recorded call(s): %d native (%.1f%%), %d non-native; top-level non-native=%d; lin-safe top-level=%s\n",
		tools.TotalCalls, tools.NativeCalls, tools.NativeCoveragePct, tools.NonNativeCalls, tools.TopLevelNonNativeCalls, strings.Join(tools.LinSafeTopLevel, ", "))
	if len(tools.NonNativeGroups) > 0 {
		parts := make([]string, 0, len(tools.NonNativeGroups))
		for _, group := range tools.NonNativeGroups {
			parts = append(parts, fmt.Sprintf("%s=%d", group.Group, group.Calls))
		}
		fmt.Fprintf(writer, "             non-native groups: %s\n", strings.Join(parts, ", "))
	}
	if tools.LastRequestHeader != nil {
		fmt.Fprintf(writer, "             latest request/header: %d tools, schema ~%d B, provider %s, model %s\n",
			tools.LastRequestHeader.ToolCount, tools.LastRequestHeader.SchemaBytes, tools.LastRequestHeader.Provider, tools.LastRequestHeader.Model)
	}
	config := inventory.Config
	profileParts := make([]string, 0, len(config.Profiles))
	for _, profile := range config.Profiles {
		line := fmt.Sprintf("%s(bundles=%d, external-file-deps=%d)", profile.Name, len(profile.Bundles), len(profile.ExternalFileDeps))
		profileParts = append(profileParts, line)
	}
	fmt.Fprintf(writer, "  config:    AGENTS.md=%t (%s); profiles: %s\n", config.AgentsPresent, humanBytesForCLI(config.AgentsBytes), firstNonEmpty(strings.Join(profileParts, ", "), "none"))
	credentials := inventory.Credentials
	fmt.Fprintf(writer, "  credentials: file=%t (%d record(s), refs: %s); DEEPSEEK_API_KEY env=%t\n",
		credentials.Present, credentials.Records, firstNonEmpty(strings.Join(credentials.Refs, ", "), "none"), credentials.EnvKeySet)
	local := inventory.LocalRuntime
	modelParts := make([]string, 0, len(local.Models))
	for _, model := range local.Models {
		modelParts = append(modelParts, model.Name+"="+model.Status)
	}
	runtimeParts := make([]string, 0, len(local.Runtimes))
	for _, runtime := range local.Runtimes {
		runtimeParts = append(runtimeParts, runtime.Variant+"="+runtime.Status)
	}
	gpuText := "not detected"
	if local.GPU.Detected {
		gpuText = local.GPU.Name + " (" + local.GPU.Memory + ")"
	}
	fmt.Fprintf(writer, "  local:     cache=%s present=%t (%s); models: %s; runtimes: %s; GPU: %s; latest: %s\n",
		local.CacheRoot, local.Present, humanBytesForCLI(local.CacheBytes), firstNonEmpty(strings.Join(modelParts, ", "), "none"),
		firstNonEmpty(strings.Join(runtimeParts, ", "), "none"), gpuText, latestSummaryForCLI(local.Latest))
	fmt.Fprintf(writer, "  live port: %s listening=%t\n", inventory.LivePort.Address, inventory.LivePort.Listening)
	workspaces := inventory.WorkspaceRegistry
	fmt.Fprintf(writer, "  workspace: %d workspace(s), %d session ref(s), %d on disk, %d missing\n",
		workspaces.Workspaces, workspaces.SessionRefs, workspaces.OnDisk, workspaces.Missing)
}

func humanBytesForCLI(bytes int64) string {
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

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

func latestSummaryForCLI(latest *doctor.LatestRun) string {
	if latest == nil {
		return "none"
	}
	return fmt.Sprintf("pid %d at %s (ctx %d; process not probed)", latest.PID, latest.BaseURL, latest.CtxSize)
}
