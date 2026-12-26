package git

import (
	"context"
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

// noLazyFetch keeps git from fetching, in a partial clone, an object that the
// repository lacks.
const noLazyFetch = "GIT_NO_LAZY_FETCH=1"
