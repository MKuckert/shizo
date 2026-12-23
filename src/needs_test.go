package main

import "testing"

// needs skips a test whose environment lacks a precondition. It is the only
// place that skips, so any other skip in a diff is a test being switched off
// (docs/tooling/CI.md).
func needs(t *testing.T, ok bool, why string) {
	t.Helper()
	if !ok {
		t.Skip(why)
	}
}
