package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func TestPick(t *testing.T) {
	two := "[" + issueJSON(1, "2026-01-01T00:00:00Z", labelReady) + "," +
		issueJSON(2, "2026-02-01T00:00:00Z", labelReady) + "]"
	tests := []struct {
		name string
		resp map[string]string
		fail map[string]bool
		code int
		want int
	}{
		{"open PR is a no-op", map[string]string{pullsPath: `[{"number":9}]`}, nil, exitNothing, 0},
		{"draft PR does not gate", map[string]string{
			pullsPath: `[{"number":9,"draft":true,"head":{"ref":"feature"}}]`, issuesPath: two,
			eventsPath(1): ownerLabeled, gql(1): notEdited,
		}, nil, 0, 1},
		{"ready PR behind a draft gates", map[string]string{
			pullsPath: `[{"number":9,"draft":true},{"number":8,"draft":false}]`, issuesPath: two,
			eventsPath(1): ownerLabeled, gql(1): notEdited,
		}, nil, exitNothing, 0},
		{"the loop's own draft PR gates", map[string]string{
			pullsPath: `[{"number":9,"draft":true,"head":{"ref":"agent/run-1"}}]`, issuesPath: two,
			eventsPath(1): ownerLabeled, gql(1): notEdited,
		}, nil, exitNothing, 0},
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

func TestPickCloud(t *testing.T) {
	const label = "2026-03-01T00:00:00Z"
	issuePath := func(n int) string { return fmt.Sprintf("repos/MKuckert/shizo/issues/%d", n) }
	text := func(author, updated string) string {
		return `{"title":"snap title","body":"snap body","user":{"login":"` + author + `"},"updated_at":"` + updated + `"}`
	}
	event := func(kind, at string) string {
		return `{"event":"` + kind + `","actor":{"login":"MKuckert"},"label":{"name":"ready-for-agent"},"created_at":"` + at + `"}`
	}
	log := func(events ...string) string { return "[" + strings.Join(events, ",") + "]" }
	labeled := event("labeled", label)

	tests := []struct {
		name   string
		events []string // one answer per read, the last one repeats
		issue  string
		code   int
		stderr string
	}{
		{"approved", []string{log(labeled)}, text("MKuckert", label), 0, ""},
		{"updated 5s after the label", []string{log(labeled)}, text("MKuckert", "2026-03-01T00:00:05Z"), 0, ""},
		{"updated 6s after the label", []string{log(labeled)}, text("MKuckert", "2026-03-01T00:00:06Z"), exitNothing, "changed or got a comment after"},
		{"text older than the label", []string{log(labeled)}, text("MKuckert", "2026-02-28T23:59:59Z"), exitNothing, "older than its"},
		{"author not on the allowlist", []string{log(labeled)}, text("mallory", label), exitNothing, "author is not on"},
		{"no author", []string{log(labeled)}, `{"title":"t","body":"b","updated_at":"` + label + `"}`, exitNothing, "author is not on"},
		{"no update time", []string{log(labeled)}, `{"title":"t","body":"b","user":{"login":"MKuckert"}}`, exitNothing, "older than its"},
		{"labeled by someone else", []string{strangerLbl}, text("MKuckert", label), exitNothing, "applied by mallory"},
		{"renamed later", []string{log(labeled, event("renamed", "2026-03-01T00:00:02Z"))}, text("MKuckert", "2026-03-01T00:00:02Z"), exitNothing, "title changed"},
		{"relabeled after a comment", []string{log(labeled, event("unlabeled", "2026-03-02T00:00:00Z"), event("labeled", "2026-03-02T00:00:01Z"))},
			text("MKuckert", "2026-03-02T00:00:02Z"), 0, ""},
		{"changed while being read", []string{log(labeled), log(labeled, labeled)}, text("MKuckert", label), exitNothing, "changed while it was being checked"},
		{"API error fails closed", []string{log(labeled)}, "", exitError, "unexpected call"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := &fakeGH{
				resp: map[string]string{pullsPath: `[]`, issuesPath: "[" + issueJSON(1, "2026-01-01T00:00:00Z", labelReady) + "]"},
				seq:  map[string][]string{eventsPath(1): tt.events},
			}
			if tt.issue != "" {
				f.resp[issuePath(1)] = tt.issue
			}
			var out, errb bytes.Buffer
			code := run([]string{"pick", "--cloud", "--repo", "MKuckert/shizo", "--labelers", "MKuckert"}, f.gh, &out, &errb)
			if code != tt.code || !strings.Contains(errb.String(), tt.stderr) {
				t.Fatalf("exit %d, want %d with %q; stderr: %s", code, tt.code, tt.stderr, errb.String())
			}
			if got := strings.Contains(out.String(), "snap body"); got != (tt.code == 0) {
				t.Errorf("stdout %q", out.String())
			}
			for _, call := range f.calls {
				if strings.HasPrefix(call, "graphql") {
					t.Errorf("GraphQL call %q", call)
				}
			}
		})
	}
}

func TestPickCloudKeepsSharedChecks(t *testing.T) {
	f := &fakeGH{resp: map[string]string{pullsPath: `[{"number":9}]`}}
	var out, errb bytes.Buffer
	if code := run([]string{"pick", "--cloud", "--repo", "MKuckert/shizo", "--labelers", "MKuckert"}, f.gh, &out, &errb); code != exitNothing {
		t.Errorf("open PR: exit %d, want %d", code, exitNothing)
	}
	f = &fakeGH{resp: map[string]string{
		pullsPath: `[]`, issuesPath: "[" + issueJSON(1, "2026-01-01T00:00:00Z", labelReady) + "]", eventsPath(1): ownerLabeled,
		"repos/MKuckert/shizo/issues/1": `{"title":"t","body":"Blocked by: #5","user":{"login":"MKuckert"},"updated_at":"2026-03-01T00:00:00Z"}`,
		"repos/MKuckert/shizo/issues/5": `{"state":"open"}`,
	}}
	if code := run([]string{"pick", "--cloud", "--repo", "MKuckert/shizo", "--labelers", "MKuckert"}, f.gh, &out, &errb); code != exitNothing {
		t.Errorf("open blocker: exit %d, want %d", code, exitNothing)
	}
}
