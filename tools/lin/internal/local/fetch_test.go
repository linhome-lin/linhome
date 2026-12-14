package local

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/linhome/lin/internal/journal"
)

// buildZip renders an in-memory zip archive for extraction tests.
func buildZip(t *testing.T, files map[string][]byte) []byte {
	t.Helper()
	var buffer bytes.Buffer
	writer := zip.NewWriter(&buffer)
	for name, contents := range files {
		entry, err := writer.Create(name)
		if err != nil {
			t.Fatalf("create zip entry %q: %v", name, err)
		}
		if _, err := entry.Write(contents); err != nil {
			t.Fatalf("write zip entry %q: %v", name, err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("close zip: %v", err)
	}
	return buffer.Bytes()
}

// sha256HexOf returns the lowercase hex digest of data.
func sha256HexOf(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// testPayload returns deterministic bytes for download tests.
func testPayload() []byte {
	payload := make([]byte, 1_200_000)
	for index := range payload {
		payload[index] = byte(index % 251)
	}
	return payload
}

func TestParseResolveHopsRedirectChain(t *testing.T) {
	const digest = "74a4da8c9fdbcd15bd1f6d01d621410d31c6fc00986f5eb687824e7b93d7a9db"
	hop1 := ResolveHop{Status: http.StatusFound, Header: http.Header{
		"X-Linked-Size": {"491400032"},
		"X-Linked-Etag": {`"` + digest + `"`},
		"X-Repo-Commit": {"9217f5db79a29953eb74d5343926648285ec7e67"},
	}}
	hop2 := ResolveHop{Status: http.StatusOK, Header: http.Header{}, ContentLength: 491400032}
	resolved, err := ParseResolveHops([]ResolveHop{hop1, hop2})
	if err != nil {
		t.Fatalf("ParseResolveHops: %v", err)
	}
	if resolved.Size != 491400032 {
		t.Errorf("size = %d", resolved.Size)
	}
	if resolved.SHA256 != digest {
		t.Errorf("sha = %q", resolved.SHA256)
	}
	if resolved.Commit != "9217f5db79a29953eb74d5343926648285ec7e67" {
		t.Errorf("commit = %q", resolved.Commit)
	}
	if resolved.Status != http.StatusOK {
		t.Errorf("status = %d", resolved.Status)
	}
}

func TestParseResolveHopsFallsBackToContentLengthAndETag(t *testing.T) {
	digest := strings.Repeat("ab", 32)
	hops := []ResolveHop{{
		Status:        http.StatusOK,
		Header:        http.Header{"Etag": {`W/"` + digest + `"`}},
		ContentLength: 1234,
	}}
	resolved, err := ParseResolveHops(hops)
	if err != nil {
		t.Fatalf("ParseResolveHops: %v", err)
	}
	if resolved.Size != 1234 {
		t.Errorf("size = %d, want 1234", resolved.Size)
	}
	if resolved.SHA256 != digest {
		t.Errorf("sha = %q, want %q", resolved.SHA256, digest)
	}
}

// TestParseResolveHopsPrefersLinkedDigestOverXetETag pins the Hugging Face Xet
// shape measured for the 7B artifact: the redirect hop publishes the LFS
// SHA-256 in X-Linked-ETag, while the final CDN object reports its Xet hash as
// the plain ETag. The linked LFS digest must win; otherwise the pinned-digest
// cross-check rejects a correctly pinned model.
func TestParseResolveHopsPrefersLinkedDigestOverXetETag(t *testing.T) {
	const lfsDigest = "65b8fcd92af6b4fefa935c625d1ac27ea29dcb6ee14589c55a8f115ceaaa1423"
	const xetDigest = "8a45e4e923f03f4106bcc375cb83fc383c2c570529acb2085c6468df10b50ad5"
	hop1 := ResolveHop{Status: http.StatusFound, Header: http.Header{
		"X-Linked-Size": {"4683074240"},
		"X-Linked-Etag": {`"` + lfsDigest + `"`},
		"X-Repo-Commit": {"8911e8a47f92bac19d6f5c64a2e2095bd2f7d031"},
	}}
	hop2 := ResolveHop{Status: http.StatusOK, Header: http.Header{
		"Etag": {"\"" + xetDigest + "\""},
	}, ContentLength: 4683074240}
	resolved, err := ParseResolveHops([]ResolveHop{hop1, hop2})
	if err != nil {
		t.Fatalf("ParseResolveHops: %v", err)
	}
	if resolved.SHA256 != lfsDigest {
		t.Errorf("sha = %q, want the linked LFS digest %q (not the Xet ETag)", resolved.SHA256, lfsDigest)
	}
	if resolved.Size != 4683074240 {
		t.Errorf("size = %d, want 4683074240", resolved.Size)
	}
	if resolved.Commit != "8911e8a47f92bac19d6f5c64a2e2095bd2f7d031" {
		t.Errorf("commit = %q", resolved.Commit)
	}
}

func TestParseResolveHopsRejectsEmptyIdentity(t *testing.T) {
	_, err := ParseResolveHops([]ResolveHop{{Status: http.StatusOK, Header: http.Header{}}})
	if err == nil || !isDataError(err) {
		t.Fatalf("ParseResolveHops(empty) error = %v, want data error", err)
	}
	if _, err := ParseResolveHops(nil); err == nil {
		t.Fatal("ParseResolveHops(nil) accepted")
	}
}

func TestResolveURLChainFollowsRedirectAndCollectsHeaders(t *testing.T) {
	const digest = "6a1a2eb6d15622bf3c96857206351ba97e1af16c30d7a74ee38970e434e9407e"
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		requests++
		switch request.URL.Path {
		case "/resolve/main/model.gguf":
			writer.Header().Set("X-Linked-Size", "1117320736")
			writer.Header().Set("X-Linked-ETag", `"`+digest+`"`)
			writer.Header().Set("X-Repo-Commit", "91cad51170dc346986eccefdc2dd33a9da36ead9")
			writer.Header().Set("Location", "/cdn/model.gguf")
			writer.WriteHeader(http.StatusFound)
		case "/cdn/model.gguf":
			writer.Header().Set("Content-Length", "1117320736")
			writer.WriteHeader(http.StatusOK)
		default:
			writer.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	resolved, err := resolveURLChain(context.Background(), NewHTTPClient(), server.URL+"/resolve/main/model.gguf")
	if err != nil {
		t.Fatalf("resolveURLChain: %v", err)
	}
	if requests != 2 {
		t.Errorf("requests = %d, want 2 (redirect followed)", requests)
	}
	if resolved.Size != 1117320736 || resolved.SHA256 != digest || resolved.Commit == "" {
		t.Fatalf("resolved = %+v", resolved)
	}
}

func TestResolveURLChainHTTPError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		http.Error(writer, "gone", http.StatusNotFound)
	}))
	defer server.Close()
	_, err := resolveURLChain(context.Background(), NewHTTPClient(), server.URL+"/resolve/main/missing.gguf")
	if err == nil || !isDataError(err) {
		t.Fatalf("resolveURLChain(404) error = %v, want data error", err)
	}
}

