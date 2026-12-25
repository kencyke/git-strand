# Using git-drill

These are the situations the commands are made for. The manual page, which `git drill --help` opens, has every option and the exact rules, as does `-h` after a command, such as `git drill worktree add -h`.

## A second branch to work on, next to the first

`git worktree add` leaves the submodules of the new worktree unpopulated. `git drill worktree add` checks them out, recursively, and prints the path of the worktree:

```sh
cd "$(git drill worktree add fix-login)"   # branch fix-login, created from HEAD if it does not exist
```

The worktree is `.worktrees/fix-login` in the main working tree. Setup that is the project's own, such as installing dependencies, is left to the caller.

## Files that git ignores, in every new worktree

A new worktree has none of the files that git ignores, such as `.env`. `git drill worktree add` copies those that match a pattern in `.worktreeinclude`, a file in the syntax of `.gitignore` at the top of the working tree the command is run in:

```gitignore
.env
config/secrets.json
```

A file is copied only if git ignores it, so `.worktreeinclude` can be committed. Other tools that create worktrees read the same file.

## A look at a commit, without a branch

```sh
cd "$(git drill worktree add review origin/main --detach)"
```

## A worktree that is done with

```sh
git drill worktree remove fix-login
```

The branch is kept. If work would be lost with the worktree, such as changes that are not committed or commits of a submodule that no remote has, `remove` lists it and removes nothing. `--force` removes the worktree all the same.

## An experiment on work that is not committed

`git drill snapshot create` records the working tree as it is, with the changes that are not committed and the files that are not tracked, as a commit that a ref of its own names. The branch, `HEAD` and the index stay as they are, so the work goes on while the experiment runs:

```sh
commit=$(git drill snapshot create exp-a)   # refs/snapshots/exp-a
git push origin refs/snapshots/exp-a        # the experiment runs on $commit, fetched from origin
```

## The result of a snapshot, kept or dropped

Every worktree of the repository has the ref, and git does the rest:

| To | Run |
|---|---|
| take the snapshot into a branch | `git cherry-pick snapshots/exp-a`, or `git merge snapshots/exp-a` to take the commits below it as well |
| make it the commit of the branch it was made on | `git reset snapshots/exp-a` in that working tree, while nothing has changed there since |

Once the snapshot is taken, or if the experiment failed, remove it:

```sh
git drill snapshot remove exp-a
git push origin --delete refs/snapshots/exp-a
```

## Multiple sessions that work at once

Each session of a coding agent works in a worktree of its own:

```sh
cd "$(git drill worktree add exp-a)"
# ... edit ...
commit=$(git drill snapshot create exp-a)
git push origin refs/snapshots/exp-a          # the experiment runs on $commit, fetched from origin

# In the main working tree, if the experiment did well:
git cherry-pick snapshots/exp-a
git drill snapshot remove exp-a
git push origin --delete refs/snapshots/exp-a
git drill worktree remove --force exp-a       # there, the changes were never committed
```
