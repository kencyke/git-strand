package worktree_test

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/kencyke/git-strand/internal/git"
	"github.com/kencyke/git-strand/internal/snapshot"
	"github.com/kencyke/git-strand/internal/testutil/gittest"
	"github.com/kencyke/git-strand/internal/worktree"
)

// withSubmodules returns a repository with the submodule vendor/middle, which
// has the submodule deps/leaf, and the path of a worktree "topic" of it.
func withSubmodules(t *testing.T) (repo gittest.Repo, path string) {
	t.Helper()
	repo = gittest.NewRepo(t)
	leaf := gittest.InitRepo(t)
	leaf.WriteFile("leaf.txt", "leaf")
	leaf.Commit("leaf")
	middle := gittest.InitRepo(t)
	middle.WriteFile("middle.txt", "middle")
	middle.AddSubmodule(leaf, "deps/leaf")
	repo.WriteFile(".gitignore", ".env\n")
	repo.WriteFile("tracked.txt", "tracked")
	repo.AddSubmodule(middle, "vendor/middle")
	path, _ = add(t, repo.Dir, worktree.AddOptions{Name: "topic"})
	return repo, path
}

// run runs git in dir, a directory of a worktree or of one of its submodules,
// and returns its output.
func run(t *testing.T, dir string, args ...string) string {
	t.Helper()
	return gittest.Git(t, dir, args...)
}

func remove(t *testing.T, dir string, o worktree.RemoveOptions) error {
	t.Helper()
	return worktree.Remove(t.Context(), gitIn(dir), o)
}

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// modules returns where the main working tree of repo has the repository of
// the submodule at path, and of the submodule at each further path inside it.
func modules(repo gittest.Repo, path ...string) string {
	dir := filepath.Join(repo.Dir, ".git")
	for _, p := range path {
		dir = filepath.Join(dir, "modules", filepath.FromSlash(p))
	}
	return dir
}

// inGitDir returns a Git for the repository at gitDir. It names the work
// tree, as git fails if the one that the repository names itself is gone.
func inGitDir(gitDir string) git.Git {
	return gitIn(gitDir).InGitDir(gitDir)
}

// refsOf returns the refs of repo, and of the repositories that its main
// working tree has for vendor/middle and the submodule of that one. Remove
// changes none of them.
func refsOf(t *testing.T, repo gittest.Repo) string {
	t.Helper()
	var all strings.Builder
	for _, gitDir := range []string{modules(repo), modules(repo, "vendor/middle"), modules(repo, "vendor/middle", "deps/leaf")} {
		if _, err := os.Stat(gitDir); errors.Is(err, fs.ErrNotExist) {
			continue
		}
		refs, err := inGitDir(gitDir).Output(t.Context(), "for-each-ref")
		if err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(&all, "%s:\n%s\n", gitDir, refs)
	}
	return all.String()
}

// checkUnsaved fails unless err is an UnsavedError for the worktree topic at
// path, which is still there.
func checkUnsaved(t *testing.T, err error, path string) *worktree.UnsavedError {
	t.Helper()
	unsaved, ok := errors.AsType[*worktree.UnsavedError](err)
	if !ok {
		t.Fatalf("error = %v, want an UnsavedError", err)
	}
	if unsaved.Name != "topic" || unsaved.Path != path {
		t.Errorf("error names %q at %q, want %q at %q", unsaved.Name, unsaved.Path, "topic", path)
	}
	if _, err := os.Stat(path); err != nil {
		t.Errorf("the worktree is gone: %v", err)
	}
	return unsaved
}

// only is what Remove says of a commit of submodule with its id replaced.
func only(submodule, subject string) string {
	return "commit <id> in " + submodule + ", which only this worktree has: " + subject
}

func checkRemoved(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the worktree is still there: %v", err)
	}
}

func TestRemoveLeavesAWorktreeThatHasChanges(t *testing.T) {
	tests := []struct {
		name string
		// work is done in the worktree at path.
		work func(t *testing.T, path string)
		want []string
	}{
		{
			name: "changed and untracked files",
			work: func(t *testing.T, path string) {
				write(t, filepath.Join(path, "tracked.txt"), "changed")
				write(t, filepath.Join(path, "new.txt"), "new")
			},
			want: []string{" M tracked.txt", "?? new.txt"},
		},
		{
			name: "staged change",
			work: func(t *testing.T, path string) {
				write(t, filepath.Join(path, "new.txt"), "new")
				run(t, path, "add", "new.txt")
			},
			want: []string{"A  new.txt"},
		},
		{
			name: "changes in a nested submodule",
			work: func(t *testing.T, path string) {
				leaf := filepath.Join(path, "vendor", "middle", "deps", "leaf")
				write(t, filepath.Join(leaf, "leaf.txt"), "changed")
				write(t, filepath.Join(leaf, "new.txt"), "new")
			},
			want: []string{" M vendor/middle/deps/leaf/leaf.txt", "?? vendor/middle/deps/leaf/new.txt"},
		},
		{
			// The worktree does not record the new commit of the submodule,
			// which is a change of the worktree.
			name: "commit of a submodule that the worktree does not record",
			work: func(t *testing.T, path string) {
				run(t, filepath.Join(path, "vendor", "middle"), "commit", "--quiet", "--allow-empty", "-m", "local work")
			},
			want: []string{" M vendor/middle", only("vendor/middle", "local work")},
		},
		{
			name: "file in the place of the directory that a submodule is in",
			work: func(t *testing.T, path string) {
				run(t, path, "submodule", "--quiet", "deinit", "--force", "vendor/middle")
				if err := os.RemoveAll(filepath.Join(path, "vendor")); err != nil {
					t.Fatal(err)
				}
				write(t, filepath.Join(path, "vendor"), "new")
			},
			want: []string{" D vendor/middle", "?? vendor"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo, path := withSubmodules(t)
			tt.work(t, path)

			refs := refsOf(t, repo)

			err := remove(t, repo.Dir, worktree.RemoveOptions{Name: "topic"})

			if got := withoutIDs(checkUnsaved(t, err, path).Work); !slices.Equal(got, tt.want) {
				t.Errorf("work = %q, want %q", got, tt.want)
			}

			if err := remove(t, repo.Dir, worktree.RemoveOptions{Name: "topic", Force: true}); err != nil {
				t.Fatalf("Remove with Force: %v", err)
			}
			checkRemoved(t, path)
			if got := refsOf(t, repo); got != refs {
				t.Errorf("refs after Remove:\n%s\nwant them as before:\n%s", got, refs)
			}
		})
	}
}