func TestDownloadResumesPartialFile(t *testing.T) {
	payload := testPayload()
	var receivedRange string
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		receivedRange = request.Header.Get("Range")
		http.ServeContent(writer, request, "model.bin", time.Unix(0, 0), bytes.NewReader(payload))
	}))
	defer server.Close()
	destination := filepath.Join(t.TempDir(), "model.bin")
	part := destination + ".part"
	if err := os.WriteFile(part, payload[:300_000], 0o644); err != nil {
		t.Fatalf("seed partial file: %v", err)
	}
	verified, err := downloadFile(context.Background(), server.Client(), server.URL+"/model.bin", destination,
		int64(len(payload)), sha256HexOf(payload), false, false, nil)
	if err != nil {
		t.Fatalf("downloadFile(resume): %v", err)
	}
	if receivedRange != "bytes=300000-" {
		t.Errorf("Range header = %q, want bytes=300000-", receivedRange)
	}
	if verified.Status != "DOWNLOADED" || verified.Size != int64(len(payload)) {
		t.Errorf("verified = %+v", verified)
	}
	contents, err := os.ReadFile(destination)
	if err != nil {
		t.Fatalf("read destination: %v", err)
	}
	if !bytes.Equal(contents, payload) {
		t.Fatal("downloaded bytes differ from the served payload")
	}
	if _, err := os.Stat(part); !os.IsNotExist(err) {
		t.Fatal("partial file still present after a completed download")
	}
}

