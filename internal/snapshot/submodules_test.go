package snapshot_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kencyke/git-drill/internal/snapshot"
	"github.com/kencyke/git-drill/internal/testutil/gittest"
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
	out, err := gitIn(filepath.Join(repo.Dir, "vendor", "sub")).Output(t.Context(), args...)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestCreateRecordsASubmoduleAsItsCommit(t *testing.T) {
	repo, upstream := repoWithSubmodule(t)
	// The submodule moves to a commit that its remote has.
	upstream.WriteFile("sub.txt", "two\n")
	two := upstream.Commit("two")
	inSubmodule(t, repo, "pull", "--quiet", "origin", "main")

	commit, messages := create(t, repo.Dir, snapshot.CreateOptions{Name: "exp"})

	if got, want := repo.Git("ls-tree", commit, "vendor/sub"), "160000 commit "+two+"\tvendor/sub"; got != want {
		t.Errorf("vendor/sub in the snapshot = %q, want %q", got, want)
	}
	if want := "\n  A\ta.txt\n  M\tvendor/sub\n"; !strings.HasSuffix(messages, want) {
		t.Errorf("messages = %q, want them to end with %q", messages, want)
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
		{name: "a commit of the submodule that is on no remote", prepare: func(t *testing.T, repo gittest.Repo) string {
			repo.WriteFile("vendor/sub/sub.txt", "local\n")
			inSubmodule(t, repo, "commit", "--quiet", "--all", "-m", "local")
			return "the submodule vendor/sub is at " + inSubmodule(t, repo, "rev-parse", "HEAD") +
				", which is on none of its remote-tracking branches: the commit can be fetched from nowhere. Push it first"
		}},
		{name: "a submodule that is not checked out", prepare: func(_ *testing.T, repo gittest.Repo) string {
			repo.Git("submodule", "--quiet", "deinit", "--force", "vendor/sub")
			return "the submodule vendor/sub is not checked out. First: git submodule update --init"
		}},
		{name: "a submodule whose directory is gone", prepare: func(_ *testing.T, repo gittest.Repo) string {
			if err := os.RemoveAll(filepath.Join(repo.Dir, "vendor")); err != nil {
				t.Fatal(err)
			}
			return ".gitmodules declares the submodule vendor/sub, but the working tree has no repository there. First: git submodule update --init"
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

			err := createError(t, repo, "exp")

			if err.Error() != want {
				t.Errorf("error = %q, want %q", err, want)
			}
		})
	}
}