// The repository of a submodule goes with the worktree, and with it the commits
// that it alone has. Remove leaves it to the user to keep them, and goes on
// once the submodule of the main working tree has them on a ref.
func TestRemoveLeavesAWorktreeWithCommitsThatOnlyASubmoduleOfItHas(t *testing.T) {
	tests := []struct {
		name string
		// work is done in the worktree at path, and leaves it without changes.
		work func(t *testing.T, path string)
		// submodule has the commits with the subjects want.
		submodule string
		want      []string
	}{
		{
			name: "commits that the worktree records",
			work: func(t *testing.T, path string) {
				middle := filepath.Join(path, "vendor", "middle")
				run(t, middle, "commit", "--quiet", "--allow-empty", "-m", "local work")
				run(t, middle, "commit", "--quiet", "--allow-empty", "-m", "more local work")
				run(t, path, "commit", "--quiet", "--all", "-m", "use the local work")
			},
			// The one that the other was made on is not listed: whatever
			// keeps the other keeps it.
			submodule: "vendor/middle", want: []string{"more local work"},
		},
		{
			name: "commit on a branch that is not checked out",
			work: func(t *testing.T, path string) {
				middle := filepath.Join(path, "vendor", "middle")
				run(t, middle, "switch", "--quiet", "-c", "side")
				run(t, middle, "commit", "--quiet", "--allow-empty", "-m", "on a side branch")
				run(t, middle, "switch", "--quiet", "--detach", "HEAD~1")
			},
			submodule: "vendor/middle", want: []string{"on a side branch"},
		},
		{
			// The snapshots of a submodule are refs of its own repository.
			name: "snapshot made in a submodule",
			work: func(t *testing.T, path string) {
				middle := filepath.Join(path, "vendor", "middle")
				write(t, filepath.Join(middle, "middle.txt"), "tried")
				if _, err := snapshot.Create(t.Context(), gitIn(middle), snapshot.CreateOptions{Ref: "refs/strand/snapshots/keep"}, io.Discard); err != nil {
					t.Fatal(err)
				}
				run(t, middle, "restore", "middle.txt")
			},
			submodule: "vendor/middle", want: []string{"Snapshot refs/strand/snapshots/keep"},
		},
		{
			// Only the newest entry is what a ref is at. The others go as well.
			name: "entries of the stash",
			work: func(t *testing.T, path string) {
				middle := filepath.Join(path, "vendor", "middle")
				for _, tried := range []string{"first try", "second try"} {
					write(t, filepath.Join(middle, "middle.txt"), tried)
					run(t, middle, "stash", "push", "--quiet", "-m", tried)
				}
			},
			submodule: "vendor/middle", want: []string{"On (no branch): first try", "On (no branch): second try"},
		},
		{
			name: "branches that part at a commit made there",
			work: func(t *testing.T, path string) {
				middle := filepath.Join(path, "vendor", "middle")
				run(t, middle, "switch", "--quiet", "-c", "one")
				run(t, middle, "commit", "--quiet", "--allow-empty", "-m", "shared")
				run(t, middle, "commit", "--quiet", "--allow-empty", "-m", "on one")
				run(t, middle, "switch", "--quiet", "-c", "other", "HEAD~1")
				run(t, middle, "commit", "--quiet", "--allow-empty", "-m", "on the other")
				run(t, middle, "switch", "--quiet", "--detach", "HEAD~2")
			},
			submodule: "vendor/middle", want: []string{"on one", "on the other"},
		},
		{
			name: "commit of a nested submodule",
			work: func(t *testing.T, path string) {
				// The main working tree checks out the submodules of its
				// submodules only when told to.
				run(t, filepath.Dir(filepath.Dir(path)), "submodule", "--quiet", "update", "--init", "--recursive")
				middle := filepath.Join(path, "vendor", "middle")
				run(t, filepath.Join(middle, "deps", "leaf"), "commit", "--quiet", "--allow-empty", "-m", "work in the leaf")
				run(t, middle, "switch", "--quiet", "-c", "with-leaf")
				run(t, middle, "commit", "--quiet", "--all", "-m", "use the leaf")
				run(t, middle, "push", "--quiet", "origin", "with-leaf")
				run(t, path, "commit", "--quiet", "--all", "-m", "use the middle")
			},
			// The commit of vendor/middle is pushed.
			submodule: "vendor/middle/deps/leaf", want: []string{"work in the leaf"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo, path := withSubmodules(t)
			tt.work(t, path)
			// No remote is asked: none of them is there to answer.
			for _, submodule := range []string{"vendor/middle", "vendor/middle/deps/leaf"} {
				run(t, filepath.Join(path, filepath.FromSlash(submodule)), "remote", "set-url", "origin", filepath.Join(t.TempDir(), "gone"))
			}
			refs := refsOf(t, repo)

			unsaved := checkUnsaved(t, remove(t, repo.Dir, worktree.RemoveOptions{Name: "topic"}), path)

			want := make([]string, len(tt.want))
			for i, subject := range tt.want {
				want[i] = only(tt.submodule, subject)
			}
			got := withoutIDs(unsaved.Work)
			slices.Sort(got)
			if !slices.Equal(got, want) {
				t.Errorf("work = %q, want %q", got, want)
			}
			if got := refsOf(t, repo); got != refs {
				t.Errorf("refs after Remove:\n%s\nwant them as before:\n%s", got, refs)
			}
			in := filepath.FromSlash(tt.submodule)
			for i, line := range unsaved.Work {
				id := strings.Fields(line)[1]
				run(t, filepath.Join(repo.Dir, in), "fetch", "--quiet", filepath.Join(path, in), id+":refs/heads/"+fmt.Sprint("kept-", i))
			}
			if err := remove(t, repo.Dir, worktree.RemoveOptions{Name: "topic"}); err != nil {
				t.Fatalf("Remove with the commits on branches of the main working tree: %v", err)
			}
			checkRemoved(t, path)
		})
	}
}

