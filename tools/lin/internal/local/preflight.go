package local

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/linhome/lin/internal/journal"
)

// Preflight is the openset-style check-before-you-download / check-before-you-
// load discipline (`lin/local-m12-preflight`; docs/LOCAL-RUNTIME.md section 12).
//
// A fetch runs the fetch phase before it resolves or downloads anything: the
// artifact size, the pinned revision and SHA-256, the recorded license and URL,
// the cache fence, and the free disk the bytes will occupy (margin included).
// A start runs the start phase before it launches the child: the RAM floor
// (weights + KV at the requested context + runtime overhead + margin), the
// loopback/live-port/live-home guards, the artifact size and digest, the
// engine family / minimum engine build / quantization format / required flags
// compatibility between the model and the runtime, the context window, and the
// installed llama-server build when the executable is already present.
//
// Every check is a data record, not a log line: RunPreflight returns a report
// with PASS/WARN/FAIL rows that `lin local check --json` prints verbatim, and a
// failure carries the same classified error the CLI maps onto the shared exit
// contract (1 runtime, 2 usage, 3 data/verification, 4 safety refusal). Warnings
// never block; they are the honest "this is not covered or not verifiable"
// surface.
//
// The checks are deliberately local: no network call, no download, no write.
// The only side effect is executing an already-present llama-server binary with
// --version in the start phase (skipped by --dry-run and by callers that are
// about to verify the artifact anyway).

// CheckPhase is when a preflight check runs.
type CheckPhase string

const (
	// PhaseFetch is the pre-download phase.
	PhaseFetch CheckPhase = "fetch"
	// PhaseStart is the pre-launch phase.
	PhaseStart CheckPhase = "start"
	// PhaseAll runs both phases.
	PhaseAll CheckPhase = "all"
)

// CheckStatus is the outcome of one check. WARN does not block; FAIL does.
type CheckStatus string

const (
	StatusPass CheckStatus = "PASS"
	StatusWarn CheckStatus = "WARN"
	StatusFail CheckStatus = "FAIL"
)

// CheckClass maps a failure onto the CLI exit contract used by every `lin local`
// command: 1 runtime, 2 usage/invalid input, 3 verification/data, 4 refusal.
type CheckClass string

const (
	ClassRuntime CheckClass = "runtime"
	ClassUsage   CheckClass = "usage"
	ClassData    CheckClass = "data"
	ClassRefusal CheckClass = "refusal"
)

// Check names. They are stable because `lin local check --json` is a machine
// interface; tests and operators match on them.
const (
	CheckModelIdentity    = "model_identity"
	CheckArtifactSize     = "artifact_size"
	CheckRevisionPinned   = "revision_pinned"
	CheckSHA256Pinned     = "sha256_pinned"
	CheckLicenseRecorded  = "license_recorded"
	CheckArtifactURL      = "artifact_url"
	CheckCacheFence       = "cache_fence"
	CheckDiskSpace        = "disk_space"
	CheckOfflineCache     = "offline_cache"
	CheckLoopbackHost     = "loopback_host"
	CheckLivePort         = "live_port"
	CheckLivePath         = "live_path"
	CheckModelArtifact    = "model_artifact"
	CheckRuntimeArtifact  = "runtime_artifact"
	CheckRuntimeRecord    = "runtime_record"
	CheckEngineFamily     = "engine_family"
	CheckEngineVersion    = "engine_version"
	CheckQuantization     = "quantization_format"
	CheckRequiredFlags    = "required_flags"
	CheckRAMFloor         = "ram_floor"
	CheckPortAvailable    = "port_available"
	CheckContextWindow    = "context_window"
	CheckGPULayers        = "gpu_layers"
	CheckGPUProbe         = "gpu_probe"
	CheckGPUCompatibility = "gpu_compatibility"
	CheckGPUVramFloor     = "gpu_vram_floor"
)

// PreflightCheck is one compatibility check. RequiredBytes, AvailableBytes, and
// ShortfallBytes are set for the resource checks (disk and RAM) so a caller can
// report the exact shortfall; the human detail carries the same numbers.
type PreflightCheck struct {
	Name           string      `json:"name"`
	Phase          CheckPhase  `json:"phase"`
	Status         CheckStatus `json:"status"`
	Class          CheckClass  `json:"class,omitempty"`
	Detail         string      `json:"detail"`
	RequiredBytes  int64       `json:"requiredBytes,omitempty"`
	AvailableBytes int64       `json:"availableBytes,omitempty"`
	ShortfallBytes int64       `json:"shortfallBytes,omitempty"`
}

// PreflightReport is the settled outcome of one preflight run.
type PreflightReport struct {
	Phase          string           `json:"phase"`
	Model          string           `json:"model,omitempty"`
	RuntimeVariant string           `json:"runtimeVariant,omitempty"`
	GPULayers      int              `json:"gpuLayers"`
	GPU            *GPUInfo         `json:"gpu,omitempty"`
	Checks         []PreflightCheck `json:"checks"`
}

// OK reports whether no check failed.
func (report PreflightReport) OK() bool { return len(report.Failures()) == 0 }

// Failures returns the FAIL rows in report order.
func (report PreflightReport) Failures() []PreflightCheck {
	return report.checksWithStatus(StatusFail)
}

// Warnings returns the WARN rows in report order.
func (report PreflightReport) Warnings() []PreflightCheck {
	return report.checksWithStatus(StatusWarn)
}

// Summary is the one-line operator summary ("OK", "OK (n warnings)",
// "FAILED (n failures, m warnings)").
func (report PreflightReport) Summary() string {
	failures := len(report.Failures())
	warnings := len(report.Warnings())
	switch {
	case failures > 0:
		return fmt.Sprintf("FAILED (%d failure(s), %d warning(s))", failures, warnings)
	case warnings > 0:
		return fmt.Sprintf("OK (%d warning(s))", warnings)
	default:
		return "OK"
	}
}

// Err returns the first blocking failure as the classified error type the CLI
// exit contract understands (usage, data, refusal, or an unclassified runtime
// error). A report with no failures returns nil.
func (report PreflightReport) Err() error {
	for _, check := range report.Checks {
		if check.Status != StatusFail {
			continue
		}
		switch check.Class {
		case ClassUsage:
			return journal.Usagef("local preflight (%s): %s", check.Name, check.Detail)
		case ClassData:
			return journal.Dataf("local preflight (%s): %s", check.Name, check.Detail)
		case ClassRefusal:
			return journal.Refusalf("local preflight (%s): %s", check.Name, check.Detail)
		default:
			return fmt.Errorf("local preflight (%s): %s", check.Name, check.Detail)
		}
	}
	return nil
}

// checksWithStatus filters the report rows by status.
func (report PreflightReport) checksWithStatus(status CheckStatus) []PreflightCheck {
	matches := make([]PreflightCheck, 0, len(report.Checks))
	for _, check := range report.Checks {
		if check.Status == status {
			matches = append(matches, check)
		}
	}
	return matches
}

// add appends one row.
func (report *PreflightReport) add(check PreflightCheck) {
	report.Checks = append(report.Checks, check)
}

// pass records a satisfied check.
func (report *PreflightReport) pass(name string, phase CheckPhase, detail string) {
	report.add(PreflightCheck{Name: name, Phase: phase, Status: StatusPass, Detail: detail})
}

// passResource records a satisfied resource check with its numbers.
func (report *PreflightReport) passResource(name string, phase CheckPhase, detail string, required, available int64) {
	report.add(PreflightCheck{
		Name: name, Phase: phase, Status: StatusPass, Detail: detail,
		RequiredBytes: required, AvailableBytes: available,
	})
}

// warn records a non-blocking check: unknown metadata, an unavailable probe, or
// a capability the preflight cannot verify.
func (report *PreflightReport) warn(name string, phase CheckPhase, detail string) {
	report.add(PreflightCheck{Name: name, Phase: phase, Status: StatusWarn, Detail: detail})
}

// fail records a blocking check.
func (report *PreflightReport) fail(name string, phase CheckPhase, class CheckClass, detail string) {
	report.add(PreflightCheck{Name: name, Phase: phase, Status: StatusFail, Class: class, Detail: detail})
}

