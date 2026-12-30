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

	"github.com/kencyke/git-strand/internal/git"
	"github.com/kencyke/git-strand/internal/proc"
)

// includeFile lists, in the syntax of .gitignore, the ignored files that a
// new worktree gets. Claude Code reads the same file for the worktrees that
// it makes.
const includeFile = ".worktreeinclude"

// maxIncludeBytes is the size from which a .worktreeinclude is refused. git
// takes no file of patterns of that size either, so no file that git does the
// matching with is refused here, and what is read of one has a bound: a commit
// can have a file of any size at little cost, or a link to one.
const maxIncludeBytes = 100 << 20

// maxPathspecBytes bounds the paths that one git command gets as arguments.
// Systems allow at least four times as much for a command line.
const maxPathspecBytes = 64 << 10

// ignoredFiles are the files of one working tree to copy into a new worktree.
type ignoredFiles struct {
	// source is the top of the working tree; empty if there is none.
	source string
	// listed says that the working tree has a .worktreeinclude.
	listed bool
	// paths are relative to source, with slashes.
	paths []string
}

// selectIgnored returns the files of the working tree at source that git
// ignores and that a pattern of its .worktreeinclude matches. Nothing in
// worktrees, the directory of the worktrees, is one of them.
//
// What git ignores is taken as git lists it: a file, or a directory that a
// pattern ignores as a whole, as node_modules. git does not look into such a
// directory, and a pattern is tried on the directory alone: if it matches,
// all of the directory is copied. Only a pattern with a path that starts
// with a name, as vendor/**/config.json, leads into it as into any other:
// it says which directory at the top of the working tree to look into.
//
// git does all the matching, so the patterns mean what they mean in a
// .gitignore, and a tracked file is never listed.
func selectIgnored(ctx context.Context, g git.Git, source, worktrees string) (ignoredFiles, error) {
	files := ignoredFiles{source: source}
	if source == "" {
		return files, nil
	}
	include := filepath.Join(source, includeFile)
	// A link is followed, as git follows it. What it leads to can be without
	// an end, as /dev/zero, or never answer, as a pipe: only a file is read.
	info, err := os.Stat(include)
	if errors.Is(err, fs.ErrNotExist) {
		return files, nil
	} else if err != nil {
		return files, err
	}
	if !info.Mode().IsRegular() {
		return files, fmt.Errorf("%s is not a regular file", include)
	}
	patterns, err := readIncludeFile(include)
	if err != nil {
		return files, err
	}
	files.listed = true

	top, err := g.AtTop(ctx, source)
	if err != nil {
		return files, err
	}
	kept := func(path string) bool { return true }
	if rel, err := filepath.Rel(source, worktrees); err == nil && filepath.IsLocal(rel) {
		inside := filepath.ToSlash(rel) + "/"
		kept = func(path string) bool { return !strings.HasPrefix(path, inside) }
	}
	// Without renames, every record is one path: "!! <path>" for what git
	// ignores, and a directory has a slash at its end. git looks into no
	// submodule, and into no worktree: they are repositories of their own.
	records, err := top.WithEnv("GIT_OPTIONAL_LOCKS=0").OutputZ(ctx, "status", "--porcelain=v1", "-z", "--no-renames", "--ignored=matching", "--untracked-files=all", "--ignore-submodules=all")
	if err != nil {
		return files, err
	}
	ignored := make(map[string]bool)
	var dirs []string
	for _, record := range records {
		path, ok := strings.CutPrefix(record, "!! ")
		switch {
		case !ok || !kept(path):
		case strings.HasSuffix(path, "/"):
			dirs = append(dirs, path)
		default:
			ignored[path] = true
		}
	}

	if len(ignored) > 0 {
		// The untracked files that the patterns match, which git lists as
		// ignored when the patterns are taken for those of a .gitignore.
		matched, err := top.OutputZ(ctx, slices.Concat([]string{"ls-files", "--others", "--ignored", "--exclude-from=" + include, "-z"}, outside(dirs))...)
		if err != nil {
			return files, err
		}
		for _, path := range matched {
			if ignored[path] {
				files.paths = append(files.paths, path)
			}
		}
	}

	// Of an untracked directory that the patterns do not match, git lists the
	// name, or what is in it if something there is tracked.
	unmatched, err := listIn(ctx, top, []string{"ls-files", "--others", "--directory", "--exclude-from=" + include, "-z"}, dirs)
	if err != nil {
		return files, err
	}
	closed := make(map[string]bool)
	for _, path := range unmatched {
		for _, dir := range dirs {
			if strings.HasPrefix(path, dir) {
				closed[dir] = true
			}
		}
	}
	whole := slices.DeleteFunc(slices.Clone(dirs), func(dir string) bool { return closed[dir] })
	contents, err := listIn(ctx, top, []string{"ls-files", "--others", "-z"}, whole)
	if err != nil {
		return files, err
	}
	files.paths = append(files.paths, contents...)

	rest := slices.DeleteFunc(dirs, func(dir string) bool { return !closed[dir] })
	if paths, found := pathPatterns(string(patterns)); found && len(rest) > 0 {
		reached, err := listMatches(ctx, top, paths, rest)
		if err != nil {
			return files, err
		}
		files.paths = append(files.paths, reached...)
	}

	files.paths = slices.DeleteFunc(files.paths, func(path string) bool { return !kept(path) })
	slices.Sort(files.paths)
	return files, nil
}

