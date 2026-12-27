package main

import (
	"bytes"
	"encoding/json"
	"maps"
	"strings"
	"testing"
)

func withNoIdeas(resp map[string]string) map[string]string {
	out := map[string]string{openPath: `[]`, ideasPath: `[]`}
	maps.Copy(out, resp)
	return out
}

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
		{"no issues", map[string]string{pullsPath: `[]`, issuesPath: `[]`}, nil, 0, 0},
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
		}, nil, 0, 0},
		{"edited after labeling", map[string]string{
			pullsPath: `[]`, issuesPath: "[" + issueJSON(1, "2026-01-01T00:00:00Z", labelReady) + "]",
			eventsPath(1): ownerLabeled, gql(1): `{"data":{"repository":{"issue":{"title":"t","body":"b","lastEditedAt":"2026-04-01T00:00:00Z"}}}}`,
		}, nil, 0, 0},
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
			f := &fakeGH{resp: withNoIdeas(tt.resp), fail: tt.fail}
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
			var got task
			if err := json.Unmarshal(out.Bytes(), &got); err != nil {
				t.Fatal(err)
			}
			if tt.want == 0 {
				if got.Number != 0 || got.Kind == "issue" || strings.Contains(out.String(), "snap") {
					t.Errorf("picked %+v, want an idle task", got)
				}
				return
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
			openPath: `[]`, ideasPath: `[]`,
			pullsPath: `[]`, issuesPath: "[" + issueJSON(1, "2026-01-01T00:00:00Z", labelReady) + "]",
			gql(1): `{"data":{"repository":{"issue":{"title":"t","body":"fixed","lastEditedAt":"2026-03-01T12:00:00Z"}}}}`,
		},
		seq: map[string][]string{eventsPath(1): {ownerLabeled, relabeled}},
	}
	var out, errb bytes.Buffer
	if code := run([]string{"pick", "--repo", "MKuckert/shizo", "--labelers", "MKuckert"}, f.gh, &out, &errb); code != 0 {
		t.Fatalf("exit %d: %s", code, errb.String())
	}
	if strings.Contains(out.String(), `"number"`) {
		t.Errorf("picked %s", out.String())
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
	const (
		issuePath = "repos/MKuckert/shizo/issues/1"
		approved  = `{"title":"snap title","body":"snap body","state":"open","labels":[{"name":"ready-for-agent"}],` +
			`"user":{"login":"MKuckert"},"updated_at":"2026-03-01T00:00:01Z"}`
	)
	relabeled := "[" + strings.Trim(ownerLabeled, "[]") + "," + strings.Trim(ownerLabeled, "[]") + "]"
	base := func(changes map[string]string) map[string]string {
		resp := map[string]string{
			openPath: `[]`, ideasPath: `[]`,
			pullsPath: `[]`, issuesPath: "[" + issueJSON(1, "2026-01-01T00:00:00Z", labelReady) + "]",
			eventsPath(1): ownerLabeled, issuePath: approved,
		}
		maps.Copy(resp, changes)
		return resp
	}
	tests := []struct {
		name string
		resp map[string]string
		seq  map[string][]string
		fail string
		code int
		idle bool
	}{
		{name: "approved", resp: base(nil)},
		{name: "open PR", resp: base(map[string]string{pullsPath: `[{"number":9}]`}), code: exitNothing},
		{name: "labeled by a stranger", resp: base(map[string]string{eventsPath(1): strangerLbl}), idle: true},
		{name: "written by a stranger", resp: base(map[string]string{
			issuePath: strings.Replace(approved, `"MKuckert"`, `"mallory"`, 1)}), idle: true},
		{name: "commented on later", resp: base(map[string]string{
			issuePath: strings.Replace(approved, "2026-03-01T", "2026-03-02T", 1)}), idle: true},
		{name: "blocker in the body", resp: base(map[string]string{
			issuePath:                       strings.Replace(approved, "snap body", "Blocked by: #5", 1),
			"repos/MKuckert/shizo/issues/5": `{"state":"open"}`}), idle: true},
		{name: "changed while being read", resp: base(nil),
			seq: map[string][]string{eventsPath(1): {ownerLabeled, relabeled}}, idle: true},
		{name: "empty answer", resp: base(map[string]string{issuePath: `{}`}), idle: true},
		{name: "API error fails closed", resp: base(nil), fail: issuePath, code: exitError},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := &fakeGH{resp: tt.resp, seq: tt.seq, fail: map[string]bool{tt.fail: true}}
			var out, errb bytes.Buffer
			code := run([]string{"pick", "--cloud", "--repo", "MKuckert/shizo", "--labelers", "MKuckert"}, f.gh, &out, &errb)
			if code != tt.code {
				t.Fatalf("exit %d, want %d; stderr: %s", code, tt.code, errb.String())
			}
			if got := strings.Contains(out.String(), "snap body"); got != (tt.code == 0 && !tt.idle) {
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
