package main

import "strings"

// The arrow-key menu of `shizo add`: keys, state, and the lines to draw. Pure;
// menu_terminal.go drives it.

type menuItem struct {
	text     string
	disabled bool // shown, but the cursor skips it
}

type menu struct {
	title  string
	items  []menuItem
	cursor int
}

// newMenu puts the cursor on the first item that can be selected.
func newMenu(title string, items []menuItem) menu {
	m := menu{title: title, items: items, cursor: -1}
	m.move(1)
	return m
}

type key int

const (
	keyUp key = iota
	keyDown
	keyEnter
	keyCancel
)

// decodeKeys reads the keys in one chunk of raw terminal input. Terminals send
// an escape sequence in one piece, so an ESC with nothing behind it is the key;
// should a slow line split one, the menu cancels, which is the harmless side.
// Unknown keys and sequences are skipped as a whole.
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
		case 0x03, 0x04: // Ctrl-C, Ctrl-D
			keys = append(keys, keyCancel)
		case 0x1b:
			if i+1 == len(in) || in[i+1] == 0x1b {
				keys = append(keys, keyCancel)
				continue
			}
			i++
			if in[i] != '[' && in[i] != 'O' { // Alt and a key
				continue
			}
			// Parameters, then one final byte.
			for i++; i < len(in) && in[i] >= 0x20 && in[i] < 0x40; i++ {
			}
			if i < len(in) && in[i] == 'A' {
				keys = append(keys, keyUp)
			} else if i < len(in) && in[i] == 'B' {
				keys = append(keys, keyDown)
			}
		}
	}
	return keys
}

// press applies one key. done ends the menu; ok says that the item under the
// cursor was selected.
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

// move goes to the next item that can be selected, or stays.
func (m *menu) move(step int) {
	for i := m.cursor + step; i >= 0 && i < len(m.items); i += step {
		if !m.items[i].disabled {
			m.cursor = i
			return
		}
	}
}

// frame returns the lines to draw. None is wider than the terminal and together
// they are not taller, or moving back up to redraw would miss the first one.
func (m *menu) frame(width, height int) []string {
	lines := []string{fitLine(m.title, width)}
	shown := min(len(m.items), max(height-2, 1)) // the cursor rests below the last line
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

// fitLine spells out hidden characters and cuts s to fewer columns than width,
// so that the terminal never wraps it.
func fitLine(s string, width int) string {
	s = escapeHidden(s)
	columns, cut := 0, 0 // cut: where an ellipsis still fits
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

// runeColumns is an upper bound for all but a few ligatures: scripts below
// U+1100 are one column wide, and what follows may be two.
func runeColumns(r rune) int {
	if r >= 0x1100 {
		return 2
	}
	return 1
}
