# Contributing

Bug reports and pull requests are welcome on [GitHub](https://github.com/kencyke/git-strand). For a new command or a larger change, open an issue first, so the design can be agreed before the code is written. [What belongs in git-strand](#what-belongs-in-git-strand) says which commands are taken.

Report a security problem privately, as [SECURITY.md](SECURITY.md) describes.

Contributions are licensed under the [MIT License](LICENSE), like the rest of the project.

## What belongs in git-strand

git-strand is for running multiple sessions of a coding agent in one repository at once. It is not a collection of git commands that are convenient in general.

A command belongs here if this way of working needs it and git leaves it to the caller. The commands are kept few: a shorter spelling of something git already does is not taken.

Work that is lost is worse than one more command, though. Where git can do something, but loses or moves work without a word if an option is left out, if two people do it at once, or if a clone is configured in another way, a command here does it and deals with the danger itself. The caller is not left with a recipe to follow with care. What git refuses by itself needs no such command.

The commands are for people and agents that know git. Each does one thing, and larger tasks are put together from them and from git's own commands, as [docs/usage.md](docs/usage.md) shows. What a command is given goes to git as it is, and git says what it does not take.

## Making a change

1. Open the repository in its devcontainer, or install Go, git and golangci-lint in the versions `.devcontainer/devcontainer.json` names.
2. Make the change. [Layout](#layout) says where the code goes, and [Adding a command](#adding-a-command) lists the steps for a new command.
3. Add or update tests with the change: unit tests next to the code, and a scenario in `testdata/script` for anything a user can see.
4. Run `make fmt`, then `make check`. CI runs the same checks on Linux, and a pull request is merged only when they pass. The macOS jobs are switched off for now, so say in the pull request if a change may behave differently there.

## git versions

git-strand needs git 2.36 or later. `git strand worktree` reads the worktrees with `git worktree list --porcelain -z`, which an older git does not have.

CI and the devcontainer each run the tests with one git, a recent one. On 2026-12-30 the tests also ran with three older ones, each built from its source:

| git | Result of `go test ./...` |
|---|---|
| 2.56.1, of the devcontainer | all tests pass |
| 2.43.0 | all pass but those of the two differences below |
| 2.39.5 | all pass but those of the first difference |
| 2.34.1 | the tests of `worktree` fail, as each command of it does; those of `snapshot` and `record` pass but those of the two differences |

What an older git does in another way:

- A symbolic ref that names no ref can be where a snapshot goes. git 2.56.1 refuses to make a ref there. With 2.43.0 and 2.39.5, `snapshot create` puts the snapshot in its place, and with all three older ones `snapshot fetch` does. With each of the four, no branch is made, moved or removed through a symbolic ref. `TestFetchGetsAllButWhatGitDoesNotMake` and `TestScript/snapshot` fail for it.
- git 2.43.0 and 2.34.1 do not know `GIT_NO_LAZY_FETCH`. In a partial clone, `record list` then fetches each commit that it asks about. `TestListFetchesNoCommitInAPartialClone` and `TestScript/people` fail for it.

To run the tests with another git, put it first on `PATH`: `PATH=<prefix>/bin:$PATH go test ./...`. Add a row above when you do.

## Make targets

| Command | Does |
|---|---|
| `make build` | builds `build/bin/git-strand` |
| `make check` | lint of the code and of the workflows, tests with the race detector, govulncheck |
| `make fmt` | formats the code |
| `make notices` | writes `THIRD_PARTY_NOTICES` anew, after a change of the modules in `go.mod` |
| `make snapshot` | builds the release archives into `dist/` without publishing |
| `make snapshot-test` | installs from `dist/` with `scripts/install.sh` and checks the result |

## Layout

| Path | Holds |
|---|---|
| `main.go` | the entry point |
| `internal/cli` | the command line: one file per command, which only reads flags and arguments |
| `internal/worktree` | what `git strand worktree` does |
| `internal/snapshot` | what `git strand snapshot` does |
| `internal/record` | what `git strand record` does |
| `internal/git` | running git and splitting its machine-readable output |
| `internal/proc` | starting processes; the only package that imports `os/exec` |
| `internal/manpage` | rendering the manual page from the command definitions |
| `internal/completion` | the parts of the completion scripts that make `git strand <TAB>` work |
| `internal/testutil/gittest` | git repositories for tests, isolated from the machine's configuration |
| `testdata/script` | end-to-end tests that run `git strand ...` through git |
| `docs/usage.md` | the situations the commands are made for, with examples |

golangci-lint enforces two import rules: only `internal/proc` imports `os/exec`, and only `internal/cli` and `internal/manpage` import the command-line library.

## Adding a command

1. Put what the command does in its own package under `internal/`. It takes a `git.Git` and plain values, not the command-line library's types.
2. Add `internal/cli/cmd_<name>.go` with the command definition, and list it in `New` in `internal/cli/root.go`. Its action gets the `git.Git` from `gitFrom(ctx)`, which is what makes `--verbose` apply.
3. Write `Usage`, `ArgsUsage` and `Description` in the definition. `-h` and the manual page are both generated from them. A command without `ArgsUsage` rejects arguments.
4. Run `go test ./internal/cli -update` and review the diff of `internal/cli/testdata/git-strand.1`, the manual page as users get it.
5. Add a scenario in `testdata/script`.
6. Add a section to `docs/usage.md` if there is a situation worth showing. The options and the exact rules stay in `Description`, not there.

Command and flag definitions must be the same on every operating system: the manual page in the release archives is generated once, on the build host.

## Releasing

Pushing a tag that starts with `v` runs `.github/workflows/release.yml`. Its `build` job builds the archives with goreleaser into a draft GitHub release. Its `publish` job, which runs no code of the project, attests which commit each archive was built from and then publishes the release. A tag with a pre-release part, such as `v1.2.3-rc.1`, is published as a pre-release.

GitHub writes the release notes: a list of the pull requests merged since the tag before, by their titles. So the title of a pull request says what changes for a user. If something was merged after a release candidate, the list of the release starts at the candidate and leaves out what came before it. The notes can be edited after the release is published; its files and its tag cannot be changed.

The release stays a draft until the attestation exists. If `publish` fails, run that job again: it uses the draft as it is, and fails if the `checksums.txt` there is not the one that `build` of the same run made. Running `build` again replaces the draft. [SECURITY.md](SECURITY.md#checking-a-download) says how to check a download against the attestation.
