package local

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/linhome/lin/internal/journal"
)

func TestPinnedRegistryMatchesPrototype(t *testing.T) {
	models := Models()
	if len(models) < 2 {
		t.Fatalf("registry has %d models, want at least the two pinned Qwen2.5 presets", len(models))
	}
	smoke, err := LookupModel("smoke")
	if err != nil {
		t.Fatalf("LookupModel(smoke): %v", err)
	}
	if smoke.Repo != "Qwen/Qwen2.5-0.5B-Instruct-GGUF" || smoke.File != "qwen2.5-0.5b-instruct-q4_k_m.gguf" {
		t.Fatalf("smoke spec = %+v", smoke)
	}
	if smoke.Size != 491400032 {
		t.Errorf("smoke size = %d, want 491400032", smoke.Size)
	}
	const smokeSHA = "74a4da8c9fdbcd15bd1f6d01d621410d31c6fc00986f5eb687824e7b93d7a9db"
	if smoke.SHA256 != smokeSHA {
		t.Errorf("smoke sha = %q, want %q", smoke.SHA256, smokeSHA)
	}
	if smoke.RepoDirName() != "Qwen2.5-0.5B-Instruct-GGUF" {
		t.Errorf("smoke repo dir = %q", smoke.RepoDirName())
	}
	wantURL := "https://huggingface.co/Qwen/Qwen2.5-0.5B-Instruct-GGUF/resolve/main/qwen2.5-0.5b-instruct-q4_k_m.gguf"
	if got := smoke.ResolveURL(); got != wantURL {
		t.Errorf("smoke resolve URL = %q, want %q", got, wantURL)
	}
	onePointFive, err := LookupModel("qwen2.5-1.5b")
	if err != nil {
		t.Fatalf("LookupModel(qwen2.5-1.5b): %v", err)
	}
	if onePointFive.Size != 1117320736 {
		t.Errorf("1.5B size = %d, want 1117320736", onePointFive.Size)
	}
	seven, err := LookupModel("qwen2.5-7b")
	if err != nil {
		t.Fatalf("LookupModel(qwen2.5-7b): %v", err)
	}
	if seven.Repo != "bartowski/Qwen2.5-7B-Instruct-GGUF" || seven.File != "Qwen2.5-7B-Instruct-Q4_K_M.gguf" {
		t.Fatalf("7B spec = %+v", seven)
	}
	if seven.Size != 4683074240 {
		t.Errorf("7B size = %d, want 4683074240", seven.Size)
	}
	const sevenSHA = "65b8fcd92af6b4fefa935c625d1ac27ea29dcb6ee14589c55a8f115ceaaa1423"
	if seven.SHA256 != sevenSHA {
		t.Errorf("7B sha = %q, want %q", seven.SHA256, sevenSHA)
	}
	if seven.ParamsB < MinCheckpointContinuationParamsB {
		t.Errorf("7B preset params = %.1f, want >= the %.1fB checkpoint tier", seven.ParamsB, MinCheckpointContinuationParamsB)
	}

	variants := RuntimeVariants()
	if len(variants) < 2 {
		t.Fatalf("runtime variants = %d, want cpu and cuda-12.4 entries", len(variants))
	}
	cpu, err := LookupRuntimeVariant("cpu")
	if err != nil {
		t.Fatalf("LookupRuntimeVariant(cpu): %v", err)
	}
	if cpu.AssetName != "llama-b13171-bin-win-cpu-x64.zip" {
		t.Errorf("cpu asset = %q", cpu.AssetName)
	}
	if cpu.Size != 25741203 {
		t.Errorf("cpu zip size = %d, want 25741203", cpu.Size)
	}
	const cpuSHA = "5d91f747a77f5418ba825ec7f6b7a51c31fdbada720a51ad6ba3c3982525fbef"
	if cpu.SHA256 != cpuSHA {
		t.Errorf("cpu zip sha = %q", cpu.SHA256)
	}
	if !cpu.Pinned {
		t.Error("cpu variant must be pinned")
	}
	if got := cpu.DownloadURL(ReleaseTag); got != "https://github.com/ggml-org/llama.cpp/releases/download/b13171/llama-b13171-bin-win-cpu-x64.zip" {
		t.Errorf("cpu download URL = %q", got)
	}
	cuda, err := LookupRuntimeVariant("cuda-12.4")
	if err != nil {
		t.Fatalf("LookupRuntimeVariant(cuda-12.4): %v", err)
	}
	if !cuda.Pinned || cuda.SHA256 != "eeb76673d161f9711eccc069628d922ed2e21447f9204908a8b51c48bf07207b" {
		t.Errorf("cuda variant must be pinned to the b13171 release asset digest: %+v", cuda)
	}
	if !strings.Contains(cuda.AssetName, "cuda-12.4") {
		t.Errorf("cuda asset = %q", cuda.AssetName)
	}
}

