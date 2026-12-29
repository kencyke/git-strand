package cli

import (
	"context"
	"errors"
	"fmt"

	"github.com/urfave/cli/v3"

	"github.com/kencyke/git-strand/internal/snapshot"
)

const flagMessage = "message"

func snapshotCommand() *cli.Command {
	return &cli.Command{
		Name:  "snapshot",
		Usage: "record a working tree as a commit, without moving its branch",
		Description: `"git commit" moves a branch, rewrites the index and runs hooks. "git strand snapshot create" records the working tree as it is, with the changes that are not committed and the files that are not tracked, as a commit that a ref of its own names. The branch, HEAD and the index stay as they are, so the work goes on while something else, such as an experiment on another machine, runs on the commit.

A snapshot is named by its ref, in full, as git is given it:

    git strand snapshot create refs/strand/snapshots/fix-login

Every worktree of the repository has the ref, so a snapshot made in one worktree is merged or picked in another:

    git cherry-pick refs/strand/snapshots/fix-login

A snapshot is not moved once it is made. git does the rest: "git push <remote> <ref>" publishes one, "git push <remote> --delete <ref>" takes it back, and "git for-each-ref refs/strand/snapshots" lists those below refs/strand/snapshots.

Where a snapshot is is yours to say, with each ref. No setting says it, and no name stands for a ref: the same words name the same snapshot to every command, here and to git, in every repository. The examples have the snapshots below refs/strand/snapshots. Several people who push to one remote each take a place of their own below it, as refs/strand/snapshots/<person>/exp-a/1, so that no two of them make the same ref, and one fetch brings the snapshots of all:

    git fetch --no-prune <remote> 'refs/strand/snapshots/*:refs/strand/snapshots/*'

Keep the --no-prune. Where fetch.prune or remote.<name>.prune is set, the fetch without it removes every snapshot here that the remote does not have, as one that is not pushed yet, and prints its ref without its commit.

A ref has two or more parts below refs/, separated by '/', which start with a letter or a digit and have only letters, digits, '.', '_' and '-'.

A ref is outside of the refs that git, GitHub, GitLab and DVC keep for themselves: neither "create" nor "remove" takes one there. Those of git are refs/heads, refs/tags, refs/remotes, refs/stash, refs/notes, refs/replace, refs/original, refs/prefetch, refs/bundles, refs/namespaces and refs/git-p4-tmp, and refs/bisect, refs/worktree and refs/rewritten, which each worktree has for itself. That of GitHub is refs/pull, those of GitLab are refs/merge-requests, refs/keep-around, refs/environments, refs/pipelines, refs/tmp and refs/workloads, and that of DVC is refs/exps.

git has either a ref or refs below it under one name. With a snapshot refs/strand/snapshots/alice/exp-a/1, there is none at refs/strand/snapshots/alice, and a remote refuses whichever of the two is pushed second. A snapshot with one part before its name, as refs/alice/main, has git read "alice/main" as this snapshot, and no longer as a branch of that name or as the branch main of a remote alice.`,
		Commands: []*cli.Command{
			snapshotCreateCommand(),
			snapshotRemoveCommand(),
		},
	}
}

func snapshotCreateCommand() *cli.Command {
	return &cli.Command{
		Name:      "create",
		Usage:     "make a commit of the working tree and a ref for it",
		ArgsUsage: "<ref>",
		Description: `Makes a commit of the working tree on top of HEAD, and the ref <ref> for it, as refs/strand/snapshots/fix-login. The commit has what "git add --all" would add: the changes, staged or not, and the untracked files, but no file that git ignores and no change to one that is marked skip-worktree or assume-unchanged. It is made in the user's name and signed if commit.gpgSign says so, as "git commit" makes one, but the hooks pre-commit, prepare-commit-msg, commit-msg and post-commit do not run. Those that git runs for a change of any index or ref, post-index-change and reference-transaction, do. If the working tree has nothing that HEAD lacks, the snapshot is HEAD itself.

During a merge that is not committed yet, the commit is that merge: its parents are HEAD and what is being merged. The merge stays in progress.

The id of the commit is printed on standard output and everything else on standard error, which lists what the commit has that HEAD lacks:

    commit=$(git strand snapshot create refs/strand/snapshots/fix-login)

A long list is cut short, with the number of paths that are left out.

Asked again for a snapshot that exists, the command prints the same commit if the working tree, HEAD, the merge in progress and the message are the same. Otherwise it fails and leaves the snapshot as it is: take another ref then, or remove the snapshot first if it was not pushed.

A commit records a submodule as the commit that the submodule is at. So the command fails if a submodule has changes of its own, and if the working tree has a git repository that .gitmodules does not declare. A submodule that is not checked out is recorded as the index records it. The command also fails while a path is unmerged.

Whoever checks the snapshot out has to fetch the commits of its submodules. The command warns if the snapshot moves a submodule to a commit that none of its remote-tracking branches reaches. git looks as well when the snapshot is pushed, in the submodules of the working tree that the push is run in, and refuses the push if it finds such a commit:

    git push --recurse-submodules=check origin <ref>`,
		Flags: []cli.Flag{
			&cli.StringFlag{Name: flagMessage, Aliases: []string{"m"}, Usage: "use `message` as the message of the commit instead of \"Snapshot <ref>\""},
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			args := cmd.Args().Slice()
			if len(args) == 0 {
				return newUsageError(cmd, errors.New("missing <ref>"))
			}
			if len(args) > 1 {
				return newUsageError(cmd, fmt.Errorf("unexpected argument '%s'", args[1]))
			}
			if err := snapshot.CheckRef(args[0]); err != nil {
				return newUsageError(cmd, err)
			}
			o := snapshot.CreateOptions{Ref: args[0], Message: cmd.String(flagMessage)}
			commit, err := snapshot.Create(ctx, gitFrom(ctx), o, cmd.Root().ErrWriter)
			if err != nil {
				return err
			}
			_, err = fmt.Fprintln(cmd.Root().Writer, commit)
			return err
		},
	}
}

func snapshotRemoveCommand() *cli.Command {
	return &cli.Command{
		Name:      "remove",
		Usage:     "remove the refs of snapshots",
		ArgsUsage: "<ref>...",
		Description: `Removes the ref of each snapshot, and says on standard error which commit it was. If one of them does not exist, none is removed.

The command does not look whether a snapshot was merged: one that was not is what an experiment that failed leaves behind. git prunes a commit that nothing names, but not at once. Until then the id brings the snapshot back:

    git update-ref <ref> <commit>

A snapshot that was pushed stays on the remote until it is removed there as well.`,
		Action: func(ctx context.Context, cmd *cli.Command) error {
			args := cmd.Args().Slice()
			if len(args) == 0 {
				return newUsageError(cmd, errors.New("missing <ref>"))
			}
			for _, ref := range args {
				if err := snapshot.CheckRef(ref); err != nil {
					return newUsageError(cmd, err)
				}
			}
			return snapshot.Remove(ctx, gitFrom(ctx), args, cmd.Root().ErrWriter)
		},
	}
}
