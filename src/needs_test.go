package main

import "testing"

// needs skips a test whose environment lacks a precondition. ok must test the
// environment, never be a constant. Review Map lists new calls, and reports any
// direct t.Skip as a test being switched off (docs/tooling/CI.md).
func needs(t *testing.T, ok bool, why string) {
	t.Helper()
	if !ok {
		t.Skip(why)
	}
}
