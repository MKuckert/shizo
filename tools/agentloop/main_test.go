package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
)

// fakeGH answers `gh api` calls from a table keyed by the joined args and
// records every call. Unknown calls fail, like an API error would.
type fakeGH struct {
	resp  map[string]string
	seq   map[string][]string // answered in order, the last one repeats
	fail  map[string]bool
	calls []string
}

func (f *fakeGH) gh(args ...string) ([]byte, error) {
	key := strings.Join(args, " ")
	f.calls = append(f.calls, key)
	if f.fail[key] {
		return nil, errors.New("api error")
	}
	if args[0] == "-X" {
		return []byte("{}"), nil
	}
	if args[0] == "graphql" {
		key = "graphql " + args[len(args)-1]
	}
	if q := f.seq[key]; len(q) > 0 {
		r := q[0]
		if len(q) > 1 {
			f.seq[key] = q[1:]
		}
		return []byte(r), nil
	}
	r, ok := f.resp[key]
	if !ok {
		return nil, fmt.Errorf("unexpected call %q", key)
	}
	return []byte(r), nil
}

const (
	pullsPath  = "repos/MKuckert/shizo/pulls?state=open&per_page=100&page=1"
	issuesPath = "repos/MKuckert/shizo/issues?state=open&labels=ready-for-agent&per_page=100&page=1"
)

func eventsPath(n int) string {
	return fmt.Sprintf("repos/MKuckert/shizo/issues/%d/events?&per_page=100&page=1", n)
}

func gql(n int) string { return fmt.Sprintf("graphql n=%d", n) }

func issueJSON(n int, created string, labels ...string) string {
	ls := make([]map[string]string, 0, len(labels))
	for _, l := range labels {
		ls = append(ls, map[string]string{"name": l})
	}
	b, _ := json.Marshal(map[string]any{
		"number": n, "title": fmt.Sprintf("title %d", n), "body": fmt.Sprintf("body %d", n),
		"labels": ls, "created_at": created,
		"issue_dependencies_summary": map[string]int{"blocked_by": 0},
	})
	return string(b)
}

const (
	ownerLabeled = `[{"event":"labeled","actor":{"login":"MKuckert"},"label":{"name":"ready-for-agent"},"created_at":"2026-03-01T00:00:00Z"}]`
	strangerLbl  = `[{"event":"labeled","actor":{"login":"mallory"},"label":{"name":"ready-for-agent"},"created_at":"2026-03-01T00:00:00Z"}]`
	blockedBody  = `{"data":{"repository":{"issue":{"title":"snap title","body":"Blocked by: #5\n\nsnap body","lastEditedAt":null}}}}`
	notEdited    = `{"data":{"repository":{"issue":{"title":"snap title","body":"snap body","lastEditedAt":null}}}}`
)

func TestLink(t *testing.T) {
	head := "repos/MKuckert/shizo/pulls?state=open&head=MKuckert:agent/run-1"
	tests := []struct {
		name  string
		resp  string
		code  int
		patch bool
	}{
		{"no PR", `[]`, exitNothing, false},
		{"appends link", `[{"number":40,"body":"## Summary"}]`, 0, true},
		{"already linked", `[{"number":40,"body":"Closes #7"}]`, 0, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := &fakeGH{resp: map[string]string{head: tt.resp}}
			var out, errb bytes.Buffer
			if code := run([]string{"link", "--repo", "MKuckert/shizo", "--head", "agent/run-1", "7"}, f.gh, &out, &errb); code != tt.code {
				t.Fatalf("exit %d, want %d: %s", code, tt.code, errb.String())
			}
			patched := slices.Contains(f.calls, "-X PATCH repos/MKuckert/shizo/pulls/40 -f body=## Summary\n\nCloses #7\n")
			if patched != tt.patch {
				t.Errorf("patched = %v, calls %q", patched, f.calls)
			}
		})
	}
}

func TestFail(t *testing.T) {
	base := "repos/MKuckert/shizo/issues/7"
	calls := []string{
		"-X DELETE " + base + "/labels/ready-for-agent",
		"-X POST " + base + "/labels -f labels[]=ready-for-human",
		"-X POST " + base + "/comments -f body=boom",
	}
	tests := []struct {
		name      string
		failing   string // call that errors, "" for none
		code      int
		wantCalls []string
	}{
		{"label first, then comment", "", 0, calls},
		// The label is removed first; a later error stops and is reported.
		{"error stops the sequence", calls[1], exitError, calls[:2]},
		{"comment error is reported", calls[2], exitError, calls},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := &fakeGH{fail: map[string]bool{tt.failing: tt.failing != ""}}
			var out, errb bytes.Buffer
			if code := run([]string{"fail", "--repo", "MKuckert/shizo", "7", "boom"}, f.gh, &out, &errb); code != tt.code {
				t.Fatalf("exit %d, want %d: %s", code, tt.code, errb.String())
			}
			if !slices.Equal(f.calls, tt.wantCalls) {
				t.Errorf("calls %q, want %q", f.calls, tt.wantCalls)
			}
		})
	}
}

func TestUsage(t *testing.T) {
	r := []string{"--repo", "MKuckert/shizo"}
	tests := [][]string{
		nil,
		{"bogus"},
		{"pick"},                       // no --repo
		{"pick", "--repo", "noslash"},  // bad --repo
		append([]string{"pick"}, r...), // no --labelers
		append([]string{"pick", "--labelers", " , "}, r...),
		append([]string{"pick", "--labelers", "a", "extra"}, r...),
		append([]string{"link", "7"}, r...), // no --head
		append([]string{"link", "--head", "b"}, r...),
		append([]string{"link", "--head", "b", "x"}, r...),
		append([]string{"fail", "7"}, r...),
		append([]string{"fail", "0", "m"}, r...),
	}
	for _, args := range tests {
		var out, errb bytes.Buffer
		if code := run(args, (&fakeGH{}).gh, &out, &errb); code != exitUsage {
			t.Errorf("%q: exit %d, want %d", args, code, exitUsage)
		}
	}
}
