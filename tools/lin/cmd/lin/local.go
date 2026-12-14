package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"time"

	"github.com/linhome/lin/internal/journal"
	"github.com/linhome/lin/internal/local"
)

const localUsage = `lin local — local llama.cpp runtime owner (pinned sidecar on 127.0.0.1)

commands:
  list     pinned models and runtime variants, cache state, latest run record
  check    preflight: disk, RAM, GPU/VRAM, port, live-home, engine/quantization compatibility
  fetch    resolve + verify + download a pinned model (and optionally the runtime)
  start    install/verify, start the sidecar on 127.0.0.1, wait for /health, record the PID
  stop     stop only the recorded PID after re-validating its identity
  status   report the latest run record, process liveness, and optional health
  test     probe /health and /v1/models; --prompt adds one explicit Messages call

run "lin local <command> --help" for command options

the cache root is $LIN_LOCAL_CACHE, else <repository>/tools/local-runtime/.cache,
else <cwd>/.cache; every command also accepts --cache-root <dir>.
`

const localListUsage = `usage: lin local list [--cache-root <dir>] [--json]

Prints the pinned model registry, the registered llama.cpp runtime variants, the
cache presence of each, and the latest run record. Read-only: nothing is
downloaded, started, or written.
`

const localCheckUsage = `usage: lin local check [options] [-- <extra llama-server args>...]

Runs the local-runtime preflight without downloading, installing, writing, or
starting anything. The fetch phase checks the pinned artifact identity (size,
revision, SHA-256), the recorded license/URL, the cache fence, and the free disk
the download needs plus a margin. The start phase checks the loopback/live-port/
live-home guards, the RAM floor (weights + KV at -c + runtime overhead + margin),
the model/runtime engine family, minimum engine build, quantization format and
required flags, the context window, and the installed llama-server build.

With a CUDA variant (--variant cuda, cuda-12.4, cuda-13.5, prism-cuda-12.4) the
start phase also probes the NVIDIA GPU (nvidia-smi, with WMI/proc fallback),
checks the driver floor and compute-capability range, and compares free VRAM
with the GPU floor (offloaded weights + KV at -c + VRAM overhead + margin). A
missing GPU is a WARN with the CPU path unaffected; insufficient VRAM is a
refusal (exit 1). GPULayers defaults to 99 for CUDA variants and 0 for CPU.

options:
  --model <name>        pinned preset (default: smoke)
  --model-path <file>   explicit GGUF path (no pinned-size check when no preset is named)
  --repo <org/repo>     custom GGUF repository instead of a preset
  --file <file.gguf>    custom GGUF filename (required with --repo)
  --revision <rev>      repository revision (default: main)
  --sha256 <hex>        expected LFS SHA-256 for a custom model
  --size <bytes>        expected size for a custom model
  --exe <file>          explicit llama-server executable to check
  --variant <name>      cpu, cuda-12.4 (alias cuda), cuda-13.5, prism-cpu, prism-cuda-12.4
                        (default: cpu)
  --release-tag <tag>   llama.cpp release tag (default: the variant tag: b13171 or
                        prism-b12368-cefef7c)
  --ctx <n>             context size to check (default: the preset hint)
  --gpu-layers <n>      -ngl value to check (default: 0 for cpu, 99 for CUDA variants)
  --port <n>            loopback port to check (default: ephemeral)
  --phase <phase>       fetch, start, or all (default: all)
  --allow-unpinned      allow an artifact without a published checksum
  --cache-root <dir>    local runtime state root
  --json                machine-readable report
  --                    extra llama-server args to include in the required-flag check

Passing a check exits 0; a blocking failure exits with the shared local codes
(1 runtime, 2 usage, 3 verification/data, 4 safety refusal). Warnings do not
block.
`

const localFetchUsage = `usage: lin local fetch [options]

Resolves the pinned artifact identity on Hugging Face, downloads with resume,
verifies the SHA-256 before the file becomes visible under its final name, and
records the runtime zip digest.

options:
  --model <name>        pinned preset (default: smoke)
  --repo <org/repo>     fetch a custom GGUF repository instead of a preset
  --file <file.gguf>    custom GGUF filename (required with --repo)
  --revision <rev>      repository revision (default: main)
  --sha256 <hex>        expected LFS SHA-256 for a custom model
  --size <bytes>        expected size for a custom model
  --runtime             also install the pinned llama-server build
  --variant <name>      cpu, cuda-12.4 (alias cuda), cuda-13.5, prism-cpu, prism-cuda-12.4
                        (default: cpu); CUDA variants also fetch the cudart DLL archive
  --release-tag <tag>   llama.cpp release tag (default: the variant tag: b13171 or
                        prism-b12368-cefef7c)
  --offline             no network: trust only the pinned identity and the cache
  --dry-run             print the plan; no network and no writes
  --force               re-download even when the cache holds a verified file
  --allow-unpinned      allow an artifact without a published checksum
  --cache-root <dir>    local runtime state root
  --json                machine-readable result
`

const localStartUsage = `usage: lin local start [options] [-- <extra llama-server args>...]

Installs/verifies the pinned runtime and model, allocates a loopback port, starts
llama-server, waits for /health, writes the PID record, and prints the base URL
and stop command.

options:
  --model <name>        pinned preset (default: smoke)
  --model-path <file>   explicit GGUF path (verified by size/SHA-256 and recorded)
  --exe <file>          explicit llama-server executable
  --port <n>            loopback port (default: an ephemeral free port)
  --ctx <n>             context size (default: the preset hint, else 8192)
  --threads <n>         llama-server threads (default: logical processors)
  --gpu-layers <n>      -ngl value (default: 0 for cpu, 99 for CUDA variants; 0 keeps
                        weights/KV in RAM; a partial count requests partial offload)
  --alias <id>          model alias reported by /v1/models (default: local-model)
  --variant <name>      cpu, cuda-12.4 (alias cuda), cuda-13.5, prism-cpu, prism-cuda-12.4
                        (default: cpu)
  --release-tag <tag>   llama.cpp release tag (default: the variant tag: b13171 or
                        prism-b12368-cefef7c)
  --timeout <seconds>   health wait budget (default: 180)
  --offline             no network: only cached artifacts are usable
  --no-download         refuse to fetch a missing artifact
  --allow-unpinned      allow an unpinned runtime variant
  --dry-run             print the launch plan; nothing is downloaded or started
  --cache-root <dir>    local runtime state root
  --json                machine-readable result
  --                    everything after this is passed to llama-server verbatim

extra llama-server args may not name -m/--model, --host, or --port: the launcher
owns the model, loopback host, and port.
`

