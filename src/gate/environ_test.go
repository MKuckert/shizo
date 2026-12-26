package gate

import "testing"

func TestCurrentEnvironProbesOnlyInSandbox(t *testing.T) {
	for capFile, want := range map[string]bool{"": false, "/tmp/fake-cap": true} {
		t.Setenv("NONO_CAP_FILE", capFile)
		if got := CurrentEnviron().probe != nil; got != want {
			t.Errorf("NONO_CAP_FILE=%q: probe set = %v, want %v", capFile, got, want)
		}
	}
}
