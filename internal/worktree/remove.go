package worktree

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/kencyke/git-strand/internal/git"
)

// maxCommitsListed and maxChangesListed bound how many commits of one
// repository an UnsavedError names, and how many of its paths.
const (
	maxCommitsListed = 10
	maxChangesListed = 20
)

// RemoveOptions say which worktree Remove removes.
type RemoveOptions struct {
	Name string
	// Force removes the worktree without looking for work that is lost with it.
	Force bool
}

// UnsavedError reports that Remove left a worktree alone, because removing it
// would lose the work listed.
type UnsavedError struct {
	Name string
	Path string
	// Work has one line for each thing that would be lost.
	Work []string
}

func (e *UnsavedError) Error() string {
	return fmt.Sprintf("removing the worktree %s would lose:\n  %s", e.Path, strings.Join(e.Work, "\n  "))
}

// Remove removes a worktree and keeps its branch.
//
// git removes a worktree that has submodules only when forced, which also
// turns off its own check for changes. Remove therefore looks itself, and
// then forces git.
//
// Work that would be lost stops it, with an UnsavedError. No remote is asked,
// and nothing is written to keep the work: how to keep it is for the user to
// say. With Force, nothing is looked at.
func Remove(ctx context.Context, g git.Git, o RemoveOptions) error {
	if err := CheckName(o.Name); err != nil {
		return err
	}
	l, err := readLayout(ctx, g)
	if err != nil {
		return err
	}
	target, err := l.named(o.Name)
	if err != nil {
		return err
	}
	if !o.Force {
		work, err := unsavedWork(ctx, g, target.path, l.linked)
		if err != nil {
			return err
		}
		if len(work) > 0 {
			return &UnsavedError{Name: o.Name, Path: target.path, Work: work}
		}
	}
	// Not from the worktree that is going away, which may be where the user is.
	main, err := g.InOtherRepo(ctx, l.main.path)
	if err != nil {
		return err
	}
	// A single --force leaves a locked worktree alone.
	return main.Run(ctx, "worktree", "remove", "--force", "--", target.path)
}

// unsavedWork lists what exists only in the worktree at path and in the
// repositories of its submodules, which are removed with it. linked are the
// worktrees of the repository, of which others can be inside this one.
//
// Ignored files are not listed: git does not count them as work either. Nor
// does it look at a worktree whose directory is gone.
//
// Nothing is looked at either where the directory is there without a .git of
// its own. git there would answer for the repository around it, and the work
// of that one would be listed as work of this worktree. git refuses to remove
// such a worktree, and says why.
func unsavedWork(ctx context.Context, g git.Git, path string, linked []entry) ([]string, error) {
	if _, err := os.Lstat(filepath.Join(path, ".git")); errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	// top is cut loose from the repository git-strand was started in, and so is
	// every Git made from it with In.
	top, err := g.InOtherRepo(ctx, path)
	if err != nil {
		return nil, err
	}
	work, err := changes(ctx, top, "")
	if err != nil {
		return nil, err
	}
	unreached, err := unreachedCommits(ctx, top)
	if err != nil {
		return nil, err
	}
	work = append(work, unreached...)
	work = append(work, worktreesInside(path, linked)...)

	dirs, err := gitDirsOf(ctx, top)
	if err != nil {
		return nil, err
	}
	submodules, err := submodulesOf(ctx, top)
	if err != nil {
		return nil, err
	}
	// git removes all the repositories that it keeps for the submodules of the
	// worktree, checked out or not, and what is in the worktree itself, as the
	// repository of a submodule that was cloned in place.
	repos, err := repositoriesIn(dirs.top)
	if err != nil {
		return nil, err
	}
	checkedOut := make(map[string]string)
	for _, submodule := range submodules {
		sub := top.In(submoduleDir(path, submodule))
		changed, err := changes(ctx, sub, submodule)
		if err != nil {
			return nil, err
		}
		work = append(work, changed...)
		gitDir, err := gitDirOf(ctx, sub)
		if err != nil {
			return nil, err
		}
		checkedOut[gitDir] = submodule
		if !slices.Contains(repos, gitDir) {
			repos = append(repos, gitDir)
		}
	}
	for _, gitDir := range repos {
		repo, where := top.InGitDir(gitDir), cmp.Or(checkedOut[gitDir], gitDir)
		linked, err := linkedWorktrees(ctx, repo, where)
		if err != nil {
			return nil, err
		}
		work = append(work, linked...)
		ids, err := unsavedCommits(ctx, top, dirs, gitDir)
		if err != nil {
			return nil, err
		}
		lines, err := describeCommits(ctx, repo, ids, where)
		if err != nil {
			return nil, err
		}
		work = append(work, lines...)
	}
	return work, nil
}

// worktreesInside returns a line of an UnsavedError for each of the worktrees
// linked that is inside the one at path, and whose files go with it.
//
// "git status" does not show one that is in a directory that git ignores, as
// .worktrees is by what ensureIgnored writes, which holds for every worktree.
// What is in it is not looked at: git does that when it removes it. One that
// git finds nothing of has nothing to lose.
func worktreesInside(path string, linked []entry) []string {
	var lines []string
	for _, other := range linked {
		if strings.HasPrefix(other.path, path+"/") && !other.prunable {
			lines = append(lines, fmt.Sprintf("worktree %s, which is inside this one", git.Printable(other.path)))
		}
	}
	return lines
}

