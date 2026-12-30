package snapshot

import (
	"context"
	"errors"
	"fmt"
	"io"
	"iter"
	"maps"
	"slices"
	"strings"
	"time"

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
	from, err := g.WherePushed(ctx, remote)
	if err != nil {
		return failed
	}
	there, err := g.RemoteRefs(ctx, from, slices.Sorted(maps.Keys(here))...)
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
	return fmt.Errorf("%s has another commit, and a snapshot is not moved; take another ref:\n  %s", git.PrintableRemote(remote), strings.Join(taken, "\n  "))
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

// NotFetchedError reports the snapshots of a remote that Fetch has left out:
// something else is in their place here, a snapshot has no such name, or git
// does not make the ref. The others are fetched.
type NotFetchedError struct {
	Remote string
	// Reasons has a line for each snapshot.
	Reasons []string
	// InPlace are the refs here that are in the place of one.
	InPlace []string
}

func (e *NotFetchedError) Error() string {
	return fmt.Sprintf("these snapshots of %s are not fetched:\n  %s", git.PrintableRemote(e.Remote), strings.Join(e.Reasons, "\n  "))
}

// orNil returns e as the error of Fetch, which is none if no snapshot is left
// out: without a reason, e is still an error to whoever gets it.
func (e *NotFetchedError) orNil() error {
	if len(e.Reasons) == 0 {
		return nil
	}
	return e
}

// Fetch gets the snapshots of remote that patterns name, as CheckPattern takes
// them, and makes the same refs for them here. It names those that are new in
// messages.
//
// It moves and removes no ref, whatever the configuration says of a fetch: a
// snapshot that the remote does not have, as one that is not pushed yet, stays,
// and so does one that is another commit there. Fetch returns a
// NotFetchedError for the latter, and for a snapshot whose ref cannot be made
// here, once it has all others.
func Fetch(ctx context.Context, g git.Git, remote string, patterns []string, messages io.Writer) error {
	for _, pattern := range patterns {
		if err := CheckPattern(pattern); err != nil {
			return err
		}
		// What that lets through and git does not, as for a ref.
		place, all := strings.CutSuffix(pattern, patternEnd)
		if all {
			place += "/x"
		}
		if err := checkRef(ctx, g, place); err != nil {
			if invalid, ok := errors.AsType[*InvalidRefError](err); ok {
				return &InvalidRefError{Ref: pattern, Why: invalid.Why}
			}
			return err
		}
	}
	there, err := snapshotsOf(ctx, g, remote, patterns)
	if err != nil {
		return err
	}
	// git takes a pattern that names nothing, and says nothing of it. It can
	// be one with a mistake in it, and snapshots are missing then.
	for _, pattern := range patterns {
		place, all := strings.CutSuffix(pattern, patternEnd)
		if !all {
			continue
		}
		named := false
		for ref := range maps.Keys(there) {
			if named = strings.HasPrefix(ref, place+"/"); named {
				break
			}
		}
		if !named {
			if _, err := fmt.Fprintf(messages, "%s has no snapshot below %s\n", git.PrintableRemote(remote), git.Printable(place)); err != nil {
				return err
			}
		}
	}
	var fetched, before []string
	changes := 0
	for unmoved := 0; ; unmoved++ {
		here, err := refsHere(ctx, g)
		if err != nil {
			return err
		}
		missing, left := missingOf(remote, there, here)
		if !slices.Equal(missing, before) {
			unmoved = 0
		}
		before = missing
		if slices.ContainsFunc(missing, func(ref string) bool { _, has := slices.BinarySearch(fetched, ref); return !has }) {
			failed := g.FetchObjects(ctx, remote, false, missing...)
			if ctx.Err() != nil {
				return failed
			}
			// Somebody can have changed the snapshots of the remote since it
			// was asked. git fails as a whole for one that is deleted, and
			// gets another commit than the one named for one that is made
			// again.
			complete := failed == nil
			if complete {
				objects := make([]string, len(missing))
				for i, ref := range missing {
					objects[i] = there[ref]
				}
				if complete, err = g.HasObjects(ctx, objects); err != nil {
					return err
				}
			}
			if !complete {
				now, err := snapshotsOf(ctx, g, remote, patterns)
				if err != nil {
					return err
				}
				// Only of those that this fetch is about: a fetch that fails
				// for a reason of its own is not tried again because
				// somebody has pushed another snapshot.
				changed := slices.ContainsFunc(missing, func(ref string) bool { return now[ref] != there[ref] })
				if changes++; changed && changes < maxChanges {
					there, fetched, before, unmoved = now, nil, nil, -1
					continue
				}
				switch {
				case failed != nil:
					return failed
				case changed:
					return fmt.Errorf("the snapshots of %s have changed %d times while they were fetched", git.PrintableRemote(remote), changes)
				default:
					// Not left to makeRefs, which git refuses then: the
					// snapshots would be named as ones that have no place.
					return fmt.Errorf("the fetch from %s has ended without the commits of its snapshots", git.PrintableRemote(remote))
				}
			}
			fetched = missing
		}
		err = makeRefs(ctx, g, missing, there)
		if ctx.Err() != nil {
			return err
		}
		if err == nil {
			if err := reportFetched(messages, missing, there); err != nil {
				return err
			}
			return left.orNil()
		}
		// Several sessions start with the same fetch: one of the refs is here by
		// now, or another session is about to make it.
		if unmoved < maxUnmoved {
			select {
			case <-time.After(waitForOthers):
			case <-ctx.Done():
			}
			continue
		}
		// One that git does not make keeps nobody from the others.
		var made []string
		for _, ref := range missing {
			if err := makeRefs(ctx, g, []string{ref}, there); ctx.Err() != nil {
				return err
			} else if err != nil {
				left.Reasons = append(left.Reasons, ref+": "+whyRefused(err))
				continue
			}
			made = append(made, ref)
		}
		if err := reportFetched(messages, made, there); err != nil {
			return err
		}
		// Those that were refused can be the ones that another session is at.
		// They are left out only once nothing changes any more.
		if here, err = refsHere(ctx, g); err != nil {
			return err
		}
		// A snapshot that was made, and named as fetched, is not left out if
		// it is gone by now: somebody has removed it since.
		if still, _ := missingOf(remote, there, here); slices.Equal(still, missing) {
			return left.orNil()
		}
	}
}

// reportFetched names in messages the refs that Fetch has made.
func reportFetched(messages io.Writer, refs []string, there map[string]string) error {
	for _, ref := range refs {
		if _, err := fmt.Fprintf(messages, "Fetched %s (%s)\n", ref, there[ref]); err != nil {
			return err
		}
	}
	return nil
}

const (
	// maxUnmoved bounds how often Fetch tries again to make refs that git has
	// refused while nothing here has changed: another session holds the lock
	// of one while it makes its own, and git waits for it for 100 ms.
	maxUnmoved = 5
	// waitForOthers is how long Fetch waits before that.
	waitForOthers = 200 * time.Millisecond
)

// maxChanges bounds how often Fetch starts again because the snapshots of the
// remote are others than at its last look.
const maxChanges = 5

// snapshotsOf returns the snapshots of remote that patterns name, with the
// object that each is.
func snapshotsOf(ctx context.Context, g git.Git, remote string, patterns []string) (map[string]string, error) {
	there, err := g.RemoteRefs(ctx, remote, patterns...)
	if err != nil {
		return nil, err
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
			return nil, fmt.Errorf("%s has no snapshot %s", git.PrintableRemote(remote), pattern)
		}
	}
	return there, nil
}

