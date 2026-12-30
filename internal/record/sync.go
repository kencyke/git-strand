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
	// maxNamed bounds how many commits Push warns of by their ids, and how
	// many records Fetch names that are gone.
	maxNamed = 10
	// maxLineShown bounds how much of such a record is shown, in letters.
	maxLineShown = 200
)

// Fetch puts the records that remote has together with those of this
// repository. The remote stays as it is.
//
// No record is lost by it, here or there, also not one that is added while it
// runs, and nothing but Ref is written: see merge for what the records are
// then. Without records on the remote, nothing is done.
//
// It names in messages the records that are gone here, as somebody has taken
// them out. One of them can be a record that the user has just added: Add has
// nothing to write for a record that is still here.
func Fetch(ctx context.Context, g git.Git, remote string, messages io.Writer) error {
	_, err := fetch(ctx, g, remote, remote, messages)
	return err
}

// Push publishes the records of this repository to remote. It gets those of
// the remote first, as Fetch does, and starts again if somebody else has
// pushed in between. If the remote has a URL for pushes, it gets those that are
// there: git takes the push only if it comes after them.
//
// It warns messages of commits with records that no ref of the remote reaches,
// as warnOfUnpublished has them, also if there is nothing to push: another
// session of the repository can have pushed these records, and was the one to be
// warned then.
func Push(ctx context.Context, g git.Git, remote string, messages io.Writer) error {
	from, err := g.WherePushed(ctx, remote)
	if err != nil {
		return err
	}
	unmoved, before := 0, ""
	for try := range maxPushes {
		refs, err := fetch(ctx, g, remote, from, messages)
		if err != nil {
			return err
		}
		tip, err := tipOf(ctx, g)
		if err != nil {
			return err
		}
		there := refs[Ref]
		if tip == there {
			return warnOfUnpublished(ctx, g, remote, refs, tip, messages)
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
			return fmt.Errorf("%s does not take the records, which are in this repository as before: %s\n%w", git.PrintableRemote(remote), rejection, err)
		}
		before = there
		// Not all at the same moment again.
		select {
		case <-time.After(rand.N(time.Duration(min(try+1, 10)) * 100 * time.Millisecond)): //nolint:gosec // G404: how long to wait is no secret
		case <-ctx.Done():
			return context.Cause(ctx)
		}
	}
	return fmt.Errorf("%s has other records each time that these are pushed; they are in this repository as before, so push them again", git.PrintableRemote(remote))
}

