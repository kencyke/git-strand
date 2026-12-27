package worktree

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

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
	input := strings.NewReader(strings.Join(matched, "\x00") + "\x00")
	files.paths, err = top.WithStdin(input).OutputZ(ctx, "check-ignore", "--stdin", "-z")
	if git.ExitedWith(err, 1) {
		return files, nil // git ignores none of them
	}
	return files, err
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
		submodules, err := submodulePaths(ctx, created)
		if err != nil {
			return err
		}
		for _, path := range f.paths {
			why, err := obstacle(from, to, submodules, path)
			if err == nil && why == "" {
				err = copyFile(from, to, filepath.FromSlash(path))
			}
			if err != nil {
				return fmt.Errorf("copying %s: %w", path, err)
			}
			if why != "" {
				if _, err := fmt.Fprintf(messages, "warning: not copying %s: %s\n", path, why); err != nil {
					return err
				}
				continue
			}
			copied++
		}
	}
	noun := "files"
	if copied == 1 {
		noun = "file"
	}
	_, err := fmt.Fprintf(messages, "Copied %d ignored %s that %s names.\n", copied, noun, includeFile)
	return err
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

// copyFile copies one regular file or symbolic link to where the worktree
// has nothing in its way.
func copyFile(from, to *os.Root, name string) error {
	info, err := from.Lstat(name)
	if err != nil {
		return err
	}
	if dir := filepath.Dir(name); dir != "." {
		// As git creates the directories of a checkout: the umask decides.
		if err := to.MkdirAll(dir, 0o777); err != nil {
			return err
		}
	}
	if info.Mode()&fs.ModeSymlink != 0 {
		target, err := from.Readlink(name)
		if err != nil {
			return err
		}
		return to.Symlink(target, name)
	}
	in, err := from.Open(name)
	if err != nil {
		return err
	}
	defer in.Close() //nolint:errcheck // opened for reading
	out, err := to.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, info.Mode().Perm())
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close() // the copy error is the one to report
		return err
	}
	return out.Close()
}
