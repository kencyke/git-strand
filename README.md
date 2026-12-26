# git-strand

git commands for running multiple sessions of a coding agent in one repository at once. `git strand worktree` gives each session a worktree that is ready to work in, and `git strand snapshot` records what it made as a commit while its branch stays as it is.

git-strand is a single binary. Once it is on `PATH`, git runs it as `git strand`. [docs/usage.md](docs/usage.md) shows the situations the commands are made for. The manual page has every option, as does `-h` after a command, such as `git strand worktree add -h`.

## Install

```sh
curl --proto '=https' --tlsv1.2 -fsSL https://raw.githubusercontent.com/kencyke/git-strand/main/scripts/install.sh | sh
```

This installs the binary, the manual page and the shell completions under `~/.local`, for Linux and macOS on amd64 and arm64. The download is checked against the release's `checksums.txt`.

| Variable | Meaning | Default |
|---|---|---|
| `GIT_STRAND_PREFIX` | directory to install under | `~/.local` |
| `GIT_STRAND_VERSION` | release to install, such as `v1.2.3` | the latest release |

The same files are in the `git-strand_<os>_<arch>.tar.gz` archives on the [releases page](https://github.com/kencyke/git-strand/releases), to place by hand:

| In the archive | Goes to |
|---|---|
| `git-strand` | `<prefix>/bin/git-strand` |
| `man/man1/git-strand.1` | `<prefix>/share/man/man1/git-strand.1` |
| `completions/git-strand.bash` | `<prefix>/share/bash-completion/completions/git-strand` |
| `completions/git-strand.zsh` | a directory in `$fpath`, as `_git-strand` |
| `completions/git-strand.fish` | `<prefix>/share/fish/vendor_completions.d/git-strand.fish` |

With Go, `go install github.com/kencyke/git-strand@latest` installs the binary alone. It can print the other files itself:

```sh
mkdir -p ~/.local/share/man/man1
git strand man > ~/.local/share/man/man1/git-strand.1
git strand completion bash   # or zsh, fish; `git strand completion -h` says where each goes
```

`git strand --help` is answered by git itself, which runs `man git-strand`, so it reports `No manual entry for git-strand` until the manual page is installed. Completion of `git strand <TAB>` builds on git's own completion for the shell, so that has to be set up as well.

## Contributing

[CONTRIBUTING.md](CONTRIBUTING.md) describes how to build and test git-strand, how the code is laid out and how a release is made. To report a vulnerability, see [SECURITY.md](SECURITY.md).

## License

[MIT](LICENSE)