const localStopUsage = `usage: lin local stop [--record <file>] [--cache-root <dir>] [--json]

Stops only a process recorded by "lin local start": the PID must be alive, its
command line must name llama-server and the recorded model, its executable image
must be llama-server, and its start time must match the record within five
seconds. There is no force flag that skips these checks.
`

const localStatusUsage = `usage: lin local status [--cache-root <dir>] [--health] [--json]

Reports the latest PID record, whether the process is alive and still the one
that was started, whether the recorded port is free, and (with --health) the
live /health answer. Read-only.
`

const localTestUsage = `usage: lin local test [options]

Probes a running local endpoint: GET /health must be 200 {"status":"ok"} and
GET /v1/models must list at least the alias. No model prompt is sent unless
--prompt is given explicitly.

options:
  --base-url <url>      loopback endpoint (default: the latest run record)
  --prompt <text>       send one explicit non-streaming Messages request
  --model <id>          model id on the wire (default: local-model)
  --max-tokens <n>      response cap for --prompt (default: 32)
  --timeout <seconds>   probe budget (default: 30)
  --cache-root <dir>    local runtime state root (for the default base URL)
  --json                machine-readable result
`

// runLocal dispatches the `lin local` command family.
func runLocal(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, localUsage)
		return exitUsage
	}
	switch args[0] {
	case "help", "--help", "-h":
		fmt.Fprint(stdout, localUsage)
		return exitOK
	case "list":
		return runLocalList(args[1:], stdout, stderr)
	case "check":
		return runLocalCheck(args[1:], stdout, stderr)
	case "fetch":
		return runLocalFetch(args[1:], stdout, stderr)
	case "start":
		return runLocalStart(args[1:], stdout, stderr)
	case "stop":
		return runLocalStop(args[1:], stdout, stderr)
	case "status":
		return runLocalStatus(args[1:], stdout, stderr)
	case "test":
		return runLocalTest(args[1:], stdout, stderr)
	default:
		fmt.Fprintf(stderr, "lin local: unknown command %q\n\n%s", args[0], localUsage)
		return exitUsage
	}
}

// localFail prints a local-runtime error and maps it to the shared exit codes:
// 1 runtime, 2 usage, 3 verification/data (artifact), 4 safety refusal.
func localFail(stderr io.Writer, err error) int {
	code := classifyExitCode(err)
	fmt.Fprintf(stderr, "lin local: %v\n", err)
	return code
}

// localCacheFromFlags resolves and validates the cache root.
func localCacheFromFlags(flags *parsedFlags) (*local.Cache, error) {
	root := strings.TrimSpace(flags.values["cache-root"])
	if root == "" {
		root = local.DefaultCacheRoot()
	}
	return local.NewCache(root)
}

// localCommonUsageFlags is the flag set every subcommand shares.
func localCommonUsageFlags() map[string]flagSpec {
	return map[string]flagSpec{
		"cache-root": {kind: flagValue},
		"json":       {kind: flagBool},
	}
}