// readIncludeFile returns what the .worktreeinclude at path has. The size
// that the system gives for a file is not relied on: the read itself ends.
func readIncludeFile(path string) ([]byte, error) {
	f, err := os.Open(path) //nolint:gosec // G304: the .worktreeinclude of the working tree
	if err != nil {
		return nil, err
	}
	defer f.Close() //nolint:errcheck // opened for reading
	patterns, err := io.ReadAll(io.LimitReader(f, maxIncludeBytes))
	if err != nil {
		return nil, err
	}
	if len(patterns) >= maxIncludeBytes {
		return nil, fmt.Errorf("%s is too large: git takes no file of patterns of %d MiB or more", path, maxIncludeBytes>>20)
	}
	return patterns, nil
}

// outside returns the pathspecs that keep git out of dirs, which have a slash
// at their end. There are none if they are too many for a command line: git
// then lists what is in them as well.
func outside(dirs []string) []string {
	specs := []string{"--", "."}
	size := 0
	for _, dir := range dirs {
		spec := ":(exclude,literal)" + strings.TrimSuffix(dir, "/")
		if size += len(spec) + 1; size > maxPathspecBytes {
			return nil
		}
		specs = append(specs, spec)
	}
	return specs
}

// listIn runs git, which top runs at the top of a working tree, with args,
// and returns the records that it prints for paths, which are taken as they
// are. It runs git more than once if the paths are too many for a command
// line, and not at all without paths.
func listIn(ctx context.Context, top git.Git, args, paths []string) ([]string, error) {
	// git.Git leaves out the other variables for pathspecs, which git refuses
	// together with this one.
	top = top.WithEnv("GIT_LITERAL_PATHSPECS=1")
	var listed []string
	for len(paths) > 0 {
		n, size := 0, 0
		for n < len(paths) && (n == 0 || size+len(paths[n]) < maxPathspecBytes) {
			size += len(paths[n]) + 1
			n++
		}
		records, err := top.OutputZ(ctx, slices.Concat(args, []string{"--"}, paths[:n])...)
		if err != nil {
			return nil, err
		}
		listed = append(listed, records...)
		paths = paths[n:]
	}
	return listed, nil
}

