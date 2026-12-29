package git

import (
	"context"
	"errors"
	"strings"

	"github.com/kencyke/git-strand/internal/proc"
)

// RemoteRefs returns the refs that remote has, by their full names, with the
// object that each one is. With patterns, they are those that "git ls-remote"
// prints for them, which takes a pattern for the end of a name as well: the
// caller looks at the names.
func (g Git) RemoteRefs(ctx context.Context, remote string, patterns ...string) (map[string]string, error) {
	// "--" ends the options: a remote is a name or a URL, whatever it starts with.
	out, err := g.Output(ctx, append([]string{"ls-remote", "--refs", "--", remote}, patterns...)...)
	if err != nil {
		return nil, err
	}
	refs := make(map[string]string)
	for line := range strings.Lines(out) {
		// "<object>\t<ref>"
		if object, ref, ok := strings.Cut(strings.TrimSuffix(line, "\n"), "\t"); ok {
			refs[ref] = object
		}
	}
	return refs, nil
}

// FetchObjects fetches the refs of remote with all that they reach, and moves
// or removes no ref here, whatever the configuration says of the fetches of
// remote. What was fetched is for the caller to name with a ref.
//
// The submodules that are checked out are left alone. git would fetch the
// commits that these refs record of them, and fail as a whole for one that
// somebody has not pushed.
//
// It does not write FETCH_HEAD, which another fetch in the same working tree
// can write at any time. It shows the user nothing if it succeeds.
func (g Git) FetchObjects(ctx context.Context, remote string, refs ...string) error {
	_, err := g.WithStdin(strings.NewReader(strings.Join(refs, "\n")+"\n")).Output(ctx, "fetch", "--quiet",
		// Without it, the refs that remote.<name>.fetch has for these are updated.
		"--refmap=",
		"--no-prune", "--no-tags", "--no-write-fetch-head", "--no-recurse-submodules",
		"--stdin", "--", remote)
	return err
}

// PushRejection returns what the remote says of the ref that a "git push
// --porcelain", which failed with err, has not updated: that it has another
// commit there than this repository knows of, or that it takes no such push. It
// is empty if the push did not get that far, as to a remote that does not
// answer.
func PushRejection(err error) string {
	failed, ok := errors.AsType[*proc.Error](err)
	if !ok {
		return ""
	}
	for line := range strings.Lines(failed.Stdout) {
		// "!\t<from>:<to>\t<summary> (<reason>)"
		if fields := strings.Split(strings.TrimSuffix(line, "\n"), "\t"); len(fields) == 3 && fields[0] == "!" {
			return Printable(fields[2])
		}
	}
	return ""
}
