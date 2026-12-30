package cli

import (
	"context"
	"errors"
	"fmt"

	"github.com/urfave/cli/v3"

	"github.com/kencyke/git-strand/internal/worktree"
)

const (
	flagNewBranch   = "b"
	flagResetBranch = "B"
	flagDetach      = "detach"
	flagLock        = "lock"
	flagReason      = "reason"
	flagForce       = "force"
)

func worktreeCommand() *cli.Command {
	return &cli.Command{
		Name:  "worktree",
		Usage: "create and remove worktrees that are ready to work in",
		Description: `"git worktree add" leaves the submodules of the new worktree unpopulated and gives it none of the files that git ignores, such as .env. "git strand worktree add" creates a worktree that has both, and "git strand worktree remove" removes one unless work would be lost with it.

The worktrees are kept in one directory and are called by the name of their directory there: "git strand worktree path" prints where one is. The directory is .worktrees in the main working tree, wherever the commands are run, unless the configuration variable strand.worktreeDir names another. A relative value is relative to the main working tree. In a submodule, the main working tree is that of the submodule. In a repository made with "git clone --separate-git-dir", git does not tell where it is, and the value has to be an absolute path.

A directory inside the main working tree is within reach of what is run there: "git clean -ffdx" deletes it, with every worktree and the work in it, and a tool that looks for a file in the directories above, as Node.js does for node_modules, finds the one of the main working tree. To avoid both, name a directory outside:

    git config strand.worktreeDir ../<directory>

If that directory is inside the main working tree and git does not ignore it, "add" lists it in the info/exclude file of the repository. Otherwise "git add --all" in the main working tree would record the worktrees as embedded repositories. Where git does not tell where the main working tree is, "add" lists nothing and warns of it instead. It does the same where a pattern of a .gitignore shows the directory, as "!*/" does in a list of what is allowed: a line in info/exclude does not undo that.`,
		Commands: []*cli.Command{
			worktreeAddCommand(),
			worktreePathCommand(),
			worktreeRemoveCommand(),
		},
	}
}

