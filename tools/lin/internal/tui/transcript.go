package tui

import (
	"strings"
	"time"
)

// Transcript bounds. A long-running daily session must not grow the view's memory
// without limit: the store keeps a bounded number of entries and a bounded byte
// budget, evicting the oldest entries first. The journal is the durable record;
// the transcript is only the live view.
const (
	// DefaultMaxEntries is the default number of retained transcript entries.
	DefaultMaxEntries = 2000
	// DefaultMaxBytes is the default retained text budget (8 MiB).
	DefaultMaxBytes = 8 << 20
	// MaxEntryBytes caps one entry's text (64 KiB, the tool-output cap). A larger
	// payload is truncated with a marker.
	MaxEntryBytes = 64 << 10
)

// EntryKind is the display class of one transcript entry.
type EntryKind string

const (
	// EntryUser is a human prompt.
	EntryUser EntryKind = "user"
	// EntryAssistant is committed assistant answer text.
	EntryAssistant EntryKind = "assistant"
	// EntryThinking is committed assistant reasoning.
	EntryThinking EntryKind = "thinking"
	// EntryToolCall is one tool invocation.
	EntryToolCall EntryKind = "tool_call"
	// EntryToolResult is the settled tool output.
	EntryToolResult EntryKind = "tool_result"
	// EntryCompaction is one compaction transaction marker.
	EntryCompaction EntryKind = "compaction"
	// EntryNotice is harness-side information (resume, route, memory, local).
	EntryNotice EntryKind = "notice"
	// EntryError is a harness-side failure or turn error.
	EntryError EntryKind = "error"
)

// Entry is one transcript record.
type Entry struct {
	Kind EntryKind
	// Text is the body text. It is sanitized and byte-capped at append time.
	Text string
	// Name is the tool name for tool entries.
	Name string
	// Detail is the one-line marker shown in the entry header (tool arguments,
	// compaction counters, notice title).
	Detail string
	// IsError marks a failed tool result or a failed operation.
	IsError bool
	// At is when the entry entered the transcript.
	At time.Time
}

// Transcript is the bounded, sanitized, scrollable record the TUI paints.
type Transcript struct {
	entries    []Entry
	maxEntries int
	maxBytes   int
	textBytes  int
}

// NewTranscript creates a bounded transcript. Non-positive bounds use the
// defaults.
func NewTranscript(maxEntries, maxBytes int) *Transcript {
	if maxEntries <= 0 {
		maxEntries = DefaultMaxEntries
	}
	if maxBytes <= 0 {
		maxBytes = DefaultMaxBytes
	}
	return &Transcript{maxEntries: maxEntries, maxBytes: maxBytes}
}

// Append adds one entry, sanitizing its text and marker, and evicts the oldest
// entries until both bounds hold. It returns the entry as stored.
func (transcript *Transcript) Append(entry Entry) Entry {
	text, _ := CapText(SanitizeTerminal(entry.Text), MaxEntryBytes)
	detail := SanitizeTerminalLine(entry.Detail)
	if detail != "" {
		detail, _ = CapText(detail, 4<<10)
	}
	stored := Entry{
		Kind:    entry.Kind,
		Text:    text,
		Name:    SanitizeTerminalLine(entry.Name),
		Detail:  detail,
		IsError: entry.IsError,
		At:      entry.At,
	}
	if stored.At.IsZero() {
		stored.At = time.Now()
	}
	transcript.entries = append(transcript.entries, stored)
	transcript.textBytes += len(stored.Text) + len(stored.Detail) + len(stored.Name)
	for len(transcript.entries) > transcript.maxEntries || (transcript.textBytes > transcript.maxBytes && len(transcript.entries) > 1) {
		transcript.evictOldest()
	}
	return stored
}

// evictOldest drops the oldest entry and its byte accounting.
func (transcript *Transcript) evictOldest() {
	if len(transcript.entries) == 0 {
		return
	}
	oldest := transcript.entries[0]
	transcript.textBytes -= len(oldest.Text) + len(oldest.Detail) + len(oldest.Name)
	transcript.entries = transcript.entries[1:]
}

// Entries returns the retained entries in order. The returned slice aliases the
// transcript; callers must not modify it.
func (transcript *Transcript) Entries() []Entry {
	return transcript.entries
}

// Len returns the number of retained entries.
func (transcript *Transcript) Len() int {
	return len(transcript.entries)
}

// Reset clears the transcript, for example when the TUI switches sessions.
func (transcript *Transcript) Reset() {
	transcript.entries = nil
	transcript.textBytes = 0
}

// LastDetail returns the most recent marker line for a kind, or "".
func (transcript *Transcript) LastDetail(kind EntryKind) string {
	for index := len(transcript.entries) - 1; index >= 0; index-- {
		if transcript.entries[index].Kind != kind {
			continue
		}
		if detail := strings.TrimSpace(transcript.entries[index].Detail); detail != "" {
			return detail
		}
		return strings.TrimSpace(transcript.entries[index].Text)
	}
	return ""
}
