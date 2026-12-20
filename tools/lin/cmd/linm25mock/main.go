// Command linm25mock builds offline fixtures for the M25 portable-home drill
// and its CLI tests: a v4 zstd journal, a living-memory SQLite store, a
// board-state.json and a fake adapter bank store (current M24 bank or legacy
// M21 store). It never calls a model, provider, network or live home.
package main

import (
	"flag"
	"fmt"
	"os"

	"github.com/linhome/lin/internal/m25fixture"
)

func usage() {
	fmt.Fprint(os.Stderr, `usage: linm25mock <journal|memory|board|bank|legacy-bank> [options]

  journal --out <file> [--session-id <id>] [--events N]
  memory  --out <file> [--entries N]
  board   --out <file> [--self] [--notes N]
  bank    --out <dir> [--id <id>] [--active] [--weight-bytes N]
  legacy-bank --out <dir> [--version <YYYYMMDD-HHMM>] [--weight-bytes N]

Offline fixtures only. No model, provider, network or live home is touched.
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
	case "journal":
		err = runJournal(args)
	case "memory":
		err = runMemory(args)
	case "board":
		err = runBoard(args)
	case "bank":
		err = runBank(args)
	case "legacy-bank":
		err = runLegacyBank(args)
	default:
		fmt.Fprintf(os.Stderr, "linm25mock: unknown command %q\n", command)
		usage()
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "linm25mock %s: %v\n", command, err)
		os.Exit(1)
	}
}

func runJournal(args []string) error {
	flags := flag.NewFlagSet("journal", flag.ContinueOnError)
	out := flags.String("out", "", "output journal file")
	sessionID := flags.String("session-id", m25fixture.DefaultSessionID, "session id")
	events := flags.Int("events", 4, "event count")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *out == "" {
		return fmt.Errorf("--out is required")
	}
	data, err := m25fixture.JournalData(*sessionID, *events)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dirOf(*out), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(*out, data, 0o600); err != nil {
		return err
	}
	fmt.Printf("journal %s session=%s events=%d bytes=%d\n", *out, *sessionID, *events, len(data))
	return nil
}

func runMemory(args []string) error {
	flags := flag.NewFlagSet("memory", flag.ContinueOnError)
	out := flags.String("out", "", "output SQLite file")
	entries := flags.Int("entries", 3, "memory row count")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *out == "" {
		return fmt.Errorf("--out is required")
	}
	if err := m25fixture.WriteMemory(*out, *entries); err != nil {
		return err
	}
	fmt.Printf("memory %s entries=%d\n", *out, *entries)
	return nil
}

func runBoard(args []string) error {
	flags := flag.NewFlagSet("board", flag.ContinueOnError)
	out := flags.String("out", "", "output board-state.json")
	withSelf := flags.Bool("self", false, "include the M22 self block")
	notes := flags.Int("notes", 2, "note count")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *out == "" {
		return fmt.Errorf("--out is required")
	}
	if err := m25fixture.WriteBoard(*out, *withSelf, *notes); err != nil {
		return err
	}
	fmt.Printf("board %s self=%t notes=%d\n", *out, *withSelf, *notes)
	return nil
}

func runBank(args []string) error {
	flags := flag.NewFlagSet("bank", flag.ContinueOnError)
	out := flags.String("out", "", "output adapter bank store directory")
	id := flags.String("id", m25fixture.DefaultAdapterID, "adapter id")
	active := flags.Bool("active", true, "mark the adapter active with self/session bindings")
	weightBytes := flags.Int("weight-bytes", 128, "fake weight file size")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *out == "" {
		return fmt.Errorf("--out is required")
	}
	if err := m25fixture.WriteBank(*out, m25fixture.BankOptions{ID: *id, Active: *active, WeightBytes: *weightBytes}); err != nil {
		return err
	}
	fmt.Printf("bank %s id=%s active=%t weightBytes=%d\n", *out, *id, *active, *weightBytes)
	return nil
}

func runLegacyBank(args []string) error {
	flags := flag.NewFlagSet("legacy-bank", flag.ContinueOnError)
	out := flags.String("out", "", "output legacy M21 store directory")
	version := flags.String("version", "20261216-1200", "legacy version dir id")
	weightBytes := flags.Int("weight-bytes", 96, "fake weight file size")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *out == "" {
		return fmt.Errorf("--out is required")
	}
	if err := m25fixture.WriteLegacyStore(*out, *version, *weightBytes); err != nil {
		return err
	}
	fmt.Printf("legacy-bank %s version=%s weightBytes=%d\n", *out, *version, *weightBytes)
	return nil
}

func dirOf(path string) string {
	for index := len(path) - 1; index >= 0; index-- {
		if path[index] == '/' || path[index] == '\\' {
			return path[:index]
		}
	}
	return "."
}
