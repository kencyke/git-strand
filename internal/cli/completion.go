package cli

import (
	"context"
	"io"
	"slices"

	"github.com/urfave/cli/v3"

	"github.com/kencyke/git-strand/internal/completion"
)

// configureCompletion adapts the completion command that the command-line
// library generates: its scripts complete "git-strand <TAB>" only, and users
// type "git strand <TAB>". The bash and zsh scripts are git-strand's own; the
// fish script is the library's.
func configureCompletion(cmd *cli.Command) {
	cmd.Hidden = false
	cmd.Usage = "print a shell completion script"
	cmd.Description = `Prints a script that completes both "git strand <TAB>" and "git-strand <TAB>".

Completing "git strand <TAB>" also needs git's own completion for the shell to be set up.

bash, with the bash-completion package. The file must be named git-strand, because git's completion loads it by that name:

    mkdir -p ~/.local/share/bash-completion/completions
    git strand completion bash > ~/.local/share/bash-completion/completions/git-strand

zsh, for a directory that is in $fpath:

    git strand completion zsh > ~/.zfunc/_git-strand

fish:

    git strand completion fish > ~/.config/fish/completions/git-strand.fish`

	// PowerShell is left out: there is no Windows build.
	cmd.Commands = slices.DeleteFunc(cmd.Commands, func(shell *cli.Command) bool {
		return shell.Name == "pwsh"
	})
	for _, shell := range cmd.Commands {
		shell.Usage = "print the completion script for " + shell.Name
		// The library makes these commands after New has run.
		withoutHelpCommand(shell)
		switch shell.Name {
		case "bash":
			shell.Action = printScript(completion.Bash)
		case "zsh":
			shell.Action = printScript(completion.Zsh)
		}
	}
}

func printScript(script string) cli.ActionFunc {
	return func(_ context.Context, cmd *cli.Command) error {
		_, err := io.WriteString(cmd.Root().Writer, script)
		return err
	}
}
