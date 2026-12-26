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
)

// submoduleRevisions are the rev-list arguments for what a repository of a
// submodule has that the user made: HEAD, and every ref but the tags and the
// remote-tracking branches. git does not record where a tag came from, and a
// clone has all those of the remote.
var submoduleRevisions = []string{"--exclude=refs/tags/*", "--exclude=refs/remotes/*", "--all"}

// gitlinkMode is the mode of a submodule in a tree.
const gitlinkMode = "160000"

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

// resolved returns path without symbolic links, so that two paths of one
// directory are equal.
func resolved(path string) string {
	if real, err := filepath.EvalSymlinks(path); err == nil {
		return real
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
	// Every repository has a HEAD. A directory without one only has others
	// below it: "modules/vendor" if the other working tree has a submodule
	// with the name vendor/lib, and this one has the name vendor.
	if _, err := os.Stat(filepath.Join(counterpart, "HEAD")); errors.Is(err, fs.ErrNotExist) {
		return "", nil
	} else if err != nil {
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
			repo, rel = top.In(filepath.Join(dir, filepath.FromSlash(other))), inside
		}
	}
	return repo, rel
}

// noLazyFetch keeps git from fetching, in a partial clone, an object that the
// repository lacks.
const noLazyFetch = "GIT_NO_LAZY_FETCH=1"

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
		gitDir, err := top.In(trees[i].path).Output(ctx, "rev-parse", "--absolute-git-dir")
		if err != nil {
			return nil, err
		}
		trees[i].gitDir = resolved(gitDir)
	}
	return trees, nil
}

// checkOutSubmodules checks out the submodules of the worktree at path, which
// top runs in, at any depth. git clones each one from its remote, and fails
// at the first whose remote lacks the commit that is recorded. takeFrom then
// looks for it in the working trees others, and git goes on from there.
func checkOutSubmodules(ctx context.Context, top git.Git, path string, others []workingTree, messages io.Writer) error {
	for {
		err := top.StdoutToStderr().Run(ctx, "submodule", "update", "--init", "--recursive")
		if err == nil || ctx.Err() != nil {
			return err
		}
		// Each round leaves one more submodule at its commit, so they end.
		taken, takeErr := takeFrom(ctx, top, path, others, messages)
		if takeErr != nil {
			return errors.Join(err, takeErr)
		}
		if !taken {
			return err
		}
	}
}

// takeFrom looks at the submodules of the worktree at path that git has
// cloned and that lack the commit they are recorded at. Where one of the
// working trees others has the same submodule checked out with that commit in
// its repository, the commit is fetched from the first that does, by its id,
// and checked out, as git would have done. It reports whether that was done
// for any.
//
// No ref is made, in either repository: HEAD of the submodule is what reaches
// the commit.
func takeFrom(ctx context.Context, top git.Git, path string, others []workingTree, messages io.Writer) (bool, error) {
	dirs, err := gitDirsOf(ctx, top)
	if err != nil {
		return false, err
	}
	submodules, err := submodulesOf(ctx, top)
	if err != nil {
		return false, err
	}
	taken := false
	// git clones the submodules of a submodule once that one is at its commit.
	// So each one listed is recorded by a HEAD that the worktree asks for.
	for _, submodule := range submodules {
		dir := filepath.Join(path, filepath.FromSlash(submodule))
		sub := top.In(dir)
		repo, rel := around(top, path, submodule, submodules)
		// "<mode> <type> <object>\t<path>"
		recorded, err := repo.Output(ctx, "ls-tree", "HEAD", "--", rel)
		if err != nil {
			return taken, err
		}
		fields := strings.Fields(recorded)
		if len(fields) < 3 || fields[0] != gitlinkMode {
			continue
		}
		commit := fields[2]
		gitDir, err := sub.Output(ctx, "rev-parse", "--absolute-git-dir")
		if err != nil {
			return taken, err
		}
		// Without a repository of its own, git in the directory of a submodule
		// answers for the worktree around it.
		if gitDir = resolved(gitDir); gitDir == dirs.top {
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
		if has, err := hasCommit(ctx, sub, commit); err != nil || has {
			if err != nil {
				return taken, err
			}
			continue
		}
		for _, other := range others {
			same, err := dirs.sameIn(other.gitDir, gitDir)
			if err != nil {
				return taken, err
			}
			// The repository names its work tree, and git does not hand out a
			// commit from one whose work tree is gone.
			from := filepath.Join(other.path, filepath.FromSlash(submodule))
			if same == "" || !checkedOutAt(ctx, top, from, same) {
				continue
			}
			if has, err := hasCommit(ctx, top.In(from), commit); err != nil || !has {
				if err != nil {
					return taken, err
				}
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
			if _, err := fmt.Fprintf(messages, "Took commit %s of %s from %s: git did not get it from the remote.\n", commit, submodule, other.name); err != nil {
				return taken, err
			}
			taken = true
			break
		}
	}
	return taken, nil
}

// hasCommit reports whether the repository that g runs in has the commit id.
func hasCommit(ctx context.Context, g git.Git, id string) (bool, error) {
	// A partial clone would fetch a commit that it lacks.
	_, err := g.WithEnv(noLazyFetch).Output(ctx, "rev-parse", "--verify", "--quiet", id+"^{commit}")
	if git.ExitedWith(err, 1) {
		return false, nil
	}
	return err == nil, err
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
	repo := withoutWorkTree(top, gitDir)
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
	return withoutWorkTree(top, counterpart).Unreached(ctx, ids)
}

// withoutWorkTree returns a Git for the repository at gitDir that does not
// look for its work tree. The repository of a submodule names its work tree,
// and git fails if that is gone, as it is while the working tree is on a
// branch without the submodule. Only what needs no work tree runs there.
func withoutWorkTree(g git.Git, gitDir string) git.Git {
	return g.In(gitDir).WithEnv("GIT_DIR="+gitDir, "GIT_WORK_TREE="+gitDir)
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
			return err
		}
		for _, entry := range entries {
			if !entry.IsDir() {
				continue
			}
			below := filepath.Join(dir, entry.Name())
			// Every repository has a HEAD. A directory without one is a part
			// of a name, as "vendor" of vendor/lib, with others below it.
			next := below
			if _, err := os.Stat(filepath.Join(below, "HEAD")); err == nil {
				repos = append(repos, below)
				next = filepath.Join(below, "modules")
			} else if !errors.Is(err, fs.ErrNotExist) {
				return err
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
	at, err := g.In(dir).Output(ctx, "rev-parse", "--absolute-git-dir")
	return err == nil && resolved(at) == gitDir
}