// TestPinnedCUDARuntimeVariants pins the M16 runtime table: the stock CUDA 12.4
// and 13.5 builds and the PrismML fork CPU/CUDA builds, including the cudart
// companion archives, engine tags, compute-capability ranges, and format
// support. Values were read from the GGML and PrismML GitHub release asset
// tables on 2026-12-14.
func TestPinnedCUDARuntimeVariants(t *testing.T) {
	type wantVariant struct {
		name      string
		tag       string
		asset     string
		size      int64
		sha       string
		engine    string
		gpu       bool
		companion string
		compSize  int64
		compSHA   string
		marker    string
		minDriver string
		minCC     string
		maxCC     string
		supports  string
		rejects   string
	}
	cases := []wantVariant{
		{
			name: "cuda-12.4", tag: "b13171",
			asset: "llama-b13171-bin-win-cuda-12.4-x64.zip", size: 377856069,
			sha:    "eeb76673d161f9711eccc069628d922ed2e21447f9204908a8b51c48bf07207b",
			engine: EngineLlamaCPP, gpu: true,
			companion: "cudart-llama-bin-win-cuda-12.4-x64.zip", compSize: 391443627,
			compSHA: "8c79a9b226de4b3cacfd1f83d24f962d0773be79f1e7b75c6af4ded7e32ae1d6",
			marker:  "cublasLt64_12.dll", minDriver: "551.61", minCC: "5.0", maxCC: "9.0",
			supports: "Q4_K_M", rejects: "PTQ1_0",
		},
		{
			name: "cuda-13.5", tag: "b13171",
			asset: "llama-b13171-bin-win-cuda-13.5-x64.zip", size: 236039904,
			sha:    "a3dda258640781774c571ad944708a854f8058970c5a64494c8e9af7d13b106a",
			engine: EngineLlamaCPP, gpu: true,
			companion: "cudart-llama-bin-win-cuda-13.5-x64.zip", compSize: 426314199,
			compSHA: "c2bf4cc202bfbaaa7a0b75f5082457c3811326947bb216059b72839d844e9cba",
			marker:  "cublasLt64_13.dll", minDriver: "580.00", minCC: "7.5", maxCC: "",
			supports: "Q4_K_M", rejects: "PTQ1_0",
		},
		{
			name: "prism-cpu", tag: PrismReleaseTag,
			asset: "llama-prism-b12368-cefef7c-bin-win-cpu-x64.zip", size: 21719390,
			sha:    "5d2ce39f4c14c3f14a4a30450e268e1e72c199631c5fbc1dc5456c1bc270a363",
			engine: EnginePrismMLLlamaCPP, gpu: false,
			supports: "PTQ1_0", rejects: "",
		},
		{
			name: "prism-cuda-12.4", tag: PrismReleaseTag,
			asset: "llama-prism-b12368-cefef7c-bin-win-cuda-12.4-x64.zip", size: 355491704,
			sha:    "98151e829f1e91bcfb289cf1bd7763a667ea611505dbc8af3fa931db4febc88c",
			engine: EnginePrismMLLlamaCPP, gpu: true,
			companion: "cudart-llama-bin-win-cuda-12.4-x64.zip", compSize: 391443627,
			compSHA: "8c79a9b226de4b3cacfd1f83d24f962d0773be79f1e7b75c6af4ded7e32ae1d6",
			marker:  "cublasLt64_12.dll", minDriver: "551.61", minCC: "5.0", maxCC: "9.0",
			supports: "PTQ1_0", rejects: "",
		},
	}
	if got := len(RuntimeVariants()); got != 5 {
		t.Fatalf("runtime variants = %d, want 5 (cpu, cuda-12.4, cuda-13.5, prism-cpu, prism-cuda-12.4)", got)
	}
	for _, want := range cases {
		variant, err := LookupRuntimeVariant(want.name)
		if err != nil {
			t.Fatalf("LookupRuntimeVariant(%q): %v", want.name, err)
		}
		if variant.AssetName != want.asset || variant.Size != want.size || variant.SHA256 != want.sha {
			t.Errorf("%s main asset = (%q, %d, %q), want (%q, %d, %q)", want.name, variant.AssetName, variant.Size, variant.SHA256, want.asset, want.size, want.sha)
		}
		if !variant.Pinned {
			t.Errorf("%s must be pinned", want.name)
		}
		if variant.Engine != want.engine {
			t.Errorf("%s engine = %q, want %q", want.name, variant.Engine, want.engine)
		}
		if variant.GPU != want.gpu {
			t.Errorf("%s GPU = %t, want %t", want.name, variant.GPU, want.gpu)
		}
		if variant.DefaultTag() != want.tag {
			t.Errorf("%s default tag = %q, want %q", want.name, variant.DefaultTag(), want.tag)
		}
		if variant.CompanionAssetName != want.companion || variant.CompanionSize != want.compSize || variant.CompanionSHA256 != want.compSHA {
			t.Errorf("%s companion = (%q, %d, %q), want (%q, %d, %q)", want.name, variant.CompanionAssetName, variant.CompanionSize, variant.CompanionSHA256, want.companion, want.compSize, want.compSHA)
		}
		if variant.HasCompanion() != (want.companion != "") {
			t.Errorf("%s HasCompanion = %t", want.name, variant.HasCompanion())
		}
		if variant.CompanionMarker != want.marker {
			t.Errorf("%s companion marker = %q, want %q", want.name, variant.CompanionMarker, want.marker)
		}
		if variant.MinDriverVersion != want.minDriver || variant.MinComputeCapability != want.minCC || variant.MaxComputeCapability != want.maxCC {
			t.Errorf("%s compatibility = (driver %q, cc %q..%q), want (%q, %q..%q)", want.name, variant.MinDriverVersion, variant.MinComputeCapability, variant.MaxComputeCapability, want.minDriver, want.minCC, want.maxCC)
		}
		if !variant.SupportsFormat(want.supports) || variant.RejectsFormat(want.supports) {
			t.Errorf("%s should support %q: supported=%v rejected=%v", want.name, want.supports, variant.SupportsFormat(want.supports), variant.RejectsFormat(want.supports))
		}
		if want.rejects != "" && !variant.RejectsFormat(want.rejects) {
			t.Errorf("%s must reject %q", want.name, want.rejects)
		}
		if want.rejects == "" && (variant.RejectsFormat("PTQ1_0") || variant.RejectsFormat("PQ2_0")) {
			t.Errorf("%s (fork) must not reject the ternary packings", want.name)
		}
		if want.companion != "" {
			wantURL := "https://github.com/" + releaseRepoForVariant(variant) + "/releases/download/" + want.tag + "/" + want.companion
			if got := variant.CompanionDownloadURL(""); got != wantURL {
				t.Errorf("%s companion URL = %q, want %q", want.name, got, wantURL)
			}
		}
	}
	// Alias resolution: the documented `--variant cuda` spelling maps to cuda-12.4.
	aliases := map[string]string{
		"cuda":       "cuda-12.4",
		"CUDA":       "cuda-12.4",
		"cuda-12":    "cuda-12.4",
		"cuda-13":    "cuda-13.5",
		"prism":      "prism-cpu",
		"prism-cuda": "prism-cuda-12.4",
	}
	for alias, canonical := range aliases {
		variant, err := LookupRuntimeVariant(alias)
		if err != nil {
			t.Errorf("LookupRuntimeVariant(%q): %v", alias, err)
			continue
		}
		if variant.Name != canonical {
			t.Errorf("LookupRuntimeVariant(%q) = %q, want %q", alias, variant.Name, canonical)
		}
	}
	// Download URLs use the variant's own tag when none is overridden.
	cuda, _ := LookupRuntimeVariant("cuda")
	if got := cuda.DownloadURL(""); got != "https://github.com/ggml-org/llama.cpp/releases/download/b13171/llama-b13171-bin-win-cuda-12.4-x64.zip" {
		t.Errorf("cuda download URL = %q", got)
	}
	prism, _ := LookupRuntimeVariant("prism-cuda")
	if got := prism.DownloadURL(""); got != "https://github.com/PrismML-Eng/llama.cpp/releases/download/"+PrismReleaseTag+"/llama-"+PrismReleaseTag+"-bin-win-cuda-12.4-x64.zip" {
		t.Errorf("prism-cuda download URL = %q", got)
	}
	if got := prism.ResolveTag(""); got != PrismReleaseTag {
		t.Errorf("prism-cuda resolved tag = %q", got)
	}
	if got := prism.ResolveTag("prism-b99999-deadbee"); got != "prism-b99999-deadbee" {
		t.Errorf("explicit release tag override = %q", got)
	}
}

