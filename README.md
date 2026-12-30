<div align="center">

# git-strand

*git commands for coding agent sessions that work in parallel*

[![CI](https://img.shields.io/github/actions/workflow/status/kencyke/git-strand/ci.yml?branch=main&style=flat-square&label=CI)](https://github.com/kencyke/git-strand/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/kencyke/git-strand?style=flat-square)](https://github.com/kencyke/git-strand/releases)
[![Go version](https://img.shields.io/github/go-mod/go-version/kencyke/git-strand?style=flat-square)](go.mod)
[![License](https://img.shields.io/badge/License-MIT-blue?style=flat-square)](LICENSE)

[Features](#features) • [Installation](#installation) • [Usage](#usage) • [Configuration](#configuration) • [Resources](#resources)

</div>

> [!IMPORTANT]
> git-strand is still in active development. Its commands, their options and output, and the format of what it stores in a repository are subject to breaking changes without notice.

git-strand is for running multiple sessions of a coding agent in one repository at once, each in a worktree of its own. `git strand worktree` gives a session a worktree that is ready to work in, `git strand snapshot` records what it made as a commit while its branch stays as it is, and `git strand record` writes down on that commit how it did. Choosing among the results and putting the good ones together is left to git.

## Features

- **Worktrees that are ready to work in.** `git worktree add` leaves the submodules of a new worktree unpopulated and gives it none of the files that git ignores, such as `.env`. `git strand worktree add` checks out the submodules, recursively, and copies the ignored files that `.worktreeinclude` lists.
- **Removal that does not lose work.** `git strand worktree remove` lists the changes, untracked files and commits that would go with the worktree, and removes nothing. `--force` removes it all the same.
- **Snapshots that leave the branch alone.** `git strand snapshot create` records the working tree, with the changes that are not committed and the files that are not tracked, as a commit under a ref that you name, as `refs/strand/snapshots/fix-login`. The branch, `HEAD` and the index stay as they are, and hooks such as `pre-commit` and `commit-msg` do not run.
- **Records on the commits they are about.** `git strand record add` writes what is known of a commit only after it is made, as the result of an experiment, as a JSON record into a note of that commit, and only if the record is what its schema says. Every record is added with a JSON Schema of yours, a file of that commit in JSON or YAML, so what `git strand record list` prints has been checked. Sessions that add records at once lose none of them. `git strand record list` prints the records of all commits as JSON Lines, one JSON object on each line, for `jq` or a database.
- **Results that everybody has.** `git strand snapshot push` and `git strand record push` publish to any git remote, and `fetch` gets what others have published. No snapshot is moved and no record is lost, however many people and sessions push at once.
- **git for everything else.** A snapshot is a commit with a ref, so `git log`, `git merge`, `git cherry-pick` and `git notes` work on it as on any other.
- **Made to be scripted.** A command prints its result, a path or a commit id, on standard output and everything else on standard error. `--verbose` prints each git command before it runs.
- **A single binary.** It comes with a manual page and completions for bash, zsh and fish.

## Installation

```sh
curl --proto '=https' --tlsv1.2 -fsSL https://raw.githubusercontent.com/kencyke/git-strand/main/scripts/install.sh | sh
```

This installs the binary, the manual page and the shell completions under `~/.local`, for Linux and macOS on amd64 and arm64. The download is checked against the release's `checksums.txt`.

| Variable | Meaning | Default |
|---|---|---|
| `GIT_STRAND_PREFIX` | directory to install under | `~/.local` |
| `GIT_STRAND_VERSION` | release to install, such as `v1.2.3` | the latest release |

Once `git-strand` is on `PATH`, git runs it as `git strand`. It needs git 2.36 or later; [CONTRIBUTING.md](CONTRIBUTING.md#git-versions) lists the versions that the tests ran with.

<details>
<summary>Install from a release archive by hand</summary>

The same files are in the `git-strand_<os>_<arch>.tar.gz` archives on the [releases page](https://github.com/kencyke/git-strand/releases):

| In the archive | Goes to |
|---|---|
| `git-strand` | `<prefix>/bin/git-strand` |
| `man/man1/git-strand.1` | `<prefix>/share/man/man1/git-strand.1` |
| `completions/git-strand.bash` | `<prefix>/share/bash-completion/completions/git-strand` |
| `completions/git-strand.zsh` | a directory in `$fpath`, as `_git-strand` |
| `completions/git-strand.fish` | `<prefix>/share/fish/vendor_completions.d/git-strand.fish` |

</details>

<details>
<summary>Install with Go</summary>

`go install github.com/kencyke/git-strand@latest` installs the binary alone. It can print the other files itself:

```sh
mkdir -p ~/.local/share/man/man1
git strand man > ~/.local/share/man/man1/git-strand.1
git strand completion bash   # or zsh, fish; `git strand completion -h` says where each goes
```

</details>

> [!NOTE]
> `git strand --help` is answered by git itself, which runs `man git-strand`, so it reports `No manual entry for git-strand` until the manual page is installed. Completion of `git strand <TAB>` builds on git's own completion for the shell, so that has to be set up as well.

## Usage

| Command | Does |
|---|---|
| `git strand worktree add <name> [<commit-ish>]` | creates a worktree with its submodules and the ignored files it needs |
| `git strand worktree path <name>` | prints the path of a worktree |
| `git strand worktree remove <name>` | removes a worktree unless work would be lost with it |
| `git strand snapshot create <ref>` | makes a commit of the working tree and the ref for it |
| `git strand snapshot remove <ref>...` | removes the refs of snapshots |
| `git strand snapshot push <remote> <ref>...` | publishes snapshots to a remote, and moves none there |
| `git strand snapshot fetch <remote> <ref>...` | gets the snapshots of a remote, and leaves those here alone |
| `git strand record add --schema <path> <commit-ish> <json>` | adds a record to the records of a commit |
| `git strand record list [--stdin] [<commit-ish>...]` | prints the records of all commits, or of those named, as JSON Lines |
| `git strand record remove <commit-ish> <id>` | takes a record out of the records of a commit, by its id |
| `git strand record push <remote>` | publishes the records to a remote, together with those that it has |
| `git strand record fetch <remote>` | gets the records of a remote, together with those that are here |
| `git strand completion bash\|zsh\|fish` | prints a shell completion script |
| `git strand man` | prints the manual page |

`-h` after a command, such as `git strand worktree add -h`, prints its options.

[docs/usage.md](docs/usage.md) shows the situations the commands are made for, with examples: a worktree for a session, a snapshot of work that is not committed, and multiple sessions that try something at once.

## Configuration

| Name | Meaning | Default |
|---|---|---|
| `strand.worktreeDir` | git configuration variable: the directory that holds the worktrees. A relative value is relative to the main working tree. | `.worktrees` |
| `.worktreeinclude` | file at the top of the working tree, in the syntax of `.gitignore`: the ignored files that `git strand worktree add` copies into a new worktree | nothing is copied |

[docs/usage.md](docs/usage.md) says why to move the worktrees out of the main working tree and shows a `.worktreeinclude`. The manual page has the rules for both.

## Resources

- The manual page has every option and the exact rules. `git strand --help` opens it, and `git strand man` prints it.
- [CONTRIBUTING.md](CONTRIBUTING.md) describes how to build and test git-strand, how the code is laid out and how a release is made.
- [SECURITY.md](SECURITY.md) says how to report a vulnerability and how to check a download.
