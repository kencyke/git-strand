// Command git-strand adds subcommands to git for coding agent sessions that
// work in parallel. Put it on PATH and git runs it as "git strand".
package main

import (
	"os"

	"github.com/kencyke/git-strand/internal/cli"
	"github.com/kencyke/git-strand/internal/proc"
)

func main() {
	code, ended := cli.Main(os.Args, os.Stdin, os.Stdout, os.Stderr)
	if ended != nil {
		// A shell that runs a script goes on with the next command after a
		// Ctrl-C unless the command died of it, whatever its exit code. Run
		// as "git strand", the git in front dies of the signal that it gets
		// itself; run as "git-strand", there is this program alone.
		proc.DieOf(ended)
	}
	os.Exit(code)
}
