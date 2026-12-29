package cli

import (
	"strings"
	"testing"

	"github.com/kencyke/git-strand/internal/testutil/gittest"
)

// Standard output is for a caller such as commit=$(git strand snapshot create x).
func TestSnapshotCreatePrintsOnlyTheCommitOnStdout(t *testing.T) {
	repo := gittest.NewRepo(t)
	repo.WriteFile("a.txt", "old\n")
	repo.Commit("first")
	repo.WriteFile("a.txt", "new\n")
	t.Chdir(repo.Dir)

	// Options are accepted after the name, as git accepts them.
	stdout, stderr, code := run(t, "snapshot", "create", "fix-login", "-m", "Try it")

	commit := repo.Git("rev-parse", "refs/strand/snapshots/fix-login")
	if code != exitOK || stdout != commit+"\n" {
		t.Errorf("exit code = %d, stdout = %q, want the commit %q alone", code, stdout, commit)
	}
	if want := "Created refs/strand/snapshots/fix-login at " + repo.Git("rev-parse", "--short", commit) + ", which is HEAD and:\n  M\ta.txt\n"; stderr != want {
		t.Errorf("stderr = %q, want %q", stderr, want)
	}
	if got := repo.Git("log", "-1", "--format=%s", commit); got != "Try it" {
		t.Errorf("subject = %q, want the one given with -m", got)
	}
}

func TestSnapshotCreateSaysHowToTakeANameAgain(t *testing.T) {
	repo := gittest.NewRepo(t)
	repo.WriteFile("a.txt", "old\n")
	repo.Commit("first")
	repo.WriteFile("a.txt", "new\n")
	t.Chdir(repo.Dir)
	if _, stderr, code := run(t, "snapshot", "create", "exp"); code != exitOK {
		t.Fatalf("create: exit code = %d, stderr = %q", code, stderr)
	}
	first := repo.Git("rev-parse", "refs/strand/snapshots/exp")
	repo.WriteFile("a.txt", "newer\n")

	stdout, stderr, code := run(t, "snapshot", "create", "exp")

	want := "git-strand: the snapshot 'exp' exists and is another commit, " + first + "; a snapshot is not moved\n" +
		"To take the name again, first: git strand snapshot remove exp\n"
	if code != exitFailure || stdout != "" || stderr != want {
		t.Errorf("exit code = %d, stdout = %q, stderr = %q, want exit code %d and stderr %q", code, stdout, stderr, exitFailure, want)
	}
}

func TestSnapshotRemoveSaysWhatTheSnapshotsWere(t *testing.T) {
	repo := gittest.NewRepo(t)
	head := repo.Commit("first")
	t.Chdir(repo.Dir)
	for _, name := range []string{"one", "two"} {
		if _, stderr, code := run(t, "snapshot", "create", name); code != exitOK {
			t.Fatalf("create %s: exit code = %d, stderr = %q", name, code, stderr)
		}
	}

	stdout, stderr, code := run(t, "snapshot", "remove", "one", "two")

	want := "Removed refs/strand/snapshots/one (was " + head + ")\nRemoved refs/strand/snapshots/two (was " + head + ")\n"
	if code != exitOK || stdout != "" || stderr != want {
		t.Errorf("exit code = %d, stdout = %q, stderr = %q, want success and stderr %q", code, stdout, stderr, want)
	}

	stdout, stderr, code = run(t, "snapshot", "remove", "one")

	if code != exitFailure || stdout != "" || !strings.HasPrefix(stderr, "git-strand: there is no snapshot 'one': ") {
		t.Errorf("again: exit code = %d, stdout = %q, stderr = %q, want a failure that says there is none", code, stdout, stderr)
	}
}

