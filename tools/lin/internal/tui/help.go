package tui

// The text of the /help overlay. It is built from the command table so the
// overlay and the parser cannot drift: adding a command adds its help line.

// helpKeyLines returns the keybinding section of the help overlay.
func helpKeyLines() []string {
	return []string{
		"enter            send the prompt",
		"alt+enter        insert a newline (also ctrl+j)",
		"tab              complete a slash command",
		"up / down        input history",
		"ctrl+a / ctrl+e  start / end of line",
		"ctrl+u / ctrl+k  delete to start / end",
		"ctrl+w           delete the word before the cursor",
		"pgup / pgdn      scroll the transcript by a page",
		"home / end       transcript top / follow the bottom",
		"ctrl+l           clear the transcript view (journal unchanged)",
		"esc              close an overlay, else clear the input",
		"ctrl+c           cancel a running turn; twice to quit when idle",
		"ctrl+d           quit when the input is empty",
	}
}

// helpCommandLines returns the command section of the help overlay.
func helpCommandLines() []string {
	lines := []string{"commands:"}
	for _, name := range CommandNames() {
		spec, ok := CommandSpecOf(name)
		if !ok {
			continue
		}
		lines = append(lines, "  "+padRight(spec.usage, 30)+spec.summary)
	}
	lines = append(lines,
		"",
		"notes:",
		"  the transcript keeps the last 2000 entries / 8 MiB; the journal is the durable record",
		"  resumed sessions replay their committed history; compaction markers stay visible",
		"  /local start fetches the pinned smoke model and CPU runtime; /local status is read-only",
	)
	return lines
}

// helpLines returns the complete overlay body.
func helpLines() []string {
	lines := []string{"keybindings:"}
	lines = append(lines, helpKeyLines()...)
	lines = append(lines, "")
	return append(lines, helpCommandLines()...)
}

// padRight pads text with spaces to width (at least one space separates it from
// the next column).
func padRight(text string, width int) string {
	length := displayWidth(text)
	if length >= width {
		return text + " "
	}
	return text + spaces(width-length)
}

// spaces returns count spaces (bounded to a sane width).
func spaces(count int) string {
	if count <= 0 || count > 512 {
		return ""
	}
	buffer := make([]byte, count)
	for index := range buffer {
		buffer[index] = ' '
	}
	return string(buffer)
}
