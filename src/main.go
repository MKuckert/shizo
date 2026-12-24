package main

import (
	"fmt"
	"io"
	"os"
	"os/user"
	"path/filepath"
)

func main() {
	os.Exit(dispatch(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

func dispatch(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) > 0 && args[0] == "hook" {
		return runHook(args[1:], stdin, stdout, stderr)
	}
	return runCommand(args, cli{stdin: stdin, stdout: stdout, stderr: stderr})
}

func runHook(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) > 0 {
		if h, ok := harnesses[args[0]]; ok {
			return runHarness(h, stdin, stdout)
		}
	}
	fmt.Fprintf(stderr, "shizo: hook requires a supported event\n\n%s\n", hookUsage)
	return 2
}

var hookRootFn = passwdHookRoot

func passwdHookRoot() string {
	u, err := user.Current()
	if err != nil {
		return ""
	}
	return filepath.Join(u.HomeDir, ".shizo")
}

type hookEnv struct {
	workingDir       string
	claudeProjectDir string
}

func currentHookEnv() hookEnv {
	wd, _ := os.Getwd()
	return hookEnv{workingDir: wd, claudeProjectDir: os.Getenv("CLAUDE_PROJECT_DIR")}
}

func isSandbox() bool { return os.Getenv("NONO_CAP_FILE") != "" }

func currentEnviron() environ {
	env := environ{
		path:      os.Getenv("PATH"),
		tmpdirs:   []string{"/tmp", os.Getenv("TMPDIR")}, // an unset one contains nothing
		sandboxed: isSandbox(),
	}
	if env.sandboxed {
		env.probe = newPathProbe(createProbeFile)
	}
	return env
}
