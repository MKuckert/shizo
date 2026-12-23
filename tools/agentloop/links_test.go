package main

import "testing"

func TestLinkedBody(t *testing.T) {
	tests := []struct {
		body, want string
		changed    bool
	}{
		{"", "Closes #7\n", true},
		{"## Summary\n\nx\n\n", "## Summary\n\nx\n\nCloses #7\n", true},
		{"x\nCloses #7\n", "x\nCloses #7\n", false},
		{"x\nCloses #70\n", "x\nCloses #70\n\nCloses #7\n", true},
	}
	for _, tt := range tests {
		got, changed := linkedBody(tt.body, 7)
		if got != tt.want || changed != tt.changed {
			t.Errorf("linkedBody(%q) = %q, %v; want %q, %v", tt.body, got, changed, tt.want, tt.changed)
		}
	}
}

func TestParseRepo(t *testing.T) {
	tests := []struct {
		in   string
		want repo
		ok   bool
	}{
		{"MKuckert/shizo", repo{"MKuckert", "shizo"}, true},
		{"", repo{}, false},
		{"noslash", repo{}, false},
		{"/shizo", repo{}, false},
		{"MKuckert/", repo{}, false},
		{"a/b/c", repo{}, false},
	}
	for _, tt := range tests {
		got, ok := parseRepo(tt.in)
		if got != tt.want || ok != tt.ok {
			t.Errorf("parseRepo(%q) = %v, %v; want %v, %v", tt.in, got, ok, tt.want, tt.ok)
		}
		if ok && got.String() != tt.in {
			t.Errorf("String() = %q, want %q", got.String(), tt.in)
		}
	}
}
