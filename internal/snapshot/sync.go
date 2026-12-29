package snapshot

import (
	"context"
	"fmt"
	"io"
	"iter"
	"maps"
	"slices"
	"strings"

	"github.com/kencyke/git-strand/internal/git"
	"github.com/kencyke/git-strand/internal/proc"
)

// Push publishes the snapshots at refs to remote. The remote takes each one
// only if it has no ref of that name, or has the same commit there: like
// Create, Push moves no snapshot.
//
// git looks at the submodules as well, and refuses the push if it finds that a
// commit of one was not pushed.
func Push(ctx context.Context, g git.Git, remote string, refs []string) error {
	args := []string{"push", "--recurse-submodules=check", "--no-follow-tags"}
	refspecs := make([]string, 0, len(refs))
	here := make(map[string]string, len(refs))
	for _, ref := range refs {
		if here[ref] != "" {
			continue
		}
		if err := checkRef(ctx, g, ref); err != nil {
			return err
		}
		commit, err := g.RefValue(ctx, ref)
		if err != nil {
			return err
		}
		if commit == "" {
			return fmt.Errorf("there is no snapshot %s", ref)
		}
		here[ref] = commit
		// With nothing after the colon, the remote takes the ref only if it
		// has none of that name.
		args = append(args, "--force-with-lease="+ref+":")
		refspecs = append(refspecs, ref+":"+ref)
	}
	args = append(args, "--", remote)
	failed := g.StdoutToStderr().Run(ctx, append(args, refspecs...)...)
	if failed == nil || ctx.Err() != nil {
		return failed
	}
	// git says "stale info" of a ref that the remote has already.
	there, err := g.RemoteRefs(ctx, remote, slices.Sorted(maps.Keys(here))...)
	if err != nil {
		return failed
	}
	var taken []string
	for _, ref := range slices.Sorted(maps.Keys(here)) {
		if at := there[ref]; at != "" && at != here[ref] {
			taken = append(taken, fmt.Sprintf("%s is %s there, and %s here", ref, at, here[ref]))
		}
	}
	if len(taken) == 0 {
		return failed
	}
	return fmt.Errorf("%s has another commit, and a snapshot is not moved; take another ref:\n  %s", git.Printable(remote), strings.Join(taken, "\n  "))
}

// patternEnd is what a pattern of Fetch ends in, for all refs below a place.
const patternEnd = "/*"

// CheckPattern reports why pattern names no snapshots to fetch: it is neither
// the ref of one, as CheckRef takes it, nor the beginning of such refs with
// "/*" after it.
func CheckPattern(pattern string) error {
	place, all := strings.CutSuffix(pattern, patternEnd)
	if !all {
		return CheckRef(pattern)
	}
	if CheckRef(place+"/x") != nil {
		return fmt.Errorf("invalid pattern '%s': it is the beginning of the refs of snapshots with /* after it, as 'refs/strand/snapshots/*', and is outside of refs/%s", pattern, strings.Join(takenRefs, ", refs/"))
	}
	return nil
}

// NotFetchedError reports the snapshots of a remote that Fetch has left out,
// as something else is in their place here. The others are fetched.
type NotFetchedError struct {
	Remote string
	// Reasons has a line for each snapshot.
	Reasons []string
	// InPlace are the refs here that are in the place of one.
	InPlace []string
}

func (e *NotFetchedError) Error() string {
	return fmt.Sprintf("these snapshots of %s are not fetched, as a snapshot here is not moved:\n  %s", git.Printable(e.Remote), strings.Join(e.Reasons, "\n  "))
}