// failResource records a blocking resource check with the exact shortfall.
func (report *PreflightReport) failResource(name string, phase CheckPhase, class CheckClass, required, available int64, detail string) {
	shortfall := required - available
	if shortfall < 0 {
		shortfall = 0
	}
	report.add(PreflightCheck{
		Name: name, Phase: phase, Status: StatusFail, Class: class, Detail: detail,
		RequiredBytes: required, AvailableBytes: available, ShortfallBytes: shortfall,
	})
}

// HostFacts are the machine probes a preflight needs. Every field is optional:
// nil falls back to the real platform probe. Tests replace them so no real
// disk, memory, port, or child process is required.
type HostFacts struct {
	// DiskFree returns the free bytes on the volume holding path.
	DiskFree func(path string) (int64, error)
	// MemoryAvailable returns the physical memory available to the process now.
	MemoryAvailable func() (int64, error)
	// PortFree reports whether a loopback TCP port can be bound right now.
	PortFree func(port int) bool
	// VersionProbe runs `<exe> --version` and returns its combined output.
	VersionProbe func(ctx context.Context, exe string) (string, error)
	// GPU probes the NVIDIA GPU for a CUDA start. nil falls back to the real
	// nvidia-smi/WMI/proc probe; tests inject a fixed GPUInfo (or an error).
	GPU func(ctx context.Context) (GPUInfo, error)
}

// diskFree probes free disk space.
func (facts HostFacts) diskFree(path string) (int64, error) {
	if facts.DiskFree != nil {
		return facts.DiskFree(path)
	}
	return FreeDiskSpaceBytes(path)
}

// memoryAvailable probes available physical memory.
func (facts HostFacts) memoryAvailable() (int64, error) {
	if facts.MemoryAvailable != nil {
		return facts.MemoryAvailable()
	}
	return AvailableMemoryBytes()
}

// portFree probes loopback port availability.
func (facts HostFacts) portFree(port int) bool {
	if facts.PortFree != nil {
		return facts.PortFree(port)
	}
	return PortFree(port)
}

// versionProbe executes the llama-server version probe.
func (facts HostFacts) versionProbe(ctx context.Context, exe string) (string, error) {
	if facts.VersionProbe != nil {
		return facts.VersionProbe(ctx, exe)
	}
	return probeServerVersion(ctx, exe)
}

// gpu probes the NVIDIA GPU for the CUDA preflight.
func (facts HostFacts) gpu(ctx context.Context) (GPUInfo, error) {
	if facts.GPU != nil {
		return facts.GPU(ctx)
	}
	return ProbeGPU(ctx, DefaultGPUProbe()), nil
}

// PreflightOptions tunes one preflight run. The zero value is the production
// configuration.
type PreflightOptions struct {
	// Host overrides the platform probes (tests).
	Host HostFacts
	// VerifyDigest hashes a present model artifact against the pinned SHA-256.
	// NewServer leaves it off because VerifyFile follows immediately; the
	// `lin local check` command turns it on.
	VerifyDigest bool
	// SkipVersionProbe skips executing the llama-server binary (dry runs).
	SkipVersionProbe bool
}

// hostFacts returns the effective probes.
func (options PreflightOptions) hostFacts() HostFacts { return options.Host }

// PreflightRequest describes the fetch or start that is about to happen.
type PreflightRequest struct {
	// Phase selects which checks run (PhaseFetch, PhaseStart, or PhaseAll).
	Phase CheckPhase
	// Cache is the local runtime state root.
	Cache *Cache
	// Model is the pinned (or explicit) model descriptor. It may be nil when
	// only a --model-path is planned.
	Model *ModelSpec
	// ModelPath is the planned model file (default: the cache path for Model).
	ModelPath string
	// RuntimeVariant is the selected llama.cpp build.
	RuntimeVariant *RuntimeVariant
	// RuntimeTag is the llama.cpp release tag (default: ReleaseTag).
	RuntimeTag string
	// ServerExe is the planned llama-server executable (default: the cache path).
	ServerExe string
	// Host is the planned bind host (default: loopback).
	Host string
	// Port is the planned loopback port (0 = ephemeral).
	Port int
	// CtxSize is the planned -c window (0 = the preset/default).
	CtxSize int
	// GPULayers is the planned -ngl value; GPULayersSet distinguishes an
	// explicit 0 from "not supplied" (a CUDA variant then defaults to
	// DefaultGPULayers).
	GPULayers    int
	GPULayersSet bool
	// ExtraArgs are operator-supplied llama-server arguments (after --).
	ExtraArgs []string
	// Offline refuses any download; the fetch preflight then insists on a
	// present cache.
	Offline bool
	// AllowUnpinned is the explicit opt-in for an artifact with no SHA-256.
	AllowUnpinned bool
	// IncludeRuntime makes the fetch disk check count the runtime archive.
	IncludeRuntime bool
	// Options overrides host probes and artifact checks.
	Options PreflightOptions
}

// RunPreflight runs the requested checks and returns the report. It never
// returns an error itself: every blocking condition is a FAIL row whose Err()
// carries the classified error for the CLI exit contract.
func RunPreflight(ctx context.Context, request PreflightRequest) PreflightReport {
	if ctx == nil {
		ctx = context.Background()
	}
	phase := request.Phase
	if phase == "" {
		phase = PhaseAll
	}
	report := PreflightReport{Phase: string(phase), Model: request.modelName()}
	if request.RuntimeVariant != nil {
		report.RuntimeVariant = request.RuntimeVariant.Name
	}
	switch phase {
	case PhaseFetch, PhaseStart, PhaseAll:
	default:
		report.fail(CheckModelIdentity, PhaseAll, ClassUsage,
			fmt.Sprintf("unknown preflight phase %q (want fetch, start, or all)", phase))
		return report
	}
	if phase == PhaseFetch || phase == PhaseAll {
		appendFetchChecks(&report, request)
	}
	if phase == PhaseStart || phase == PhaseAll {
		report.GPULayers = resolvedGPULayers(request, request.RuntimeVariant)
		appendStartChecks(ctx, &report, request)
	}
	return report
}

// modelName is the report label for the planned model.
func (request PreflightRequest) modelName() string {
	if request.Model != nil {
		return request.Model.Name
	}
	if base := filepath.Base(strings.TrimSpace(request.ModelPath)); base != "." && base != "" {
		return base
	}
	return ""
}

