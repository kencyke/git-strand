package worktree

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/kencyke/git-strand/internal/git"
)

// includeFile lists, in the syntax of .gitignore, the ignored files that a
// new worktree gets. Other tools that create worktrees read the same file.
const includeFile = ".worktreeinclude"

// ignoredFiles are the files of one working tree to copy into a new worktree.
type ignoredFiles struct {
	// source is the top of the working tree; empty if there is none.
	source string
	// listed says that the working tree has a .worktreeinclude.
	listed bool
	// paths are relative to source, with slashes.
	paths []string
}

// selectIgnored returns the files of the working tree at source that match a
// pattern of its .worktreeinclude and that git ignores.
//
// git does all the matching: the patterns mean what they mean in a .gitignore,
// and tracked files are left out because git lists them in neither step.
func selectIgnored(ctx context.Context, g git.Git, source string) (ignoredFiles, error) {
	files := ignoredFiles{source: source}
	if source == "" {
		return files, nil
	}
	include := filepath.Join(source, includeFile)
	if _, err := os.Stat(include); errors.Is(err, fs.ErrNotExist) {
		return files, nil
	} else if err != nil {
		return files, err
	}
	files.listed = true

	top, err := g.AtTop(ctx, source)
	if err != nil {
		return files, err
	}
	// The untracked files that the patterns match. git does not descend into
	// the worktrees and the submodules inside the working tree: they are
	// repositories of their own.
	matched, err := top.OutputZ(ctx, "ls-files", "--others", "--ignored", "--exclude-from="+include, "-z")
	if err != nil || len(matched) == 0 {
		return files, err
	}
	// Of those, the ones that git ignores.
	files.paths, err = ignoredOf(ctx, top, matched)
	return files, err
}

// ignoredOf returns those of paths that git ignores in the working tree that
// top runs at the top of. A file that is tracked there is not one of them.
func ignoredOf(ctx context.Context, top git.Git, paths []string) ([]string, error) {
	if len(paths) == 0 {
		return nil, nil
	}
	// git reads each path as a pathspec, and one that starts with a colon as
	// one with magic: it would answer for "memory:" when asked about
	// ":memory:". After "./" it takes the path as it is.
	var input strings.Builder
	for _, path := range paths {
		input.WriteString("./" + path + "\x00")
	}
	ignored, err := top.WithStdin(strings.NewReader(input.String())).OutputZ(ctx, "check-ignore", "--stdin", "-z")
	if git.ExitedWith(err, 1) {
		return nil, nil // git ignores none of them
	}
	for i, path := range ignored {
		ignored[i] = strings.TrimPrefix(path, "./")
	}
	return ignored, err
}

// copyTo copies the files into the new worktree at dest, which created runs
// in, and tells messages how many, and which ones it left out.
func (f ignoredFiles) copyTo(ctx context.Context, created git.Git, dest string, messages io.Writer) error {
	if !f.listed {
		return nil
	}
	copied := 0
	if len(f.paths) > 0 {
		// Roots keep every read inside the working tree and every write
		// inside the worktree, whatever the checked-out commit has there.
		from, err := os.OpenRoot(f.source)
		if err != nil {
			return err
		}
		defer from.Close() //nolint:errcheck // opened for reading
		to, err := os.OpenRoot(dest)
		if err != nil {
			return err
		}
		defer to.Close() //nolint:errcheck // a directory handle; the files are closed where they are written
		leftOut, err := f.copyAll(ctx, created, &copier{from: from, to: to, reach: make(map[string]fs.FileMode)})
		if err != nil {
			return err
		}
		for _, path := range f.paths {
			why, ok := leftOut[path]
			if !ok {
				copied++
				continue
			}
			if _, err := fmt.Fprintf(messages, "warning: not copying %s: %s\n", git.Printable(path), why); err != nil {
				return err
			}
		}
	}
	noun := "files"
	if copied == 1 {
		noun = "file"
	}
	_, err := fmt.Fprintf(messages, "Copied %d ignored %s that %s names.\n", copied, noun, includeFile)
	return err
}

// notIgnored is why a file is left out that the new worktree would show as
// untracked.
const notIgnored = "git does not ignore it in the worktree"

