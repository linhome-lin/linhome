package local

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/linhome/lin/internal/journal"
)

// RuntimeRecord is the install record written beside llama-server.exe. It keeps
// the URL, byte size, and verified SHA-256 of the zip(s) the executable came
// from: the main llama.cpp archive and, for CUDA variants, the cudart companion
// archive. The pinned registry digests are enforced by the installer and
// re-checked by the start preflight.
type RuntimeRecord struct {
	SchemaVersion      int    `json:"schemaVersion"`
	ReleaseTag         string `json:"releaseTag"`
	Variant            string `json:"variant"`
	Asset              string `json:"asset"`
	URL                string `json:"url"`
	ZipBytes           int64  `json:"zipBytes"`
	ZipSHA256          string `json:"zipSha256"`
	CompanionAsset     string `json:"companionAsset,omitempty"`
	CompanionURL       string `json:"companionUrl,omitempty"`
	CompanionZipBytes  int64  `json:"companionZipBytes,omitempty"`
	CompanionZipSHA256 string `json:"companionZipSha256,omitempty"`
	Pinned             bool   `json:"pinned"`
	InstalledAtUTC     string `json:"installedAtUtc"`
}

// InstallOptions configures one runtime install.
type InstallOptions struct {
	Cache *Cache
	// Client overrides the artifact HTTP client (tests).
	Client *http.Client
	// Tag overrides the variant's release tag.
	Tag string
	// NoDownload refuses to fetch the zip and prints the manual command.
	NoDownload bool
	// Force re-downloads and re-extracts even when the runtime is present.
	Force bool
	// AllowUnpinned permits an artifact without a pinned digest: the computed zip
	// digest is recorded instead of checked against a pinned value.
	AllowUnpinned bool
	// Progress receives download progress events.
	Progress func(Progress)
}

// RuntimeInstall is the settled outcome of one runtime install.
type RuntimeInstall struct {
	ReleaseTag         string `json:"releaseTag"`
	Variant            string `json:"variant"`
	Asset              string `json:"asset"`
	URL                string `json:"url"`
	CompanionAsset     string `json:"companionAsset,omitempty"`
	CompanionURL       string `json:"companionUrl,omitempty"`
	Path               string `json:"path"`
	Root               string `json:"root"`
	Status             string `json:"status"`
	ZipBytes           int64  `json:"zipBytes,omitempty"`
	ZipSHA256          string `json:"zipSha256,omitempty"`
	CompanionZipBytes  int64  `json:"companionZipBytes,omitempty"`
	CompanionZipSHA256 string `json:"companionZipSha256,omitempty"`
}

