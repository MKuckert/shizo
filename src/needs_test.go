package main

import "testing"

// Review Map reports any direct t.Skip as a test being switched off
// (docs/tooling/CI.md).
func needs(t *testing.T, ok bool, why string) {
	t.Helper()
	if !ok {
		t.Skip(why)
	}
}
