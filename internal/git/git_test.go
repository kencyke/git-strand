package git_test

import (
	"bytes"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/kencyke/git-strand/internal/git"
	"github.com/kencyke/git-strand/internal/proc"
	"github.com/kencyke/git-strand/internal/testutil/gittest"
)

func TestOutputDropsTheFinalNewline(t *testing.T) {
	repo := gittest.NewRepo(t)
	g := git.New(proc.Runner{}).In(repo.Dir)

	top, err := g.Output(t.Context(), "rev-parse", "--show-toplevel")
	if err != nil {
		t.Fatal(err)
	}
	if top != repo.Dir {
		t.Errorf("toplevel = %q, want %q", top, repo.Dir)
	}
}

func TestOutputFailureExplainsItself(t *testing.T) {
	gittest.Isolate(t)
	dir := t.TempDir()

	_, err := git.New(proc.Runner{}).In(dir).Output(t.Context(), "rev-parse", "--show-toplevel")

	procErr, ok := errors.AsType[*proc.Error](err)
	if !ok {
		t.Fatalf("error = %v, want *proc.Error", err)
	}
	if procErr.ExitCode != 128 {
		t.Errorf("ExitCode = %d, want 128", procErr.ExitCode)
	}
	for _, want := range []string{"`git rev-parse --show-toplevel` in " + dir, "exited with 128", "not a git repository"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("message = %q, want it to contain %q", err.Error(), want)
		}
	}
}

// "git rev-parse" would answer with the branch: it takes a name as one below
// refs/heads as well.
func TestRefValueIsThatOfTheRefOfThatVeryName(t *testing.T) {
	repo := gittest.NewRepo(t)
	first := repo.Commit("first")
	second := repo.Commit("second")
	repo.Git("update-ref", "refs/heads/refs/strand/snapshots/exp", first)
	repo.Git("update-ref", "refs/strand/snapshots/exp-a/1", first)
	g := git.New(proc.Runner{}).In(repo.Dir)

	for ref, want := range map[string]string{
		"refs/strand/snapshots/exp":     "",
		"refs/strand/snapshots/exp-a":   "",
		"refs/strand/snapshots/exp-a/1": first,
		"refs/heads/main":               second,
	} {
		if got, err := g.RefValue(t.Context(), ref); err != nil || got != want {
			t.Errorf("RefValue(%s) = %q, %v, want %q", ref, got, err, want)
		}
	}
}

func TestOutputZSplitsRecords(t *testing.T) {
	repo := gittest.NewRepo(t)
	repo.WriteFile("plain.txt", "")
	repo.WriteFile("with space.txt", "")
	repo.WriteFile("line\nbreak.txt", "")
	repo.Git("add", "--all")
	g := git.New(proc.Runner{}).In(repo.Dir)

	files, err := g.OutputZ(t.Context(), "ls-files", "-z")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"line\nbreak.txt", "plain.txt", "with space.txt"}
	if !slices.Equal(files, want) {
		t.Errorf("files = %q, want %q", files, want)
	}

	none, err := g.OutputZ(t.Context(), "ls-files", "-z", "--", "no-such-dir")
	if err != nil {
		t.Fatal(err)
	}
	if len(none) != 0 {
		t.Errorf("records of empty output = %q, want none", none)
	}
}

func TestRunShowsGitsOutput(t *testing.T) {
	repo := gittest.NewRepo(t)
	repo.Commit("first")
	var stdout bytes.Buffer
	g := git.New(proc.Runner{Stdout: &stdout}).In(repo.Dir)

	if err := g.Run(t.Context(), "log", "--format=%s"); err != nil {
		t.Fatal(err)
	}
	if stdout.String() != "first\n" {
		t.Errorf("stdout = %q, want %q", stdout.String(), "first\n")
	}
}

