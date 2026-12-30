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

// submoduleRevisions are the rev-list arguments for what a repository of a
// submodule has that the user made: HEAD, and every ref but the tags and the
// remote-tracking branches. git does not record where a tag came from, and a
// clone has all those of the remote.
var submoduleRevisions = []string{"--exclude=refs/tags/*", "--exclude=refs/remotes/*", "--all"}

// gitDirs are the directories that git keeps a worktree in.
type gitDirs struct {
	// top is the one of the worktree alone, and common the one of the
	// repository that it is a worktree of.
	top, common string
}

func gitDirsOf(ctx context.Context, top git.Git) (gitDirs, error) {
	out, err := top.Output(ctx, "rev-parse", "--path-format=absolute", "--git-dir", "--git-common-dir")
	if err != nil {
		return gitDirs{}, err
	}
	dir, common, _ := strings.Cut(out, "\n")
	return gitDirs{top: resolved(dir), common: resolved(common)}, nil
}

// gitDirOf returns the directory that git keeps the repository in that g runs
// in, without symbolic links.
func gitDirOf(ctx context.Context, g git.Git) (string, error) {
	out, err := g.Output(ctx, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return "", err
	}
	return resolved(out), nil
}

// submoduleDir returns the directory of the submodule at path, as git writes
// it, in the working tree at top.
func submoduleDir(top, path string) string { return filepath.Join(top, filepath.FromSlash(path)) }

// isRepository reports whether git keeps a repository in dir. Every
// repository has a HEAD.
func isRepository(dir string) (bool, error) {
	head := filepath.Join(dir, "HEAD")
	if _, err := os.Stat(head); errors.Is(err, fs.ErrNotExist) {
		return false, nil
	} else if err != nil {
		// The name of a submodule is in the path.
		return false, fmt.Errorf("%s: %w", git.Printable(head), proc.WithoutPath(err))
	}
	return true, nil
}

// resolved returns path without symbolic links, so that two paths of one
// directory are equal. What does not exist has none, but the directories
// above it can.
func resolved(path string) string {
	if target, err := filepath.EvalSymlinks(path); err == nil {
		return target
	}
	if parent := filepath.Dir(path); parent != path {
		return filepath.Join(resolved(parent), filepath.Base(path))
	}
	return path
}

// counterpartOf returns the repository that stays when the one at gitDir, of
// a submodule of the worktree, goes: the one that the main working tree has
// for the same submodule. It is empty if there is none.
func (d gitDirs) counterpartOf(gitDir string) (string, error) {
	return d.sameIn(d.common, gitDir)
}

// sameIn returns the repository that another working tree, which git keeps in
// other, has for the submodule whose repository here is at gitDir. It is
// empty if there is none.
func (d gitDirs) sameIn(other, gitDir string) (string, error) {
	// git has the repository of a submodule in "modules" of the one around
	// it, for a worktree as for the main working tree.
	rel, err := filepath.Rel(d.top, gitDir)
	if err != nil || !filepath.IsLocal(rel) || !strings.HasPrefix(filepath.ToSlash(rel), "modules/") {
		return "", nil
	}
	counterpart := filepath.Join(other, rel)
	// A directory that is none only has others below it: "modules/vendor" if
	// the other working tree has a submodule with the name vendor/lib, and
	// this one has the name vendor.
	if is, err := isRepository(counterpart); err != nil || !is {
		return "", err
	}
	return counterpart, nil
}

// around returns the repository that has the submodule at path as its own:
// the worktree top at dir, or the one of submodules that path is inside. rel
// is the path of the submodule there. Both paths are from the top of the
// worktree, with slashes.
func around(top git.Git, dir, path string, submodules []string) (repo git.Git, rel string) {
	repo, rel = top, path
	for _, other := range submodules {
		// The innermost one leaves the shortest path.
		if inside, ok := strings.CutPrefix(path, other+"/"); ok && len(inside) < len(rel) {
			repo, rel = top.In(submoduleDir(dir, other)), inside
		}
	}
	return repo, rel
}

// workingTree is a working tree that a new worktree takes commits of its
// submodules from.
type workingTree struct {
	// path is its top, and gitDir what git keeps it in.
	path, gitDir string
	// name is what a message calls it.
	name string
}

