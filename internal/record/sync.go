package record

import (
	"context"
	"fmt"
	"io"
	"maps"
	"math/rand/v2"
	"slices"
	"strings"
	"time"

	"github.com/kencyke/git-strand/internal/git"
	"github.com/kencyke/git-strand/internal/proc"
	"github.com/kencyke/git-strand/internal/snapshot"
)

const (
	// maxPushes bounds how often Push starts again because the remote has
	// refused the push. Each time that the remote has moved, somebody else's
	// push went in.
	maxPushes = 100
	// maxPushesUnmoved bounds how often Push starts again while the records
	// of the remote stay as they are. The remote refuses a push also while
	// another one is on its way, and it refuses every push of somebody who may
	// not push.
	maxPushesUnmoved = 5
	// maxCommitsNamed bounds how many commits Push warns of by their ids.
	maxCommitsNamed = 10
)

// Fetch puts the records that remote has together with those of this
// repository. The remote stays as it is.
//
// No record is lost by it, here or there, also not one that is added while it
// runs, and nothing but Ref is written: see merge for what the records are
// then. Without records on the remote, nothing is done.
func Fetch(ctx context.Context, g git.Git, remote string) error {
	_, err := fetch(ctx, g, remote)
	return err
}

// Push publishes the records of this repository to remote. It gets those of
// the remote first, as Fetch does, and starts again if somebody else has
// pushed in between.
//
// It warns messages of the commits with records that are new to the remote if
// no ref there reaches them: whoever fetches these records cannot list them.
func Push(ctx context.Context, g git.Git, remote string, messages io.Writer) error {
	unmoved, before := 0, ""
	for try := range maxPushes {
		refs, err := fetch(ctx, g, remote)
		if err != nil {
			return err
		}
		tip, err := tipOf(ctx, g)
		if err != nil {
			return err
		}
		there := refs[Ref]
		if tip == there {
			return nil
		}
		// The commit and not Ref, which a session can move meanwhile. No hook
		// or setting for the push of a branch adds anything to it.
		_, err = g.Output(ctx, "push", "--porcelain", "--no-follow-tags", "--recurse-submodules=no", "--", remote, tip+":"+Ref)
		if err == nil {
			return warnOfUnpublished(ctx, g, remote, refs, tip, messages)
		}
		rejection := git.PushRejection(err)
		if rejection == "" {
			return err
		}
		if try > 0 && there == before {
			unmoved++
		} else {
			unmoved = 0
		}
		if unmoved >= maxPushesUnmoved {
			return fmt.Errorf("%s does not take the records, which are in this repository as before: %s\n%w", git.Printable(remote), rejection, err)
		}
		before = there
		// Not all at the same moment again.
		select {
		case <-time.After(rand.N(time.Duration(min(try+1, 10)) * 100 * time.Millisecond)): //nolint:gosec // G404: how long to wait is no secret
		case <-ctx.Done():
			return context.Cause(ctx)
		}
	}
	return fmt.Errorf("%s has other records each time that these are pushed; they are in this repository as before, so push them again", git.Printable(remote))
}

// fetch is Fetch, and returns the refs that remote has: Ref here has all that
// it has there.
func fetch(ctx context.Context, g git.Git, remote string) (map[string]string, error) {
	for range maxTries {
		// All refs, as Push asks which commits the remote has.
		refs, err := g.RemoteRefs(ctx, remote)
		if err != nil {
			return nil, err
		}
		theirs := refs[Ref]
		if theirs == "" {
			return refs, nil
		}
		has, err := contains(ctx, g, theirs)
		if err != nil || has {
			return refs, err
		}
		if err := g.FetchObjects(ctx, remote, Ref); err != nil {
			return nil, err
		}
		// Somebody can have replaced the records of the remote in between, by
		// a push with --force. Then it is not this commit that was fetched.
		if has, err := g.HasCommit(ctx, theirs); err != nil {
			return nil, err
		} else if !has {
			continue
		}
		return refs, update(ctx, g, func(tip string) error { return join(ctx, g, tip, theirs) })
	}
	return nil, fmt.Errorf("%s of %s has changed %d times while it was fetched", Ref, git.Printable(remote), maxTries)
}

// contains reports whether Ref has the commit theirs in its history.
func contains(ctx context.Context, g git.Git, theirs string) (bool, error) {
	tip, err := tipOf(ctx, g)
	if err != nil || tip == "" {
		return false, err
	}
	if has, err := g.HasCommit(ctx, theirs); err != nil || !has {
		return false, err
	}
	return isAncestor(ctx, g, theirs, tip)
}

func isAncestor(ctx context.Context, g git.Git, ancestor, commit string) (bool, error) {
	_, err := g.Output(ctx, "merge-base", "--is-ancestor", ancestor, commit)
	if git.ExitedWith(err, 1) {
		return false, nil
	}
	return err == nil, err
}

