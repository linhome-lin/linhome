package local

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/linhome/lin/internal/journal"
)

// Progress is one download progress report.
type Progress struct {
	URL            string
	Path           string
	Bytes          int64
	Total          int64
	Percent        float64
	BytesPerSecond float64
}

// FetchOptions configures one model fetch.
type FetchOptions struct {
	Cache *Cache
	// Client overrides the artifact HTTP client (tests).
	Client *http.Client
	// Offline trusts only the pinned identity and a present cache; it never
	// resolves or downloads.
	Offline bool
	// Force re-downloads even when the cache holds a verified file.
	Force bool
	// DryRun prints the plan and performs no network or write.
	DryRun bool
	// AllowUnpinned permits an artifact with no expected SHA-256 (the computed
	// digest is then recorded and printed). Off by default: no silent trust.
	AllowUnpinned bool
	// Preflight overrides the fetch-phase host probes (tests).
	Preflight PreflightOptions
	// RuntimeVariant and RuntimeTag make the disk preflight count the runtime
	// archive when the caller also installs the runtime.
	RuntimeVariant *RuntimeVariant
	RuntimeTag     string
	// Progress receives download progress events (nil discards them).
	Progress func(Progress)
}

// FetchResult is the settled outcome of one model fetch.
type FetchResult struct {
	Name     string `json:"name,omitempty"`
	Preset   string `json:"preset,omitempty"`
	Repo     string `json:"repo"`
	File     string `json:"file"`
	Revision string `json:"revision"`
	Commit   string `json:"commit,omitempty"`
	URL      string `json:"url"`
	Path     string `json:"path"`
	Size     int64  `json:"size"`
	SHA256   string `json:"sha256,omitempty"`
	Status   string `json:"status"`
	Offline  bool   `json:"offline,omitempty"`
	// Preflight is the fetch-phase check report the download was gated on.
	Preflight *PreflightReport `json:"preflight,omitempty"`
}

// FetchModel resolves, downloads with resume, and verifies one GGUF into the
// cache. The pinned size/digest in the spec are the trust anchor: the resolver
// must agree with them, and the downloaded bytes must match them before the file
// is visible under its final name.
func FetchModel(ctx context.Context, spec ModelSpec, options FetchOptions) (FetchResult, error) {
	if options.Cache == nil {
		return FetchResult{}, journal.Usagef("local: a cache root is required to fetch a model")
	}
	if err := spec.Validate(); err != nil {
		return FetchResult{}, err
	}
	destination := options.Cache.ModelPath(spec)
	result := FetchResult{
		Name:     spec.Name,
		Preset:   spec.Name,
		Repo:     spec.Repo,
		File:     spec.File,
		Revision: revisionOr(spec.Revision),
		URL:      spec.ResolveURL(),
		Path:     destination,
		Size:     spec.Size,
		SHA256:   spec.SHA256,
		Offline:  options.Offline,
	}

	// Preflight before any network or write: size, revision, digest, license,
	// URL, cache fence, and the free disk the bytes will occupy.
	report := RunPreflight(ctx, PreflightRequest{
		Cache:          options.Cache,
		Phase:          PhaseFetch,
		Model:          &spec,
		ModelPath:      destination,
		RuntimeVariant: options.RuntimeVariant,
		RuntimeTag:     options.RuntimeTag,
		Offline:        options.Offline,
		AllowUnpinned:  options.AllowUnpinned,
		IncludeRuntime: options.RuntimeVariant != nil,
		Options:        options.Preflight,
	})
	result.Preflight = &report
	if err := report.Err(); err != nil {
		return result, err
	}
	// A dry run is read-only: no cache directory is created for it.
	if !options.DryRun {
		if err := options.Cache.EnsureDirectories(); err != nil {
			return FetchResult{}, err
		}
	}

	present, err := cachedModel(destination, spec.Size, spec.SHA256, options.AllowUnpinned)
	if err != nil {
		return result, err
	}
	if present != nil {
		result.Size = present.Size
		result.SHA256 = present.SHA256
		result.Status = "PRESENT"
		return result, nil
	}

	if options.DryRun {
		result.Status = "DRY-RUN"
		return result, nil
	}
	if options.Offline {
		return result, journal.Dataf("local: %s is not in the cache and --offline refuses to download it; fetch it with: lin local fetch --model %s", destination, spec.Name)
	}

	resolved, err := ResolveModel(ctx, options.Client, spec)
	if err != nil {
		return result, err
	}
	if expected := strings.ToLower(strings.TrimSpace(spec.SHA256)); expected != "" && resolved.SHA256 != "" && resolved.SHA256 != expected {
		return result, journal.Dataf("local: the resolver reports sha256 %s for %s/%s, but the pinned spec says %s", resolved.SHA256, spec.Repo, spec.File, expected)
	}
	if spec.Size > 0 && resolved.Size > 0 && resolved.Size != spec.Size {
		return result, journal.Dataf("local: the resolver reports %d bytes for %s/%s, but the pinned spec says %d", resolved.Size, spec.Repo, spec.File, spec.Size)
	}
	expectedSize := spec.Size
	if expectedSize == 0 {
		expectedSize = resolved.Size
	}
	expectedSHA := strings.ToLower(strings.TrimSpace(spec.SHA256))
	if expectedSHA == "" {
		expectedSHA = resolved.SHA256
	}
	if expectedSHA == "" && !options.AllowUnpinned {
		return result, journal.Dataf("local: the resolver reported no SHA-256 for %s/%s; refusing to trust it (pass --allow-unpinned to record the computed digest)", spec.Repo, spec.File)
	}
	downloaded, err := downloadFile(ctx, options.Client, resolved.URL, destination, expectedSize, expectedSHA, options.Force, options.AllowUnpinned, options.Progress)
	if err != nil {
		return result, err
	}
	result.Size = downloaded.Size
	result.SHA256 = downloaded.SHA256
	result.Commit = resolved.Commit
	result.Status = downloaded.Status
	return result, nil
}

