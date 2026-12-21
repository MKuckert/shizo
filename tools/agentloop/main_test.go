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
	pullsPath  = "repos/MKuckert/shizo/pulls?state=open&per_page=1"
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

func TestPick(t *testing.T) {
	two := "[" + issueJSON(1, "2026-01-01T00:00:00Z", labelReady) + "," +
		issueJSON(2, "2026-02-01T00:00:00Z", labelReady) + "]"
	tests := []struct {
		name string
		resp map[string]string
		fail map[string]bool
		code int
		want int // picked issue number
	}{
		{"open PR is a no-op", map[string]string{pullsPath: `[{"number":9}]`}, nil, exitNothing, 0},
		{"no issues", map[string]string{pullsPath: `[]`, issuesPath: `[]`}, nil, exitNothing, 0},
		{"picks oldest approved", map[string]string{
			pullsPath: `[]`, issuesPath: two,
			eventsPath(1): ownerLabeled, gql(1): notEdited,
		}, nil, 0, 1},
		{"skips unapproved", map[string]string{
			pullsPath: `[]`, issuesPath: two,
			eventsPath(1): strangerLbl, gql(1): notEdited,
			eventsPath(2): ownerLabeled, gql(2): notEdited,
		}, nil, 0, 2},
		{"none approved", map[string]string{
			pullsPath: `[]`, issuesPath: two,
			eventsPath(1): strangerLbl, gql(1): notEdited,
			eventsPath(2): strangerLbl, gql(2): notEdited,
		}, nil, exitNothing, 0},
		{"edited after labeling", map[string]string{
			pullsPath: `[]`, issuesPath: "[" + issueJSON(1, "2026-01-01T00:00:00Z", labelReady) + "]",
			eventsPath(1): ownerLabeled, gql(1): `{"data":{"repository":{"issue":{"title":"t","body":"b","lastEditedAt":"2026-04-01T00:00:00Z"}}}}`,
		}, nil, exitNothing, 0},
		{"body blocker open", map[string]string{
			pullsPath: `[]`, issuesPath: two,
			eventsPath(1): ownerLabeled, gql(1): blockedBody,
			"repos/MKuckert/shizo/issues/5": `{"state":"open"}`,
			eventsPath(2):                   ownerLabeled, gql(2): notEdited,
		}, nil, 0, 2},
		{"body blocker closed", map[string]string{
			pullsPath: `[]`, issuesPath: two,
			eventsPath(1): ownerLabeled, gql(1): blockedBody,
			"repos/MKuckert/shizo/issues/5": `{"state":"closed"}`,
		}, nil, 0, 1},
		{"body blocker lookup error fails closed", map[string]string{
			pullsPath: `[]`, issuesPath: two, eventsPath(1): ownerLabeled, gql(1): blockedBody,
		}, nil, exitError, 0},
		{"PR API error fails closed", map[string]string{}, map[string]bool{pullsPath: true}, exitError, 0},
		{"events API error fails closed", map[string]string{pullsPath: `[]`, issuesPath: two}, map[string]bool{eventsPath(1): true}, exitError, 0},
		{"graphql error payload fails closed", map[string]string{
			pullsPath: `[]`, issuesPath: two, eventsPath(1): ownerLabeled, gql(1): `{"errors":[{"message":"x"}]}`,
		}, nil, exitError, 0},
		{"garbage JSON fails closed", map[string]string{pullsPath: `nope`}, nil, exitError, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := &fakeGH{resp: tt.resp, fail: tt.fail}
			var out, errb bytes.Buffer
			code := run([]string{"pick", "--repo", "MKuckert/shizo", "--labelers", "MKuckert"}, f.gh, &out, &errb)
			if code != tt.code {
				t.Fatalf("exit %d, want %d; stderr: %s", code, tt.code, errb.String())
			}
			if tt.code != 0 {
				if out.Len() != 0 {
					t.Errorf("stdout not empty: %q", out.String())
				}
				return
			}
			var got struct {
				Number      int
				Title, Body string
			}
			if err := json.Unmarshal(out.Bytes(), &got); err != nil {
				t.Fatal(err)
			}
			if got.Number != tt.want || got.Title != "snap title" || !strings.HasSuffix(got.Body, "snap body") {
				t.Errorf("picked %+v, want #%d", got, tt.want)
			}
		})
	}
}

// The listing holds unapproved text; a maintainer fixes the issue and
// relabels while the gate checks it. The changed event log rejects the
// issue, so neither the listed nor an unpinned text reaches the agent.
func TestPickRelabelDuringCheck(t *testing.T) {
	relabeled := `[{"event":"labeled","actor":{"login":"MKuckert"},"label":{"name":"ready-for-agent"},"created_at":"2026-03-01T00:00:00Z"},` +
		`{"event":"labeled","actor":{"login":"MKuckert"},"label":{"name":"ready-for-agent"},"created_at":"2026-03-02T00:00:00Z"}]`
	f := &fakeGH{
		resp: map[string]string{
			pullsPath: `[]`, issuesPath: "[" + issueJSON(1, "2026-01-01T00:00:00Z", labelReady) + "]",
			gql(1): `{"data":{"repository":{"issue":{"title":"t","body":"fixed","lastEditedAt":"2026-03-01T12:00:00Z"}}}}`,
		},
		seq: map[string][]string{eventsPath(1): {ownerLabeled, relabeled}},
	}
	var out, errb bytes.Buffer
	if code := run([]string{"pick", "--repo", "MKuckert/shizo", "--labelers", "MKuckert"}, f.gh, &out, &errb); code != exitNothing {
		t.Fatalf("exit %d, want %d; stdout %q", code, exitNothing, out.String())
	}
	if !strings.Contains(errb.String(), "changed while it was being checked") {
		t.Errorf("stderr %q", errb.String())
	}
}

func TestPickPaginates(t *testing.T) {
	var page1 []string
	for n := 1; n <= perPage; n++ {
		page1 = append(page1, issueJSON(n, "2026-06-01T00:00:00Z", labelReady, "needs-info"))
	}
	page2 := strings.TrimSuffix(issuesPath, "1") + "2"
	f := &fakeGH{resp: map[string]string{
		pullsPath: `[]`, issuesPath: "[" + strings.Join(page1, ",") + "]",
		page2:           "[" + issueJSON(500, "2026-01-01T00:00:00Z", labelReady) + "]",
		eventsPath(500): ownerLabeled, gql(500): notEdited,
	}}
	var out, errb bytes.Buffer
	if code := run([]string{"pick", "--repo", "MKuckert/shizo", "--labelers", "MKuckert"}, f.gh, &out, &errb); code != 0 {
		t.Fatalf("exit %d: %s", code, errb.String())
	}
	if !strings.Contains(out.String(), `"number":500`) {
		t.Errorf("got %s", out.String())
	}
}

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
