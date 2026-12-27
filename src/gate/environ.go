package gate

import "os"

type Environ struct {
	path      string
	tmpdirs   []string
	sandboxed bool
	probe     pathProbe
}

func InSandbox() bool { return os.Getenv("NONO_CAP_FILE") != "" }

func (e Environ) AssumeSandboxed() Environ {
	e.sandboxed = true
	return e
}

func CurrentEnviron() Environ {
	env := Environ{
		path:      os.Getenv("PATH"),
		tmpdirs:   []string{"/tmp", os.Getenv("TMPDIR")},
		sandboxed: InSandbox(),
	}
	if env.sandboxed {
		env.probe = newPathProbe(createProbeFile)
	}
	return env
}