// copyAll copies the files to the new worktree, which created runs in, and
// returns those that it left out, each with the reason.
//
// The worktree is at another commit than the working tree that the files are
// from. That commit can track something where a file would go. And it can
// lack the .gitignore that hides the file: the copy would be untracked there,
// and "git add --all" would commit a secret. So a file is copied only to
// where git ignores it.
func (f ignoredFiles) copyAll(ctx context.Context, created git.Git, c *copier) (map[string]string, error) {
	submodules, err := submodulePaths(ctx, created)
	if err != nil {
		return nil, err
	}
	leftOut := make(map[string]string)
	var rules, others []string
	for _, path := range f.paths {
		why, err := obstacle(c.from, c.to, submodules, path)
		switch {
		case err != nil:
			return nil, fmt.Errorf("copying %s: %w", git.Printable(path), err)
		case why != "":
			leftOut[path] = why
		// A file system that folds case hands git the file under any spelling.
		case strings.EqualFold(filepath.Base(path), ".gitignore"):
			rules = append(rules, path)
		default:
			others = append(others, path)
		}
	}
	// What git ignores is also up to the .gitignore files among the copies,
	// as the one that a tool puts into the directory it makes, so they go
	// first. One that git does not ignore goes again, and git is asked once
	// more, as the answers were given with it.
	for _, path := range rules {
		if err := c.copyFile(filepath.FromSlash(path)); err != nil {
			return nil, fmt.Errorf("copying %s: %w", git.Printable(path), err)
		}
	}
	for {
		// git is asked only about the paths that nothing is in the way of:
		// it answers for none if one of them is behind a symbolic link or in
		// a submodule.
		ignored, err := ignoredOf(ctx, created, slices.Concat(rules, others))
		if err != nil {
			return nil, err
		}
		isIgnored := make(map[string]bool, len(ignored))
		for _, path := range ignored {
			isIgnored[path] = true
		}
		kept := make([]string, 0, len(rules))
		for _, path := range rules {
			if isIgnored[path] {
				kept = append(kept, path)
				continue
			}
			if err := removeCopy(c.to, filepath.FromSlash(path)); err != nil {
				return nil, err
			}
			leftOut[path] = notIgnored
		}
		if len(kept) < len(rules) {
			rules = kept
			continue
		}
		for _, path := range others {
			if !isIgnored[path] {
				leftOut[path] = notIgnored
				continue
			}
			if err := c.copyFile(filepath.FromSlash(path)); err != nil {
				return nil, fmt.Errorf("copying %s: %w", git.Printable(path), err)
			}
		}
		return leftOut, nil
	}
}

// removeCopy removes the copy at name from the worktree, and the directories
// that were made for it alone.
func removeCopy(to *os.Root, name string) error {
	if err := to.Remove(name); err != nil {
		return err
	}
	// Only a directory with nothing in it goes. The checkout makes none but
	// that of a submodule, which no copy is in.
	for dir := filepath.Dir(name); dir != "."; dir = filepath.Dir(dir) {
		if to.Remove(dir) != nil {
			break
		}
	}
	return nil
}

// submodulePaths returns the paths, with slashes, that the index of the
// working tree that top runs in has a submodule at, checked out or not.
func submodulePaths(ctx context.Context, top git.Git) ([]string, error) {
	entries, err := top.OutputZ(ctx, "ls-files", "--stage", "-z")
	if err != nil {
		return nil, err
	}
	var paths []string
	for _, entry := range entries {
		// "<mode> <object> <stage>\t<path>"
		meta, path, _ := strings.Cut(entry, "\t")
		if strings.HasPrefix(meta, git.GitlinkMode+" ") {
			paths = append(paths, path)
		}
	}
	return paths, nil
}

// obstacle returns why the file at path, with slashes, cannot go to the same
// path in the worktree: what the file is, or what the worktree has there. It
// is empty if nothing is in the way. submodules are the paths that the
// worktree has a submodule at.
func obstacle(from, to *os.Root, submodules []string, path string) (string, error) {
	name := filepath.FromSlash(path)
	info, err := from.Lstat(name)
	if err != nil {
		return "", err
	}
	// git lists a repository inside the working tree as one directory.
	if !info.Mode().IsRegular() && info.Mode()&fs.ModeSymlink == 0 {
		return "it is not a file or a symbolic link", nil
	}
	// The directory of a submodule is empty until git clones the submodule,
	// which it does not do into a directory that has a file.
	for _, submodule := range submodules {
		if path == submodule || strings.HasPrefix(path, submodule+"/") {
			return "the worktree has a submodule there", nil
		}
	}
	// From the top down, so that each directory is looked at where it is and
	// not where a symbolic link above it leads: a file written through a link
	// lands at a path that nothing has git ignore.
	for i, c := range name {
		if c != filepath.Separator {
			continue
		}
		switch info, err := to.Lstat(name[:i]); {
		case errors.Is(err, fs.ErrNotExist):
			return "", nil // and nothing below it
		case err != nil:
			return "", err
		case info.Mode()&fs.ModeSymlink != 0:
			return "the worktree has a symbolic link where its directory would be", nil
		case !info.IsDir():
			return "the worktree has a file where its directory would be", nil
		}
	}
	if _, err := to.Lstat(name); err == nil {
		return "the worktree has a file of that name", nil
	} else if !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	return "", nil
}

