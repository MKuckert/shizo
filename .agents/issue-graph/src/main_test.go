package main

import (
	"strings"
	"testing"
)

func TestRender(t *testing.T) {
	shown := []issue{
		{ID: 1, Title: "top", Labels: []string{"ready-for-agent"}, Milestone: "Phase Team", URL: "https://example.test/1",
			Description: "## Blocked by\n\n- #2 (why)\n- #3\n- #8 (closed)\n\n## Next\n- #9"},
		{ID: 2, Title: "middle", Description: "## Blocked by\n\n- #3 (see #4)"},
		{ID: 3, Title: "bottom", Description: "## Blocked by\n\nNone (#1 is related)"},
		{ID: 5, Title: "alone", Description: "Blocked by: #6"},
		{ID: 7, Title: "unrelated"},
	}
	open := map[int]bool{1: true, 2: true, 3: true, 5: true, 6: true, 7: true, 9: true}

	for _, tc := range []struct {
		focus int
		color bool
		want  string
	}{
		{0, false, "" +
			"●─╮ #1 top [milestone: Phase Team, ready-for-agent]\n" +
			"● │ #2 middle\n" +
			"∙─╯ #3 bottom\n" +
			"●   #5 alone ⧗ #6\n" +
			"∙   #7 unrelated\n"},
		{2, false, "◉ #2 middle\n∙ #3 bottom\n"},
		{1, true, "" +
			"◉─╮ \x1b]8;;https://example.test/1\x1b\\#1\x1b]8;;\x1b\\ top \x1b[2m[milestone: Phase Team, ready-for-agent]\x1b[0m\n" +
			"● │ #2 middle\n" +
			"∙─╯ #3 bottom\n"},
	} {
		got, err := render(shown, edges(shown), open, tc.focus, tc.color)
		if err != nil || got != tc.want {
			t.Errorf("render(focus %d, color %v) = %q, %v\nwant %q", tc.focus, tc.color, got, err, tc.want)
		}
	}
}

func TestBlocks(t *testing.T) {
	shown := []issue{
		{ID: 1, Title: "a"},
		{ID: 2, Title: "b", Description: "**Blocks:** #1"},
		{ID: 3, Title: "c", Description: "## Blocks\n\n- #1\n- #9 (closed)"},
		{ID: 4, Title: "d", Description: "Blocked by: #3\nBlocks: #1"},
	}
	open := map[int]bool{1: true, 2: true, 3: true, 4: true}
	want := "" +
		"●─┬─╮ #1 a\n" +
		"∙ │ │ #2 b\n" +
		"  │ ● #4 d\n" +
		"  ∙─╯ #3 c\n"
	got, err := render(shown, edges(shown), open, 0, false)
	if err != nil || got != want {
		t.Errorf("render = %q, %v\nwant %q\ngot:\n%s", got, err, want, got)
	}
}

// Native relations give the same graph as the description convention.
func TestNative(t *testing.T) {
	shown := []issue{
		{ID: 1, Title: "a"},
		{ID: 2, Title: "b", Blocks: []int{1}},
		{ID: 3, Title: "c", Blocks: []int{1, 9}},
		{ID: 4, Title: "d", BlockedBy: []int{3}, Blocks: []int{1}},
	}
	open := map[int]bool{1: true, 2: true, 3: true, 4: true}
	want := "" +
		"●─┬─╮ #1 a\n" +
		"∙ │ │ #2 b\n" +
		"  │ ● #4 d\n" +
		"  ∙─╯ #3 c\n"
	got, err := render(shown, edges(shown), open, 0, false)
	if err != nil || got != want {
		t.Errorf("render = %q, %v\nwant %q", got, err, want)
	}
}

func TestStdin(t *testing.T) {
	open, shown, err := fromStdin(strings.NewReader(`{"open":[{"id":"1","title":"a","blockedBy":["2"]},{"id":"2","title":"b"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	got, _ := render(shown, edges(open), map[int]bool{1: true, 2: true}, 0, false)
	if want := "● #1 a\n∙ #2 b\n"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}