// A scratch index lets a command stage files without touching what the user staged.
func TestWithEnvAppliesToOneGitOnly(t *testing.T) {
	repo := gittest.NewRepo(t)
	repo.Commit("first")
	repo.WriteFile("new.txt", "content")
	g := git.New(proc.Runner{}).In(repo.Dir)
	scratch := g.WithEnv("GIT_INDEX_FILE=" + filepath.Join(t.TempDir(), "index"))

	if _, err := scratch.Output(t.Context(), "add", "--all"); err != nil {
		t.Fatal(err)
	}
	inScratch, err := scratch.OutputZ(t.Context(), "ls-files", "-z")
	if err != nil {
		t.Fatal(err)
	}
	inReal, err := g.OutputZ(t.Context(), "ls-files", "-z")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(inScratch, []string{"new.txt"}) || len(inReal) != 0 {
		t.Errorf("scratch index = %q, real index = %q; want the file in the scratch index only", inScratch, inReal)
	}
}

// With such a variable, git refuses a command that takes a path and no
// pattern, as ls-tree, and takes a path for more than it is.
func TestOutputTakesAPathspecWithoutTheVariablesOfTheUser(t *testing.T) {
	repo := gittest.NewRepo(t)
	repo.WriteFile("a.txt", "a")
	repo.Commit("first")
	t.Setenv("GIT_ICASE_PATHSPECS", "1")
	g := git.New(proc.Runner{}).In(repo.Dir)

	if out, err := g.Output(t.Context(), "ls-tree", "--name-only", "HEAD", "--", "a.txt"); err != nil || out != "a.txt" {
		t.Errorf("ls-tree = %q, %v; want a.txt", out, err)
	}
	if out, err := g.OutputZ(t.Context(), "ls-files", "-z", "--", "A.TXT"); err != nil || len(out) != 0 {
		t.Errorf("ls-files A.TXT = %q, %v; want nothing: the path is in another case", out, err)
	}
	// What a command is to have, it is given.
	if out, err := g.WithEnv("GIT_ICASE_PATHSPECS=1").Output(t.Context(), "ls-files", "--", "A.TXT"); err != nil || out != "a.txt" {
		t.Errorf("ls-files A.TXT with the variable = %q, %v; want a.txt", out, err)
	}
}

func TestWithStdin(t *testing.T) {
	repo := gittest.NewRepo(t)
	g := git.New(proc.Runner{}).In(repo.Dir).WithStdin(strings.NewReader("content"))

	id, err := g.Output(t.Context(), "hash-object", "--stdin")
	if err != nil {
		t.Fatal(err)
	}
	if want := "6b584e8ece562ebffc15d38808cd6b98fc3d97ea"; id != want {
		t.Errorf("object id = %q, want %q", id, want)
	}
}

// When git-strand is started with --git-dir or from a hook, GIT_DIR names the
// repository it was started in. A command that then works in another
// repository must not carry that along.
func TestInOtherRepoIgnoresTheInheritedRepository(t *testing.T) {
	started := gittest.NewRepo(t)
	other := gittest.InitRepo(t)
	t.Setenv("GIT_DIR", filepath.Join(started.Dir, ".git"))
	g := git.New(proc.Runner{})

	// In keeps the inherited repository: this is the hazard InOtherRepo exists for.
	same, err := g.In(other.Dir).Output(t.Context(), "rev-parse", "--absolute-git-dir")
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(started.Dir, ".git"); same != want {
		t.Fatalf("In: git dir = %q, want the inherited %q", same, want)
	}

	otherGit, err := g.InOtherRepo(t.Context(), other.Dir)
	if err != nil {
		t.Fatal(err)
	}
	found, err := otherGit.Output(t.Context(), "rev-parse", "--absolute-git-dir")
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(other.Dir, ".git"); found != want {
		t.Errorf("InOtherRepo: git dir = %q, want %q", found, want)
	}

	// Configuration from the command line of the original git still applies.
	branch, err := otherGit.Output(t.Context(), "config", "--get", "init.defaultBranch")
	if err != nil {
		t.Fatal(err)
	}
	if branch != "main" {
		t.Errorf("init.defaultBranch = %q, want %q", branch, "main")
	}
}

func TestTraceShowsEveryGitCommand(t *testing.T) {
	repo := gittest.NewRepo(t)
	var trace bytes.Buffer
	g := git.New(proc.Runner{Trace: &trace}).In(repo.Dir).WithEnv("GIT_OPTIONAL_LOCKS=0")

	if _, err := g.Output(t.Context(), "status", "--porcelain"); err != nil {
		t.Fatal(err)
	}
	want := "+ GIT_OPTIONAL_LOCKS=0 git status --porcelain  # in " + repo.Dir + "\n"
	if trace.String() != want {
		t.Errorf("trace = %q, want %q", trace.String(), want)
	}
}

