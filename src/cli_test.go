package main

import (
	"strings"
	"testing"
)

// The fixture's stdin panics when read.
func TestRunHelp(t *testing.T) {
	f := newFixture(t)
	const overview = "usage: shizo [command]"
	f.run(0, overview, "")
	for _, alias := range []string{"help", "--help", "-h", "-?"} {
		f.run(0, overview, "", alias)
	}
	f.run(0, overview, "", "help", "bogus")
	f.run(0, "usage: shizo hook <event>", "", "help", "hook")
	f.run(0, "shizo "+version, "", "--version")
	for _, cmd := range strings.Fields("validate attest add edit test selfcheck install info docs") {
		usage := "usage: shizo " + cmd
		f.run(0, usage, "", "help", cmd)
		f.run(0, usage, "", cmd, "-h")
		f.run(0, usage, "", cmd, "--help")
	}
	f.run(2, "", "unknown command", "halp")
	if f.out != "" {
		t.Errorf("unknown command wrote %q", f.out)
	}
}
