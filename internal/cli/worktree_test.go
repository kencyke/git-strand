package cli

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kencyke/git-strand/internal/testutil/gittest"
)

// Standard output is for a caller such as dir=$(git strand worktree add x) && cd "$dir".
func TestWorktreeAddPrintsOnlyThePathOnStdout(t *testing.T) {
	repo := gittest.NewRepo(t)
	repo.WriteFile(".gitignore", ".env\n")
	repo.WriteFile(".worktreeinclude", ".env\n")
	repo.Commit("first")
	repo.WriteFile(".env", "SECRET=1")
	t.Chdir(repo.Dir)

	// Options are accepted after the name, as git accepts them.
	stdout, stderr, code := run(t, "worktree", "add", "topic", "-b", "feature/x")

	path := filepath.Join(repo.Dir, ".worktrees", "topic")
	if code != exitOK || stdout != path+"\n" {
		t.Errorf("exit code = %d, stdout = %q, want the path %q alone", code, stdout, path)
	}
	// "HEAD is now at" is what git prints on its standard output.
	for _, want := range []string{"Preparing worktree (new branch 'feature/x')\n", "HEAD is now at ", "Copied 1 ignored file that .worktreeinclude names.\n"} {
		if !strings.Contains(stderr, want) {
			t.Errorf("stderr = %q, want it to contain %q", stderr, want)
		}
	}
}

// What is given goes to git as it is, also when it is empty, as "$base" is
// after the command that was to set it failed. git refuses it, and does not
// start from HEAD instead.
// A caller that is given a name, as a hook of Claude Code is, opens the
// worktree if there is one and creates it otherwise.
func TestWorktreePathPrintsThePathOfAWorktreeThatExists(t *testing.T) {
	repo := gittest.NewRepo(t)
	repo.Commit("first")
	t.Chdir(repo.Dir)

	stdout, stderr, code := run(t, "worktree", "path", "topic")
	if want := "git-strand: there is no worktree 'topic': git lists none at " + filepath.Join(repo.Dir, ".worktrees", "topic") + "\n"; code != exitFailure || stdout != "" || stderr != want {
		t.Errorf("before add: exit code = %d, stdout = %q, stderr = %q, want exit code %d and stderr %q", code, stdout, stderr, exitFailure, want)
	}

	added, _, code := run(t, "worktree", "add", "topic")
	if code != exitOK {
		t.Fatalf("add: exit code = %d", code)
	}
	stdout, stderr, code = run(t, "worktree", "path", "topic")
	if code != exitOK || stdout != added || stderr != "" {
		t.Errorf("after add: exit code = %d, stdout = %q, stderr = %q, want what add printed, %q, and nothing else", code, stdout, stderr, added)
	}
}

func TestWorktreeAddLeavesItToGitToRefuse(t *testing.T) {
	tests := []struct {
		name       string
		args       []string
		wantStderr string
	}{
		{name: "an empty commit-ish", args: []string{"topic", ""}, wantStderr: "fatal: invalid reference: \n"},
		{name: "an empty commit-ish, detached", args: []string{"topic", "", "--detach"}, wantStderr: "fatal: invalid reference: \n"},
		{name: "an empty new branch", args: []string{"topic", "-b", ""}, wantStderr: "fatal: '' is not a valid branch name\n"},
		{name: "an empty branch to reset", args: []string{"topic", "-B", ""}, wantStderr: "fatal: '' is not a valid branch name\n"},
		{name: "two ways to choose the branch", args: []string{"topic", "-b", "new", "--detach"}, wantStderr: "cannot be used together\n"},
		{name: "a reason without a lock", args: []string{"topic", "--reason", "session 1"}, wantStderr: "fatal: the option '--reason' requires '--lock'\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := gittest.NewRepo(t)
			repo.Commit("first")
			t.Chdir(repo.Dir)

			stdout, stderr, code := run(t, append([]string{"worktree", "add"}, tt.args...)...)

			if code != exitFailure || stdout != "" || !strings.Contains(stderr, tt.wantStderr) {
				t.Errorf("exit code = %d, stdout = %q, stderr = %q, want a failure in which git says %q", code, stdout, stderr, tt.wantStderr)
			}
			if worktrees := repo.Git("worktree", "list", "--porcelain"); strings.Contains(worktrees, "topic") {
				t.Errorf("worktrees = %q, want none made", worktrees)
			}
		})
	}
}