// linkedWorktrees returns a line of an UnsavedError for each worktree of the
// repository of a submodule, which g runs in. where is as for describeCommits.
//
// Such a worktree loses its repository, with its index and its HEAD, wherever
// its directory is, and its files as well if that is inside the worktree that
// goes. What is in it is not looked at: "git strand worktree remove", run in
// the submodule, looks there, and removes it. One that git finds nothing of
// has nothing to lose.
func linkedWorktrees(ctx context.Context, g git.Git, where string) ([]string, error) {
	entries, err := worktreesOf(ctx, g)
	if err != nil {
		return nil, err
	}
	var lines []string
	for _, linked := range entries[1:] {
		if !linked.prunable {
			lines = append(lines, fmt.Sprintf("worktree %s of %s, whose repository goes with this worktree", git.Printable(linked.path), git.Printable(where)))
		}
	}
	return lines, nil
}

// unreachedCommits returns the line of an UnsavedError for the commits of the
// worktree that top runs in that HEAD reaches and no ref does, as the ones
// made on a detached HEAD. There is none if there are no such commits. The ones
// below the newest are counted: whatever keeps that one keeps them.
//
// They are in the repository, which stays. But the reflog of HEAD goes with
// the worktree, so that nothing names them any more, and the next "git gc"
// deletes those that are older than gc.pruneExpire.
func unreachedCommits(ctx context.Context, top git.Git) ([]string, error) {
	// HEAD on an unborn branch names nothing, and is left out. The newest
	// commit comes first.
	args := []string{"rev-list", "--no-commit-header", "--format=%H %s", "--ignore-missing", "HEAD", "--not"}
	// The refs that the worktree has for itself go with it, so that a commit
	// that only they reach is not kept.
	for _, own := range git.WorktreeRefs {
		args = append(args, "--exclude=refs/"+own+"/*")
	}
	// "--" ends the revisions: git would not tell HEAD from a file of that name.
	out, err := top.Output(ctx, append(args, "--glob=refs/*", "--")...)
	if err != nil || out == "" {
		return nil, err
	}
	newest, _, _ := strings.Cut(out, "\n")
	id, subject, _ := strings.Cut(newest, " ")
	before := ""
	if n := strings.Count(out, "\n"); n > 0 {
		before = fmt.Sprintf(" and %d before it", n)
	}
	return []string{fmt.Sprintf("commit %s%s, which no ref reaches: %s", id, before, git.Printable(subject))}, nil
}

// changes lists the uncommitted changes and untracked files of one repository
// as "git status --short" shows them. The repository is that of the worktree,
// or that of the submodule at the path submodule, which then comes before
// each path. Past maxChangesListed the paths are counted.
//
// git is asked for the paths as they are, and a path that has more than
// characters to show is quoted here.
func changes(ctx context.Context, g git.Git, submodule string) ([]string, error) {
	// The options fix what the user's configuration could change. Without
	// renames, every record is one path. "dirty" leaves out a submodule whose
	// only difference is inside it: that is listed when its turn comes.
	records, err := g.OutputZ(ctx, "status", "--porcelain=v1", "-z", "--no-renames", "--untracked-files=normal", "--ignore-submodules=dirty")
	if err != nil {
		return nil, err
	}
	prefix, where := "", ""
	if submodule != "" {
		prefix, where = submodule+"/", " in "+git.Printable(submodule)
	}
	lines := make([]string, 0, len(records))
	for _, record := range records {
		// "XY <path>": two status letters and a space.
		if len(record) > 3 {
			lines = append(lines, record[:3]+git.Printable(prefix+record[3:]))
		}
	}
	// A line that counts a single path would only take the place of that path's own.
	if more := len(lines) - maxChangesListed; more > 1 {
		lines = append(lines[:maxChangesListed], fmt.Sprintf("%d more paths%s that are changed or untracked", more, where))
	}
	return lines, nil
}

// describeCommits turns the commits ids of the repository of a submodule, which
// g runs in, into lines of an UnsavedError. where is the path of the submodule,
// or that of the repository if the submodule is not checked out. Past
// maxCommitsListed the commits are counted. The ids are not abbreviated: "git
// fetch" takes only a full one.
func describeCommits(ctx context.Context, g git.Git, ids []string, where string) ([]string, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	where = git.Printable(where)
	listed := ids[:min(len(ids), maxCommitsListed)]
	args := append([]string{"rev-list", "--no-walk=unsorted", "--no-commit-header", "--format=%H %s"}, listed...)
	out, err := g.Output(ctx, append(args, "--")...)
	if err != nil {
		return nil, err
	}
	lines := make([]string, 0, len(listed)+1)
	for commit := range strings.SplitSeq(out, "\n") {
		id, subject, _ := strings.Cut(commit, " ")
		lines = append(lines, fmt.Sprintf("commit %s in %s, which only this worktree has: %s", id, where, git.Printable(subject)))
	}
	if more := len(ids) - len(listed); more > 0 {
		lines = append(lines, fmt.Sprintf("%d more commits in %s, which only this worktree has", more, where))
	}
	return lines, nil
}