func TestDownloadRestartsWhenRangeIsIgnored(t *testing.T) {
	payload := testPayload()
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.WriteHeader(http.StatusOK)
		writer.Write(payload)
	}))
	defer server.Close()
	destination := filepath.Join(t.TempDir(), "model.bin")
	if err := os.WriteFile(destination+".part", []byte("stale-garbage"), 0o644); err != nil {
		t.Fatalf("seed partial file: %v", err)
	}
	if _, err := downloadFile(context.Background(), server.Client(), server.URL+"/model.bin", destination,
		int64(len(payload)), sha256HexOf(payload), false, false, nil); err != nil {
		t.Fatalf("downloadFile(restart): %v", err)
	}
	contents, err := os.ReadFile(destination)
	if err != nil {
		t.Fatalf("read destination: %v", err)
	}
	if !bytes.Equal(contents, payload) {
		t.Fatal("restarted download did not replace the stale partial file")
	}
}

func TestDownloadRejectsDigestMismatch(t *testing.T) {
	payload := testPayload()
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Write(payload)
	}))
	defer server.Close()
	destination := filepath.Join(t.TempDir(), "model.bin")
	_, err := downloadFile(context.Background(), server.Client(), server.URL+"/model.bin", destination,
		int64(len(payload)), strings.Repeat("0", 64), false, false, nil)
	if err == nil || !isDataError(err) {
		t.Fatalf("downloadFile(wrong digest) error = %v, want data error", err)
	}
	if _, statErr := os.Stat(destination); !os.IsNotExist(statErr) {
		t.Fatal("a digest-mismatched download was left at the final path")
	}
	if _, statErr := os.Stat(destination + ".part"); !os.IsNotExist(statErr) {
		t.Fatal("a digest-mismatched partial file was kept")
	}
}

// TestDownloadFollowsCDNRedirect pins the transfer-client behavior that the
// Hugging Face Xet and GitHub release CDNs require: the resolve URL answers
// 302 to a CDN object URL, and the download must follow it. The default client
// (nil) is the production path; the test server is HTTP so the HTTPS-downgrade
// guard does not apply to a plain HTTP chain.
func TestDownloadFollowsCDNRedirect(t *testing.T) {
	payload := testPayload()
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/resolve/main/model.bin":
			http.Redirect(writer, request, "/cdn-bridge/model.bin", http.StatusFound)
		case "/cdn-bridge/model.bin":
			writer.Header().Set("Content-Length", strconv.Itoa(len(payload)))
			writer.Write(payload)
		default:
			http.NotFound(writer, request)
		}
	}))
	defer server.Close()
	destination := filepath.Join(t.TempDir(), "model.bin")
	verified, err := downloadFile(context.Background(), nil, server.URL+"/resolve/main/model.bin", destination,
		int64(len(payload)), sha256HexOf(payload), false, false, nil)
	if err != nil {
		t.Fatalf("downloadFile(redirect): %v", err)
	}
	if verified.Status != "DOWNLOADED" || verified.SHA256 != sha256HexOf(payload) {
		t.Errorf("verified = %+v", verified)
	}
	contents, err := os.ReadFile(destination)
	if err != nil {
		t.Fatalf("read destination: %v", err)
	}
	if !bytes.Equal(contents, payload) {
		t.Fatal("downloaded bytes differ from the served payload")
	}
}

func TestVerifyFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "artifact.bin")
	contents := []byte("verified bytes")
	if err := os.WriteFile(path, contents, 0o644); err != nil {
		t.Fatalf("write artifact: %v", err)
	}
	digest := sha256HexOf(contents)
	verified, err := VerifyFile(path, int64(len(contents)), digest)
	if err != nil {
		t.Fatalf("VerifyFile: %v", err)
	}
	if verified.SHA256 != digest || verified.Size != int64(len(contents)) {
		t.Fatalf("verified = %+v", verified)
	}
	if _, err := VerifyFile(path, int64(len(contents))+1, digest); err == nil || !isDataError(err) {
		t.Fatalf("VerifyFile(wrong size) error = %v, want data error", err)
	}
	if _, err := VerifyFile(path, 0, strings.Repeat("f", 64)); err == nil || !isDataError(err) {
		t.Fatalf("VerifyFile(wrong sha) error = %v, want data error", err)
	}
	if _, err := VerifyFile(filepath.Join(t.TempDir(), "missing"), 0, ""); err == nil {
		t.Fatal("VerifyFile(missing) accepted")
	}
}

