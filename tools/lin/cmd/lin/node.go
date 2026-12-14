package main

import (
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/linhome/lin/internal/node"
)

const nodeUsage = `lin node — signed distributed-line prototype (file transport, two or more bearers)

commands:
  init        create a node key; with --line, found a line and publish genesis
  status      show the local replicated view (read-only; no sync, no writes)
  sync        pull shared logs, verify/merge, detect forks, publish own log
  claim       acquire the active-writer lease (or take over after expiry/release)
  checkpoint  seal the v4 journal state under the active lease (--home read-only)
  release     release this node's lease so a successor can claim immediately

The shared directory is the file transport (a plain directory, a Syncthing
folder, a WebDAV mount or a git checkout); each node publishes
logs/<node>.ndjson and nodes/<node>.json there. The node directory holds the
private node.key and must never be shared. An explicit --shared overrides the
configured transport and becomes the node's transport for later commands. One
line, many bearers; the model, threat model and roadmap are in
docs/DISTRIBUTED-LINE.md.

exit codes: 0 ok, 2 usage/invalid input, 3 data/fork/fault, 4 safety refusal
`

const nodeInitUsage = `usage: lin node init --dir <node-dir> --name <label> --shared <dir> [--line <name>] [options]

Creates an Ed25519 node key (node.key, mode 0600) and node.json in <node-dir>,
and publishes the public descriptor to <shared>/nodes/<node-id>.json. Without
--line this node is a joiner: it waits for genesis and joins on "lin node sync"
once the founder authorizes it.

founder options (require --line):
  --line <name>             found a new line with this name and sign genesis
  --authorize <id|path>     authorize another node (repeatable): a node id looked
                            up in <shared>/nodes/<id>.json, or a path to its
                            node.json/public descriptor
  --initial-active <id>     node that may claim epoch 1 (default: this node)
  --ttl <duration>          default lease TTL and initial grace (default 30s)
  --commitment <text>       founding commitment recorded in genesis (repeatable)
  --json                    machine-readable result

A shared directory carries one line; founding refuses a shared directory that
already holds event logs. The node directory and the shared directory must not
overlap, and neither may overlap a live DSH home.
`

const nodeStatusUsage = `usage: lin node status --dir <node-dir> [--json]

Read-only local view: line, genesis, policy and commitments, lease, checkpoint
heads, forks and faults. It does not contact the shared directory and writes no
file. exit 0 healthy or uninitialized; 3 forked/faulted (the view is still
printed); 4 this node is not authorized by the line it holds.
`

const nodeSyncUsage = `usage: lin node sync --dir <node-dir> [--shared <dir>] [--json]

Pull every author log from the shared directory, verify signatures, hash chains
and journal snapshots, merge append-only per-author logs, detect forks/faults,
write local replicas, and publish this node's own log and descriptor. An
explicit --shared overrides the configured transport and is remembered for
later commands. exit 0 healthy; 3 fork/fault or corrupt/missing data; 4 this
node is not authorized by genesis.
`

const nodeClaimUsage = `usage: lin node claim --dir <node-dir> [--shared <dir>] [--ttl <duration>] [--json]

Pull and verify, then acquire the active-writer lease. Claims epoch 1 as
initial_active (or as any authorized node after the initial grace period), or
epoch N+1 after lease N expires or is released. Refuses while another node's
lease is active. If this node already holds the unexpired lease it reports
ALREADY ACTIVE and appends nothing. --ttl overrides the genesis lease default.
`

const nodeCheckpointUsage = `usage: lin node checkpoint --dir <node-dir> --home <journal-home> [--shared <dir>] [--note <text>] [--json]

Seal the v4 session journals under <journal-home>/sessions under this node's
active lease. The home is read-only: every session.v4.jsonl.zstd is decoded and
recorded by relative path, size, container SHA-256, event count, last seq and
event-sequence SHA-256; the aggregate digest commits to the sorted file list.
Refuses if this node is not the active writer, the lease expired, any journal
is torn/corrupt, or the line view is forked/faulted.
`

const nodeReleaseUsage = `usage: lin node release --dir <node-dir> [--shared <dir>] [--reason <text>] [--json]

Voluntarily release this node's active lease; a successor may claim the next
epoch immediately without waiting for the TTL. Only the lease holder may release.
`