func worktreeAddCommand() *cli.Command {
	return &cli.Command{
		Name:      "add",
		Usage:     "create a worktree with its submodules and the ignored files it needs",
		ArgsUsage: "<name> [<commit-ish>]",
		Description: `Creates the worktree <name> as "git worktree add <path> [<commit-ish>]" does. Without <commit-ish> it checks out the branch <name>, which is created if it does not exist: from HEAD, or, if worktree.guessRemote is set and one remote has a branch <name>, from that one. With <commit-ish> it checks out that branch or commit.

It then copies ignored files from the working tree the command is run in, and checks out the submodules, recursively. To take the files and HEAD from another working tree, run the command there with "git -C <directory> strand worktree add".

The submodules are checked out with "git submodule update --init", which initialises them for the repository and not for the new worktree alone: the configuration that says which ones are initialised is shared by all the worktrees. So a submodule that was left out before is checked out by the next "git submodule update" in the other working trees as well. To leave some out, name the others in submodule.active, as "git help submodule" describes.

git clones each submodule from its remote. A commit that it does not get from there, as one that was made here and is not pushed, is taken from the submodule of the working tree the command is run in, or else of the main working tree, if it is checked out there and has the commit. The command says so on standard error. Nothing but the commit is taken, and no ref is made for it: the new worktree has repositories of its own for its submodules, as before.

The files copied are those that git ignores and that a pattern in the .worktreeinclude file at the top of that working tree matches. The file has the syntax of .gitignore and git does the matching, so a tracked file is never copied, and neither is a file inside a submodule, where git does not look. Without a .worktreeinclude nothing is copied. One that is no file, or that has 100 MiB or more, which git takes of no file of patterns, is refused before anything is made.

A directory that a pattern ignores as a whole, as node_modules, is one thing to git: "git status --ignored" lists its name and not what is in it. A pattern is tried on such a directory and not on its files: if it matches, all of the directory is copied. Only a pattern with a path that starts with a name, as config/secrets.json or vendor/**/config.json, leads into such a directory as into any other. So .env does not copy node_modules/<package>/.env, and neither does a path that starts with a wildcard, as "*/.env" or "**/<package>/.env". Nothing is copied from the directory of the worktrees.

A file is left out, with a warning, if git does not ignore it in the new worktree as well: the commit that is checked out there can have another .gitignore, and "git add --all" would then commit the copy. What a .gitignore among the copies says counts as well. So is a file whose place the new worktree has taken: by a file of that name, or by a file, a symbolic link or a submodule where a directory of it would be.

A copy has the mode of the original, less the permission bits for the group, or for others, if a directory above the original does not let them through: the new worktree has directories of its own there, as open as git makes them. The group of a copy is that of whoever makes it, or of its directory. Where that is not the group of the original, or of a directory above it, the group and others get only what is given there to both. A directory that is made for the copies gets its mode in the same way. Only modes and groups are looked at, not access control lists, and only the directories of the working tree, up to its top: what a directory above that keeps closed is open in a worktree that is kept elsewhere.

All of this is for a commit that is trusted. The submodules are fetched from the URLs that the .gitmodules of the commit names, and the URL of one that is initialised for the first time is recorded for the repository: every working tree uses it from then on, until "git submodule sync" is run in one whose .gitmodules has the right URL. And the ignored files are put next to the code of the commit. The configuration of the repository is trusted in the same way: git runs the programs that it names for a checkout, as a filter, the post-checkout hook and a command in submodule.<name>.update, as "git worktree add" and "git submodule update" always do. For the commit of someone else, as the branch of a pull request, "git worktree add" makes a worktree without either, and "git strand worktree remove" removes it as any other, if it is in the directory of the worktrees: give the commit a branch, or "remove" lists it as one that no ref reaches.

The path of the new worktree is printed on standard output and everything else on standard error. Nothing is printed on standard output if the command fails, and a shell takes cd "" for a success that stays where it is, so go there only after a success:

    dir=$(git strand worktree add fix-login) && cd "$dir"

With --lock, git locks the worktree as it makes it, and the worktree is locked while its submodules are checked out. That says that it is in use: "git strand worktree remove" leaves it alone until "git worktree unlock".

If a step after the creation of the worktree fails, the worktree is kept, the message says how to go on or how to start again, and the exit status is 4. That is also so if git made the worktree and failed all the same, as it does when the post-checkout hook fails. A command that Ctrl-C or SIGTERM ends can leave a worktree as well: it dies of the signal, which a shell reports as exit status 130 or 143. After a failure with another exit status, there is no worktree that the command made.`,
		Flags: []cli.Flag{
			&cli.StringFlag{Name: flagNewBranch, Usage: "create the branch `new-branch` at <commit-ish>, or at HEAD, and check it out"},
			&cli.StringFlag{Name: flagResetBranch, Usage: "as -b, but reset `new-branch` if it exists"},
			&cli.BoolFlag{Name: flagDetach, Aliases: []string{"d"}, Usage: "check out <commit-ish>, or HEAD, without a branch"},
			&cli.BoolFlag{Name: flagLock, Usage: "keep the worktree locked once it is made"},
			&cli.StringFlag{Name: flagReason, Usage: "with --lock, say `why` the worktree is locked"},
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			args := cmd.Args().Slice()
			if len(args) == 0 {
				return newUsageError(cmd, errors.New("missing <name>"))
			}
			if len(args) > 2 {
				return newUsageError(cmd, fmt.Errorf("unexpected argument '%s'", args[2]))
			}
			o := worktree.AddOptions{Name: args[0], Detach: cmd.Bool(flagDetach), Lock: cmd.Bool(flagLock)}
			if len(args) == 2 {
				o.CommitIsh = new(args[1])
			}
			if cmd.IsSet(flagReason) {
				o.Reason = new(cmd.String(flagReason))
			}
			if cmd.IsSet(flagNewBranch) {
				o.NewBranch = new(cmd.String(flagNewBranch))
			}
			if cmd.IsSet(flagResetBranch) {
				o.ResetBranch = new(cmd.String(flagResetBranch))
			}
			if err := worktree.CheckName(o.Name); err != nil {
				return newUsageError(cmd, err)
			}
			path, err := worktree.Add(ctx, gitFrom(ctx), o, cmd.Root().ErrWriter)
			if err != nil {
				return err
			}
			_, err = fmt.Fprintln(cmd.Root().Writer, path)
			return err
		},
	}
}

