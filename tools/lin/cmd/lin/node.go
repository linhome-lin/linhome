package main

import (
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/linhome/lin/internal/node"
)

const nodeUsage = `lin node — distributed-line prototype (file transport, two or more bearers)

commands:
  init        create a node key; with --line, found a line and publish genesis
  status      show the local replicated view (read-only; no sync, no writes)
  sync        pull shared logs, verify/merge, detect forks, publish own log
  claim       acquire the active-writer lease (or take over after expiry/release)
  checkpoint  seal the v4 journal state under the active lease (--home read-only);
              --replicate also encrypts and publishes the home content bundle
  release     release this node's lease so a successor can claim immediately
  content     list, verify and restore encrypted content from signed checkpoints
  key         back up the node key as threshold shares and restore a node from them

The shared directory is the file transport (a plain directory, a Syncthing
folder, a WebDAV mount or a git checkout); each node publishes
logs/<node>.ndjson and nodes/<node>.json there. The node directory holds the
private node.key and must never be shared. An explicit --shared overrides the
configured transport and becomes the node's transport for later commands. One
line, many bearers; the model, threat model and roadmap are in
docs/DISTRIBUTED-LINE.md; M17 Stage 1 (content replication and key recovery) is
in docs/M17-STAGE1.md.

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

const nodeCheckpointUsage = `usage: lin node checkpoint --dir <node-dir> --home <journal-home> [--replicate] [--memory-db <path>] [--no-workspace] [--shared <dir>] [--note <text>] [--json]

Seal the v4 session journals under <journal-home>/sessions under this node's
active lease. The home is read-only: every session.v4.jsonl.zstd is decoded and
recorded by relative path, size, container SHA-256, event count, last seq and
event-sequence SHA-256; the aggregate digest commits to the sorted file list.
Refuses if this node is not the active writer, the lease expired, any journal
is torn/corrupt, or the line view is forked/faulted.

With --replicate, also builds one encrypted content bundle from the home and
binds it into the signed checkpoint (content ref: bundle SHA-256, manifest hash,
journal digest). The bundle contains the v4 journals, a consistent SQLite copy
of the living-memory store (VACUUM INTO), AGENTS.md, workspace files (unless
--no-workspace) and public key metadata. Content is encrypted with AES-256-GCM
under a fresh per-bundle key wrapped to each authorized node's X25519 key; no
key, private key or plaintext home data enters the shared transport.

--memory-db names the living-memory store explicitly (default: <home>/memory.sqlite3,
then <home>/dsh-living-memory/memory.sqlite3). The store is copied to a temp dir
and VACUUM INTO produces one consistent file; the source is only read as bytes.
`

const nodeContentUsage = `lin node content — encrypted home content bound to signed checkpoints

commands:
  list     --dir <node-dir> [--shared <dir>] [--json]
           read-only: valid checkpoints carrying content, cache/transport presence
  verify   --dir <node-dir> --home <home> [--checkpoint <event>] [--bundle <sha>] [--shared <dir>] [--json]
           read-only: decrypt the sealed bundle for a checkpoint and compare every
           sealed file and the recomputed journal snapshot with <home>
  restore  --dir <node-dir> --out <home> [--checkpoint <event>] [--bundle <sha>]
           [--shared <dir>] [--replace] [--json]
           verify the bundle and rebuild a working home; a non-empty target needs
           --replace, which preserves the old home as a sibling backup

On a forked line there is no default checkpoint: pass --checkpoint <event> (one
of the heads reported by "lin node status"/"content list") to choose a branch
explicitly. Content restore never merges branches or overwrites a non-empty home
without --replace.
`

const nodeKeyUsage = `lin node key — threshold backup and recovery of the node key

commands:
  backup   --dir <node-dir> --out <dir> [--shares N] [--threshold K] [--json]
           split the Ed25519 node seed with Shamir secret sharing over GF(256);
           writes N share files (threshold K, default 2-of-3) + a public manifest.
           --out must be empty/absent and must not overlap the node directory,
           the shared transport or a live home (shares are secrets).
  restore  --dir <new-node-dir> --share <file> [--share <file>...] [--shared <dir>] [--json]
           reconstruct the node seed from at least threshold shares, verify it
           against the node id/public keys, and recreate node.key + node.json.
           The recovered node sets adopt_own_log so its next sync may adopt its
           verified signed own log from the transport (ordinary nodes never do).