func TestWorktreeAddPassesTheLockOnToGit(t *testing.T) {
	repo := gittest.NewRepo(t)
	repo.Commit("first")
	t.Chdir(repo.Dir)

	stdout, stderr, code := run(t, "worktree", "add", "topic", "--lock", "--reason", "session 1")

	if path := filepath.Join(repo.Dir, ".worktrees", "topic"); code != exitOK || stdout != path+"\n" {
		t.Errorf("exit code = %d, stdout = %q, stderr = %q, want the path %q", code, stdout, stderr, path)
	}
	if listed := repo.Git("worktree", "list", "--porcelain"); !strings.Contains(listed, "\nlocked session 1\n") {
		t.Errorf("git lists the worktrees as %q, want the lock and its reason in it", listed)
	}

	// git says why it leaves the worktree alone, also when forced.
	stdout, stderr, code = run(t, "worktree", "remove", "--force", "topic")

	if want := "cannot remove a locked working tree, lock reason: session 1\n"; code != exitFailure || stdout != "" || !strings.Contains(stderr, want) {
		t.Errorf("remove: exit code = %d, stdout = %q, stderr = %q, want a failure in which git says %q", code, stdout, stderr, want)
	}
}

func TestWorktreeRemoveExitsWith3IfWorkWouldBeLost(t *testing.T) {
	repo := gittest.NewRepo(t)
	repo.Commit("first")
	t.Chdir(repo.Dir)
	if _, stderr, code := run(t, "worktree", "add", "topic"); code != exitOK {
		t.Fatalf("add: exit code = %d, stderr = %q", code, stderr)
	}
	path := filepath.Join(repo.Dir, ".worktrees", "topic")
	if err := os.WriteFile(filepath.Join(path, "new.txt"), nil, 0o600); err != nil {
		t.Fatal(err)
	}

	stdout, stderr, code := run(t, "worktree", "remove", "topic")

	want := "git-strand: removing the worktree " + path + " would lose:\n" +
		"  ?? new.txt\n" +
		"To remove it all the same: git strand worktree remove --force topic\n"
	if code != exitUnsaved || stdout != "" || stderr != want {
		t.Errorf("exit code = %d, stdout = %q, stderr = %q, want exit code %d and stderr %q", code, stdout, stderr, exitUnsaved, want)
	}

	stdout, stderr, code = run(t, "worktree", "remove", "-f", "topic")

	if code != exitOK || stdout != "" || stderr != "" {
		t.Errorf("with -f: exit code = %d, stdout = %q, stderr = %q, want silent success", code, stdout, stderr)
	}
	if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the worktree is still there: %v", err)
	}
}

// worktreeWithLibrary makes the worktree topic of a repository with the
// submodule vendor/lib, of which upstream is the remote, and returns the
// path of the worktree.
func worktreeWithLibrary(t *testing.T) (upstream gittest.Repo, path string) {
	t.Helper()
	repo := gittest.NewRepo(t)
	upstream = gittest.InitRepo(t)
	upstream.Commit("on main")
	repo.AddSubmodule(upstream, "vendor/lib")
	t.Chdir(repo.Dir)
	if _, stderr, code := run(t, "worktree", "add", "topic"); code != exitOK {
		t.Fatalf("add: exit code = %d, stderr = %q", code, stderr)
	}
	return upstream, filepath.Join(repo.Dir, ".worktrees", "topic")
}

