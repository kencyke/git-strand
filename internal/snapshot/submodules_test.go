package snapshot_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/kencyke/git-strand/internal/snapshot"
	"github.com/kencyke/git-strand/internal/testutil/gittest"
)

// repoWithSubmodule has the repository upstream as a submodule at vendor/sub,
// and a change of its own.
func repoWithSubmodule(t *testing.T) (repo, upstream gittest.Repo) {
	t.Helper()
	repo = gittest.NewRepo(t)
	upstream = gittest.InitRepo(t)
	upstream.WriteFile("sub.txt", "one\n")
	upstream.Commit("one")
	repo.AddSubmodule(upstream, "vendor/sub")
	repo.WriteFile("a.txt", "new\n")
	return repo, upstream
}

// inSubmodule runs git in the submodule of repo.
func inSubmodule(t *testing.T, repo gittest.Repo, args ...string) string {
	t.Helper()
	return gittest.Git(t, filepath.Join(repo.Dir, "vendor", "sub"), args...)
}

func TestCreateRecordsASubmoduleAsItsCommit(t *testing.T) {
	repo, upstream := repoWithSubmodule(t)
	// The submodule moves to a commit that its remote has.
	upstream.WriteFile("sub.txt", "two\n")
	two := upstream.Commit("two")
	inSubmodule(t, repo, "pull", "--quiet", "origin", "main")

	commit, messages := create(t, repo.Dir, snapshot.CreateOptions{Ref: "refs/strand/snapshots/exp"})

	if got, want := repo.Git("ls-tree", commit, "vendor/sub"), "160000 commit "+two+"\tvendor/sub"; got != want {
		t.Errorf("vendor/sub in the snapshot = %q, want %q", got, want)
	}
	// And no warning after that.
	if want := "\n  A\ta.txt\n  M\tvendor/sub\n"; !strings.HasSuffix(messages, want) {
		t.Errorf("messages = %q, want them to end with %q", messages, want)
	}
}

// unpublished is the warning for vendor/sub at a commit that is not pushed.
func unpublished(commit string) string {
	return "Warning: the submodule vendor/sub is at " + commit + ", which none of its remote-tracking branches reaches.\n"
}

// "git add --all" passes over a submodule that is set to be ignored.
func TestCreateRecordsASubmoduleThatGitIsToldToIgnore(t *testing.T) {
	for name, ignore := range map[string]func(repo gittest.Repo){
		"in .gitmodules": func(repo gittest.Repo) {
			repo.Git("config", "--file", ".gitmodules", "submodule.vendor/sub.ignore", "all")
			repo.Git("commit", "--quiet", "-m", "ignore", ".gitmodules")
		},
		"in the configuration": func(repo gittest.Repo) {
			repo.Git("config", "submodule.vendor/sub.ignore", "all")
		},
	} {
		t.Run(name, func(t *testing.T) {
			repo, _ := repoWithSubmodule(t)
			ignore(repo)
			inSubmodule(t, repo, "commit", "--quiet", "--allow-empty", "-m", "local")
			local := inSubmodule(t, repo, "rev-parse", "HEAD")
			index := repo.Git("ls-files", "--stage")

			commit, messages := create(t, repo.Dir, snapshot.CreateOptions{Ref: "refs/strand/snapshots/exp"})

			if got, want := repo.Git("ls-tree", commit, "vendor/sub"), "160000 commit "+local+"\tvendor/sub"; got != want {
				t.Errorf("vendor/sub in the snapshot = %q, want %q", got, want)
			}
			if want := "\n  A\ta.txt\n  M\tvendor/sub\n" + unpublished(local); !strings.HasSuffix(messages, want) {
				t.Errorf("messages = %q, want them to end with %q", messages, want)
			}
			if got := repo.Git("ls-files", "--stage"); got != index {
				t.Errorf("index = %q, want it as it was, %q", got, index)
			}
		})
	}
}

