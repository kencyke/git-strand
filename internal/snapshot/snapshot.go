// Package snapshot records a working tree as a commit that a ref of its own
// names, without moving a branch or HEAD and without touching the index.
//
// The refs are shared by all worktrees of a repository, so a snapshot made in
// one of them can be merged or picked in another.
package snapshot

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/kencyke/git-strand/internal/git"
)

const (
	// prefixConfig names what the refs of the snapshots are below.
	prefixConfig  = "strand.snapshotPrefix"
	defaultPrefix = "refs/strand/snapshots"
	// maxPathsListed bounds how many paths of a snapshot Create names.
	maxPathsListed = 20
)

// takenRefs name, below refs/, the refs that are no place for snapshots: all
// that git 2.56 and the commands that come with it keep refs of their own in,
// and all that GitHub and GitLab do.
//
// Outside of the first three, a snapshot is not listed as a branch, neither an
// ordinary fetch nor an ordinary push carries it, and Remove cannot remove a
// branch. git stash cannot make refs/stash with a ref below it. Those of the
// second line are read or written by git notes, git replace, git
// filter-branch, git maintenance, a fetch of bundles, a GIT_NAMESPACE and git
// p4. A snapshot among the refs that each worktree has for itself is in one
// worktree only, and goes with it.
//
// refs/pull is where GitHub has the pull requests, and the last line is what
// Gitaly and the model Repository of GitLab name as internal. The hosts refuse
// a push there or use the refs as their own, so a snapshot there is not
// published as the others are.
var takenRefs = slices.Concat([]string{
	"heads", "tags", "remotes", "stash",
	"notes", "replace", "original", "prefetch", "bundles", "namespaces", "git-p4-tmp",
}, git.WorktreeRefs, []string{
	"pull",
	"merge-requests", "keep-around", "environments", "pipelines", "tmp", "workloads",
})