// releaseRepoForVariant returns the GitHub repo that publishes a variant.
func releaseRepoForVariant(variant RuntimeVariant) string {
	if variant.Engine == EnginePrismMLLlamaCPP {
		return "PrismML-Eng/llama.cpp"
	}
	return "ggml-org/llama.cpp"
}

// TestGPUModelPresets pins the M16 GPU-tier presets: exact file sizes and LFS
// SHA-256 values from the Hugging Face tree API (2026-12-14), KV geometry and
// context windows from the pinned GGUF headers, the fork-only ternary pairing,
// and the VRAM-relevant KV arithmetic.
func TestGPUModelPresets(t *testing.T) {
	type wantPreset struct {
		name       string
		size       int64
		sha        string
		quant      string
		paramsB    float64
		ctxHint    int
		maxCtx     int
		layers     int
		kvLayers   int
		kvHeads    int
		headDim    int
		engine     string
		minEngine  string
		kvPerToken int64
	}
	cases := []wantPreset{
		{"qwen2.5-7b-q5", 5444831936, "2e998d7e181c8756c5ffc55231b9ee1cdc9d3acec4245d6e27d32bd8e738c474", "Q5_K_M", 7, 8192, 32768, 28, 0, 4, 128, EngineLlamaCPP, "", 57344},
		{"qwen2.5-14b", 8988110976, "e47ad95dad6ff848b431053b375adb5d39321290ea2c638682577dafca87c008", "Q4_K_M", 14, 16384, 32768, 48, 0, 8, 128, EngineLlamaCPP, "", 196608},
		{"mistral-small-3.2-24b", 14333922848, "a3cc56310807ed0d145eaf9f018ccda9ae7ad8edb41ec870aa2454b0d4700b3c", "Q4_K_M", 24, 16384, 131072, 40, 0, 8, 128, EngineLlamaCPP, "", 163840},
		{"qwen3-30b-a3b", 18556686752, "6c997b8af17debdfb01d890214400ccbab00db6acc0ba8da5de1cc906c4774d0", "Q4_K_M", 30.5, 16384, 262144, 48, 0, 4, 128, EngineLlamaCPP, "", 98304},
		{"llama-3.3-70b", 42520398432, "d7f4f209208f984fe95af82d014171f9d05427029746b1ae08297f102a6ddee4", "Q4_K_M", 70, 8192, 131072, 80, 0, 8, 128, EngineLlamaCPP, "", 327680},
		{"llama-3.3-70b-q5", 49949821536, "ea8c6991077c3663b683d61eb166408bda4bba57cf890999a6e08ad6927e9fbf", "Q5_K_M", 70, 8192, 131072, 80, 0, 8, 128, EngineLlamaCPP, "", 327680},
		{"ternary-bonsai-2-27b", 5946648928, "53107f530aa52eb00912263ab1ee29bd199261c87cd7b4ad4ca1318c1fe33ee3", "PTQ1_0", 27, 8192, 262144, 64, 16, 4, 256, EnginePrismMLLlamaCPP, PrismReleaseTag, 65536},
		{"ternary-bonsai-2-27b-q2", 7626008928, "4f99aed01b8a877e153f9aa6569a4440fe17c59701cc0953e36d7f460549e70e", "Q2_0", 27, 8192, 262144, 64, 16, 4, 256, EngineLlamaCPP, "b11556", 65536},
	}
	for _, want := range cases {
		spec, err := LookupModel(want.name)
		if err != nil {
			t.Fatalf("LookupModel(%q): %v", want.name, err)
		}
		if spec.Size != want.size || spec.SHA256 != want.sha {
			t.Errorf("%s identity = (%d, %q), want (%d, %q)", want.name, spec.Size, spec.SHA256, want.size, want.sha)
		}
		if spec.Quant != want.quant || spec.ParamsB != want.paramsB {
			t.Errorf("%s quant/params = (%q, %v), want (%q, %v)", want.name, spec.Quant, spec.ParamsB, want.quant, want.paramsB)
		}
		if spec.CtxHint != want.ctxHint || spec.MaxCtx != want.maxCtx {
			t.Errorf("%s context = (hint %d, max %d), want (%d, %d)", want.name, spec.CtxHint, spec.MaxCtx, want.ctxHint, want.maxCtx)
		}
		if spec.Layers != want.layers || spec.KVLayers != want.kvLayers || spec.KVHeads != want.kvHeads || spec.HeadDim != want.headDim {
			t.Errorf("%s geometry = (%d layers, %d kv layers, %d kv heads, %d head dim), want (%d, %d, %d, %d)",
				want.name, spec.Layers, spec.KVLayers, spec.KVHeads, spec.HeadDim, want.layers, want.kvLayers, want.kvHeads, want.headDim)
		}
		if spec.Engine != want.engine || spec.MinEngineTag != want.minEngine {
			t.Errorf("%s engine = (%q, min %q), want (%q, %q)", want.name, spec.Engine, spec.MinEngineTag, want.engine, want.minEngine)
		}
		if spec.GeometrySource != GeometryFromGGUF {
			t.Errorf("%s geometry source = %q, want %q", want.name, spec.GeometrySource, GeometryFromGGUF)
		}
		if spec.KVBytesPerToken() != want.kvPerToken {
			t.Errorf("%s KV bytes/token = %d, want %d", want.name, spec.KVBytesPerToken(), want.kvPerToken)
		}
		if !spec.FromRegistry || spec.License == "" || !strings.HasPrefix(spec.LicenseURL, "https://") {
			t.Errorf("%s registry metadata incomplete: %+v", want.name, spec)
		}
	}
	// The resolved geometry and KV bytes/token agree for the hybrid ternary
	// model: 16 full-attention layers x 4 KV heads x 256 head dim x 2 (K+V) x 2
	// bytes = 64 KiB/token, exactly the conservative default used for unknown
	// models (Qwen3.8-27B text_config: 64 layers, full_attention_interval 4).
	ternary, _ := LookupModel("ternary-bonsai-2-27b")
	if ternary.KVLayers*4 != ternary.Layers {
		t.Errorf("ternary KV layers = %d of %d, want every fourth layer", ternary.KVLayers, ternary.Layers)
	}
	if got := ternary.KVBytesAt(8192); got != 512*1024*1024 {
		t.Errorf("ternary KV at 8K = %d, want 512 MiB", got)
	}
	if ternary.Engine != EnginePrismMLLlamaCPP || ternary.MinEngineTag != PrismReleaseTag {
		t.Errorf("ternary must require the PrismML fork at %s: %+v", PrismReleaseTag, ternary)
	}
	// The two 70B quants share geometry; Q5 is larger but has the same KV cost.
	q4, _ := LookupModel("llama-3.3-70b")
	q5, _ := LookupModel("llama-3.3-70b-q5")
	if q5.Size <= q4.Size {
		t.Errorf("70B Q5 size %d <= Q4 size %d", q5.Size, q4.Size)
	}
	if q5.KVBytesPerToken() != q4.KVBytesPerToken() {
		t.Errorf("70B Q4/Q5 KV geometry differs: %d vs %d", q4.KVBytesPerToken(), q5.KVBytesPerToken())
	}
	// Every registry preset must carry the metadata the fetch preflight checks.
	for _, model := range Models() {
		if model.Size <= 0 || !isHex(model.SHA256, 64, 64) {
			t.Errorf("registry model %q lacks a pinned size/SHA-256", model.Name)
		}
		if model.License == "" || !isHTTPSURL(model.LicenseURL) {
			t.Errorf("registry model %q lacks a license + HTTPS URL", model.Name)
		}
		if model.Layers <= 0 || model.KVHeads <= 0 || model.HeadDim <= 0 || model.MaxCtx <= 0 {
			t.Errorf("registry model %q lacks KV geometry/trained window", model.Name)
		}
	}
}

