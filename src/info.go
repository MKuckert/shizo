package main

import (
	"fmt"
	"os"
	"path/filepath"

	"shizo/src/gate"
)

const infoUsage = `usage: shizo info [--cwd DIR] [--KEY]

Print the paths shizo resolves and the source hashes of the extensions it
installs. With no flags, one "key<TAB>value" line per entry. With --KEY, that
value only, bare (e.g. shizo info --global-rules-path).

Flags:
  --cwd DIR   working directory for the project rules path (default: current dir)

Keys:
  install-root, global-rules-path, project-rules-path, attestation-dir,
  log-dir, engine-dir, hook-command, version, pi-extension-hash,
  opencode-plugin-hash`

func runInfo(c *cli, args []string) int {
	fs := c.flagSet()
	cwd := fs.String("cwd", "", "working directory for the project rules path")
	root := gate.OperatorRoot()
	engine, err := exeDir()
	if err != nil {
		engine = engineDirIn(root)
	}
	entries := []struct {
		key   string
		value func() string
	}{
		{"install-root", func() string { return root }},
		{"global-rules-path", gate.GlobalRulesPath},
		{"project-rules-path", func() string { return gate.ProjectRulesPathFor(orWorkingDir(*cwd)) }},
		{"attestation-dir", func() string { return gate.AttestDirIn(root) }},
		{"log-dir", logDir},
		{"engine-dir", func() string { return engine }},
		{"hook-command", func() string { return filepath.Join(engine, "shizo.sh") }},
		{"version", func() string { return version }},
		{"pi-extension-hash", func() string { return sourceHash(embeddedPiExtension) }},
		{"opencode-plugin-hash", func() string { return sourceHash(embeddedOpencodePlugin) }},
	}
	only := map[string]*bool{}
	for _, e := range entries {
		only[e.key] = fs.Bool(e.key, false, "print "+e.key+" only")
	}
	if fs.Parse(args) != nil {
		return 2
	}
	if fs.NArg() > 0 {
		return c.misuse("unexpected argument %q", fs.Arg(0))
	}

	for _, e := range entries {
		if *only[e.key] {
			fmt.Fprintln(c.stdout, e.value())
			return 0
		}
	}
	for _, e := range entries {
		fmt.Fprintf(c.stdout, "%s\t%s\n", e.key, e.value())
	}
	return 0
}

func orWorkingDir(dir string) string {
	if dir == "" {
		dir, _ = os.Getwd()
	}
	return dir
}
