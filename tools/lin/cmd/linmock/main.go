// Command linmock is an offline DeepSeek Messages-wire endpoint for the M2
// coexistence drill. It reuses the same scripted SSE bodies as the M1 tests
// (internal/mockllm), binds loopback only, prints its base URL, and serves
// until killed — so an acceptance run can drive the real `lin chat` CLI with
// zero network egress, zero API spend, and zero shared state.
//
// It is a development/test helper, not part of the harness: no tool mounts it.
//
// Usage:
//
//	linmock -script tool-then-text
//	linmock -script memory-then-text
//	linmock -script text-only
//
// The first line on stdout is `MOCK_URL=<base URL>`; pass that URL to
// `lin chat --base-url`.
package main

import (
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/linhome/lin/internal/mockllm"
)

// scripted returns a bounded response script for one acceptance shape. The
// counts are generous (a chat turn with --max-turns 4 needs at most 4 calls;
// the reverse-direction resume needs one).
func scripted(name string) ([]mockllm.Response, error) {
	usage := mockllm.Usage{Input: 40, Output: 30}
	text := "Offline M2 mock turn complete."
	switch name {
	case "tool-then-text":
		responses := []mockllm.Response{mockllm.ToolCallResponse(
			"Run the read-only shell smoke marker.",
			[]mockllm.ToolCall{{
				ID:        "call_linmock_1",
				Name:      "pwsh",
				Arguments: `{"command":"Write-Output LIN_M2_MARKER"}`,
			}},
			usage,
		)}
		for index := 0; index < 8; index++ {
			responses = append(responses, mockllm.TextResponse(text, usage))
		}
		return responses, nil
	case "memory-then-text":
		// M17 lab fixture: write one living-memory row through the `memory`
		// tool, then answer. Requires `lin chat --memory-write --memory-space hand`.
		responses := []mockllm.Response{mockllm.ToolCallResponse(
			"Remember the M17 lab marker in the living-memory store.",
			[]mockllm.ToolCall{{
				ID:   "call_linmock_memory_1",
				Name: "memory",
				Arguments: `{"action":"write","type":"fact","title":"M17 lab memory anchor",` +
					`"content":"M17-MEMORY-MARKER-554: the lab line remembers encrypted content replication.","space":"hand"}`,
			}},
			usage,
		)}
		for index := 0; index < 8; index++ {
			responses = append(responses, mockllm.TextResponse(text, usage))
		}
		return responses, nil
	case "text-only":
		responses := make([]mockllm.Response, 0, 8)
		for index := 0; index < 8; index++ {
			responses = append(responses, mockllm.TextResponse(text, usage))
		}
		return responses, nil
	default:
		return nil, fmt.Errorf("unknown -script %q (want tool-then-text, memory-then-text or text-only)", name)
	}
}

func main() {
	script := flag.String("script", "tool-then-text", "response script: tool-then-text|memory-then-text|text-only")
	flag.Parse()
	responses, err := scripted(*script)
	if err != nil {
		fmt.Fprintln(os.Stderr, "linmock:", err)
		os.Exit(2)
	}
	server := mockllm.NewServer(responses...)
	defer server.Close()
	fmt.Printf("MOCK_URL=%s\n", server.URL())
	_ = os.Stdout.Sync()
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
	<-stop
}
