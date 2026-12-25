package main

import "strings"

type menuItem struct {
	text     string
	disabled bool
}

type menu struct {
	title  string
	items  []menuItem
	cursor int
}

func newMenu(title string, items []menuItem) menu {
	m := menu{title: title, items: items, cursor: -1}
	m.move(1)
	return m
}

type key int

const (
	ctrlC  = 0x03
	ctrlD  = 0x04
	escape = 0x1b
)

const (
	keyUp key = iota
	keyDown
	keyEnter
	keyCancel
)

func decodeKeys(in []byte) []key {
	var keys []key
	for i := 0; i < len(in); i++ {
		switch in[i] {
		case 'k':
			keys = append(keys, keyUp)
		case 'j':
			keys = append(keys, keyDown)
		case '\r', '\n':
			keys = append(keys, keyEnter)
		case ctrlC, ctrlD:
			keys = append(keys, keyCancel)
		case escape:
			sequence := escapeSequence(in[i+1:])
			i += len(sequence)
			switch {
			case len(sequence) == 0:
				keys = append(keys, keyCancel)
			case len(sequence) > 1 && sequence[len(sequence)-1] == 'A':
				keys = append(keys, keyUp)
			case len(sequence) > 1 && sequence[len(sequence)-1] == 'B':
				keys = append(keys, keyDown)
			}
		}
	}
	return keys
}

// Terminals send an escape sequence in one piece, so an ESC with nothing behind
// it is the key.
func escapeSequence(afterEscape []byte) []byte {
	if len(afterEscape) == 0 || afterEscape[0] == escape {
		return nil
	}
	if afterEscape[0] != '[' && afterEscape[0] != 'O' { // Alt and a key
		return afterEscape[:1]
	}
	// Parameters, then one final byte.
	end := 1
	for end < len(afterEscape) && afterEscape[end] >= 0x20 && afterEscape[end] < 0x40 {
		end++
	}
	return afterEscape[:min(end+1, len(afterEscape))]
}

func (m *menu) press(k key) (done, ok bool) {
	switch k {
	case keyUp:
		m.move(-1)
	case keyDown:
		m.move(1)
	case keyEnter:
		return true, true
	case keyCancel:
		return true, false
	}
	return false, false
}

func (m *menu) move(step int) {
	for i := m.cursor + step; i >= 0 && i < len(m.items); i += step {
		if !m.items[i].disabled {
			m.cursor = i
			return
		}
	}
}

const titleAndCursorLines = 2

func (m *menu) frame(width, height int) []string {
	lines := []string{fitLine(m.title, width)}
	shown := min(len(m.items), max(height-titleAndCursorLines, 1))
	first := min(max(m.cursor-shown/2, 0), len(m.items)-shown)
	for i := first; i < first+shown; i++ {
		mark := "    "
		if i == m.cursor {
			mark = "  > "
		}
		lines = append(lines, fitLine(mark+m.items[i].text, width))
	}
	return lines
}

func fitLine(s string, width int) string {
	s = escapeHidden(s)
	columns, cut := 0, 0
	for i, r := range s {
		if columns < width-1 {
			cut = i
		}
		columns += runeColumns(r)
		if columns >= width {
			return strings.TrimRight(s[:cut], " ") + "…"
		}
	}
	return s
}

// Scripts below U+1100 are one column wide, and what follows may be two.
func runeColumns(r rune) int {
	if r >= 0x1100 {
		return 2
	}
	return 1
}
