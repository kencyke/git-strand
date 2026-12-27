# Using git-strand

These are the situations the commands are made for. The manual page, which `git strand --help` opens, has every option and the exact rules, as does `-h` after a command, such as `git strand worktree add -h`.

## A second branch to work on, next to the first

`git worktree add` leaves the submodules of the new worktree unpopulated. `git strand worktree add` checks them out, recursively, and prints the path of the worktree:

```sh
dir=$(git strand worktree add fix-login) && cd "$dir"   # branch fix-login, created from HEAD if it does not exist
```

If the command fails, it prints no path, and `cd ""` would stay in the current directory without an error. Hence the `&&`.

The worktree is `.worktrees/fix-login` in the main working tree, and `git strand worktree path fix-login` prints that path again. The submodules are cloned from their remotes, which takes the network. Setup that is the project's own, such as installing dependencies, is left to the caller.

`git clean -ffdx` in the main working tree deletes `.worktrees` with all the work in it. And a tool that looks in the directories above, as Node.js does for `node_modules`, finds what the main working tree has. To avoid both, keep the worktrees outside:

```sh
git config strand.worktreeDir ../my-repo.worktrees   # relative to the main working tree
```

## Files that git ignores, in every new worktree

A new worktree has none of the files that git ignores, such as `.env`. `git strand worktree add` copies those that match a pattern in `.worktreeinclude`, a file in the syntax of `.gitignore` at the top of the working tree the command is run in:

```gitignore
.env
config/secrets.json
```

A file is copied only if git ignores it, in this working tree and in the new worktree, so `.worktreeinclude` can be committed.

A directory that git ignores as a whole, such as `node_modules`, is one thing to git: `git status --ignored` lists its name and not what is in it. A pattern is tried on the directory and not on its files. So `.env` above does not copy `node_modules/some-package/.env`, and the pattern `node_modules` would copy all of the directory. Only a pattern with a path that starts with a name, such as `config/secrets.json` or `vendor/**/config.json`, leads into an ignored directory as into any other: it says where to look. A path that starts with a wildcard, such as `*/.env` or `**/some-package/.env`, does not. For any depth, name the directory at the top: `packages/**/.env`.

Claude Code reads the same file for the worktrees that it makes itself, and copies the same files, or more: as of Claude Code 2.1.358, it also follows two kinds of pattern into an ignored directory that git-strand does not. One is `**/vendor/config.json`, where the path after `**/` has the name of the directory. The other is `ven*/config.json`, where the first name has a wildcard in it. Write the name out from the top, `vendor/config.json`, for both tools.

## A look at a commit, without a branch

```sh
dir=$(git strand worktree add review origin/main --detach) && cd "$dir"
```

That is for a commit you trust. `add` fetches the submodules from the URLs that the `.gitmodules` of the commit names, and puts the files that `.worktreeinclude` names next to its code. For the commit of someone else, such as the branch of a pull request, `git worktree add` does neither, and `git strand worktree remove` removes the worktree as any other:

```sh
git fetch origin pull/123/head:pr-123           # a branch, so that a ref reaches the commits
git worktree add .worktrees/pr-123 pr-123       # in the main working tree
git strand worktree remove pr-123               # the branch stays
git branch -D pr-123                            # or "git strand worktree add pr-123" takes it, as one you trust
```

Without the branch, no ref reaches the commit of the worktree, and `remove` lists it as work that would be lost.

## A worktree that is done with

```sh
git strand worktree remove fix-login
```

The branch is kept. If work would be lost with the worktree, `remove` lists it and removes nothing. `--force` removes the worktree at once, whatever is in it.

```text
git-strand: removing the worktree /repo/.worktrees/fix-login would lose:
   M main.go
  commit 1a2b3c4... in vendor/lib, which only this worktree has: Fix the parser
To remove it all the same: git strand worktree remove --force fix-login
```

Each submodule of a worktree has a repository of its own, which goes with the worktree. To keep a commit of a submodule, push it, or give it a branch in the main working tree, from where `git strand worktree add` also takes it for a new worktree:

```sh
git -C vendor/lib fetch "$PWD/.worktrees/fix-login/vendor/lib" 1a2b3c4...:refs/heads/fix-parser
```

Files that git ignores are not listed, and go with the worktree. So write what is to stay, such as the output of a long run, somewhere else.

`remove` does not know whether a worktree is in use. A lock says so, and `remove` leaves a locked worktree alone. `git strand worktree add --lock` locks the worktree as it is made, and `git worktree lock` one that exists.

## Claude Code sessions in these worktrees

Claude Code makes a worktree for `claude --worktree <name>` and for a subagent that works in one of its own. It leaves the submodules unpopulated. With these hooks in `.claude/settings.json`, it asks git-strand for the worktree, and to remove it when the session ends:

```json
{
  "hooks": {
    "WorktreeCreate": [
      {
        "hooks": [
          {
            "type": "command",
            "command": "name=$(jq -r .name) && { git strand worktree path \"$name\" 2>/dev/null || git strand worktree add \"$name\"; }"
          }
        ]
      }
    ],
    "WorktreeRemove": [
      {
        "hooks": [
          {
            "type": "command",
            "command": "git strand worktree remove \"$(basename \"$(jq -r .worktree_path)\")\""
          }
        ]
      }
    ]
  }
}
```

