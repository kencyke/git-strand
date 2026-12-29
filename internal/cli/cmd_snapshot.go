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

The ref of the snapshot <name> is refs/strand/snapshots/<name>. Every worktree of the repository has it, so a snapshot made in one worktree is merged or picked in another:

    git cherry-pick strand/snapshots/<name>

A snapshot is not moved once it is made. git does the rest: "git push <remote> refs/strand/snapshots/<name>" publishes one, "git push <remote> --delete refs/strand/snapshots/<name>" takes it back, and "git for-each-ref refs/strand/snapshots" lists them.

The configuration variable strand.snapshotPrefix names another place for the refs than refs/strand/snapshots:

    git config strand.snapshotPrefix refs/<prefix>

The ref of the snapshot <name> is then refs/<prefix>/<name>, and that is what the git commands here are given. "git strand snapshot ref <name>" prints the ref wherever the place is, for a script that is to run with any:

    git push <remote> "$(git strand snapshot ref <name>)"

The snapshots that exist are not moved to a new place, and "create" and "remove" no longer find them.

Several people who push to one remote each take a place of their own, so that a name is one snapshot, and all of them below one place, so that one fetch brings the snapshots of all:

    git config strand.snapshotPrefix refs/strand/snapshots/<person>
    git fetch <remote> 'refs/strand/snapshots/*:refs/strand/snapshots/*'

Then nobody makes snapshots in refs/strand/snapshots itself. git has either a ref or refs below it under one name: of a snapshot there with the name of a person, and the snapshots of that person, the remote refuses whichever is pushed second. A place right below refs/, as refs/<person>, has git read "<person>/<name>" as the snapshot <name>, and no longer as a branch of that name or as the branch <name> of a remote <person>.

The place has to be below refs/ and outside of the refs that git, GitHub and GitLab keep for themselves. Those of git are refs/heads, refs/tags, refs/remotes, refs/stash, refs/notes, refs/replace, refs/original, refs/prefetch, refs/bundles, refs/namespaces and refs/git-p4-tmp, and refs/bisect, refs/worktree and refs/rewritten, which each worktree has for itself. That of GitHub is refs/pull, and those of GitLab are refs/merge-requests, refs/keep-around, refs/environments, refs/pipelines, refs/tmp and refs/workloads.

A name has parts separated by '/', which start with a letter or a digit and have only letters, digits, '.', '_' and '-'.`,
		Commands: []*cli.Command{
			snapshotCreateCommand(),
			snapshotRefCommand(),
			snapshotRemoveCommand(),
		},
	}
}

func snapshotCreateCommand() *cli.Command {
	return &cli.Command{
		Name:      "create",
		Usage:     "make a commit of the working tree and a ref for it",
		ArgsUsage: "<name>",
		Description: `Makes a commit of the working tree on top of HEAD, and the ref of the snapshot <name> for it, which is refs/strand/snapshots/<name> unless strand.snapshotPrefix names another place. The commit has what "git add --all" would add: the changes, staged or not, and the untracked files, but no file that git ignores and no change to one that is marked skip-worktree or assume-unchanged. It is made in the user's name and signed if commit.gpgSign says so, as "git commit" makes one, but the hooks pre-commit, prepare-commit-msg, commit-msg and post-commit do not run. Those that git runs for a change of any index or ref, post-index-change and reference-transaction, do. If the working tree has nothing that HEAD lacks, the snapshot is HEAD itself.

During a merge that is not committed yet, the commit is that merge: its parents are HEAD and what is being merged. The merge stays in progress.

The id of the commit is printed on standard output and everything else on standard error, which lists what the commit has that HEAD lacks:

    commit=$(git strand snapshot create fix-login)

A long list is cut short, with the number of paths that are left out.

Asked again for a snapshot that exists, the command prints the same commit if the working tree, HEAD, the merge in progress and the message are the same. Otherwise it fails and leaves the snapshot as it is.

A commit records a submodule as the commit that the submodule is at. So the command fails if a submodule has changes of its own, and if the working tree has a git repository that .gitmodules does not declare. A submodule that is not checked out is recorded as the index records it. The command also fails while a path is unmerged.