func runNode(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, nodeUsage)
		return exitUsage
	}
	if wantsHelp(args[:1]) {
		fmt.Fprint(stdout, nodeUsage)
		return exitOK
	}
	switch args[0] {
	case "help", "--help", "-h":
		fmt.Fprint(stdout, nodeUsage)
		return exitOK
	case "init":
		return runNodeInit(args[1:], stdout, stderr)
	case "status":
		return runNodeStatus(args[1:], stdout, stderr)
	case "sync":
		return runNodeSync(args[1:], stdout, stderr)
	case "claim":
		return runNodeClaim(args[1:], stdout, stderr)
	case "checkpoint":
		return runNodeCheckpoint(args[1:], stdout, stderr)
	case "release":
		return runNodeRelease(args[1:], stdout, stderr)
	default:
		fmt.Fprintf(stderr, "lin node: unknown command %q\n\n%s", args[0], nodeUsage)
		return exitUsage
	}
}

func nodeFail(stderr io.Writer, err error) int {
	code := classifyExitCode(err)
	fmt.Fprintf(stderr, "lin node: %v\n", err)
	return code
}

func nodeRequire(flags *parsedFlags, name string) (string, error) {
	value := strings.TrimSpace(flags.values[name])
	if value == "" {
		return "", usagef("node: missing required option --%s", name)
	}
	return value, nil
}

func nodeParseTTL(flags *parsedFlags) (time.Duration, error) {
	raw := strings.TrimSpace(flags.values["ttl"])
	if raw == "" {
		return 0, nil
	}
	duration, err := time.ParseDuration(raw)
	if err != nil || duration <= 0 {
		return 0, usagef("node: --ttl must be a positive duration such as 30s or 5m (got %q)", raw)
	}
	return duration, nil
}

func nodeWriteJSON(stdout, stderr io.Writer, value any) int {
	if code := writeJSON(stdout, stderr, value); code != exitOK {
		return code
	}
	return exitOK
}

func runNodeInit(args []string, stdout, stderr io.Writer) int {
	if wantsHelp(args) {
		fmt.Fprint(stdout, nodeInitUsage)
		return exitOK
	}
	flags, err := parseFlags(args, map[string]flagSpec{
		"dir":            {kind: flagValue},
		"name":           {kind: flagValue},
		"shared":         {kind: flagValue},
		"line":           {kind: flagValue},
		"authorize":      {kind: flagValue},
		"initial-active": {kind: flagValue},
		"ttl":            {kind: flagValue},
		"commitment":     {kind: flagValue},
		"json":           {kind: flagBool},
	})
	if err != nil {
		return nodeFail(stderr, err)
	}
	if len(flags.positional) != 0 {
		return nodeFail(stderr, usagef("node init takes no positional arguments (got %q)", strings.Join(flags.positional, " ")))
	}
	dir, err := nodeRequire(flags, "dir")
	if err != nil {
		return nodeFail(stderr, err)
	}
	name, err := nodeRequire(flags, "name")
	if err != nil {
		return nodeFail(stderr, err)
	}
	shared, err := nodeRequire(flags, "shared")
	if err != nil {
		return nodeFail(stderr, err)
	}
	ttl, err := nodeParseTTL(flags)
	if err != nil {
		return nodeFail(stderr, err)
	}
	result, err := node.Init(node.InitOptions{
		Dir:           dir,
		Name:          name,
		Shared:        shared,
		LineName:      flags.values["line"],
		Authorize:     flags.multi["authorize"],
		InitialActive: flags.values["initial-active"],
		TTL:           ttl,
		Commitments:   flags.multi["commitment"],
	})
	if err != nil {
		return nodeFail(stderr, err)
	}
	if flags.bools["json"] {
		return nodeWriteJSON(stdout, stderr, result)
	}
	fmt.Fprintln(stdout, "lin node init")
	printField(stdout, "node", fmt.Sprintf("%s (%s)", result.Node.ID, result.Node.Name))
	printField(stdout, "node-dir", result.Node.Dir)
	printField(stdout, "shared", result.Shared)
	if result.Founder {
		printField(stdout, "founder", "yes")
		printField(stdout, "line", result.Line)
		printField(stdout, "line-name", result.LineName)
		printField(stdout, "genesis-event", result.Genesis)
		printField(stdout, "RESULT", "LINE FOUNDED")
	} else {
		printField(stdout, "founder", "no (joiner)")
		printField(stdout, "RESULT", "NODE KEY CREATED")
	}
	if result.Hint != "" {
		printField(stdout, "next", result.Hint)
	}
	return exitOK
}