// listMatches returns the untracked files in dirs that patterns, the lines of
// a file in the syntax of .gitignore, match. git reads the lines from a file.
func listMatches(ctx context.Context, top git.Git, patterns string, dirs []string) ([]string, error) {
	file, err := os.CreateTemp("", "git-strand-include-")
	if err != nil {
		return nil, err
	}
	defer os.Remove(file.Name()) //nolint:errcheck // a file in the directory of the system's for temporary files
	if _, err := file.WriteString(patterns); err != nil {
		_ = file.Close() // the write error is the one to report
		return nil, err
	}
	if err := file.Close(); err != nil {
		return nil, err
	}
	return listIn(ctx, top, []string{"ls-files", "--others", "--ignored", "--exclude-from=" + file.Name(), "-z"}, dirs)
}

// pathPatterns returns the lines of a .worktreeinclude without the patterns
// that name no directory at the top of the working tree, and whether a
// pattern that names one is left. The lines are as they were, for git to
// read.
//
// A pattern names one if something follows its first slash and nothing
// before that slash is a wildcard: neither "name" nor "name/" does, and
// neither does "*/name" nor "**/name", which means what "name" means. A slash
// at the very start is not counted. A backslash is taken for a wildcard, as
// it stands before one that is meant as it is. A pattern that takes files
// back, with "!", stays in any case: it copies nothing.
func pathPatterns(content string) (lines string, found bool) {
	var kept strings.Builder
	for line := range strings.Lines(content) {
		// git leaves these out of a pattern as well.
		pattern := strings.TrimRight(strings.TrimRight(line, "\r\n"), " ")
		if pattern == "" || strings.HasPrefix(pattern, "#") {
			continue
		}
		pattern, negated := strings.CutPrefix(pattern, "!")
		first, rest, _ := strings.Cut(strings.TrimPrefix(pattern, "/"), "/")
		named := rest != "" && !strings.ContainsAny(first, `*?[\`)
		if !named && !negated {
			continue
		}
		found = found || !negated
		kept.WriteString(strings.TrimRight(line, "\r\n") + "\n")
	}
	return kept.String(), found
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
		leftOut, err := f.copyAll(ctx, created, &copier{from: from, to: to, reach: make(map[reached]fs.FileMode)})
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
			return nil, copyError(path, err)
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
			return nil, copyError(path, err)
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
				return nil, copyError(path, err)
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
				return nil, copyError(path, err)
			}
		}
		return leftOut, nil
	}
}

// copyError says that the copy of the file at path failed with err. An error
// of the system has the name of the file as it is, so only what went wrong
// is taken from it.
func copyError(path string, err error) error {
	return fmt.Errorf("copying %s: %w", git.Printable(path), proc.WithoutPath(err))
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
// of the original, nor that of the directories above the original.
type copier struct {
	from, to *os.Root
	// group is the group of the copy made last, which the next one is taken
	// to get as well.
	group group
	// reach has what within has found.
	reach map[reached]fs.FileMode
}

// group is the group of a file, if the system has one for it.
type group struct {
	id    uint32
	known bool
}

// is reports whether g is known to be other.
func (g group) is(other group) bool { return g.known && g == other }

// reached is a directory of the working tree, for a copy in a group.
type reached struct {
	dir   string
	group group
}

// within returns the permission bits that a copy in the group g, of a file in
// the directory dir of the working tree, can have: none for the group, or for
// others, if dir or a directory above it, up to the top of the working tree,
// does not let them through to the original.
//
// A directory lets its own group through by one bit and all others by
// another. Where its group is not g, both kinds of people are among those
// that g has and among those that it lacks, so both bits have to be there.
func (c *copier) within(dir string, g group) (fs.FileMode, error) {
	key := reached{dir: dir, group: g}
	if bits, ok := c.reach[key]; ok {
		return bits, nil
	}
	bits := fs.ModePerm
	if dir != "." {
		var err error
		if bits, err = c.within(filepath.Dir(dir), g); err != nil {
			return 0, err
		}
	}
	info, err := c.from.Lstat(dir)
	if err != nil {
		return 0, err
	}
	forGroup, forOthers := info.Mode()&0o010 != 0, info.Mode()&0o001 != 0
	if !g.is(groupOf(info)) {
		forGroup = forGroup && forOthers
		forOthers = forGroup
	}
	if !forGroup {
		bits &^= 0o070
	}
	if !forOthers {
		bits &^= 0o007
	}
	c.reach[key] = bits
	return bits, nil
}

// mode returns the permission bits of a copy in the group g of what info is
// of, a file or a directory in the directory dir of the working tree.
func (c *copier) mode(info fs.FileInfo, dir string, g group) (fs.FileMode, error) {
	perm := info.Mode().Perm()
	if !g.is(groupOf(info)) {
		// As for a directory in within: the group of the copy and the others
		// each get what the original gives to its group and to others alike.
		both := perm >> 3 & perm & 0o007
		perm = perm&0o700 | both<<3 | both
	}
	bits, err := c.within(dir, g)
	return perm & bits, err
}

// settle makes the copy of what info is of, in the directory dir of the
// working tree, with create, which gets the mode and returns what it made.
// owner are bits that the copy has in any case.
//
// The mode is up to the group of the copy, which the system chooses as it
// makes the file: that of the user or that of the directory. So the copy is
// made for the group of the one before. If it is in another one, and so has
// a mode that is not right for it, undo removes it and it is made once more.
// Its mode is not changed instead: who has opened a file while it was open to
// them reads what is written to it later.
func (c *copier) settle(info fs.FileInfo, dir string, owner fs.FileMode, create func(fs.FileMode) (fs.FileInfo, error), undo func() error) error {
	for range 2 {
		mode, err := c.mode(info, dir, c.group)
		if err != nil {
			return err
		}
		made, err := create(mode | owner)
		if err != nil {
			return err
		}
		c.group = groupOf(made)
		right, err := c.mode(info, dir, c.group)
		if err != nil {
			return err
		}
		if right == mode {
			return nil
		}
		if err := undo(); err != nil {
			return err
		}
	}
	return errors.New("the group of the copy is another one each time it is made")
}

// copyFile copies one regular file or symbolic link to where the worktree
// has nothing in its way.
func (c *copier) copyFile(name string) error {
	info, err := c.from.Lstat(name)
	if err != nil {
		return err
	}
	dir := filepath.Dir(name)
	if err := c.makeDirs(dir); err != nil {
		return err
	}
	if info.Mode()&fs.ModeSymlink != 0 {
		target, err := c.from.Readlink(name)
		if err != nil {
			return err
		}
		return c.to.Symlink(target, name)
	}
	in, err := c.from.Open(name)
	if err != nil {
		return err
	}
	defer in.Close() //nolint:errcheck // opened for reading
	var out *os.File
	err = c.settle(info, dir, 0,
		func(mode fs.FileMode) (fs.FileInfo, error) {
			var err error
			if out, err = c.to.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode); err != nil {
				return nil, err
			}
			made, err := out.Stat()
			if err != nil {
				_ = out.Close() // the error of Stat is the one to report
			}
			return made, err
		},
		func() error {
			_ = out.Close() // nothing was written
			return c.to.Remove(name)
		})
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close() // the copy error is the one to report
		return err
	}
	return out.Close()
}

// makeDirs creates the directory dir of the worktree, and those above it,
// where the worktree lacks them. Each one is the copy of a directory, with
// its mode as mode has it, less what the umask takes away. The owner can
// always write, as the files are still to come.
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
		return errors.New("a directory above it is not one in the worktree")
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
	return c.settle(info, filepath.Dir(dir), 0o700,
		func(mode fs.FileMode) (fs.FileInfo, error) {
			if err := c.to.Mkdir(dir, mode); err != nil {
				return nil, err
			}
			return c.to.Lstat(dir)
		},
		func() error { return c.to.Remove(dir) })
}