// copier copies files of a working tree to the same paths in a new worktree.
//
// A copy is open to nobody whom the original is closed to. A file that the
// group or others may read can be in a directory that does not let them
// through, and the worktree has another directory there: one that the
// checkout made, as open as the umask has it. And a copy is in the group of
// whoever makes it, or in that of its directory, which need not be the group
// that the original is open to.
type copier struct {
	from, to *os.Root
	// reach has what within has found.
	reach map[string]fs.FileMode
}

// within returns the permission bits that a file in the directory dir of the
// working tree can have for those who get to it: none for the group, or for
// others, if dir or a directory above it, up to the top of the working tree,
// does not let them through.
func (c *copier) within(dir string) (fs.FileMode, error) {
	if bits, ok := c.reach[dir]; ok {
		return bits, nil
	}
	bits := fs.ModePerm
	if dir != "." {
		var err error
		if bits, err = c.within(filepath.Dir(dir)); err != nil {
			return 0, err
		}
	}
	info, err := c.from.Lstat(dir)
	if err != nil {
		return 0, err
	}
	if info.Mode()&0o010 == 0 {
		bits &^= 0o070
	}
	if info.Mode()&0o001 == 0 {
		bits &^= 0o007
	}
	c.reach[dir] = bits
	return bits, nil
}

// copyFile copies one regular file or symbolic link to where the worktree
// has nothing in its way.
func (c *copier) copyFile(name string) error {
	info, err := c.from.Lstat(name)
	if err != nil {
		return err
	}
	if err := c.makeDirs(filepath.Dir(name)); err != nil {
		return err
	}
	if info.Mode()&fs.ModeSymlink != 0 {
		target, err := c.from.Readlink(name)
		if err != nil {
			return err
		}
		return c.to.Symlink(target, name)
	}
	bits, err := c.within(filepath.Dir(name))
	if err != nil {
		return err
	}
	in, err := c.from.Open(name)
	if err != nil {
		return err
	}
	defer in.Close() //nolint:errcheck // opened for reading
	out, err := c.to.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, info.Mode().Perm()&bits)
	if err != nil {
		return err
	}
	// While the file has nothing in it.
	err = closeToAnotherGroup(info, out.Stat, out.Chmod)
	if err == nil {
		_, err = io.Copy(out, in)
	}
	if err != nil {
		_ = out.Close() // the error so far is the one to report
		return err
	}
	return out.Close()
}

// closeToAnotherGroup takes the permission bits for the group from a copy
// whose group is not that of original. stat and chmod are those of the copy.
//
// The group is not changed: its members are the ones the original is open
// to, and the user need not be one of them.
func closeToAnotherGroup(original fs.FileInfo, stat func() (fs.FileInfo, error), chmod func(fs.FileMode) error) error {
	made, err := stat()
	if err != nil {
		return err
	}
	if made.Mode()&0o070 == 0 {
		return nil
	}
	was, ok := groupOf(original)
	if is, also := groupOf(made); ok && also && was == is {
		return nil
	}
	// With the bits that are not permissions, as the one that has a directory
	// hand its group to what is made in it.
	return chmod(made.Mode() &^ 0o070)
}

// groupOf returns the group of the file that info is of, if the system has
// one for it.
func groupOf(info fs.FileInfo) (uint32, bool) {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, false
	}
	return stat.Gid, true
}

// makeDirs creates the directory dir of the worktree, and those above it,
// where the worktree lacks them. Each one has the mode of the directory that
// it is a copy of, as far as those above that one let anybody through, so
// that it lets in nobody whom the original keeps out, and none of them to a
// group that is not the one of the original. The umask takes away more. The
// owner can always write, as the files are still to come.
//
// A directory that the worktree has is left as it is: git made it.
func (c *copier) makeDirs(dir string) error {
	if dir == "." {
		return nil
	}
	switch info, err := c.to.Lstat(dir); {
	case err == nil && info.IsDir():
		return nil
	case err == nil:
		return fmt.Errorf("%s is not a directory", dir)
	case !errors.Is(err, fs.ErrNotExist):
		return err
	}
	if err := c.makeDirs(filepath.Dir(dir)); err != nil {
		return err
	}
	info, err := c.from.Lstat(dir)
	if err != nil {
		return err
	}
	bits, err := c.within(filepath.Dir(dir))
	if err != nil {
		return err
	}
	if err := c.to.Mkdir(dir, (info.Mode().Perm()|0o700)&bits); err != nil {
		return err
	}
	return closeToAnotherGroup(info,
		func() (fs.FileInfo, error) { return c.to.Lstat(dir) },
		func(mode fs.FileMode) error { return c.to.Chmod(dir, mode) })
}