// A snapshot can stay where it is made, so that a commit that no remote has is
// no error. But "git push --recurse-submodules=check" does not always see it.
// No remote is there to answer here.
func TestCreateRecordsASubmoduleAtACommitThatNoRemoteHas(t *testing.T) {
	tests := []struct {
		name string
		// record is run once the submodule is at the commit.
		record func(repo gittest.Repo)
	}{
		{name: "that HEAD does not record", record: func(gittest.Repo) {}},
		// git passes over such a submodule when the snapshot is pushed.
		{name: "of a submodule without remote-tracking branches", record: func(repo gittest.Repo) {
			repo.Git("-C", "vendor/sub", "remote", "remove", "origin")
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo, upstream := repoWithSubmodule(t)
			repo.WriteFile("vendor/sub/sub.txt", "local\n")
			inSubmodule(t, repo, "commit", "--quiet", "--all", "-m", "local")
			local := inSubmodule(t, repo, "rev-parse", "HEAD")
			tt.record(repo)
			if err := os.Rename(upstream.Dir, upstream.Dir+".gone"); err != nil {
				t.Fatal(err)
			}

			// Asked again, it warns again.
			for range 2 {
				commit, messages := create(t, repo.Dir, snapshot.CreateOptions{Ref: "refs/strand/snapshots/exp"})

				if got, want := repo.Git("ls-tree", commit, "vendor/sub"), "160000 commit "+local+"\tvendor/sub"; got != want {
					t.Errorf("vendor/sub in the snapshot = %q, want %q", got, want)
				}
				if want := unpublished(local); !strings.HasSuffix(messages, want) {
					t.Errorf("messages = %q, want them to end with %q", messages, want)
				}
			}
		})
	}
}

// A submodule is often at a commit that only a tag of its remote reaches.
// Nothing in the submodule says that a remote has it, but the snapshot changes
// nothing about it if HEAD records it too.
func TestCreateDoesNotWarnOfASubmoduleThatIsAsInHead(t *testing.T) {
	repo, upstream := repoWithSubmodule(t)
	upstream.Git("switch", "--quiet", "--detach")
	upstream.Commit("released")
	upstream.Git("tag", "v1")
	inSubmodule(t, repo, "fetch", "--quiet", "origin", "tag", "v1")
	inSubmodule(t, repo, "switch", "--quiet", "--detach", "v1")
	repo.Git("add", "vendor/sub")
	repo.Git("commit", "--quiet", "-m", "record vendor/sub at v1")

	_, messages := create(t, repo.Dir, snapshot.CreateOptions{Ref: "refs/strand/snapshots/exp"})

	if strings.Contains(messages, "Warning: ") {
		t.Errorf("messages = %q, want no warning", messages)
	}
}

// As in a worktree that "git worktree add" made, which has the directories of
// the submodules and nothing in them.
func TestCreateRecordsASubmoduleThatIsNotCheckedOutAsHeadDoes(t *testing.T) {
	repo, _ := repoWithSubmodule(t)
	recorded := repo.Git("ls-tree", "HEAD", "vendor/sub")
	repo.Git("submodule", "--quiet", "deinit", "--force", "vendor/sub")

	commit, messages := create(t, repo.Dir, snapshot.CreateOptions{Ref: "refs/strand/snapshots/exp"})

	if got := repo.Git("ls-tree", commit, "vendor/sub"); got != recorded {
		t.Errorf("vendor/sub in the snapshot = %q, want it as in HEAD, %q", got, recorded)
	}
	if strings.Contains(messages, "Warning: ") {
		t.Errorf("messages = %q, want no warning", messages)
	}
	if got := repo.Git("show", commit+":a.txt"); got != "new" {
		t.Errorf("a.txt in the snapshot = %q, want the change of the working tree", got)
	}
}

// As where a sparse checkout leaves the submodule out.
func TestCreateRecordsASubmoduleWithoutADirectoryAsHeadDoes(t *testing.T) {
	repo, _ := repoWithSubmodule(t)
	recorded := repo.Git("ls-tree", "HEAD", "vendor/sub")
	repo.Git("submodule", "--quiet", "deinit", "--force", "vendor/sub")
	if err := os.Remove(filepath.Join(repo.Dir, "vendor", "sub")); err != nil {
		t.Fatal(err)
	}
	repo.Git("update-index", "--skip-worktree", "vendor/sub")

	commit, _ := create(t, repo.Dir, snapshot.CreateOptions{Ref: "refs/strand/snapshots/exp"})

	if got := repo.Git("ls-tree", commit, "vendor/sub"); got != recorded {
		t.Errorf("vendor/sub in the snapshot = %q, want it as in HEAD, %q", got, recorded)
	}
}