func runNodeStatus(args []string, stdout, stderr io.Writer) int {
	if wantsHelp(args) {
		fmt.Fprint(stdout, nodeStatusUsage)
		return exitOK
	}
	flags, err := parseFlags(args, map[string]flagSpec{
		"dir":  {kind: flagValue},
		"json": {kind: flagBool},
	})
	if err != nil {
		return nodeFail(stderr, err)
	}
	if len(flags.positional) != 0 {
		return nodeFail(stderr, usagef("node status takes no positional arguments (got %q)", strings.Join(flags.positional, " ")))
	}
	dir, err := nodeRequire(flags, "dir")
	if err != nil {
		return nodeFail(stderr, err)
	}
	status, err := node.StatusOf(node.StatusOptions{Dir: dir})
	if err != nil {
		return nodeFail(stderr, err)
	}
	if flags.bools["json"] {
		if code := nodeWriteJSON(stdout, stderr, status); code != exitOK {
			return code
		}
	} else {
		fmt.Fprintln(stdout, "lin node status — local replicated view (read-only)")
		printNodeStatusDetails(stdout, status)
	}
	switch {
	case status.Health == "forked" || status.Health == "faulted":
		return exitVerification
	case status.Line != "" && !status.Authorized:
		return exitRefusal
	default:
		return exitOK
	}
}

func runNodeSync(args []string, stdout, stderr io.Writer) int {
	if wantsHelp(args) {
		fmt.Fprint(stdout, nodeSyncUsage)
		return exitOK
	}
	flags, err := parseFlags(args, map[string]flagSpec{
		"dir":    {kind: flagValue},
		"shared": {kind: flagValue},
		"json":   {kind: flagBool},
	})
	if err != nil {
		return nodeFail(stderr, err)
	}
	if len(flags.positional) != 0 {
		return nodeFail(stderr, usagef("node sync takes no positional arguments (got %q)", strings.Join(flags.positional, " ")))
	}
	dir, err := nodeRequire(flags, "dir")
	if err != nil {
		return nodeFail(stderr, err)
	}
	result, syncErr := node.Sync(node.SyncOptions{Dir: dir, Shared: flags.values["shared"]})
	if result != nil {
		if flags.bools["json"] {
			if code := nodeWriteJSON(stdout, stderr, result); code != exitOK {
				return code
			}
		} else {
			printNodeSyncResult(stdout, result)
		}
	}
	if syncErr != nil {
		return nodeFail(stderr, syncErr)
	}
	return exitOK
}

func runNodeClaim(args []string, stdout, stderr io.Writer) int {
	if wantsHelp(args) {
		fmt.Fprint(stdout, nodeClaimUsage)
		return exitOK
	}
	flags, err := parseFlags(args, map[string]flagSpec{
		"dir":    {kind: flagValue},
		"shared": {kind: flagValue},
		"ttl":    {kind: flagValue},
		"json":   {kind: flagBool},
	})
	if err != nil {
		return nodeFail(stderr, err)
	}
	if len(flags.positional) != 0 {
		return nodeFail(stderr, usagef("node claim takes no positional arguments (got %q)", strings.Join(flags.positional, " ")))
	}
	dir, err := nodeRequire(flags, "dir")
	if err != nil {
		return nodeFail(stderr, err)
	}
	ttl, err := nodeParseTTL(flags)
	if err != nil {
		return nodeFail(stderr, err)
	}
	result, err := node.Claim(node.ClaimOptions{Dir: dir, Shared: flags.values["shared"], TTL: ttl})
	if err != nil {
		return nodeFail(stderr, err)
	}
	if flags.bools["json"] {
		return nodeWriteJSON(stdout, stderr, result)
	}
	fmt.Fprintln(stdout, "lin node claim")
	printField(stdout, "node", fmt.Sprintf("%s (%s)", result.Status.Node.ID, result.Status.Node.Name))
	if result.AlreadyActive {
		printField(stdout, "result", "ALREADY ACTIVE (no event appended)")
	} else {
		printField(stdout, "result", "CLAIMED")
		printField(stdout, "event", result.Event)
	}
	printNodeLease(stdout, result.Lease, result.Status.Now)
	printField(stdout, "health", result.Status.Health)
	if result.Status.Hint != "" {
		printField(stdout, "next", result.Status.Hint)
	}
	return exitOK
}