// workingTreesAt returns the working trees at source, where the command ran,
// and at main, the main working tree, in the order they are asked. source is
// empty if the command ran in no working tree.
func workingTreesAt(ctx context.Context, top git.Git, source, main string) ([]workingTree, error) {
	trees := []workingTree{{path: main, name: "the main working tree"}}
	if source != "" && source != main {
		trees = slices.Insert(trees, 0, workingTree{path: source, name: "the working tree " + source})
	}
	for i := range trees {
		gitDir, err := gitDirOf(ctx, top.In(trees[i].path))
		if err != nil {
			return nil, err
		}
		trees[i].gitDir = gitDir
	}
	return trees, nil
}

// checkOutSubmodules checks out the submodules of the worktree at path, which
// top runs in, at any depth. git clones each one from its remote, and fails
// at the first whose remote lacks the commit that is recorded. takeFrom then
// looks for it in the working trees others, and git goes on from there.
func checkOutSubmodules(ctx context.Context, top git.Git, path string, others []workingTree, messages io.Writer) error {
	var dirs gitDirs
	for {
		err := top.StdoutToStderr().Run(ctx, "submodule", "update", "--init", "--recursive")
		if err == nil || ctx.Err() != nil {
			return err
		}
		// Only a failure asks where git keeps the worktree, and the first one
		// for all that follow.
		if dirs == (gitDirs{}) {
			var dirsErr error
			if dirs, dirsErr = gitDirsOf(ctx, top); dirsErr != nil {
				return errors.Join(err, dirsErr)
			}
		}
		// Each round leaves one more submodule at its commit, so they end.
		taken, takeErr := takeFrom(ctx, top, path, dirs, others, messages)
		if takeErr != nil {
			return errors.Join(err, takeErr)
		}
		if !taken {
			return err
		}
	}
}

// takeFrom looks at the submodules of the worktree at path, which git keeps
// in dirs, that git has cloned and that lack the commit they are recorded at. Where one of the
// working trees others has the same submodule checked out with that commit in
// its repository, the commit is fetched from the first that does, by its id,
// and checked out, as git would have done. It reports whether that was done
// for any.
//
// No ref is made, in either repository: HEAD of the submodule is what reaches
// the commit.
func takeFrom(ctx context.Context, top git.Git, path string, dirs gitDirs, others []workingTree, messages io.Writer) (bool, error) {
	submodules, err := submodulesOf(ctx, top)
	if err != nil {
		return false, err
	}
	taken := false
	// git clones the submodules of a submodule once that one is at its commit.
	// So each one listed is recorded by a HEAD that the worktree asks for.
	for _, submodule := range submodules {
		sub := top.In(submoduleDir(path, submodule))
		repo, rel := around(top, path, submodule, submodules)
		// "<mode> <type> <object>\t<path>"
		recorded, err := repo.Output(ctx, "ls-tree", "HEAD", "--", rel)
		if err != nil {
			return taken, err
		}
		fields := strings.Fields(recorded)
		if len(fields) < 3 || fields[0] != git.GitlinkMode {
			continue
		}
		commit := fields[2]
		gitDir, err := gitDirOf(ctx, sub)
		if err != nil {
			return taken, err
		}
		// Without a repository of its own, git in the directory of a submodule
		// answers for the worktree around it.
		if gitDir == dirs.top {
			continue
		}
		// A clone of an empty repository has no HEAD to name.
		head, err := sub.Output(ctx, "rev-parse", "--verify", "--quiet", "HEAD^{commit}")
		if err != nil && !git.ExitedWith(err, 1) {
			return taken, err
		}
		if head == commit {
			continue
		}
		// If the submodule has the commit, what stopped git is something else.
		has, err := sub.HasCommit(ctx, commit)
		if err != nil {
			return taken, err
		}
		if has {
			continue
		}
		for _, other := range others {
			same, err := dirs.sameIn(other.gitDir, gitDir)
			if err != nil {
				return taken, err
			}
			// The repository names its work tree, and git does not hand out a
			// commit from one whose work tree is gone.
			from := submoduleDir(other.path, submodule)
			if same == "" || !checkedOutAt(ctx, top, from, same) {
				continue
			}
			has, err := top.In(from).HasCommit(ctx, commit)
			if err != nil {
				return taken, err
			}
			if !has {
				continue
			}
			// Only version 2 of the protocol hands out a commit that no ref is at.
			// Asked for by its id, the commit comes without a ref and without tags.
			// If the submodule there is shallow, the commit can lack history that is
			// missing here too. Without --update-shallow, git then keeps the commit,
			// does not note where its history ends, and fails to walk it later.
			if _, err := sub.Output(ctx, "-c", "protocol.version=2", "fetch", "--quiet", "--update-shallow", "--", from, commit); err != nil {
				return taken, err
			}
			if _, err := sub.Output(ctx, "checkout", "--quiet", "--detach", commit, "--"); err != nil {
				return taken, err
			}
			if _, err := fmt.Fprintf(messages, "Took commit %s of %s from %s: git did not get it from the remote.\n", commit, git.Printable(submodule), other.name); err != nil {
				return taken, err
			}
			taken = true
			break
		}
	}
	return taken, nil
}