func TestRemoveGoesOnOnceTheCommitsOfASubmoduleArePushed(t *testing.T) {
	repo, path := withSubmodules(t)
	middle := filepath.Join(path, "vendor", "middle")
	run(t, middle, "commit", "--quiet", "--allow-empty", "-m", "local work")
	run(t, path, "commit", "--quiet", "--all", "-m", "use the local work")
	unsaved := checkUnsaved(t, remove(t, repo.Dir, worktree.RemoveOptions{Name: "topic"}), path)
	if got, want := withoutIDs(unsaved.Work), []string{only("vendor/middle", "local work")}; !slices.Equal(got, want) {
		t.Errorf("work = %q, want %q", got, want)
	}

	run(t, middle, "push", "--quiet", "origin", "HEAD:refs/heads/pushed")

	if err := remove(t, repo.Dir, worktree.RemoveOptions{Name: "topic"}); err != nil {
		t.Fatalf("Remove after a push: %v", err)
	}
	checkRemoved(t, path)
}

// Whatever is in the worktree, one command removes it.
// A name can have what makes a terminal show a line that nobody wrote, or
// erase one. The list has each path on a line of its own all the same.
func TestRemoveQuotesAPathThatHasMoreThanCharactersToShow(t *testing.T) {
	repo, path := withSubmodules(t)
	name := "x\n  (nothing else)\x1b[1A\x1b[2Kclean"
	write(t, filepath.Join(path, name), "not committed")
	write(t, filepath.Join(path, "vendor", "middle", name), "not committed")
	run(t, path, "commit", "--quiet", "--allow-empty", "-m", "subject\x1b[2K", "--cleanup=verbatim")
	run(t, path, "switch", "--quiet", "--detach")
	run(t, path, "branch", "--quiet", "--delete", "--force", "topic")

	unsaved := checkUnsaved(t, remove(t, repo.Dir, worktree.RemoveOptions{Name: "topic"}), path)

	want := []string{
		`?? "x\n  (nothing else)\x1b[1A\x1b[2Kclean"`,
		`commit <id>, which no ref reaches: "subject\x1b[2K"`,
		`?? "vendor/middle/x\n  (nothing else)\x1b[1A\x1b[2Kclean"`,
	}
	got := slices.Clone(unsaved.Work)
	for i, line := range got {
		if rest, ok := strings.CutPrefix(line, "commit "); ok {
			_, rest, _ = strings.Cut(rest, ",")
			got[i] = "commit <id>," + rest
		}
	}
	if !slices.Equal(got, want) {
		t.Errorf("work = %q, want %q", got, want)
	}
}

