package gate

import "testing"

func TestWithin(t *testing.T) {
	for _, c := range []struct {
		path, base string
		want       bool
	}{
		{"/a", "/a", true}, {"/a/b", "/a/", true}, {"/ab", "/a", false}, {"/", "/a", false},
		{".", "", false}, {"./x", "", false}, {"/x", "", false},
	} {
		if got := Within(c.path, c.base); got != c.want {
			t.Errorf("%q within %q: %v", c.path, c.base, got)
		}
	}
}
