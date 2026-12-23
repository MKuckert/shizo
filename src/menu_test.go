package main

import (
	"slices"
	"strings"
	"testing"
)

func TestDecodeKeys(t *testing.T) {
	for in, want := range map[string][]key{
		"":               nil,
		"\x1b[A":         {keyUp},
		"\x1b[B":         {keyDown},
		"\x1bOA\x1bOB":   {keyUp, keyDown}, // application mode
		"jk":             {keyDown, keyUp},
		"\r":             {keyEnter},
		"\n":             {keyEnter},
		"\x1b":           {keyCancel},
		"\x1b\x1b":       {keyCancel, keyCancel},
		"\x03":           {keyCancel},
		"\x04":           {keyCancel},
		"\x1b[C\x1b[D":   nil,                 // left, right
		"\x1b[3~j":       {keyDown},           // delete
		"\x1b[1;5Aj":     {keyUp, keyDown},    // with a modifier
		"\x1b[200~j\r":   {keyDown, keyEnter}, // the paste marker is no Esc
		"\x1bj":          nil,                 // Alt-j
		"\x1b[":          nil,
		"\x1b[1;":        nil,
		"xyq \x00\xff日":  nil,
		"\x1b[B\x1b[B\r": {keyDown, keyDown, keyEnter},
	} {
		if got := decodeKeys([]byte(in)); !slices.Equal(got, want) {
			t.Errorf("%q: %v, want %v", in, got, want)
		}
	}
}

func TestMenuPress(t *testing.T) {
	items := []menuItem{{"a", true}, {"b", false}, {"c", true}, {"d", false}, {"e", true}}
	for _, c := range []struct {
		name     string
		keys     []key
		cursor   int
		done, ok bool
	}{
		{"starts on the first selectable item", nil, 1, false, false},
		{"skips disabled items", []key{keyDown}, 3, false, false},
		{"stays at the end", []key{keyDown, keyDown}, 3, false, false},
		{"stays at the start", []key{keyUp}, 1, false, false},
		{"down and up", []key{keyDown, keyUp}, 1, false, false},
		{"select", []key{keyDown, keyEnter}, 3, true, true},
		{"cancel", []key{keyDown, keyCancel}, 3, true, false},
	} {
		m := newMenu("t", items)
		done, ok := false, false
		for _, k := range c.keys {
			done, ok = m.press(k)
		}
		if m.cursor != c.cursor || done != c.done || ok != c.ok {
			t.Errorf("%s: cursor %d done %v ok %v", c.name, m.cursor, done, ok)
		}
	}
}

func TestMenuFrame(t *testing.T) {
	var items []menuItem
	for _, s := range strings.Split("abcdefghij", "") {
		items = append(items, menuItem{text: s})
	}
	for _, c := range []struct{ cursor, height, lines int }{
		{0, 24, 11}, {9, 24, 11}, {0, 5, 4}, {5, 5, 4}, {9, 5, 4}, {4, 1, 2},
	} {
		m := menu{title: "t", items: items, cursor: c.cursor}
		got := m.frame(80, c.height)
		if len(got) != c.lines || !slices.Contains(got, "  > "+items[c.cursor].text) {
			t.Errorf("cursor %d, height %d: %q", c.cursor, c.height, got)
		}
	}
}

func TestFitLine(t *testing.T) {
	for _, c := range []struct {
		in    string
		width int
		want  string
	}{
		{"short", 80, "short"},
		{"abcde", 6, "abcde"},
		{"abcdef", 6, "abcd…"},
		{"ab  cdef", 5, "ab…"},
		{"éééééé", 6, "éééé…"},
		{"日本語", 7, "日本語"},
		{"日本語", 6, "日本…"},
		{"日本語", 5, "日…"},
		{"a\x1b[2Jb\nc\u202e", 80, `a\x1b[2Jb\nc\u202e`},
		{"abc", 1, "…"},
	} {
		if got := fitLine(c.in, c.width); got != c.want {
			t.Errorf("fitLine(%q, %d) = %q, want %q", c.in, c.width, got, c.want)
		}
	}
}