Whoever checks the snapshot out has to fetch the commits of its submodules. The command warns if the snapshot moves a submodule to a commit that none of its remote-tracking branches reaches. git looks as well when the snapshot is pushed, in the submodules of the working tree that the push is run in, and refuses the push if it finds such a commit:

    git push --recurse-submodules=check origin "$(git strand snapshot ref <name>)"`,
		Flags: []cli.Flag{
			&cli.StringFlag{Name: flagMessage, Aliases: []string{"m"}, Usage: "use `message` as the message of the commit instead of \"Snapshot <name>\""},
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			args := cmd.Args().Slice()
			if len(args) == 0 {
				return newUsageError(cmd, errors.New("missing <name>"))
			}
			if len(args) > 1 {
				return newUsageError(cmd, fmt.Errorf("unexpected argument '%s'", args[1]))
			}
			if err := snapshot.CheckName(args[0]); err != nil {
				return newUsageError(cmd, err)
			}
			o := snapshot.CreateOptions{Name: args[0], Message: cmd.String(flagMessage)}
			commit, err := snapshot.Create(ctx, gitFrom(ctx), o, cmd.Root().ErrWriter)
			if err != nil {
				return err
			}
			_, err = fmt.Fprintln(cmd.Root().Writer, commit)
			return err
		},
	}
}

func snapshotRefCommand() *cli.Command {
	return &cli.Command{
		Name:      "ref",
		Usage:     "print the ref of a snapshot",
		ArgsUsage: "<name>",
		Description: `Prints the ref of the snapshot <name> on standard output: refs/strand/snapshots/<name>, or <name> below the place that strand.snapshotPrefix names.

Where the refs are depends on the configuration of each repository, so a script that is given a name asks for the ref, and gives it to git:

    ref=$(git strand snapshot ref exp-a/1)
    git push origin "$ref"                publishes the snapshot
    git fetch origin "$ref:$ref"          brings it to another repository, under the same ref
    git push origin --delete "$ref"       takes it back
    git update-ref "$ref" <commit>        brings back a snapshot that was removed
    git show-ref --verify "$ref"          says whether the snapshot is here, and which commit it is

The command does not look whether there is such a snapshot: as above, the ref is also what brings one here, or back. It fails, and prints no ref, if <name> is no name of a snapshot, or if strand.snapshotPrefix names no place for snapshots.`,
		Action: func(ctx context.Context, cmd *cli.Command) error {
			args := cmd.Args().Slice()
			if len(args) == 0 {
				return newUsageError(cmd, errors.New("missing <name>"))
			}
			if len(args) > 1 {
				return newUsageError(cmd, fmt.Errorf("unexpected argument '%s'", args[1]))
			}
			if err := snapshot.CheckName(args[0]); err != nil {
				return newUsageError(cmd, err)
			}
			ref, err := snapshot.Ref(ctx, gitFrom(ctx), args[0])
			if err != nil {
				return err
			}
			_, err = fmt.Fprintln(cmd.Root().Writer, ref)
			return err
		},
	}
}

func snapshotRemoveCommand() *cli.Command {
	return &cli.Command{
		Name:      "remove",
		Usage:     "remove the refs of snapshots",
		ArgsUsage: "<name>...",
		Description: `Removes the ref of each snapshot <name>, and says on standard error which ref and which commit it was. If one of them does not exist, none is removed.

The command does not look whether a snapshot was merged: one that was not is what an experiment that failed leaves behind. git prunes a commit that nothing names, but not at once. Until then the id brings the snapshot back:

    git update-ref "$(git strand snapshot ref <name>)" <commit>

A snapshot that was pushed stays on the remote until it is removed there as well.`,
		Action: func(ctx context.Context, cmd *cli.Command) error {
			args := cmd.Args().Slice()
			if len(args) == 0 {
				return newUsageError(cmd, errors.New("missing <name>"))
			}
			for _, name := range args {
				if err := snapshot.CheckName(name); err != nil {
					return newUsageError(cmd, err)
				}
			}
			return snapshot.Remove(ctx, gitFrom(ctx), args, cmd.Root().ErrWriter)
		},
	}
}
