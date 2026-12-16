package adapters

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/linhome/lin/internal/journal"
)

// RemoteTransport is the narrow surface the laptop worker path needs. It is
// an interface so tests can substitute a fake transport; SSHTransport is the
// real implementation (ssh + scp against the operator's `laptop` host alias).
type RemoteTransport interface {
	Mkdir(remoteDir string) error
	Put(remoteDir string, localPaths ...string) error
	RunPowerShell(script string, timeout time.Duration) (exitCode int, stdout, stderr string, err error)
	Get(remoteDir, localDir string, names ...string) error
	Remove(remoteDir string) error
}

// SSHTransport runs remote PowerShell through ssh -EncodedCommand and moves
// files with scp (OpenSSH BatchMode; no password prompts).
type SSHTransport struct {
	Host      string
	SSHBinary string
	SCPBinary string
}

var remotePathPattern = regexp.MustCompile(`^(?:[A-Za-z]:)?[/\\][A-Za-z0-9_.\-/\\]+$`)
var remoteNamePattern = regexp.MustCompile(`^[A-Za-z0-9_.\-/]+$`)

// validateRemotePath accepts an absolute Windows drive path (forward or
// backslashes) with no spaces, quotes or `..` segments. The M21 remote
// protocol is deliberately narrow.
func validateRemotePath(value, what string) error {
	if strings.TrimSpace(value) == "" {
		return journal.Usagef("adapters: %s must not be blank", what)
	}
	if !remotePathPattern.MatchString(value) {
		return journal.Usagef("adapters: %s must be an absolute Windows drive path without spaces, quotes or special characters (got %q)", what, value)
	}
	for _, part := range strings.FieldsFunc(value, func(r rune) bool { return r == '/' || r == '\\' }) {
		if part == ".." {
			return journal.Refusalf("adapters: %s must not contain '..' (got %q)", what, value)
		}
	}
	return nil
}