func TestExtractZipFlattensSingleTopLevelDirectory(t *testing.T) {
	archive := buildZip(t, map[string][]byte{
		"llama-b13171-bin-win-cpu-x64/llama-server.exe": []byte("fake-server"),
		"llama-b13171-bin-win-cpu-x64/ggml.dll":         []byte("fake-dll"),
	})
	archivePath := filepath.Join(t.TempDir(), "runtime.zip")
	if err := os.WriteFile(archivePath, archive, 0o644); err != nil {
		t.Fatalf("write archive: %v", err)
	}
	destination := filepath.Join(t.TempDir(), "runtime", "b13171-cpu")
	if err := ExtractZip(archivePath, destination); err != nil {
		t.Fatalf("ExtractZip: %v", err)
	}
	if !isFile(filepath.Join(destination, "llama-server.exe")) {
		t.Fatal("llama-server.exe was not flattened into the runtime directory")
	}
	if !isFile(filepath.Join(destination, "ggml.dll")) {
		t.Fatal("ggml.dll was not flattened into the runtime directory")
	}
	if isFile(filepath.Join(destination, "llama-b13171-bin-win-cpu-x64", "llama-server.exe")) {
		t.Fatal("the zip's top-level directory was left nested")
	}
}

func TestSafeArchiveEntryRefusesTraversal(t *testing.T) {
	for _, name := range []string{"../evil.txt", "..\\evil.txt", "/absolute.txt", `C:\absolute.txt`, "a/../../evil.txt", ""} {
		if _, err := safeArchiveEntry(name); err == nil {
			t.Errorf("safeArchiveEntry(%q) accepted", name)
		}
	}
	for _, name := range []string{"llama-server.exe", "sub/ggml.dll", `sub\ggml.dll`} {
		if _, err := safeArchiveEntry(name); err != nil {
			t.Errorf("safeArchiveEntry(%q) error = %v", name, err)
		}
	}
}

func TestInstallRuntimeFromCachedZip(t *testing.T) {
	cache, err := NewCache(t.TempDir())
	if err != nil {
		t.Fatalf("NewCache: %v", err)
	}
	if err := cache.EnsureDirectories(); err != nil {
		t.Fatalf("EnsureDirectories: %v", err)
	}
	archive := buildZip(t, map[string][]byte{
		"llama-server.exe": []byte("fake-server"),
		"ggml.dll":         []byte("fake-dll"),
	})
	zipPath := filepath.Join(cache.DownloadsRoot(), "test-runtime.zip")
	if err := os.WriteFile(zipPath, archive, 0o644); err != nil {
		t.Fatalf("write runtime zip: %v", err)
	}
	variant := RuntimeVariant{Name: "testcpu", AssetName: "test-runtime.zip", Pinned: false}
	install, err := InstallRuntime(context.Background(), variant, InstallOptions{Cache: cache, AllowUnpinned: true})
	if err != nil {
		t.Fatalf("InstallRuntime: %v", err)
	}
	if install.Status != "INSTALLED" {
		t.Fatalf("install status = %q", install.Status)
	}
	if !isFile(cache.ServerExe("b13171", "testcpu")) {
		t.Fatal("installed runtime executable is missing")
	}
	if install.ZipSHA256 != sha256HexOf(archive) {
		t.Errorf("recorded zip sha = %q", install.ZipSHA256)
	}
	record := readRuntimeRecord(cache.RuntimeRecordPath("b13171", "testcpu"))
	if record == nil || record.ZipSHA256 != install.ZipSHA256 || record.ReleaseTag != ReleaseTag {
		t.Fatalf("runtime record = %+v", record)
	}
	again, err := InstallRuntime(context.Background(), variant, InstallOptions{Cache: cache, AllowUnpinned: true})
	if err != nil {
		t.Fatalf("InstallRuntime(present): %v", err)
	}
	if again.Status != "PRESENT" {
		t.Fatalf("second install status = %q, want PRESENT", again.Status)
	}
}