// appendFetchChecks runs the pre-download checks.
func appendFetchChecks(report *PreflightReport, request PreflightRequest) {
	spec := request.Model
	if spec == nil {
		report.pass(CheckModelIdentity, PhaseFetch, "no model descriptor supplied; nothing to fetch")
		return
	}
	if err := spec.Validate(); err != nil {
		report.fail(CheckModelIdentity, PhaseFetch, classForError(err), cleanDetail(err))
	} else {
		report.pass(CheckModelIdentity, PhaseFetch,
			fmt.Sprintf("%s: %s/%s @ %s", spec.Name, spec.Repo, spec.File, revisionOr(spec.Revision)))
	}

	// Artifact size: the pinned byte count is what the disk check and the
	// resolver cross-check use.
	switch {
	case spec.Size > 0:
		report.pass(CheckArtifactSize, PhaseFetch, "pinned size "+formatByteCount(spec.Size))
	case spec.FromRegistry:
		report.fail(CheckArtifactSize, PhaseFetch, ClassData, "the registry entry records no pinned artifact size")
	default:
		report.warn(CheckArtifactSize, PhaseFetch, "artifact size unknown; the preflight cannot size the download (pass --size)")
	}

	// Revision: a digest-pinned artifact on a mutable ref is safe because the
	// SHA-256 is the trust anchor; a mutable ref with no digest is not.
	digest := strings.ToLower(strings.TrimSpace(spec.SHA256))
	pinnedDigest := isHex(digest, 64, 64)
	revision := strings.TrimSpace(spec.Revision)
	mutableRevision := revision == "" || isMutableRevision(revision)
	switch {
	case revision == "" && spec.FromRegistry:
		report.fail(CheckRevisionPinned, PhaseFetch, ClassData, "the registry entry records no repository revision")
	case mutableRevision && pinnedDigest:
		report.warn(CheckRevisionPinned, PhaseFetch,
			fmt.Sprintf("revision %q is a mutable ref; the pinned SHA-256 is the trust anchor", revisionOr(revision)))
	case mutableRevision && request.AllowUnpinned:
		report.warn(CheckRevisionPinned, PhaseFetch,
			fmt.Sprintf("revision %q is a mutable ref and no SHA-256 is pinned; this fetch is explicitly unpinned", revisionOr(revision)))
	case mutableRevision:
		report.fail(CheckRevisionPinned, PhaseFetch, ClassData,
			fmt.Sprintf("revision %q is a mutable ref and no SHA-256 is pinned; the artifact identity cannot be established", revisionOr(revision)))
	default:
		report.pass(CheckRevisionPinned, PhaseFetch, "revision "+revision+" is a fixed ref")
	}

	// Pinned SHA-256.
	switch {
	case digest == "" && request.AllowUnpinned:
		report.warn(CheckSHA256Pinned, PhaseFetch, "no pinned SHA-256; --allow-unpinned records the computed digest")
	case digest == "":
		report.fail(CheckSHA256Pinned, PhaseFetch, ClassData,
			"no pinned SHA-256; refusing to fetch an unpinned artifact without --allow-unpinned")
	case !pinnedDigest:
		report.fail(CheckSHA256Pinned, PhaseFetch, ClassData,
			fmt.Sprintf("malformed pinned SHA-256 %q (want 64 hex characters)", spec.SHA256))
	default:
		report.pass(CheckSHA256Pinned, PhaseFetch, "pinned SHA-256 "+digest)
	}

	// License and the URL it was read from are registry metadata, not a legal
	// guarantee; a preset without them is a registry defect, a custom artifact
	// is only a warning.
	if spec.FromRegistry {
		license := strings.TrimSpace(spec.License)
		switch {
		case license == "":
			report.fail(CheckLicenseRecorded, PhaseFetch, ClassData, "the registry entry records no license")
		case !isHTTPSURL(spec.LicenseURL):
			report.fail(CheckLicenseRecorded, PhaseFetch, ClassData,
				fmt.Sprintf("license %s is recorded without a usable HTTPS license URL (%q)", license, spec.LicenseURL))
		default:
			report.pass(CheckLicenseRecorded, PhaseFetch, fmt.Sprintf("%s (%s)", license, strings.TrimSpace(spec.LicenseURL)))
		}
	} else {
		report.warn(CheckLicenseRecorded, PhaseFetch, "no license recorded for this custom artifact (operator-supplied)")
	}

	// The resolve URL must be the pinned HTTPS artifact URL.
	if err := validateArtifactURL(spec.ResolveURL(), true); err != nil {
		report.fail(CheckArtifactURL, PhaseFetch, classForError(err), cleanDetail(err))
	} else {
		report.pass(CheckArtifactURL, PhaseFetch, spec.ResolveURL())
	}

	// Cache fence and destination.
	destination := strings.TrimSpace(request.ModelPath)
	if destination == "" && request.Cache != nil {
		destination = request.Cache.ModelPath(*spec)
	}
	if request.Cache == nil {
		report.fail(CheckCacheFence, PhaseFetch, ClassUsage, "a cache root is required to preflight a fetch")
	} else if _, err := SafePath(destination, "model destination"); err != nil {
		report.fail(CheckCacheFence, PhaseFetch, classForError(err), cleanDetail(err))
	} else {
		report.pass(CheckCacheFence, PhaseFetch, destination)
	}

	// Offline trust: only a present cached file can satisfy it.
	if request.Offline {
		appendOfflineCheck(report, spec, destination)
		return
	}
	appendDiskCheck(report, request, spec, destination)
}

// appendOfflineCheck is the fetch preflight for --offline: nothing may be
// downloaded, so the cache must already hold the artifact.
func appendOfflineCheck(report *PreflightReport, spec *ModelSpec, destination string) {
	switch {
	case destination == "":
		report.fail(CheckOfflineCache, PhaseFetch, ClassData, "offline: no cache destination could be resolved")
	case cachedArtifactPresent(destination, spec.Size):
		report.pass(CheckOfflineCache, PhaseFetch, "offline: cached artifact present ("+destination+")")
	default:
		report.fail(CheckOfflineCache, PhaseFetch, ClassData,
			fmt.Sprintf("offline: %s is not in the cache and --offline refuses to download it; fetch it with: lin local fetch --model %s", destination, spec.Name))
	}
}

// appendDiskCheck is the fetch preflight for free disk: the bytes still missing
// (resume accounted) plus the runtime archive when one will be installed, plus a
// fixed safety margin.
func appendDiskCheck(report *PreflightReport, request PreflightRequest, spec *ModelSpec, destination string) {
	if report.hasFailure(CheckCacheFence) {
		return
	}
	// An already-cached artifact needs no download space. A cached file that
	// later fails its digest is removed before the re-download, freeing exactly
	// the bytes the re-download writes, so this is not an under-count.
	artifactBytes := int64(0)
	if !cachedArtifactPresent(destination, spec.Size) {
		if spec.Size <= 0 {
			report.warn(CheckDiskSpace, PhaseFetch, "artifact size unknown; free disk cannot be preflighted (the downloader still checks as it writes)")
			return
		}
		artifactBytes = spec.Size
		part := sizeOf(destination + ".part")
		if part > 0 && part < artifactBytes {
			artifactBytes -= part
		}
	}
	runtimeBytes := int64(0)
	if request.IncludeRuntime && request.RuntimeVariant != nil && request.Cache != nil {
		variant := request.RuntimeVariant
		tag := runtimeTagForVariant(request.RuntimeTag, variant)
		if !runtimeArtifactsComplete(request.Cache, tag, *variant) {
			downloads := request.Cache.DownloadsRoot()
			if variant.Size > 0 && sizeOf(filepath.Join(downloads, variant.AssetName)) != variant.Size {
				runtimeBytes += variant.Size
			}
			if variant.HasCompanion() && variant.CompanionSize > 0 &&
				sizeOf(filepath.Join(downloads, variant.CompanionAssetName)) != variant.CompanionSize {
				runtimeBytes += variant.CompanionSize
			}
		}
	}
	required := artifactBytes + runtimeBytes
	if required <= 0 {
		report.pass(CheckDiskSpace, PhaseFetch, "the artifact is already cached ("+destination+"); no download space is needed")
		return
	}
	var breakdown string
	switch {
	case artifactBytes > 0 && runtimeBytes > 0:
		breakdown = fmt.Sprintf("%s for the artifact + %s for the runtime archive(s)", formatByteCount(artifactBytes), formatByteCount(runtimeBytes))
	case runtimeBytes > 0:
		breakdown = fmt.Sprintf("%s for the runtime archive(s)", formatByteCount(runtimeBytes))
	default:
		breakdown = fmt.Sprintf("%s for the artifact", formatByteCount(artifactBytes))
	}
	needed := required + DiskSafetyMarginBytes
	probePath := diskProbePath(destination)
	free, err := request.Options.hostFacts().diskFree(probePath)
	if err != nil {
		report.warn(CheckDiskSpace, PhaseFetch, "could not measure free disk space: "+cleanDetail(err))
		return
	}
	if free < needed {
		report.failResource(CheckDiskSpace, PhaseFetch, ClassRuntime, needed, free,
			fmt.Sprintf("free disk on %s is %s, the fetch needs %s (%s plus a %s margin): short by %s",
				probePath, formatByteCount(free), formatByteCount(needed), breakdown,
				formatByteCount(DiskSafetyMarginBytes), formatByteCount(needed-free)))
		return
	}
	report.passResource(CheckDiskSpace, PhaseFetch,
		fmt.Sprintf("free disk on %s is %s; the fetch needs %s (%s plus a %s margin)",
			probePath, formatByteCount(free), formatByteCount(needed), breakdown,
			formatByteCount(DiskSafetyMarginBytes)),
		needed, free)
}

