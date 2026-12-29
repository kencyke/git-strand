package git

import (
	"context"
	"strings"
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
// It does not write FETCH_HEAD, which another fetch in the same working tree
// can write at any time. It shows the user nothing if it succeeds.
func (g Git) FetchObjects(ctx context.Context, remote string, refs ...string) error {
	_, err := g.WithStdin(strings.NewReader(strings.Join(refs, "\n")+"\n")).Output(ctx, "fetch", "--quiet",
		// Without it, the refs that remote.<name>.fetch has for these are updated.
		"--refmap=",
		"--no-prune", "--no-tags", "--no-write-fetch-head",
		"--stdin", "--", remote)
	return err
}
