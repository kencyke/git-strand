package cli

import (
	"context"

	"github.com/urfave/cli/v3"

	"github.com/kencyke/git-strand/internal/manpage"
)

func manCommand() *cli.Command {
	return &cli.Command{
		Name:  "man",
		Usage: "print the manual page",
		Description: `Prints the git-strand(1) manual page in roff format.

"git strand --help" is answered by git, which runs "man git-strand". That works once the page is where man looks for it. To install it for the current user:

    mkdir -p ~/.local/share/man/man1
    git strand man > ~/.local/share/man/man1/git-strand.1`,
		Action: func(_ context.Context, cmd *cli.Command) error {
			_, err := cmd.Root().Writer.Write(manpage.Render(cmd.Root()))
			return err
		},
	}
}