// appendStartChecks runs the pre-launch checks.
func appendStartChecks(ctx context.Context, report *PreflightReport, request PreflightRequest) {
	facts := request.Options.hostFacts()
	spec := request.Model
	variant := request.RuntimeVariant
	tag := runtimeTagForVariant(request.RuntimeTag, variant)

	// Resolve the planned paths once; every later check uses the same values.
	modelPath := strings.TrimSpace(request.ModelPath)
	if modelPath == "" && spec != nil && request.Cache != nil {
		modelPath = request.Cache.ModelPath(*spec)
	}
	serverExe := strings.TrimSpace(request.ServerExe)
	if serverExe == "" && variant != nil && request.Cache != nil {
		serverExe = request.Cache.ServerExe(tag, variant.Name)
	}

	// Loopback-only bind contract.
	if host, err := ValidateHost(request.Host); err != nil {
		report.fail(CheckLoopbackHost, PhaseStart, classForError(err), cleanDetail(err))
	} else {
		report.pass(CheckLoopbackHost, PhaseStart, "the sidecar binds loopback only ("+host+")")
	}

	// Live DSH web port and privileged ports are never bound.
	switch {
	case request.Port <= 0:
		report.pass(CheckLivePort, PhaseStart, "no explicit port; an ephemeral loopback port will be allocated")
	case request.Port == LiveWebPort:
		report.fail(CheckLivePort, PhaseStart, ClassRefusal,
			fmt.Sprintf("refusing port %d: it is the live DSH web port", request.Port))
	case request.Port < 1024:
		report.fail(CheckLivePort, PhaseStart, ClassRefusal,
			fmt.Sprintf("refusing privileged port %d; the local runtime never binds a reserved port", request.Port))
	default:
		report.pass(CheckLivePort, PhaseStart, fmt.Sprintf("port %d is not the live DSH web port", request.Port))
	}

	// No planned path may overlap a live home.
	livePathError := ""
	plannedPaths := make([]string, 0, 3)
	for _, path := range []string{modelPath, serverExe} {
		if strings.TrimSpace(path) == "" {
			continue
		}
		plannedPaths = append(plannedPaths, path)
		if _, err := SafePath(path, "local runtime path"); err != nil && livePathError == "" {
			livePathError = cleanDetail(err)
		}
	}
	if request.Cache != nil {
		plannedPaths = append(plannedPaths, request.Cache.Root())
	}
	if livePathError != "" {
		report.fail(CheckLivePath, PhaseStart, ClassRefusal, livePathError)
	} else {
		report.pass(CheckLivePath, PhaseStart,
			fmt.Sprintf("no planned path overlaps a live home (%d path(s) fenced)", len(plannedPaths)))
	}

	appendModelArtifactCheck(report, request, spec, modelPath)
	appendRuntimeArtifactCheck(ctx, report, request, serverExe, tag)
	appendRuntimeRecordCheck(report, request, variant, tag, strings.TrimSpace(request.ServerExe) != "")
	appendEngineFamilyCheck(report, spec, variant)
	appendEngineVersionCheck(report, spec, tag)
	appendQuantizationCheck(report, spec, variant)
	appendRequiredFlagsCheck(report, spec, request.ExtraArgs)
	ctxSize := resolvedCtxSize(request, spec)
	gpuLayers := resolvedGPULayers(request, variant)
	report.GPULayers = gpuLayers
	var gpuInfo *GPUInfo
	if variant != nil && variant.GPU {
		probed, probeErr := facts.gpu(ctx)
		if probeErr != nil {
			probed = GPUInfo{Detected: false, Note: "GPU probe failed: " + cleanDetail(probeErr)}
		}
		gpuInfo = &probed
		report.GPU = gpuInfo
		appendGPUProbeChecks(report, variant, *gpuInfo)
	} else if gpuLayers > 0 {
		variantName := "none"
		if variant != nil {
			variantName = variant.Name
		}
		report.warn(CheckGPULayers, PhaseStart,
			fmt.Sprintf("runtime variant %s is not a CUDA build; -ngl %d is passed to llama-server but the CPU build ignores it (use --variant cuda on an NVIDIA GPU)", variantName, gpuLayers))
	}
	offload := applyGPUOffload(request, variant, spec, modelPath, ctxSize, gpuInfo)
	appendRAMFloorCheck(report, facts, offload)
	if variant != nil && variant.GPU {
		appendGPUVramFloorCheck(report, variant, offload, *gpuInfo)
	}
	appendPortAvailableCheck(report, request, facts)
	appendContextWindowCheck(report, spec, ctxSize)
}

// appendModelArtifactCheck verifies a present model file; a missing file is not
// a failure for `lin local check` because the start fetches it first.
func appendModelArtifactCheck(report *PreflightReport, request PreflightRequest, spec *ModelSpec, modelPath string) {
	if modelPath == "" {
		report.warn(CheckModelArtifact, PhaseStart, "no model path could be resolved; the start will refuse")
		return
	}
	info, err := os.Stat(modelPath)
	if err != nil {
		if os.IsNotExist(err) {
			if spec != nil {
				report.pass(CheckModelArtifact, PhaseStart, "not present yet; the start fetches the pinned preset first ("+modelPath+")")
			} else {
				report.fail(CheckModelArtifact, PhaseStart, ClassData,
					fmt.Sprintf("model file %s is missing and no pinned preset can fetch it", modelPath))
			}
			return
		}
		report.fail(CheckModelArtifact, PhaseStart, ClassRuntime, "stat model file: "+cleanDetail(err))
		return
	}
	if info.IsDir() {
		report.fail(CheckModelArtifact, PhaseStart, ClassData, "model path "+modelPath+" is a directory")
		return
	}
	size := info.Size()
	switch {
	case spec == nil:
		report.warn(CheckModelArtifact, PhaseStart,
			fmt.Sprintf("explicit model path %s has no pinned identity; its computed size and digest are recorded at start", modelPath))
	case spec.Size > 0 && size != spec.Size:
		report.fail(CheckModelArtifact, PhaseStart, ClassData,
			fmt.Sprintf("model file %s is %s, the pinned spec says %s (size mismatch)", modelPath, formatByteCount(size), formatByteCount(spec.Size)))
	case request.Options.VerifyDigest && strings.TrimSpace(spec.SHA256) != "":
		digest, hashErr := HashFile(modelPath)
		if hashErr != nil {
			report.fail(CheckModelArtifact, PhaseStart, ClassRuntime, "hash model file: "+cleanDetail(hashErr))
			return
		}
		if !strings.EqualFold(digest, strings.TrimSpace(spec.SHA256)) {
			report.fail(CheckModelArtifact, PhaseStart, ClassData,
				fmt.Sprintf("SHA-256 mismatch for %s: got %s, expected %s", modelPath, digest, spec.SHA256))
			return
		}
		report.pass(CheckModelArtifact, PhaseStart,
			fmt.Sprintf("model file %s verified: %s, sha256 %s", modelPath, formatByteCount(size), digest))
	case spec.Size > 0:
		report.pass(CheckModelArtifact, PhaseStart,
			fmt.Sprintf("model file %s is %s, matching the pinned size; the digest is verified before launch", modelPath, formatByteCount(size)))
	default:
		report.pass(CheckModelArtifact, PhaseStart, fmt.Sprintf("model file %s is present (%s); no pinned size to compare", modelPath, formatByteCount(size)))
	}
}

