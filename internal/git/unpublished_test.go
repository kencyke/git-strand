package git_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/kencyke/git-strand/internal/git"
	"github.com/kencyke/git-strand/internal/proc"
	"github.com/kencyke/git-strand/internal/testutil/gittest"
)

// cloneOf returns a clone of a new repository that has two commits on main
// and the tag v1 at a commit that is on no branch.
func cloneOf(t *testing.T) (clone gittest.Repo, upstream gittest.Repo) {
	t.Helper()
	gittest.Isolate(t)
	upstream = gittest.InitRepo(t)
	upstream.Commit("on main")
	upstream.Commit("more on main")
	upstream.Git("switch", "--quiet", "--detach")
	upstream.Commit("released")
	upstream.Git("tag", "v1")
	upstream.Git("switch", "--quiet", "main")
	clone = gittest.InitRepo(t)
	clone.Git("remote", "add", "origin", upstream.Dir)
	// Without --tags, git leaves out a tag that none of the branches reaches.
	clone.Git("fetch", "--quiet", "--tags", "origin")
	clone.Git("switch", "--quiet", "main")
	return clone, upstream
}

func TestUnpublishedTips(t *testing.T) {
	tests := []struct {
		name string
		// work is done in the clone, and returns the subjects of the tips.
		work      func(clone gittest.Repo) []string
		revisions []string
	}{
		{
			name:      "nothing made in the clone",
			work:      func(gittest.Repo) []string { return nil },
			revisions: []string{"HEAD", "--branches"},
		},
		{
			name: "commits made one on the other",
			work: func(clone gittest.Repo) []string {
				clone.Commit("first")
				clone.Commit("second")
				return []string{"second"}
			},
			revisions: []string{"HEAD", "--branches"},
		},
		{
			name: "two branches that part at a commit made in the clone",
			work: func(clone gittest.Repo) []string {
				clone.Commit("shared")
				clone.Git("switch", "--quiet", "-c", "side")
				clone.Commit("on side")
				clone.Git("switch", "--quiet", "main")
				clone.Commit("on main here")
				return []string{"on main here", "on side"}
			},
			revisions: []string{"HEAD", "--branches"},
		},
		{
			name: "commit that only a revision that was not asked for reaches",
			work: func(clone gittest.Repo) []string {
				clone.Git("switch", "--quiet", "-c", "side")
				clone.Commit("on side")
				clone.Git("switch", "--quiet", "main")
				return nil
			},
			revisions: []string{"HEAD"},
		},
		{
			// git does not record that the tag came from the remote.
			name:      "tag of the remote that is on no branch",
			work:      func(gittest.Repo) []string { return []string{"released"} },
			revisions: []string{"--tags"},
		},
		{
			// git would not tell the revision from the file.
			name: "file with the name of a revision",
			work: func(clone gittest.Repo) []string {
				clone.WriteFile("HEAD", "a file")
				clone.Commit("add HEAD")
				return []string{"add HEAD"}
			},
			revisions: []string{"HEAD"},
		},
		{
			name: "branch without a commit",
			work: func(clone gittest.Repo) []string {
				clone.Git("switch", "--quiet", "--orphan", "empty")
				return nil
			},
			revisions: []string{"HEAD"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			clone, upstream := cloneOf(t)
			want := tt.work(clone)
			// No remote is asked: this one is not there to answer.
			if err := os.Rename(upstream.Dir, upstream.Dir+".gone"); err != nil {
				t.Fatal(err)
			}

			tips, err := git.New(proc.Runner{}).In(clone.Dir).UnpublishedTips(t.Context(), tt.revisions...)
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, id := range tips {
				got = append(got, clone.Git("log", "-1", "--format=%s", id))
			}
			slices.Sort(got)
			slices.Sort(want)
			if !slices.Equal(got, want) {
				t.Errorf("tips = %q, want %q", got, want)
			}
		})
	}
}

func TestUnreached(t *testing.T) {
	repo := gittest.NewRepo(t)
	onBranch := repo.Commit("on the branch")
	repo.Git("switch", "--quiet", "--detach")
	left := repo.Commit("left behind")
	repo.Git("switch", "--quiet", "main")
	other := gittest.InitRepo(t)
	elsewhere := other.Commit("in another repository")
	g := git.New(proc.Runner{}).In(repo.Dir)

	got, err := g.Unreached(t.Context(), []string{elsewhere, onBranch, left})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{elsewhere, left}; !slices.Equal(got, want) {
		t.Errorf("Unreached = %q, want the commit that is not here and the one that no ref reaches: %q", got, want)
	}

	if got, err := g.Unreached(t.Context(), nil); err != nil || got != nil {
		t.Errorf("Unreached of no commit = %q, %v, want none", got, err)
	}
}

// A fetch that git refuses for its shallow roots leaves such commits behind.
func TestUnreachedOfACommitWithoutItsHistory(t *testing.T) {
	repo := gittest.NewRepo(t)
	onBranch := repo.Commit("on the branch")
	other := gittest.InitRepo(t)
	other.Commit("below")
	top := other.Commit("on top")
	// The commit alone, without the one that it was made on.
	object := filepath.Join(".git", "objects", top[:2], top[2:])
	content, err := os.ReadFile(filepath.Join(other.Dir, object))
	if err != nil {
		t.Fatal(err)
	}
	repo.WriteFile(object, string(content))
	g := git.New(proc.Runner{}).In(repo.Dir)
	if _, err := g.Output(t.Context(), "rev-list", top); err == nil || !strings.Contains(err.Error(), "exited with 128") {
		t.Fatalf("rev-list of the commit: %v, want git to fail with 128 for the history that is missing", err)
	}

	got, err := g.Unreached(t.Context(), []string{onBranch, top})
	if err != nil {
		t.Fatal(err)
	}
	// git cannot tell, so none of them counts as reached.
	if want := []string{onBranch, top}; !slices.Equal(got, want) {
		t.Errorf("Unreached = %q, want %q", got, want)
	}
}