func worktreePathCommand() *cli.Command {
	return &cli.Command{
		Name:      "path",
		Usage:     "print the path of a worktree",
		ArgsUsage: "<name>",
		Description: `Prints the path of the worktree <name>, as "git worktree list" has it, on standard output. It fails, and prints no path, if git lists no worktree of that name in the directory of the worktrees.

Where that directory is depends on the configuration of each repository, so a script that is given a name asks for the path. This opens the worktree if there is one and creates it otherwise:

    dir=$(git strand worktree path fix-login 2>/dev/null || git strand worktree add fix-login) && cd "$dir"

git also lists a worktree whose directory is gone, until "git worktree prune" or "git strand worktree remove". The command fails for such a worktree as well, and for one where git finds no worktree in the directory: there is nothing to open, and it says so. It fails as well where it cannot look whether the directory is there, as below a directory that became a file, with what the system says of that. "git strand worktree add" then fails too: with what git says of a worktree that it lists where the directory is gone, and as for any path that exists where it is there.`,
		Action: func(ctx context.Context, cmd *cli.Command) error {
			args := cmd.Args().Slice()
			if len(args) == 0 {
				return newUsageError(cmd, errors.New("missing <name>"))
			}
			if len(args) > 1 {
				return newUsageError(cmd, fmt.Errorf("unexpected argument '%s'", args[1]))
			}
			if err := worktree.CheckName(args[0]); err != nil {
				return newUsageError(cmd, err)
			}
			path, err := worktree.Path(ctx, gitFrom(ctx), args[0])
			if err != nil {
				return err
			}
			_, err = fmt.Fprintln(cmd.Root().Writer, path)
			return err
		},
	}
}

func worktreeRemoveCommand() *cli.Command {
	return &cli.Command{
		Name:      "remove",
		Usage:     "remove a worktree unless work would be lost with it",
		ArgsUsage: "<name>",
		Description: `Removes the worktree <name> and keeps its branch.

git removes a worktree that has submodules only with --force, which also turns off its check for changes. And each submodule of a worktree has a repository of its own, which is removed with the worktree. So this command looks first, and removes the worktree only if it finds none of these:

    changes and untracked files, in the worktree and in its submodules
    commits that the HEAD of the worktree reaches and no ref does, as those made on a detached HEAD
    commits of a submodule that only the worktree has, and the entries of its stash
    worktrees of a submodule, as the repository of the submodule is theirs too
    other worktrees inside this one, also where git ignores them

Otherwise it lists what it found, removes nothing and exits with status 3. A long list is cut short, with the number of paths or commits that are left out. With --force it does not look, and removes the worktree at once.

The commits of a submodule are those that its HEAD, an entry of its stash or a ref other than a tag reaches. One is safe once a remote-tracking branch of the submodule reaches it, or HEAD or a ref of the same submodule in the main working tree. No remote is asked. So push it, or fetch it into the main working tree, from where "git strand worktree add" also takes it for a new worktree:

    git -C <submodule> fetch <worktree>/<submodule> <commit>:refs/heads/<branch>

A worktree of a submodule is not looked into. Remove it first, with "git strand worktree remove" run in the submodule, which looks there in the same way. Nor is a worktree inside this one: remove it first with "git worktree remove".

Everything else goes with the worktree without a word: ignored files, commits that only the reflog of its HEAD or a ref of its own has, as one of refs/bisect, what only a reflog or a tag of a submodule has, and what "git status" does not show, such as changes to a file that is marked skip-worktree. So does what git still has of a worktree whose directory is gone.

Where the directory is there without a .git of its own, as after that file was deleted, the command looks at nothing: git would answer there for the working tree around it, and the changes of that one are not work of the worktree. git then refuses to remove the worktree, with --force as well, and says why. "git worktree prune" takes it off the list, unless it is locked, and leaves the directory.

"git worktree lock" says that a worktree is in use: a locked one is left alone, with --force too, until "git worktree unlock".`,
		Flags: []cli.Flag{
			&cli.BoolFlag{Name: flagForce, Aliases: []string{"f"}, Usage: "remove the worktree without looking for work that is lost with it"},
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			args := cmd.Args().Slice()
			if len(args) == 0 {
				return newUsageError(cmd, errors.New("missing <name>"))
			}
			if len(args) > 1 {
				return newUsageError(cmd, fmt.Errorf("unexpected argument '%s'", args[1]))
			}
			if err := worktree.CheckName(args[0]); err != nil {
				return newUsageError(cmd, err)
			}
			return worktree.Remove(ctx, gitFrom(ctx), worktree.RemoveOptions{Name: args[0], Force: cmd.Bool(flagForce)})
		},
	}
}