// cachedModel returns the verified cached file when one is present and trusted.
// It returns (nil, nil) when the caller should download. A present file that is
// unpinned is trusted only with AllowUnpinned; a present file with a wrong
// digest is re-downloaded rather than used (the prototype does the same).
func cachedModel(destination string, expectedSize int64, expectedSHA string, allowUnpinned bool) (*VerifiedFile, error) {
	info, err := os.Stat(destination)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("local: stat cached model %s: %w", destination, err)
	}
	_ = info
	verified, err := VerifyFile(destination, expectedSize, expectedSHA)
	if err != nil {
		if journal.IsData(err) {
			// A cache entry that no longer matches the pinned identity is
			// replaced, not rejected: the file is corrupt or stale.
			if removeErr := os.Remove(destination); removeErr != nil {
				return nil, fmt.Errorf("local: remove corrupt cached model %s: %w", destination, removeErr)
			}
			return nil, nil
		}
		return nil, err
	}
	if strings.TrimSpace(expectedSHA) == "" && !allowUnpinned {
		return nil, journal.Dataf("local: cached model %s has no pinned SHA-256; pass --allow-unpinned to trust the computed digest %s", destination, verified.SHA256)
	}
	verified.Status = "PRESENT"
	return &verified, nil
}

// downloadFile downloads rawURL to destination with resume support and verifies
// the result. The partial file lives at destination+".part" and is renamed into
// place only after the size and digest check, so a failed transfer never
// produces a usable-looking artifact.
func downloadFile(ctx context.Context, client *http.Client, rawURL, destination string, expectedSize int64, expectedSHA string, force, allowUnpinned bool, progress func(Progress)) (VerifiedFile, error) {
	if client == nil {
		client = NewDownloadClient()
	}
	destination, err := SafePath(destination, "download destination")
	if err != nil {
		return VerifiedFile{}, err
	}
	if err := os.MkdirAll(filepath.Dir(destination), 0o755); err != nil {
		return VerifiedFile{}, fmt.Errorf("local: create download directory: %w", err)
	}
	if force {
		_ = os.Remove(destination)
		_ = os.Remove(destination + ".part")
	}
	if verified, err := existingDownload(destination, expectedSize, expectedSHA, allowUnpinned); err == nil && verified != nil {
		return *verified, nil
	} else if err != nil {
		return VerifiedFile{}, err
	}

	part := destination + ".part"
	for attempt := 0; attempt < 2; attempt++ {
		offset := int64(0)
		if info, statErr := os.Stat(part); statErr == nil {
			offset = info.Size()
		}
		if expectedSize > 0 && offset > expectedSize {
			if err := os.Remove(part); err != nil {
				return VerifiedFile{}, fmt.Errorf("local: remove oversized partial download: %w", err)
			}
			offset = 0
		}
		if expectedSize > 0 && offset == expectedSize {
			// The previous run downloaded everything but crashed before the
			// rename. Verify the partial file before adopting it.
			verified, verifyErr := VerifyFile(part, expectedSize, expectedSHA)
			if verifyErr == nil {
				if err := replaceFile(part, destination); err != nil {
					return VerifiedFile{}, err
				}
				verified.Path = destination
				verified.Status = "DOWNLOADED"
				return verified, nil
			}
			_ = os.Remove(part)
			offset = 0
		}

		request, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
		if err != nil {
			return VerifiedFile{}, journal.Usagef("local: build download request: %v", err)
		}
		request.Header.Set("user-agent", UserAgent)
		if offset > 0 {
			request.Header.Set("range", fmt.Sprintf("bytes=%d-", offset))
		}
		response, err := client.Do(request)
		if err != nil {
			return VerifiedFile{}, fmt.Errorf("local: download %s: %w", rawURL, err)
		}
		switch response.StatusCode {
		case http.StatusPartialContent:
			if offset == 0 {
				response.Body.Close()
				return VerifiedFile{}, journal.Dataf("local: %s answered 206 without a resume request", rawURL)
			}
		case http.StatusOK:
			// The server ignored (or we did not send) a Range request: restart.
			offset = 0
		case http.StatusRequestedRangeNotSatisfiable:
			response.Body.Close()
			_ = os.Remove(part)
			continue
		default:
			snippet, _ := io.ReadAll(io.LimitReader(response.Body, 2048))
			response.Body.Close()
			return VerifiedFile{}, journal.Dataf("local: download %s returned HTTP %d: %s", rawURL, response.StatusCode, strings.TrimSpace(string(snippet)))
		}

		if err := writeDownload(response, part, offset, rawURL, expectedSize, progress); err != nil {
			response.Body.Close()
			return VerifiedFile{}, err
		}
		response.Body.Close()

		verified, err := VerifyFile(part, expectedSize, expectedSHA)
		if err != nil {
			_ = os.Remove(part)
			return VerifiedFile{}, err
		}
		if strings.TrimSpace(expectedSHA) == "" && !allowUnpinned {
			_ = os.Remove(part)
			return VerifiedFile{}, journal.Dataf("local: %s downloaded without a pinned SHA-256; refusing to trust it (pass --allow-unpinned to record %s)", rawURL, verified.SHA256)
		}
		if err := replaceFile(part, destination); err != nil {
			return VerifiedFile{}, err
		}
		verified.Path = destination
		verified.Status = "DOWNLOADED"
		if progress != nil {
			total := expectedSize
			if total <= 0 {
				total = verified.Size
			}
			progress(Progress{URL: rawURL, Path: destination, Bytes: verified.Size, Total: total, Percent: 100})
		}
		return verified, nil
	}
	return VerifiedFile{}, journal.Dataf("local: could not resume %s after discarding an inconsistent partial file", rawURL)
}