// missingOf returns the refs of there, the snapshots of remote, that can be
// made next to here, the refs of the repository. Those that cannot are in the
// error, which has no reasons if there are none.
func missingOf(remote string, there, here map[string]string) (missing []string, left *NotFetchedError) {
	// The refs that are here, by each place that they are below.
	below := make(map[string][]string)
	for _, ref := range slices.Sorted(maps.Keys(here)) {
		for place := range placesOf(ref) {
			below[place] = append(below[place], ref)
		}
	}

	left = &NotFetchedError{Remote: remote}
	keepOut := func(ref, reason string, inPlace ...string) {
		left.Reasons = append(left.Reasons, ref+": "+reason)
		for _, other := range inPlace {
			if !slices.Contains(left.InPlace, other) {
				left.InPlace = append(left.InPlace, other)
			}
		}
	}
	for _, ref := range slices.Sorted(maps.Keys(there)) {
		if CheckRef(ref) != nil {
			// git takes more in the name of a ref than a snapshot has.
			keepOut(git.Printable(ref), "a snapshot has no such name")
			continue
		}
		if at := here[ref]; at != "" {
			if at != there[ref] {
				keepOut(ref, fmt.Sprintf("it is %s there, and %s here", there[ref], at), ref)
			}
			continue
		}
		if others := below[ref]; len(others) > 0 {
			// These need not be snapshots: a ref here has whatever name
			// git takes.
			names := make([]string, len(others))
			for i, other := range others {
				names[i] = git.Printable(other)
			}
			keepOut(ref, strings.Join(names, ", ")+" is below it here", others...)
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
	return missing, left
}

// makeRefs makes refs, which are not here, with the objects that there has for
// them: all, or none if git refuses one, as it does if that is here by now. A
// fetch would move it.
func makeRefs(ctx context.Context, g git.Git, refs []string, there map[string]string) error {
	if len(refs) == 0 {
		return nil
	}
	var creates strings.Builder
	for _, ref := range refs {
		fmt.Fprintf(&creates, "create %s %s\n", ref, there[ref])
	}
	_, err := g.WithStdin(strings.NewReader(creates.String())).Output(ctx, "update-ref", "--no-deref", "--stdin")
	return err
}

// whyRefused returns what git says of a ref that it has not made, on one line.
func whyRefused(err error) string {
	if failed, ok := errors.AsType[*proc.Error](err); ok {
		first, _, _ := strings.Cut(strings.TrimSpace(failed.Stderr), "\n")
		return "git does not make it: " + strings.TrimPrefix(first, "fatal: ")
	}
	return err.Error()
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

// Advice returns what to do about the refs that are in the way, or nothing if
// there are none.
//
// It names no ref: the lines of the error have them, and a command to paste
// would remove what can be a snapshot that is not pushed. Nothing here tells
// that one from a snapshot of somebody else that is made again on the remote.
func (e *NotFetchedError) Advice() string {
	if len(e.InPlace) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("To make room for one, remove what is in its place here, and fetch again. Look first whether that is pushed: if it is not, nobody else has it.\n")
	if slices.ContainsFunc(e.InPlace, func(ref string) bool { return CheckRef(ref) == nil }) {
		b.WriteString("A snapshot goes with: git strand snapshot remove <ref>\n")
	}
	if slices.ContainsFunc(e.InPlace, func(ref string) bool { return CheckRef(ref) != nil }) {
		b.WriteString("A ref with a name that no snapshot has goes with: git update-ref -d <ref>\n")
	}
	return b.String()
}

// PruningRefspecs returns a warning for each line of the configuration that
// has an ordinary "git fetch" remove the snapshot at ref while the remote does
// not have it, as one that is not pushed yet. An editor runs such a fetch by
// itself, and git says "deleted" without the commit that the snapshot was.
//
// No command here can keep that from happening. A line that does not prune is
// left out: it moves the snapshot only where the remote has another one of
// that name, and git prints what it was.
func PruningRefspecs(ctx context.Context, g git.Git, ref string) ([]string, error) {
	refspecs, err := g.FetchRefspecs(ctx, ref)
	if err != nil {
		return nil, err
	}
	var warnings []string
	for _, r := range refspecs {
		if r.Prunes {
			warnings = append(warnings, fmt.Sprintf("%s and git prunes, so every \"git fetch\" from there removes %s here until it is pushed. Take the line out of the configuration: \"git strand snapshot fetch\" needs none", r, ref))
		}
	}
	return warnings, nil
}
