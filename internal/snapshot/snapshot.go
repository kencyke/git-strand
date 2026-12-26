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

// refPrefix is outside refs/heads and refs/tags: a snapshot is not listed as
// a branch, and neither an ordinary fetch nor an ordinary push carries it.
const refPrefix = "refs/snapshots/"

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

// Ref returns the ref of the snapshot name.
func Ref(name string) string { return refPrefix + name }

// checkedRef returns the ref of the snapshot name, which can only be one
// below refPrefix.
func checkedRef(ctx context.Context, g git.Git, name string) (string, error) {
	if err := CheckName(name); err != nil {
		return "", err
	}
	ref := Ref(name)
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
// HEAD itself if the working tree has nothing that HEAD lacks.
//
// The commit has what "git add --all" would add. The branch, HEAD and the
// index are left as they are, and no hook runs.
//
// It tells messages what the snapshot has, and warns of each submodule that it
// moves to a commit that no remote is known to have.
//
// Asked again for a snapshot that exists, Create returns the same commit if
// the working tree, HEAD and the message are the same, and an ExistsError
// otherwise.
func Create(ctx context.Context, g git.Git, o CreateOptions, messages io.Writer) (string, error) {
	ref, err := checkedRef(ctx, g, o.Name)
	if err != nil {
		return "", err
	}
	top, err := g.Output(ctx, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", err
	}
	// From the top: ls-files lists only what is below the directory it runs in.
	g = g.In(top)
	head, err := g.Output(ctx, "rev-parse", "--verify", "--quiet", "HEAD^{commit}")
	if git.ExitedWith(err, 1) {
		return "", errors.New("there is no commit yet: a snapshot is a commit on top of HEAD")
	} else if err != nil {
		return "", err
	}

	tree, err := writeTree(ctx, g)
	if err != nil {
		return "", err
	}
	warnings, err := checkSubmodules(ctx, g, top, tree, head)
	if err != nil {
		return "", err
	}
	existing, err := g.Output(ctx, "rev-parse", "--verify", "--quiet", ref+"^{commit}")
	if err != nil && !git.ExitedWith(err, 1) {
		return "", err
	}
	headTree, err := g.Output(ctx, "rev-parse", "--verify", head+"^{tree}")
	if err != nil {
		return "", err
	}

	commit := head
	if tree != headTree {
		committer := g
		if existing != "" {
			// With the dates of the commit the snapshot is, git makes that
			// very commit again if everything else is the same too, and
			// another one if anything differs.
			dates, err := g.Output(ctx, "show", "--no-patch", "--no-show-signature", "--format=%ad%n%cd", "--date=raw", existing, "--")
			if err != nil {
				return "", err
			}
			authored, committed, _ := strings.Cut(dates, "\n")
			// "@" marks seconds since the epoch, which git otherwise takes
			// for something else when they are few.
			committer = g.WithEnv("GIT_AUTHOR_DATE=@"+authored, "GIT_COMMITTER_DATE=@"+committed)
		}
		message := cmp.Or(o.Message, "Snapshot "+o.Name)
		commit, err = committer.Output(ctx, "commit-tree", tree, "-p", head, "-m", message)
		if err != nil {
			return "", err
		}
	}
	if existing != "" && existing != commit {
		return "", &ExistsError{Name: o.Name, Commit: existing}
	}
	if existing == "" {
		// The empty old value has git refuse a ref that exists: of two
		// commands that create the same snapshot at once, one fails.
		if _, err := g.Output(ctx, "update-ref", ref, commit, ""); err != nil {
			return "", err
		}
	}
	if err := describe(ctx, g, messages, description{ref: ref, commit: commit, head: head, existed: existing != ""}); err != nil {
		return commit, err
	}
	for _, warning := range warnings {
		if _, err := fmt.Fprintf(messages, "Warning: %s.\n", warning); err != nil {
			return commit, err
		}
	}
	return commit, nil
}

// writeTree returns the tree that "git add --all" followed by "git
// write-tree" would write, and leaves the index as it is.
//
// A file whose index entry is marked assume-unchanged or skip-worktree goes
// in as the index records it: the index git works on starts as a copy of the
// real one.
func writeTree(ctx context.Context, g git.Git) (string, error) {
	unmerged, err := g.OutputZ(ctx, "ls-files", "--unmerged", "-z")
	if err != nil {
		return "", err
	}
	if len(unmerged) > 0 {
		// "<mode> <object> <stage>\t<path>"
		_, path, _ := strings.Cut(unmerged[0], "\t")
		return "", fmt.Errorf("%s is unmerged, and a snapshot would record its conflict markers; resolve the conflicts first", path)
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
	// Only these two commands see the copy.
	g = g.WithEnv("GIT_INDEX_FILE=" + scratchIndex)
	// A repository inside the working tree is added as a commit, with a hint
	// about submodules. checkSubmodules says what to do about one.
	if _, err := g.Output(ctx, "-c", "advice.addEmbeddedRepo=false", "add", "--all"); err != nil {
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
	// existed says that the snapshot was this commit before.
	existed bool
}

// describe tells messages which commit the snapshot is and what it has that
// HEAD lacks: files that nobody has committed, and so that nobody has reviewed.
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
	// Without renames, every line is one path.
	changes, err := g.Output(ctx, "diff", "--name-status", "--no-renames", "--ignore-submodules=none", d.head, d.commit, "--")
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(messages, "%s, which is HEAD and:\n  %s\n", was, strings.ReplaceAll(changes, "\n", "\n  "))
	return err
}

// Remove removes the refs of the snapshots and tells messages which commit
// each one was.
//
// It does not look for work that is lost with a snapshot: one that was not
// merged is what an experiment that failed leaves behind. Until git prunes
// it, the commit is still there for whoever has its id.
func Remove(ctx context.Context, g git.Git, names []string, messages io.Writer) error {
	type snapshot struct{ name, ref, commit string }
	var snapshots []snapshot
	// All of them are looked up before the first one is removed.
	for _, name := range names {
		if slices.ContainsFunc(snapshots, func(s snapshot) bool { return s.name == name }) {
			continue
		}
		ref, err := checkedRef(ctx, g, name)
		if err != nil {
			return err
		}
		commit, err := g.Output(ctx, "rev-parse", "--verify", "--quiet", ref)
		if git.ExitedWith(err, 1) {
			return fmt.Errorf("there is no snapshot '%s': the repository has no %s", name, ref)
		} else if err != nil {
			return err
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