// Standard output is for a caller such as git push origin "$(git strand snapshot ref x)".
func TestSnapshotRefPrintsTheRefOfASnapshotThatNeedNotBeThere(t *testing.T) {
	repo := gittest.NewRepo(t)
	repo.Commit("first")
	t.Chdir(repo.Dir)

	if stdout, stderr, code := run(t, "snapshot", "ref", "exp-a/1"); code != exitOK || stdout != "refs/strand/snapshots/exp-a/1\n" || stderr != "" {
		t.Errorf("exit code = %d, stdout = %q, stderr = %q, want the ref alone", code, stdout, stderr)
	}
	repo.Git("config", "strand.snapshotPrefix", "refs/strand/snapshots/alice/")
	if stdout, stderr, code := run(t, "snapshot", "ref", "exp-a/1"); code != exitOK || stdout != "refs/strand/snapshots/alice/exp-a/1\n" || stderr != "" {
		t.Errorf("with a place of their own: exit code = %d, stdout = %q, stderr = %q, want the ref alone", code, stdout, stderr)
	}
	if refs := repo.Git("for-each-ref", "--format=%(refname)"); refs != "refs/heads/main" {
		t.Errorf("refs = %q, want none made", refs)
	}

	repo.Git("config", "strand.snapshotPrefix", "refs/tags")
	if stdout, stderr, code := run(t, "snapshot", "ref", "exp-a/1"); code != exitFailure || stdout != "" || !strings.HasPrefix(stderr, "git-strand: strand.snapshotPrefix is 'refs/tags'; ") {
		t.Errorf("below refs/tags: exit code = %d, stdout = %q, stderr = %q, want a failure that names the setting", code, stdout, stderr)
	}
}

func TestSnapshotUsageErrors(t *testing.T) {
	gittest.Isolate(t)
	// Not a repository: a command line that is wrong is refused before git is asked anything.
	t.Chdir(t.TempDir())

	const invalid = "a name has parts separated by '/', which start with a letter or a digit and have only letters, digits, '.', '_' and '-'"
	tests := []struct {
		name       string
		args       []string
		wantStderr string
	}{
		{name: "unknown command", args: []string{"snapshot", "list"}, wantStderr: "git-strand: 'list' is not a git-strand snapshot command\nSee 'git-strand snapshot -h'.\n"},
		{name: "create without a name", args: []string{"snapshot", "create"}, wantStderr: "git-strand: missing <name>\nSee 'git-strand snapshot create -h'.\n"},
		{name: "create with a ref", args: []string{"snapshot", "create", "../heads/main"}, wantStderr: "git-strand: invalid snapshot name '../heads/main': " + invalid + "\nSee 'git-strand snapshot create -h'.\n"},
		{name: "create with two names", args: []string{"snapshot", "create", "one", "two"}, wantStderr: "git-strand: unexpected argument 'two'\nSee 'git-strand snapshot create -h'.\n"},
		{name: "ref without a name", args: []string{"snapshot", "ref"}, wantStderr: "git-strand: missing <name>\nSee 'git-strand snapshot ref -h'.\n"},
		{name: "ref with a ref", args: []string{"snapshot", "ref", "refs/strand/snapshots/x/"}, wantStderr: "git-strand: invalid snapshot name 'refs/strand/snapshots/x/': " + invalid + "\nSee 'git-strand snapshot ref -h'.\n"},
		{name: "ref with two names", args: []string{"snapshot", "ref", "one", "two"}, wantStderr: "git-strand: unexpected argument 'two'\nSee 'git-strand snapshot ref -h'.\n"},
		{name: "remove without a name", args: []string{"snapshot", "remove"}, wantStderr: "git-strand: missing <name>\nSee 'git-strand snapshot remove -h'.\n"},
		{name: "remove with a ref among the names", args: []string{"snapshot", "remove", "one", "refs/heads/../x"}, wantStderr: "git-strand: invalid snapshot name 'refs/heads/../x': " + invalid + "\nSee 'git-strand snapshot remove -h'.\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stdout, stderr, code := run(t, tt.args...)
			if code != exitUsage || stdout != "" || stderr != tt.wantStderr {
				t.Errorf("exit code = %d, stdout = %q, stderr = %q, want usage error %q", code, stdout, stderr, tt.wantStderr)
			}
		})
	}
}
