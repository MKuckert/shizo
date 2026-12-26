package main

import "os"

type environ struct {
	path      string
	tmpdirs   []string
	sandboxed bool
	probe     pathProbe
}

func isSandbox() bool { return os.Getenv("NONO_CAP_FILE") != "" }

func currentEnviron() environ {
	env := environ{
		path:      os.Getenv("PATH"),
		tmpdirs:   []string{"/tmp", os.Getenv("TMPDIR")},
		sandboxed: isSandbox(),
	}
	if env.sandboxed {
		env.probe = newPathProbe(createProbeFile)
	}
	return env
}