func winPath(value string) string {
	return strings.ReplaceAll(value, "/", `\`)
}

func slashPath(value string) string {
	return strings.ReplaceAll(value, `\`, "/")
}

func psSingleQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "''") + "'"
}

// encodePowerShell encodes a script as UTF-16LE base64 for -EncodedCommand.
func encodePowerShell(script string) string {
	units := utf16.Encode([]rune(script))
	raw := make([]byte, 0, len(units)*2)
	for _, unit := range units {
		raw = append(raw, byte(unit), byte(unit>>8))
	}
	return base64.StdEncoding.EncodeToString(raw)
}

func (transport *SSHTransport) host() (string, error) {
	host := strings.TrimSpace(transport.Host)
	if host == "" {
		host = "laptop"
	}
	if strings.ContainsAny(host, " \t\r\n'\"") {
		return "", journal.Usagef("adapters: ssh host alias must not contain whitespace or quotes (got %q)", host)
	}
	return host, nil
}

func (transport *SSHTransport) sshBinary() string {
	if strings.TrimSpace(transport.SSHBinary) != "" {
		return transport.SSHBinary
	}
	return "ssh"
}

func (transport *SSHTransport) scpBinary() string {
	if strings.TrimSpace(transport.SCPBinary) != "" {
		return transport.SCPBinary
	}
	return "scp"
}

func (transport *SSHTransport) RunPowerShell(script string, timeout time.Duration) (int, string, string, error) {
	host, err := transport.host()
	if err != nil {
		return 0, "", "", err
	}
	encoded := encodePowerShell(script)
	args := []string{
		"-o", "BatchMode=yes",
		"-o", "ConnectTimeout=10",
		"-o", "ServerAliveInterval=30",
		host,
		"powershell", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-EncodedCommand", encoded,
	}
	if timeout <= 0 {
		timeout = 30 * time.Minute
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	command := exec.CommandContext(ctx, transport.sshBinary(), args...)
	var stdout, stderr bytes.Buffer
	command.Stdout = &stdout
	command.Stderr = &stderr
	runErr := command.Run()
	exitCode := 0
	if runErr != nil {
		if ctx.Err() == context.DeadlineExceeded {
			return 124, stdout.String(), stderr.String(), fmt.Errorf("ssh command timed out after %s; the remote process may still be running", timeout)
		}
		var exitErr *exec.ExitError
		if ok := asExitError(runErr, &exitErr); ok {
			exitCode = exitErr.ExitCode()
		} else {
			return 0, stdout.String(), stderr.String(), fmt.Errorf("ssh %s: %w", host, runErr)
		}
	}
	return exitCode, stdout.String(), stderr.String(), nil
}

func asExitError(err error, target **exec.ExitError) bool {
	if exitErr, ok := err.(*exec.ExitError); ok {
		*target = exitErr
		return true
	}
	return false
}

// Mkdir creates the remote directory (parents included).
func (transport *SSHTransport) Mkdir(remoteDir string) error {
	if err := validateRemotePath(remoteDir, "remote directory"); err != nil {
		return err
	}
	script := "New-Item -ItemType Directory -Force -Path " + psSingleQuote(winPath(remoteDir)) + " | Out-Null; exit 0"
	code, _, stderr, err := transport.RunPowerShell(script, time.Minute)
	if err != nil {
		return err
	}
	if code != 0 {
		return fmt.Errorf("remote mkdir %s failed (exit %d): %s", remoteDir, code, strings.TrimSpace(stderr))
	}
	return nil
}

// Put copies local files into the remote directory (same basenames).
func (transport *SSHTransport) Put(remoteDir string, localPaths ...string) error {
	if err := validateRemotePath(remoteDir, "remote directory"); err != nil {
		return err
	}
	if len(localPaths) == 0 {
		return journal.Usagef("adapters: no local files to copy to %s", remoteDir)
	}
	host, err := transport.host()
	if err != nil {
		return err
	}
	args := []string{"-o", "BatchMode=yes", "-o", "ConnectTimeout=10", "-q"}
	args = append(args, localPaths...)
	args = append(args, host+":"+strings.TrimSuffix(slashPath(remoteDir), "/")+"/")
	command := exec.Command(transport.scpBinary(), args...)
	output, runErr := command.CombinedOutput()
	if runErr != nil {
		return fmt.Errorf("scp to %s failed: %v: %s", remoteDir, runErr, strings.TrimSpace(string(output)))
	}
	return nil
}

// Get copies named files from remoteDir into localDir, preserving relative
// names and creating parent directories.
func (transport *SSHTransport) Get(remoteDir, localDir string, names ...string) error {
	if err := validateRemotePath(remoteDir, "remote directory"); err != nil {
		return err
	}
	host, err := transport.host()
	if err != nil {
		return err
	}
	for _, name := range names {
		if !remoteNamePattern.MatchString(name) || strings.HasPrefix(name, "/") || strings.Contains(name, "..") {
			return journal.Usagef("adapters: unsafe remote file name %q", name)
		}
		localPath := filepath.Join(localDir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(localPath), 0o755); err != nil {
			return err
		}
		remote := host + ":" + strings.TrimSuffix(slashPath(remoteDir), "/") + "/" + name
		command := exec.Command(transport.scpBinary(), "-o", "BatchMode=yes", "-o", "ConnectTimeout=10", "-q", remote, localPath)
		output, runErr := command.CombinedOutput()
		if runErr != nil {
			return fmt.Errorf("scp %s failed: %v: %s", name, runErr, strings.TrimSpace(string(output)))
		}
	}
	return nil
}

// Remove deletes the remote run directory after evidence has been fetched.
func (transport *SSHTransport) Remove(remoteDir string) error {
	if err := validateRemotePath(remoteDir, "remote directory"); err != nil {
		return err
	}
	script := "if (Test-Path -LiteralPath " + psSingleQuote(winPath(remoteDir)) + ") { Remove-Item -LiteralPath " + psSingleQuote(winPath(remoteDir)) + " -Recurse -Force }; exit 0"
	code, _, stderr, err := transport.RunPowerShell(script, 2*time.Minute)
	if err != nil {
		return err
	}
	if code != 0 {
		return fmt.Errorf("remote cleanup %s failed (exit %d): %s", remoteDir, code, strings.TrimSpace(stderr))
	}
	return nil
}

type remoteResult struct {
	SchemaVersion  int     `json:"schemaVersion"`
	Status         string  `json:"status"`
	ExitCode       int     `json:"exitCode"`
	TimedOut       bool    `json:"timedOut"`
	RunDir         string  `json:"runDir"`
	Soup           string  `json:"soup"`
	SoupVersion    string  `json:"soupVersion"`
	VersionPinned  bool    `json:"versionPinned"`
	DoctorExit     int     `json:"doctorExit"`
	StartedAt      string  `json:"startedAt"`
	FinishedAt     string  `json:"finishedAt"`
	ElapsedSeconds float64 `json:"elapsedSeconds"`
	Error          string  `json:"error"`
}
