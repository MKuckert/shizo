// Command shizo is a Claude Code PreToolUse hook that allowlists Bash
// commands at subcommand granularity. See PLAN-bash-allowlist.md.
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

// dispatch sends "hook <event>" (what shizo.sh invokes) to the hook pipeline
// and everything else to the operator commands, which never decide anything.
func dispatch(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) > 0 && args[0] == "hook" {
		return runHook(args[1:], stdin, stdout, stderr)
	}
	return runCommand(args, stdin, stdout, stderr)
}

// runHook runs the pipeline for one harness event. An unknown or missing event
// must never fall through to reading stdin.
func runHook(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) > 0 {
		if h, ok := harnessByName(args[0]); ok {
			return runHarness(h, stdin, stdout)
		}
	}
	fmt.Fprintf(stderr, "shizo: hook requires a supported event\n\n%s\n", hookUsage)
	return 2
}

// hookRootFn resolves the install root for hook mode via the password
// database (getpwuid), not env vars. An agent that can set $HOME or
// $SHIZO_DIR cannot redirect the hook to a forged rule store.
// Var so tests can override.
var hookRootFn = defaultHookRoot

func defaultHookRoot() string {
	u, err := user.Current()
	if err != nil {
		return ""
	}
	return filepath.Join(u.HomeDir, ".shizo")
}

// hookEnv is where an adapter may find the session's project directory outside
// the payload. The harness sets both for the hook process; a command the agent
// runs cannot change them.
type hookEnv struct {
	workingDir       string // "" when it cannot be determined
	claudeProjectDir string // CLAUDE_PROJECT_DIR
}

func currentHookEnv() hookEnv {
	wd, err := os.Getwd()
	if err != nil {
		wd = ""
	}
	return hookEnv{workingDir: wd, claudeProjectDir: os.Getenv("CLAUDE_PROJECT_DIR")}
}

// isSandbox reports whether this process runs inside the nono sandbox.
func isSandbox() bool { return os.Getenv("NONO_CAP_FILE") != "" }

func currentEnviron() environ {
	tmp := []string{}
	if t := os.Getenv("TMPDIR"); t != "" {
		tmp = append(tmp, t)
	}
	tmp = append(tmp, "/tmp")
	return environ{
		path:      os.Getenv("PATH"),
		tmpdirs:   tmp,
		sandboxed: isSandbox(),
	}
}