func TestLookupModelRejectsUnknownAndBlank(t *testing.T) {
	if _, err := LookupModel("nope"); err == nil || !isUsageError(err) {
		t.Fatalf("LookupModel(nope) error = %v, want usage error", err)
	}
	if _, err := LookupModel("  "); err == nil {
		t.Fatal("LookupModel(blank) accepted")
	}
	if _, err := LookupRuntimeVariant("rocm"); err == nil {
		t.Fatal("LookupRuntimeVariant(rocm) accepted")
	}
}

func TestModelPathLayout(t *testing.T) {
	cache, err := NewCache(t.TempDir())
	if err != nil {
		t.Fatalf("NewCache: %v", err)
	}
	smoke, _ := LookupModel("smoke")
	want := filepath.Join(cache.Root(), "models", "Qwen2.5-0.5B-Instruct-GGUF", "qwen2.5-0.5b-instruct-q4_k_m.gguf")
	if got := cache.ModelPath(smoke); got != want {
		t.Errorf("ModelPath = %q, want %q", got, want)
	}
	if got := cache.ServerExe("b13171", "cpu"); !strings.HasSuffix(got, filepath.Join("runtime", "b13171-cpu", "llama-server.exe")) {
		t.Errorf("ServerExe = %q", got)
	}
	if got := cache.LatestRecordPath(); !strings.HasSuffix(got, filepath.Join("run", "latest.json")) {
		t.Errorf("LatestRecordPath = %q", got)
	}
}