This is a Stage 1 lab procedure: shares are not passphrase-encrypted and there
is no root/line key, revocation or HSM. Any K shares equal the node key (which
also derives its content-decryption key). Keep shares separate; never put them
in the shared transport or beside node.key.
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
	case "content":
		return runNodeContent(args[1:], stdout, stderr)
	case "key":
		return runNodeKey(args[1:], stdout, stderr)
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
		"dir":          {kind: flagValue},
		"home":         {kind: flagValue},
		"shared":       {kind: flagValue},
		"note":         {kind: flagValue},
		"replicate":    {kind: flagBool},
		"memory-db":    {kind: flagValue},
		"no-workspace": {kind: flagBool},
		"json":         {kind: flagBool},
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
	result, err := node.Checkpoint(node.CheckpointOptions{
		Dir:         dir,
		Shared:      flags.values["shared"],
		Home:        home,
		Note:        flags.values["note"],
		Replicate:   flags.bools["replicate"],
		MemoryDB:    flags.values["memory-db"],
		NoWorkspace: flags.bools["no-workspace"],
	})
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
		if head.Content != nil {
			extra += fmt.Sprintf(" content-bundle=%s", head.Content.BundleSha256)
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
	if checkpoint.Content != nil {
		printField(writer, "content-bundle", checkpoint.Content.BundleSha256)
		printField(writer, "content-manifest", fmt.Sprintf("%s (%d file(s), %d bytes, memory=%s, workspace=%s)",
			checkpoint.Content.ManifestSha256, checkpoint.Content.FileCount, checkpoint.Content.TotalBytes,
			boolText(checkpoint.Content.MemoryIncluded), boolText(checkpoint.Content.WorkspaceIncluded)))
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
			content := ""
			if branch.Content != nil {
				content = "  content=" + branch.Content.BundleSha256
			}
			fmt.Fprintf(writer, "    branch %s  author=%s (%s)  epoch=%d  ts=%s  journal=%s%s%s\n",
				branch.Event, branch.AuthorName, branch.Author, branch.Epoch, node.FormatTime(branch.Ts), branch.JournalDigest, content, preferred)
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
	if result.AdoptedOwnEvents > 0 {
		printField(writer, "adopted-own-log", fmt.Sprintf("%d event(s) adopted from the transport after key recovery", result.AdoptedOwnEvents))
	}
	if len(result.PulledContent) > 0 {
		printField(writer, "content-pulled", strings.Join(result.PulledContent, ", ")+" (verified bundles cached locally)")
	}
	if len(result.MirroredContent) > 0 {
		printField(writer, "content-mirrored", strings.Join(result.MirroredContent, ", ")+" (verified bundles republished to the transport)")
	}
	if len(result.MissingContent) > 0 {
		printField(writer, "content-missing", strings.Join(result.MissingContent, ", ")+" (referenced by a signed checkpoint but unavailable)")
	}
	printField(writer, "published", boolText(result.Published))
	printNodeStatusDetails(writer, status)
}

func runNodeContent(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, nodeContentUsage)
		return exitUsage
	}
	if wantsHelp(args[:1]) {
		fmt.Fprint(stdout, nodeContentUsage)
		return exitOK
	}
	switch args[0] {
	case "help", "--help", "-h":
		fmt.Fprint(stdout, nodeContentUsage)
		return exitOK
	case "list":
		return runNodeContentList(args[1:], stdout, stderr)
	case "verify":
		return runNodeContentVerify(args[1:], stdout, stderr)
	case "restore":
		return runNodeContentRestore(args[1:], stdout, stderr)
	default:
		fmt.Fprintf(stderr, "lin node content: unknown command %q\n\n%s", args[0], nodeContentUsage)
		return exitUsage
	}
}

