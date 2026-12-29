#!/bin/sh
# Prints THIRD_PARTY_NOTICES: the licenses of what is linked into git-strand,
# which a release archive carries next to the binary. The modules are those
# that "go list" finds for the systems a release is built for, and the texts
# are those in the module cache and in the Go toolchain.
#
# Usage: scripts/third-party-notices.sh > THIRD_PARTY_NOTICES
set -eu

cd "$(dirname "$0")/.."

# One file of a module or of Go, under a line that names it.
print_file() {
    printf '\n--- %s ---\n\n' "$1"
    cat "$2"
}

cat <<'HEAD'
git-strand is distributed with code of the projects below linked into its
binary. Each comes under its own license, which follows its name.
HEAD

printf '\n================================================================================\nThe Go standard library and runtime\n================================================================================\n'
goroot="$(go env GOROOT)"
print_file LICENSE "${goroot}/LICENSE"
print_file PATENTS "${goroot}/PATENTS"

# In a variable first: a "go list" that fails ends the script here, and not
# with a list that is short.
modules="$(for os in darwin linux; do
    GOOS="${os}" go list -deps -f '{{with .Module}}{{if not .Main}}{{.Path}} {{.Version}} {{.Dir}}{{end}}{{end}}' .
done)"

printf '%s\n' "${modules}" | LC_ALL=C sort -u | while read -r path version dir; do
    printf '\n================================================================================\n%s %s\n================================================================================\n' "${path}" "${version}"
    found=no
    for file in "${dir}"/LICENSE* "${dir}"/COPYING* "${dir}"/NOTICE* "${dir}"/PATENTS*; do
        [ -f "${file}" ] || continue
        print_file "${file##*/}" "${file}"
        found=yes
    done
    if [ "${found}" = no ]; then
        echo "no license file in ${path} ${version}" >&2
        exit 1
    fi
done
