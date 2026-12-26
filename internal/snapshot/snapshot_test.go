package snapshot_test

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kencyke/git-strand/internal/git"
	"github.com/kencyke/git-strand/internal/proc"
	"github.com/kencyke/git-strand/internal/snapshot"
	"github.com/kencyke/git-strand/internal/testutil/gittest"
)

// gitIn is the Git of a command that the user runs in dir.
func gitIn(dir string) git.Git {
	return git.New(proc.Runner{}).In(dir)
}

// create makes a snapshot of the working tree at dir and returns its commit
// and what the command told the user.
func create(t *testing.T, dir string, o snapshot.CreateOptions) (commit, messages string) {
	t.Helper()
	var out bytes.Buffer
	commit, err := snapshot.Create(t.Context(), gitIn(dir), o, &out)
	if err != nil {
		t.Fatalf("Create(%+v): %v", o, err)
	}
	return commit, out.String()
}

// createError returns the error of a snapshot that cannot be made, and checks
// that none was.
func createError(t *testing.T, repo gittest.Repo, name string) error {
	t.Helper()
	var out bytes.Buffer
	commit, err := snapshot.Create(t.Context(), gitIn(repo.Dir), snapshot.CreateOptions{Name: name}, &out)
	if err == nil {
		t.Fatalf("Create(%s) = %s, want an error", name, commit)
	}
	if refs := repo.Git("for-each-ref", "refs/strand/snapshots/"); refs != "" || out.Len() > 0 {
		t.Errorf("a failed Create left refs %q and messages %q, want neither", refs, out.String())
	}
	return err
}

// repoWithChanges has a commit, and one change of each kind on top of it.
func repoWithChanges(t *testing.T) gittest.Repo {
	t.Helper()
	repo := gittest.NewRepo(t)
	repo.WriteFile(".gitignore", ".env\n")
	repo.WriteFile("changed.txt", "old\n")
	repo.WriteFile("deleted.txt", "old\n")
	repo.WriteFile("kept.txt", "old\n")
	repo.Commit("first")
	repo.WriteFile("changed.txt", "new\n")
	repo.WriteFile("staged.txt", "new\n")
	repo.Git("add", "staged.txt")
	repo.WriteFile("dir/untracked.txt", "new\n")
	repo.WriteFile(".env", "SECRET=1\n")
	if err := os.Remove(filepath.Join(repo.Dir, "deleted.txt")); err != nil {
		t.Fatal(err)
	}
	return repo
}

func TestCreateCommitsTheWorkingTree(t *testing.T) {
	repo := repoWithChanges(t)
	head := repo.Git("rev-parse", "HEAD")

	commit, messages := create(t, repo.Dir, snapshot.CreateOptions{Name: "exp/a"})

	if got := repo.Git("rev-parse", "refs/strand/snapshots/exp/a"); got != commit {
		t.Errorf("refs/strand/snapshots/exp/a = %s, want the commit returned, %s", got, commit)
	}
	// The ignored .env is not in it.
	if got, want := repo.Git("ls-tree", "-r", "--name-only", commit), ".gitignore\nchanged.txt\ndir/untracked.txt\nkept.txt\nstaged.txt"; got != want {
		t.Errorf("files of the snapshot = %q, want %q", got, want)
	}
	if got := repo.Git("show", commit+":changed.txt"); got != "new" {
		t.Errorf("changed.txt in the snapshot = %q, want what the working tree has", got)
	}
	if got, want := repo.Git("show", "--no-patch", "--format=%P|%an <%ae>|%B", commit), head+"|Test Author <author@example.com>|Snapshot exp/a\n"; got != want {
		t.Errorf("parent, author and message = %q, want %q", got, want)
	}
	wantMessages := "Created refs/strand/snapshots/exp/a at " + repo.Git("rev-parse", "--short", commit) + ", which is HEAD and:\n" +
		"  M\tchanged.txt\n  D\tdeleted.txt\n  A\tdir/untracked.txt\n  A\tstaged.txt\n"
	if messages != wantMessages {
		t.Errorf("messages = %q, want %q", messages, wantMessages)
	}
}