func TestSafePathRefusesLiveHomes(t *testing.T) {
	liveHome := t.TempDir()
	t.Setenv("DSH_HOME", liveHome)
	if _, err := SafePath(filepath.Join(liveHome, "sessions"), "test path"); err == nil || !isRefusal(err) {
		t.Fatalf("SafePath under DSH_HOME error = %v, want refusal", err)
	}
	if _, err := SafePath(liveHome, "cache root"); err == nil || !isRefusal(err) {
		t.Fatalf("SafePath equal to DSH_HOME error = %v, want refusal", err)
	}
	for _, live := range []string{`C:\Linhome\home\workspace`, `C:\Linhome\app\cache`} {
		if _, err := SafePath(live, "test path"); err == nil || !isRefusal(err) {
			t.Fatalf("SafePath(%s) error = %v, want refusal", live, err)
		}
	}
	if _, err := NewCache(liveHome); err == nil {
		t.Fatal("NewCache accepted the live DSH home")
	}
	safe, err := SafePath(filepath.Join(t.TempDir(), "cache"), "cache root")
	if err != nil {
		t.Fatalf("SafePath(temp) error = %v", err)
	}
	if !filepath.IsAbs(safe) {
		t.Fatalf("SafePath(temp) = %q, want absolute", safe)
	}
}