// InstallRuntime installs (or verifies) the pinned llama-server build and, for
// a CUDA variant, its cudart companion DLL archive. Nothing is installed outside
// the cache, no service is registered, and every archive is extracted through
// the traversal-safe ExtractZip.
func InstallRuntime(ctx context.Context, variant RuntimeVariant, options InstallOptions) (RuntimeInstall, error) {
	if options.Cache == nil {
		return RuntimeInstall{}, journal.Usagef("local: a cache root is required to install the runtime")
	}
	tag := variant.ResolveTag(options.Tag)
	mainURL := variant.DownloadURL(tag)
	if err := validateArtifactURL(mainURL, false); err != nil {
		return RuntimeInstall{}, err
	}
	companionURL := ""
	if variant.HasCompanion() {
		companionURL = variant.CompanionDownloadURL(tag)
		if err := validateArtifactURL(companionURL, false); err != nil {
			return RuntimeInstall{}, err
		}
	}
	if err := options.Cache.EnsureDirectories(); err != nil {
		return RuntimeInstall{}, err
	}
	root := options.Cache.RuntimeDir(tag, variant.Name)
	exe := options.Cache.ServerExe(tag, variant.Name)
	install := RuntimeInstall{
		ReleaseTag:     tag,
		Variant:        variant.Name,
		Asset:          variant.AssetName,
		URL:            mainURL,
		CompanionAsset: variant.CompanionAssetName,
		CompanionURL:   companionURL,
		Path:           exe,
		Root:           root,
	}
	record := readRuntimeRecord(options.Cache.RuntimeRecordPath(tag, variant.Name))
	if !options.Force && isFile(exe) {
		// A wrong engine artifact is refused even when the executable is present.
		if record != nil && variant.Pinned && strings.TrimSpace(record.ZipSHA256) != "" &&
			!strings.EqualFold(record.ZipSHA256, variant.SHA256) {
			return install, journal.Dataf("local: the installed %s runtime at %s was built from zip sha256 %s, but the registry pins %s; remove %s or pass --force",
				variant.Name, root, record.ZipSHA256, variant.SHA256, root)
		}
		if record != nil && variant.HasCompanion() && variant.Pinned &&
			strings.TrimSpace(record.CompanionZipSHA256) != "" && strings.TrimSpace(variant.CompanionSHA256) != "" &&
			!strings.EqualFold(record.CompanionZipSHA256, variant.CompanionSHA256) {
			return install, journal.Dataf("local: the installed %s runtime at %s used cudart zip sha256 %s, but the registry pins %s; remove %s or pass --force",
				variant.Name, root, record.CompanionZipSHA256, variant.CompanionSHA256, root)
		}
		if runtimeCompanionPresent(root, variant) {
			install.Status = "PRESENT"
			if record != nil {
				install.ZipBytes = record.ZipBytes
				install.ZipSHA256 = record.ZipSHA256
				install.CompanionZipBytes = record.CompanionZipBytes
				install.CompanionZipSHA256 = record.CompanionZipSHA256
			}
			return install, nil
		}
		// The executable is present but the cudart companion marker is missing:
		// fall through and repair the install from the cached/downloaded zips.
	}
	if options.NoDownload {
		message := fmt.Sprintf("local: llama-server is not installed; --no-download refuses to fetch it. Download %s from %s", variant.AssetName, install.URL)
		if variant.HasCompanion() {
			message += fmt.Sprintf(" and %s from %s", variant.CompanionAssetName, companionURL)
			message += fmt.Sprintf(" and extract both archives into %s", root)
		} else {
			message += fmt.Sprintf(" and extract it to %s", root)
		}
		return install, journal.Dataf("%s", message)
	}
	if !variant.Pinned && !options.AllowUnpinned && strings.TrimSpace(variant.SHA256) == "" {
		return install, journal.Dataf("local: runtime variant %q has no pinned SHA-256; pass --allow-unpinned to install it and record the computed digest", variant.Name)
	}
	if variant.HasCompanion() && !variant.Pinned && !options.AllowUnpinned && strings.TrimSpace(variant.CompanionSHA256) == "" {
		return install, journal.Dataf("local: runtime variant %q has an unpinned cudart companion; pass --allow-unpinned to install it and record the computed digest", variant.Name)
	}

	mainZip, err := ensureRuntimeArchive(ctx, options, variant.AssetName, install.URL, variant.Size, variant.SHA256, variant.Pinned)
	if err != nil {
		return install, err
	}
	install.ZipBytes = sizeOf(mainZip)
	install.ZipSHA256, err = HashFile(mainZip)
	if err != nil {
		return install, fmt.Errorf("local: hash runtime archive: %w", err)
	}
	companionZip := ""
	if variant.HasCompanion() {
		companionZip, err = ensureRuntimeArchive(ctx, options, variant.CompanionAssetName, companionURL, variant.CompanionSize, variant.CompanionSHA256, variant.Pinned)
		if err != nil {
			return install, err
		}
		install.CompanionZipBytes = sizeOf(companionZip)
		install.CompanionZipSHA256, err = HashFile(companionZip)
		if err != nil {
			return install, fmt.Errorf("local: hash cudart companion archive: %w", err)
		}
	}

	staging := filepath.Join(options.Cache.DownloadsRoot(), fmt.Sprintf("extract-%s-%s", tag, variant.Name))
	if err := os.RemoveAll(staging); err != nil {
		return install, fmt.Errorf("local: clear runtime extraction staging: %w", err)
	}
	if err := ExtractZip(mainZip, staging); err != nil {
		return install, err
	}
	if companionZip != "" {
		if err := ExtractZip(companionZip, staging); err != nil {
			os.RemoveAll(staging)
			return install, err
		}
	}
	stagedExe := filepath.Join(staging, ServerExecutableName)
	if !isFile(stagedExe) {
		os.RemoveAll(staging)
		return install, journal.Dataf("local: %s does not contain %s; inspect the archive", variant.AssetName, ServerExecutableName)
	}
	if err := moveDirectoryContents(staging, root); err != nil {
		os.RemoveAll(staging)
		return install, err
	}
	_ = os.RemoveAll(staging)
	if !isFile(exe) {
		return install, journal.Dataf("local: %s is missing after extracting %s", exe, variant.AssetName)
	}
	if !runtimeCompanionPresent(root, variant) {
		return install, journal.Dataf("local: the %s marker is missing after extracting %s; inspect the archive", variant.CompanionMarker, variant.CompanionAssetName)
	}
	installed := RuntimeRecord{
		SchemaVersion:      SchemaVersion,
		ReleaseTag:         tag,
		Variant:            variant.Name,
		Asset:              variant.AssetName,
		URL:                install.URL,
		ZipBytes:           install.ZipBytes,
		ZipSHA256:          install.ZipSHA256,
		CompanionAsset:     variant.CompanionAssetName,
		CompanionURL:       companionURL,
		CompanionZipBytes:  install.CompanionZipBytes,
		CompanionZipSHA256: install.CompanionZipSHA256,
		Pinned:             variant.Pinned,
		InstalledAtUTC:     time.Now().UTC().Format(time.RFC3339Nano),
	}
	if err := writeJSONFile(options.Cache.RuntimeRecordPath(tag, variant.Name), installed); err != nil {
		return install, err
	}
	install.Status = "INSTALLED"
	return install, nil
}