func TestInstallRuntimeRefusals(t *testing.T) {
	cache, err := NewCache(t.TempDir())
	if err != nil {
		t.Fatalf("NewCache: %v", err)
	}
	if err := cache.EnsureDirectories(); err != nil {
		t.Fatalf("EnsureDirectories: %v", err)
	}
	// NoDownload refuses to fetch a missing runtime.
	noDownloadVariant := RuntimeVariant{Name: "nodl", AssetName: "nodl.zip", Pinned: false}
	if _, err := InstallRuntime(context.Background(), noDownloadVariant, InstallOptions{Cache: cache, NoDownload: true}); err == nil || !isDataError(err) {
		t.Fatalf("InstallRuntime(no-download) error = %v, want data error", err)
	}
	// An unpinned variant requires the explicit opt-in.
	if _, err := InstallRuntime(context.Background(), noDownloadVariant, InstallOptions{Cache: cache, AllowUnpinned: false}); err == nil || !isDataError(err) {
		t.Fatalf("InstallRuntime(unpinned, no opt-in) error = %v, want data error", err)
	}
	// An installed runtime whose record contradicts the pinned digest is refused.
	root := cache.RuntimeDir(ReleaseTag, "cpu")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatalf("mkdir runtime: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, ServerExecutableName), []byte("fake"), 0o644); err != nil {
		t.Fatalf("write fake runtime: %v", err)
	}
	if err := writeJSONFile(cache.RuntimeRecordPath(ReleaseTag, "cpu"), RuntimeRecord{
		SchemaVersion: SchemaVersion, ReleaseTag: ReleaseTag, Variant: "cpu",
		Asset: "fake.zip", ZipSHA256: strings.Repeat("0", 64), Pinned: true,
	}); err != nil {
		t.Fatalf("write runtime record: %v", err)
	}
	cpu, err := LookupRuntimeVariant("cpu")
	if err != nil {
		t.Fatalf("LookupRuntimeVariant: %v", err)
	}
	if _, err := InstallRuntime(context.Background(), cpu, InstallOptions{Cache: cache}); err == nil || !isDataError(err) {
		t.Fatalf("InstallRuntime(pinned record mismatch) error = %v, want data error", err)
	}
}

