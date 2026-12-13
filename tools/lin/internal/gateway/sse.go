package gateway

import (
	"bufio"
	"context"
	"errors"
	"io"
	"strings"
)

// serverEvent is one dispatched Server-Sent Event: its event name and joined
// data lines.
type serverEvent struct {
	Name string
	Data []byte
}

// maxSSEEventBytes bounds one event's assembled data. The app's streams carry
// small JSON events; a hostile or broken endpoint must not be able to grow one
// event unboundedly in memory.
const maxSSEEventBytes = 8 << 20

// readSSE parses an SSE body into dispatched events. It dispatches only on a
// blank line, so an interrupted trailing event is dropped and the caller sees
// the stream end (the translator then reports the missing message_stop).
func readSSE(ctx context.Context, body io.Reader, handle func(serverEvent) error) error {
	scanner := bufio.NewScanner(body)
	scanner.Buffer(make([]byte, 0, 64<<10), 4<<20)
	var (
		name string
		data []byte
	)
	dispatch := func() error {
		if len(data) == 0 {
			name, data = "", nil
			return nil
		}
		event := serverEvent{Name: name, Data: data}
		name, data = "", nil
		return handle(event)
	}
	for scanner.Scan() {
		if err := ctx.Err(); err != nil {
			return err
		}
		line := strings.TrimSuffix(scanner.Text(), "\r")
		switch {
		case line == "":
			if err := dispatch(); err != nil {
				return err
			}
		case strings.HasPrefix(line, ":"):
			// Comment / keep-alive.
		default:
			field, value, found := strings.Cut(line, ":")
			if !found {
				field, value = line, ""
			}
			value = strings.TrimPrefix(value, " ")
			switch field {
			case "event":
				name = value
			case "data":
				if len(data) > 0 {
					data = append(data, '\n')
				}
				data = append(data, value...)
				if len(data) > maxSSEEventBytes {
					return newError(CodeMalformedResponse, "gateway: SSE event exceeds %d bytes", maxSSEEventBytes)
				}
			}
		}
	}
	if err := scanner.Err(); err != nil {
		if errors.Is(err, context.Canceled) {
			return err
		}
		return wrapError(CodeTransport, err, "gateway: read SSE stream: %v", err)
	}
	return nil
}
