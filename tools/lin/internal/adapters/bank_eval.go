package adapters

import (
	"strings"
	"time"

	"github.com/linhome/lin/internal/journal"
)

// BankEvalOptions configures `lin adapters bank eval`: re-running the M21 exam
// against an adapter already imported into the bank. It never mutates the bank.
type BankEvalOptions struct {
	StoreDir        string
	ID              string
	OutDir          string
	M21Dir          string
	SoupBin         string
	Worker          string
	SSHHost         string
	RemoteRoot      string
	RemoteLabRoot   string
	RemoteSoup      string
	BaselineVerdict string
	MaxTokens       int
	ConfirmRemote   bool
	CleanupRemote   bool
	Timeout         time.Duration
	Now             func() time.Time
	Remote          RemoteTransport
}

// BankEvalResult wraps a fresh M21 verdict with the bank context. The bank
// registry is never modified by eval: a fresh PASS does not activate or
// un-reject an adapter, and a fresh FAIL does not silently demote it.
type BankEvalResult struct {
	SchemaVersion int          `json:"schemaVersion"`
	Tool          string       `json:"tool"`
	ToolVersion   string       `json:"toolVersion"`
	EntryID       string       `json:"entryId"`
	StoredVerdict string       `json:"storedVerdict"`
	FreshVerdict  string       `json:"freshVerdict"`
	Passed        bool         `json:"passed"`
	MatchesStored bool         `json:"matchesStored"`
	BankUpdated   bool         `json:"bankUpdated"`
	Verdict       *EvalVerdict `json:"verdict"`
	VerdictPath   string       `json:"verdictPath"`
	VerdictSHA256 string       `json:"verdictSha256"`
	OutDir        string       `json:"outDir"`
	Message       string       `json:"message,omitempty"`
}

// EvaluateBankAdapter re-runs the fail-closed M21 exam against the immutable
// adapter bundle of one bank entry. The fresh evidence is written to a new
// eval directory; the bank registry is only read. Exit semantics match M21:
// a completed PASS returns Passed=true, a completed FAIL returns Passed=false
// with the verdict written.
func EvaluateBankAdapter(opts BankEvalOptions) (*BankEvalResult, error) {
	if strings.TrimSpace(opts.StoreDir) == "" {
		return nil, journal.Usagef("adapters: bank eval requires --store <dir>")
	}
	if strings.TrimSpace(opts.ID) == "" {
		return nil, journal.Usagef("adapters: bank eval requires --id <id>")
	}
	if strings.TrimSpace(opts.OutDir) == "" {
		return nil, journal.Usagef("adapters: bank eval requires --out <eval-dir>")
	}
	bank, info, err := LoadBank(opts.StoreDir)
	if err != nil {
		return nil, err
	}
	if !info.Exists && !info.Legacy {
		return nil, journal.Dataf("adapters: no adapter bank or legacy M21 store at %s", info.StoreDir)
	}
	entry, err := findBankEntry(bank, opts.ID)
	if err != nil {
		return nil, err
	}
	if problems := verifyBankEntry(info.StoreDir, bank, entry); len(problems) > 0 {
		if entry.Eval.Verdict != "PASS" {
			return nil, journal.Refusalf("adapters: adapter %q does not have an eval PASS verdict and its evidence failed verification: %s", entry.ID, strings.Join(problems, "; "))
		}
		return nil, journal.Dataf("adapters: refusing to evaluate adapter %q: verification failed: %s", entry.ID, strings.Join(problems, "; "))
	}
	artifactDir, err := resolveStoreRelative(info.StoreDir, entry.Artifact.Path)
	if err != nil {
		return nil, err
	}
	outAbs, err := fenceWrite(opts.OutDir, "eval output directory")
	if err != nil {
		return nil, err
	}
	if journal.IsPathWithin(outAbs, info.StoreDir) || journal.IsPathWithin(info.StoreDir, outAbs) {
		return nil, journal.Usagef("adapters: eval output %s must not overlap the bank store %s", outAbs, info.StoreDir)
	}
	result, err := Evaluate(EvalOptions{
		M21Dir:          opts.M21Dir,
		RunDir:          artifactDir,
		OutDir:          outAbs,
		Worker:          opts.Worker,
		SoupBin:         opts.SoupBin,
		SSHHost:         opts.SSHHost,
		RemoteRoot:      opts.RemoteRoot,
		RemoteLabRoot:   opts.RemoteLabRoot,
		RemoteSoup:      opts.RemoteSoup,
		BaselineVerdict: opts.BaselineVerdict,
		MaxTokens:       opts.MaxTokens,
		ConfirmRemote:   opts.ConfirmRemote,
		CleanupRemote:   opts.CleanupRemote,
		Timeout:         opts.Timeout,
		Now:             opts.Now,
		Remote:          opts.Remote,
	})
	if err != nil {
		return nil, err
	}
	wrapped := &BankEvalResult{
		SchemaVersion: BankSchemaVersion,
		Tool:          "lin adapters bank eval",
		ToolVersion:   ToolVersion,
		EntryID:       entry.ID,
		StoredVerdict: entry.Eval.Verdict,
		FreshVerdict:  result.Verdict.Verdict,
		Passed:        result.Passed,
		MatchesStored: result.Verdict.Verdict == entry.Eval.Verdict,
		BankUpdated:   false,
		Verdict:       result.Verdict,
		VerdictPath:   result.VerdictPath,
		VerdictSHA256: result.VerdictSHA256,
		OutDir:        result.OutDir,
	}
	switch {
	case entry.Eval.Verdict == "PASS" && result.Verdict.Verdict == "FAIL":
		wrapped.Message = "fresh eval FAILed; the stored PASS and bank state are unchanged — review the new evidence before routing/activating this adapter"
	case entry.Eval.Verdict == "FAIL" && result.Verdict.Verdict == "PASS":
		wrapped.Message = "fresh eval PASSed but the entry remains rejected (it was imported on FAIL); bank state is unchanged — re-import with the fresh evidence to create an activatable candidate"
	case result.Passed:
		wrapped.Message = "fresh eval PASSed and matches the stored verdict; bank state was not modified"
	default:
		wrapped.Message = "fresh eval FAILed and matches the stored verdict; bank state was not modified"
	}
	return wrapped, nil
}
