#compdef git-strand

# Completes "git-strand ..." and "git strand ...".
#
# For "git strand ...", zsh's git completion looks for a function named
# _git-<command> and calls it with the command line from "strand" onwards.
_git-strand() {
  local -a request candidates
  request=("${(@)words[1,CURRENT-1]}")
  if [[ "${request[1]}" == strand ]]; then
    request[1]=git-strand
  fi
  # git-strand lists flags only when the word being completed starts with a dash.
  if [[ "${words[CURRENT]}" == -* ]]; then
    request+=("${words[CURRENT]}")
  fi
  candidates=("${(@f)$("${request[@]}" --generate-shell-completion 2>/dev/null)}")
  if [[ -n "${candidates[1]}" ]]; then
    _describe 'values' candidates
  else
    _files
  fi
}

compdef _git-strand git-strand

# When this file is loaded from $fpath, zsh runs it as the body of _git-strand
# on first use; having defined the real function above, run it. When the file
# is sourced instead, there is nothing to complete yet.
if [[ "${funcstack[1]}" == _git-strand ]]; then
  _git-strand
fi