// fetch is Fetch, and returns the refs that remote has: Ref here has all that
// it has there. It reads them from the place from, which is remote or one that
// WherePushed returns for it.
func fetch(ctx context.Context, g git.Git, remote, from string, messages io.Writer) (map[string]string, error) {
	for range maxTries {
		// All refs, as Push asks which commits the remote has.
		refs, err := g.RemoteRefs(ctx, from)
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
		// All notes at once: they are read, here and by List.
		if err := g.FetchObjects(ctx, from, true, Ref); err != nil {
			return nil, err
		}
		// Somebody can have replaced the records of the remote in between, by
		// a push with --force. Then it is not this commit that was fetched.
		if has, err := g.HasCommit(ctx, theirs); err != nil {
			return nil, err
		} else if !has {
			continue
		}
		var gone []goneLine
		err = update(ctx, g, func(tip string) error {
			var err error
			gone, err = join(ctx, g, tip, theirs)
			return err
		})
		if err != nil {
			return nil, err
		}
		return refs, reportGone(messages, remote, gone)
	}
	return nil, fmt.Errorf("%s of %s has changed %d times while it was fetched", Ref, git.PrintableRemote(remote), maxTries)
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

// goneLine is a line that the note of an object had here, and has no longer
// since a Fetch.
type goneLine struct{ object, line string }

// goneFrom returns the lines of here, the note of object, that after lacks.
func goneFrom(object, here, after string) []goneLine {
	left := linesOf(after)
	var gone []goneLine
	for line := range strings.SplitSeq(here, "\n") {
		if strings.TrimSpace(line) != "" && !left[line] {
			gone = append(gone, goneLine{object: object, line: line})
		}
	}
	return gone
}

// reportGone names the lines gone in messages, up to maxNamed.
func reportGone(messages io.Writer, remote string, gone []goneLine) error {
	if len(gone) == 0 {
		return nil
	}
	var b strings.Builder
	if len(gone) == 1 {
		fmt.Fprintf(&b, "1 record is gone here, as it was taken out on %s:\n", git.PrintableRemote(remote))
	} else {
		fmt.Fprintf(&b, "%d records are gone here, as they were taken out on %s:\n", len(gone), git.PrintableRemote(remote))
	}
	for i, l := range gone {
		if i == maxNamed {
			fmt.Fprintf(&b, "  %d more records\n", len(gone)-i)
			break
		}
		line := l.line
		if letters := []rune(line); len(letters) > maxLineShown {
			line = string(letters[:maxLineShown]) + "..."
		}
		fmt.Fprintf(&b, "  %s %s\n", l.object, git.Printable(line))
	}
	fmt.Fprintf(&b, "\"git log -p %s\" shows them in full. To have one all the same, add it again.\n", Ref)
	_, err := io.WriteString(messages, b.String())
	return err
}

// join moves Ref from the commit tip to one that has the notes of theirs as
// well, and returns the lines that are gone by that. It returns a writeError if
// Ref is no longer at tip.
func join(ctx context.Context, g git.Git, tip, theirs string) ([]goneLine, error) {
	var gone []goneLine
	if tip != "" {
		if has, err := isAncestor(ctx, g, theirs, tip); err != nil || has {
			return nil, err
		}
		if behind, err := isAncestor(ctx, g, tip, theirs); err != nil {
			return nil, err
		} else if !behind {
			return merge(ctx, g, tip, theirs)
		}
		var err error
		if gone, err = goneBetween(ctx, g, tip, theirs); err != nil {
			return nil, err
		}
	}
	// Nothing here that the remote lacks. An empty old value has git refuse if
	// there is a Ref by now.
	if _, err := g.Output(ctx, "update-ref", "-m", "git strand record fetch", Ref, theirs, tip); err != nil {
		return nil, &writeError{err}
	}
	return gone, nil
}

// goneBetween returns the lines that the notes of the commit tip have and
// those of the commit theirs lack.
func goneBetween(ctx context.Context, g git.Git, tip, theirs string) ([]goneLine, error) {
	here, err := treeAt(ctx, g, tip)
	if err != nil {
		return nil, err
	}
	there, err := treeAt(ctx, g, theirs)
	if err != nil {
		return nil, err
	}
	var objects []string
	for object, notes := range here.notes {
		if !sameBlobs(notes, there.notes[object]) {
			objects = append(objects, object)
		}
	}
	slices.Sort(objects)
	contents, err := contentsOf(ctx, g, []tree{here, there}, objects)
	if err != nil {
		return nil, err
	}
	var gone []goneLine
	for i, object := range objects {
		gone = append(gone, goneFrom(object, contents[i][0], contents[i][1])...)
	}
	return gone, nil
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
//
// It returns the lines that tip had and the commit has not.
func merge(ctx context.Context, g git.Git, tip, theirs string) ([]goneLine, error) {
	common, err := g.Output(ctx, "merge-base", "--all", tip, theirs)
	if err != nil && !git.ExitedWith(err, 1) {
		return nil, err
	}
	// In the order: ours, theirs, and what both come from, of which there can
	// be more than one.
	trees := make([]tree, 0, 3)
	for _, commit := range append([]string{tip, theirs}, strings.Fields(common)...) {
		t, err := treeAt(ctx, g, commit)
		if err != nil {
			return nil, err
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
		return nil, err
	}

	c := notesCommit{tip: tip, merged: theirs, message: "Notes merged by 'git strand record fetch'"}
	free := here.places()
	for _, path := range slices.Sorted(maps.Keys(there.others)) {
		was := slices.ContainsFunc(bases, func(t tree) bool { _, ok := t.others[path]; return ok })
		if !was && free.isFree(path) {
			free.take(path)
			c.changes = append(c.changes, there.others[path])
		}
	}
	var gone []goneLine
	for i, object := range objects {
		of := contents[i]
		if merged := mergeLines(of[0], of[1], of[2:]); merged != of[0] {
			gone = append(gone, goneFrom(object, of[0], merged)...)
			if err := c.write(free, object, here.notes[object], merged); err != nil {
				return nil, err
			}
		}
	}
	return gone, c.make(ctx, g)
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

// warnOfUnpublished tells messages of the commits with notes in the commit tip
// that no ref of the remote reaches, as far as this repository knows. refs are
// those that the remote had.
//
// These are the commits whose notes are not as the remote had them, and those
// that a ref here is, as a snapshot that is not pushed yet. Any other commit is
// left out: that of a snapshot that is removed keeps its records for good.
//
// A commit that the remote reaches is left out, whether the remote has the
// snapshot that it is here or not. Which ref here is a snapshot is known to
// nobody: other tools keep refs of their own for the commits of the user.
//
// Nothing tells a snapshot that is not pushed yet from one of somebody else
// that was fetched and is deleted there since. So the message says what to do
// about either, and has no command that would take the one for the other. As
// there may be many of the latter, the commits with new notes come first.
func warnOfUnpublished(ctx context.Context, g git.Git, remote string, refs map[string]string, tip string, messages io.Writer) error {
	here, err := treeAt(ctx, g, tip)
	if err != nil {
		return err
	}
	there, err := treeAt(ctx, g, refs[Ref])
	if err != nil {
		return err
	}
	names, err := refsOf(ctx, g)
	if err != nil {
		return err
	}
	var commits, before []string
	for commit, notes := range here.notes {
		if !sameBlobs(notes, there.notes[commit]) {
			commits = append(commits, commit)
			continue
		}
		// A remote-tracking branch is what some remote has.
		if slices.ContainsFunc(names[commit], func(ref string) bool { return !strings.HasPrefix(ref, "refs/remotes/") }) {
			before = append(before, commit)
		}
	}
	slices.Sort(commits)
	slices.Sort(before)
	commits = append(commits, before...)
	unpublished, err := g.UnreachedFrom(ctx, commits, slices.Collect(maps.Values(refs)), remote)
	if err != nil || len(unpublished) == 0 {
		return err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Warning: %s has no ref that reaches these commits, so nobody else can list the records on them:\n", git.PrintableRemote(remote))
	named, taken := false, false
	for i, commit := range unpublished {
		if i == maxNamed {
			fmt.Fprintf(&b, "  %d more commits\n", len(unpublished)-i)
			break
		}
		fmt.Fprintf(&b, "  %s", commit)
		snapshots := slices.DeleteFunc(slices.Clone(names[commit]), func(ref string) bool { return snapshot.CheckRef(ref) != nil })
		if len(snapshots) > 0 {
			named = true
			// One that can be pushed, if there is one.
			if i := slices.IndexFunc(snapshots, func(ref string) bool { return refs[ref] == "" }); i >= 0 {
				fmt.Fprintf(&b, " %s", snapshots[i])
			} else {
				taken = true
				fmt.Fprintf(&b, " %s, which is another commit there", snapshots[0])
			}
		}
		b.WriteString("\n")
	}
	if named {
		fmt.Fprintf(&b, "To publish one of yours: git strand snapshot push %s <ref>\n", proc.Quote(proc.WithoutUser(remote)))
	}
	if taken {
		b.WriteString("Where the ref is another commit there, make a new one for yours first: git update-ref <new ref> <commit> ''\n")
	}
	if named {
		b.WriteString("Remove one only if it is of somebody else, and was deleted or made again there: git strand snapshot remove <ref>\n")
	}
	_, err = io.WriteString(messages, b.String())
	return err
}

// RiskyRefspecs returns a warning for each line of the configuration that has
// an ordinary "git fetch" write Ref, where such a fetch takes records away
// that are not pushed: with a '+', it puts those of the remote in their place,
// and where it prunes, it removes them all while the remote has none. An
// editor runs such a fetch by itself.
//
// No command here can keep that from happening, and git says only "forced
// update" or "deleted".
func RiskyRefspecs(ctx context.Context, g git.Git) ([]string, error) {
	refspecs, err := g.FetchRefspecs(ctx, Ref)
	if err != nil {
		return nil, err
	}
	var warnings []string
	for _, r := range refspecs {
		var does string
		switch {
		case r.Forced:
			does = "replaces the records here with those of the remote"
		case r.Prunes:
			does = "removes the records here while the remote has none"
		default:
			continue // git refuses to replace what it would lose
		}
		warnings = append(warnings, fmt.Sprintf("%s, so every \"git fetch\" from there %s, also those that are not pushed. Take it out of the configuration: \"git strand record fetch\" needs none", r, does))
	}
	return warnings, nil
}