// runLocalList prints the registry and cache state.
func runLocalList(args []string, stdout, stderr io.Writer) int {
	if wantsHelp(args) {
		fmt.Fprint(stdout, localListUsage)
		return exitOK
	}
	spec := localCommonUsageFlags()
	flags, err := parseFlags(args, spec)
	if err != nil {
		return localFail(stderr, err)
	}
	if len(flags.positional) != 0 {
		return localFail(stderr, journal.Usagef("list takes no positional arguments"))
	}
	cache, err := localCacheFromFlags(flags)
	if err != nil {
		return localFail(stderr, err)
	}
	type modelState struct {
		Name            string  `json:"name"`
		Repo            string  `json:"repo"`
		File            string  `json:"file"`
		Path            string  `json:"path"`
		Size            int64   `json:"size"`
		SHA256          string  `json:"sha256"`
		Quant           string  `json:"quant,omitempty"`
		ParamsB         float64 `json:"paramsB,omitempty"`
		CtxHint         int     `json:"ctxHint,omitempty"`
		Engine          string  `json:"engine,omitempty"`
		MinEngineTag    string  `json:"minEngineTag,omitempty"`
		MaxCtx          int     `json:"maxCtx,omitempty"`
		Layers          int     `json:"layers,omitempty"`
		KVLayers        int     `json:"kvLayers,omitempty"`
		KVHeads         int     `json:"kvHeads,omitempty"`
		HeadDim         int     `json:"headDim,omitempty"`
		KVBytesPerToken int64   `json:"kvBytesPerToken,omitempty"`
		GeometrySource  string  `json:"geometrySource,omitempty"`
		KVEstimated     bool    `json:"kvEstimated,omitempty"`
		License         string  `json:"license,omitempty"`
		Status          string  `json:"status"`
		Present         bool    `json:"present"`
		Note            string  `json:"note,omitempty"`
	}
	type runtimeState struct {
		Variant        string   `json:"variant"`
		Tag            string   `json:"tag"`
		Engine         string   `json:"engine,omitempty"`
		Asset          string   `json:"asset"`
		CompanionAsset string   `json:"companionAsset,omitempty"`
		GPU            bool     `json:"gpu,omitempty"`
		Formats        []string `json:"supportedFormats,omitempty"`
		Path           string   `json:"path"`
		Pinned         bool     `json:"pinned"`
		Status         string   `json:"status"`
		Installed      bool     `json:"installed"`
	}
	output := struct {
		CacheRoot string         `json:"cacheRoot"`
		Models    []modelState   `json:"models"`
		Runtimes  []runtimeState `json:"runtimes"`
		Latest    any            `json:"latest,omitempty"`
	}{CacheRoot: cache.Root()}
	for _, model := range local.Models() {
		state := modelState{
			Name: model.Name, Repo: model.Repo, File: model.File,
			Path: cache.ModelPath(model), Size: model.Size, SHA256: model.SHA256,
			Quant: model.Quant, ParamsB: model.ParamsB, CtxHint: model.CtxHint, Note: model.Comment,
			Engine: model.Engine, MinEngineTag: model.MinEngineTag, MaxCtx: model.MaxCtx,
			Layers: model.Layers, KVLayers: model.KVLayers, KVHeads: model.KVHeads, HeadDim: model.HeadDim,
			KVBytesPerToken: model.KVBytesPerToken(), GeometrySource: model.GeometrySource,
			KVEstimated: model.GeometrySource == local.GeometryEstimated, License: model.License,
		}
		if info, statErr := os.Stat(state.Path); statErr == nil {
			state.Present = true
			if info.Size() == model.Size {
				state.Status = "PRESENT"
			} else {
				state.Status = "SIZE-MISMATCH"
			}
		} else {
			state.Status = "MISSING"
		}
		output.Models = append(output.Models, state)
	}
	for _, variant := range local.RuntimeVariants() {
		tag := variant.ResolveTag("")
		exe := cache.ServerExe(tag, variant.Name)
		state := runtimeState{
			Variant: variant.Name, Tag: tag, Engine: variant.Engine, Asset: variant.AssetName,
			CompanionAsset: variant.CompanionAssetName, GPU: variant.GPU,
			Formats: variant.SupportedFormats, Path: exe, Pinned: variant.Pinned,
		}
		if local.RuntimeInstalled(cache, tag, variant) {
			state.Installed = true
			state.Status = "INSTALLED"
		} else if _, statErr := os.Stat(exe); statErr == nil {
			state.Status = "INCOMPLETE"
		} else {
			state.Status = "MISSING"
		}
		output.Runtimes = append(output.Runtimes, state)
	}
	ctx := context.Background()
	status, statusErr := local.InspectLatestRecord(ctx, cache, nil, false)
	if statusErr != nil {
		return localFail(stderr, statusErr)
	}
	if status.Record != nil {
		output.Latest = status
	}
	if flags.bools["json"] {
		return writeJSON(stdout, stderr, output)
	}
	printField(stdout, "cache-root", cache.Root())
	fmt.Fprintln(stdout, "\nmodels (pinned):")
	for _, model := range output.Models {
		fmt.Fprintf(stdout, "  %-16s %-10s %-12s %s\n", model.Name, model.Status, formatBytes(model.Size), model.File)
		fmt.Fprintf(stdout, "  %-16s %s\n", "", model.Path)
	}
	fmt.Fprintln(stdout, "\nruntime variants:")
	for _, variant := range output.Runtimes {
		pinned := "unpinned"
		if variant.Pinned {
			pinned = "pinned"
		}
		fmt.Fprintf(stdout, "  %-12s %-10s %-10s %s\n", variant.Variant, variant.Status, pinned, variant.Asset)
	}
	fmt.Fprintln(stdout, "\nlatest run:")
	if status.Record == nil {
		fmt.Fprintln(stdout, "  (none recorded)")
	} else {
		printLocalRecordSummary(stdout, status.Record)
		switch {
		case status.Running && status.IdentityError == "":
			printField(stdout, "RESULT", "RUNNING")
		case status.Running:
			printField(stdout, "RESULT", "REFUSED (identity mismatch: "+status.IdentityError+")")
		default:
			printField(stdout, "RESULT", "STALE (process is not running)")
		}
	}
	return exitOK
}

// printLocalRecordSummary prints the run record fields shared by list/status.
func printLocalRecordSummary(stdout io.Writer, record *local.PIDRecord) {
	printField(stdout, "pid", strconv.Itoa(record.PID))
	printField(stdout, "base-url", record.BaseURL)
	printField(stdout, "host", record.Host)
	printField(stdout, "alias", record.Alias)
	printField(stdout, "model", record.ModelPath)
	printField(stdout, "model-bytes", strconv.FormatInt(record.ModelBytes, 10))
	printField(stdout, "model-sha256", record.ModelSHA256)
	printField(stdout, "ctx/threads/ngl", fmt.Sprintf("%d / %d / %d", record.CtxSize, record.Threads, record.GPULayers))
	printField(stdout, "runtime", record.RuntimeTag+" ("+record.RuntimeVariant+")")
	printField(stdout, "server-exe", record.ServerExe)
	printField(stdout, "started-at", record.StartedAtUTC)
	printField(stdout, "record", record.RecordPath)
	printField(stdout, "stderr-log", record.StderrLog)
}

