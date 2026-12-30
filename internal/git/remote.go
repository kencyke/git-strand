package git

import (
	"context"
	"errors"
	"fmt"
	"slices"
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
// A partial clone gets what its filter lets through, and fetches the rest once
// it is read, one object at a time. With whole, it gets all at once.
//
// It does not write FETCH_HEAD, which another fetch in the same working tree
// can write at any time. It shows the user nothing if it succeeds.
func (g Git) FetchObjects(ctx context.Context, remote string, whole bool, refs ...string) error {
	args := []string{
		"fetch", "--quiet",
		// Without it, the refs that remote.<name>.fetch has for these are updated.
		"--refmap=",
		"--no-prune", "--no-tags", "--no-write-fetch-head", "--no-recurse-submodules",
	}
	if whole {
		args = append(args, "--no-filter")
	}
	_, err := g.WithStdin(strings.NewReader(strings.Join(refs, "\n")+"\n")).Output(ctx, append(args, "--stdin", "--", remote)...)
	return err
}

// WherePushed returns the place to read from to see what a push to remote
// meets. That is remote itself, or the URL that it has for pushes, if there is
// one and a push does not go to where a fetch comes from as well. With such a
// URL, remote can be two repositories, as somebody has it who pushes to a fork.
func (g Git) WherePushed(ctx context.Context, remote string) (string, error) {
	url, err := g.Output(ctx, "remote", "get-url", "--", remote)
	if ExitedWith(err, 2) || ExitedWith(err, 128) {
		return remote, nil // a URL or a path, and not the name of a remote
	} else if err != nil {
		return "", err
	}
	pushed, err := g.Output(ctx, "remote", "get-url", "--push", "--all", "--", remote)
	if err != nil {
		return "", err
	}
	urls := strings.Split(pushed, "\n")
	if slices.Contains(urls, url) {
		return remote, nil
	}
	return urls[0], nil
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

// FetchRefspec is a line remote.<name>.fetch of the configuration, which says
// what refs an ordinary "git fetch" from that remote writes.
type FetchRefspec struct {
	// Key is the name of the line, and Value what it says.
	Key, Value string
	// Forced says that the fetch replaces a ref here with one that does not
	// come after it.
	Forced bool
	// Prunes says that the fetch removes a ref here that the remote lacks.
	Prunes bool
}

func (r FetchRefspec) String() string {
	return fmt.Sprintf("%s is '%s'", Printable(r.Key), Printable(r.Value))
}

// FetchRefspecs returns those by which a "git fetch" writes ref here.
func (g Git) FetchRefspecs(ctx context.Context, ref string) ([]FetchRefspec, error) {
	entries, err := g.OutputZ(ctx, "config", "--null", "--get-regexp", `^remote\..*\.fetch$`)
	if ExitedWith(err, 1) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	var refspecs []FetchRefspec
	for _, entry := range entries {
		// "<key>\n<value>"
		key, value, _ := strings.Cut(entry, "\n")
		rest, forced := strings.CutPrefix(value, "+")
		from, to, _ := strings.Cut(rest, ":")
		part, ok := matches(to, ref)
		if !ok {
			continue
		}
		// "^<pattern>" leaves out the refs of the same remote that it matches.
		there := strings.Replace(from, "*", part, 1)
		if slices.ContainsFunc(entries, func(entry string) bool {
			pattern, ok := strings.CutPrefix(entry, key+"\n^")
			_, left := matches(pattern, there)
			return ok && left
		}) {
			continue
		}
		// The setting of the remote counts for more.
		remote := strings.TrimSuffix(strings.TrimPrefix(key, "remote."), ".fetch")
		prunes, err := g.boolean(ctx, "fetch.prune", "false")
		if err == nil {
			prunes, err = g.boolean(ctx, "remote."+remote+".prune", prunes)
		}
		// With a value that is no boolean, "git fetch" fails and prunes nothing.
		if err != nil && !ExitedWith(err, 128) {
			return nil, err
		}
		refspecs = append(refspecs, FetchRefspec{Key: key, Value: value, Forced: forced, Prunes: err == nil && prunes == "true"})
	}
	return refspecs, nil
}

// boolean returns the setting key as "true" or "false", or otherwise if there
// is none.
func (g Git) boolean(ctx context.Context, key, otherwise string) (string, error) {
	return g.Output(ctx, "config", "--type=bool", "--default", otherwise, "--get", key)
}

// matches reports whether pattern, one side of a refspec, is ref or has it
// with something in place of its '*', and returns what that is.
func matches(pattern, ref string) (part string, ok bool) {
	before, after, glob := strings.Cut(pattern, "*")
	if !glob {
		return "", pattern == ref
	}
	if rest, ok := strings.CutPrefix(ref, before); ok {
		return strings.CutSuffix(rest, after)
	}
	return "", false
}