func TestDefaultCacheRootHonorsEnv(t *testing.T) {
	want := filepath.Join(t.TempDir(), "custom-cache")
	t.Setenv("LIN_LOCAL_CACHE", want)
	if got := DefaultCacheRoot(); got != want {
		t.Errorf("DefaultCacheRoot = %q, want %q", got, want)
	}
}

func TestValidateLoopbackURL(t *testing.T) {
	valid := []string{
		"http://127.0.0.1:8080",
		"http://localhost:18080/",
		"http://127.0.0.1:65000",
	}
	for _, value := range valid {
		if _, err := ValidateLoopbackURL(value); err != nil {
			t.Errorf("ValidateLoopbackURL(%q) error = %v", value, err)
		}
	}
	invalid := []struct {
		value string
		want  string
	}{
		{"https://127.0.0.1:8080", "plain HTTP"},
		{"http://10.0.0.5:8080", "non-loopback"},
		{"http://example.com:8080", "non-loopback"},
		{"http://127.0.0.1:5363", "live DSH web port"},
		{"http://127.0.0.1:80", "privileged"},
		{"http://127.0.0.1", "must name the port"},
		{"http://user:pass@127.0.0.1:8080", "without credentials"},
		{"http://127.0.0.1:8080/?x=1", "without credentials"},
		{"ftp://127.0.0.1:8080", "plain HTTP"},
	}
	for _, testCase := range invalid {
		_, err := ValidateLoopbackURL(testCase.value)
		if err == nil {
			t.Errorf("ValidateLoopbackURL(%q) accepted", testCase.value)
			continue
		}
		if !strings.Contains(err.Error(), testCase.want) {
			t.Errorf("ValidateLoopbackURL(%q) error = %v, want substring %q", testCase.value, err, testCase.want)
		}
	}
}