// Fetch gets the snapshots of remote that patterns name, as CheckPattern takes
// them, and makes the same refs for them here. It names those that are new in
// messages.
//
// It moves and removes no ref, whatever the configuration says of a fetch: a
// snapshot that the remote does not have, as one that is not pushed yet, stays,
// and so does one that is another commit there. Fetch returns a
// NotFetchedError for the latter, and for a snapshot whose ref cannot be made
// next to those here, once it has all others.
func Fetch(ctx context.Context, g git.Git, remote string, patterns []string, messages io.Writer) error {
	for _, pattern := range patterns {
		if err := CheckPattern(pattern); err != nil {
			return err
		}
	}
	there, err := g.RemoteRefs(ctx, remote, patterns...)
	if err != nil {
		return err
	}
	// git takes a pattern for the end of a name as well.
	maps.DeleteFunc(there, func(ref, _ string) bool {
		return !slices.ContainsFunc(patterns, func(pattern string) bool {
			place, all := strings.CutSuffix(pattern, patternEnd)
			return ref == pattern || all && strings.HasPrefix(ref, place+"/")
		})
	})
	for _, pattern := range patterns {
		if !strings.HasSuffix(pattern, patternEnd) && there[pattern] == "" {
			return fmt.Errorf("%s has no snapshot %s", git.Printable(remote), pattern)
		}
	}
	here, err := refsHere(ctx, g)
	if err != nil {
		return err
	}
	// The refs that are here, by each place that they are below.
	below := make(map[string][]string)
	for _, ref := range slices.Sorted(maps.Keys(here)) {
		for place := range placesOf(ref) {
			below[place] = append(below[place], ref)
		}
	}

	left := &NotFetchedError{Remote: remote}
	keepOut := func(ref, reason string, inPlace ...string) {
		left.Reasons = append(left.Reasons, ref+": "+reason)
		for _, other := range inPlace {
			if !slices.Contains(left.InPlace, other) {
				left.InPlace = append(left.InPlace, other)
			}
		}
	}
	var missing []string
	for _, ref := range slices.Sorted(maps.Keys(there)) {
		if CheckRef(ref) != nil {
			// git takes more in the name of a ref than a snapshot has.
			if _, err := fmt.Fprintf(messages, "Left out %s, which is not the ref of a snapshot.\n", git.Printable(ref)); err != nil {
				return err
			}
			continue
		}
		if at := here[ref]; at != "" {
			if at != there[ref] {
				keepOut(ref, fmt.Sprintf("it is %s there, and %s here", there[ref], at), ref)
			}
			continue
		}
		if others := below[ref]; len(others) > 0 {
			keepOut(ref, strings.Join(others, ", ")+" is below it here", others...)
			continue
		}
		blocked := false
		for place := range placesOf(ref) {
			if here[place] != "" {
				keepOut(ref, place+" is a ref here", place)
				blocked = true
				break
			}
		}
		if !blocked {
			missing = append(missing, ref)
		}
	}
	if err := take(ctx, g, remote, missing, there, messages); err != nil {
		return err
	}
	if len(left.Reasons) > 0 {
		return left
	}
	return nil
}

// take fetches the snapshots at refs, which are not here, and makes the refs
// with the objects that there has for them.
func take(ctx context.Context, g git.Git, remote string, refs []string, there map[string]string, messages io.Writer) error {
	if len(refs) == 0 {
		return nil
	}
	if err := g.FetchObjects(ctx, remote, refs...); err != nil {
		return err
	}
	// git makes the refs here, and not in the fetch: a fetch moves a ref that
	// has come to be here in between, and "create" fails.
	var creates strings.Builder
	for _, ref := range refs {
		fmt.Fprintf(&creates, "create %s %s\n", ref, there[ref])
	}
	if _, err := g.WithStdin(strings.NewReader(creates.String())).Output(ctx, "update-ref", "--no-deref", "--stdin"); err != nil {
		return err
	}
	for _, ref := range refs {
		if _, err := fmt.Fprintf(messages, "Fetched %s (%s)\n", ref, there[ref]); err != nil {
			return err
		}
	}
	return nil
}

// refsHere returns the refs of the repository with the object that each is.
func refsHere(ctx context.Context, g git.Git) (map[string]string, error) {
	out, err := g.Output(ctx, "for-each-ref", "--format=%(objectname) %(refname)")
	if err != nil {
		return nil, err
	}
	refs := make(map[string]string)
	for line := range strings.Lines(out) {
		object, ref, _ := strings.Cut(strings.TrimSuffix(line, "\n"), " ")
		refs[ref] = object
	}
	return refs, nil
}

// placesOf returns the names that ref is below: git has either a ref or refs
// below it under one name.
func placesOf(ref string) iter.Seq[string] {
	return func(yield func(string) bool) {
		for place, _, below := strings.CutLast(ref, "/"); below; place, _, below = strings.CutLast(place, "/") {
			if !yield(place) {
				return
			}
		}
	}
}

// RemoveCommand returns the command that removes the refs that are in the way.
func (e *NotFetchedError) RemoveCommand() string {
	words := make([]string, 0, len(e.InPlace))
	for _, ref := range e.InPlace {
		words = append(words, proc.Quote(ref))
	}
	return "git strand snapshot remove " + strings.Join(words, " ")
}