// existingDownload returns a verified present destination, or nil when the
// caller should download. Unlike cachedModel it is used after the model-level
// pre-check and only reports what it finds.
func existingDownload(destination string, expectedSize int64, expectedSHA string, allowUnpinned bool) (*VerifiedFile, error) {
	if _, err := os.Stat(destination); err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("local: stat download destination %s: %w", destination, err)
	}
	verified, err := VerifyFile(destination, expectedSize, expectedSHA)
	if err != nil {
		if journal.IsData(err) {
			return nil, nil
		}
		return nil, err
	}
	if strings.TrimSpace(expectedSHA) == "" && !allowUnpinned {
		return nil, nil
	}
	verified.Status = "PRESENT"
	return &verified, nil
}

// writeDownload streams the response body into the partial file, hashing the
// resumed prefix first so the final digest covers the whole artifact.
func writeDownload(response *http.Response, part string, offset int64, rawURL string, expectedSize int64, progress func(Progress)) error {
	file, err := os.OpenFile(part, os.O_RDWR|os.O_CREATE, 0o644)
	if err != nil {
		return fmt.Errorf("local: open partial download: %w", err)
	}
	defer file.Close()
	hasher := sha256.New()
	source := io.Reader(response.Body)
	total := expectedSize
	if total <= 0 {
		if response.ContentLength > 0 {
			total = offset + response.ContentLength
		}
	}
	reporter := newProgressReporter(rawURL, part, offset, total, progress)
	if offset > 0 {
		if _, err := file.Seek(0, io.SeekStart); err != nil {
			return fmt.Errorf("local: seek partial download: %w", err)
		}
		if _, err := io.Copy(hasher, io.LimitReader(file, offset)); err != nil {
			return fmt.Errorf("local: hash resumed prefix: %w", err)
		}
	}
	if _, err := file.Seek(offset, io.SeekStart); err != nil {
		return fmt.Errorf("local: seek partial download: %w", err)
	}
	if err := file.Truncate(offset); err != nil {
		return fmt.Errorf("local: truncate partial download: %w", err)
	}
	source = io.TeeReader(response.Body, hasher)
	writer := io.MultiWriter(file, reporter)
	if _, err := io.Copy(writer, source); err != nil {
		return fmt.Errorf("local: download %s: %w", rawURL, err)
	}
	if err := file.Sync(); err != nil {
		return fmt.Errorf("local: sync partial download: %w", err)
	}
	return nil
}

