package worktree

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/kencyke/git-drill/internal/git"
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
	// git has the repository of a submodule in "modules" of the one around
	// it, for a worktree as for the main working tree.
	rel, err := filepath.Rel(d.top, gitDir)
	if err != nil || !filepath.IsLocal(rel) || !strings.HasPrefix(filepath.ToSlash(rel), "modules/") {
		return "", nil
	}
	counterpart := filepath.Join(d.common, rel)
	// Every repository has a HEAD. A directory without one only has others
	// below it: "modules/vendor" if the main working tree has a submodule
	// with the name vendor/lib, and this one has the name vendor.
	if _, err := os.Stat(filepath.Join(counterpart, "HEAD")); errors.Is(err, fs.ErrNotExist) {
		return "", nil
	} else if err != nil {
		return "", err
	}
	return counterpart, nil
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
