package gate

import "os"

type Environ struct {
	path      string
	tmpdirs   []string
	Sandboxed bool
	probe     pathProbe
}

func InSandbox() bool { return os.Getenv("NONO_CAP_FILE") != "" }

func CurrentEnviron() Environ {
	env := Environ{
		path:      os.Getenv("PATH"),
		tmpdirs:   []string{"/tmp", os.Getenv("TMPDIR")},
		Sandboxed: InSandbox(),
	}
	if env.Sandboxed {
		env.probe = newPathProbe(createProbeFile)
	}
	return env
}