// The snapshot is the working tree as it is, and says what it lacks.
func TestCreateRecordsThatTheDirectoryOfASubmoduleIsGone(t *testing.T) {
	repo, _ := repoWithSubmodule(t)
	if err := os.RemoveAll(filepath.Join(repo.Dir, "vendor")); err != nil {
		t.Fatal(err)
	}

	commit, messages := create(t, repo.Dir, snapshot.CreateOptions{Ref: "refs/strand/snapshots/exp"})

	if got := repo.Git("ls-tree", commit, "vendor/sub"); got != "" {
		t.Errorf("vendor/sub in the snapshot = %q, want it gone", got)
	}
	if want := "\n  D\tvendor/sub\n"; !strings.Contains(messages, want) {
		t.Errorf("messages = %q, want them to contain %q", messages, want)
	}
}

// A submodule that moved to another path is looked at where it is now.
func TestCreateRecordsASubmoduleThatMovedToAnotherPath(t *testing.T) {
	repo, upstream := repoWithSubmodule(t)
	repo.Git("mv", "vendor/sub", "vendor/renamed")

	commit, _ := create(t, repo.Dir, snapshot.CreateOptions{Ref: "refs/strand/snapshots/exp"})

	if got, want := repo.Git("ls-tree", commit, "vendor/renamed"), "160000 commit "+upstream.Git("rev-parse", "HEAD")+"\tvendor/renamed"; got != want {
		t.Errorf("vendor/renamed in the snapshot = %q, want %q", got, want)
	}
}

func TestCreateRefusesWhatASubmoduleWouldLose(t *testing.T) {
	tests := []struct {
		name    string
		prepare func(t *testing.T, repo gittest.Repo) (want string)
	}{
		{name: "changes in the submodule", prepare: func(_ *testing.T, repo gittest.Repo) string {
			repo.WriteFile("vendor/sub/sub.txt", "changed\n")
			repo.WriteFile("vendor/sub/new.txt", "new\n")
			return "the submodule vendor/sub has changes, which a snapshot cannot carry:\n   M sub.txt\n  ?? new.txt"
		}},
		{name: "untracked files in a submodule whose configuration hides them", prepare: func(t *testing.T, repo gittest.Repo) string {
			inSubmodule(t, repo, "config", "status.showUntrackedFiles", "no")
			repo.WriteFile("vendor/sub/new.txt", "new\n")
			return "the submodule vendor/sub has changes, which a snapshot cannot carry:\n  ?? new.txt"
		}},
		{name: "a repository that is no submodule", prepare: func(t *testing.T, repo gittest.Repo) string {
			// As a worktree that git does not ignore would be.
			repo.Git("worktree", "add", "--quiet", "--detach", filepath.Join(repo.Dir, "trees", "topic"))
			return "trees/topic is a git repository that .gitmodules does not declare, so nothing says where to fetch it from. Remove it, have git ignore it, or add it as a submodule"
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo, _ := repoWithSubmodule(t)
			want := tt.prepare(t, repo)

			err := createError(t, repo, "refs/strand/snapshots/exp")

			if err.Error() != want {
				t.Errorf("error = %q, want %q", err, want)
			}
		})
	}
}

// The path of a submodule is the commit's to choose. The system names it in
// its error.
func TestCreateQuotesThePathOfASubmoduleThatItCannotLookAt(t *testing.T) {
	repo, upstream := repoWithSubmodule(t)
	path := "v\x1b[1A\x1b[2Kx"
	repo.Git("update-index", "--add", "--cacheinfo", "160000,"+upstream.Git("rev-parse", "main")+","+path)
	// A file where the submodule would be, which git is told not to look at.
	repo.Git("update-index", "--skip-worktree", path)
	repo.WriteFile(path, "")

	err := createError(t, repo, "refs/strand/snapshots/exp")

	if !errors.Is(err, syscall.ENOTDIR) {
		t.Fatalf("error = %v, want %v", err, syscall.ENOTDIR)
	}
	if message := err.Error(); !strings.Contains(message, `v\x1b[1A\x1b[2Kx`) || strings.Contains(message, "\x1b") {
		t.Errorf("error = %q, want the path in it quoted, and nowhere as it is", message)
	}
}
