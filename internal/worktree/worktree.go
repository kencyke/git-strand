// Package worktree creates and removes linked worktrees that are ready to work
// in: their submodules are checked out and they have the ignored files that
// .worktreeinclude names.
//
// The worktrees are kept in one directory and are called by the name of their
// directory there.
package worktree

import (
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

	"github.com/kencyke/git-strand/internal/git"
	"github.com/kencyke/git-strand/internal/proc"
)

const (
	// dirConfig names the directory the worktrees are kept in. A relative
	// value is relative to the main working tree.
	dirConfig  = "strand.worktreeDir"
	defaultDir = ".worktrees"
)

// A name is one path component that git and a shell take as it is.
var validName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

// CheckName reports why name cannot be the name of a worktree.
func CheckName(name string) error {
	if !validName.MatchString(name) {
		return fmt.Errorf("invalid worktree name '%s': a name starts with a letter or a digit and has only letters, digits, '.', '_' and '-'", name)
	}
	return nil
}

// AddOptions say which worktree Add creates. What is set goes to "git worktree
// add" as it is, also an empty string: git says what it does not take.
type AddOptions struct {
	Name string
	// CommitIsh is what to check out. Without it, that is the branch called
	// Name. If it does not exist, git creates it from HEAD, or as
	// worktree.guessRemote says.
	CommitIsh *string
	// NewBranch, ResetBranch and Detach are -b, -B and --detach.
	NewBranch   *string
	ResetBranch *string
	Detach      bool
	// Lock and Reason are --lock and --reason: git locks the worktree as it
	// makes it, so that it is locked while Add does the rest.
	Lock   bool
	Reason *string
}

// IncompleteError reports a worktree that Add created and could not finish.
// The worktree is kept: what is missing can be long to redo.
type IncompleteError struct {
	Name string
	Path string
	// SubmodulesPending is set if what failed is the checkout of the
	// submodules, which git can continue.
	SubmodulesPending bool
	// Locked is set if the worktree was made with Lock. It is locked still,
	// and git removes it only once it is unlocked.
	Locked bool
	Err    error
}

func (e *IncompleteError) Error() string {
	return fmt.Sprintf("the worktree %s is incomplete: %v", e.Path, e.Err)
}

func (e *IncompleteError) Unwrap() error { return e.Err }