// The full ids and the places are what the user needs to keep the commits.
func TestWorktreeRemoveSaysWhereTheCommitsAre(t *testing.T) {
	upstream, path := worktreeWithLibrary(t)
	lib := filepath.Join(path, "vendor", "lib")
	upstream.Git("-C", path, "switch", "--quiet", "--detach")
	upstream.Git("-C", lib, "commit", "--quiet", "--allow-empty", "-m", "local work")
	upstream.Git("-C", path, "commit", "--quiet", "--all", "-m", "use the local work")
	local := upstream.Git("-C", lib, "rev-parse", "HEAD")
	head := upstream.Git("-C", path, "rev-parse", "HEAD")
	gitDir := filepath.Join(filepath.Dir(filepath.Dir(path)), ".git", "worktrees", "topic", "modules", "vendor", "lib")

	check := func(where string) {
		t.Helper()
		stdout, stderr, code := run(t, "worktree", "remove", "topic")
		want := "git-strand: removing the worktree " + path + " would lose:\n" +
			"  commit " + head + ", which no ref reaches: use the local work\n" +
			"  commit " + local + " in " + where + ", which only this worktree has: local work\n" +
			"To remove it all the same: git strand worktree remove --force topic\n"
		if code != exitUnsaved || stdout != "" || stderr != want {
			t.Errorf("exit code = %d, stdout = %q, stderr = %q, want exit code %d and stderr %q", code, stdout, stderr, exitUnsaved, want)
		}
	}
	check("vendor/lib")
	upstream.Git("-C", path, "submodule", "--quiet", "deinit", "--force", "vendor/lib")
	check(gitDir)
}

// A shell must take the path as it is in the command of the message.
func TestWorktreeAddQuotesThePathForAShell(t *testing.T) {
	repo := gittest.NewRepo(t)
	upstream := gittest.InitRepo(t)
	upstream.Commit("on main")
	repo.AddSubmodule(upstream, "vendor/lib")
	repo.Git("config", "strand.worktreeDir", "my worktrees")
	t.Chdir(repo.Dir)
	if err := os.RemoveAll(upstream.Dir); err != nil {
		t.Fatal(err)
	}

	_, stderr, _ := run(t, "worktree", "add", "topic")

	if want := "\nTo go on: git -C '" + filepath.Join(repo.Dir, "my worktrees", "topic") + "' submodule update --init --recursive\n"; !strings.Contains(stderr, want) {
		t.Errorf("stderr = %q, want it to contain %q", stderr, want)
	}
}

func TestWorktreeAddSaysHowToGoOnAfterAFailure(t *testing.T) {
	repo := gittest.NewRepo(t)
	sub := gittest.InitRepo(t)
	sub.Commit("sub")
	repo.AddSubmodule(sub, "vendor/sub")
	if err := os.RemoveAll(sub.Dir); err != nil {
		t.Fatal(err)
	}
	t.Chdir(repo.Dir)

	stdout, stderr, code := run(t, "worktree", "add", "topic")

	path := filepath.Join(repo.Dir, ".worktrees", "topic")
	if code != exitIncomplete || stdout != "" {
		t.Errorf("exit code = %d, stdout = %q, want exit code %d and no path", code, stdout, exitIncomplete)
	}
	for _, want := range []string{
		"git-strand: the worktree " + path + " is incomplete: `git submodule update --init --recursive` in " + path + " exited with ",
		"\nTo go on: git -C " + path + " submodule update --init --recursive\n",
		"\nTo start again, first: git strand worktree remove --force topic\n",
	} {
		if !strings.Contains(stderr, want) {
			t.Errorf("stderr = %q, want it to contain %q", stderr, want)
		}
	}
}

// git makes the worktree and fails, if its post-checkout hook does. The exit
// status says that the worktree is there: "path" would print it as any other.
//
// The exit status of the hook is not that of the command: 3 is also what the
// library has for a help topic that it does not know, a mistake in the
// command line.
func TestWorktreeAddExitsWith4IfGitFailsAndKeepsTheWorktree(t *testing.T) {
	for _, status := range []string{"1", "3"} {
		t.Run("hook exits with "+status, func(t *testing.T) {
			testWorktreeAddWithFailingHook(t, status)
		})
	}
}