The hooks need `jq`. Claude Code gives the first one a name and works in the directory whose path it prints. It runs the hook again for a name that has a worktree already, hence `path` before `add`.

What differs from the worktrees that Claude Code makes itself:

- The branch has the name of the worktree and starts at `HEAD`. Claude Code's own is `worktree-<name>` and starts at the default branch of the remote. For that start, the hook runs `git strand worktree add -b "$name" "$name" origin/HEAD`.
- A name with a `/`, which Claude Code takes, is no name of a worktree here. `add` refuses it, and Claude Code shows the message.
- With a hook, Claude Code does not read `.worktreeinclude`. `add` does, in the working tree that the hook runs in.
- git runs the filters that the configuration of the repository names, as for any `git worktree add`. Claude Code turns them off for its own worktrees.
- If `add` cannot finish a worktree, it keeps it and exits with status 4. Claude Code shows the message, which says how to go on. Do that, or remove the worktree, before the next session with that name: the hook would open the worktree as it is.
- When a session ends and the worktree is to go, `remove` leaves it alone if work would be lost with it, and the worktree stays. Run `git strand worktree remove` to see what that is. The branch stays in any case.
- Claude Code does not run the second hook for the worktree of a subagent. Remove it with `git strand worktree remove`; `git worktree list` has the names.

## An experiment on work that is not committed

`git strand snapshot create` records the working tree, with the changes that are not committed and the files that are not tracked, as a commit that a ref of its own names. The branch, `HEAD` and the index stay as they are, so the work goes on while the experiment runs:

```sh
commit=$(git strand snapshot create fix-login) &&                             # refs/strand/snapshots/fix-login
  git push --recurse-submodules=check origin refs/strand/snapshots/fix-login  # the experiment runs on $commit, fetched from origin
```

Files that git ignores are not in the snapshot. All others are, whatever their size, so have git ignore checkpoints and data.

A snapshot records a submodule as the commit that it is at, which the experiment has to fetch as well. With `--recurse-submodules=check`, git refuses the push if it finds that the commit was not pushed. `create` warns of it too, also where git cannot tell, as in a submodule without remote-tracking branches.

## The result of a snapshot, kept or dropped

Every worktree of the repository has the ref, and git does the rest:

| To | Run |
|---|---|
| take the snapshot into a branch | `git cherry-pick strand/snapshots/fix-login`, or `git merge strand/snapshots/fix-login` to take the commits below it as well |
| make it the commit of the branch it was made on | `git reset strand/snapshots/fix-login` in that working tree, while nothing has changed there since |
| list the snapshots | `git for-each-ref refs/strand/snapshots` |

A snapshot is the record of what was tried, also if it failed. Once that is not needed any more, remove it:

```sh
git strand snapshot remove fix-login
git push origin --delete refs/strand/snapshots/fix-login
```

## Multiple sessions that try something at once

Each session works in a worktree of its own. All of them start from the same commit, so that their results can be compared:

```sh
base=$(git rev-parse --verify main) || exit                    # the same for every session
dir=$(git strand worktree add exp-a "$base" --detach) || exit  # no branch, as the snapshots name the commits
cd "$dir" || exit

# Each iteration, under a name of its own:
# ... edit ...
commit=$(git strand snapshot create exp-a/1) || exit
git push --recurse-submodules=check origin refs/strand/snapshots/exp-a/1 || exit
git reset "$commit"                                            # the next snapshot has this one as its parent
# ... run the experiment on $commit ...
git notes --ref=strand/exp-a add -m 'loss 0.12' "$commit"       # the result, in the notes of this session
```

The result is a note on the commit, which every worktree of the repository has. Each session writes the notes of a ref of its own: when two sessions write the same one at once, git keeps the note of one of them and reports no error.

After the `git reset`, the worktree has no changes and a snapshot reaches its `HEAD`. So `remove` needs no `--force`, whether the experiment did well or not:

```sh
git strand worktree remove exp-a
```

To compare them and take the best one, in the main working tree:

```sh
git log --no-walk --notes='strand/*' --format='%h %s: %N' --glob=refs/strand/snapshots
git merge --ff-only strand/snapshots/exp-a/1
```

`main` is now the very commit that the experiment ran on. If `main` has moved on since, git refuses: nobody has tried the two together. Start the next round from the new `main`, or try the two together.

## Results of more than one session, tried together

A snapshot is a commit, so a worktree starts from one as from any other, and git puts a second one on top:

```sh
dir=$(git strand worktree add mix strand/snapshots/exp-b/2 --detach) && cd "$dir"
git merge strand/snapshots/exp-a/2             # or git cherry-pick, for the last iteration alone
commit=$(git strand snapshot create mix/1)     # the merge itself, as the working tree has nothing else
```

If `git merge` stops at a conflict, resolve it and `git add` the files. The snapshot is the merge then as well, and `git reset "$commit"` makes it the commit of the worktree.

From here it is an iteration like the others: push it, run the experiment on `$commit`, and take it with `git merge --ff-only` if it did better than both.