// runLocalCheck runs the preflight without fetching, installing, writing, or
// starting anything.
func runLocalCheck(args []string, stdout, stderr io.Writer) int {
	if wantsHelp(args) {
		fmt.Fprint(stdout, localCheckUsage)
		return exitOK
	}
	spec := localCommonUsageFlags()
	for name, definition := range map[string]flagSpec{
		"model":          {kind: flagValue},
		"model-path":     {kind: flagValue},
		"repo":           {kind: flagValue},
		"file":           {kind: flagValue},
		"revision":       {kind: flagValue},
		"sha256":         {kind: flagValue},
		"size":           {kind: flagValue},
		"exe":            {kind: flagValue},
		"variant":        {kind: flagValue},
		"release-tag":    {kind: flagValue},
		"ctx":            {kind: flagValue},
		"gpu-layers":     {kind: flagValue},
		"port":           {kind: flagValue},
		"phase":          {kind: flagValue},
		"allow-unpinned": {kind: flagBool},
	} {
		spec[name] = definition
	}
	flags, err := parseFlags(args, spec)
	if err != nil {
		return localFail(stderr, err)
	}
	cache, err := localCacheFromFlags(flags)
	if err != nil {
		return localFail(stderr, err)
	}
	phase, err := localCheckPhase(flags.values["phase"])
	if err != nil {
		return localFail(stderr, err)
	}
	modelPath := strings.TrimSpace(flags.values["model-path"])
	explicitOnly := modelPath != "" &&
		strings.TrimSpace(flags.values["model"]) == "" &&
		strings.TrimSpace(flags.values["repo"]) == "" &&
		strings.TrimSpace(flags.values["file"]) == ""
	var modelSpec *local.ModelSpec
	if !explicitOnly {
		parsed, specErr := localFetchModelSpec(flags)
		if specErr != nil {
			return localFail(stderr, specErr)
		}
		modelSpec = &parsed
		if modelPath == "" {
			modelPath = cache.ModelPath(parsed)
		}
	}
	variantName := strings.TrimSpace(flags.values["variant"])
	if variantName == "" {
		variantName = "cpu"
	}
	variant, err := local.LookupRuntimeVariant(variantName)
	if err != nil {
		return localFail(stderr, err)
	}
	resolvedTag := variant.ResolveTag(flags.values["release-tag"])
	extraArgs, err := local.ValidateExtraArgs(flags.positional)
	if err != nil {
		return localFail(stderr, err)
	}
	ctxSize, err := localOptionalInt("--ctx", flags.values["ctx"])
	if err != nil {
		return localFail(stderr, err)
	}
	gpuLayers, gpuLayersSet, err := localGPULayers(flags)
	if err != nil {
		return localFail(stderr, err)
	}
	port, err := localOptionalInt("--port", flags.values["port"])
	if err != nil {
		return localFail(stderr, err)
	}
	report := local.RunPreflight(context.Background(), local.PreflightRequest{
		Cache:          cache,
		Phase:          phase,
		Model:          modelSpec,
		ModelPath:      modelPath,
		RuntimeVariant: &variant,
		RuntimeTag:     resolvedTag,
		ServerExe:      strings.TrimSpace(flags.values["exe"]),
		Port:           port,
		CtxSize:        ctxSize,
		GPULayers:      gpuLayers,
		GPULayersSet:   gpuLayersSet,
		ExtraArgs:      extraArgs,
		AllowUnpinned:  flags.bools["allow-unpinned"],
		Options:        local.PreflightOptions{VerifyDigest: true},
	})
	reportErr := report.Err()
	exitCode := exitOK
	result := "OK"
	if reportErr != nil {
		exitCode = classifyExitCode(reportErr)
		result = "FAILED"
	}
	if flags.bools["json"] {
		payload := struct {
			CacheRoot string                `json:"cacheRoot"`
			Phase     string                `json:"phase"`
			Result    string                `json:"result"`
			Summary   string                `json:"summary"`
			ExitCode  int                   `json:"exitCode"`
			Preflight local.PreflightReport `json:"preflight"`
			Error     string                `json:"error,omitempty"`
		}{
			CacheRoot: cache.Root(), Phase: string(report.Phase), Result: result,
			Summary: report.Summary(), ExitCode: exitCode, Preflight: report,
		}
		if reportErr != nil {
			payload.Error = reportErr.Error()
		}
		if code := writeJSON(stdout, stderr, payload); code != exitOK {
			return code
		}
		return exitCode
	}
	printField(stdout, "cache-root", cache.Root())
	printField(stdout, "phase", string(report.Phase))
	printField(stdout, "runtime-variant", report.RuntimeVariant)
	if report.GPULayers > 0 || flags.values["gpu-layers"] != "" {
		printField(stdout, "gpu-layers", strconv.Itoa(report.GPULayers))
	}
	if modelSpec != nil {
		printField(stdout, "model", modelSpec.Name)
	}
	if modelPath != "" {
		printField(stdout, "model-path", modelPath)
	}
	fmt.Fprintln(stdout)
	printPreflightReport(stdout, report)
	fmt.Fprintln(stdout)
	printField(stdout, "RESULT", report.Summary())
	if reportErr != nil {
		fmt.Fprintf(stderr, "lin local: %v\n", reportErr)
		return exitCode
	}
	return exitOK
}

// localCheckPhase parses the --phase option.
func localCheckPhase(value string) (local.CheckPhase, error) {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "", "all":
		return local.PhaseAll, nil
	case "fetch":
		return local.PhaseFetch, nil
	case "start":
		return local.PhaseStart, nil
	default:
		return "", journal.Usagef("option --phase must be fetch, start, or all (got %q)", value)
	}
}

// printPreflightWarnings reports the non-blocking checks on stderr. quiet keeps
// the machine-readable stdout clean.
func printPreflightWarnings(writer io.Writer, report *local.PreflightReport, quiet bool) {
	if quiet || report == nil {
		return
	}
	for _, check := range report.Warnings() {
		fmt.Fprintf(writer, "  note: %s (%s): %s\n", check.Name, check.Phase, check.Detail)
	}
}

// printPreflightReport renders the full check table.
func printPreflightReport(writer io.Writer, report local.PreflightReport) {
	fmt.Fprintf(writer, "preflight (%s):\n", report.Phase)
	for _, check := range report.Checks {
		class := ""
		if check.Status == local.StatusFail {
			class = " [" + string(check.Class) + "]"
		}
		fmt.Fprintf(writer, "  %-4s %-5s %-20s %s%s\n", check.Status, check.Phase, check.Name, check.Detail, class)
	}
}

// localPreflightSummary summarizes an optional report (nil-safe).
func localPreflightSummary(report *local.PreflightReport) string {
	if report == nil {
		return "(not run)"
	}
	return report.Summary()
}