// Add creates a worktree as "git worktree add" does, copies the ignored files
// that .worktreeinclude names from the working tree g runs in, and checks out
// the submodules. It returns the path of the worktree.
//
// git clones each submodule from its remote. A commit that it does not get
// from there, as one that was made here and not pushed, is taken from the
// submodule of the working tree g runs in, or of the main working tree, if it
// is checked out there and has it.
//
// What git prints, and what Add has to say, goes to messages and to the
// standard error of g.
func Add(ctx context.Context, g git.Git, o AddOptions, messages io.Writer) (string, error) {
	if err := CheckName(o.Name); err != nil {
		return "", err
	}
	l, err := readLayout(ctx, g)
	if err != nil {
		return "", err
	}
	path := l.path(o.Name)
	if _, err := os.Lstat(path); err == nil {
		return "", fmt.Errorf("%s already exists", path)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	source, err := currentWorkingTree(ctx, g)
	if err != nil {
		return "", err
	}
	// Chosen before the worktree exists, so that a .worktreeinclude git cannot
	// read stops the command while there is nothing to clean up.
	files, err := selectIgnored(ctx, g, source, l.dir)
	if err != nil {
		return "", err
	}

	args := []string{"worktree", "add"}
	if o.NewBranch != nil {
		args = append(args, "-b", *o.NewBranch)
	}
	if o.ResetBranch != nil {
		args = append(args, "-B", *o.ResetBranch)
	}
	if o.Detach {
		args = append(args, "--detach")
	}
	if o.Lock {
		args = append(args, "--lock")
	}
	if o.Reason != nil {
		args = append(args, "--reason", *o.Reason)
	}
	args = append(args, "--", path)
	if o.CommitIsh != nil {
		args = append(args, *o.CommitIsh)
	}
	// Read again: choosing the files can take long, and a worktree of the name
	// that another command has made by now is not one that this command made.
	entries, err := worktreesOf(ctx, g)
	if err != nil {
		return "", err
	}
	l.linked = entries[1:]

	incomplete := &IncompleteError{Name: o.Name, Path: path, Locked: o.Lock}
	// Run where the user is: HEAD and <commit-ish> are theirs to mean.
	if err := g.StdoutToStderr().Run(ctx, args...); err != nil {
		// git keeps the worktree, locked if it was to be, where what fails is
		// the post-checkout hook. An interruption can be what ends the hook,
		// and the worktree is looked for, and ignored, all the same.
		after := context.WithoutCancel(ctx)
		if !l.created(after, g, o.Name) {
			return "", err
		}
		incomplete.Err = errors.Join(err, l.ensureIgnored(after, g, o.Name, messages))
		return "", incomplete
	}

	// Asked now that the worktree is there: of a path that does not exist, git
	// cannot tell whether a pattern for directories alone matches it.
	err = l.ensureIgnored(ctx, g, o.Name, messages)
	var created git.Git
	if err == nil {
		created, err = g.InOtherRepo(ctx, path)
	}
	if err == nil {
		err = files.copyTo(ctx, created, path, messages)
	}
	if err != nil {
		incomplete.Err = err
		return "", incomplete
	}
	others, err := workingTreesAt(ctx, created, source, l.main.path)
	if err == nil {
		err = checkOutSubmodules(ctx, created, path, others, messages)
	}
	if err != nil {
		incomplete.Err, incomplete.SubmodulesPending = err, true
		return "", incomplete
	}
	return path, nil
}

// Path returns the path of the worktree called name, as git lists it. It
// returns none where there is no worktree to open at that path: the directory
// is gone, or git finds no worktree in it. git still lists such a worktree.
// Nor does it return one where it cannot look whether a directory is there,
// as below a directory that became a file: that is the error then.
func Path(ctx context.Context, g git.Git, name string) (string, error) {
	if err := CheckName(name); err != nil {
		return "", err
	}
	l, err := readLayout(ctx, g)
	if err != nil {
		return "", err
	}
	target, err := l.named(name)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(target.path)
	gone := errors.Is(err, fs.ErrNotExist)
	switch {
	case gone && target.prunable:
		return "", fmt.Errorf("the directory of the worktree '%s' is gone, and git still lists it at %s; \"git strand worktree remove %s\" or \"git worktree prune\" takes it off the list", name, git.Printable(target.path), name)
	case gone:
		// As one that is locked, which git keeps on the list.
		return "", fmt.Errorf("git lists the worktree '%s' at %s, and no directory is there", name, git.Printable(target.path))
	case err == nil && !info.IsDir():
		// No command is named: Remove looks at what a worktree has, and
		// this is none.
		return "", fmt.Errorf("git lists the worktree '%s' at %s, and what is there is no directory", name, git.Printable(target.path))
	case target.prunable:
		// The directory is there, with whatever is in it, and is no
		// worktree: a git command in it is one in the worktree above.
		return "", fmt.Errorf("git lists the worktree '%s' at %s, and finds none there: %s", name, git.Printable(target.path), git.Printable(target.why))
	case err != nil:
		// Not known to be gone, and not known to be there. The error of the
		// system has the path as it is, so only what went wrong is taken.
		return "", fmt.Errorf("git lists the worktree '%s' at %s, which cannot be looked at: %w", name, git.Printable(target.path), proc.WithoutPath(err))
	}
	return target.path, nil
}

// entry is one record of "git worktree list --porcelain".
type entry struct {
	path string
	bare bool
	// prunable says that git finds nothing of the worktree where it was, and
	// why is what git says of that.
	prunable bool
	why      string
}

// layout is where the worktrees of the repository are.
type layout struct {
	// main is the main worktree, or the repository itself if it is bare.
	main entry
	// dir is the directory the worktrees made here are kept in, without
	// symbolic links: as git names a worktree there.
	dir    string
	linked []entry
	// mainUnknown says that git does not tell where the main working tree is,
	// as in a repository made with "git clone --separate-git-dir". The path of
	// main is then that of the repository.
	mainUnknown bool
}

func (l layout) path(name string) string { return filepath.Join(l.dir, name) }

// named returns the worktree that is called name: the one that git lists in
// the directory of the worktrees under that name.
//
// git lists a worktree by the path that it had, without symbolic links, when
// it was made or last repaired. A directory above it can have become a link
// since, as one that was moved and left a link behind. And the name can be
// that of a link to a worktree that was moved away. So the worktree is also
// the one whose path leads where the name does.
func (l layout) named(name string) (entry, error) {
	path := l.path(name)
	i := slices.IndexFunc(l.linked, func(e entry) bool { return e.path == path })
	if i < 0 {
		target := resolved(path)
		i = slices.IndexFunc(l.linked, func(e entry) bool { return resolved(e.path) == target })
	}
	if i < 0 {
		return entry{}, fmt.Errorf("there is no worktree '%s': git lists none at %s", name, path)
	}
	return l.linked[i], nil
}

// created reports whether git lists a worktree called name that is not among
// the linked ones of l.
func (l layout) created(ctx context.Context, g git.Git, name string) bool {
	if _, err := l.named(name); err == nil {
		return false
	}
	entries, err := worktreesOf(ctx, g)
	if err != nil {
		return false
	}
	l.linked = entries[1:]
	_, err = l.named(name)
	return err == nil
}

// worktreesOf lists the worktrees of the repository that g runs in. The first
// is the main one, or the repository itself if it is bare.
func worktreesOf(ctx context.Context, g git.Git) ([]entry, error) {
	records, err := g.OutputZ(ctx, "worktree", "list", "--porcelain", "-z")
	if err != nil {
		return nil, err
	}
	var entries []entry
	for _, record := range records {
		label, value, _ := strings.Cut(record, " ")
		switch {
		case label == "worktree":
			entries = append(entries, entry{path: value})
		case label == "bare" && len(entries) > 0:
			entries[len(entries)-1].bare = true
		case label == "prunable" && len(entries) > 0:
			entries[len(entries)-1].prunable, entries[len(entries)-1].why = true, value
		}
	}
	if len(entries) == 0 {
		return nil, errors.New("git lists no worktree of this repository")
	}
	return entries, nil
}

func readLayout(ctx context.Context, g git.Git) (layout, error) {
	entries, err := worktreesOf(ctx, g)
	if err != nil {
		return layout{}, err
	}
	main := entries[0]
	// Only a relative directory needs the answer.
	mainErr := main.findTop(ctx, g)

	dir, err := g.Output(ctx, "config", "--type=path", "--default", defaultDir, "--get", dirConfig)
	if err != nil {
		return layout{}, err
	}
	if !filepath.IsAbs(dir) {
		if mainErr != nil {
			return layout{}, fmt.Errorf("git does not tell where the main working tree is, which %s is relative to; set it to an absolute path: %w", dirConfig, mainErr)
		}
		dir = filepath.Join(main.path, dir)
	}
	// git names the main working tree and the worktrees without symbolic
	// links. The directory need not exist yet.
	dir = resolved(filepath.Clean(dir))
	if dir == main.path {
		return layout{}, fmt.Errorf("%s is %s itself; it must name a directory for the worktrees alone", dirConfig, main.path)
	}
	return layout{main: main, dir: dir, linked: entries[1:], mainUnknown: mainErr != nil}, nil
}

// findTop sets the path of the main worktree to the top of its working tree.
//
// git lists the main worktree as the directory of the repository without a
// "/.git" at its end. If the repository is elsewhere, as that of a submodule
// is, this is the repository itself, and only core.worktree there tells where
// the working tree is. A repository made with "git clone --separate-git-dir"
// has none, and the path is left as it is, with an error.
func (e *entry) findTop(ctx context.Context, g git.Git) error {
	if e.bare {
		return nil
	}
	listed, err := g.InOtherRepo(ctx, e.path)
	if err != nil {
		return err
	}
	top, err := listed.Output(ctx, "rev-parse", "--show-toplevel")
	if err != nil {
		return err
	}
	e.path = top
	return nil
}

// ensureIgnored makes git ignore the directory of the worktrees if it is
// inside the main working tree and git does not ignore the worktree name
// there, which exists. A worktree that git does not ignore shows up as
// untracked, and "git add --all" would record it as a repository embedded in
// this one.
//
// Where git does not tell where the main working tree is, nothing tells
// whether the directory is inside it, and ensureIgnored only says so.
func (l layout) ensureIgnored(ctx context.Context, g git.Git, name string, messages io.Writer) error {
	if l.main.bare {
		return nil
	}
	if l.mainUnknown {
		_, err := fmt.Fprintf(messages, "Warning: git does not tell where the main working tree is, so %s is not listed in info/exclude; have git ignore it if it is inside a working tree.\n", l.dir)
		return err
	}
	rel, err := filepath.Rel(l.main.path, l.dir)
	if err != nil || !filepath.IsLocal(rel) {
		return nil // kept outside the main working tree
	}
	rel = filepath.ToSlash(rel)
	main, err := g.InOtherRepo(ctx, l.main.path)
	if err != nil {
		return err
	}
	// With --verbose, git also answers with a pattern that shows the path.
	// The records are the file of the pattern, its line, the pattern and the
	// path.
	asked := "./" + rel + "/" + name + "\x00"
	match, err := main.WithStdin(strings.NewReader(asked)).OutputZ(ctx, "check-ignore", "--verbose", "--stdin", "-z")
	switch {
	case err != nil && !git.ExitedWith(err, 1):
		return err
	case err == nil && (len(match) < 3 || !strings.HasPrefix(match[2], "!")):
		return nil
	case err == nil && inWorkingTree(match[0]):
		// A line in info/exclude does not undo a pattern of a .gitignore,
		// which is where a list of what is allowed has such a pattern. It does
		// undo one of info/exclude itself and of core.excludesFile.
		_, err := fmt.Fprintf(messages, "Warning: git does not ignore %s: the pattern %s in %s shows it. It is not listed in info/exclude; have git ignore it.\n", l.dir, git.Printable(match[2]), git.Printable(match[0]))
		return err
	}

	exclude, err := main.Output(ctx, "rev-parse", "--path-format=absolute", "--git-path", "info/exclude")
	if err != nil {
		return err
	}
	pattern := "/" + escapePattern(rel) + "/"
	if err := appendLine(exclude, pattern); err != nil {
		return err
	}
	_, err = fmt.Fprintf(messages, "Added %s to %s, so that git ignores the worktrees.\n", pattern, exclude)
	return err
}

// inWorkingTree reports whether source, the file of a pattern as "git
// check-ignore" names it, is a .gitignore of the working tree. git names such
// a file by its path from the top of the working tree, and info/exclude and
// core.excludesFile by where they are.
func inWorkingTree(source string) bool {
	return !filepath.IsAbs(source) && filepath.Base(source) == ".gitignore"
}

// escapePattern makes path match only itself as a gitignore pattern.
func escapePattern(path string) string {
	return strings.NewReplacer(`\`, `\\`, `*`, `\*`, `?`, `\?`, `[`, `\[`).Replace(path)
}

// appendLine adds line to the text file at path, which need not exist.
func appendLine(path, line string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o777); err != nil { //nolint:gosec // G301: a directory in the repository, created as git does: the umask decides
		return err
	}
	old, err := os.ReadFile(path) //nolint:gosec // G304: the path is the repository's info/exclude, as git names it
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if len(old) > 0 && old[len(old)-1] != '\n' {
		line = "\n" + line
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o666) //nolint:gosec // G302, G304: created as git creates the file, and the umask decides
	if err != nil {
		return err
	}
	if _, err := f.WriteString(line + "\n"); err != nil {
		_ = f.Close() // the write error is the one to report
		return err
	}
	return f.Close()
}

// currentWorkingTree returns the top of the working tree g runs in, or "" if
// it runs in none, as in a bare repository.
func currentWorkingTree(ctx context.Context, g git.Git) (string, error) {
	inside, err := g.Output(ctx, "rev-parse", "--is-inside-work-tree")
	if err != nil {
		return "", err
	}
	if inside != "true" {
		return "", nil
	}
	return g.Output(ctx, "rev-parse", "--show-toplevel")
}
