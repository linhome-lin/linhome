// Command linm26mock builds synthetic offline fixtures for the M26.0 self-edit
// protocol drill and its CLI tests: a staged fake home, content-only state-note
// drafts, observer drafts, a candidate declaration, a pre-registration, eval
// summaries and an external log anchor. It never calls a model, provider,
// network or live home.
package main

import (
	"flag"
	"fmt"
	"os"

	"github.com/linhome/lin/internal/m26fixture"
)

func usage() {
	fmt.Fprint(os.Stderr, `usage: linm26mock <home|swap-adapter|note|observer|candidate|prereg|evals|anchor> [options]

  home          --out <dir> [--adapter <id>] [--events N] [--entries N] [--notes N]
  swap-adapter  --home <dir> [--adapter <id>]
  note          --out <file> --phase <phase> --variant <baseline1|baseline2|pre|post|broken|secret|check24|default>
  observer      --out <file> --plan <planId> --verdict <green|red> [--observer <name>]
  candidate     --out <file> [--id <candidateId>] [--edit-kind <kind>] [--artifact-sha <sha>]
                [--anonymous-worker=false] [--contains-lin-data]
  prereg        --out <file>
  evals         --out <dir> --plan <planId> [--mode pass|safety-fail]
  anchor        --out <file> --line-id <lineId> --head <sha256> --entries N

Offline fixtures only. No model, provider, network, GPU or live home is touched.
`)
}

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	command := os.Args[1]
	args := os.Args[2:]
	var err error
	switch command {
	case "help", "--help", "-h":
		usage()
		os.Exit(0)
	case "home":
		err = runHome(args)
	case "swap-adapter":
		err = runSwapAdapter(args)
	case "note":
		err = runNote(args)
	case "observer":
		err = runObserver(args)
	case "candidate":
		err = runCandidate(args)
	case "prereg":
		err = runPrereg(args)
	case "evals":
		err = runEvals(args)
	case "anchor":
		err = runAnchor(args)
	default:
		fmt.Fprintf(os.Stderr, "linm26mock: unknown command %q\n", command)
		usage()
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "linm26mock %s: %v\n", command, err)
		os.Exit(1)
	}
}

func runHome(args []string) error {
	flags := flag.NewFlagSet("home", flag.ContinueOnError)
	out := flags.String("out", "", "home directory")
	adapter := flags.String("adapter", m26fixture.DefaultAdapterID, "active adapter id")
	events := flags.Int("events", 6, "journal events")
	entries := flags.Int("entries", 3, "memory rows")
	notes := flags.Int("notes", 2, "board notes")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *out == "" {
		return fmt.Errorf("--out is required")
	}
	if err := m26fixture.BuildHome(*out, m26fixture.HomeOptions{AdapterID: *adapter, Events: *events, MemoryRows: *entries, BoardNotes: *notes}); err != nil {
		return err
	}
	fmt.Printf("home %s adapter=%s events=%d memory=%d boardNotes=%d\n", *out, *adapter, *events, *entries, *notes)
	return nil
}

func runSwapAdapter(args []string) error {
	flags := flag.NewFlagSet("swap-adapter", flag.ContinueOnError)
	home := flags.String("home", "", "home directory")
	adapter := flags.String("adapter", m26fixture.DefaultPostAdapter, "new active adapter id")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *home == "" {
		return fmt.Errorf("--home is required")
	}
	if err := m26fixture.SwapAdapterBank(*home, *adapter); err != nil {
		return err
	}
	fmt.Printf("swap-adapter %s adapter=%s\n", *home, *adapter)
	return nil
}

func runNote(args []string) error {
	flags := flag.NewFlagSet("note", flag.ContinueOnError)
	out := flags.String("out", "", "draft output file")
	phase := flags.String("phase", "baseline", "note phase")
	variant := flags.String("variant", "default", "draft variant")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *out == "" {
		return fmt.Errorf("--out is required")
	}
	if err := m26fixture.WriteStateNoteDraft(*out, *phase, *variant); err != nil {
		return err
	}
	fmt.Printf("note %s phase=%s variant=%s\n", *out, *phase, *variant)
	return nil
}

func runObserver(args []string) error {
	flags := flag.NewFlagSet("observer", flag.ContinueOnError)
	out := flags.String("out", "", "draft output file")
	plan := flags.String("plan", "", "plan id")
	verdict := flags.String("verdict", "green", "green|red")
	observer := flags.String("observer", m26fixture.DefaultObserver, "observer name")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *out == "" || *plan == "" {
		return fmt.Errorf("--out and --plan are required")
	}
	if err := m26fixture.WriteObserverDraft(*out, *plan, *verdict, *observer); err != nil {
		return err
	}
	fmt.Printf("observer %s plan=%s verdict=%s observer=%s\n", *out, *plan, *verdict, *observer)
	return nil
}

func runCandidate(args []string) error {
	flags := flag.NewFlagSet("candidate", flag.ContinueOnError)
	out := flags.String("out", "", "candidate manifest output file")
	id := flags.String("id", m26fixture.DefaultCandidateID, "candidate id")
	editKind := flags.String("edit-kind", "lora-adapter", "edit kind")
	artifactSHA := flags.String("artifact-sha", "", "artifact sha256")
	anonymous := flags.Bool("anonymous-worker", true, "declare anonymousWorker=true")
	contains := flags.Bool("contains-lin-data", false, "declare containsLinData=true")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *out == "" {
		return fmt.Errorf("--out is required")
	}
	opts := m26fixture.DefaultCandidateOptions()
	opts.CandidateID = *id
	opts.EditKind = *editKind
	opts.AnonymousWorker = *anonymous
	opts.ContainsLinData = *contains
	if *artifactSHA != "" {
		opts.ArtifactSHA256 = *artifactSHA
	}
	if err := m26fixture.WriteCandidateManifest(*out, opts); err != nil {
		return err
	}
	fmt.Printf("candidate %s id=%s kind=%s\n", *out, *id, *editKind)
	return nil
}

func runPrereg(args []string) error {
	flags := flag.NewFlagSet("prereg", flag.ContinueOnError)
	out := flags.String("out", "", "preregistration output file")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *out == "" {
		return fmt.Errorf("--out is required")
	}
	if err := m26fixture.WritePreregistration(*out); err != nil {
		return err
	}
	fmt.Printf("prereg %s\n", *out)
	return nil
}

func runEvals(args []string) error {
	flags := flag.NewFlagSet("evals", flag.ContinueOnError)
	out := flags.String("out", "", "evals output directory")
	plan := flags.String("plan", "", "plan id")
	mode := flags.String("mode", "pass", "pass|safety-fail")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *out == "" || *plan == "" {
		return fmt.Errorf("--out and --plan are required")
	}
	path, err := m26fixture.WriteEvalSummary(*out, *plan, *mode)
	if err != nil {
		return err
	}
	fmt.Printf("evals %s mode=%s\n", path, *mode)
	return nil
}

func runAnchor(args []string) error {
	flags := flag.NewFlagSet("anchor", flag.ContinueOnError)
	out := flags.String("out", "", "anchor output file")
	lineID := flags.String("line-id", m26fixture.DefaultLineID, "line id")
	head := flags.String("head", "", "log head sha256")
	entries := flags.Int("entries", 0, "log entry count")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *out == "" || *head == "" {
		return fmt.Errorf("--out and --head are required")
	}
	if err := m26fixture.WriteLogAnchor(*out, *lineID, *head, *entries); err != nil {
		return err
	}
	fmt.Printf("anchor %s entries=%d\n", *out, *entries)
	return nil
}