func TestRefuseLivePortAndResolveFreePort(t *testing.T) {
	if err := RefuseLivePort(LiveWebPort); err == nil || !isRefusal(err) {
		t.Fatalf("RefuseLivePort(5363) error = %v, want refusal", err)
	}
	if _, err := ResolveFreePort(LiveWebPort); err == nil || !isRefusal(err) {
		t.Fatalf("ResolveFreePort(5363) error = %v, want refusal", err)
	}
	if _, err := ResolveFreePort(80); err == nil || !isRefusal(err) {
		t.Fatalf("ResolveFreePort(80) error = %v, want refusal", err)
	}
	port, err := ResolveFreePort(0)
	if err != nil {
		t.Fatalf("ResolveFreePort(0): %v", err)
	}
	if port < 1024 || port == LiveWebPort {
		t.Fatalf("ephemeral port = %d, want >=1024 and not the live web port", port)
	}
	explicit, err := ResolveFreePort(port)
	if err != nil {
		t.Fatalf("ResolveFreePort(%d) right after release: %v", port, err)
	}
	if explicit != port {
		t.Fatalf("explicit port = %d, want %d", explicit, port)
	}
	if !PortFree(port) {
		t.Fatalf("PortFree(%d) = false after allocation", port)
	}
}

func TestValidateExtraArgsRefusesBindOverrides(t *testing.T) {
	for _, extra := range [][]string{
		{"--host", "0.0.0.0"},
		{"--port=9999"},
		{"-m", "other.gguf"},
		{"--model=other.gguf"},
	} {
		if _, err := validateExtraArgs(extra); err == nil || !isRefusal(err) {
			t.Errorf("validateExtraArgs(%v) error = %v, want refusal", extra, err)
		}
	}
	allowed, err := validateExtraArgs([]string{"--flash-attn", "--batch-size=128"})
	if err != nil {
		t.Fatalf("validateExtraArgs(allowed): %v", err)
	}
	if len(allowed) != 2 {
		t.Fatalf("allowed extra args = %v", allowed)
	}
}

