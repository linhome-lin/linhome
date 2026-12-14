package bench

import (
	"fmt"
	"strings"

	"github.com/linhome/lin/internal/mockllm"
)

// mockUsage is the token accounting scripted mock responses report. It is
// deliberately fixed and documented as synthetic: mock mode proves the harness
// and the graders, not a model's token efficiency.
var mockUsage = mockllm.Usage{Input: 256, Output: 24}

// mockResponses builds the ordered SSE script for one task's mock provider from
// its task-set `mock` steps. Tool-call IDs are deterministic per task and step.
func mockResponses(task Task) ([]mockllm.Response, error) {
	if len(task.Mock) == 0 {
		return nil, fmt.Errorf("task %q has no mock script; add `mock` steps or run with a real provider", task.ID)
	}
	responses := make([]mockllm.Response, 0, len(task.Mock))
	for stepIndex, step := range task.Mock {
		if len(step.ToolCalls) > 0 {
			calls := make([]mockllm.ToolCall, 0, len(step.ToolCalls))
			for callIndex, call := range step.ToolCalls {
				arguments := "{}"
				if len(call.Arguments) > 0 {
					arguments = string(call.Arguments)
				}
				calls = append(calls, mockllm.ToolCall{
					ID:        fmt.Sprintf("call_%s_%d_%d", mockIDPart(task.ID), stepIndex+1, callIndex+1),
					Name:      call.Name,
					Arguments: arguments,
				})
			}
			responses = append(responses, mockllm.ToolCallResponse("", calls, mockUsage))
			continue
		}
		responses = append(responses, mockllm.TextResponse(step.Text, mockUsage))
	}
	return responses, nil
}

// mockIDPart keeps a tool-call ID to letters, digits, and underscores.
func mockIDPart(value string) string {
	var builder strings.Builder
	for _, runeValue := range value {
		switch {
		case runeValue >= 'a' && runeValue <= 'z', runeValue >= 'A' && runeValue <= 'Z', runeValue >= '0' && runeValue <= '9':
			builder.WriteRune(runeValue)
		default:
			builder.WriteByte('_')
		}
	}
	return builder.String()
}