// appendRuntimeArtifactCheck verifies the installed llama-server build against
// the pinned release tag. A missing executable is expected before an install;
// an unreadable version is a warning, a wrong build is a refusal.
func appendRuntimeArtifactCheck(ctx context.Context, report *PreflightReport, request PreflightRequest, serverExe, tag string) {
	if serverExe == "" {
		report.warn(CheckRuntimeArtifact, PhaseStart, "no llama-server executable path could be resolved")
		return
	}
	if !isFile(serverExe) {
		report.pass(CheckRuntimeArtifact, PhaseStart, "not installed yet; the start installs the pinned runtime first ("+serverExe+")")
		return
	}
	if request.Options.SkipVersionProbe {
		report.pass(CheckRuntimeArtifact, PhaseStart, "llama-server is present; the version probe was skipped")
		return
	}
	output, err := request.Options.hostFacts().versionProbe(ctx, serverExe)
	if err != nil {
		report.warn(CheckRuntimeArtifact, PhaseStart, "could not determine the llama-server version: "+cleanDetail(err))
		return
	}
	build, version, recognized := ParseServerVersion(output)
	if !recognized {
		report.warn(CheckRuntimeArtifact, PhaseStart,
			"the llama-server version output was not recognised: "+truncate(strings.TrimSpace(firstLine(output)), 200))
		return
	}
	wanted, wantedKnown := ParseEngineBuild(tag)
	switch {
	case build <= 0:
		report.pass(CheckRuntimeArtifact, PhaseStart, "llama-server version "+version+" (no numeric build to compare with "+tag+")")
	case !wantedKnown:
		report.warn(CheckRuntimeArtifact, PhaseStart,
			fmt.Sprintf("cannot compare the llama-server build %d with runtime tag %q (no numeric build)", build, tag))
	case build != wanted:
		report.fail(CheckRuntimeArtifact, PhaseStart, ClassData,
			fmt.Sprintf("the installed llama-server reports build %d (%s) but runtime tag %q is build %d; reinstall with: lin local fetch --runtime --force",
				build, version, tag, wanted))
	default:
		report.pass(CheckRuntimeArtifact, PhaseStart,
			fmt.Sprintf("llama-server build %d matches the pinned runtime tag %s", build, tag))
	}
}

// appendRuntimeRecordCheck refuses an installed runtime whose recorded zip
// digest contradicts the pinned registry digest (a wrong engine artifact).
func appendRuntimeRecordCheck(report *PreflightReport, request PreflightRequest, variant *RuntimeVariant, tag string, explicitExe bool) {
	if request.Cache == nil || variant == nil {
		report.pass(CheckRuntimeRecord, PhaseStart, "no runtime variant selected; the install-record check was skipped")
		return
	}
	if explicitExe {
		report.pass(CheckRuntimeRecord, PhaseStart, "an explicit llama-server executable was named; the cache install record does not apply")
		return
	}
	record := readRuntimeRecord(request.Cache.RuntimeRecordPath(tag, variant.Name))
	root := request.Cache.RuntimeDir(tag, variant.Name)
	exePresent := isFile(filepath.Join(root, ServerExecutableName))
	companionMarker := strings.TrimSpace(variant.CompanionMarker)
	companionPresent := companionMarker == "" || isFile(filepath.Join(root, companionMarker))
	switch {
	case record == nil || strings.TrimSpace(record.ZipSHA256) == "":
		if variant.HasCompanion() && exePresent && !companionPresent {
			report.warn(CheckRuntimeRecord, PhaseStart,
				fmt.Sprintf("the installed %s runtime has no %s marker; the start will install the %s companion archive automatically",
					variant.Name, companionMarker, variant.CompanionAssetName))
			return
		}
		report.pass(CheckRuntimeRecord, PhaseStart, "no conflicting runtime install record")
	case variant.Pinned && strings.TrimSpace(variant.SHA256) != "" &&
		!strings.EqualFold(record.ZipSHA256, variant.SHA256):
		report.fail(CheckRuntimeRecord, PhaseStart, ClassData,
			fmt.Sprintf("the installed %s runtime was built from zip sha256 %s, but the registry pins %s; remove %s or pass --force",
				variant.Name, record.ZipSHA256, variant.SHA256, root))
	case variant.HasCompanion() && strings.TrimSpace(record.CompanionZipSHA256) != "" &&
		variant.Pinned && strings.TrimSpace(variant.CompanionSHA256) != "" &&
		!strings.EqualFold(record.CompanionZipSHA256, variant.CompanionSHA256):
		report.fail(CheckRuntimeRecord, PhaseStart, ClassData,
			fmt.Sprintf("the installed %s runtime used cudart zip sha256 %s, but the registry pins %s; remove %s or pass --force",
				variant.Name, record.CompanionZipSHA256, variant.CompanionSHA256, root))
	case variant.HasCompanion() && exePresent && !companionPresent:
		report.warn(CheckRuntimeRecord, PhaseStart,
			fmt.Sprintf("the installed %s runtime is missing its CUDA runtime companion (%s); the start will install/repair the %s archive automatically",
				variant.Name, companionMarker, variant.CompanionAssetName))
	default:
		if variant.HasCompanion() {
			report.pass(CheckRuntimeRecord, PhaseStart, "runtime install record is consistent with the registry (including the cudart companion)")
		} else {
			report.pass(CheckRuntimeRecord, PhaseStart, "runtime install record is consistent with the registry")
		}
	}
}

// appendEngineFamilyCheck refuses an artifact that requires a different engine
// implementation than the selected runtime.
func appendEngineFamilyCheck(report *PreflightReport, spec *ModelSpec, variant *RuntimeVariant) {
	if spec != nil {
		if engine := strings.TrimSpace(spec.Engine); engine != "" && variant != nil {
			variantEngine := strings.TrimSpace(variant.Engine)
			switch {
			case variantEngine == "":
				report.warn(CheckEngineFamily, PhaseStart,
					fmt.Sprintf("runtime variant %q records no engine family; compatibility is unverified", variant.Name))
			case !strings.EqualFold(engine, variantEngine):
				report.fail(CheckEngineFamily, PhaseStart, ClassData,
					fmt.Sprintf("model %q requires the %s engine, but runtime variant %q is %s; refusing to load the artifact on an incompatible engine",
						spec.Name, engine, variant.Name, variantEngine))
			default:
				report.pass(CheckEngineFamily, PhaseStart,
					fmt.Sprintf("%s engine matches runtime variant %q", engine, variant.Name))
			}
			return
		}
		if engine := strings.TrimSpace(spec.Engine); engine != "" && variant == nil {
			report.warn(CheckEngineFamily, PhaseStart, "no runtime variant selected; engine compatibility is unverified")
			return
		}
		report.warn(CheckEngineFamily, PhaseStart, "the model records no engine family; compatibility is unverified")
		return
	}
	report.warn(CheckEngineFamily, PhaseStart, "engine compatibility unknown for an explicit model path (no registry entry)")
}

// appendEngineVersionCheck compares the model's minimum engine build with the
// selected release tag.
func appendEngineVersionCheck(report *PreflightReport, spec *ModelSpec, tag string) {
	if spec == nil || strings.TrimSpace(spec.MinEngineTag) == "" {
		report.pass(CheckEngineVersion, PhaseStart, "no minimum engine build recorded for this model")
		return
	}
	wanted, wantedKnown := ParseEngineBuild(spec.MinEngineTag)
	got, gotKnown := ParseEngineBuild(tag)
	switch {
	case !wantedKnown || !gotKnown:
		report.warn(CheckEngineVersion, PhaseStart,
			fmt.Sprintf("cannot compare minimum engine tag %q with runtime tag %q", spec.MinEngineTag, tag))
	case got < wanted:
		report.fail(CheckEngineVersion, PhaseStart, ClassData,
			fmt.Sprintf("model %q requires llama.cpp %s or newer, but runtime tag %q is older; an older stock build can load such an artifact without warning and return garbage",
				spec.Name, spec.MinEngineTag, tag))
	default:
		report.pass(CheckEngineVersion, PhaseStart,
			fmt.Sprintf("runtime tag %s satisfies the minimum engine %s", tag, spec.MinEngineTag))
	}
}