// submodulesOf lists the submodules of the worktree top that are checked
// out, at any depth, as their paths from the top of the worktree.
func submodulesOf(ctx context.Context, top git.Git) ([]string, error) {
	// git documents $displaypath: the path of the submodule from where
	// "submodule foreach" was started.
	return top.OutputZ(ctx, "submodule", "foreach", "--quiet", "--recursive", `printf '%s\0' "$displaypath"`)
}

// unsavedCommits returns the commits in the repository at gitDir, of a
// submodule of the worktree, that would be lost with it: the tips of
// submoduleRevisions, and all the entries of the stash, of which only the
// newest has a ref. A commit is not lost if one of these reaches it:
//
//   - a remote-tracking branch of the submodule. git takes it as pushed, and
//     "git push --recurse-submodules=check" does the same.
//   - HEAD or a ref of the counterpart. That is so for the commit that a
//     submodule was checked out at, if the main working tree is at the same one.
func unsavedCommits(ctx context.Context, top git.Git, dirs gitDirs, gitDir string) ([]string, error) {
	repo := top.InGitDir(gitDir)
	stash, err := repo.Output(ctx, "stash", "list", "--format=%H")
	if err != nil {
		return nil, err
	}
	ids, err := repo.UnpublishedTips(ctx, slices.Concat(submoduleRevisions, strings.Fields(stash))...)
	if err != nil {
		return nil, err
	}
	counterpart, err := dirs.counterpartOf(gitDir)
	if err != nil || counterpart == "" {
		return ids, err
	}
	return top.InGitDir(counterpart).Unreached(ctx, ids)
}

// repositoriesIn returns the repositories that git keeps in gitDir for the
// submodules of its work tree, at any depth: each "modules/<name>", and what
// that one keeps in the same way. They are there whether the submodule is
// checked out or not.
func repositoriesIn(gitDir string) ([]string, error) {
	var repos []string
	var walk func(dir string) error
	walk = func(dir string) error {
		entries, err := os.ReadDir(dir)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("%s: %w", git.Printable(dir), proc.WithoutPath(err))
		}
		for _, entry := range entries {
			if !entry.IsDir() {
				continue
			}
			below := filepath.Join(dir, entry.Name())
			// A directory that is no repository is a part of a name, as
			// "vendor" of vendor/lib, with others below it.
			next := below
			if is, err := isRepository(below); err != nil {
				return err
			} else if is {
				repos = append(repos, below)
				next = filepath.Join(below, "modules")
			}
			if err := walk(next); err != nil {
				return err
			}
		}
		return nil
	}
	return repos, walk(filepath.Join(gitDir, "modules"))
}

// checkedOutAt reports whether dir is the working tree of a submodule whose
// repository is at gitDir. If git cannot tell, it is not.
func checkedOutAt(ctx context.Context, g git.Git, dir, gitDir string) bool {
	// Without a .git of its own, git there would answer for the repository around it.
	if _, err := os.Lstat(filepath.Join(dir, ".git")); err != nil {
		return false
	}
	at, err := gitDirOf(ctx, g.In(dir))
	return err == nil && at == gitDir
}