func runNodeContentList(args []string, stdout, stderr io.Writer) int {
	if wantsHelp(args) {
		fmt.Fprint(stdout, nodeContentUsage)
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
		return nodeFail(stderr, usagef("node content list takes no positional arguments (got %q)", strings.Join(flags.positional, " ")))
	}
	dir, err := nodeRequire(flags, "dir")
	if err != nil {
		return nodeFail(stderr, err)
	}
	result, err := node.ListContent(node.ContentListOptions{Dir: dir, Shared: flags.values["shared"]})
	if err != nil {
		return nodeFail(stderr, err)
	}
	if flags.bools["json"] {
		return nodeWriteJSON(stdout, stderr, result)
	}
	fmt.Fprintln(stdout, "lin node content list — valid checkpoints carrying encrypted content (read-only)")
	printField(stdout, "node", fmt.Sprintf("%s (%s)", result.Node.ID, result.Node.Name))
	if result.Shared != "" {
		printField(stdout, "shared", result.Shared)
	}
	if result.Line == "" {
		printField(stdout, "line", "<uninitialized>")
	} else {
		printField(stdout, "line", result.Line)
	}
	printField(stdout, "health", strings.ToUpper(result.Health))
	if len(result.Entries) == 0 {
		printField(stdout, "content-checkpoints", "none (run \"lin node checkpoint --replicate\" on the active writer)")
		return exitOK
	}
	for index, entry := range result.Entries {
		role := "lineage"
		if entry.Head {
			role = "HEAD"
		}
		fmt.Fprintf(stdout, "  [%d] %s %s epoch %d by %s (%s)  ts=%s\n", index+1, role, entry.Checkpoint, entry.Epoch, entry.AuthorName, entry.Author, node.FormatTime(entry.Ts))
		if entry.Prev != "" {
			fmt.Fprintf(stdout, "      prev=%s\n", entry.Prev)
		}
		fmt.Fprintf(stdout, "      content-bundle=%s\n", entry.Content.BundleSha256)
		fmt.Fprintf(stdout, "      manifest=%s  files=%d  bytes=%d  memory=%s  workspace=%s\n",
			entry.Content.ManifestSha256, entry.Content.FileCount, entry.Content.TotalBytes,
			boolText(entry.Content.MemoryIncluded), boolText(entry.Content.WorkspaceIncluded))
		fmt.Fprintf(stdout, "      journal-digest=%s  local-cached=%s  transport-present=%s\n",
			entry.Content.JournalDigest, boolText(entry.LocalCached), boolText(entry.SharedPresent))
	}
	return exitOK
}

func runNodeContentVerify(args []string, stdout, stderr io.Writer) int {
	if wantsHelp(args) {
		fmt.Fprint(stdout, nodeContentUsage)
		return exitOK
	}
	flags, err := parseFlags(args, map[string]flagSpec{
		"dir":        {kind: flagValue},
		"home":       {kind: flagValue},
		"shared":     {kind: flagValue},
		"checkpoint": {kind: flagValue},
		"bundle":     {kind: flagValue},
		"json":       {kind: flagBool},
	})
	if err != nil {
		return nodeFail(stderr, err)
	}
	if len(flags.positional) != 0 {
		return nodeFail(stderr, usagef("node content verify takes no positional arguments (got %q)", strings.Join(flags.positional, " ")))
	}
	dir, err := nodeRequire(flags, "dir")
	if err != nil {
		return nodeFail(stderr, err)
	}
	home, err := nodeRequire(flags, "home")
	if err != nil {
		return nodeFail(stderr, err)
	}
	result, err := node.VerifyContentHome(node.ContentVerifyOptions{
		Dir:        dir,
		Home:       home,
		Shared:     flags.values["shared"],
		Checkpoint: flags.values["checkpoint"],
		Bundle:     flags.values["bundle"],
	})
	if err != nil {
		return nodeFail(stderr, err)
	}
	if flags.bools["json"] {
		if code := nodeWriteJSON(stdout, stderr, result); code != exitOK {
			return code
		}
	} else {
		fmt.Fprintln(stdout, "lin node content verify — compare a home with a signed checkpoint's content bundle")
		printField(stdout, "node", fmt.Sprintf("%s (%s)", result.Node.ID, result.Node.Name))
		printField(stdout, "home", result.Home)
		printField(stdout, "checkpoint", result.Checkpoint)
		printField(stdout, "content-bundle", result.BundleSha256)
		printField(stdout, "manifest", result.ManifestSha256)
		printField(stdout, "journal-digest", result.JournalDigest)
		printField(stdout, "journal-snapshot", "match="+boolText(result.JournalMatch))
		printField(stdout, "files-checked", strconv.Itoa(result.CheckedFiles))
		if len(result.MissingFiles) > 0 {
			printField(stdout, "missing", strings.Join(result.MissingFiles, ", "))
		}
		if len(result.ExtraFiles) > 0 {
			printField(stdout, "extra-journals", strings.Join(result.ExtraFiles, ", "))
		}
		for _, mismatch := range result.Mismatches {
			fmt.Fprintf(stdout, "  MISMATCH %s: %s", mismatch.Path, mismatch.Reason)
			if mismatch.ExpectedSha256 != "" || mismatch.ActualSha256 != "" {
				fmt.Fprintf(stdout, " (expected %s, got %s)", mismatch.ExpectedSha256, mismatch.ActualSha256)
			}
			fmt.Fprintln(stdout)
		}
		if result.OK {
			printField(stdout, "RESULT", "MATCH (home matches the sealed checkpoint content)")
		} else {
			printField(stdout, "RESULT", "MISMATCH (home differs from the sealed checkpoint content)")
		}
	}
	if !result.OK {
		fmt.Fprintf(stderr, "lin node content verify: home %s does not match checkpoint %s (%d mismatch(es)); restore from the checkpoint or preserve the difference\n", result.Home, result.Checkpoint, len(result.Mismatches))
		return exitVerification
	}
	return exitOK
}