// appendQuantizationCheck refuses a quantization format the selected build is
// documented not to load safely.
func appendQuantizationCheck(report *PreflightReport, spec *ModelSpec, variant *RuntimeVariant) {
	if spec == nil {
		report.warn(CheckQuantization, PhaseStart, "quantization format unknown for an explicit model path")
		return
	}
	format := strings.TrimSpace(spec.Quant)
	switch {
	case format == "" && spec.FromRegistry:
		report.fail(CheckQuantization, PhaseStart, ClassData, "the registry entry records no quantization format")
	case format == "":
		report.warn(CheckQuantization, PhaseStart, "the model records no quantization format; compatibility is unverified")
	case variant == nil:
		report.warn(CheckQuantization, PhaseStart, "no runtime variant selected; quantization compatibility is unverified")
	case variant.RejectsFormat(format):
		report.fail(CheckQuantization, PhaseStart, ClassData,
			fmt.Sprintf("runtime variant %q cannot load the %q quantization safely; refusing before launch (the artifact requires an engine that implements its format)",
				variant.Name, format))
	default:
		report.pass(CheckQuantization, PhaseStart,
			fmt.Sprintf("quantization %q is accepted by runtime variant %q", format, variant.Name))
	}
}

// appendRequiredFlagsCheck verifies the launcher passes every flag the artifact
// requires.
func appendRequiredFlagsCheck(report *PreflightReport, spec *ModelSpec, extraArgs []string) {
	if spec == nil || len(spec.RequiredFlags) == 0 {
		report.pass(CheckRequiredFlags, PhaseStart, "no extra llama-server flags are required")
		return
	}
	covered := managedServerFlagSet(extraArgs)
	missing := make([]string, 0, len(spec.RequiredFlags))
	for _, flag := range spec.RequiredFlags {
		trimmed := strings.TrimSpace(flag)
		if trimmed == "" {
			continue
		}
		name, _, _ := strings.Cut(trimmed, "=")
		if covered[name] || covered[trimmed] {
			continue
		}
		missing = append(missing, trimmed)
	}
	if len(missing) > 0 {
		report.fail(CheckRequiredFlags, PhaseStart, ClassData,
			fmt.Sprintf("model %q requires llama-server flag(s) %s, but the launcher does not pass them; add them after -- : lin local start --model %s -- %s",
				spec.Name, strings.Join(missing, ", "), spec.Name, strings.Join(missing, " ")))
		return
	}
	report.pass(CheckRequiredFlags, PhaseStart,
		fmt.Sprintf("required flag(s) %s are covered by the managed argv or the operator extra args", strings.Join(spec.RequiredFlags, ", ")))
}

// appendRAMFloorCheck compares available physical memory with the start floor:
// weights + KV at the requested context + runtime overhead + safety margin. For
// a CUDA start the host floor is reduced by the share of weights and KV the
// offload plan moves to VRAM; with no GPU detected the full model stays counted
// in host RAM (the CUDA build has no offload target).
func appendRAMFloorCheck(report *PreflightReport, facts HostFacts, offload gpuOffloadPlan) {
	modelBytes := offload.modelBytes
	kvBytes := offload.kvBytes
	ctxSize := offload.ctxSize
	if modelBytes <= 0 {
		report.warn(CheckRAMFloor, PhaseStart, "RAM floor unknown: no pinned model size and no present model file")
		return
	}
	available, err := facts.memoryAvailable()
	if err != nil {
		report.warn(CheckRAMFloor, PhaseStart, "could not measure available memory: "+cleanDetail(err))
		return
	}
	if offload.applicable && offload.gpuLayers > 0 && offload.gpu != nil && offload.gpu.Detected {
		required := offload.hostRAMRequiredBytes()
		var breakdown string
		if offload.hostWeights == 0 && offload.hostKV == 0 {
			breakdown = fmt.Sprintf("%s runtime overhead + %s safety margin; %s",
				formatByteCount(RuntimeOverheadBytes), formatByteCount(RAMSafetyMarginBytes), offload.describeOffload())
		} else {
			breakdown = fmt.Sprintf("%s residual weights + %s residual KV at context %d + %s runtime overhead + %s safety margin; %s",
				formatByteCount(offload.hostWeights), formatByteCount(offload.hostKV), ctxSize,
				formatByteCount(RuntimeOverheadBytes), formatByteCount(RAMSafetyMarginBytes), offload.describeOffload())
		}
		if available < required {
			report.failResource(CheckRAMFloor, PhaseStart, ClassRuntime, required, available,
				fmt.Sprintf("available RAM is %s, the host start floor is %s (%s): short by %s",
					formatByteCount(available), formatByteCount(required), breakdown, formatByteCount(required-available)))
			return
		}
		report.passResource(CheckRAMFloor, PhaseStart,
			fmt.Sprintf("available RAM %s is above the %s host floor (%s)", formatByteCount(available), formatByteCount(required), breakdown),
			required, available)
		return
	}
	floor := modelBytes + kvBytes + RuntimeOverheadBytes
	required := floor + RAMSafetyMarginBytes
	extra := ""
	switch {
	case offload.applicable && offload.gpuLayers > 0:
		extra = fmt.Sprintf("; no NVIDIA GPU detected, so -ngl %d has no offload target and the full model is counted in host RAM", offload.gpuLayers)
	case offload.applicable:
		extra = "; gpu-layers 0: the model is host-RAM resident"
	}
	if available < required {
		report.failResource(CheckRAMFloor, PhaseStart, ClassRuntime, required, available,
			fmt.Sprintf("available RAM is %s, the start floor is %s (%s weights + %s KV at context %d + %s runtime overhead + %s safety margin): short by %s%s",
				formatByteCount(available), formatByteCount(required), formatByteCount(modelBytes),
				formatByteCount(kvBytes), ctxSize, formatByteCount(RuntimeOverheadBytes),
				formatByteCount(RAMSafetyMarginBytes), formatByteCount(required-available), extra))
		return
	}
	report.passResource(CheckRAMFloor, PhaseStart,
		fmt.Sprintf("available RAM %s is above the %s floor (%s weights + %s KV at context %d + %s runtime overhead + %s safety margin)%s",
			formatByteCount(available), formatByteCount(required), formatByteCount(modelBytes),
			formatByteCount(kvBytes), ctxSize, formatByteCount(RuntimeOverheadBytes),
			formatByteCount(RAMSafetyMarginBytes), extra),
		required, available)
}

// appendGPUProbeChecks records GPU detection and the runtime/GPU pairing (driver
// floor and compute-capability range). A missing GPU is a WARN, not a failure:
// the CPU path stays usable and the VRAM floor remains unchecked.
func appendGPUProbeChecks(report *PreflightReport, variant *RuntimeVariant, info GPUInfo) {
	if !info.Detected {
		note := strings.TrimSpace(info.Note)
		if note == "" {
			note = "no NVIDIA GPU detected"
		}
		report.warn(CheckGPUProbe, PhaseStart, note+"; GPU driver/VRAM checks are skipped and the CPU path (--variant cpu) is unaffected")
		report.warn(CheckGPUCompatibility, PhaseStart, "GPU/runtime compatibility skipped: no NVIDIA GPU detected")
		return
	}
	report.pass(CheckGPUProbe, PhaseStart, formatGPUIdentity(info))

	problems := make([]string, 0, 2)
	warnings := make([]string, 0, 2)
	problemClass := ClassRuntime
	addProblem := func(class CheckClass, text string) {
		if len(problems) == 0 {
			problemClass = class
		}
		problems = append(problems, text)
	}

	if minimum := strings.TrimSpace(variant.MinDriverVersion); minimum != "" {
		switch {
		case strings.TrimSpace(info.DriverVersion) == "":
			warnings = append(warnings, fmt.Sprintf("driver version unknown (need >= %s)", minimum))
		default:
			atLeast, known := versionAtLeast(info.DriverVersion, minimum)
			switch {
			case !known:
				warnings = append(warnings, fmt.Sprintf("driver version %q could not be compared with the %s minimum %s", info.DriverVersion, variant.Name, minimum))
			case !atLeast:
				addProblem(ClassRuntime, fmt.Sprintf("NVIDIA driver %s is older than %s's minimum %s; install a current NVIDIA driver", info.DriverVersion, variant.Name, minimum))
			}
		}
	}
	if strings.TrimSpace(variant.MinComputeCapability) != "" || strings.TrimSpace(variant.MaxComputeCapability) != "" {
		supported, verified, detail := checkComputeCapability(info.ComputeCapability, *variant)
		switch {
		case !verified:
			warnings = append(warnings, detail)
		case !supported:
			addProblem(ClassData, detail+"; "+gpuVariantHint(info.ComputeCapability, variant))
		}
	}
	switch {
	case len(problems) > 0:
		detail := strings.Join(problems, "; ")
		if len(warnings) > 0 {
			detail += " (also: " + strings.Join(warnings, "; ") + ")"
		}
		report.fail(CheckGPUCompatibility, PhaseStart, problemClass, detail)
	case len(warnings) > 0:
		report.warn(CheckGPUCompatibility, PhaseStart, "GPU/runtime compatibility could not be fully verified: "+strings.Join(warnings, "; "))
	default:
		passed := make([]string, 0, 2)
		if minimum := strings.TrimSpace(variant.MinDriverVersion); minimum != "" {
			passed = append(passed, fmt.Sprintf("driver %s meets the %s minimum %s", info.DriverVersion, variant.Name, minimum))
		}
		if strings.TrimSpace(variant.MinComputeCapability) != "" || strings.TrimSpace(variant.MaxComputeCapability) != "" {
			_, _, detail := checkComputeCapability(info.ComputeCapability, *variant)
			passed = append(passed, detail)
		}
		if len(passed) == 0 {
			passed = append(passed, "no driver or compute-capability bounds are recorded for this variant")
		}
		report.pass(CheckGPUCompatibility, PhaseStart, strings.Join(passed, "; "))
	}
}