// join moves Ref from the commit tip to one that has the notes of theirs as
// well. It returns a writeError if Ref is no longer at tip.
func join(ctx context.Context, g git.Git, tip, theirs string) error {
	if tip != "" {
		if has, err := isAncestor(ctx, g, theirs, tip); err != nil || has {
			return err
		}
		if behind, err := isAncestor(ctx, g, tip, theirs); err != nil {
			return err
		} else if !behind {
			return merge(ctx, g, tip, theirs)
		}
	}
	// Nothing here that the remote lacks. An empty old value has git refuse if
	// there is a Ref by now.
	if _, err := g.Output(ctx, "update-ref", "-m", "git strand record fetch", Ref, theirs, tip); err != nil {
		return &writeError{err}
	}
	return nil
}

// merge makes the commit that merges the notes of theirs into those of tip.
//
// A note that one side alone has changed is as that side has it. Where both
// have, it is a set of lines, sorted as text: a line that both have stays,
// and so does one that a side has added. A line that a side has taken out is
// gone. This is what "git notes merge -s cat_sort_uniq" does not do, which
// brings back every line that the other side still has.
//
// What tells a line that was added from one that was taken out is the last
// commit that both sides have. Without one, as where each side has made its
// first record, all lines are added: a line is not taken for one that was
// taken out where nothing says so.
//
// The files that are no notes stay as they are here. One that only the other
// side has is added if nothing is in its place.
func merge(ctx context.Context, g git.Git, tip, theirs string) error {
	common, err := g.Output(ctx, "merge-base", "--all", tip, theirs)
	if err != nil && !git.ExitedWith(err, 1) {
		return err
	}
	// In the order: ours, theirs, and what both come from, of which there can
	// be more than one.
	trees := make([]tree, 0, 3)
	for _, commit := range append([]string{tip, theirs}, strings.Fields(common)...) {
		t, err := treeAt(ctx, g, commit)
		if err != nil {
			return err
		}
		trees = append(trees, t)
	}
	here, there, bases := trees[0], trees[1], trees[2:]

	var objects []string
	for object, notes := range there.notes {
		if !sameBlobs(notes, here.notes[object]) {
			objects = append(objects, object)
		}
	}
	for object := range here.notes {
		if _, both := there.notes[object]; !both {
			objects = append(objects, object)
		}
	}
	slices.Sort(objects)
	contents, err := contentsOf(ctx, g, trees, objects)
	if err != nil {
		return err
	}

	c := notesCommit{tip: tip, merged: theirs, message: "Notes merged by 'git strand record fetch'"}
	free := here.places()
	for _, path := range slices.Sorted(maps.Keys(there.others)) {
		was := slices.ContainsFunc(bases, func(t tree) bool { _, ok := t.others[path]; return ok })
		if !was && free.free(path) {
			free.take(path)
			c.changes = append(c.changes, there.others[path])
		}
	}
	for i, object := range objects {
		of := contents[i]
		if merged := mergeLines(of[0], of[1], of[2:]); merged != of[0] {
			if err := c.write(free, object, here.notes[object], merged); err != nil {
				return err
			}
		}
	}
	return c.make(ctx, g)
}

func sameBlobs(a, b []note) bool {
	return slices.EqualFunc(a, b, func(a, b note) bool { return a.blob == b.blob })
}

// contentsOf returns, for each of objects, what its note is in each of trees,
// without the last newline. It is empty where the tree has none.
func contentsOf(ctx context.Context, g git.Git, trees []tree, objects []string) ([][]string, error) {
	var blobs strings.Builder
	for _, object := range objects {
		for _, t := range trees {
			for _, n := range t.notes[object] {
				blobs.WriteString(n.blob + "\n")
			}
		}
	}
	batch, err := g.WithStdin(strings.NewReader(blobs.String())).Output(ctx, "cat-file", "--batch")
	if err != nil {
		return nil, err
	}
	contents := make([][]string, len(objects))
	for i, object := range objects {
		for _, t := range trees {
			texts := make([]string, len(t.notes[object]))
			for j := range texts {
				if texts[j], batch, err = nextBlob(batch); err != nil {
					return nil, err
				}
			}
			contents[i] = append(contents[i], strings.TrimSuffix(joined(texts), "\n"))
		}
	}
	return contents, nil
}