// The name of a submodule is the commit's to choose, and git has its
// repository in a directory of that name. The system names it in its error.
func TestRemoveQuotesTheNameOfASubmoduleThatItCannotLookAt(t *testing.T) {
	tests := []struct {
		name string
		// spoil makes the repository of the submodule at gitDir one that
		// cannot be looked at, for root as well.
		spoil func(t *testing.T, gitDir string)
		want  error
	}{
		{name: "whether it is a repository", want: syscall.ELOOP, spoil: func(t *testing.T, gitDir string) {
			if err := os.Symlink("HEAD", filepath.Join(gitDir, "HEAD")); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "what it has inside", want: syscall.ENOTDIR, spoil: func(t *testing.T, gitDir string) {
			write(t, filepath.Join(gitDir, "HEAD"), "ref: refs/heads/main\n")
			write(t, filepath.Join(gitDir, "modules"), "")
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := gittest.NewRepo(t)
			repo.WriteFile("tracked.txt", "tracked")
			repo.Commit("first")
			add(t, repo.Dir, worktree.AddOptions{Name: "topic"})
			gitDir := filepath.Join(repo.Dir, ".git", "worktrees", "topic", "modules", "v\x1b[1A\x1b[2Kx")
			if err := os.MkdirAll(gitDir, 0o750); err != nil {
				t.Fatal(err)
			}
			tt.spoil(t, gitDir)

			err := remove(t, repo.Dir, worktree.RemoveOptions{Name: "topic"})

			if !errors.Is(err, tt.want) {
				t.Fatalf("error = %v, want %v", err, tt.want)
			}
			if message := err.Error(); !strings.Contains(message, `v\x1b[1A\x1b[2Kx/`) || strings.Contains(message, "\x1b") {
				t.Errorf("error = %q, want the name in it quoted, and nowhere as it is", message)
			}
		})
	}
}

// A submodule of the worktree can have worktrees of its own. Their repository
// is the one of the submodule, which goes with the worktree.
func TestRemoveLeavesAWorktreeWhoseSubmoduleHasAWorktree(t *testing.T) {
	repo, path := withSubmodules(t)
	middle := filepath.Join(path, "vendor", "middle")
	// One where "add" puts it, inside the worktree that goes, and one outside.
	inside, _ := add(t, middle, worktree.AddOptions{Name: "fix"})
	write(t, filepath.Join(inside, "note.txt"), "not committed")
	// git names a worktree by its path without symbolic links, and the
	// directory for temporary files is behind one on macOS.
	parent, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(parent, "outside")
	run(t, middle, "worktree", "add", "--quiet", "--detach", outside)
	// git finds nothing of this one any more.
	gone := filepath.Join(t.TempDir(), "gone")
	run(t, middle, "worktree", "add", "--quiet", "--detach", gone)
	if err := os.RemoveAll(gone); err != nil {
		t.Fatal(err)
	}

	unsaved := checkUnsaved(t, remove(t, repo.Dir, worktree.RemoveOptions{Name: "topic"}), path)

	want := []string{
		"worktree " + inside + " of vendor/middle, whose repository goes with this worktree",
		"worktree " + outside + " of vendor/middle, whose repository goes with this worktree",
	}
	if !slices.Equal(unsaved.Work, want) {
		t.Errorf("work = %q, want %q", unsaved.Work, want)
	}
	if got := readFile(t, filepath.Join(inside, "note.txt")); got != "not committed" {
		t.Errorf("the file in the worktree of the submodule = %q, want it untouched", got)
	}

	// Removed where it was made, each is looked at as any other worktree.
	if err := remove(t, middle, worktree.RemoveOptions{Name: "fix"}); err == nil {
		t.Error("Remove of the worktree of the submodule succeeded, want its untracked file to keep it")
	}
	if err := remove(t, middle, worktree.RemoveOptions{Name: "fix", Force: true}); err != nil {
		t.Fatalf("Remove of the worktree of the submodule, with Force: %v", err)
	}
	run(t, middle, "worktree", "remove", outside)
	if err := remove(t, repo.Dir, worktree.RemoveOptions{Name: "topic"}); err != nil {
		t.Fatalf("Remove once the submodule has no worktree: %v", err)
	}
	checkRemoved(t, path)
}

func TestRemoveWithForceDoesNotLook(t *testing.T) {
	repo, path := withSubmodules(t)
	middle := filepath.Join(path, "vendor", "middle")
	write(t, filepath.Join(middle, "middle.txt"), "tried")
	run(t, middle, "stash", "push", "--quiet")
	run(t, middle, "commit", "--quiet", "--allow-empty", "-m", "local work")
	write(t, filepath.Join(middle, "new.txt"), "new")
	write(t, filepath.Join(path, "tracked.txt"), "changed")
	// To look at this submodule fails.
	write(t, filepath.Join(middle, "deps", "leaf", ".git"), "not what git writes")
	if err := remove(t, repo.Dir, worktree.RemoveOptions{Name: "topic"}); err == nil {
		t.Fatal("Remove without Force succeeded")
	}
	refs := refsOf(t, repo)

	if err := remove(t, repo.Dir, worktree.RemoveOptions{Name: "topic", Force: true}); err != nil {
		t.Fatalf("Remove with Force: %v", err)
	}

	checkRemoved(t, path)
	if got := refsOf(t, repo); got != refs {
		t.Errorf("refs after Remove:\n%s\nwant them as before:\n%s", got, refs)
	}
}

// headOf returns the commit that HEAD of the worktree at path is at.
func headOf(t *testing.T, path string) string {
	t.Helper()
	return run(t, path, "rev-parse", "HEAD")
}

// The reflog of HEAD goes with the worktree, so that nothing names the commits
// once it is gone. Remove goes on once a branch does.
func TestRemoveLeavesAWorktreeWithCommitsThatNoRefReaches(t *testing.T) {
	tests := []struct {
		name string
		// work is done in the worktree at path, which is on a detached HEAD.
		work func(t *testing.T, path string)
		// want is the work listed, with <head> for the commit HEAD is at.
		want []string
	}{
		{
			name: "one commit",
			work: func(t *testing.T, path string) {
				run(t, path, "commit", "--quiet", "--allow-empty", "-m", "on no branch")
			},
			want: []string{"commit <head>, which no ref reaches: on no branch"},
		},
		{
			// Whatever keeps the newest one keeps the other.
			name: "commits made one on the other",
			work: func(t *testing.T, path string) {
				run(t, path, "commit", "--quiet", "--allow-empty", "-m", "on no branch")
				run(t, path, "commit", "--quiet", "--allow-empty", "-m", "on no branch either")
			},
			want: []string{"commit <head> and 1 before it, which no ref reaches: on no branch either"},
		},
		{
			// The refs of a bisect are those of the worktree alone, and go with it.
			name: "commits that only the refs of a bisect reach",
			work: func(t *testing.T, path string) {
				run(t, path, "commit", "--quiet", "--allow-empty", "-m", "good")
				run(t, path, "commit", "--quiet", "--allow-empty", "-m", "bad")
				run(t, path, "bisect", "start", "HEAD", "HEAD~1")
				if refs, err := gitIn(path).Output(t.Context(), "for-each-ref", "--points-at", "HEAD", "refs/bisect"); err != nil || refs == "" {
					t.Fatalf("no ref of the bisect is at HEAD: %q, %v", refs, err)
				}
			},
			want: []string{"commit <head> and 1 before it, which no ref reaches: bad"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo, path := withSubmodules(t)
			run(t, path, "switch", "--quiet", "--detach")
			tt.work(t, path)
			head := headOf(t, path)
			refs := refsOf(t, repo)

			unsaved := checkUnsaved(t, remove(t, repo.Dir, worktree.RemoveOptions{Name: "topic"}), path)

			want := make([]string, len(tt.want))
			for i, line := range tt.want {
				want[i] = strings.ReplaceAll(line, "<head>", head)
			}
			if !slices.Equal(unsaved.Work, want) {
				t.Errorf("work = %q, want %q", unsaved.Work, want)
			}
			if got := refsOf(t, repo); got != refs {
				t.Errorf("refs after Remove:\n%s\nwant them as before:\n%s", got, refs)
			}

			repo.Git("branch", "kept", head)
			if err := remove(t, repo.Dir, worktree.RemoveOptions{Name: "topic"}); err != nil {
				t.Fatalf("Remove with the commits on a branch: %v", err)
			}
			checkRemoved(t, path)
		})
	}
}

// All that would be lost is listed at once.
func TestRemoveListsChangesNextToCommitsThatNoRefReaches(t *testing.T) {
	repo, path := withSubmodules(t)
	run(t, path, "switch", "--quiet", "--detach")
	run(t, path, "commit", "--quiet", "--allow-empty", "-m", "on no branch")
	write(t, filepath.Join(path, "new.txt"), "new")

	unsaved := checkUnsaved(t, remove(t, repo.Dir, worktree.RemoveOptions{Name: "topic"}), path)

	if got, want := withoutIDs(unsaved.Work), []string{"?? new.txt", "commit <id>, which no ref reaches: on no branch"}; !slices.Equal(got, want) {
		t.Errorf("work = %q, want %q", got, want)
	}
}

func TestRemoveGoesOnWithACommitThatARefReachesOrWithForce(t *testing.T) {
	tests := []struct {
		name string
		// work leaves the worktree at path with a commit made in it.
		work func(t *testing.T, path string)
		o    worktree.RemoveOptions
	}{
		{
			name: "on the branch of the worktree",
			work: func(t *testing.T, path string) {
				run(t, path, "commit", "--quiet", "--allow-empty", "-m", "on the branch")
			},
		},
		{
			name: "on a detached HEAD that a tag is at",
			work: func(t *testing.T, path string) {
				run(t, path, "switch", "--quiet", "--detach")
				run(t, path, "commit", "--quiet", "--allow-empty", "-m", "tagged")
				run(t, path, "tag", "kept")
			},
		},
		{
			name: "on a detached HEAD that a snapshot is at",
			work: func(t *testing.T, path string) {
				run(t, path, "switch", "--quiet", "--detach")
				run(t, path, "commit", "--quiet", "--allow-empty", "-m", "in a snapshot")
				if _, err := snapshot.Create(t.Context(), gitIn(path), snapshot.CreateOptions{Ref: "refs/strand/snapshots/kept"}, io.Discard); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			// With --force nothing is looked at.
			name: "on a detached HEAD, with force",
			work: func(t *testing.T, path string) {
				run(t, path, "switch", "--quiet", "--detach")
				run(t, path, "commit", "--quiet", "--allow-empty", "-m", "on no branch")
			},
			o: worktree.RemoveOptions{Force: true},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo, path := withSubmodules(t)
			tt.work(t, path)
			tt.o.Name = "topic"

			if err := remove(t, repo.Dir, tt.o); err != nil {
				t.Fatal(err)
			}

			checkRemoved(t, path)
		})
	}
}

func TestRemoveRemovesACleanWorktreeAndKeepsItsBranch(t *testing.T) {
	repo, path := withSubmodules(t)
	// Work that is somewhere else when the worktree is gone: a commit on the
	// branch, and a commit on a detached HEAD that a tag keeps.
	run(t, path, "commit", "--quiet", "--allow-empty", "-m", "on the branch")
	run(t, path, "switch", "--quiet", "--detach")
	run(t, path, "commit", "--quiet", "--allow-empty", "-m", "tagged")
	run(t, path, "tag", "kept")
	// Ignored files are not work.
	write(t, filepath.Join(path, ".env"), "SECRET=1")

	// From inside the worktree, as a user who is done with it.
	if err := remove(t, path, worktree.RemoveOptions{Name: "topic"}); err != nil {
		t.Fatalf("Remove: %v", err)
	}

	checkRemoved(t, path)
	if subject := repo.Git("log", "-1", "--format=%s", "topic"); subject != "on the branch" {
		t.Errorf("branch topic is at %q, want it kept with its commit", subject)
	}
	if listed := repo.Git("worktree", "list", "--porcelain"); strings.Contains(listed, path) {
		t.Errorf("git still lists the worktree:\n%s", listed)
	}
}

func TestRemoveLeavesALockedWorktreeToGit(t *testing.T) {
	repo, path := withSubmodules(t)
	repo.Git("worktree", "lock", path)

	err := remove(t, repo.Dir, worktree.RemoveOptions{Name: "topic", Force: true})

	if err == nil {
		t.Error("Remove of a locked worktree succeeded, want git's refusal")
	}
	if _, err := os.Stat(path); err != nil {
		t.Errorf("the locked worktree is gone: %v", err)
	}
}

// Another worktree of the repository can be inside the one that goes. Where the
// path is .worktrees there too, as with "git worktree add .worktrees/inner",
// git ignores it by the line that Add has written to info/exclude.
func TestRemoveLeavesAWorktreeThatHasAnotherOneInside(t *testing.T) {
	repo := gittest.NewRepo(t)
	repo.Commit("first")
	path, _ := add(t, repo.Dir, worktree.AddOptions{Name: "topic"})
	inside := filepath.Join(path, ".worktrees", "inner")
	run(t, path, "worktree", "add", "--quiet", "--detach", inside)
	write(t, filepath.Join(inside, "note.txt"), "not committed")
	// git finds nothing of this one any more.
	gone := filepath.Join(path, ".worktrees", "gone")
	run(t, path, "worktree", "add", "--quiet", "--detach", gone)
	if err := os.RemoveAll(gone); err != nil {
		t.Fatal(err)
	}
	// This one is next to the worktree, and its path starts with the same characters.
	beside, _ := add(t, repo.Dir, worktree.AddOptions{Name: "topic-2"})

	unsaved := checkUnsaved(t, remove(t, repo.Dir, worktree.RemoveOptions{Name: "topic"}), path)

	if want := []string{"worktree " + inside + ", which is inside this one"}; !slices.Equal(unsaved.Work, want) {
		t.Errorf("work = %q, want %q", unsaved.Work, want)
	}
	if got := readFile(t, filepath.Join(inside, "note.txt")); got != "not committed" {
		t.Errorf("the file in the worktree inside = %q, want it untouched", got)
	}

	run(t, path, "worktree", "remove", "--force", inside)
	if err := remove(t, repo.Dir, worktree.RemoveOptions{Name: "topic"}); err != nil {
		t.Fatalf("Remove once there is no worktree inside: %v", err)
	}
	checkRemoved(t, path)
	if _, err := os.Stat(beside); err != nil {
		t.Errorf("the worktree beside it is gone: %v", err)
	}
}

// git does not look at such a worktree either.
func TestRemoveOfAWorktreeWhoseDirectoryIsGone(t *testing.T) {
	repo, path := withSubmodules(t)
	if err := os.RemoveAll(path); err != nil {
		t.Fatal(err)
	}

	if err := remove(t, repo.Dir, worktree.RemoveOptions{Name: "topic"}); err != nil {
		t.Fatalf("Remove: %v", err)
	}

	if list := repo.Git("worktree", "list", "--porcelain"); strings.Contains(list, path) {
		t.Errorf("git still lists the worktree:\n%s", list)
	}
}

// A directory without a .git of its own is no worktree: git there answers for
// the working tree around it, and a change of that one is not work that goes
// with the worktree. Nothing is looked at, and git refuses, forced or not, also
// where it keeps the worktree on the list as it is locked. What is in the
// directory stays.
func TestRemoveOfAWorktreeWhoseDirectoryIsNoWorktree(t *testing.T) {
	for _, lock := range []bool{false, true} {
		t.Run(fmt.Sprintf("lock=%t", lock), func(t *testing.T) {
			repo := gittest.NewRepo(t)
			repo.WriteFile("tracked.txt", "committed")
			repo.Commit("first")
			path, _ := add(t, repo.Dir, worktree.AddOptions{Name: "topic", Lock: lock})
			if err := os.Remove(filepath.Join(path, ".git")); err != nil {
				t.Fatal(err)
			}
			write(t, filepath.Join(path, "note.txt"), "not committed")
			repo.WriteFile("tracked.txt", "changed in the main working tree")

			for _, force := range []bool{false, true} {
				err := remove(t, repo.Dir, worktree.RemoveOptions{Name: "topic", Force: force})
				if unsaved, ok := errors.AsType[*worktree.UnsavedError](err); ok {
					t.Fatalf("force=%t: Remove lists work of the working tree around it: %q", force, unsaved.Work)
				}
				if !git.ExitedWith(err, 128) {
					t.Errorf("force=%t: error = %v, want git's refusal", force, err)
				}
			}

			if got := readFile(t, filepath.Join(path, "note.txt")); got != "not committed" {
				t.Errorf("the file in the directory = %q, want it untouched", got)
			}
			if list := repo.Git("worktree", "list", "--porcelain"); !strings.Contains(list, path) {
				t.Errorf("git does not list the worktree any more:\n%s", list)
			}
		})
	}
}

func TestRemoveOfAnUnknownName(t *testing.T) {
	repo := gittest.NewRepo(t)
	repo.Commit("first")
	// A directory in the right place that is not a worktree is not removed.
	repo.WriteFile(".worktrees/topic/keep.txt", "keep")

	err := remove(t, repo.Dir, worktree.RemoveOptions{Name: "topic", Force: true})

	if err == nil || !strings.Contains(err.Error(), "there is no worktree 'topic'") {
		t.Errorf("error = %v, want that there is no such worktree", err)
	}
	if _, err := os.Stat(filepath.Join(repo.Dir, ".worktrees", "topic", "keep.txt")); err != nil {
		t.Errorf("the directory was touched: %v", err)
	}
}

// withLibrary returns a repository with the submodule vendor/lib, of which
// upstream is the remote, recorded at the commit of the tag v1. The tag is on
// no branch, so that none of the remote-tracking branches reaches the commit.
func withLibrary(t *testing.T) (repo, upstream gittest.Repo) {
	t.Helper()
	repo = gittest.NewRepo(t)
	upstream = gittest.InitRepo(t)
	upstream.WriteFile("lib.txt", "lib")
	upstream.Commit("on main")
	upstream.Commit("more on main")
	upstream.Git("switch", "--quiet", "--detach")
	upstream.Commit("released")
	upstream.Git("tag", "v1")
	upstream.Git("switch", "--quiet", "main")
	repo.AddSubmodule(upstream, "vendor/lib")
	run(t, filepath.Join(repo.Dir, "vendor", "lib"), "switch", "--quiet", "--detach", "v1")
	repo.Commit("record vendor/lib at v1")
	return repo, upstream
}

// tagAgain gives upstream, of withLibrary, the tag v2 at another commit that
// is on no branch.
func tagAgain(upstream gittest.Repo) {
	upstream.Git("switch", "--quiet", "--detach")
	upstream.Commit("released again")
	upstream.Git("tag", "v2")
	upstream.Git("switch", "--quiet", "main")
}

// A submodule is often at a commit that none of its remote-tracking branches
// reaches. In a worktree that nothing was done in, the main working tree has
// that commit as well, so nothing is lost and there is no remote to ask.
func TestRemoveOfAWorktreeWhoseSubmodulesNothingWasDoneIn(t *testing.T) {
	tests := []struct {
		name string
		// record changes how repo records vendor/lib.
		record func(t *testing.T, repo, upstream gittest.Repo)
	}{
		{name: "submodule at a tag that is on no branch", record: func(*testing.T, gittest.Repo, gittest.Repo) {}},
		{
			// The clone in the worktree has the tag, and the main working
			// tree does not.
			name:   "submodule whose remote has got another tag that is on no branch",
			record: func(_ *testing.T, _, upstream gittest.Repo) { tagAgain(upstream) },
		},
		{
			// git clones the tip alone and then fetches the commit by its
			// id, without history from the one to the other.
			name: "shallow submodule below the tip of its branch",
			record: func(t *testing.T, repo, _ gittest.Repo) {
				run(t, filepath.Join(repo.Dir, "vendor", "lib"), "switch", "--quiet", "--detach", "origin/main~1")
				repo.Git("config", "--file", ".gitmodules", "submodule.vendor/lib.shallow", "true")
				repo.Commit("record vendor/lib below the tip, shallow")
			},
		},
		{
			name: "submodule on a branch of its remote",
			record: func(t *testing.T, repo, _ gittest.Repo) {
				run(t, filepath.Join(repo.Dir, "vendor", "lib"), "switch", "--quiet", "--detach", "origin/main")
				repo.Commit("record vendor/lib at the tip")
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo, upstream := withLibrary(t)
			tt.record(t, repo, upstream)
			// The clone is made over the transport of a remote on another
			// machine, which a shallow clone needs.
			repo.Git("config", "submodule.vendor/lib.url", "file://"+upstream.Dir)
			path, _ := add(t, repo.Dir, worktree.AddOptions{Name: "topic"})
			if err := os.Rename(upstream.Dir, upstream.Dir+".gone"); err != nil {
				t.Fatal(err)
			}

			if err := remove(t, repo.Dir, worktree.RemoveOptions{Name: "topic"}); err != nil {
				t.Fatalf("Remove: %v", err)
			}
			checkRemoved(t, path)
		})
	}
}

// Nothing in a submodule says that a remote has a commit that only a tag of
// the remote reaches. It is taken for one that was made there until the main
// working tree has it too.
func TestRemoveGoesOnOnceTheMainWorkingTreeHasTheTagThatASubmoduleIsAt(t *testing.T) {
	repo, upstream := withLibrary(t)
	path, _ := add(t, repo.Dir, worktree.AddOptions{Name: "topic"})
	tagAgain(upstream)
	lib := filepath.Join(path, "vendor", "lib")
	run(t, lib, "fetch", "--quiet", "origin", "tag", "v2")
	run(t, lib, "switch", "--quiet", "--detach", "v2")
	run(t, path, "commit", "--quiet", "--all", "-m", "record vendor/lib at v2")

	unsaved := checkUnsaved(t, remove(t, repo.Dir, worktree.RemoveOptions{Name: "topic"}), path)
	if got, want := withoutIDs(unsaved.Work), []string{only("vendor/lib", "released again")}; !slices.Equal(got, want) {
		t.Errorf("work = %q, want %q", got, want)
	}

	run(t, filepath.Join(repo.Dir, "vendor", "lib"), "fetch", "--quiet", "--tags", "origin")
	if err := remove(t, repo.Dir, worktree.RemoveOptions{Name: "topic"}); err != nil {
		t.Fatalf("Remove with the tag in the main working tree: %v", err)
	}
	checkRemoved(t, path)
}

// The repository of a submodule names a work tree. git fails there if it is
// gone, as it is while the main working tree is without the submodule.
func TestRemoveLooksWhileTheMainWorkingTreeIsWithoutTheSubmodule(t *testing.T) {
	repo, _ := withLibrary(t)
	path, _ := add(t, repo.Dir, worktree.AddOptions{Name: "topic"})
	untouched, _ := add(t, repo.Dir, worktree.AddOptions{Name: "untouched"})
	run(t, filepath.Join(path, "vendor", "lib"), "commit", "--quiet", "--allow-empty", "-m", "local work")
	run(t, path, "commit", "--quiet", "--all", "-m", "use the local work")
	if err := os.RemoveAll(filepath.Join(repo.Dir, "vendor")); err != nil {
		t.Fatal(err)
	}
	if _, err := gitIn(modules(repo, "vendor/lib")).Output(t.Context(), "rev-parse", "HEAD"); err == nil {
		t.Fatal("git works in the repository of vendor/lib, want it to fail without the work tree")
	}

	// That repository still has the commit that vendor/lib is at here.
	if err := remove(t, repo.Dir, worktree.RemoveOptions{Name: "untouched"}); err != nil {
		t.Fatalf("Remove of a worktree that nothing was done in: %v", err)
	}
	checkRemoved(t, untouched)

	unsaved := checkUnsaved(t, remove(t, repo.Dir, worktree.RemoveOptions{Name: "topic"}), path)
	if got, want := withoutIDs(unsaved.Work), []string{only("vendor/lib", "local work")}; !slices.Equal(got, want) {
		t.Errorf("work = %q, want %q", got, want)
	}
}

// git removes the repository of every submodule with the worktree, also of
// one that is not checked out any more. Nothing in the working tree tells of
// the commits there.
func TestRemoveLooksInTheRepositoryOfASubmoduleThatIsNotCheckedOut(t *testing.T) {
	tests := []struct {
		name string
		// leave takes vendor/lib out of the worktree at path.
		leave func(t *testing.T, path string)
	}{
		{name: "after a deinit", leave: func(t *testing.T, path string) {
			run(t, path, "submodule", "--quiet", "deinit", "--force", "vendor/lib")
		}},
		{name: "on a branch without the submodule", leave: func(t *testing.T, path string) {
			run(t, path, "switch", "--quiet", "-c", "plain-"+filepath.Base(path))
			run(t, path, "rm", "--quiet", "vendor/lib")
			run(t, path, "commit", "--quiet", "-m", "without vendor/lib")
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo, _ := withLibrary(t)
			path, _ := add(t, repo.Dir, worktree.AddOptions{Name: "topic"})
			untouched, _ := add(t, repo.Dir, worktree.AddOptions{Name: "untouched"})
			lib := filepath.Join(path, "vendor", "lib")
			run(t, lib, "commit", "--quiet", "--allow-empty", "-m", "local work")
			run(t, path, "commit", "--quiet", "--all", "-m", "use the local work")
			tt.leave(t, path)
			tt.leave(t, untouched)
			if changed, err := gitIn(path).Output(t.Context(), "status", "--short"); err != nil || changed != "" {
				t.Fatalf("git status = %q, %v, want a worktree without changes", changed, err)
			}

			if err := remove(t, repo.Dir, worktree.RemoveOptions{Name: "untouched"}); err != nil {
				t.Fatalf("Remove of a worktree that nothing was done in: %v", err)
			}
			checkRemoved(t, untouched)

			gitDir := filepath.Join(modules(repo), "worktrees", "topic", "modules", "vendor", "lib")
			unsaved := checkUnsaved(t, remove(t, repo.Dir, worktree.RemoveOptions{Name: "topic"}), path)
			if got, want := withoutIDs(unsaved.Work), []string{only(gitDir, "local work")}; !slices.Equal(got, want) {
				t.Errorf("work = %q, want %q", got, want)
			}

			if _, err := inGitDir(gitDir).Output(t.Context(), "push", "--quiet", modules(repo, "vendor/lib"), "HEAD:refs/heads/kept"); err != nil {
				t.Fatal(err)
			}
			if err := remove(t, repo.Dir, worktree.RemoveOptions{Name: "topic"}); err != nil {
				t.Fatalf("Remove with the commit on a branch of the main working tree: %v", err)
			}
			checkRemoved(t, path)
		})
	}
}

// The repository of a submodule that was cloned in place is in its directory,
// and not where git keeps the others.
func TestRemoveLooksInASubmoduleThatWasClonedInPlace(t *testing.T) {
	repo, upstream := withLibrary(t)
	repo.Git("worktree", "add", "--quiet", filepath.Join(".worktrees", "topic"))
	path := filepath.Join(repo.Dir, ".worktrees", "topic")
	lib := filepath.Join(path, "vendor", "lib")
	run(t, path, "clone", "--quiet", upstream.Dir, lib)
	run(t, lib, "commit", "--quiet", "--allow-empty", "-m", "local work")
	run(t, path, "commit", "--quiet", "--all", "-m", "use the local work")
	if info, err := os.Stat(filepath.Join(lib, ".git")); err != nil || !info.IsDir() {
		t.Fatalf("vendor/lib has no repository in its directory: %v", err)
	}

	unsaved := checkUnsaved(t, remove(t, repo.Dir, worktree.RemoveOptions{Name: "topic"}), path)

	if got, want := withoutIDs(unsaved.Work), []string{only("vendor/lib", "local work")}; !slices.Equal(got, want) {
		t.Errorf("work = %q, want %q", got, want)
	}
}

// git keeps the repository of a submodule in "modules/<name>". If the main
// working tree has one with the name vendor/lib, "modules/vendor" is there and
// is no repository.
func TestRemoveLooksInASubmoduleWhoseNameIsADirectoryOfAnother(t *testing.T) {
	repo, upstream := withLibrary(t)
	repo.Git("switch", "--quiet", "--orphan", "flat")
	// As a branch that was fetched: the submodule was never checked out here.
	repo.WriteFile(".gitmodules", "[submodule \"vendor\"]\n\tpath = vendor\n\turl = "+upstream.Dir+"\n")
	repo.Git("add", ".gitmodules")
	repo.Git("update-index", "--add", "--cacheinfo", "160000,"+upstream.Git("rev-parse", "main")+",vendor")
	repo.Git("commit", "--quiet", "-m", "vendor is the library")
	repo.Git("switch", "--quiet", "--force", "main")
	path, _ := add(t, repo.Dir, worktree.AddOptions{Name: "topic", CommitIsh: new("flat")})
	if _, err := os.Stat(modules(repo, "vendor")); err != nil {
		t.Fatalf("the main repository has no modules/vendor: %v", err)
	}
	run(t, filepath.Join(path, "vendor"), "commit", "--quiet", "--allow-empty", "-m", "local work")
	run(t, path, "commit", "--quiet", "--all", "-m", "use the local work")

	unsaved := checkUnsaved(t, remove(t, repo.Dir, worktree.RemoveOptions{Name: "topic"}), path)

	if got, want := withoutIDs(unsaved.Work), []string{only("vendor", "local work")}; !slices.Equal(got, want) {
		t.Errorf("work = %q, want %q", got, want)
	}
}

// git does not tell a revision from a file of the same name, unless told where
// the revisions end.
func TestRemoveOfAWorktreeWithFilesThatHaveTheNameOfARevision(t *testing.T) {
	repo := gittest.NewRepo(t)
	upstream := gittest.InitRepo(t)
	for _, r := range []gittest.Repo{repo, upstream} {
		r.WriteFile("HEAD", "a file")
		r.WriteFile("refs/stash", "a file")
	}
	upstream.Commit("lib")
	repo.AddSubmodule(upstream, "vendor/lib")
	clean, _ := add(t, repo.Dir, worktree.AddOptions{Name: "clean"})
	path, _ := add(t, repo.Dir, worktree.AddOptions{Name: "topic", Detach: true, CommitIsh: new("main")})
	lib := filepath.Join(path, "vendor", "lib")
	write(t, filepath.Join(lib, "HEAD"), "tried")
	run(t, lib, "stash", "push", "--quiet", "-m", "tried")
	run(t, lib, "commit", "--quiet", "--allow-empty", "-m", "local work")
	run(t, path, "commit", "--quiet", "--all", "-m", "use the local work")

	if err := remove(t, repo.Dir, worktree.RemoveOptions{Name: "clean"}); err != nil {
		t.Fatalf("Remove of a worktree that nothing was done in: %v", err)
	}
	checkRemoved(t, clean)

	unsaved := checkUnsaved(t, remove(t, repo.Dir, worktree.RemoveOptions{Name: "topic"}), path)
	want := []string{
		"commit <id>, which no ref reaches: use the local work",
		only("vendor/lib", "local work"),
		only("vendor/lib", "On (no branch): tried"),
	}
	got := withoutIDs(unsaved.Work)
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("work = %q, want %q", got, want)
	}
}