func TestCreateLeavesTheBranchAndTheIndexAlone(t *testing.T) {
	repo := repoWithChanges(t)
	state := func() string {
		t.Helper()
		return strings.Join([]string{
			repo.Git("rev-parse", "HEAD"),
			repo.Git("symbolic-ref", "HEAD"),
			repo.Git("for-each-ref", "refs/heads/"),
			repo.Git("ls-files", "--stage"),
			repo.Git("status", "--porcelain"),
		}, "\n--\n")
	}
	before := state()

	create(t, repo.Dir, snapshot.CreateOptions{Name: "exp"})

	if after := state(); after != before {
		t.Errorf("HEAD, branches, index and status after =\n%s\nwant them as before:\n%s", after, before)
	}
}

func TestCreateUsesTheMessage(t *testing.T) {
	repo := repoWithChanges(t)

	commit, _ := create(t, repo.Dir, snapshot.CreateOptions{Name: "exp", Message: "Try a smaller batch\n\nIt fits in memory."})

	if got, want := repo.Git("show", "--no-patch", "--format=%B", commit), "Try a smaller batch\n\nIt fits in memory.\n"; got != want {
		t.Errorf("message = %q, want %q", got, want)
	}
}

func TestCreateOfACleanWorkingTreeIsHead(t *testing.T) {
	repo := gittest.NewRepo(t)
	repo.WriteFile("a.txt", "a\n")
	head := repo.Commit("first")

	commit, messages := create(t, repo.Dir, snapshot.CreateOptions{Name: "exp", Message: "not used"})

	if commit != head || repo.Git("rev-parse", "refs/strand/snapshots/exp") != head {
		t.Errorf("commit = %s, want HEAD itself, %s, and the ref on it", commit, head)
	}
	want := "Created refs/strand/snapshots/exp at " + repo.Git("rev-parse", "--short", head) + ", which is HEAD.\n"
	if messages != want {
		t.Errorf("messages = %q, want %q", messages, want)
	}

	again, messages := create(t, repo.Dir, snapshot.CreateOptions{Name: "exp"})

	if again != head || !strings.HasPrefix(messages, "refs/strand/snapshots/exp is already ") {
		t.Errorf("again: commit = %s, messages = %q, want HEAD and a message that says it exists", again, messages)
	}
}

// A script that failed after the snapshot was made can run again from the start.
func TestCreateAgainGivesTheSameCommitLater(t *testing.T) {
	repo := repoWithChanges(t)
	first, _ := create(t, repo.Dir, snapshot.CreateOptions{Name: "exp"})
	// The clock has moved on.
	t.Setenv("GIT_AUTHOR_DATE", "2002-03-04T05:06:07Z")
	t.Setenv("GIT_COMMITTER_DATE", "2002-03-04T05:06:07Z")

	again, messages := create(t, repo.Dir, snapshot.CreateOptions{Name: "exp"})

	if again != first {
		t.Errorf("commit = %s, want the commit the snapshot is, %s", again, first)
	}
	if want := "refs/strand/snapshots/exp is already " + repo.Git("rev-parse", "--short", first) + ", which is HEAD and:\n"; !strings.HasPrefix(messages, want) {
		t.Errorf("messages = %q, want them to start with %q", messages, want)
	}
	// Under another name it is a commit of its own, made at the new time.
	other, _ := create(t, repo.Dir, snapshot.CreateOptions{Name: "other"})
	if other == first {
		t.Errorf("the snapshot 'other' = %s, want a commit with the date it was made at", other)
	}
}

func TestCreateDoesNotMoveASnapshot(t *testing.T) {
	tests := []struct {
		name   string
		change func(repo gittest.Repo) snapshot.CreateOptions
	}{
		{name: "the working tree changed", change: func(repo gittest.Repo) snapshot.CreateOptions {
			repo.WriteFile("changed.txt", "newer\n")
			return snapshot.CreateOptions{Name: "exp"}
		}},
		{name: "another message", change: func(gittest.Repo) snapshot.CreateOptions {
			return snapshot.CreateOptions{Name: "exp", Message: "another"}
		}},
		{name: "HEAD moved", change: func(repo gittest.Repo) snapshot.CreateOptions {
			repo.Git("commit", "--quiet", "-m", "staged", "--", "staged.txt")
			return snapshot.CreateOptions{Name: "exp"}
		}},
		{name: "everything was committed", change: func(repo gittest.Repo) snapshot.CreateOptions {
			repo.Commit("all")
			return snapshot.CreateOptions{Name: "exp"}
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := repoWithChanges(t)
			first, _ := create(t, repo.Dir, snapshot.CreateOptions{Name: "exp"})
			o := tt.change(repo)

			var out bytes.Buffer
			_, err := snapshot.Create(t.Context(), gitIn(repo.Dir), o, &out)

			exists, ok := errors.AsType[*snapshot.ExistsError](err)
			if !ok || exists.Name != "exp" || exists.Commit != first {
				t.Fatalf("error = %v, want an ExistsError for exp at %s", err, first)
			}
			if want := "the snapshot 'exp' exists and is another commit, " + first + "; a snapshot is not moved"; err.Error() != want {
				t.Errorf("error = %q, want %q", err, want)
			}
			if got := repo.Git("rev-parse", "refs/strand/snapshots/exp"); got != first || out.Len() > 0 {
				t.Errorf("refs/strand/snapshots/exp = %s, messages = %q, want the snapshot where it was, %s, and no message", got, out.String(), first)
			}
		})
	}
}