// mergeLines returns the note that merge makes of the notes here and there,
// which come from those in bases.
func mergeLines(here, there string, bases []string) string {
	switch {
	case here == there:
		return here
	case len(bases) == 1 && bases[0] == here:
		return there
	case len(bases) == 1 && bases[0] == there:
		return here
	}
	linesHere, linesThere, was := linesOf(here), linesOf(there), make(map[string]bool)
	for _, base := range bases {
		maps.Copy(was, linesOf(base))
	}
	var lines []string
	for line := range linesHere {
		if linesThere[line] || !was[line] {
			lines = append(lines, line)
		}
	}
	for line := range linesThere {
		if !linesHere[line] && !was[line] {
			lines = append(lines, line)
		}
	}
	slices.Sort(lines)
	return strings.Join(lines, "\n")
}

// linesOf returns the lines of text that are not empty.
func linesOf(text string) map[string]bool {
	lines := make(map[string]bool)
	for line := range strings.SplitSeq(text, "\n") {
		if strings.TrimSpace(line) != "" {
			lines[line] = true
		}
	}
	return lines
}

// warnOfUnpublished tells messages of the commits whose notes in the commit
// tip are not as the remote had them, and that no ref of the remote reaches,
// as far as this repository knows. refs are those that the remote had.
func warnOfUnpublished(ctx context.Context, g git.Git, remote string, refs map[string]string, tip string, messages io.Writer) error {
	here, err := treeAt(ctx, g, tip)
	if err != nil {
		return err
	}
	there, err := treeAt(ctx, g, refs[Ref])
	if err != nil {
		return err
	}
	var commits []string
	for commit, notes := range here.notes {
		if !sameBlobs(notes, there.notes[commit]) {
			commits = append(commits, commit)
		}
	}
	slices.Sort(commits)
	unpublished, err := g.UnreachedFrom(ctx, commits, slices.Collect(maps.Values(refs)), remote)
	if err != nil || len(unpublished) == 0 {
		return err
	}
	names, err := refsOf(ctx, g)
	if err != nil {
		return err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Warning: %s has no ref that reaches these commits, so nobody else can list the records on them:\n", remote)
	var push []string
	for i, commit := range unpublished {
		if i == maxCommitsNamed {
			fmt.Fprintf(&b, "  %d more commits\n", len(unpublished)-i)
			break
		}
		fmt.Fprintf(&b, "  %s", commit)
		if j := slices.IndexFunc(names[commit], func(ref string) bool { return snapshot.CheckRef(ref) == nil }); j >= 0 {
			fmt.Fprintf(&b, " %s", names[commit][j])
			push = append(push, names[commit][j])
		}
		b.WriteString("\n")
	}
	if len(push) > 0 {
		fmt.Fprintf(&b, "To publish the snapshots: git strand snapshot push %s %s\n", proc.Quote(remote), strings.Join(push, " "))
	}
	_, err = io.WriteString(messages, b.String())
	return err
}

// RiskyRefspecs returns a warning for each remote whose configuration has an
// ordinary "git fetch" write Ref, where such a fetch takes records away that
// are not pushed: with a '+', it puts those of the remote in their place, and
// where it prunes, it removes them all while the remote has none. An editor
// runs such a fetch by itself.
//
// No command here can keep that from happening, and git says only "forced
// update" or "deleted".
func RiskyRefspecs(ctx context.Context, g git.Git) ([]string, error) {
	records, err := g.OutputZ(ctx, "config", "--null", "--get-regexp", `^remote\..*\.fetch$`)
	if git.ExitedWith(err, 1) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	var warnings []string
	for _, entry := range records {
		// "<key>\n<value>"
		key, refspec, _ := strings.Cut(entry, "\n")
		remote := strings.TrimSuffix(strings.TrimPrefix(key, "remote."), ".fetch")
		rest, forced := strings.CutPrefix(refspec, "+")
		_, to, _ := strings.Cut(rest, ":")
		if !matches(to, Ref) {
			continue
		}
		does := "replaces the records here with those of the remote"
		if !forced {
			prunes, err := g.Output(ctx, "config", "--type=bool", "--default", "false", "--get", "fetch.prune")
			if err != nil {
				return nil, err
			}
			if prunes, err = g.Output(ctx, "config", "--type=bool", "--default", prunes, "--get", "remote."+remote+".prune"); err != nil {
				return nil, err
			}
			if prunes != "true" {
				continue // git refuses to replace what it would lose
			}
			does = "removes the records here while the remote has none"
		}
		warnings = append(warnings, fmt.Sprintf("%s is '%s', so every \"git fetch\" from there %s, also those that are not pushed. Take it out of the configuration: \"git strand record fetch\" needs none", git.Printable(key), git.Printable(refspec), does))
	}
	return warnings, nil
}

// matches reports whether pattern, one side of a refspec, is ref or has it
// with something in place of its '*'.
func matches(pattern, ref string) bool {
	before, after, glob := strings.Cut(pattern, "*")
	if !glob {
		return pattern == ref
	}
	return len(ref) >= len(before)+len(after) && strings.HasPrefix(ref, before) && strings.HasSuffix(ref, after)
}