func testWorktreeAddWithFailingHook(t *testing.T, status string) {
	t.Helper()
	repo := gittest.NewRepo(t)
	repo.Commit("first")
	repo.WriteFile(".git/hooks/post-checkout", "#!/bin/sh\nexit "+status+"\n")
	if err := os.Chmod(filepath.Join(repo.Dir, ".git", "hooks", "post-checkout"), 0o700); err != nil { //nolint:gosec // G302: a hook is a program
		t.Fatal(err)
	}
	t.Chdir(repo.Dir)

	stdout, stderr, code := run(t, "worktree", "add", "topic")

	path := filepath.Join(repo.Dir, ".worktrees", "topic")
	if code != exitIncomplete || stdout != "" {
		t.Errorf("exit code = %d, stdout = %q, want exit code %d and no path", code, stdout, exitIncomplete)
	}
	for _, want := range []string{
		"git-strand: the worktree " + path + " is incomplete: `git worktree add -- " + path + "` exited with ",
		"\nTo start again, first: git strand worktree remove --force topic\n",
	} {
		if !strings.Contains(stderr, want) {
			t.Errorf("stderr = %q, want it to contain %q", stderr, want)
		}
	}
	if strings.Contains(stderr, "To go on") {
		t.Errorf("stderr = %q, want no way to go on: git says none for a hook", stderr)
	}
	if stdout, _, code := run(t, "worktree", "path", "topic"); code != exitOK || stdout != path+"\n" {
		t.Errorf("path: exit code = %d, stdout = %q, want the worktree that was kept, %q", code, stdout, path)
	}
	if _, stderr, code := run(t, "worktree", "remove", "--force", "topic"); code != exitOK {
		t.Errorf("remove --force: exit code = %d, stderr = %q", code, stderr)
	}
}

// A caller that cleans up after a failure has to know whether there is
// something of its own to clean up.
func TestWorktreeAddExitsWith1IfItCreatedNothing(t *testing.T) {
	repo := gittest.NewRepo(t)
	repo.Commit("first")
	t.Chdir(repo.Dir)
	if _, stderr, code := run(t, "worktree", "add", "topic"); code != exitOK {
		t.Fatalf("add: exit code = %d, stderr = %q", code, stderr)
	}

	for _, args := range [][]string{
		{"worktree", "add", "topic"},                   // the worktree of someone else
		{"worktree", "add", "other", "no-such-commit"}, // git refuses
	} {
		if stdout, stderr, code := run(t, args...); code != exitFailure || stdout != "" {
			t.Errorf("%v: exit code = %d, stdout = %q, stderr = %q, want exit code %d and no path", args, code, stdout, stderr, exitFailure)
		}
	}
}

// git clones a submodule before it finds that the commit is missing, and
// leaves the clone without a checkout. "remove" takes that for deleted files,
// so the message names --force.
func TestWorktreeAddSaysHowToStartAgainAfterASubmoduleWasCloned(t *testing.T) {
	repo := gittest.NewRepo(t)
	upstream := gittest.InitRepo(t)
	upstream.WriteFile("lib.txt", "lib")
	upstream.Commit("on main")
	repo.AddSubmodule(upstream, "vendor/lib")
	repo.Git("switch", "--quiet", "-c", "lost")
	repo.Git("update-index", "--cacheinfo", "160000,"+strings.Repeat("1", 40)+",vendor/lib")
	repo.Git("commit", "--quiet", "-m", "record a commit that nobody has")
	repo.Git("switch", "--quiet", "main")
	t.Chdir(repo.Dir)

	_, stderr, code := run(t, "worktree", "add", "lost")

	if want := "\nTo start again, first: git strand worktree remove --force lost\n"; code != exitIncomplete || !strings.Contains(stderr, want) {
		t.Fatalf("add: exit code = %d, stderr = %q, want exit code %d and %q", code, stderr, exitIncomplete, want)
	}
	if _, stderr, code := run(t, "worktree", "remove", "lost"); code != exitUnsaved || !strings.Contains(stderr, "  D  vendor/lib/lib.txt\n") {
		t.Errorf("remove: exit code = %d, stderr = %q, want it to take the clone for deleted files", code, stderr)
	}
	if _, stderr, code := run(t, "worktree", "remove", "--force", "lost"); code != exitOK {
		t.Errorf("remove --force: exit code = %d, stderr = %q", code, stderr)
	}
}