func runNodeContentRestore(args []string, stdout, stderr io.Writer) int {
	if wantsHelp(args) {
		fmt.Fprint(stdout, nodeContentUsage)
		return exitOK
	}
	flags, err := parseFlags(args, map[string]flagSpec{
		"dir":        {kind: flagValue},
		"out":        {kind: flagValue},
		"shared":     {kind: flagValue},
		"checkpoint": {kind: flagValue},
		"bundle":     {kind: flagValue},
		"replace":    {kind: flagBool},
		"json":       {kind: flagBool},
	})
	if err != nil {
		return nodeFail(stderr, err)
	}
	if len(flags.positional) != 0 {
		return nodeFail(stderr, usagef("node content restore takes no positional arguments (got %q)", strings.Join(flags.positional, " ")))
	}
	dir, err := nodeRequire(flags, "dir")
	if err != nil {
		return nodeFail(stderr, err)
	}
	out, err := nodeRequire(flags, "out")
	if err != nil {
		return nodeFail(stderr, err)
	}
	result, err := node.RestoreContent(node.ContentRestoreOptions{
		Dir:        dir,
		Out:        out,
		Shared:     flags.values["shared"],
		Checkpoint: flags.values["checkpoint"],
		Bundle:     flags.values["bundle"],
		Replace:    flags.bools["replace"],
	})
	if err != nil {
		return nodeFail(stderr, err)
	}
	if flags.bools["json"] {
		return nodeWriteJSON(stdout, stderr, result)
	}
	fmt.Fprintln(stdout, "lin node content restore — verified home reconstruction")
	printField(stdout, "node", fmt.Sprintf("%s (%s)", result.Node.ID, result.Node.Name))
	printField(stdout, "result", "RESTORED AND VERIFIED")
	printField(stdout, "out", result.Out)
	if result.Backup != "" {
		printField(stdout, "previous-home", result.Backup+" (preserved; remove when no longer needed)")
	}
	printField(stdout, "checkpoint", result.Checkpoint)
	printField(stdout, "content-bundle", result.BundleSha256)
	printField(stdout, "manifest", result.ManifestSha256)
	printField(stdout, "journal-digest", result.JournalDigest)
	printField(stdout, "content", fmt.Sprintf("%d file(s), %d bytes; %d journal(s)/%d event(s); memory=%s workspace=%s",
		result.Files, result.Bytes, result.JournalFiles, result.JournalEvents,
		boolText(result.MemoryRestored), boolText(result.WorkspaceRestored)))
	if result.Hint != "" {
		printField(stdout, "next", result.Hint)
	}
	return exitOK
}

func runNodeKey(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, nodeKeyUsage)
		return exitUsage
	}
	if wantsHelp(args[:1]) {
		fmt.Fprint(stdout, nodeKeyUsage)
		return exitOK
	}
	switch args[0] {
	case "help", "--help", "-h":
		fmt.Fprint(stdout, nodeKeyUsage)
		return exitOK
	case "backup":
		return runNodeKeyBackup(args[1:], stdout, stderr)
	case "restore":
		return runNodeKeyRestore(args[1:], stdout, stderr)
	default:
		fmt.Fprintf(stderr, "lin node key: unknown command %q\n\n%s", args[0], nodeKeyUsage)
		return exitUsage
	}
}

func nodeParseCount(flags *parsedFlags, name string) (int, error) {
	raw := strings.TrimSpace(flags.values[name])
	if raw == "" {
		return 0, nil
	}
	value, err := strconv.Atoi(raw)
	if err != nil || value < 1 {
		return 0, usagef("node: --%s must be a positive integer (got %q)", name, raw)
	}
	return value, nil
}

