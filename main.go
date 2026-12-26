// Command git-strand adds subcommands to git for coding agent sessions that
// work in parallel. Put it on PATH and git runs it as "git strand".
package main

import (
	"os"

	"github.com/kencyke/git-strand/internal/cli"
)

func main() {
	os.Exit(cli.Main(os.Args, os.Stdin, os.Stdout, os.Stderr))
}
