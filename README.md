# git-drill

git commands for running multiple sessions of a coding agent in one repository at once. `git drill worktree` gives each session a worktree that is ready to work in, and `git drill snapshot` records what it made as a commit while its branch stays as it is.

git-drill is a single binary. Once it is on `PATH`, git runs it as `git drill`. [docs/usage.md](docs/usage.md) shows the situations the commands are made for. The manual page has every option, as does `-h` after a command, such as `git drill worktree add -h`.

## Install

```sh
curl --proto '=https' --tlsv1.2 -fsSL https://raw.githubusercontent.com/kencyke/git-drill/main/scripts/install.sh | sh
```

This installs the binary, the manual page and the shell completions under `~/.local`, for Linux and macOS on amd64 and arm64. The download is checked against the release's `checksums.txt`.

| Variable | Meaning | Default |
|---|---|---|
| `GIT_DRILL_PREFIX` | directory to install under | `~/.local` |
| `GIT_DRILL_VERSION` | release to install, such as `v1.2.3` | the latest release |

The same files are in the `git-drill_<os>_<arch>.tar.gz` archives on the [releases page](https://github.com/kencyke/git-drill/releases), to place by hand:

| In the archive | Goes to |
|---|---|
| `git-drill` | `<prefix>/bin/git-drill` |
| `man/man1/git-drill.1` | `<prefix>/share/man/man1/git-drill.1` |
| `completions/git-drill.bash` | `<prefix>/share/bash-completion/completions/git-drill` |
| `completions/git-drill.zsh` | a directory in `$fpath`, as `_git-drill` |
| `completions/git-drill.fish` | `<prefix>/share/fish/vendor_completions.d/git-drill.fish` |

With Go, `go install github.com/kencyke/git-drill@latest` installs the binary alone. It can print the other files itself:

```sh
mkdir -p ~/.local/share/man/man1
git drill man > ~/.local/share/man/man1/git-drill.1
git drill completion bash   # or zsh, fish; `git drill completion -h` says where each goes
```

`git drill --help` is answered by git itself, which runs `man git-drill`, so it reports `No manual entry for git-drill` until the manual page is installed. Completion of `git drill <TAB>` builds on git's own completion for the shell, so that has to be set up as well.

## Contributing

[CONTRIBUTING.md](CONTRIBUTING.md) describes how to build and test git-drill, how the code is laid out and how a release is made. To report a vulnerability, see [SECURITY.md](SECURITY.md).

## License

[MIT](LICENSE)