func runNodeCheckpoint(args []string, stdout, stderr io.Writer) int {
	if wantsHelp(args) {
		fmt.Fprint(stdout, nodeCheckpointUsage)
		return exitOK
	}
	flags, err := parseFlags(args, map[string]flagSpec{
		"dir":    {kind: flagValue},
		"home":   {kind: flagValue},
		"shared": {kind: flagValue},
		"note":   {kind: flagValue},
		"json":   {kind: flagBool},
	})
	if err != nil {
		return nodeFail(stderr, err)
	}
	if len(flags.positional) != 0 {
		return nodeFail(stderr, usagef("node checkpoint takes no positional arguments (got %q)", strings.Join(flags.positional, " ")))
	}
	dir, err := nodeRequire(flags, "dir")
	if err != nil {
		return nodeFail(stderr, err)
	}
	home, err := nodeRequire(flags, "home")
	if err != nil {
		return nodeFail(stderr, err)
	}
	result, err := node.Checkpoint(node.CheckpointOptions{Dir: dir, Shared: flags.values["shared"], Home: home, Note: flags.values["note"]})
	if err != nil {
		return nodeFail(stderr, err)
	}
	if flags.bools["json"] {
		return nodeWriteJSON(stdout, stderr, result)
	}
	fmt.Fprintln(stdout, "lin node checkpoint")
	printField(stdout, "node", fmt.Sprintf("%s (%s)", result.Status.Node.ID, result.Status.Node.Name))
	printField(stdout, "result", "SEALED")
	printField(stdout, "event", result.Event)
	printNodeCheckpoint(stdout, result.Checkpoint)
	printNodeLease(stdout, result.Status.Lease, result.Status.Now)
	printField(stdout, "health", result.Status.Health)
	return exitOK
}

func runNodeRelease(args []string, stdout, stderr io.Writer) int {
	if wantsHelp(args) {
		fmt.Fprint(stdout, nodeReleaseUsage)
		return exitOK
	}
	flags, err := parseFlags(args, map[string]flagSpec{
		"dir":    {kind: flagValue},
		"shared": {kind: flagValue},
		"reason": {kind: flagValue},
		"json":   {kind: flagBool},
	})
	if err != nil {
		return nodeFail(stderr, err)
	}
	if len(flags.positional) != 0 {
		return nodeFail(stderr, usagef("node release takes no positional arguments (got %q)", strings.Join(flags.positional, " ")))
	}
	dir, err := nodeRequire(flags, "dir")
	if err != nil {
		return nodeFail(stderr, err)
	}
	result, err := node.Release(node.ReleaseOptions{Dir: dir, Shared: flags.values["shared"], Reason: flags.values["reason"]})
	if err != nil {
		return nodeFail(stderr, err)
	}
	if flags.bools["json"] {
		return nodeWriteJSON(stdout, stderr, result)
	}
	fmt.Fprintln(stdout, "lin node release")
	printField(stdout, "node", fmt.Sprintf("%s (%s)", result.Status.Node.ID, result.Status.Node.Name))
	if result.Already {
		printField(stdout, "result", "ALREADY RELEASED (no event appended)")
	} else {
		printField(stdout, "result", "RELEASED")
		printField(stdout, "event", result.Event)
	}
	printNodeLease(stdout, result.Lease, result.Status.Now)
	if result.Status.Hint != "" {
		printField(stdout, "next", result.Status.Hint)
	}
	return exitOK
}

func printNodeStatusDetails(writer io.Writer, status *node.Status) {
	printField(writer, "node", fmt.Sprintf("%s (%s)", status.Node.ID, status.Node.Name))
	if status.Node.Dir != "" {
		printField(writer, "node-dir", status.Node.Dir)
	}
	if status.Shared != "" {
		printField(writer, "shared", status.Shared)
	}
	printField(writer, "health", strings.ToUpper(status.Health))
	if status.Line == "" {
		if status.Hint != "" {
			printField(writer, "next", status.Hint)
		}
		return
	}
	printField(writer, "line", fmt.Sprintf("%s (%s)", status.Line, status.LineName))
	printField(writer, "genesis", fmt.Sprintf("%s (founded %s)", status.Genesis, node.FormatTime(status.GenesisTs)))
	printField(writer, "initial-active", status.InitialActive)
	if status.Policy != nil {
		printField(writer, "policy", fmt.Sprintf("lease-ttl=%dms initial-grace=%dms", status.Policy.LeaseTTLMs, status.Policy.InitialGraceMs))
	}
	printField(writer, "authorized", boolText(status.Authorized))
	printField(writer, "events", fmt.Sprintf("%d from %d author(s): %s", status.Events, len(status.Authors), strings.Join(status.Authors, ", ")))
	printNodeLease(writer, status.Lease, status.Now)
	printNodeHeads(writer, status)
	printNodeForks(writer, status)
	printNodeFaults(writer, status)
	if len(status.Commitments) > 0 {
		printField(writer, "commitments", strconv.Itoa(len(status.Commitments)))
		for _, commitment := range status.Commitments {
			fmt.Fprintf(writer, "  - %s\n", commitment)
		}
	}
	if status.Hint != "" {
		printField(writer, "next", status.Hint)
	}
}

func boolText(value bool) string {
	if value {
		return "yes"
	}
	return "no"
}

