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

No command here moves a snapshot once it is made, in this repository or on a remote. "git strand snapshot push" publishes one, and "git strand snapshot fetch" gets those of others. git does the rest: "git push <remote> --delete <ref>" takes a snapshot back, and "git for-each-ref refs/strand/snapshots" lists those below refs/strand/snapshots.

Where a snapshot is is yours to say, with each ref. No setting says it, and no name stands for a ref: the same words name the same snapshot to every command, here and to git, in every repository. The examples have the snapshots below refs/strand/snapshots. Several people who push to one remote each take a place of their own below it, as refs/strand/snapshots/<person>/exp-a/1, so that no two of them make the same ref, and one command gets the snapshots of all:

    git strand snapshot fetch <remote> 'refs/strand/snapshots/*'

A ref that was pushed is not used again: whoever has fetched the snapshot keeps the commit that it was. Take another ref, as with the next number.

A ref has two or more parts below refs/, separated by '/', which start with a letter or a digit and have only letters, digits, '.', '_' and '-'.

A ref is outside of the refs that git, the hosts and DVC keep for themselves: no command here takes one there. Those of git are refs/heads, refs/tags, refs/remotes, refs/stash, refs/notes, refs/replace, refs/original, refs/prefetch, refs/bundles, refs/namespaces and refs/git-p4-tmp, and refs/bisect, refs/worktree and refs/rewritten, which each worktree has for itself. That of GitHub is refs/pull, those of GitLab are refs/merge-requests, refs/keep-around, refs/environments, refs/pipelines, refs/tmp and refs/workloads, and that of DVC is refs/exps. A push to refs/for opens a change in Gerrit, or a pull request in Gitea and Forgejo, with all that the snapshot has. refs/changes and refs/meta are refs of Gerrit, and refs/pull-requests is where Bitbucket has the pull requests.

git has either a ref or refs below it under one name. With a snapshot refs/strand/snapshots/alice/exp-a/1, there is none at refs/strand/snapshots/alice, and a remote refuses whichever of the two is pushed second. A snapshot with one part before its name, as refs/alice/main, has git read "alice/main" as this snapshot, and no longer as a branch of that name or as the branch main of a remote alice.`,
		Commands: []*cli.Command{
			snapshotCreateCommand(),
			snapshotRemoveCommand(),
			snapshotPushCommand(),
			snapshotFetchCommand(),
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

Whoever checks the snapshot out has to fetch the commits of its submodules. The command warns if the snapshot moves a submodule to a commit that none of its remote-tracking branches reaches. "git strand snapshot push" has git look as well, in the submodules of the working tree that it is run in, and git refuses the push if it finds such a commit.

The command also warns if remote.<name>.fetch in the configuration writes the ref of the snapshot, as '+refs/strand/*:refs/strand/*' does, and fetch.prune or remote.<name>.prune is set: an ordinary "git fetch", also one that an editor runs by itself, then removes the snapshot until it is pushed.`,
		Flags: []cli.Flag{
			&cli.StringFlag{Name: flagMessage, Aliases: []string{"m"}, Usage: "use `message` as the message of the commit instead of \"Snapshot <ref>\"; it is not used, and the command says so, where the snapshot is HEAD itself"},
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
				return refUsage(cmd, err)
			}
			if _, err := fmt.Fprintln(cmd.Root().Writer, commit); err != nil {
				return err
			}
			warnings, err := snapshot.PruningRefspecs(ctx, gitFrom(ctx), o.Ref)
			if err != nil {
				return err
			}
			return warn(cmd, warnings)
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
			return refUsage(cmd, snapshot.Remove(ctx, gitFrom(ctx), args, cmd.Root().ErrWriter))
		},
	}
}