// formatGPUIdentity renders the gpu_probe PASS detail.
func formatGPUIdentity(info GPUInfo) string {
	name := formatGPUName(info)
	facts := make([]string, 0, 5)
	if info.MemoryTotalBytes > 0 {
		facts = append(facts, formatByteCount(info.MemoryTotalBytes)+" VRAM total")
	}
	if info.MemoryFreeBytes > 0 {
		facts = append(facts, formatByteCount(info.MemoryFreeBytes)+" free")
	}
	if info.DriverVersion != "" {
		facts = append(facts, "driver "+info.DriverVersion)
	}
	if info.ComputeCapability != "" {
		facts = append(facts, "compute capability "+info.ComputeCapability)
	}
	if info.Source != "" {
		facts = append(facts, "source "+info.Source)
	}
	detail := name
	if len(facts) > 0 {
		detail += ": " + strings.Join(facts, ", ")
	}
	if note := strings.TrimSpace(info.Note); note != "" {
		detail += " (" + note + ")"
	}
	return detail
}

// gpuVariantHint suggests the right variant for a compute-capability mismatch.
func gpuVariantHint(capability string, variant *RuntimeVariant) string {
	if variant == nil {
		return "select a CUDA variant whose supported compute capability covers this GPU"
	}
	major, _, ok := parseComputeCapability(capability)
	if !ok {
		return "verify the GPU architecture against the selected runtime variant"
	}
	switch {
	case major >= 10 && variant.Name == "cuda-12.4":
		return "use --variant cuda-13.5: CUDA 13.5 carries Blackwell kernels while the pinned CUDA 12.4 build stops at Hopper (9.0)"
	case major >= 10 && variant.Name == "prism-cuda-12.4":
		return "the pinned PrismML fork has no CUDA 13.5 Windows build; run the ternary model on a pre-Blackwell GPU or use ternary-bonsai-2-27b-q2 (Q2_0) with --variant cuda-13.5"
	case major < 7 && variant.Name == "cuda-13.5":
		return "use --variant cuda-12.4: CUDA 13.5 dropped pre-Turing GPUs, while CUDA 12.4 covers compute 5.0-9.0"
	default:
		return "select a CUDA variant whose supported compute capability covers this GPU"
	}
}

// appendGPUVramFloorCheck compares free VRAM with the CUDA start floor:
// offloaded weights + offloaded KV at the requested context + VRAM overhead +
// VRAM safety margin. Insufficient VRAM is a refusal (exit 1); a missing GPU,
// unknown model size, or unreadable free-VRAM field is a WARN so the CPU path
// and an operator-supplied GPU probe are never blocked by a measurement gap.
func appendGPUVramFloorCheck(report *PreflightReport, variant *RuntimeVariant, plan gpuOffloadPlan, info GPUInfo) {
	if plan.gpuLayers <= 0 {
		report.pass(CheckGPUVramFloor, PhaseStart,
			"gpu-layers 0: no GPU offload requested, so no VRAM floor applies; weights and KV stay in host RAM (pass --gpu-layers 99 with a CUDA variant for the GPU path)")
		return
	}
	if !info.Detected {
		report.warn(CheckGPUVramFloor, PhaseStart, "VRAM floor skipped: no NVIDIA GPU detected; the CPU path (--variant cpu) is unaffected")
		return
	}
	if plan.modelBytes <= 0 {
		report.warn(CheckGPUVramFloor, PhaseStart, "VRAM floor unknown: no pinned model size and no present model file")
		return
	}
	if info.MemoryFreeBytes <= 0 {
		total := ""
		if info.MemoryTotalBytes > 0 {
			total = " (total " + formatByteCount(info.MemoryTotalBytes) + ")"
		}
		report.warn(CheckGPUVramFloor, PhaseStart, "free VRAM is unknown"+total+": nvidia-smi did not report memory.free, so the VRAM floor is skipped")
		return
	}
	required := plan.vramRequiredBytes()
	free := info.MemoryFreeBytes
	total := info.MemoryTotalBytes
	conservative := ""
	if plan.conservative {
		conservative = "; the block count is unknown, so the floor conservatively assumes the full model"
	}
	detail := fmt.Sprintf("%s; VRAM floor is %s (%s offloaded weights + %s offloaded KV at context %d + %s VRAM overhead + %s VRAM margin)%s; free VRAM is %s of %s total",
		plan.describeOffload(), formatByteCount(required), formatByteCount(plan.offloadedWeights),
		formatByteCount(plan.offloadedKV), plan.ctxSize, formatByteCount(VRAMOverheadBytes),
		formatByteCount(VRAMSafetyMarginBytes), conservative, formatByteCount(free), formatByteCount(total))
	if free < required {
		report.failResource(CheckGPUVramFloor, PhaseStart, ClassRuntime, required, free,
			detail+fmt.Sprintf(": short by %s; lower --ctx, pass a smaller --gpu-layers for partial offload, or choose a smaller quant/preset", formatByteCount(required-free)))
		return
	}
	report.passResource(CheckGPUVramFloor, PhaseStart, detail, required, free)
}

// appendPortAvailableCheck verifies an explicitly requested port is bindable.
func appendPortAvailableCheck(report *PreflightReport, request PreflightRequest, facts HostFacts) {
	if request.Port <= 0 {
		report.pass(CheckPortAvailable, PhaseStart, "an ephemeral loopback port will be allocated at launch")
		return
	}
	if request.Port == LiveWebPort || request.Port < 1024 {
		report.pass(CheckPortAvailable, PhaseStart, "the live/privileged port guard owns this port")
		return
	}
	if !facts.portFree(request.Port) {
		report.fail(CheckPortAvailable, PhaseStart, ClassRuntime,
			fmt.Sprintf("port %d is not available on %s; stop the process using it or pass --port 0 for an ephemeral port", request.Port, DefaultHost))
		return
	}
	report.pass(CheckPortAvailable, PhaseStart, fmt.Sprintf("port %d is free on %s", request.Port, DefaultHost))
}

// appendContextWindowCheck compares -c with the model's trained window.
func appendContextWindowCheck(report *PreflightReport, spec *ModelSpec, ctxSize int) {
	switch {
	case ctxSize < MinCtxSize:
		report.fail(CheckContextWindow, PhaseStart, ClassUsage,
			fmt.Sprintf("context -c %d is below the launcher minimum %d", ctxSize, MinCtxSize))
	case spec != nil && spec.MaxCtx > 0 && ctxSize > spec.MaxCtx:
		report.warn(CheckContextWindow, PhaseStart,
			fmt.Sprintf("requested context %d exceeds the %q trained window %d; llama.cpp runs past the training context and quality degrades",
				ctxSize, spec.Name, spec.MaxCtx))
	case spec != nil && spec.MaxCtx > 0:
		report.pass(CheckContextWindow, PhaseStart,
			fmt.Sprintf("context %d is within the model's trained window %d", ctxSize, spec.MaxCtx))
	default:
		report.pass(CheckContextWindow, PhaseStart, fmt.Sprintf("context %d (the model's trained window is unknown)", ctxSize))
	}
}