// runLocalFetch resolves, downloads, and verifies artifacts.
func runLocalFetch(args []string, stdout, stderr io.Writer) int {
	if wantsHelp(args) {
		fmt.Fprint(stdout, localFetchUsage)
		return exitOK
	}
	spec := localCommonUsageFlags()
	for name, definition := range map[string]flagSpec{
		"model":          {kind: flagValue},
		"repo":           {kind: flagValue},
		"file":           {kind: flagValue},
		"revision":       {kind: flagValue},
		"sha256":         {kind: flagValue},
		"size":           {kind: flagValue},
		"runtime":        {kind: flagBool},
		"variant":        {kind: flagValue},
		"release-tag":    {kind: flagValue},
		"offline":        {kind: flagBool},
		"dry-run":        {kind: flagBool},
		"force":          {kind: flagBool},
		"allow-unpinned": {kind: flagBool},
	} {
		spec[name] = definition
	}
	flags, err := parseFlags(args, spec)
	if err != nil {
		return localFail(stderr, err)
	}
	if len(flags.positional) != 0 {
		return localFail(stderr, journal.Usagef("fetch takes no positional arguments"))
	}
	cache, err := localCacheFromFlags(flags)
	if err != nil {
		return localFail(stderr, err)
	}
	modelSpec, err := localFetchModelSpec(flags)
	if err != nil {
		return localFail(stderr, err)
	}
	// Resolve the runtime variant before the fetch so the fetch-phase preflight
	// can count the runtime archive in the free-disk requirement.
	var runtimeVariant *local.RuntimeVariant
	resolvedTag := strings.TrimSpace(flags.values["release-tag"])
	if flags.bools["runtime"] {
		variantName := flags.values["variant"]
		if variantName == "" {
			variantName = "cpu"
		}
		variant, variantErr := local.LookupRuntimeVariant(variantName)
		if variantErr != nil {
			return localFail(stderr, variantErr)
		}
		runtimeVariant = &variant
		resolvedTag = variant.ResolveTag(flags.values["release-tag"])
	}
	progress := newLocalProgress(stderr)
	fetchOptions := local.FetchOptions{
		Cache:          cache,
		Offline:        flags.bools["offline"],
		DryRun:         flags.bools["dry-run"],
		Force:          flags.bools["force"],
		AllowUnpinned:  flags.bools["allow-unpinned"],
		Progress:       progress.report,
		RuntimeVariant: runtimeVariant,
		RuntimeTag:     resolvedTag,
	}
	result, err := local.FetchModel(context.Background(), modelSpec, fetchOptions)
	if err != nil {
		return localFail(stderr, err)
	}
	var runtimeResult *local.RuntimeInstall
	if runtimeVariant != nil {
		if flags.bools["dry-run"] {
			runtimeResult = &local.RuntimeInstall{
				ReleaseTag: resolvedTag, Variant: runtimeVariant.Name, Asset: runtimeVariant.AssetName,
				URL: runtimeVariant.DownloadURL(resolvedTag), CompanionAsset: runtimeVariant.CompanionAssetName,
				CompanionURL: runtimeVariant.CompanionDownloadURL(resolvedTag),
				Path:         cache.ServerExe(resolvedTag, runtimeVariant.Name), Status: "DRY-RUN",
			}
		} else {
			install, installErr := local.InstallRuntime(context.Background(), *runtimeVariant, local.InstallOptions{
				Cache:         cache,
				Tag:           resolvedTag,
				NoDownload:    flags.bools["offline"],
				Force:         flags.bools["force"],
				AllowUnpinned: flags.bools["allow-unpinned"],
				Progress:      progress.report,
			})
			if installErr != nil {
				return localFail(stderr, installErr)
			}
			runtimeResult = &install
		}
	}
	if flags.bools["json"] {
		output := map[string]any{"model": result}
		if runtimeResult != nil {
			output["runtime"] = runtimeResult
		}
		return writeJSON(stdout, stderr, output)
	}
	printPreflightWarnings(stderr, result.Preflight, false)
	printField(stdout, "model", result.Path)
	printField(stdout, "repo", fmt.Sprintf("%s @ %s", result.Repo, result.Revision))
	if result.Commit != "" {
		printField(stdout, "commit", result.Commit)
	}
	printField(stdout, "bytes", strconv.FormatInt(result.Size, 10))
	printField(stdout, "sha256", result.SHA256)
	printField(stdout, "status", result.Status)
	printField(stdout, "preflight", localPreflightSummary(result.Preflight))
	if runtimeResult != nil {
		printField(stdout, "runtime", runtimeResult.Path)
		printField(stdout, "runtime-asset", runtimeResult.Asset)
		printField(stdout, "runtime-zip-sha256", runtimeResult.ZipSHA256)
		if runtimeResult.CompanionAsset != "" {
			printField(stdout, "runtime-companion", runtimeResult.CompanionAsset)
			printField(stdout, "runtime-companion-sha256", runtimeResult.CompanionZipSHA256)
		}
		printField(stdout, "runtime-status", runtimeResult.Status)
	}
	if usage, usageErr := cache.Usage(); usageErr == nil {
		printField(stdout, "cache", formatBytes(usage)+" total")
	}
	printField(stdout, "RESULT", result.Status)
	return exitOK
}

// localFetchModelSpec builds the model spec from preset or explicit registry
// fields.
func localFetchModelSpec(flags *parsedFlags) (local.ModelSpec, error) {
	repo := strings.TrimSpace(flags.values["repo"])
	file := strings.TrimSpace(flags.values["file"])
	if repo != "" || file != "" {
		if repo == "" || file == "" {
			return local.ModelSpec{}, journal.Usagef("--repo and --file must be given together for a custom model")
		}
		spec := local.ModelSpec{
			Name:     file,
			Repo:     repo,
			File:     file,
			Revision: flags.values["revision"],
			SHA256:   strings.ToLower(strings.TrimSpace(flags.values["sha256"])),
		}
		if sizeValue, present := flags.values["size"]; present {
			size, err := strconv.ParseInt(sizeValue, 10, 64)
			if err != nil || size <= 0 {
				return local.ModelSpec{}, journal.Usagef("--size must be a positive integer (got %q)", sizeValue)
			}
			spec.Size = size
		}
		if err := spec.Validate(); err != nil {
			return local.ModelSpec{}, err
		}
		return spec, nil
	}
	name := strings.TrimSpace(flags.values["model"])
	if name == "" {
		name = "smoke"
	}
	return local.LookupModel(name)
}