func TestScrubbedEnvironmentRemovesSecrets(t *testing.T) {
	t.Setenv("DEEPSEEK_API_KEY", "sk-test")
	t.Setenv("ANTHROPIC_API_KEY", "sk-ant")
	t.Setenv("LIN_SOMETHING", "value")
	t.Setenv("LOCAL_RUNTIME_KEEP_ME", "kept")
	environment := scrubbedEnvironment([]string{"LIN_LOCAL_HELPER=1"})
	joined := strings.Join(environment, "\n")
	for _, forbidden := range []string{"DEEPSEEK_API_KEY", "ANTHROPIC_API_KEY", "LIN_SOMETHING"} {
		if strings.Contains(joined, forbidden+"=") {
			t.Errorf("scrubbed environment still carries %s", forbidden)
		}
	}
	if !strings.Contains(joined, "LOCAL_RUNTIME_KEEP_ME=kept") {
		t.Error("scrubbed environment dropped a non-secret variable")
	}
	if !strings.Contains(joined, "LIN_LOCAL_HELPER=1") {
		t.Error("scrubbed environment dropped the explicit extra environment")
	}
}

func TestBuildStartPlanArgsMatchPrototype(t *testing.T) {
	cache, err := NewCache(t.TempDir())
	if err != nil {
		t.Fatalf("NewCache: %v", err)
	}
	smoke, _ := LookupModel("smoke")
	plan, err := BuildStartPlan(ServerConfig{
		Cache:     cache,
		ModelSpec: &smoke,
		Threads:   8,
		CtxSize:   4096,
		Alias:     "local-model",
	})
	if err != nil {
		t.Fatalf("BuildStartPlan: %v", err)
	}
	want := []string{
		"-m", plan.ModelPath,
		"--host", "127.0.0.1",
		"--port", itoa(plan.Port),
		"-c", "4096",
		"-t", "8",
		"-ngl", "0",
		"--alias", "local-model",
		"--jinja",
	}
	if strings.Join(plan.Args, "\x00") != strings.Join(want, "\x00") {
		t.Fatalf("argv = %v\nwant %v", plan.Args, want)
	}
	if plan.BaseURL != "http://127.0.0.1:"+itoa(plan.Port) {
		t.Fatalf("base URL = %q", plan.BaseURL)
	}
	if plan.ModelSHA256 != smoke.SHA256 {
		t.Fatalf("plan model sha = %q", plan.ModelSHA256)
	}
}

func TestBuildStartPlanRefusals(t *testing.T) {
	cache, err := NewCache(t.TempDir())
	if err != nil {
		t.Fatalf("NewCache: %v", err)
	}
	smoke, _ := LookupModel("smoke")
	cases := []ServerConfig{
		{Cache: cache, ModelSpec: &smoke, Port: LiveWebPort},
		{Cache: cache, ModelSpec: &smoke, Port: 80},
		{Cache: cache, ModelSpec: &smoke, Host: "0.0.0.0"},
		{Cache: cache, ModelSpec: &smoke, CtxSize: 128},
		{Cache: cache, ModelSpec: &smoke, Threads: -1},
		{Cache: cache, ModelSpec: &smoke, GPULayers: -1},
		{Cache: cache, ModelSpec: &smoke, Alias: "bad alias"},
		{Cache: cache, ModelSpec: &smoke, ExtraArgs: []string{"--port", "9999"}},
	}
	for index, config := range cases {
		if _, err := BuildStartPlan(config); err == nil {
			t.Errorf("case %d: BuildStartPlan accepted %+v", index, config)
		}
	}
}

// isUsageError reports whether err is classified as a usage/invalid-input error.
func isUsageError(err error) bool { return journal.IsUsage(err) }

// isRefusal reports whether err is classified as a safety refusal.
func isRefusal(err error) bool { return journal.IsRefusal(err) }
