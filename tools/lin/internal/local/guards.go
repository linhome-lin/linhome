package local

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/linhome/lin/internal/journal"
)

// ValidateLoopbackURL enforces the local runtime's address contract: plain HTTP
// on 127.0.0.1 or localhost, no credentials/query/fragment, and never the live
// DSH web port. It returns the URL with a trailing slash trimmed.
func ValidateLoopbackURL(baseURL string) (string, error) {
	trimmed := strings.TrimSpace(baseURL)
	if trimmed == "" {
		return "", journal.Usagef("local: the base URL must not be blank")
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return "", journal.Usagef("local: invalid base URL %q", baseURL)
	}
	if parsed.Scheme != "http" {
		return "", journal.Refusalf("local: the local runtime is plain HTTP on loopback only (got scheme %q)", parsed.Scheme)
	}
	host := parsed.Hostname()
	if host != "127.0.0.1" && !strings.EqualFold(host, "localhost") {
		return "", journal.Refusalf("local: refusing non-loopback host %q; the local runtime must not listen on or be called from a network address", host)
	}
	if parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return "", journal.Usagef("local: the base URL must be a plain http://host:port root without credentials, query, or fragment")
	}
	port := parsed.Port()
	if port == "" {
		return "", journal.Usagef("local: the base URL must name the port the sidecar listens on (e.g. http://127.0.0.1:8080)")
	}
	number, err := parsePort(port)
	if err != nil {
		return "", journal.Usagef("local: invalid port %q in base URL %q", port, baseURL)
	}
	if err := RefuseLivePort(number); err != nil {
		return "", err
	}
	if number < 1024 {
		return "", journal.Refusalf("local: refusing privileged port %d; the local runtime never binds a reserved port", number)
	}
	return strings.TrimRight(trimmed, "/"), nil
}

// BaseURL is the loopback root for a chosen port.
func BaseURL(host string, port int) string {
	if strings.TrimSpace(host) == "" {
		host = DefaultHost
	}
	return fmt.Sprintf("http://%s:%d", host, port)
}

// RefuseLivePort refuses the live DSH web port. The local runtime never listens
// on it and never calls it.
func RefuseLivePort(port int) error {
	if port == LiveWebPort {
		return journal.Refusalf("local: refusing port %d: it is the live DSH web port", port)
	}
	return nil
}

// ResolveFreePort returns a loopback TCP port for the sidecar. requested == 0
// asks the OS for an ephemeral port; an explicit port is validated against the
// live/privileged guards and probed for availability. The listener is released
// before return so the child can bind it (the prototype uses the same
// reserve-then-release pattern).
func ResolveFreePort(requested int) (int, error) {
	if requested != 0 {
		if err := RefuseLivePort(requested); err != nil {
			return 0, err
		}
		if requested < 1024 {
			return 0, journal.Refusalf("local: refusing privileged port %d; the local runtime never binds a reserved port", requested)
		}
		listener, err := net.Listen("tcp4", fmt.Sprintf("%s:%d", DefaultHost, requested))
		if err != nil {
			return 0, fmt.Errorf("local: port %d is not available on %s: %w", requested, DefaultHost, err)
		}
		listener.Close()
		return requested, nil
	}
	listener, err := net.Listen("tcp4", net.JoinHostPort(DefaultHost, "0"))
	if err != nil {
		return 0, fmt.Errorf("local: allocate a loopback port: %w", err)
	}
	defer listener.Close()
	address, ok := listener.Addr().(*net.TCPAddr)
	if !ok || address.Port <= 0 {
		return 0, errors.New("local: the OS returned no usable loopback port")
	}
	if err := RefuseLivePort(address.Port); err != nil {
		return 0, err
	}
	return address.Port, nil
}

// PortFree reports whether a loopback port can be bound right now.
func PortFree(port int) bool {
	if port <= 0 {
		return false
	}
	listener, err := net.Listen("tcp4", fmt.Sprintf("%s:%d", DefaultHost, port))
	if err != nil {
		return false
	}
	listener.Close()
	return true
}

// WaitPortFree waits until the loopback port can be bound again.
func WaitPortFree(ctx context.Context, port int, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		if PortFree(port) {
			return nil
		}
		if ctx != nil && ctx.Err() != nil {
			return ctx.Err()
		}
		if timeout > 0 && time.Now().After(deadline) {
			return fmt.Errorf("local: port %d is still bound after %s", port, timeout)
		}
		if ctx != nil {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(200 * time.Millisecond):
			}
			continue
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// ValidateHost normalizes and checks the server bind host. Only 127.0.0.1 and
// localhost are accepted.
func ValidateHost(host string) (string, error) {
	trimmed := strings.TrimSpace(host)
	if trimmed == "" {
		return DefaultHost, nil
	}
	if trimmed != "127.0.0.1" && !strings.EqualFold(trimmed, "localhost") {
		return "", journal.Refusalf("local: refusing bind host %q; the local runtime binds loopback only", trimmed)
	}
	return DefaultHost, nil
}

// parsePort parses a decimal port.
func parsePort(text string) (int, error) {
	number := 0
	for _, character := range text {
		if character < '0' || character > '9' {
			return 0, fmt.Errorf("invalid port %q", text)
		}
		number = number*10 + int(character-'0')
		if number > 65535 {
			return 0, fmt.Errorf("invalid port %q", text)
		}
	}
	if len(text) == 0 || number == 0 {
		return 0, fmt.Errorf("invalid port %q", text)
	}
	return number, nil
}

// scrubbedEnvironment returns the child process environment with credentials
// removed: the local route needs no key, and the sidecar must never inherit the
// line's provider secrets. Non-secret variables (PATH, SystemRoot, TEMP, ...)
// are kept so llama-server can load its DLLs.
func scrubbedEnvironment(extra []string) []string {
	environment := make([]string, 0, len(os.Environ())+len(extra))
	for _, entry := range os.Environ() {
		name, _, _ := strings.Cut(entry, "=")
		if isSecretName(name) {
			continue
		}
		environment = append(environment, entry)
	}
	environment = append(environment, extra...)
	return environment
}

// isSecretName reports whether an environment variable name looks like a
// credential. The conservative match mirrors the workshop tool scrub.
func isSecretName(name string) bool {
	lower := strings.ToLower(name)
	if lower == "deepseek_api_key" || lower == "deepseek_base_url" {
		return true
	}
	if strings.HasPrefix(lower, "dsh_") || strings.HasPrefix(lower, "lin_") {
		return true
	}
	for _, fragment := range []string{"token", "secret", "password", "passwd", "credential", "api_key", "apikey", "api-key"} {
		if strings.Contains(lower, fragment) {
			return true
		}
	}
	return false
}