// A name is parts that git and a shell take as they are, separated by slashes.
var validName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*(/[A-Za-z0-9][A-Za-z0-9._-]*)*$`)

// CheckName reports why name cannot be the name of a snapshot. It asks git
// nothing; Create and Remove also ask git whether it takes the name in a ref.
func CheckName(name string) error {
	if !validName.MatchString(name) {
		return fmt.Errorf("invalid snapshot name '%s': a name has parts separated by '/', which start with a letter or a digit and have only letters, digits, '.', '_' and '-'", name)
	}
	return nil
}

// readPrefix returns what the refs of the snapshots are below, with a slash at
// its end.
func readPrefix(ctx context.Context, g git.Git) (string, error) {
	value, err := g.Output(ctx, "config", "--default", defaultPrefix, "--get", prefixConfig)
	if err != nil {
		return "", err
	}
	prefix := strings.TrimSuffix(value, "/") + "/"
	rest, belowRefs := strings.CutPrefix(prefix, "refs/")
	first, _, _ := strings.Cut(rest, "/")
	// Whatever the case of its letters: where the file system ignores it,
	// refs/Heads/main is the file of the branch main.
	if !belowRefs || slices.ContainsFunc(takenRefs, func(of string) bool { return strings.EqualFold(first, of) }) {
		return "", fmt.Errorf("%s is '%s'; it must be below refs/ and outside of refs/%s", prefixConfig, value, strings.Join(takenRefs, ", refs/"))
	}
	if _, err := g.Output(ctx, "check-ref-format", strings.TrimSuffix(prefix, "/")); git.ExitedWith(err, 1) {
		return "", fmt.Errorf("%s is '%s', which git does not take in the name of a ref", prefixConfig, value)
	} else if err != nil {
		return "", err
	}
	return prefix, nil
}

// checkedRef returns the ref of the snapshot name, which can only be one
// below prefix, as readPrefix returns it.
func checkedRef(ctx context.Context, g git.Git, prefix, name string) (string, error) {
	if err := CheckName(name); err != nil {
		return "", err
	}
	ref := prefix + name
	// What the pattern lets through and git does not, such as "a..b" and "a.lock".
	if _, err := g.Output(ctx, "check-ref-format", ref); git.ExitedWith(err, 1) {
		return "", fmt.Errorf("invalid snapshot name '%s': git does not take %s as the name of a ref", name, ref)
	} else if err != nil {
		return "", err
	}
	return ref, nil
}

// CreateOptions say which snapshot Create makes.
type CreateOptions struct {
	Name string
	// Message is the message of the commit. Empty means "Snapshot <name>".
	Message string
}

// ExistsError reports that Create left a snapshot alone: it is another commit
// than the one asked for, and a snapshot is not moved.
type ExistsError struct {
	Name string
	// Commit is what the snapshot is.
	Commit string
}

func (e *ExistsError) Error() string {
	return fmt.Sprintf("the snapshot '%s' exists and is another commit, %s; a snapshot is not moved", e.Name, e.Commit)
}

// Create makes a commit of the working tree g runs in, on top of HEAD, and
// the ref of the snapshot for it. It returns the id of the commit, which is
// HEAD itself if the working tree has nothing that HEAD lacks and no merge is
// in progress.
//
// The commit has what "git add --all" would add, and is signed if
// commit.gpgSign says so. During a merge it is the merge, as one of "git
// commit" is. The branch, HEAD and the index are left as they are, and so is
// the merge. The hooks that "git commit" has for a commit and its message do
// not run.
//
// It tells messages what the snapshot has, and warns of each submodule that it
// moves to a commit that no remote is known to have.
//
// Asked again for a snapshot that exists, Create returns the same commit if
// the working tree, HEAD, the merge in progress and the message are the same,
// and an ExistsError otherwise.
func Create(ctx context.Context, g git.Git, o CreateOptions, messages io.Writer) (string, error) {
	prefix, err := readPrefix(ctx, g)
	if err != nil {
		return "", err
	}
	ref, err := checkedRef(ctx, g, prefix, o.Name)
	if err != nil {
		return "", err
	}
	top, err := g.Output(ctx, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", err
	}
	// From the top: ls-files lists only what is below the directory it runs in.
	g, err = g.AtTop(ctx, top)
	if err != nil {
		return "", err
	}
	head, err := g.Output(ctx, "rev-parse", "--verify", "--quiet", "HEAD^{commit}")
	if git.ExitedWith(err, 1) {
		return "", errors.New("there is no commit yet: a snapshot is a commit on top of HEAD")
	} else if err != nil {
		return "", err
	}

	merged, err := mergeHeads(ctx, g)
	if err != nil {
		return "", err
	}
	tree, err := writeTree(ctx, g, top)
	if err != nil {
		return "", err
	}
	warnings, err := checkSubmodules(ctx, g, top, tree, head)
	if err != nil {
		return "", err
	}
	existing, err := g.RefValue(ctx, ref)
	if err != nil {
		return "", err
	}
	if existing != "" {
		// A ref that is no commit is none to go on from: git refuses below
		// to make the ref, as it exists.
		existing, err = g.Output(ctx, "rev-parse", "--verify", "--quiet", existing+"^{commit}")
		if err != nil && !git.ExitedWith(err, 1) {
			return "", err
		}
	}
	headTree, err := g.Output(ctx, "rev-parse", "--verify", head+"^{tree}")
	if err != nil {
		return "", err
	}

	commit := head
	if tree != headTree || len(merged) > 0 {
		parents := slices.Concat([]string{head}, merged)
		message := cmp.Or(o.Message, "Snapshot "+o.Name)
		if existing == "" {
			if commit, err = commitTree(ctx, g, tree, parents, message); err != nil {
				return "", err
			}
		} else {
			// The commit is not made again to be compared: its date would be
			// another one, and so would its signature.
			same, err := isCommitOf(ctx, g, existing, tree, parents, message)
			if err != nil {
				return "", err
			}
			if !same {
				return "", &ExistsError{Name: o.Name, Commit: existing}
			}
			commit = existing
		}
	}
	switch existing {
	case commit:
	case "":
		// The empty old value has git refuse a ref that exists: of two
		// commands that create the same snapshot at once, one fails.
		if _, err := g.Output(ctx, "update-ref", ref, commit, ""); err != nil {
			return "", err
		}
	default:
		return "", &ExistsError{Name: o.Name, Commit: existing}
	}
	if err := describe(ctx, g, messages, description{ref: ref, commit: commit, head: head, merged: merged, existed: existing != ""}); err != nil {
		return commit, err
	}
	for _, warning := range warnings {
		if _, err := fmt.Fprintf(messages, "Warning: %s.\n", warning); err != nil {
			return commit, err
		}
	}
	return commit, nil
}

// mergeHeads returns the commits that the merge in progress merges into HEAD.
// There are none if no merge is in progress.
func mergeHeads(ctx context.Context, g git.Git) ([]string, error) {
	path, err := g.Output(ctx, "rev-parse", "--path-format=absolute", "--git-path", "MERGE_HEAD")
	if err != nil {
		return nil, err
	}
	// As the name of a commit, MERGE_HEAD is the first one alone. The file has
	// one on each line.
	heads, err := os.ReadFile(path) //nolint:gosec // G304: a file of the repository, as git names it
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	return strings.Fields(string(heads)), nil
}

// commitTree makes the commit of tree on top of parents and returns its id.
//
// The commit is signed if commit.gpgSign says so, as one of "git commit" is:
// "git commit-tree" leaves that variable to its caller.
func commitTree(ctx context.Context, g git.Git, tree string, parents []string, message string) (string, error) {
	sign, err := g.Output(ctx, "config", "--type=bool", "--default", "false", "--get", "commit.gpgSign")
	if err != nil {
		return "", err
	}
	args := []string{"commit-tree", tree, "-m", message}
	for _, parent := range parents {
		args = append(args, "-p", parent)
	}
	if sign == "true" {
		// Without a key, git takes user.signingKey, or else the committer.
		args = append(args, "-S")
	}
	return g.Output(ctx, args...)
}

// isCommitOf reports whether commit is one that commitTree makes of tree,
// parents and message.
func isCommitOf(ctx context.Context, g git.Git, commit, tree string, parents []string, message string) (bool, error) {
	object, err := g.Output(ctx, "cat-file", "commit", commit)
	if err != nil {
		return false, err
	}
	// The first empty line ends the header.
	header, recorded, _ := strings.Cut(object, "\n\n")
	var trees, recordedParents []string
	for line := range strings.SplitSeq(header, "\n") {
		// A line that continues the one before it, as those of a signature
		// do, starts with a space and so has no key.
		switch key, value, _ := strings.Cut(line, " "); key {
		case "tree":
			trees = append(trees, value)
		case "parent":
			recordedParents = append(recordedParents, value)
		}
	}
	// git ends a message with a newline if it has none, and Output leaves out
	// the last one of what git printed.
	return slices.Equal(trees, []string{tree}) && slices.Equal(recordedParents, parents) &&
		recorded == strings.TrimSuffix(message, "\n"), nil
}

// writeTree returns the tree that "git add --all" followed by "git
// write-tree" would write for the working tree at top, which g runs in, and
// leaves the index as it is. Unlike "git add", it also takes the submodules
// that .gitmodules has git ignore.
//
// A file whose index entry is marked assume-unchanged or skip-worktree goes
// in as the index records it: the index git works on starts as a copy of the
// real one.
func writeTree(ctx context.Context, g git.Git, top string) (string, error) {
	unmerged, err := g.OutputZ(ctx, "ls-files", "--unmerged", "-z")
	if err != nil {
		return "", err
	}
	if len(unmerged) > 0 {
		// "<mode> <object> <stage>\t<path>"
		_, path, _ := strings.Cut(unmerged[0], "\t")
		return "", fmt.Errorf("%s is unmerged, and a snapshot would record its conflict markers; resolve the conflicts first", git.Printable(path))
	}
	index, err := g.Output(ctx, "rev-parse", "--path-format=absolute", "--git-path", "index")
	if err != nil {
		return "", err
	}
	scratch, err := os.MkdirTemp("", "git-strand-snapshot-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(scratch) //nolint:errcheck // a directory of the system's for temporary files
	scratchIndex := filepath.Join(scratch, "index")
	if err := copyIndex(index, scratchIndex); err != nil {
		return "", err
	}
	// Only the commands from here on see the copy.
	g = g.WithEnv("GIT_INDEX_FILE=" + scratchIndex)
	// A repository inside the working tree is added as a commit, with a hint
	// about submodules. checkSubmodules says what to do about one.
	if _, err := g.Output(ctx, "-c", "advice.addEmbeddedRepo=false", "add", "--all"); err != nil {
		return "", err
	}
	if err := addSubmodules(ctx, g, top); err != nil {
		return "", err
	}
	return g.Output(ctx, "write-tree")
}

// copyIndex copies the index at from, if there is one, to the new file to.
//
// A copy keeps the cached stat data, so git reads only the files that
// changed. It also keeps the time the index was written: git trusts the stat
// data only of a file that is older than the index, and a copy dated now
// would hide an edit made right after the real index was written.
func copyIndex(from, to string) error {
	in, err := os.Open(from) //nolint:gosec // G304: the index of the repository, as git names it
	if errors.Is(err, fs.ErrNotExist) {
		return nil // git starts from an empty index
	} else if err != nil {
		return err
	}
	defer in.Close() //nolint:errcheck // opened for reading
	// Of the file that is open: git replaces the index by renaming a new one over it.
	info, err := in.Stat()
	if err != nil {
		return err
	}
	out, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600) //nolint:gosec // G304: a file in a directory made here
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close() // the copy error is the one to report
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	return os.Chtimes(to, time.Time{}, info.ModTime())
}

type description struct {
	ref, commit, head string
	// merged are the parents of the commit besides HEAD.
	merged []string
	// existed says that the snapshot was this commit before.
	existed bool
}

// describe tells messages which commit the snapshot is and what it has that
// HEAD lacks: the commits it merges, and files that nobody has committed, and
// so that nobody has reviewed. Past maxPathsListed the paths are counted.
func describe(ctx context.Context, g git.Git, messages io.Writer, d description) error {
	short, err := g.Output(ctx, "rev-parse", "--short", d.commit)
	if err != nil {
		return err
	}
	was := "Created " + d.ref + " at " + short
	if d.existed {
		was = d.ref + " is already " + short
	}
	if d.commit == d.head {
		_, err = fmt.Fprintf(messages, "%s, which is HEAD.\n", was)
		return err
	}
	// Without renames, every path has one status before it. git is asked for
	// the paths as they are: what it quotes is up to core.quotePath.
	changes, err := g.OutputZ(ctx, "diff", "--name-status", "--no-renames", "--ignore-submodules=none", "-z", d.head, d.commit, "--")
	if err != nil {
		return err
	}
	paths := make([]string, 0, len(changes)/2)
	for i := 0; i+1 < len(changes); i += 2 {
		paths = append(paths, changes[i]+"\t"+git.Printable(changes[i+1]))
	}
	// A line that counts a single path would only take the place of that path's own.
	if more := len(paths) - maxPathsListed; more > 1 {
		paths = append(paths[:maxPathsListed], fmt.Sprintf("%d more paths", more))
	}
	lines := make([]string, 0, len(d.merged)+len(paths))
	for _, other := range d.merged {
		short, err := g.Output(ctx, "rev-parse", "--short", other)
		if err != nil {
			return err
		}
		lines = append(lines, "the merge of "+short)
	}
	lines = append(lines, paths...)
	_, err = fmt.Fprintf(messages, "%s, which is HEAD and:\n  %s\n", was, strings.Join(lines, "\n  "))
	return err
}

// Names returns the names of the snapshots, sorted, by the commit that each
// snapshot is.
//
// A ref below the prefix whose name is none that Create takes is no snapshot:
// git takes more in the name of a ref, as bytes that are no UTF-8, and a fetch
// brings such a ref along.
func Names(ctx context.Context, g git.Git) (map[string][]string, error) {
	prefix, err := readPrefix(ctx, g)
	if err != nil {
		return nil, err
	}
	refs, err := g.Output(ctx, "for-each-ref", "--format=%(objectname) %(refname)", strings.TrimSuffix(prefix, "/"))
	if err != nil {
		return nil, err
	}
	names := make(map[string][]string)
	for line := range strings.Lines(refs) {
		commit, ref, _ := strings.Cut(strings.TrimSuffix(line, "\n"), " ")
		if name, below := strings.CutPrefix(ref, prefix); below && CheckName(name) == nil {
			names[commit] = append(names[commit], name)
		}
	}
	return names, nil
}

// Remove removes the refs of the snapshots and tells messages which commit
// each one was.
//
// It does not look for work that is lost with a snapshot: one that was not
// merged is what an experiment that failed leaves behind. Until git prunes
// it, the commit is still there for whoever has its id.
func Remove(ctx context.Context, g git.Git, names []string, messages io.Writer) error {
	type snapshot struct{ name, ref, commit string }
	prefix, err := readPrefix(ctx, g)
	if err != nil {
		return err
	}
	var snapshots []snapshot
	// All of them are looked up before the first one is removed.
	for _, name := range names {
		if slices.ContainsFunc(snapshots, func(s snapshot) bool { return s.name == name }) {
			continue
		}
		ref, err := checkedRef(ctx, g, prefix, name)
		if err != nil {
			return err
		}
		commit, err := g.RefValue(ctx, ref)
		if err != nil {
			return err
		}
		if commit == "" {
			return fmt.Errorf("there is no snapshot '%s': the repository has no %s", name, ref)
		}
		snapshots = append(snapshots, snapshot{name: name, ref: ref, commit: commit})
	}
	for _, s := range snapshots {
		// The old value has git refuse if the ref has changed since.
		if _, err := g.Output(ctx, "update-ref", "-d", s.ref, s.commit); err != nil {
			return err
		}
		if _, err := fmt.Fprintf(messages, "Removed %s (was %s)\n", s.ref, s.commit); err != nil {
			return err
		}
	}
	return nil
}