// The index git adds to starts as a copy of the real one, with its marks.
func TestCreateTakesAFileMarkedSkipWorktreeFromTheIndex(t *testing.T) {
	repo := gittest.NewRepo(t)
	repo.WriteFile("local.txt", "committed\n")
	repo.WriteFile("a.txt", "old\n")
	repo.Commit("first")
	repo.Git("update-index", "--skip-worktree", "local.txt")
	repo.WriteFile("local.txt", "of this machine\n")
	repo.WriteFile("a.txt", "new\n")

	commit, _ := create(t, repo.Dir, snapshot.CreateOptions{Name: "exp"})

	if got := repo.Git("show", commit+":local.txt"); got != "committed" {
		t.Errorf("local.txt in the snapshot = %q, want what the index records", got)
	}
	if got := repo.Git("show", commit+":a.txt"); got != "new" {
		t.Errorf("a.txt in the snapshot = %q, want what the working tree has", got)
	}
}

// The refs are shared, which is what lets one worktree take what another made.
func TestSnapshotOfALinkedWorktreeIsPickedInTheMainOne(t *testing.T) {
	repo := gittest.NewRepo(t)
	repo.WriteFile("a.txt", "old\n")
	repo.Commit("first")
	linked := filepath.Join(t.TempDir(), "topic")
	repo.Git("worktree", "add", "--quiet", "-b", "topic", linked)
	if err := os.WriteFile(filepath.Join(linked, "a.txt"), []byte("new\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Run below the top: the snapshot is of the whole working tree all the same.
	sub := filepath.Join(linked, "sub")
	if err := os.Mkdir(sub, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sub, "b.txt"), []byte("new\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	commit, _ := create(t, sub, snapshot.CreateOptions{Name: "topic", Message: "Change a and add b"})

	if got := repo.Git("rev-parse", "topic"); got == commit {
		t.Errorf("the branch topic is at the snapshot, %s; want it where it was", got)
	}
	repo.Git("cherry-pick", "strand/snapshots/topic")
	if got, want := repo.Git("ls-tree", "-r", "--name-only", "HEAD"), "a.txt\nsub/b.txt"; got != want {
		t.Errorf("files of main after the pick = %q, want %q", got, want)
	}
	if got, want := repo.Git("log", "-1", "--format=%s"), "Change a and add b"; got != want {
		t.Errorf("subject of the picked commit = %q, want %q", got, want)
	}
}

func TestCreateNeedsACommitAndAWorkingTree(t *testing.T) {
	t.Run("no commit yet", func(t *testing.T) {
		repo := gittest.NewRepo(t)
		repo.WriteFile("a.txt", "a\n")

		err := createError(t, repo, "exp")

		if want := "there is no commit yet: a snapshot is a commit on top of HEAD"; err.Error() != want {
			t.Errorf("error = %q, want %q", err, want)
		}
	})
	t.Run("bare repository", func(t *testing.T) {
		repo := gittest.NewRepo(t)
		repo.Commit("first")
		bare := filepath.Join(t.TempDir(), "bare.git")
		repo.Git("clone", "--quiet", "--bare", repo.Dir, bare)

		_, err := snapshot.Create(t.Context(), gitIn(bare), snapshot.CreateOptions{Name: "exp"}, &bytes.Buffer{})

		if err == nil || !strings.Contains(err.Error(), "must be run in a work tree") {
			t.Errorf("error = %v, want git's own about the work tree", err)
		}
	})
}

func TestCreateRefusesUnmergedPaths(t *testing.T) {
	repo := gittest.NewRepo(t)
	repo.WriteFile("a.txt", "base\n")
	repo.Commit("first")
	repo.Git("switch", "--quiet", "-c", "other")
	repo.WriteFile("a.txt", "theirs\n")
	repo.Commit("theirs")
	repo.Git("switch", "--quiet", "main")
	repo.WriteFile("a.txt", "ours\n")
	repo.Commit("ours")
	if _, err := gitIn(repo.Dir).Output(t.Context(), "merge", "other"); err == nil {
		t.Fatal("the merge succeeded, want a conflict")
	}

	err := createError(t, repo, "exp")

	if want := "a.txt is unmerged, and a snapshot would record its conflict markers; resolve the conflicts first"; err.Error() != want {
		t.Errorf("error = %q, want %q", err, want)
	}
}

func TestNames(t *testing.T) {
	for _, name := range []string{"a", "exp-1", "fix_login.v2", "team/exp/3", "20261224-101500"} {
		if err := snapshot.CheckName(name); err != nil {
			t.Errorf("CheckName(%q) = %v, want no error", name, err)
		}
	}
	for _, name := range []string{"", ".", "..", "../heads/main", "/a", "a/", "a//b", "-a", "a/-b", ".a", "a b", "a:b", "a^", "a~1", "refs\\x"} {
		if err := snapshot.CheckName(name); err == nil {
			t.Errorf("CheckName(%q) = nil, want an error", name)
		}
	}
}

// git has rules of its own for the name of a ref.
func TestCreateAndRemoveRefuseNamesThatGitDoesNotTake(t *testing.T) {
	repo := repoWithChanges(t)
	for _, name := range []string{"a..b", "a.lock", "a.lock/b", "a."} {
		want := "invalid snapshot name '" + name + "': git does not take refs/strand/snapshots/" + name + " as the name of a ref"

		if err := createError(t, repo, name); err.Error() != want {
			t.Errorf("Create(%q): error = %q, want %q", name, err, want)
		}
		if err := snapshot.Remove(t.Context(), gitIn(repo.Dir), []string{name}, &bytes.Buffer{}); err == nil || err.Error() != want {
			t.Errorf("Remove(%q): error = %v, want %q", name, err, want)
		}
	}
}

func TestRemove(t *testing.T) {
	repo := repoWithChanges(t)
	one, _ := create(t, repo.Dir, snapshot.CreateOptions{Name: "one"})
	two, _ := create(t, repo.Dir, snapshot.CreateOptions{Name: "group/two", Message: "two"})
	create(t, repo.Dir, snapshot.CreateOptions{Name: "kept"})

	var out bytes.Buffer
	// A name given twice is one snapshot.
	err := snapshot.Remove(t.Context(), gitIn(repo.Dir), []string{"one", "group/two", "one"}, &out)
	if err != nil {
		t.Fatal(err)
	}

	if got, want := out.String(), "Removed refs/strand/snapshots/one (was "+one+")\nRemoved refs/strand/snapshots/group/two (was "+two+")\n"; got != want {
		t.Errorf("messages = %q, want %q", got, want)
	}
	if got, want := repo.Git("for-each-ref", "--format=%(refname)", "refs/strand/snapshots/"), "refs/strand/snapshots/kept"; got != want {
		t.Errorf("snapshots left = %q, want %q", got, want)
	}
	// The commit is still there for whoever has its id.
	if got := repo.Git("cat-file", "-t", two); got != "commit" {
		t.Errorf("%s is a %q, want the commit still", two, got)
	}
}

func TestRemoveRemovesNoneIfOneIsMissing(t *testing.T) {
	repo := repoWithChanges(t)
	create(t, repo.Dir, snapshot.CreateOptions{Name: "one"})

	var out bytes.Buffer
	err := snapshot.Remove(t.Context(), gitIn(repo.Dir), []string{"one", "two"}, &out)

	if want := "there is no snapshot 'two': the repository has no refs/strand/snapshots/two"; err == nil || err.Error() != want {
		t.Errorf("error = %v, want %q", err, want)
	}
	if got := repo.Git("for-each-ref", "--format=%(refname)", "refs/strand/snapshots/"); got != "refs/strand/snapshots/one" || out.Len() > 0 {
		t.Errorf("snapshots left = %q, messages = %q, want one left and no message", got, out.String())
	}
}

// A name is never a way to a ref that is not a snapshot.
func TestRemoveCannotNameABranch(t *testing.T) {
	repo := gittest.NewRepo(t)
	repo.Commit("first")

	for _, name := range []string{"../heads/main", "refs/heads/main", "heads/main"} {
		if err := snapshot.Remove(t.Context(), gitIn(repo.Dir), []string{name}, &bytes.Buffer{}); err == nil {
			t.Errorf("Remove(%q) = nil, want an error", name)
		}
	}
	if got := repo.Git("for-each-ref", "--format=%(refname)"); got != "refs/heads/main" {
		t.Errorf("refs = %q, want the branch main still", got)
	}
}

func TestTheConfigurationNamesThePlaceOfTheRefs(t *testing.T) {
	for _, value := range []string{"refs/snapshots", "refs/team/tried/", "refs/headstart", "refs/stashed", "refs/team/heads", "refs/note", "refs/strand/replace", "refs/pulls", "refs/strand/tmp"} {
		t.Run(value, func(t *testing.T) {
			repo := gittest.NewRepo(t)
			repo.Commit("first")
			repo.WriteFile("a.txt", "new\n")
			repo.Git("config", "strand.snapshotPrefix", value)
			ref := strings.TrimSuffix(value, "/") + "/exp/a"

			commit, messages := create(t, repo.Dir, snapshot.CreateOptions{Name: "exp/a"})
			if got := repo.Git("rev-parse", ref); got != commit {
				t.Errorf("%s = %s, want the commit returned, %s", ref, got, commit)
			}
			if !strings.HasPrefix(messages, "Created "+ref+" at ") {
				t.Errorf("messages = %q, want them to name %s", messages, ref)
			}

			if err := snapshot.Remove(t.Context(), gitIn(repo.Dir), []string{"exp/a"}, &bytes.Buffer{}); err != nil {
				t.Fatal(err)
			}
			if got := repo.Git("for-each-ref", "--format=%(refname)"); got != "refs/heads/main" {
				t.Errorf("refs = %q, want the branch main alone", got)
			}
		})
	}
}

// Else "snapshot remove main" would remove the branch main, also with
// refs/Heads where the file system ignores the case of letters, "git stash"
// could not make its ref, a snapshot would be in one worktree only, and one
// would be among the refs that a command of git, GitHub or GitLab reads or
// writes as its own.
func TestTheRefsThatAreTakenAreNoPlaceForSnapshots(t *testing.T) {
	repo := gittest.NewRepo(t)
	repo.Commit("first")

	for _, value := range []string{
		"", "/", "refs", "refs/", "snapshots", "Refs/snapshots", "refs/a..b", "refs//heads", "refs/snapshots//",
		"refs/heads", "refs/heads/", "refs/heads/snapshots", "refs/tags", "refs/remotes/origin",
		"refs/Heads", "refs/HEADS/snapshots", "refs/head\u017f", "refs/Tags", "refs/Remotes/origin",
		"refs/stash", "refs/Stash/snapshots",
		"refs/notes", "refs/notes/snapshots", "refs/replace", "refs/Replace/", "refs/original", "refs/prefetch/origin",
		"refs/bundles", "refs/namespaces/team/refs/snapshots", "refs/git-p4-tmp",
		"refs/pull", "refs/Pull/snapshots", "refs/merge-requests", "refs/keep-around/snapshots", "refs/environments",
		"refs/pipelines/", "refs/tmp", "refs/TMP/snapshots", "refs/workloads",
		"refs/bisect", "refs/worktree/snapshots", "refs/rewritten/", "refs/Worktree",
	} {
		repo.Git("config", "strand.snapshotPrefix", value)
		for _, name := range []string{"main", "heads/main"} {
			err := snapshot.Remove(t.Context(), gitIn(repo.Dir), []string{name}, &bytes.Buffer{})
			if err == nil || !strings.Contains(err.Error(), "strand.snapshotPrefix") {
				t.Errorf("with %q, Remove(%q) = %v, want an error that names strand.snapshotPrefix", value, name, err)
			}
		}
		if err := createError(t, repo, "exp"); !strings.Contains(err.Error(), "strand.snapshotPrefix") {
			t.Errorf("with %q, Create = %v, want an error that names strand.snapshotPrefix", value, err)
		}
	}
	if got := repo.Git("for-each-ref", "--format=%(refname)"); got != "refs/heads/main" {
		t.Errorf("refs = %q, want the branch main still", got)
	}
}