// resolvedCtxSize resolves the context the start will actually use.
func resolvedCtxSize(request PreflightRequest, spec *ModelSpec) int {
	ctxSize := request.CtxSize
	if ctxSize <= 0 && spec != nil {
		ctxSize = spec.CtxHint
	}
	if ctxSize <= 0 {
		ctxSize = DefaultCtxSize
	}
	return ctxSize
}

// hasFailure reports whether the named check already failed (used to avoid
// duplicate dependent failures).
func (report *PreflightReport) hasFailure(name string) bool {
	for _, check := range report.Checks {
		if check.Name == name && check.Status == StatusFail {
			return true
		}
	}
	return false
}

// managedServerFlagSet is the set of llama-server flags the launcher owns, plus
// any operator-supplied extra argument (name and raw form).
func managedServerFlagSet(extraArgs []string) map[string]bool {
	managed := map[string]bool{
		"-m": true, "--model": true, "--host": true, "--port": true,
		"--alias": true, "-c": true, "-t": true, "-ngl": true, "--jinja": true,
	}
	for _, argument := range extraArgs {
		trimmed := strings.TrimSpace(argument)
		if trimmed == "" {
			continue
		}
		managed[trimmed] = true
		name, _, hasValue := strings.Cut(trimmed, "=")
		if hasValue {
			managed[name] = true
		}
	}
	return managed
}

// classForError maps a classified journal error onto the check class so a FAIL
// row and the CLI exit code agree.
func classForError(err error) CheckClass {
	switch {
	case journal.IsRefusal(err):
		return ClassRefusal
	case journal.IsUsage(err):
		return ClassUsage
	case journal.IsData(err):
		return ClassData
	default:
		return ClassRuntime
	}
}

// cleanDetail strips the package prefix the journal/local guards carry so a
// report row reads as a check detail.
func cleanDetail(err error) string {
	if err == nil {
		return ""
	}
	return strings.TrimPrefix(strings.TrimPrefix(err.Error(), "local: "), "local preflight: ")
}

// isMutableRevision reports whether a git revision is a moving ref rather than a
// fixed commit/tag.
func isMutableRevision(revision string) bool {
	switch strings.ToLower(strings.TrimSpace(revision)) {
	case "", "main", "master", "head", "latest", "dev", "develop":
		return true
	default:
		return false
	}
}

// isHTTPSURL reports whether value is an absolute HTTPS URL.
func isHTTPSURL(value string) bool {
	parsed, err := url.Parse(strings.TrimSpace(value))
	return err == nil && parsed.Scheme == "https" && parsed.Host != ""
}

// cachedArtifactPresent reports whether a cached artifact exists and, when the
// expected size is pinned, has the expected size (the fetch hashes it later).
func cachedArtifactPresent(path string, expectedSize int64) bool {
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return false
	}
	if expectedSize > 0 && info.Size() != expectedSize {
		return false
	}
	return true
}

// runtimeTagOr defaults a llama.cpp release tag.
func runtimeTagOr(tag string) string {
	if trimmed := strings.TrimSpace(tag); trimmed != "" {
		return trimmed
	}
	return ReleaseTag
}

// diskProbePath returns the nearest existing directory at or above path so the
// free-space probe has a real volume to measure before the cache tree exists.
func diskProbePath(path string) string {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		trimmed = "."
	}
	absolute, err := filepath.Abs(trimmed)
	if err != nil {
		absolute = trimmed
	}
	candidate := filepath.Clean(absolute)
	if info, statErr := os.Stat(candidate); statErr == nil && !info.IsDir() {
		candidate = filepath.Dir(candidate)
	}
	for {
		if info, statErr := os.Stat(candidate); statErr == nil && info.IsDir() {
			return candidate
		}
		parent := filepath.Dir(candidate)
		if parent == candidate {
			return candidate
		}
		candidate = parent
	}
}

// formatByteCount renders a byte count in binary units for check details.
func formatByteCount(bytes int64) string {
	switch {
	case bytes >= 1<<30:
		return fmt.Sprintf("%.2f GiB", float64(bytes)/float64(1<<30))
	case bytes >= 1<<20:
		return fmt.Sprintf("%.1f MiB", float64(bytes)/float64(1<<20))
	case bytes >= 1<<10:
		return fmt.Sprintf("%.1f KiB", float64(bytes)/float64(1<<10))
	default:
		return fmt.Sprintf("%d B", bytes)
	}
}

// firstLine returns the first non-blank line of text.
func firstLine(text string) string {
	for _, line := range strings.Split(text, "\n") {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

// llama.cpp release/build parsing. The pinned b13171 CPU build answers
// `llama-server --version` with "version: 1.1.1-dev (build 13171, commit
// 88405c1af)" and "built with Clang ...", so both shapes are accepted.
var (
	engineBuildPattern   = regexp.MustCompile(`(?i)b(\d{3,})`)
	plainBuildPattern    = regexp.MustCompile(`^\s*(\d{3,})\s*$`)
	serverBuildPattern   = regexp.MustCompile(`(?i)\bbuild\s+(\d{3,})`)
	serverVersionPattern = regexp.MustCompile(`(?i)version:\s*(\S+)`)
)

// ParseEngineBuild extracts the numeric llama.cpp build from a release tag or
// tag-like string ("b13171" -> 13171, "prism-b12368-cefef7c" -> 12368, "13171"
// -> 13171). ok is false when no numeric build is present.
func ParseEngineBuild(tag string) (build int, ok bool) {
	trimmed := strings.TrimSpace(tag)
	if trimmed == "" {
		return 0, false
	}
	if matches := engineBuildPattern.FindStringSubmatch(trimmed); matches != nil {
		if parsed, err := strconv.Atoi(matches[1]); err == nil && parsed > 0 {
			return parsed, true
		}
	}
	if matches := plainBuildPattern.FindStringSubmatch(trimmed); matches != nil {
		if parsed, err := strconv.Atoi(matches[1]); err == nil && parsed > 0 {
			return parsed, true
		}
	}
	return 0, false
}

// ParseServerVersion extracts the numeric build and version string from
// `llama-server --version` output. recognized is true when either field parsed.
func ParseServerVersion(output string) (build int, version string, recognized bool) {
	if matches := serverVersionPattern.FindStringSubmatch(output); matches != nil {
		version = matches[1]
	}
	if matches := serverBuildPattern.FindStringSubmatch(output); matches != nil {
		if parsed, err := strconv.Atoi(matches[1]); err == nil {
			build = parsed
		}
	}
	if build == 0 {
		if parsed, ok := ParseEngineBuild(output); ok {
			build = parsed
		}
	}
	return build, version, build > 0 || version != ""
}

// probeServerVersion runs `<exe> --version` with a bounded timeout and returns
// the combined stdout/stderr, because llama.cpp prints its version to stderr.
// The child inherits the scrubbed environment: the local route needs no key.
func probeServerVersion(ctx context.Context, exe string) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	exePath, err := SafePath(exe, "llama-server executable")
	if err != nil {
		return "", err
	}
	childCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	command := exec.CommandContext(childCtx, exePath, "--version")
	command.Env = scrubbedEnvironment(nil)
	command.Dir = filepath.Dir(exePath)
	output, runErr := command.CombinedOutput()
	text := string(output)
	if strings.TrimSpace(text) == "" {
		if runErr != nil {
			return "", fmt.Errorf("local: %s --version: %w", exePath, runErr)
		}
		return "", fmt.Errorf("local: %s --version printed no version", exePath)
	}
	// Some builds print the version and still exit non-zero (or are killed by
	// the context timeout after printing); the printed output is what matters.
	return text, nil
}