func runNodeKeyBackup(args []string, stdout, stderr io.Writer) int {
	if wantsHelp(args) {
		fmt.Fprint(stdout, nodeKeyUsage)
		return exitOK
	}
	flags, err := parseFlags(args, map[string]flagSpec{
		"dir":       {kind: flagValue},
		"out":       {kind: flagValue},
		"shares":    {kind: flagValue},
		"threshold": {kind: flagValue},
		"json":      {kind: flagBool},
	})
	if err != nil {
		return nodeFail(stderr, err)
	}
	if len(flags.positional) != 0 {
		return nodeFail(stderr, usagef("node key backup takes no positional arguments (got %q)", strings.Join(flags.positional, " ")))
	}
	dir, err := nodeRequire(flags, "dir")
	if err != nil {
		return nodeFail(stderr, err)
	}
	out, err := nodeRequire(flags, "out")
	if err != nil {
		return nodeFail(stderr, err)
	}
	total, err := nodeParseCount(flags, "shares")
	if err != nil {
		return nodeFail(stderr, err)
	}
	threshold, err := nodeParseCount(flags, "threshold")
	if err != nil {
		return nodeFail(stderr, err)
	}
	result, err := node.BackupNodeKey(node.KeyBackupOptions{Dir: dir, Out: out, Shares: total, Threshold: threshold})
	if err != nil {
		return nodeFail(stderr, err)
	}
	if flags.bools["json"] {
		return nodeWriteJSON(stdout, stderr, result)
	}
	fmt.Fprintln(stdout, "lin node key backup — threshold shares of the node key")
	printField(stdout, "node", fmt.Sprintf("%s (%s)", result.Node.ID, result.Node.Name))
	printField(stdout, "result", fmt.Sprintf("BACKED UP (%d-of-%d)", result.Threshold, result.Total))
	printField(stdout, "out", result.Out)
	printField(stdout, "shares", strings.Join(result.Files, ", "))
	printField(stdout, "public-key", result.PublicKey)
	printField(stdout, "enc-public-key", result.EncPublicKey)
	printField(stdout, "fingerprints", result.Ed25519Fingerprint+"  "+result.EncFingerprint)
	if result.Line != "" {
		printField(stdout, "line", result.Line)
	}
	if result.Hint != "" {
		printField(stdout, "next", result.Hint)
	}
	return exitOK
}

func runNodeKeyRestore(args []string, stdout, stderr io.Writer) int {
	if wantsHelp(args) {
		fmt.Fprint(stdout, nodeKeyUsage)
		return exitOK
	}
	flags, err := parseFlags(args, map[string]flagSpec{
		"dir":    {kind: flagValue},
		"shared": {kind: flagValue},
		"share":  {kind: flagValue},
		"json":   {kind: flagBool},
	})
	if err != nil {
		return nodeFail(stderr, err)
	}
	if len(flags.positional) != 0 {
		return nodeFail(stderr, usagef("node key restore takes no positional arguments (got %q); pass share files with --share <file>", strings.Join(flags.positional, " ")))
	}
	dir, err := nodeRequire(flags, "dir")
	if err != nil {
		return nodeFail(stderr, err)
	}
	shares := flags.multi["share"]
	if len(shares) == 0 {
		return nodeFail(stderr, usagef("node: key restore needs at least one --share <file> (threshold shares are required)"))
	}
	result, err := node.RestoreNodeKey(node.KeyRestoreOptions{Dir: dir, Shared: flags.values["shared"], Shares: shares})
	if err != nil {
		return nodeFail(stderr, err)
	}
	if flags.bools["json"] {
		return nodeWriteJSON(stdout, stderr, result)
	}
	fmt.Fprintln(stdout, "lin node key restore — node key recovered from threshold shares")
	printField(stdout, "node", fmt.Sprintf("%s (%s)", result.Node.ID, result.Node.Name))
	printField(stdout, "result", "RESTORED")
	printField(stdout, "dir", result.Dir)
	if result.Shared != "" {
		printField(stdout, "shared", result.Shared)
	}
	if result.Line != "" {
		printField(stdout, "line", result.Line)
	}
	printField(stdout, "shares-used", fmt.Sprintf("%d of %d (threshold %d)", result.SharesUsed, result.Total, result.Threshold))
	printField(stdout, "public-key", result.PublicKey)
	printField(stdout, "enc-public-key", result.EncPublicKey)
	printField(stdout, "fingerprints", result.Ed25519Fingerprint+"  "+result.EncFingerprint)
	printField(stdout, "adopt-own-log", boolText(result.AdoptOwnLog)+" (next sync may adopt the verified own log from the transport)")
	if result.Hint != "" {
		printField(stdout, "next", result.Hint)
	}
	return exitOK
}