// A clone has no repository of a submodule until the submodule is checked
// out in the main working tree. A worktree of it has the only one.
func TestRemoveListsOnlySomeOfManyCommits(t *testing.T) {
	origin, _ := withLibrary(t)
	repo := gittest.InitRepo(t)
	repo.Git("pull", "--quiet", origin.Dir, "main")
	path, _ := add(t, repo.Dir, worktree.AddOptions{Name: "topic"})
	lib := filepath.Join(path, "vendor", "lib")
	for i := range 12 {
		run(t, lib, "switch", "--quiet", "-c", fmt.Sprint("try-", i), "v1")
		run(t, lib, "commit", "--quiet", "--allow-empty", "-m", fmt.Sprint("try ", i))
	}
	run(t, lib, "switch", "--quiet", "--detach", "v1")

	unsaved := checkUnsaved(t, remove(t, repo.Dir, worktree.RemoveOptions{Name: "topic"}), path)

	// Ten of the commits and a line for the rest.
	if len(unsaved.Work) != 11 || unsaved.Work[10] != "2 more commits in vendor/lib, which only this worktree has" {
		t.Errorf("work = %q, want ten commits and a line for the other two", unsaved.Work)
	}
}

// The worktree has two paths more than are listed, and its submodule one: a
// line that counts a single path would only take the place of that path's own.
func TestRemoveListsOnlySomeOfManyChanges(t *testing.T) {
	repo, path := withSubmodules(t)
	var want []string
	for i := range 22 {
		name := fmt.Sprintf("new-%02d.txt", i)
		write(t, filepath.Join(path, name), "")
		if i < 20 {
			want = append(want, "?? "+name)
		}
	}
	want = append(want, "2 more paths that are changed or untracked")
	for i := range 21 {
		name := fmt.Sprintf("new-%02d.txt", i)
		write(t, filepath.Join(path, "vendor", "middle", name), "")
		want = append(want, "?? vendor/middle/"+name)
	}

	unsaved := checkUnsaved(t, remove(t, repo.Dir, worktree.RemoveOptions{Name: "topic"}), path)

	if !slices.Equal(unsaved.Work, want) {
		t.Errorf("work = %q, want %q", unsaved.Work, want)
	}

	// One more in the submodule, and they are counted there too.
	write(t, filepath.Join(path, "vendor", "middle", "new-21.txt"), "")
	want = append(want[:len(want)-1], "2 more paths in vendor/middle that are changed or untracked")

	unsaved = checkUnsaved(t, remove(t, repo.Dir, worktree.RemoveOptions{Name: "topic"}), path)

	if !slices.Equal(unsaved.Work, want) {
		t.Errorf("with one more: work = %q, want %q", unsaved.Work, want)
	}
}

// withoutIDs replaces the commit ids, which differ from run to run.
func withoutIDs(work []string) []string {
	plain := make([]string, len(work))
	for i, line := range work {
		plain[i] = line
		if rest, ok := strings.CutPrefix(line, "commit "); ok {
			id := rest[:strings.IndexAny(rest, " ,")]
			plain[i] = "commit <id>" + strings.TrimPrefix(rest, id)
		}
	}
	return plain
}