// ensureRuntimeArchive makes one runtime zip available and verified under the
// downloads cache, downloading it when absent and enforcing pinned size/digest.
func ensureRuntimeArchive(ctx context.Context, options InstallOptions, assetName, rawURL string, expectedSize int64, expectedSHA string, pinned bool) (string, error) {
	zipPath := filepath.Join(options.Cache.DownloadsRoot(), assetName)
	if _, err := os.Stat(zipPath); err != nil {
		if !os.IsNotExist(err) {
			return "", fmt.Errorf("local: stat runtime archive %s: %w", zipPath, err)
		}
		if _, downloadErr := downloadFile(ctx, options.Client, rawURL, zipPath, expectedSize, expectedSHA, false, pinned || options.AllowUnpinned, options.Progress); downloadErr != nil {
			return "", downloadErr
		}
		return zipPath, nil
	}
	if expectedSize > 0 {
		info, err := os.Stat(zipPath)
		if err != nil {
			return "", fmt.Errorf("local: stat runtime archive %s: %w", zipPath, err)
		}
		if info.Size() != expectedSize {
			return "", journal.Dataf("local: runtime archive %s is %d bytes, expected %d; remove it and retry", zipPath, info.Size(), expectedSize)
		}
	}
	digest, err := HashFile(zipPath)
	if err != nil {
		return "", fmt.Errorf("local: hash runtime archive: %w", err)
	}
	if expectedSHA != "" && !strings.EqualFold(digest, expectedSHA) {
		return "", journal.Dataf("local: runtime archive %s has sha256 %s, expected %s; remove it and retry", zipPath, digest, expectedSHA)
	}
	if expectedSHA == "" && !options.AllowUnpinned {
		return "", journal.Dataf("local: runtime archive %s is unpinned; pass --allow-unpinned to trust the computed digest %s", zipPath, digest)
	}
	return zipPath, nil
}

// runtimeCompanionPresent reports whether the runtime directory carries the
// companion marker DLL (always true for variants without a companion).
func runtimeCompanionPresent(root string, variant RuntimeVariant) bool {
	if !variant.HasCompanion() {
		return true
	}
	marker := strings.TrimSpace(variant.CompanionMarker)
	if marker == "" {
		return true
	}
	return isFile(filepath.Join(root, marker))
}

// runtimeArtifactsComplete reports whether a cached runtime has its executable
// and, for a CUDA variant, its cudart companion marker.
func runtimeArtifactsComplete(cache *Cache, tag string, variant RuntimeVariant) bool {
	root := cache.RuntimeDir(tag, variant.Name)
	return isFile(filepath.Join(root, ServerExecutableName)) && runtimeCompanionPresent(root, variant)
}

// RuntimeInstalled reports whether the cached runtime for variant has its
// executable and, for a CUDA variant, its cudart companion marker.
func RuntimeInstalled(cache *Cache, tag string, variant RuntimeVariant) bool {
	return runtimeArtifactsComplete(cache, tag, variant)
}

// readRuntimeRecord reads a runtime install record, or nil when absent or
// malformed (a malformed record is treated as absent, like the prototype).
func readRuntimeRecord(path string) *RuntimeRecord {
	contents, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var record RuntimeRecord
	if err := json.Unmarshal(contents, &record); err != nil {
		return nil
	}
	return &record
}

// sizeOf returns a file's size, or 0.
func sizeOf(path string) int64 {
	info, err := os.Stat(path)
	if err != nil {
		return 0
	}
	return info.Size()
}

// writeJSONFile writes pretty JSON atomically (temp file + rename).
func writeJSONFile(path string, value any) error {
	safe, err := SafePath(path, "local state file")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(safe), 0o755); err != nil {
		return fmt.Errorf("local: create state directory: %w", err)
	}
	encoded, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return fmt.Errorf("local: encode %s: %w", safe, err)
	}
	encoded = append(encoded, '\n')
	temp := safe + ".tmp"
	if err := os.WriteFile(temp, encoded, 0o644); err != nil {
		return fmt.Errorf("local: write %s: %w", safe, err)
	}
	if err := os.Rename(temp, safe); err != nil {
		os.Remove(temp)
		return fmt.Errorf("local: replace %s: %w", safe, err)
	}
	return nil
}