func snapshotPushCommand() *cli.Command {
	return &cli.Command{
		Name:      "push",
		Usage:     "publish snapshots to a remote, and move none there",
		ArgsUsage: "<remote> <ref>...",
		Description: `Pushes each snapshot to the ref of the same name on <remote>, which is a name or a URL, as git takes it:

    git strand snapshot push origin refs/strand/snapshots/alice/exp-a/1

The remote takes a snapshot only if it has no ref of that name. If it has the same commit there, there is nothing to do, and the command does not fail. If it has another commit, that one stays, and the command fails: take another ref. A plain "git push <remote> <ref>" would move the snapshot of somebody else to a commit that comes after it.

If a submodule of a snapshot is at a commit that was not pushed, as far as git can tell in the submodules of the working tree, git refuses the push.

The records of a snapshot are not pushed with it: "git strand record push" does that. Push the snapshot first, as nobody can list the records of a commit that they do not have.`,
		Action: func(ctx context.Context, cmd *cli.Command) error {
			remote, refs, err := remoteAndRefs(cmd, snapshot.CheckRef)
			if err != nil {
				return err
			}
			return refUsage(cmd, snapshot.Push(ctx, gitFrom(ctx), remote, refs))
		},
	}
}

func snapshotFetchCommand() *cli.Command {
	return &cli.Command{
		Name:      "fetch",
		Usage:     "get the snapshots of a remote, and leave those here alone",
		ArgsUsage: "<remote> <ref>...",
		Description: `Gets the snapshots at each <ref> from <remote>, which is a name or a URL, as git takes it, and makes the same refs here. A <ref> with /* at its end is all snapshots below that place. Keep it in quotes, as a shell reads a '*' as well:

    git strand snapshot fetch origin 'refs/strand/snapshots/*'

No ref that is here is moved or removed. A snapshot that the remote does not have stays, as one that is not pushed yet, whatever fetch.prune says: "git fetch" would remove it if that is set. The new snapshots are named on standard error. So is a <ref> with /* that the remote has no snapshot below, which is no failure: the remote can have none yet, and the <ref> can be mistaken.

A snapshot of the remote is left out if it is another commit here, or if git cannot make its ref next to those here: git has either a ref or refs below it under one name. So is one whose ref has a name that no command here takes, or that git does not make for another reason, as where the file system takes two names for one. The command gets all others, names each one that is left out with what is in its place, and exits with status 5. After any other failure, the status is another one, and snapshots can be missing that nothing names. So a script that goes on with what it got tells the two apart:

    git strand snapshot fetch origin 'refs/strand/snapshots/*' || [ $? -eq 5 ] || exit

Several sessions of a repository can fetch at once. The submodules that are checked out are not fetched with the snapshots: "git submodule update" does that in a worktree of one.`,
		Action: func(ctx context.Context, cmd *cli.Command) error {
			remote, refs, err := remoteAndRefs(cmd, snapshot.CheckPattern)
			if err != nil {
				return err
			}
			return refUsage(cmd, snapshot.Fetch(ctx, gitFrom(ctx), remote, refs, cmd.Root().ErrWriter))
		},
	}
}

// refUsage returns err as a mistake in the command line if it is a ref that
// no snapshot has: git refuses some names that the check before it lets
// through, as "a..b", and that is the same mistake.
func refUsage(cmd *cli.Command, err error) error {
	if _, invalid := errors.AsType[*snapshot.InvalidRefError](err); invalid {
		return newUsageError(cmd, err)
	}
	return err
}

// remoteAndRefs returns the arguments <remote> <ref>... of cmd. check reports
// why it takes no such ref.
func remoteAndRefs(cmd *cli.Command, check func(ref string) error) (remote string, refs []string, err error) {
	args := cmd.Args().Slice()
	switch len(args) {
	case 0:
		return "", nil, newUsageError(cmd, errors.New("missing <remote>"))
	case 1:
		return "", nil, newUsageError(cmd, errors.New("missing <ref>"))
	}
	for _, ref := range args[1:] {
		if err := check(ref); err != nil {
			return "", nil, newUsageError(cmd, err)
		}
	}
	return args[0], args[1:], nil
}