// The worktree that is kept is locked, as asked, and git removes a locked one
// with no single --force. So the message names the unlock first.
func TestWorktreeAddSaysHowToStartAgainWithALockedWorktree(t *testing.T) {
	repo := gittest.NewRepo(t)
	upstream := gittest.InitRepo(t)
	upstream.Commit("on main")
	repo.AddSubmodule(upstream, "vendor/lib")
	repo.Git("switch", "--quiet", "-c", "lost")
	repo.Git("update-index", "--cacheinfo", "160000,"+strings.Repeat("1", 40)+",vendor/lib")
	repo.Git("commit", "--quiet", "-m", "record a commit that nobody has")
	repo.Git("switch", "--quiet", "main")
	t.Chdir(repo.Dir)

	_, stderr, code := run(t, "worktree", "add", "lost", "--lock")

	path := filepath.Join(repo.Dir, ".worktrees", "lost")
	want := "\nTo start again, first: git worktree unlock " + path + " && git strand worktree remove --force lost\n"
	if code != exitIncomplete || !strings.Contains(stderr, want) {
		t.Fatalf("add: exit code = %d, stderr = %q, want exit code %d and %q", code, stderr, exitIncomplete, want)
	}
	if _, stderr, code := run(t, "worktree", "remove", "--force", "lost"); code != exitFailure {
		t.Errorf("remove --force of the locked worktree: exit code = %d, stderr = %q, want git's refusal", code, stderr)
	}
	repo.Git("worktree", "unlock", path)
	if _, stderr, code := run(t, "worktree", "remove", "--force", "lost"); code != exitOK {
		t.Errorf("remove --force after the unlock: exit code = %d, stderr = %q", code, stderr)
	}
}

func TestWorktreeUsageErrors(t *testing.T) {
	gittest.Isolate(t)
	// Not a repository: a command line that is wrong is refused before git is asked anything.
	t.Chdir(t.TempDir())

	const invalid = "a name starts with a letter or a digit and has only letters, digits, '.', '_' and '-'"
	tests := []struct {
		name       string
		args       []string
		wantStderr string
	}{
		{name: "unknown command", args: []string{"worktree", "list"}, wantStderr: "git-strand: 'list' is not a git-strand worktree command\nSee 'git-strand worktree -h'.\n"},
		{name: "add without a name", args: []string{"worktree", "add"}, wantStderr: "git-strand: missing <name>\nSee 'git-strand worktree add -h'.\n"},
		{name: "add with a path", args: []string{"worktree", "add", "../topic"}, wantStderr: "git-strand: invalid worktree name '../topic': " + invalid + "\nSee 'git-strand worktree add -h'.\n"},
		{name: "add with too many arguments", args: []string{"worktree", "add", "topic", "main", "extra"}, wantStderr: "git-strand: unexpected argument 'extra'\nSee 'git-strand worktree add -h'.\n"},
		{name: "path without a name", args: []string{"worktree", "path"}, wantStderr: "git-strand: missing <name>\nSee 'git-strand worktree path -h'.\n"},
		{name: "path with a path", args: []string{"worktree", "path", ".worktrees/topic"}, wantStderr: "git-strand: invalid worktree name '.worktrees/topic': " + invalid + "\nSee 'git-strand worktree path -h'.\n"},
		{name: "path with two names", args: []string{"worktree", "path", "one", "two"}, wantStderr: "git-strand: unexpected argument 'two'\nSee 'git-strand worktree path -h'.\n"},
		{name: "remove without a name", args: []string{"worktree", "remove"}, wantStderr: "git-strand: missing <name>\nSee 'git-strand worktree remove -h'.\n"},
		{name: "remove with a path", args: []string{"worktree", "remove", ".worktrees/topic"}, wantStderr: "git-strand: invalid worktree name '.worktrees/topic': " + invalid + "\nSee 'git-strand worktree remove -h'.\n"},
		{name: "remove with two names", args: []string{"worktree", "remove", "one", "two"}, wantStderr: "git-strand: unexpected argument 'two'\nSee 'git-strand worktree remove -h'.\n"},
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
