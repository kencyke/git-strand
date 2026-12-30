#!/bin/sh
# Checks what "make snapshot" built: the contents of the archives, and that
# scripts/install.sh installs a working git-strand from the one for this machine.
#
# Usage: scripts/test-install.sh [<directory with the archives>]   (default: dist)
set -eu

dist="$(cd "${1:-dist}" && pwd)"

work="$(mktemp -d)"
# $work is expanded when the trap runs: its value is never read as shell code.
trap 'rm -rf "$work"' EXIT

echo "== archive contents"
cat >"${work}/want" <<'LIST'
LICENSE
README.md
THIRD_PARTY_NOTICES
completions/git-strand.bash
completions/git-strand.fish
completions/git-strand.zsh
git-strand
man/man1/git-strand.1
LIST
for archive in "${dist}"/git-strand_*.tar.gz; do
    echo "${archive##*/}"
    # The list above is in the order of the C locale, whatever the user's is.
    tar -tzf "${archive}" | grep -v '/$' | LC_ALL=C sort >"${work}/got"
    diff "${work}/want" "${work}/got"
done

echo "== install.sh"
prefix="${work}/prefix"
GIT_STRAND_BASE_URL="file://${dist}" GIT_STRAND_PREFIX="${prefix}" sh "$(dirname "$0")/install.sh"

echo "== the installed git-strand"
PATH="${prefix}/bin:${PATH}"
export PATH
git strand --version
# git answers --help with "man git-strand"; man finds the page next to the binary's prefix.
# The width leaves room for the line: man pads a line that it has to break.
MANWIDTH=120 MANPAGER='cat' git strand --help | grep -F 'git-strand - git commands for coding agent sessions that work in parallel'
# The page names the same version as the binary.
version="$(git strand --version | cut -d ' ' -f 3)"
# The first line of the page is its title; roff writes a hyphen as "\-".
sed -n '1s/\\-/-/gp' "${prefix}/share/man/man1/git-strand.1" | grep -F -- "git-strand ${version}" >/dev/null \
    || { echo "the manual page does not carry version ${version}" >&2; exit 1; }
echo "ok"
