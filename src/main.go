package main

import (
	"fmt"
	"io"
	"os"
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
