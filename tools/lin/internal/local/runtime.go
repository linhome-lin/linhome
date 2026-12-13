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

// RuntimeRecord is the install record written beside llama-server.exe. GitHub
// publishes no checksum for release assets, so the record keeps the URL, byte
// size, and computed SHA-256 of the zip the executable came from; the CPU
// variant additionally has a pinned digest the installer enforces.
type RuntimeRecord struct {
	SchemaVersion  int    `json:"schemaVersion"`
	ReleaseTag     string `json:"releaseTag"`
	Variant        string `json:"variant"`
	Asset          string `json:"asset"`
	URL            string `json:"url"`
	ZipBytes       int64  `json:"zipBytes"`
	ZipSHA256      string `json:"zipSha256"`
	Pinned         bool   `json:"pinned"`
	InstalledAtUTC string `json:"installedAtUtc"`
}

// InstallOptions configures one runtime install.
type InstallOptions struct {
	Cache *Cache
	// Client overrides the artifact HTTP client (tests).
	Client *http.Client
	// Tag overrides the pinned release tag.
	Tag string
	// NoDownload refuses to fetch the zip and prints the manual command.
	NoDownload bool
	// Force re-downloads and re-extracts even when the runtime is present.
	Force bool
	// AllowUnpinned permits an unpinned variant (the CUDA build): the computed
	// zip digest is recorded instead of checked against a pinned value.
	AllowUnpinned bool
	// Progress receives download progress events.
	Progress func(Progress)
}

// RuntimeInstall is the settled outcome of one runtime install.
type RuntimeInstall struct {
	ReleaseTag string `json:"releaseTag"`
	Variant    string `json:"variant"`
	Asset      string `json:"asset"`
	URL        string `json:"url"`
	Path       string `json:"path"`
	Root       string `json:"root"`
	Status     string `json:"status"`
	ZipBytes   int64  `json:"zipBytes,omitempty"`
	ZipSHA256  string `json:"zipSha256,omitempty"`
}

// InstallRuntime installs (or verifies) the pinned llama-server build. Nothing
// is installed outside the cache, no service is registered, and the archive is
// extracted through the traversal-safe ExtractZip.
func InstallRuntime(ctx context.Context, variant RuntimeVariant, options InstallOptions) (RuntimeInstall, error) {
	if options.Cache == nil {
		return RuntimeInstall{}, journal.Usagef("local: a cache root is required to install the runtime")
	}
	tag := strings.TrimSpace(options.Tag)
	if tag == "" {
		tag = ReleaseTag
	}
	if err := validateArtifactURL(variant.DownloadURL(tag), false); err != nil {
		return RuntimeInstall{}, err
	}
	if err := options.Cache.EnsureDirectories(); err != nil {
		return RuntimeInstall{}, err
	}
	root := options.Cache.RuntimeDir(tag, variant.Name)
	exe := options.Cache.ServerExe(tag, variant.Name)
	install := RuntimeInstall{
		ReleaseTag: tag,
		Variant:    variant.Name,
		Asset:      variant.AssetName,
		URL:        variant.DownloadURL(tag),
		Path:       exe,
		Root:       root,
	}
	record := readRuntimeRecord(options.Cache.RuntimeRecordPath(tag, variant.Name))
	if !options.Force && isFile(exe) {
		if record != nil && variant.Pinned && record.ZipSHA256 != "" && !strings.EqualFold(record.ZipSHA256, variant.SHA256) {
			return install, journal.Dataf("local: the installed %s runtime at %s was built from zip sha256 %s, but the registry pins %s; remove %s or pass --force", variant.Name, root, record.ZipSHA256, variant.SHA256, root)
		}
		install.Status = "PRESENT"
		if record != nil {
			install.ZipBytes = record.ZipBytes
			install.ZipSHA256 = record.ZipSHA256
		}
		return install, nil
	}
	if options.NoDownload {
		return install, journal.Dataf("local: llama-server is not installed; --no-download refuses to fetch it. Download %s from %s and extract it to %s", variant.AssetName, install.URL, root)
	}
	if !variant.Pinned && !options.AllowUnpinned && strings.TrimSpace(variant.SHA256) == "" {
		return install, journal.Dataf("local: runtime variant %q has no pinned SHA-256; pass --allow-unpinned to install it and record the computed digest", variant.Name)
	}

	zipPath := filepath.Join(options.Cache.DownloadsRoot(), variant.AssetName)
	if _, err := os.Stat(zipPath); err != nil {
		if !os.IsNotExist(err) {
			return install, fmt.Errorf("local: stat runtime archive %s: %w", zipPath, err)
		}
		downloaded, err := downloadFile(ctx, options.Client, install.URL, zipPath, variant.Size, variant.SHA256, false, variant.Pinned || options.AllowUnpinned, options.Progress)
		if err != nil {
			return install, err
		}
		install.ZipBytes = downloaded.Size
		install.ZipSHA256 = downloaded.SHA256
	} else {
		if variant.Size > 0 {
			info, err := os.Stat(zipPath)
			if err != nil {
				return install, fmt.Errorf("local: stat runtime archive %s: %w", zipPath, err)
			}
			if info.Size() != variant.Size {
				return install, journal.Dataf("local: runtime archive %s is %d bytes, expected %d; remove it and retry", zipPath, info.Size(), variant.Size)
			}
		}
		digest, err := HashFile(zipPath)
		if err != nil {
			return install, fmt.Errorf("local: hash runtime archive: %w", err)
		}
		if variant.SHA256 != "" && !strings.EqualFold(digest, variant.SHA256) {
			return install, journal.Dataf("local: runtime archive %s has sha256 %s, expected %s; remove it and retry", zipPath, digest, variant.SHA256)
		}
		if variant.SHA256 == "" && !options.AllowUnpinned {
			return install, journal.Dataf("local: runtime archive %s is unpinned; pass --allow-unpinned to trust the computed digest %s", zipPath, digest)
		}
		install.ZipBytes = sizeOf(zipPath)
		install.ZipSHA256 = digest
	}

	staging := filepath.Join(options.Cache.DownloadsRoot(), fmt.Sprintf("extract-%s-%s", tag, variant.Name))
	if err := os.RemoveAll(staging); err != nil {
		return install, fmt.Errorf("local: clear runtime extraction staging: %w", err)
	}
	if err := ExtractZip(zipPath, staging); err != nil {
		return install, err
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
	installed := RuntimeRecord{
		SchemaVersion:  SchemaVersion,
		ReleaseTag:     tag,
		Variant:        variant.Name,
		Asset:          variant.AssetName,
		URL:            install.URL,
		ZipBytes:       install.ZipBytes,
		ZipSHA256:      install.ZipSHA256,
		Pinned:         variant.Pinned,
		InstalledAtUTC: time.Now().UTC().Format(time.RFC3339Nano),
	}
	if err := writeJSONFile(options.Cache.RuntimeRecordPath(tag, variant.Name), installed); err != nil {
		return install, err
	}
	install.Status = "INSTALLED"
	return install, nil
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
