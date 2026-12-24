package main

import (
	"path/filepath"
	"testing"
)

func TestRunInfo(t *testing.T) {
	f := newFixture(t)
	swap(t, &installExe, func() (string, error) { return filepath.Join(f.bin, "shizo"), nil })
	want := ""
	for _, c := range []struct{ key, value string }{
		{"install-root", f.root},
		{"global-rules-path", f.root + "/global/rules"},
		{"project-rules-path", f.proj + "/.shizo"},
		{"attestation-dir", f.root + "/attestations"},
		{"log-dir", logDir()},
		{"engine-dir", f.bin},
		{"hook-command", f.bin + "/shizo.sh"},
		{"version", version},
		{"pi-extension-hash", sourceHash(embeddedPiExtension)},
		{"opencode-plugin-hash", sourceHash(embeddedOpencodePlugin)},
	} {
		want += c.key + "\t" + c.value + "\n"
		if f.run(0, "", "", "info", "--"+c.key); f.out != c.value+"\n" {
			t.Errorf("--%s = %q, want %q", c.key, f.out, c.value)
		}
	}
	if f.run(0, "", "", "info"); f.out != want {
		t.Errorf("got\n%s\nwant\n%s", f.out, want)
	}
	if f.run(0, "", "", "info", "--cwd", "/tmp/proj", "--project-rules-path"); f.out != "/tmp/proj/.shizo\n" {
		t.Errorf("--cwd: %q", f.out)
	}
	f.run(2, "", "", "info", "--nope")
	f.run(2, "", "", "info", "stray")
}