// runLocalStart launches the sidecar.
func runLocalStart(args []string, stdout, stderr io.Writer) int {
	if wantsHelp(args) {
		fmt.Fprint(stdout, localStartUsage)
		return exitOK
	}
	spec := localCommonUsageFlags()
	for name, definition := range map[string]flagSpec{
		"model":          {kind: flagValue},
		"model-path":     {kind: flagValue},
		"exe":            {kind: flagValue},
		"port":           {kind: flagValue},
		"ctx":            {kind: flagValue},
		"threads":        {kind: flagValue},
		"gpu-layers":     {kind: flagValue},
		"alias":          {kind: flagValue},
		"variant":        {kind: flagValue},
		"release-tag":    {kind: flagValue},
		"timeout":        {kind: flagValue},
		"offline":        {kind: flagBool},
		"no-download":    {kind: flagBool},
		"allow-unpinned": {kind: flagBool},
		"dry-run":        {kind: flagBool},
	} {
		spec[name] = definition
	}
	flags, err := parseFlags(args, spec)
	if err != nil {
		return localFail(stderr, err)
	}
	cache, err := localCacheFromFlags(flags)
	if err != nil {
		return localFail(stderr, err)
	}
	extraArgs := flags.positional
	modelPath := strings.TrimSpace(flags.values["model-path"])
	var modelSpec *local.ModelSpec
	if modelPath == "" {
		preset := strings.TrimSpace(flags.values["model"])
		if preset == "" {
			preset = "smoke"
		}
		resolved, lookupErr := local.LookupModel(preset)
		if lookupErr != nil {
			return localFail(stderr, lookupErr)
		}
		modelSpec = &resolved
	}
	budget, err := localParsedSeconds("--timeout", flags.values["timeout"], 180)
	if err != nil {
		return localFail(stderr, err)
	}
	port, err := localOptionalInt("--port", flags.values["port"])
	if err != nil {
		return localFail(stderr, err)
	}
	ctxSize, err := localOptionalInt("--ctx", flags.values["ctx"])
	if err != nil {
		return localFail(stderr, err)
	}
	threads, err := localOptionalInt("--threads", flags.values["threads"])
	if err != nil {
		return localFail(stderr, err)
	}
	gpuLayers, gpuLayersSet, err := localGPULayers(flags)
	if err != nil {
		return localFail(stderr, err)
	}
	variantName := strings.TrimSpace(flags.values["variant"])
	if variantName == "" {
		variantName = "cpu"
	}
	variant, err := local.LookupRuntimeVariant(variantName)
	if err != nil {
		return localFail(stderr, err)
	}
	if !gpuLayersSet && variant.GPU {
		gpuLayers = local.DefaultGPULayers
	}
	resolvedTag := variant.ResolveTag(flags.values["release-tag"])
	plannedExe := strings.TrimSpace(flags.values["exe"])
	if plannedExe == "" {
		plannedExe = cache.ServerExe(resolvedTag, variant.Name)
	}
	plannedModelPath := modelPath
	if plannedModelPath == "" && modelSpec != nil {
		plannedModelPath = cache.ModelPath(*modelSpec)
	}
	// The start-phase preflight runs before the fetch/install: an insufficient
	// RAM floor, an incompatible engine, an occupied port, or a live-home path
	// refuses here instead of after a multi-gigabyte download.
	preflight := local.RunPreflight(context.Background(), local.PreflightRequest{
		Cache:          cache,
		Phase:          local.PhaseStart,
		Model:          modelSpec,
		ModelPath:      plannedModelPath,
		RuntimeVariant: &variant,
		RuntimeTag:     resolvedTag,
		ServerExe:      plannedExe,
		Port:           port,
		CtxSize:        ctxSize,
		GPULayers:      gpuLayers,
		GPULayersSet:   true,
		ExtraArgs:      extraArgs,
		Options:        local.PreflightOptions{SkipVersionProbe: flags.bools["dry-run"]},
	})
	printPreflightWarnings(stderr, &preflight, flags.bools["json"])
	if preflightErr := preflight.Err(); preflightErr != nil {
		return localFail(stderr, preflightErr)
	}
	var modelFetch *local.FetchResult
	if !flags.bools["dry-run"] && modelPath == "" {
		if !flags.bools["no-download"] {
			progress := newLocalProgress(stderr)
			fetchOptions := local.FetchOptions{
				Cache:         cache,
				Offline:       flags.bools["offline"],
				AllowUnpinned: flags.bools["allow-unpinned"],
				Progress:      progress.report,
			}
			if strings.TrimSpace(flags.values["exe"]) == "" {
				fetchOptions.RuntimeVariant = &variant
				fetchOptions.RuntimeTag = resolvedTag
			}
			fetched, fetchErr := local.FetchModel(context.Background(), *modelSpec, fetchOptions)
			if fetchErr != nil {
				return localFail(stderr, fetchErr)
			}
			modelFetch = &fetched
			modelPath = fetched.Path
		}
	}
	if modelPath == "" && modelSpec != nil {
		modelPath = cache.ModelPath(*modelSpec)
	}
	var runtimeInstall *local.RuntimeInstall
	if !flags.bools["dry-run"] && strings.TrimSpace(flags.values["exe"]) == "" {
		installed, installErr := local.InstallRuntime(context.Background(), variant, local.InstallOptions{
			Cache:         cache,
			Tag:           resolvedTag,
			NoDownload:    flags.bools["no-download"] || flags.bools["offline"],
			AllowUnpinned: flags.bools["allow-unpinned"],
			Progress:      newLocalProgress(stderr).report,
		})
		if installErr != nil {
			return localFail(stderr, installErr)
		}
		runtimeInstall = &installed
	}
	config := local.ServerConfig{
		Cache:          cache,
		Exe:            flags.values["exe"],
		Model:          modelPath,
		ModelSpec:      modelSpec,
		Port:           port,
		CtxSize:        ctxSize,
		Threads:        threads,
		GPULayers:      gpuLayers,
		Alias:          flags.values["alias"],
		RuntimeTag:     resolvedTag,
		RuntimeVariant: variant.Name,
		ExtraArgs:      extraArgs,
		HealthTimeout:  budget,
	}
	if flags.bools["dry-run"] {
		plan, planErr := local.BuildStartPlan(config)
		if planErr != nil {
			return localFail(stderr, planErr)
		}
		output := map[string]any{"plan": plan, "cacheRoot": cache.Root(), "preflight": preflight}
		if modelSpec != nil {
			output["preset"] = modelSpec.Name
		}
		if flags.bools["json"] {
			return writeJSON(stdout, stderr, map[string]any{"dryRun": output})
		}
		printField(stdout, "server", plan.ServerExe)
		printField(stdout, "server-present", strconv.FormatBool(plan.ServerPresent))
		printField(stdout, "variant", plan.RuntimeVariant)
		printField(stdout, "model", plan.ModelPath)
		printField(stdout, "model-present", strconv.FormatBool(plan.ModelPresent))
		printField(stdout, "model-sha256", plan.ModelSHA256)
		printField(stdout, "argv", formatLocalArgs(plan.Args))
		printField(stdout, "base-url", plan.BaseURL)
		printField(stdout, "anthropic", plan.BaseURL+"/v1/messages")
		printField(stdout, "openai", plan.BaseURL+"/v1")
		printField(stdout, "ctx/threads/ngl", fmt.Sprintf("%d / %d / %d", plan.CtxSize, plan.Threads, plan.GPULayers))
		printField(stdout, "stdout-log", plan.StdoutLog)
		printField(stdout, "stderr-log", plan.StderrLog)
		printField(stdout, "preflight", preflight.Summary())
		printField(stdout, "RESULT", "DRY-RUN (nothing downloaded or started)")
		return exitOK
	}
	server, err := local.NewServer(config)
	if err != nil {
		return localFail(stderr, err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := server.Start(ctx); err != nil {
		return localFail(stderr, err)
	}
	if err := server.WaitHealthy(ctx); err != nil {
		return localFail(stderr, err)
	}
	record := server.Record()
	stopCommand := "lin local stop"
	if root := strings.TrimSpace(flags.values["cache-root"]); root != "" {
		stopCommand = "lin local stop --cache-root \"" + root + "\""
	}
	if flags.bools["json"] {
		return writeJSON(stdout, stderr, record)
	}
	fmt.Fprintln(stdout)
	printField(stdout, "BASE_URL", record.BaseURL)
	printField(stdout, "ANTHROPIC", record.BaseURL+"/v1/messages")
	printField(stdout, "OPENAI", record.BaseURL+"/v1")
	printField(stdout, "PID", strconv.Itoa(record.PID))
	printField(stdout, "MODEL", record.ModelPath)
	printField(stdout, "MODEL_SHA256", record.ModelSHA256)
	printField(stdout, "CTX/THREADS/NGL", fmt.Sprintf("%d / %d / %d", record.CtxSize, record.Threads, record.GPULayers))
	printField(stdout, "RUNTIME", record.RuntimeTag+" ("+record.RuntimeVariant+")")
	if modelFetch != nil {
		printField(stdout, "MODEL_STATUS", modelFetch.Status)
	}
	if runtimeInstall != nil {
		printField(stdout, "RUNTIME_STATUS", runtimeInstall.Status)
	}
	printField(stdout, "RUN_RECORD", record.RecordPath)
	printField(stdout, "STDERR_LOG", record.StderrLog)
	printField(stdout, "STOP", stopCommand)
	printField(stdout, "RESULT", "RUNNING")
	return exitOK
}

// runLocalStop stops the recorded sidecar.
func runLocalStop(args []string, stdout, stderr io.Writer) int {
	if wantsHelp(args) {
		fmt.Fprint(stdout, localStopUsage)
		return exitOK
	}
	spec := localCommonUsageFlags()
	spec["record"] = flagSpec{kind: flagValue}
	flags, err := parseFlags(args, spec)
	if err != nil {
		return localFail(stderr, err)
	}
	if len(flags.positional) != 0 {
		return localFail(stderr, journal.Usagef("stop takes no positional arguments"))
	}
	cache, err := localCacheFromFlags(flags)
	if err != nil {
		return localFail(stderr, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	result, err := local.StopRecorded(ctx, local.StopOptions{Cache: cache, RecordPath: flags.values["record"]})
	if err != nil {
		return localFail(stderr, err)
	}
	if flags.bools["json"] {
		return writeJSON(stdout, stderr, result)
	}
	printField(stdout, "PID", strconv.Itoa(result.PID))
	printField(stdout, "REASON", result.Reason)
	printField(stdout, "PORT", fmt.Sprintf("%d (%s)", result.Port, map[bool]string{true: "free", false: "still bound"}[result.PortFree]))
	printField(stdout, "RECORD", result.RecordPath)
	if result.Stopped {
		printField(stdout, "RESULT", "STOPPED")
	} else {
		printField(stdout, "RESULT", "ALREADY-STOPPED")
	}
	return exitOK
}

// runLocalStatus reports the latest run record.
func runLocalStatus(args []string, stdout, stderr io.Writer) int {
	if wantsHelp(args) {
		fmt.Fprint(stdout, localStatusUsage)
		return exitOK
	}
	spec := localCommonUsageFlags()
	spec["health"] = flagSpec{kind: flagBool}
	flags, err := parseFlags(args, spec)
	if err != nil {
		return localFail(stderr, err)
	}
	if len(flags.positional) != 0 {
		return localFail(stderr, journal.Usagef("status takes no positional arguments"))
	}
	cache, err := localCacheFromFlags(flags)
	if err != nil {
		return localFail(stderr, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	status, err := local.InspectLatestRecord(ctx, cache, nil, flags.bools["health"])
	if err != nil {
		return localFail(stderr, err)
	}
	result := "STOPPED"
	if status.Record == nil {
		if flags.bools["json"] {
			return writeJSON(stdout, stderr, map[string]any{"cacheRoot": cache.Root(), "running": false, "result": result})
		}
		printField(stdout, "cache-root", cache.Root())
		printField(stdout, "record", "(none)")
		printField(stdout, "RESULT", result)
		return exitOK
	}
	switch {
	case status.Running && status.IdentityError == "":
		result = "RUNNING"
	case status.Running:
		result = "REFUSED"
	default:
		result = "STALE"
	}
	if flags.bools["json"] {
		return writeJSON(stdout, stderr, map[string]any{
			"cacheRoot": cache.Root(), "status": status, "result": result,
		})
	}
	printLocalRecordSummary(stdout, status.Record)
	printField(stdout, "process", map[bool]string{true: "running", false: "not running"}[status.Running])
	printField(stdout, "port-free", strconv.FormatBool(status.PortFree))
	if status.IdentityError != "" {
		printField(stdout, "identity", status.IdentityError)
	}
	if status.Health != nil {
		printField(stdout, "health", fmt.Sprintf("%s (%d ms)", status.Health.Status, status.Health.LatencyMS))
	}
	if status.HealthError != "" {
		printField(stdout, "health", "FAILED: "+status.HealthError)
	}
	printField(stdout, "RESULT", result)
	return exitOK
}

// runLocalTest probes a running endpoint.
func runLocalTest(args []string, stdout, stderr io.Writer) int {
	if wantsHelp(args) {
		fmt.Fprint(stdout, localTestUsage)
		return exitOK
	}
	spec := localCommonUsageFlags()
	for name, definition := range map[string]flagSpec{
		"base-url":   {kind: flagValue},
		"prompt":     {kind: flagValue},
		"model":      {kind: flagValue},
		"max-tokens": {kind: flagValue},
		"timeout":    {kind: flagValue},
	} {
		spec[name] = definition
	}
	flags, err := parseFlags(args, spec)
	if err != nil {
		return localFail(stderr, err)
	}
	if len(flags.positional) != 0 {
		return localFail(stderr, journal.Usagef("test takes no positional arguments"))
	}
	baseURL := strings.TrimSpace(flags.values["base-url"])
	if baseURL == "" {
		cache, cacheErr := localCacheFromFlags(flags)
		if cacheErr != nil {
			return localFail(stderr, cacheErr)
		}
		record, recordErr := local.ReadLatestRecord(cache)
		if recordErr == nil && record != nil {
			baseURL = record.BaseURL
		}
	}
	if baseURL == "" {
		return localFail(stderr, journal.Usagef("no --base-url given and no run record found; start the sidecar with lin local start"))
	}
	budget, err := localParsedSeconds("--timeout", flags.values["timeout"], 30)
	if err != nil {
		return localFail(stderr, err)
	}
	maxTokens, err := localOptionalInt("--max-tokens", flags.values["max-tokens"])
	if err != nil {
		return localFail(stderr, err)
	}
	if maxTokens == 0 {
		maxTokens = 32
	}
	ctx, cancel := context.WithTimeout(context.Background(), budget)
	defer cancel()
	health, healthErr := local.ProbeHealth(ctx, nil, baseURL)
	if healthErr != nil {
		return localFail(stderr, healthErr)
	}
	models, modelsErr := local.ProbeModels(ctx, nil, baseURL)
	if modelsErr != nil {
		return localFail(stderr, modelsErr)
	}
	output := map[string]any{"baseUrl": health.BaseURL, "health": health, "models": models}
	modelID := strings.TrimSpace(flags.values["model"])
	if modelID == "" {
		if len(models) > 0 {
			modelID = models[0]
		} else {
			modelID = local.DefaultAlias
		}
	}
	if prompt := flags.values["prompt"]; strings.TrimSpace(prompt) != "" {
		probe, probeErr := local.ProbeMessage(ctx, nil, health.BaseURL, modelID, prompt, maxTokens)
		if probeErr != nil {
			return localFail(stderr, probeErr)
		}
		output["message"] = probe
	}
	if flags.bools["json"] {
		return writeJSON(stdout, stderr, output)
	}
	printField(stdout, "base-url", health.BaseURL)
	printField(stdout, "health", fmt.Sprintf("%s HTTP %d (%d ms)", health.Status, health.HTTPStatus, health.LatencyMS))
	printField(stdout, "models", strings.Join(models, ", "))
	if message, ok := output["message"].(local.MessageProbe); ok {
		printField(stdout, "prompt-model", message.Model)
		printField(stdout, "prompt-text", strings.TrimSpace(message.Text))
		printField(stdout, "prompt-tokens", fmt.Sprintf("%d in / %d out in %d ms", message.InputTokens, message.OutputTokens, message.ElapsedMillis))
	}
	printField(stdout, "RESULT", "OK")
	return exitOK
}

// localProgress throttles download progress output.
type localProgress struct {
	out  io.Writer
	last time.Time
}

// newLocalProgress returns a progress reporter on stderr.
func newLocalProgress(stderr io.Writer) *localProgress {
	return &localProgress{out: stderr}
}

// report prints at most one line per 750 ms (plus the final 100% line).
func (progress *localProgress) report(event local.Progress) {
	now := time.Now()
	if event.Percent < 100 && now.Sub(progress.last) < 750*time.Millisecond {
		return
	}
	progress.last = now
	total := ""
	if event.Total > 0 {
		total = " / " + formatBytes(event.Total)
	}
	fmt.Fprintf(progress.out, "  %s%s (%.1f%%, %.1f MiB/s)\n",
		formatBytes(event.Bytes), total, event.Percent, event.BytesPerSecond/(1<<20))
}

// formatBytes renders a byte count in binary units.
func formatBytes(bytes int64) string {
	switch {
	case bytes >= 1<<30:
		return fmt.Sprintf("%.2f GiB", float64(bytes)/(1<<30))
	case bytes >= 1<<20:
		return fmt.Sprintf("%.1f MiB", float64(bytes)/(1<<20))
	case bytes >= 1<<10:
		return fmt.Sprintf("%.1f KiB", float64(bytes)/(1<<10))
	}
	return fmt.Sprintf("%d B", bytes)
}

// formatLocalArgs renders an argv for display, quoting arguments with spaces.
func formatLocalArgs(args []string) string {
	quoted := make([]string, len(args))
	for index, argument := range args {
		if strings.ContainsAny(argument, " \t") {
			quoted[index] = `"` + strings.ReplaceAll(argument, `"`, `\"`) + `"`
			continue
		}
		quoted[index] = argument
	}
	return strings.Join(quoted, " ")
}

// localOptionalInt parses an optional non-negative integer flag (0 when absent).
func localOptionalInt(name, value string) (int, error) {
	if strings.TrimSpace(value) == "" {
		return 0, nil
	}
	number, err := strconv.Atoi(value)
	if err != nil || number < 0 {
		return 0, journal.Usagef("option %s must be a non-negative integer (got %q)", name, value)
	}
	return number, nil
}

// localGPULayers parses --gpu-layers and reports whether the operator supplied
// it, so a CUDA variant can default to 99 while an explicit 0 stays CPU-resident.
func localGPULayers(flags *parsedFlags) (int, bool, error) {
	value, present := flags.values["gpu-layers"]
	if !present || strings.TrimSpace(value) == "" {
		return 0, false, nil
	}
	layers, err := localOptionalInt("--gpu-layers", value)
	if err != nil {
		return 0, false, err
	}
	return layers, true, nil
}

// localParsedSeconds parses an optional positive seconds flag into a duration.
func localParsedSeconds(name, value string, fallback int) (time.Duration, error) {
	if strings.TrimSpace(value) == "" {
		return time.Duration(fallback) * time.Second, nil
	}
	seconds, err := strconv.Atoi(value)
	if err != nil || seconds <= 0 {
		return 0, journal.Usagef("option %s must be a positive integer of seconds (got %q)", name, value)
	}
	return time.Duration(seconds) * time.Second, nil
}