// TestInstallRuntimeWithCUDARTCompanion pins the CUDA install shape: both the
// llama.cpp archive and the cudart companion are extracted into the runtime
// directory, both digests are recorded, a missing marker is repaired from the
// cached archives, and a contradicting companion digest is refused.
func TestInstallRuntimeWithCUDARTCompanion(t *testing.T) {
	cache, err := NewCache(t.TempDir())
	if err != nil {
		t.Fatalf("NewCache: %v", err)
	}
	if err := cache.EnsureDirectories(); err != nil {
		t.Fatalf("EnsureDirectories: %v", err)
	}
	mainArchive := buildZip(t, map[string][]byte{
		"llama-b13171-bin-win-cuda-12.4-x64/llama-server.exe": []byte("fake-cuda-server"),
		"llama-b13171-bin-win-cuda-12.4-x64/ggml-cuda.dll":    []byte("fake-cuda-backend"),
	})
	companionArchive := buildZip(t, map[string][]byte{
		"cublas64_12.dll":   []byte("fake-cublas"),
		"cublasLt64_12.dll": []byte("fake-cublaslt"),
		"cudart64_12.dll":   []byte("fake-cudart"),
	})
	mainZip := filepath.Join(cache.DownloadsRoot(), "test-cuda.zip")
	companionZip := filepath.Join(cache.DownloadsRoot(), "test-cudart.zip")
	if err := os.WriteFile(mainZip, mainArchive, 0o644); err != nil {
		t.Fatalf("write main zip: %v", err)
	}
	if err := os.WriteFile(companionZip, companionArchive, 0o644); err != nil {
		t.Fatalf("write companion zip: %v", err)
	}
	variant := RuntimeVariant{
		Name: "testcuda", Tag: "b13171",
		AssetName: "test-cuda.zip", Size: int64(len(mainArchive)), SHA256: sha256HexOf(mainArchive), Pinned: true,
		Engine: EngineLlamaCPP, GPU: true,
		CompanionAssetName: "test-cudart.zip", CompanionSize: int64(len(companionArchive)),
		CompanionSHA256: sha256HexOf(companionArchive), CompanionMarker: "cublasLt64_12.dll",
	}
	install, err := InstallRuntime(context.Background(), variant, InstallOptions{Cache: cache})
	if err != nil {
		t.Fatalf("InstallRuntime(cuda): %v", err)
	}
	root := cache.RuntimeDir("b13171", variant.Name)
	if install.Status != "INSTALLED" {
		t.Fatalf("install status = %q, want INSTALLED", install.Status)
	}
	for _, name := range []string{ServerExecutableName, "ggml-cuda.dll", "cublasLt64_12.dll", "cublas64_12.dll", "cudart64_12.dll"} {
		if !isFile(filepath.Join(root, name)) {
			t.Errorf("runtime directory is missing %s after install", name)
		}
	}
	if install.ZipSHA256 != variant.SHA256 || install.CompanionZipSHA256 != variant.CompanionSHA256 {
		t.Errorf("install digests = (%q, %q)", install.ZipSHA256, install.CompanionZipSHA256)
	}
	if install.CompanionAsset != "test-cudart.zip" || install.CompanionZipBytes != int64(len(companionArchive)) {
		t.Errorf("install companion = (%q, %d)", install.CompanionAsset, install.CompanionZipBytes)
	}
	record := readRuntimeRecord(cache.RuntimeRecordPath("b13171", variant.Name))
	if record == nil || record.ZipSHA256 != variant.SHA256 || record.CompanionZipSHA256 != variant.CompanionSHA256 {
		t.Fatalf("runtime record = %+v", record)
	}
	if record.CompanionAsset != "test-cudart.zip" || record.CompanionURL == "" {
		t.Errorf("runtime record companion metadata = %+v", record)
	}

	// Second install with both archives and marker present: PRESENT.
	again, err := InstallRuntime(context.Background(), variant, InstallOptions{Cache: cache})
	if err != nil {
		t.Fatalf("InstallRuntime(present): %v", err)
	}
	if again.Status != "PRESENT" || again.CompanionZipSHA256 != variant.CompanionSHA256 {
		t.Errorf("second install = %+v, want PRESENT with the recorded companion digest", again)
	}

	// Remove the companion marker: the next install repairs it from the cached
	// archives without a network read and reports INSTALLED.
	if err := os.Remove(filepath.Join(root, "cublasLt64_12.dll")); err != nil {
		t.Fatalf("remove companion marker: %v", err)
	}
	repaired, err := InstallRuntime(context.Background(), variant, InstallOptions{Cache: cache})
	if err != nil {
		t.Fatalf("InstallRuntime(repair): %v", err)
	}
	if repaired.Status != "INSTALLED" || !isFile(filepath.Join(root, "cublasLt64_12.dll")) {
		t.Errorf("repair install = %+v, marker present=%t", repaired, isFile(filepath.Join(root, "cublasLt64_12.dll")))
	}

	// A record whose cudart digest contradicts the pinned companion is refused.
	written := readRuntimeRecord(cache.RuntimeRecordPath("b13171", variant.Name))
	if written == nil {
		t.Fatalf("runtime record missing after install")
	}
	written.CompanionZipSHA256 = strings.Repeat("0", 64)
	if writeErr := writeJSONFile(cache.RuntimeRecordPath("b13171", variant.Name), written); writeErr != nil {
		t.Fatalf("write runtime record: %v", writeErr)
	}
	if _, err := InstallRuntime(context.Background(), variant, InstallOptions{Cache: cache}); err == nil || !isDataError(err) {
		t.Fatalf("InstallRuntime(companion record mismatch) error = %v, want data error", err)
	}
}

// isDataError reports whether err is classified as a verification/data error.
func isDataError(err error) bool { return journal.IsData(err) }
