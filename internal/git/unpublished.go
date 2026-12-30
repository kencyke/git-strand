package git

import (
	"context"
	"slices"
	"strings"
)

// UnpublishedTips looks at the commits that the rev-list arguments revisions
// reach and that no remote-tracking branch of the repository reaches: the
// commits that "git push --recurse-submodules=check" takes as not pushed. It
// returns those of them that none of the others was made on. Whatever keeps
// these keeps them all.
//
// Only the repository is looked at. A remote can have such a commit all the
// same, under a tag for one: git does not record where a tag came from.
func (g Git) UnpublishedTips(ctx context.Context, revisions ...string) ([]string, error) {
	// A revision that names nothing, as HEAD on an unborn branch, is left out.
	args := append([]string{"rev-list", "--parents", "--ignore-missing"}, revisions...)
	// A partial clone would fetch the commits that it lacks.
	// "--" ends the revisions: git would not tell HEAD from a file of that name.
	out, err := g.WithEnv(noLazyFetch).Output(ctx, append(args, "--not", "--remotes", "--")...)
	if err != nil || out == "" {
		return nil, err
	}
	var ids []string
	hasChild := make(map[string]bool)
	for line := range strings.SplitSeq(out, "\n") {
		// "<id> <parent>..."
		id, parents, _ := strings.Cut(line, " ")
		ids = append(ids, id)
		for parent := range strings.FieldsSeq(parents) {
			hasChild[parent] = true
		}
	}
	var tips []string
	for _, id := range ids {
		if !hasChild[id] {
			tips = append(tips, id)
		}
	}
	return tips, nil
}

// Unreached returns those of the commits ids, in their order, that the
// repository would not keep: the ones that it lacks, and the ones that it has
// without a ref or HEAD that reaches them.
//
// If git cannot tell, because the repository has one of the commits without
// the history below it, every commit that the repository has is returned.
func (g Git) Unreached(ctx context.Context, ids []string) ([]string, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	lines := func(ids []string) *strings.Reader { return strings.NewReader(strings.Join(ids, "\n") + "\n") }
	// A partial clone would fetch the objects that it is asked about.
	g = g.WithEnv(noLazyFetch)
	out, err := g.WithStdin(lines(ids)).Output(ctx, "cat-file", "--batch-check=%(objectname)")
	if err != nil {
		return nil, err
	}
	unreached := make(map[string]bool)
	for line := range strings.SplitSeq(out, "\n") {
		// "<id> missing"
		if id, missing := strings.CutSuffix(line, " missing"); missing {
			unreached[id] = true
		}
	}
	var present []string
	for _, id := range ids {
		if !unreached[id] {
			present = append(present, id)
		}
	}
	if len(present) > 0 {
		// One of ids is in the list if nothing reaches it.
		out, err := g.WithStdin(lines(present)).Output(ctx, "rev-list", "--stdin", "--not", "--all")
		switch {
		case err == nil:
			present = strings.Fields(out)
		case ctx.Err() != nil || !ExitedWith(err, 128):
			return nil, err
		}
		// With 128, git could not walk the history of one of them.
		for _, id := range present {
			unreached[id] = true
		}
	}
	var left []string
	for _, id := range ids {
		if unreached[id] {
			left = append(left, id)
		}
	}
	return left, nil
}

// UnreachedFrom returns those of the commits ids, in their order, that the
// repository has and that nothing of a remote reaches: none of tips, the
// objects that its refs are, and no remote-tracking branch of remote.
//
// Of the tips, the repository knows only those that it has. A commit that a
// ref of the remote reaches by way of one that was not fetched is returned as
// well. If git cannot tell, because a part of the history is not here, none
// is returned.
func (g Git) UnreachedFrom(ctx context.Context, ids, tips []string, remote string) ([]string, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	// A partial clone would fetch the objects that it is asked about.
	g = g.WithEnv(noLazyFetch)
	asked := strings.Join(slices.Concat(ids, tips), "\n") + "\n"
	out, err := g.WithStdin(strings.NewReader(asked)).Output(ctx, "cat-file", "--batch-check=%(objectname) %(objecttype)")
	if err != nil {
		return nil, err
	}
	var revisions strings.Builder
	present := make(map[string]bool)
	for i, line := range strings.Split(out, "\n") {
		// "<id> <type>", or "<id> missing"
		id, kind, _ := strings.Cut(line, " ")
		switch {
		case i < len(ids) && kind == "commit":
			present[id] = true
			revisions.WriteString(id + "\n")
		case i >= len(ids) && (kind == "commit" || kind == "tag"):
			revisions.WriteString("^" + id + "\n")
		}
	}
	if len(present) == 0 {
		return nil, nil
	}
	out, err = g.WithStdin(strings.NewReader(revisions.String())).Output(ctx, "rev-list", "--stdin", "--not", "--remotes="+remote)
	if ExitedWith(err, 128) && ctx.Err() == nil {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	unreached := make(map[string]bool)
	for id := range strings.FieldsSeq(out) {
		unreached[id] = present[id]
	}
	return slices.DeleteFunc(slices.Clone(ids), func(id string) bool { return !unreached[id] }), nil
}

// HasCommit reports whether the repository has the commit id.
func (g Git) HasCommit(ctx context.Context, id string) (bool, error) {
	// A partial clone would fetch a commit that it lacks.
	_, err := g.WithEnv(noLazyFetch).Output(ctx, "rev-parse", "--verify", "--quiet", id+"^{commit}")
	if ExitedWith(err, 1) {
		return false, nil
	}
	return err == nil, err
}

// HasObjects reports whether the repository has all of the objects ids. A
// partial clone is not asked to fetch one that it lacks.
func (g Git) HasObjects(ctx context.Context, ids []string) (bool, error) {
	if len(ids) == 0 {
		return true, nil
	}
	out, err := g.WithEnv(noLazyFetch).WithStdin(strings.NewReader(strings.Join(ids, "\n")+"\n")).Output(ctx, "cat-file", "--batch-check=%(objecttype)")
	if err != nil {
		return false, err
	}
	// "<id> missing" for one that is not here.
	return !strings.Contains(out, " missing"), nil
}

// WithoutLazyFetch returns a Git that asks the repository alone. In a partial
// clone, git fetches an object that it is asked about and lacks from the
// remote; here it says that the object is missing, as in any other clone.
func (g Git) WithoutLazyFetch() Git {
	return g.WithEnv(noLazyFetch)
}

// noLazyFetch keeps git from fetching, in a partial clone, an object that the
// repository lacks.
const noLazyFetch = "GIT_NO_LAZY_FETCH=1"