// "git --git-dir=../.git --work-tree=.." passes the paths on as they are, and
// they do not hold at the top of the working tree.
func TestAtTopKeepsTheRepositoryThatRelativePathsName(t *testing.T) {
	repo := gittest.NewRepo(t)
	repo.WriteFile("docs/a.txt", "a\n")
	other := gittest.InitRepo(t)
	t.Setenv("GIT_DIR", "../.git")
	t.Setenv("GIT_WORK_TREE", "..")

	top, err := git.New(proc.Runner{}).In(filepath.Join(repo.Dir, "docs")).AtTop(t.Context(), repo.Dir)
	if err != nil {
		t.Fatal(err)
	}
	got, err := top.Output(t.Context(), "rev-parse", "--absolute-git-dir", "--show-toplevel")
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(repo.Dir, ".git") + "\n" + repo.Dir; got != want {
		t.Errorf("AtTop: git dir and top = %q, want %q", got, want)
	}

	// And another repository is still found from its own directory.
	otherGit, err := top.InOtherRepo(t.Context(), other.Dir)
	if err != nil {
		t.Fatal(err)
	}
	got, err = otherGit.Output(t.Context(), "rev-parse", "--absolute-git-dir")
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(other.Dir, ".git"); got != want {
		t.Errorf("InOtherRepo after AtTop: git dir = %q, want %q", got, want)
	}
}

// git says where it keeps a ref: in the directory of the worktree, or in the
// one that the worktrees share.
func TestWorktreeRefsAreTheOnesThatAWorktreeHasForItself(t *testing.T) {
	repo := gittest.NewRepo(t)
	repo.Commit("first")
	linked := filepath.Join(t.TempDir(), "linked")
	repo.Git("worktree", "add", "--quiet", "--detach", linked)
	g := git.New(proc.Runner{}).In(linked)
	own, err := g.Output(t.Context(), "rev-parse", "--path-format=absolute", "--git-dir")
	if err != nil {
		t.Fatal(err)
	}

	// The others are what "git for-each-ref" can list in a repository that
	// git and its commands have used.
	shared := []string{"heads", "tags", "remotes", "stash", "notes", "replace", "original", "prefetch", "bundles", "namespaces", "strand"}
	for _, name := range slices.Concat(git.WorktreeRefs, shared) {
		path, err := g.Output(t.Context(), "rev-parse", "--path-format=absolute", "--git-path", "refs/"+name+"/x")
		if err != nil {
			t.Fatal(err)
		}
		if got, want := strings.HasPrefix(path, own+"/"), slices.Contains(git.WorktreeRefs, name); got != want {
			t.Errorf("git keeps refs/%s/x in %s: in the directory of the worktree, %s, is %t, want %t", name, path, own, got, want)
		}
	}
}

func TestPrintableQuotesWhatIsNotACharacterToShow(t *testing.T) {
	tests := []struct{ in, want string }{
		{"vendor/lib/note.txt", "vendor/lib/note.txt"},
		{"", ""},
		// As they are: nothing in them moves the cursor.
		{`Revert "Fix the parser"`, `Revert "Fix the parser"`},
		{`back\slash and space`, `back\slash and space`},
		{"日本語.txt", "日本語.txt"},
		{"a\nb", `"a\nb"`},
		{"a\tb", `"a\tb"`},
		{"x\x1b[1A\x1b[2Kclean", `"x\x1b[1A\x1b[2Kclean"`},
		{"del\x7f", `"del\x7f"`},
		// Shown from right to left.
		{"gpj.\u202eexe", `"gpj.\u202eexe"`},
		{"not UTF-8: \xff", `"not UTF-8: \xff"`},
		{`quoted "too" \ with a` + "\n", `"quoted \"too\" \\ with a\n"`},
	}
	for _, tt := range tests {
		if got := git.Printable(tt.in); got != tt.want {
			t.Errorf("Printable(%q) = %s, want %s", tt.in, got, tt.want)
		}
	}
}
