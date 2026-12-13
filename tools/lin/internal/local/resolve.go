package local

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/linhome/lin/internal/journal"
)

// ResolvedFile is the Hugging Face resolver's answer for one repository file.
// Size and SHA256 are the LFS identity the pinned registry cross-checks; Commit
// names the exact repository commit the revision resolved to.
type ResolvedFile struct {
	URL    string `json:"url"`
	Status int    `json:"status"`
	Size   int64  `json:"size,omitempty"`
	SHA256 string `json:"sha256,omitempty"`
	Commit string `json:"commit,omitempty"`
}

// ResolveHop is one HTTP response in a redirect chain (HEAD .../resolve/...).
// The resolver reports X-Linked-Size / X-Linked-ETag on the redirect hop and
// Content-Length on the final object hop, so the parser sees every hop.
type ResolveHop struct {
	Status        int
	Header        http.Header
	ContentLength int64
}

// NewHTTPClient returns the artifact *resolver* HTTP client: bounded timeouts
// and redirects disabled at the client layer (the resolver follows them
// explicitly so every hop's headers can be inspected). Downloads use
// NewDownloadClient instead.
func NewHTTPClient() *http.Client {
	return &http.Client{
		Timeout: 10 * time.Minute,
		CheckRedirect: func(request *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

// NewDownloadClient returns the artifact *transfer* client. It follows the CDN
// redirect chain that Hugging Face (LFS and Xet-backed repositories) and GitHub
// release assets answer with; the resolver client deliberately does not, so the
// resolver can inspect every hop's identity headers. The redirect count is
// bounded, an HTTPS request may not be redirected down to HTTP, and the pinned
// size/SHA-256 remain the trust anchor: a hostile redirect cannot produce a
// verified artifact.
func NewDownloadClient() *http.Client {
	return &http.Client{
		Timeout: 10 * time.Minute,
		CheckRedirect: func(request *http.Request, via []*http.Request) error {
			if len(via) >= 10 {
				return fmt.Errorf("local: too many redirects downloading %s", request.URL.Redacted())
			}
			if request.URL.Scheme != "https" && len(via) > 0 && via[0].URL.Scheme == "https" {
				return fmt.Errorf("local: refusing non-HTTPS redirect to %s", request.URL.Redacted())
			}
			return nil
		},
	}
}

// ParseResolveHops extracts the resolver identity from a redirect chain. The
// rules match the prototype's header parser: size from X-Linked-Size (else the
// final 200 Content-Length), digest from X-Linked-ETag or a 64-hex ETag, and
// commit from X-Repo-Commit. At least one identity field must be present.
//
// The X-Linked-ETag on the redirect hop is the artifact's LFS SHA-256. On a
// Hugging Face Xet-backed repository the final CDN object reports its *Xet*
// content hash as the plain ETag instead, so a later hop's ETag must never
// overwrite a linked LFS digest: prefer a linked digest anywhere in the chain
// and fall back to a 64-hex object ETag only when no hop published one.
// (Measured 2026-12-13 on the pinned 7B Q4_K_M artifact: the redirect hop
// carried the LFS SHA-256 while the CDN hop's ETag was the Xet hash.)
func ParseResolveHops(hops []ResolveHop) (ResolvedFile, error) {
	if len(hops) == 0 {
		return ResolvedFile{}, journal.Dataf("local: empty Hugging Face resolver response")
	}
	resolved := ResolvedFile{Status: hops[len(hops)-1].Status}
	for _, hop := range hops {
		if hop.Status > 0 {
			resolved.Status = hop.Status
		}
		if size := headerInt64(hop.Header, "X-Linked-Size"); size > 0 {
			resolved.Size = size
		}
		if digest := normalizeDigest(hop.Header.Get("X-Linked-ETag")); digest != "" {
			resolved.SHA256 = digest
		}
		if commit := strings.ToLower(strings.TrimSpace(hop.Header.Get("X-Repo-Commit"))); isHex(commit, 7, 64) {
			resolved.Commit = commit
		}
	}
	if resolved.SHA256 == "" {
		for _, hop := range hops {
			if digest := normalizeDigest(hop.Header.Get("ETag")); digest != "" {
				resolved.SHA256 = digest
				break
			}
		}
	}
	if resolved.Size == 0 {
		for index := len(hops) - 1; index >= 0; index-- {
			hop := hops[index]
			if hop.Status != http.StatusOK {
				continue
			}
			if hop.ContentLength > 0 {
				resolved.Size = hop.ContentLength
				break
			}
			if size := headerInt64(hop.Header, "Content-Length"); size > 0 {
				resolved.Size = size
				break
			}
		}
	}
	if resolved.Size == 0 && resolved.SHA256 == "" && resolved.Commit == "" {
		return ResolvedFile{}, journal.Dataf("local: the Hugging Face response carried no size, digest, or commit (last status %d)", resolved.Status)
	}
	return resolved, nil
}

// ResolveModel resolves a pinned model's repository file through Hugging Face.
// Only the registered HTTPS endpoint is contacted.
func ResolveModel(ctx context.Context, client *http.Client, spec ModelSpec) (ResolvedFile, error) {
	if err := spec.Validate(); err != nil {
		return ResolvedFile{}, err
	}
	resolveURL := spec.ResolveURL()
	if err := validateArtifactURL(resolveURL, true); err != nil {
		return ResolvedFile{}, err
	}
	return resolveURLChain(ctx, client, resolveURL)
}

// resolveURLChain follows one HEAD chain hop by hop, collecting every response
// so the resolver headers on the redirect hop are visible. Tests drive it with
// an httptest endpoint; the exported callers validate the host first.
func resolveURLChain(ctx context.Context, client *http.Client, rawURL string) (ResolvedFile, error) {
	if client == nil {
		client = NewHTTPClient()
	}
	checked := *client
	checked.CheckRedirect = func(request *http.Request, via []*http.Request) error {
		return http.ErrUseLastResponse
	}
	current := rawURL
	hops := make([]ResolveHop, 0, 2)
	for redirects := 0; redirects < 10; redirects++ {
		request, err := http.NewRequestWithContext(ctx, http.MethodHead, current, nil)
		if err != nil {
			return ResolvedFile{}, journal.Usagef("local: build resolver request: %v", err)
		}
		request.Header.Set("user-agent", UserAgent)
		response, err := checked.Do(request)
		if err != nil {
			return ResolvedFile{}, fmt.Errorf("local: resolve %s: %w", current, err)
		}
		hops = append(hops, hopFromResponse(response))
		location := response.Header.Get("location")
		io.Copy(io.Discard, io.LimitReader(response.Body, 1<<10))
		response.Body.Close()
		if response.StatusCode < 300 || response.StatusCode > 399 {
			if response.StatusCode < 200 || response.StatusCode > 299 {
				return ResolvedFile{URL: rawURL, Status: response.StatusCode},
					journal.Dataf("local: %s returned HTTP %d", rawURL, response.StatusCode)
			}
			resolved, parseErr := ParseResolveHops(hops)
			if parseErr != nil {
				return resolved, parseErr
			}
			resolved.URL = rawURL
			return resolved, nil
		}
		next, err := resolveLocation(current, location)
		if err != nil {
			return ResolvedFile{}, err
		}
		current = next
	}
	return ResolvedFile{}, journal.Dataf("local: too many redirects resolving %s", rawURL)
}

// hopFromResponse projects one response into a hop.
func hopFromResponse(response *http.Response) ResolveHop {
	if response == nil {
		return ResolveHop{}
	}
	return ResolveHop{
		Status:        response.StatusCode,
		Header:        response.Header.Clone(),
		ContentLength: response.ContentLength,
	}
}

// resolveLocation resolves a redirect Location header against the current URL.
func resolveLocation(current, location string) (string, error) {
	base, err := url.Parse(current)
	if err != nil {
		return "", journal.Usagef("local: invalid redirect base %q", current)
	}
	if strings.TrimSpace(location) == "" {
		return "", journal.Dataf("local: %s redirected without a Location header", current)
	}
	target, err := url.Parse(location)
	if err != nil {
		return "", journal.Dataf("local: %s redirected to an invalid URL %q", current, location)
	}
	return base.ResolveReference(target).String(), nil
}

// headerInt64 parses a decimal integer header value.
func headerInt64(header http.Header, name string) int64 {
	if header == nil {
		return 0
	}
	value := strings.TrimSpace(header.Get(name))
	if value == "" {
		return 0
	}
	number := int64(0)
	for _, character := range value {
		if character < '0' || character > '9' {
			return 0
		}
		number = number*10 + int64(character-'0')
		if number < 0 {
			return 0
		}
	}
	return number
}

// normalizeDigest extracts a 64-hex digest from a strong/weak/quoted ETag value
// such as W/"74a4..." or "74a4...".
func normalizeDigest(value string) string {
	trimmed := strings.TrimSpace(value)
	trimmed = strings.TrimPrefix(trimmed, "W/")
	trimmed = strings.Trim(trimmed, `"`)
	trimmed = strings.ToLower(trimmed)
	if isHex(trimmed, 64, 64) {
		return trimmed
	}
	return ""
}

// isHex reports whether text is hex with the given length range.
func isHex(text string, minimum, maximum int) bool {
	if len(text) < minimum || len(text) > maximum {
		return false
	}
	for _, character := range text {
		switch {
		case character >= '0' && character <= '9':
		case character >= 'a' && character <= 'f':
		case character >= 'A' && character <= 'F':
		default:
			return false
		}
	}
	return true
}

// validateArtifactURL restricts artifact traffic to HTTPS on the allowlisted
// hosts (Hugging Face and GitHub). Redirects may leave those hosts because the
// HTTP client follows the CDN hop.
func validateArtifactURL(rawURL string, resolveOnly bool) error {
	parsed, err := url.Parse(rawURL)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return journal.Usagef("local: invalid artifact URL %q", rawURL)
	}
	if parsed.Scheme != "https" {
		return journal.Refusalf("local: refusing non-HTTPS artifact URL %q", rawURL)
	}
	host := strings.ToLower(parsed.Hostname())
	if _, ok := allowedArtifactHosts[host]; !ok {
		return journal.Refusalf("local: refusing artifact host %q; only huggingface.co and github.com are allowed", host)
	}
	if resolveOnly && host != "huggingface.co" {
		return journal.Usagef("local: the resolver URL must be on huggingface.co (got %q)", host)
	}
	return nil
}