// progressReporter throttles progress callbacks (every 4 MiB or on completion).
type progressReporter struct {
	url      string
	path     string
	start    time.Time
	last     int64
	lastEmit int64
	lastTime time.Time
	written  int64
	total    int64
	callback func(Progress)
}

func newProgressReporter(url, path string, offset, total int64, callback func(Progress)) *progressReporter {
	now := time.Now()
	return &progressReporter{url: url, path: path, start: now, last: offset, lastEmit: offset, lastTime: now, written: offset, total: total, callback: callback}
}

// Write implements io.Writer.
func (reporter *progressReporter) Write(data []byte) (int, error) {
	reporter.written += int64(len(data))
	if reporter.callback == nil {
		return len(data), nil
	}
	if reporter.written-reporter.lastEmit < 4<<20 && (reporter.total <= 0 || reporter.written < reporter.total) {
		return len(data), nil
	}
	reporter.lastEmit = reporter.written
	reporter.emit()
	return len(data), nil
}

// emit reports the current progress.
func (reporter *progressReporter) emit() {
	now := time.Now()
	interval := now.Sub(reporter.lastTime).Seconds()
	perSecond := 0.0
	if interval > 0 {
		perSecond = float64(reporter.written-reporter.last) / interval
	}
	reporter.last = reporter.written
	reporter.lastTime = now
	percent := 0.0
	if reporter.total > 0 {
		percent = float64(reporter.written) / float64(reporter.total) * 100
	}
	reporter.callback(Progress{
		URL: reporter.url, Path: reporter.path, Bytes: reporter.written,
		Total: reporter.total, Percent: percent, BytesPerSecond: perSecond,
	})
}

// replaceFile atomically moves part over destination.
func replaceFile(part, destination string) error {
	_ = os.Remove(destination)
	if err := os.Rename(part, destination); err != nil {
		return fmt.Errorf("local: finalize download %s: %w", destination, err)
	}
	return nil
}

// revisionOr defaults a revision to main.
func revisionOr(revision string) string {
	if strings.TrimSpace(revision) == "" {
		return "main"
	}
	return revision
}
