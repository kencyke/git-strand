package cli

import (
	"slices"
	"testing"

	"github.com/kencyke/git-strand/internal/testutil/gittest"
)

// Standard output is for a caller such as commit=$(git strand snapshot create refs/strand/snapshots/x).
func TestSnapshotCreatePrintsOnlyTheCommitOnStdout(t *testing.T) {
	repo := gittest.NewRepo(t)
	repo.WriteFile("a.txt", "old\n")
	repo.Commit("first")
	repo.WriteFile("a.txt", "new\n")
	t.Chdir(repo.Dir)

	// Options are accepted after the ref, as git accepts them.
	stdout, stderr, code := run(t, "snapshot", "create", "refs/strand/snapshots/fix-login", "-m", "Try it")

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

func TestSnapshotCreateSaysHowToUseARefAgain(t *testing.T) {
	repo := gittest.NewRepo(t)
	repo.WriteFile("a.txt", "old\n")
	repo.Commit("first")
	repo.WriteFile("a.txt", "new\n")
	t.Chdir(repo.Dir)
	if _, stderr, code := run(t, "snapshot", "create", "refs/strand/snapshots/exp"); code != exitOK {
		t.Fatalf("create: exit code = %d, stderr = %q", code, stderr)
	}
	first := repo.Git("rev-parse", "refs/strand/snapshots/exp")
	repo.WriteFile("a.txt", "newer\n")

	stdout, stderr, code := run(t, "snapshot", "create", "refs/strand/snapshots/exp")

	want := "git-strand: the snapshot refs/strand/snapshots/exp exists and is another commit, " + first + "; a snapshot is not moved\n" +
		"To use the ref again, first: git strand snapshot remove refs/strand/snapshots/exp\n" +
		"Take another ref if the snapshot was pushed: whoever has fetched it keeps the commit that it was.\n"
	if code != exitFailure || stdout != "" || stderr != want {
		t.Errorf("exit code = %d, stdout = %q, stderr = %q, want exit code %d and stderr %q", code, stdout, stderr, exitFailure, want)
	}
}

func TestSnapshotRemoveSaysWhatTheSnapshotsWere(t *testing.T) {
	repo := gittest.NewRepo(t)
	head := repo.Commit("first")
	t.Chdir(repo.Dir)
	for _, name := range []string{"one", "two"} {
		if _, stderr, code := run(t, "snapshot", "create", "refs/strand/snapshots/"+name); code != exitOK {
			t.Fatalf("create %s: exit code = %d, stderr = %q", name, code, stderr)
		}
	}

	stdout, stderr, code := run(t, "snapshot", "remove", "refs/strand/snapshots/one", "refs/strand/snapshots/two")

	want := "Removed refs/strand/snapshots/one (was " + head + ")\nRemoved refs/strand/snapshots/two (was " + head + ")\n"
	if code != exitOK || stdout != "" || stderr != want {
		t.Errorf("exit code = %d, stdout = %q, stderr = %q, want success and stderr %q", code, stdout, stderr, want)
	}

	stdout, stderr, code = run(t, "snapshot", "remove", "refs/strand/snapshots/one")

	if code != exitFailure || stdout != "" || stderr != "git-strand: there is no snapshot refs/strand/snapshots/one\n" {
		t.Errorf("again: exit code = %d, stdout = %q, stderr = %q, want a failure that says there is none", code, stdout, stderr)
	}
}

// A name that git alone refuses is the same mistake as one that is refused
// before git is asked.
func TestSnapshotRefThatGitDoesNotTakeIsAUsageError(t *testing.T) {
	repo := gittest.NewRepo(t)
	repo.Commit("first")
	t.Chdir(repo.Dir)
	// No remote is asked: there is none.
	for _, command := range [][]string{{"create"}, {"remove"}, {"push", "origin"}, {"fetch", "origin"}} {
		refs := []string{"refs/x/a..b", "refs/x/a.lock"}
		if command[0] == "fetch" {
			refs = append(refs, "refs/x/a..b/*")
		}
		for _, ref := range refs {
			stdout, stderr, code := run(t, slices.Concat([]string{"snapshot"}, command, []string{ref})...)
			want := "git-strand: invalid snapshot ref '" + ref + "': git does not take it as the name of a ref\nSee 'git-strand snapshot " + command[0] + " -h'.\n"
			if code != exitUsage || stdout != "" || stderr != want {
				t.Errorf("%s %s: exit code = %d, stdout = %q, stderr = %q, want usage error %q", command[0], ref, code, stdout, stderr, want)
			}
		}
	}
}

func TestSnapshotUsageErrors(t *testing.T) {
	gittest.Isolate(t)
	// Not a repository: a command line that is wrong is refused before git is asked anything.
	t.Chdir(t.TempDir())

	const form = ", which has two or more parts below refs/, separated by '/', that start with a letter or a digit and have only letters, digits, '.', '_' and '-'"
	const taken = "a snapshot is outside of refs/heads, refs/tags, refs/remotes, refs/stash, refs/notes, refs/replace, refs/original, refs/prefetch, refs/bundles, refs/namespaces, refs/git-p4-tmp, refs/bisect, refs/worktree, refs/rewritten, refs/pull, refs/merge-requests, refs/keep-around, refs/environments, refs/pipelines, refs/tmp, refs/workloads, refs/for, refs/changes, refs/meta, refs/pull-requests, refs/exps"
	tests := []struct {
		name       string
		args       []string
		wantStderr string
	}{
		{name: "unknown command", args: []string{"snapshot", "list"}, wantStderr: "git-strand: 'list' is not a git-strand snapshot command\nSee 'git-strand snapshot -h'.\n"},
		{name: "a command that is no more", args: []string{"snapshot", "ref", "exp"}, wantStderr: "git-strand: 'ref' is not a git-strand snapshot command\nSee 'git-strand snapshot -h'.\n"},
		{name: "create without a ref", args: []string{"snapshot", "create"}, wantStderr: "git-strand: missing <ref>\nSee 'git-strand snapshot create -h'.\n"},
		{name: "create with a name", args: []string{"snapshot", "create", "exp-a/1"}, wantStderr: "git-strand: invalid snapshot ref 'exp-a/1': a snapshot is named by its ref, as refs/strand/snapshots/exp-a/1" + form + "\nSee 'git-strand snapshot create -h'.\n"},
		{name: "create with a way out", args: []string{"snapshot", "create", "refs/strand/../heads/main"}, wantStderr: "git-strand: invalid snapshot ref 'refs/strand/../heads/main': a snapshot is named by its ref, as refs/strand/snapshots/exp-a/1" + form + "\nSee 'git-strand snapshot create -h'.\n"},
		{name: "create with a branch", args: []string{"snapshot", "create", "refs/heads/exp"}, wantStderr: "git-strand: invalid snapshot ref 'refs/heads/exp': " + taken + "\nSee 'git-strand snapshot create -h'.\n"},
		{name: "create with a pull request", args: []string{"snapshot", "create", "refs/pull/1/head"}, wantStderr: "git-strand: invalid snapshot ref 'refs/pull/1/head': " + taken + "\nSee 'git-strand snapshot create -h'.\n"},
		{name: "create with two refs", args: []string{"snapshot", "create", "refs/strand/snapshots/one", "refs/strand/snapshots/two"}, wantStderr: "git-strand: unexpected argument 'refs/strand/snapshots/two'\nSee 'git-strand snapshot create -h'.\n"},
		{name: "remove without a ref", args: []string{"snapshot", "remove"}, wantStderr: "git-strand: missing <ref>\nSee 'git-strand snapshot remove -h'.\n"},
		{name: "remove with a branch among the refs", args: []string{"snapshot", "remove", "refs/strand/snapshots/one", "refs/heads/main"}, wantStderr: "git-strand: invalid snapshot ref 'refs/heads/main': " + taken + "\nSee 'git-strand snapshot remove -h'.\n"},
		{name: "remove with a tag", args: []string{"snapshot", "remove", "refs/tags/v1"}, wantStderr: "git-strand: invalid snapshot ref 'refs/tags/v1': " + taken + "\nSee 'git-strand snapshot remove -h'.\n"},
		{name: "remove with a ref right below refs", args: []string{"snapshot", "remove", "refs/exp"}, wantStderr: "git-strand: invalid snapshot ref 'refs/exp': a snapshot is named by its ref, as refs/strand/snapshots/exp-a/1" + form + "\nSee 'git-strand snapshot remove -h'.\n"},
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