func printNodeLease(writer io.Writer, lease *node.LeaseView, now int64) {
	if lease == nil {
		printField(writer, "lease", "none")
		return
	}
	state := "active"
	switch {
	case lease.Released:
		state = "released at " + node.FormatTime(lease.ReleasedAt)
	case lease.Expired:
		state = "expired at " + node.FormatTime(lease.ExpiresAt)
	case now < lease.ClaimedAt:
		state = "not started until " + node.FormatTime(lease.ClaimedAt)
	}
	remaining := ""
	if lease.Active && lease.ExpiresAt > now {
		remaining = fmt.Sprintf(" (%dms left)", lease.ExpiresAt-now)
	}
	printField(writer, "lease", fmt.Sprintf("epoch %d, holder %s (%s), %s, claimed %s, expires %s%s",
		lease.Epoch, lease.HolderName, lease.Holder, state, node.FormatTime(lease.ClaimedAt), node.FormatTime(lease.ExpiresAt), remaining))
}

func printNodeHeads(writer io.Writer, status *node.Status) {
	if len(status.Heads) == 0 {
		printField(writer, "checkpoint-head", "none")
		return
	}
	for index, head := range status.Heads {
		extra := ""
		if head.Note != "" {
			extra = fmt.Sprintf(" note=%q", head.Note)
		}
		line := fmt.Sprintf("%s epoch %d by %s, %d file(s), %d event(s), %d bytes, journal-digest %s%s",
			head.Event, head.Epoch, head.Author, head.JournalFiles, head.JournalEvents, head.JournalBytes, head.JournalDigest, extra)
		if index == 0 {
			printField(writer, "checkpoint-head", line)
		} else {
			fmt.Fprintf(writer, "%-24s %s\n", "", line)
		}
	}
}

func printNodeCheckpoint(writer io.Writer, checkpoint *node.CheckpointView) {
	printField(writer, "checkpoint", checkpoint.Event)
	printField(writer, "journal-digest", checkpoint.JournalDigest)
	printField(writer, "journal", fmt.Sprintf("%d file(s), %d event(s), %d bytes", checkpoint.JournalFiles, checkpoint.JournalEvents, checkpoint.JournalBytes))
	if checkpoint.Prev != "" {
		printField(writer, "prev-checkpoint", checkpoint.Prev)
	} else {
		printField(writer, "prev-checkpoint", "<root>")
	}
}

func printNodeForks(writer io.Writer, status *node.Status) {
	printField(writer, "forks", strconv.Itoa(len(status.Forks)))
	for _, fork := range status.Forks {
		fmt.Fprintf(writer, "  %s  kind=%s  %s\n", fork.ID, fork.Kind, fork.Detail)
		for _, branch := range fork.Branches {
			preferred := ""
			if fork.Preferred == branch.Event {
				preferred = "  (preferred hint; not truth)"
			}
			fmt.Fprintf(writer, "    branch %s  author=%s (%s)  epoch=%d  ts=%s  journal=%s%s\n",
				branch.Event, branch.AuthorName, branch.Author, branch.Epoch, node.FormatTime(branch.Ts), branch.JournalDigest, preferred)
		}
	}
}

func printNodeFaults(writer io.Writer, status *node.Status) {
	printField(writer, "faults", strconv.Itoa(len(status.Faults)))
	for _, fault := range status.Faults {
		fmt.Fprintf(writer, "  %s  kind=%s  event=%s  author=%s  %s\n", fault.ID, fault.Kind, fault.Event, fault.Author, fault.Detail)
	}
}

func printNodeSyncResult(writer io.Writer, result *node.SyncResult) {
	fmt.Fprintln(writer, "lin node sync — file transport")
	status := result.Status
	printField(writer, "node", fmt.Sprintf("%s (%s)", status.Node.ID, status.Node.Name))
	printField(writer, "shared", result.Status.Shared)
	printField(writer, "shared-logs", fmt.Sprintf("%d event(s)", result.SharedEvents))
	pulled := "none"
	if len(result.Pulled) > 0 {
		pulled = fmt.Sprintf("%d new event(s) from %s", result.NewEvents, strings.Join(result.Pulled, ", "))
	}
	printField(writer, "pulled", pulled)
	if len(result.PeerBehind) > 0 {
		printField(writer, "peer-behind", strings.Join(result.PeerBehind, ", ")+" (local replica kept; peer storage is behind)")
	}
	if len(result.Mirrored) > 0 {
		printField(writer, "mirrored", strings.Join(result.Mirrored, ", ")+" (verified peer log republished to repair or seed the transport)")
	}
	printField(writer, "published", boolText(result.Published))
	printNodeStatusDetails(writer, status)
}
