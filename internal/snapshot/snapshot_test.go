package snapshot_test

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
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
func createError(t *testing.T, repo gittest.Repo, ref string) error {
	t.Helper()
	var out bytes.Buffer
	before := repo.Git("for-each-ref")
	commit, err := snapshot.Create(t.Context(), gitIn(repo.Dir), snapshot.CreateOptions{Ref: ref}, &out)
	if err == nil {
		t.Fatalf("Create(%s) = %s, want an error", ref, commit)
	}
	if refs := repo.Git("for-each-ref"); refs != before || out.Len() > 0 {
		t.Errorf("a failed Create left the refs %q and messages %q, want the refs as before and no message", refs, out.String())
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

	commit, messages := create(t, repo.Dir, snapshot.CreateOptions{Ref: "refs/strand/snapshots/exp/a"})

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
	if got, want := repo.Git("show", "--no-patch", "--format=%P|%an <%ae>|%B", commit), head+"|Test Author <author@example.com>|Snapshot refs/strand/snapshots/exp/a\n"; got != want {
		t.Errorf("parent, author and message = %q, want %q", got, want)
	}
	wantMessages := "Created refs/strand/snapshots/exp/a at " + repo.Git("rev-parse", "--short", commit) + ", which is HEAD and:\n" +
		"  M\tchanged.txt\n  D\tdeleted.txt\n  A\tdir/untracked.txt\n  A\tstaged.txt\n"
	if messages != wantMessages {
		t.Errorf("messages = %q, want %q", messages, wantMessages)
	}
}

// A working tree with a directory that git was not told to ignore has more
// paths than anyone reads.
func TestCreateListsOnlySomeOfManyPaths(t *testing.T) {
	tests := []struct {
		name  string
		files int
		// wantLast is the last of the lines after the first one, of which
		// there are wantLines.
		wantLines int
		wantLast  string
	}{
		// A line that counts a single path would only take the place of that path's own.
		{name: "one more than are listed", files: 21, wantLines: 21, wantLast: "  A\tnew-20.txt"},
		{name: "more", files: 23, wantLines: 21, wantLast: "  3 more paths"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := gittest.NewRepo(t)
			repo.Commit("first")
			for i := range tt.files {
				repo.WriteFile(fmt.Sprintf("new-%02d.txt", i), "new\n")
			}

			commit, messages := create(t, repo.Dir, snapshot.CreateOptions{Ref: "refs/strand/snapshots/exp"})

			lines := strings.Split(strings.TrimSuffix(messages, "\n"), "\n")[1:]
			if len(lines) != tt.wantLines || lines[0] != "  A\tnew-00.txt" || lines[len(lines)-1] != tt.wantLast {
				t.Errorf("messages = %q, want %d lines after the first, from new-00.txt to %q", messages, tt.wantLines, tt.wantLast)
			}
			// The snapshot has them all.
			if files := strings.Count(repo.Git("ls-tree", "--name-only", commit), "\n") + 1; files != tt.files {
				t.Errorf("the snapshot has %d files, want %d", files, tt.files)
			}
		})
	}
}

// git quotes a path that it prints on a line of its own, but with
// core.quotePath off it leaves in what is past ASCII: the codes that a
// terminal takes as the start of a command, or that turn the text around.
func TestCreateQuotesAPathThatHasMoreThanCharactersToShow(t *testing.T) {
	repo := gittest.NewRepo(t)
	repo.Commit("first")
	repo.Git("config", "core.quotePath", "false")
	repo.WriteFile("c1\u009b2Kx", "new\n")
	repo.WriteFile("gpj.\u202eexe", "new\n")
	repo.WriteFile("日本語.txt", "new\n")

	_, messages := create(t, repo.Dir, snapshot.CreateOptions{Ref: "refs/strand/snapshots/exp"})

	for _, want := range []string{"  A\t\"c1\\u009b2Kx\"\n", "  A\t\"gpj.\\u202eexe\"\n", "  A\t日本語.txt\n"} {
		if !strings.Contains(messages, want) {
			t.Errorf("messages = %q, want %q in them", messages, want)
		}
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

	create(t, repo.Dir, snapshot.CreateOptions{Ref: "refs/strand/snapshots/exp"})

	if after := state(); after != before {
		t.Errorf("HEAD, branches, index and status after =\n%s\nwant them as before:\n%s", after, before)
	}
}

func TestCreateUsesTheMessage(t *testing.T) {
	repo := repoWithChanges(t)

	commit, _ := create(t, repo.Dir, snapshot.CreateOptions{Ref: "refs/strand/snapshots/exp", Message: "Try a smaller batch\n\nIt fits in memory."})

	if got, want := repo.Git("show", "--no-patch", "--format=%B", commit), "Try a smaller batch\n\nIt fits in memory.\n"; got != want {
		t.Errorf("message = %q, want %q", got, want)
	}
}

func TestCreateOfACleanWorkingTreeIsHead(t *testing.T) {
	repo := gittest.NewRepo(t)
	repo.WriteFile("a.txt", "a\n")
	head := repo.Commit("first")

	commit, messages := create(t, repo.Dir, snapshot.CreateOptions{Ref: "refs/strand/snapshots/exp", Message: "not used"})

	if commit != head || repo.Git("rev-parse", "refs/strand/snapshots/exp") != head {
		t.Errorf("commit = %s, want HEAD itself, %s, and the ref on it", commit, head)
	}
	// HEAD has a message of its own, and the one given is in no commit.
	want := "Created refs/strand/snapshots/exp at " + repo.Git("rev-parse", "--short", head) + ", which is HEAD.\n" +
		"The message is not used: HEAD has its own.\n"
	if messages != want {
		t.Errorf("messages = %q, want %q", messages, want)
	}

	again, messages := create(t, repo.Dir, snapshot.CreateOptions{Ref: "refs/strand/snapshots/exp"})

	if again != head || !strings.HasPrefix(messages, "refs/strand/snapshots/exp is already ") {
		t.Errorf("again: commit = %s, messages = %q, want HEAD and a message that says it exists", again, messages)
	}
}

// A script that failed after the snapshot was made can run again from the start.
func TestCreateAgainGivesTheSameCommitLater(t *testing.T) {
	repo := repoWithChanges(t)
	first, _ := create(t, repo.Dir, snapshot.CreateOptions{Ref: "refs/strand/snapshots/exp"})
	// The clock has moved on.
	t.Setenv("GIT_AUTHOR_DATE", "2002-03-04T05:06:07Z")
	t.Setenv("GIT_COMMITTER_DATE", "2002-03-04T05:06:07Z")

	again, messages := create(t, repo.Dir, snapshot.CreateOptions{Ref: "refs/strand/snapshots/exp"})

	if again != first {
		t.Errorf("commit = %s, want the commit the snapshot is, %s", again, first)
	}
	if want := "refs/strand/snapshots/exp is already " + repo.Git("rev-parse", "--short", first) + ", which is HEAD and:\n"; !strings.HasPrefix(messages, want) {
		t.Errorf("messages = %q, want them to start with %q", messages, want)
	}
	// Under another name it is a commit of its own, made at the new time.
	other, _ := create(t, repo.Dir, snapshot.CreateOptions{Ref: "refs/strand/snapshots/other"})
	if other == first {
		t.Errorf("the snapshot 'other' = %s, want a commit with the date it was made at", other)
	}
}

// The snapshot is the same if the working tree, HEAD and the message are. Who
// asks is not looked at.
func TestCreateAgainByAnotherUserGivesTheSameCommit(t *testing.T) {
	repo := repoWithChanges(t)
	first, _ := create(t, repo.Dir, snapshot.CreateOptions{Ref: "refs/strand/snapshots/exp"})
	t.Setenv("GIT_AUTHOR_NAME", "Somebody Else")
	t.Setenv("GIT_COMMITTER_EMAIL", "else@example.com")

	again, _ := create(t, repo.Dir, snapshot.CreateOptions{Ref: "refs/strand/snapshots/exp"})

	if again != first {
		t.Errorf("commit = %s, want the commit the snapshot is, %s", again, first)
	}
}

// git ends a message with a newline if it has none.
func TestCreateAgainComparesTheMessageAsGitRecordsIt(t *testing.T) {
	repo := repoWithChanges(t)
	first, _ := create(t, repo.Dir, snapshot.CreateOptions{Ref: "refs/strand/snapshots/exp", Message: "Try it\n"})

	again, _ := create(t, repo.Dir, snapshot.CreateOptions{Ref: "refs/strand/snapshots/exp", Message: "Try it"})

	if again != first {
		t.Errorf("commit = %s, want the commit the snapshot is, %s", again, first)
	}
	var out bytes.Buffer
	_, err := snapshot.Create(t.Context(), gitIn(repo.Dir), snapshot.CreateOptions{Ref: "refs/strand/snapshots/exp", Message: "Try it\n\n"}, &out)
	if _, ok := errors.AsType[*snapshot.ExistsError](err); !ok {
		t.Errorf("with one more newline: error = %v, want an ExistsError", err)
	}
}

// signWith makes git in repo sign with a program that stands in for gpg, and
// returns a function that says how often the program has run. Each signature
// is another one, as those of gpg are, which have the time in them.
func signWith(t *testing.T, repo gittest.Repo) (runs func() int) {
	t.Helper()
	program := filepath.Join(t.TempDir(), "sign")
	// git runs "<program> --status-fd=2 -bsau <key>" with what to sign on
	// standard input, and looks for the status line.
	const script = `#!/bin/sh
echo run >>"$0.log"
cat >/dev/null
printf '%s\n' '-----BEGIN PGP SIGNATURE-----' '' "$(wc -l <"$0.log")" '-----END PGP SIGNATURE-----'
printf '\n[GNUPG:] SIG_CREATED \n' >&2
`
	if err := os.WriteFile(program, []byte(script), 0o700); err != nil { //nolint:gosec // G306: a program has to be executable
		t.Fatal(err)
	}
	repo.Git("config", "gpg.program", program)
	return func() int {
		t.Helper()
		log, err := os.ReadFile(program + ".log")
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			t.Fatal(err)
		}
		return bytes.Count(log, []byte("\n"))
	}
}

// "git commit-tree" leaves commit.gpgSign to its caller.
func TestCreateSignsTheCommitIfTheConfigurationSaysSo(t *testing.T) {
	tests := []struct {
		name string
		// gpgSign is the value of commit.gpgSign, which is not set if this is empty.
		gpgSign    string
		wantSigned bool
	}{
		{name: "true", gpgSign: "true", wantSigned: true},
		{name: "false", gpgSign: "false"},
		{name: "not set"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := repoWithChanges(t)
			runs := signWith(t, repo)
			if tt.gpgSign != "" {
				repo.Git("config", "commit.gpgSign", tt.gpgSign)
			}

			commit, _ := create(t, repo.Dir, snapshot.CreateOptions{Ref: "refs/strand/snapshots/exp"})

			signed := strings.Contains(repo.Git("cat-file", "commit", commit), "\ngpgsig -----BEGIN PGP SIGNATURE-----\n")
			wantRuns := 0
			if tt.wantSigned {
				wantRuns = 1
			}
			if signed != tt.wantSigned || runs() != wantRuns {
				t.Errorf("signed = %t after %d runs of the program, want %t after %d", signed, runs(), tt.wantSigned, wantRuns)
			}
		})
	}
}

// A commit made again to be compared would have another signature, and so
// another id.
func TestCreateAgainGivesTheSameSignedCommit(t *testing.T) {
	repo := repoWithChanges(t)
	runs := signWith(t, repo)
	repo.Git("config", "commit.gpgSign", "true")
	first, _ := create(t, repo.Dir, snapshot.CreateOptions{Ref: "refs/strand/snapshots/exp"})

	again, messages := create(t, repo.Dir, snapshot.CreateOptions{Ref: "refs/strand/snapshots/exp"})

	if again != first || runs() != 1 {
		t.Errorf("commit = %s after %d runs of the program, want the commit the snapshot is, %s, signed once", again, runs(), first)
	}
	if !strings.HasPrefix(messages, "refs/strand/snapshots/exp is already ") {
		t.Errorf("messages = %q, want them to say that the snapshot exists", messages)
	}

	// Nor is one made to find that the snapshot is another commit.
	repo.WriteFile("changed.txt", "newer\n")
	var out bytes.Buffer
	_, err := snapshot.Create(t.Context(), gitIn(repo.Dir), snapshot.CreateOptions{Ref: "refs/strand/snapshots/exp"}, &out)
	if _, ok := errors.AsType[*snapshot.ExistsError](err); !ok || runs() != 1 {
		t.Errorf("after a change: error = %v after %d runs of the program, want an ExistsError and no further run", err, runs())
	}
}

func TestCreateDoesNotMoveASnapshot(t *testing.T) {
	tests := []struct {
		name   string
		change func(repo gittest.Repo) snapshot.CreateOptions
	}{
		{name: "the working tree changed", change: func(repo gittest.Repo) snapshot.CreateOptions {
			repo.WriteFile("changed.txt", "newer\n")
			return snapshot.CreateOptions{Ref: "refs/strand/snapshots/exp"}
		}},
		{name: "another message", change: func(gittest.Repo) snapshot.CreateOptions {
			return snapshot.CreateOptions{Ref: "refs/strand/snapshots/exp", Message: "another"}
		}},
		{name: "HEAD moved", change: func(repo gittest.Repo) snapshot.CreateOptions {
			repo.Git("commit", "--quiet", "-m", "staged", "--", "staged.txt")
			return snapshot.CreateOptions{Ref: "refs/strand/snapshots/exp"}
		}},
		// The files are the same, on top of another commit.
		{name: "HEAD was amended", change: func(repo gittest.Repo) snapshot.CreateOptions {
			repo.Git("commit", "--quiet", "--amend", "--only", "-m", "reworded")
			return snapshot.CreateOptions{Ref: "refs/strand/snapshots/exp"}
		}},
		{name: "everything was committed", change: func(repo gittest.Repo) snapshot.CreateOptions {
			repo.Commit("all")
			return snapshot.CreateOptions{Ref: "refs/strand/snapshots/exp"}
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := repoWithChanges(t)
			first, _ := create(t, repo.Dir, snapshot.CreateOptions{Ref: "refs/strand/snapshots/exp"})
			o := tt.change(repo)

			var out bytes.Buffer
			_, err := snapshot.Create(t.Context(), gitIn(repo.Dir), o, &out)

			exists, ok := errors.AsType[*snapshot.ExistsError](err)
			if !ok || exists.Ref != "refs/strand/snapshots/exp" || exists.Commit != first {
				t.Fatalf("error = %v, want an ExistsError for refs/strand/snapshots/exp at %s", err, first)
			}
			if want := "the snapshot refs/strand/snapshots/exp exists and is another commit, " + first + "; a snapshot is not moved"; err.Error() != want {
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

	commit, _ := create(t, repo.Dir, snapshot.CreateOptions{Ref: "refs/strand/snapshots/exp"})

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

	commit, _ := create(t, sub, snapshot.CreateOptions{Ref: "refs/strand/snapshots/topic", Message: "Change a and add b"})

	if got := repo.Git("rev-parse", "topic"); got == commit {
		t.Errorf("the branch topic is at the snapshot, %s; want it where it was", got)
	}
	repo.Git("cherry-pick", "refs/strand/snapshots/topic")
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

		err := createError(t, repo, "refs/strand/snapshots/exp")

		if want := "there is no commit yet: a snapshot is a commit on top of HEAD"; err.Error() != want {
			t.Errorf("error = %q, want %q", err, want)
		}
	})
	t.Run("bare repository", func(t *testing.T) {
		repo := gittest.NewRepo(t)
		repo.Commit("first")
		bare := filepath.Join(t.TempDir(), "bare.git")
		repo.Git("clone", "--quiet", "--bare", repo.Dir, bare)

		_, err := snapshot.Create(t.Context(), gitIn(bare), snapshot.CreateOptions{Ref: "refs/strand/snapshots/exp"}, &bytes.Buffer{})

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

	err := createError(t, repo, "refs/strand/snapshots/exp")

	if want := "a.txt is unmerged, and a snapshot would record its conflict markers; resolve the conflicts first"; err.Error() != want {
		t.Errorf("error = %q, want %q", err, want)
	}
}

// repoInAMerge has a merge of other branches that is ready to be committed, and
// returns their commits. With "ours" as the strategy, it changes no file.
func repoInAMerge(t *testing.T, strategy string, branches ...string) (repo gittest.Repo, merged []string) {
	t.Helper()
	repo = gittest.NewRepo(t)
	repo.WriteFile("a.txt", "a\n")
	repo.Commit("first")
	for _, branch := range branches {
		repo.Git("switch", "--quiet", "-c", branch, "main")
		repo.WriteFile(branch+".txt", "new\n")
		merged = append(merged, repo.Commit(branch))
	}
	repo.Git("switch", "--quiet", "main")
	repo.WriteFile("b.txt", "b\n")
	repo.Commit("second")
	repo.Git(append([]string{"merge", "--quiet", "--no-commit", "--strategy=" + strategy}, branches...)...)
	return repo, merged
}

// A commit without the other parents would have what was merged, and git would
// not know that it was.
func TestCreateDuringAMergeRecordsTheMerge(t *testing.T) {
	tests := []struct {
		name     string
		strategy string
		branches []string
		paths    string
	}{
		{name: "of one branch", strategy: "ort", branches: []string{"one"}, paths: "  A\tone.txt\n"},
		{name: "of two branches", strategy: "octopus", branches: []string{"one", "two"}, paths: "  A\tone.txt\n  A\ttwo.txt\n"},
		{name: "that changes no file", strategy: "ours", branches: []string{"one"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo, merged := repoInAMerge(t, tt.strategy, tt.branches...)
			head := repo.Git("rev-parse", "HEAD")

			commit, messages := create(t, repo.Dir, snapshot.CreateOptions{Ref: "refs/strand/snapshots/exp"})

			if got, want := repo.Git("show", "--no-patch", "--format=%P", commit), head+" "+strings.Join(merged, " "); got != want {
				t.Errorf("parents = %q, want HEAD and what is merged, %q", got, want)
			}
			want := "Created refs/strand/snapshots/exp at " + repo.Git("rev-parse", "--short", commit) + ", which is HEAD and:\n"
			for _, other := range merged {
				want += "  the merge of " + repo.Git("rev-parse", "--short", other) + "\n"
			}
			if want += tt.paths; messages != want {
				t.Errorf("messages = %q, want %q", messages, want)
			}
			if got := repo.Git("rev-parse", "HEAD", "MERGE_HEAD"); got != head+"\n"+merged[0] {
				t.Errorf("HEAD and MERGE_HEAD = %q, want the merge still in progress", got)
			}

			again, _ := create(t, repo.Dir, snapshot.CreateOptions{Ref: "refs/strand/snapshots/exp"})
			if again != commit {
				t.Errorf("again: commit = %s, want the commit the snapshot is, %s", again, commit)
			}

			// The files are the same, and the merge is not in progress any more.
			repo.Git("merge", "--quit")
			var out bytes.Buffer
			_, err := snapshot.Create(t.Context(), gitIn(repo.Dir), snapshot.CreateOptions{Ref: "refs/strand/snapshots/exp"}, &out)
			if _, ok := errors.AsType[*snapshot.ExistsError](err); !ok {
				t.Errorf("without the merge: error = %v, want an ExistsError", err)
			}
		})
	}
}

func TestPlainNames(t *testing.T) {
	for _, name := range []string{"a", "exp-1", "fix_login.v2", "team/exp/3", "20261224-101500", "refs/heads/main", "refs/strand/snapshots/exp-a/1"} {
		if !snapshot.IsPlainName(name) {
			t.Errorf("IsPlainName(%q) = false, want true", name)
		}
	}
	for _, name := range []string{"", ".", "..", "../heads/main", "/a", "a/", "a//b", "-a", "a/-b", ".a", "a b", "a:b", "a^", "a~1", "refs\\x", "refs/heads/\xff", "refs/heads/x$(id);y"} {
		if snapshot.IsPlainName(name) {
			t.Errorf("IsPlainName(%q) = true, want false", name)
		}
	}
}

// git has rules of its own for the name of a ref.
func TestCreateAndRemoveRefuseRefsThatGitDoesNotTake(t *testing.T) {
	repo := repoWithChanges(t)
	for _, name := range []string{"a..b", "a.lock", "a.lock/b", "a."} {
		ref := "refs/strand/snapshots/" + name
		want := "invalid snapshot ref '" + ref + "': git does not take it as the name of a ref"

		if err := createError(t, repo, ref); err.Error() != want {
			t.Errorf("Create(%q): error = %q, want %q", ref, err, want)
		}
		if err := snapshot.Remove(t.Context(), gitIn(repo.Dir), []string{ref}, &bytes.Buffer{}); err == nil || err.Error() != want {
			t.Errorf("Remove(%q): error = %v, want %q", ref, err, want)
		}
	}
}

func TestRemove(t *testing.T) {
	repo := repoWithChanges(t)
	one, _ := create(t, repo.Dir, snapshot.CreateOptions{Ref: "refs/strand/snapshots/one"})
	two, _ := create(t, repo.Dir, snapshot.CreateOptions{Ref: "refs/tried/group/two", Message: "two"})
	create(t, repo.Dir, snapshot.CreateOptions{Ref: "refs/strand/snapshots/kept"})

	var out bytes.Buffer
	// A ref given twice is one snapshot.
	err := snapshot.Remove(t.Context(), gitIn(repo.Dir), []string{"refs/strand/snapshots/one", "refs/tried/group/two", "refs/strand/snapshots/one"}, &out)
	if err != nil {
		t.Fatal(err)
	}

	if got, want := out.String(), "Removed refs/strand/snapshots/one (was "+one+")\nRemoved refs/tried/group/two (was "+two+")\n"; got != want {
		t.Errorf("messages = %q, want %q", got, want)
	}
	if got, want := repo.Git("for-each-ref", "--format=%(refname)", "refs/strand", "refs/tried"), "refs/strand/snapshots/kept"; got != want {
		t.Errorf("snapshots left = %q, want %q", got, want)
	}
	// The commit is still there for whoever has its id.
	if got := repo.Git("cat-file", "-t", two); got != "commit" {
		t.Errorf("%s is a %q, want the commit still", two, got)
	}
}

func TestRemoveRemovesNoneIfOneIsMissing(t *testing.T) {
	repo := repoWithChanges(t)
	create(t, repo.Dir, snapshot.CreateOptions{Ref: "refs/strand/snapshots/one"})

	var out bytes.Buffer
	err := snapshot.Remove(t.Context(), gitIn(repo.Dir), []string{"refs/strand/snapshots/one", "refs/strand/snapshots/two"}, &out)

	if want := "there is no snapshot refs/strand/snapshots/two"; err == nil || err.Error() != want {
		t.Errorf("error = %v, want %q", err, want)
	}
	if got := repo.Git("for-each-ref", "--format=%(refname)", "refs/strand/snapshots/"); got != "refs/strand/snapshots/one" || out.Len() > 0 {
		t.Errorf("snapshots left = %q, messages = %q, want one left and no message", got, out.String())
	}
}

// git takes the name of a ref as one below refs/heads as well, where nothing
// keeps a branch from having the name of a ref.
func TestABranchNamedAsTheRefIsNoSnapshot(t *testing.T) {
	repo := gittest.NewRepo(t)
	first := repo.Commit("first")
	repo.Git("update-ref", "refs/heads/refs/strand/snapshots/exp", first)
	g := gitIn(repo.Dir)

	err := snapshot.Remove(t.Context(), g, []string{"refs/strand/snapshots/exp"}, &bytes.Buffer{})
	if err == nil || err.Error() != "there is no snapshot refs/strand/snapshots/exp" {
		t.Errorf("Remove = %v, want that there is no such snapshot", err)
	}

	repo.WriteFile("a.txt", "new\n")
	commit, _ := create(t, repo.Dir, snapshot.CreateOptions{Ref: "refs/strand/snapshots/exp"})
	if commit == first {
		t.Errorf("Create = %s, the commit of the branch, want a commit of the working tree", commit)
	}
	want := first + " refs/heads/refs/strand/snapshots/exp\n" + commit + " refs/strand/snapshots/exp"
	if got := repo.Git("for-each-ref", "--format=%(objectname) %(refname)", "refs/strand", "refs/heads/refs"); got != want {
		t.Errorf("refs =\n%s\nwant the branch as it was and the snapshot:\n%s", got, want)
	}

	if err := snapshot.Remove(t.Context(), g, []string{"refs/strand/snapshots/exp"}, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	if got := repo.Git("for-each-ref", "--format=%(refname)", "refs/strand", "refs/heads/refs"); got != "refs/heads/refs/strand/snapshots/exp" {
		t.Errorf("refs = %q, want the branch alone", got)
	}
}

// Where a snapshot is is for the one who makes it to say, with each ref.
func TestASnapshotIsWhereItsRefSays(t *testing.T) {
	for _, ref := range []string{
		"refs/strand/snapshots/exp/a", "refs/strand/snapshots/alice/exp-a/1", "refs/snapshots/1", "refs/team/tried/a.b_c-d",
		// No place that is taken: only their first parts are, in full.
		"refs/headstart/a", "refs/stashed/a", "refs/team/heads/main", "refs/note/a", "refs/strand/replace/a", "refs/pulls/1", "refs/strand/tmp/a",
		"refs/exp/a", "refs/strand/exps/a",
	} {
		t.Run(ref, func(t *testing.T) {
			if err := snapshot.CheckRef(ref); err != nil {
				t.Fatalf("CheckRef = %v, want none", err)
			}
			repo := gittest.NewRepo(t)
			repo.Commit("first")
			repo.WriteFile("a.txt", "new\n")

			commit, messages := create(t, repo.Dir, snapshot.CreateOptions{Ref: ref})
			if got := repo.Git("for-each-ref", "--format=%(objectname) %(refname)", ref); got != commit+" "+ref {
				t.Errorf("the ref is %q, want %s at the commit returned, %s", got, ref, commit)
			}
			if !strings.HasPrefix(messages, "Created "+ref+" at ") {
				t.Errorf("messages = %q, want them to name %s", messages, ref)
			}
			if got := repo.Git("log", "-1", "--format=%s", commit); got != "Snapshot "+ref {
				t.Errorf("subject = %q, want the ref in it", got)
			}

			if err := snapshot.Remove(t.Context(), gitIn(repo.Dir), []string{ref}, &bytes.Buffer{}); err != nil {
				t.Fatal(err)
			}
			if got := repo.Git("for-each-ref", "--format=%(refname)"); got != "refs/heads/main" {
				t.Errorf("refs = %q, want the branch main alone", got)
			}
		})
	}
}

// A snapshot is named by its ref and by nothing shorter: what a name stands
// for is known to nobody else, and git is given the ref.
func TestCreateAndRemoveTakeAFullRefAlone(t *testing.T) {
	repo := gittest.NewRepo(t)
	first := repo.Commit("first")
	repo.Git("update-ref", "refs/strand/snapshots/exp", first)
	repo.Git("update-ref", "refs/exp", first)
	refs := repo.Git("for-each-ref")

	for _, name := range []string{
		"", "exp", "exp-a/1", "strand/snapshots/exp", "snapshots/exp", "heads/main", "main", "HEAD",
		// Right below refs/, a ref has the short name of every branch.
		"refs", "refs/", "refs/exp", "refs/exp/",
		"Refs/strand/snapshots/exp", "/refs/strand/snapshots/exp", "refs//strand/exp", "refs/strand/snapshots/exp/", "refs/strand//exp",
		"refs/strand/../heads/main", "refs/strand/./exp", "refs/strand/-exp", "refs/strand/.exp", "refs/strand/a b", "refs/strand/a:b", "refs/strand/a^", "refs/strand/a~1", "refs/strand\\x", "refs/strand/\u65e5\u672c",
	} {
		err := snapshot.CheckRef(name)
		if err == nil || !strings.HasPrefix(err.Error(), "invalid snapshot ref '"+name+"': ") {
			t.Errorf("CheckRef(%q) = %v, want an error that names it", name, err)
		}
		if err := snapshot.Remove(t.Context(), gitIn(repo.Dir), []string{"refs/strand/snapshots/exp", name}, &bytes.Buffer{}); err == nil {
			t.Errorf("Remove(%q) = nil, want an error", name)
		}
		if err := createError(t, repo, name); !strings.HasPrefix(err.Error(), "invalid snapshot ref '"+name+"': ") {
			t.Errorf("Create(%q) = %v, want an error that names it", name, err)
		}
	}
	if got := repo.Git("for-each-ref"); got != refs {
		t.Errorf("refs =\n%s\nwant them as they were:\n%s", got, refs)
	}

	// Whoever gives a name is told what the ref of it would be.
	if err := snapshot.CheckRef("exp-a/1"); !strings.Contains(err.Error(), "as refs/strand/snapshots/exp-a/1") {
		t.Errorf("CheckRef(exp-a/1) = %v, want it to give refs/strand/snapshots/exp-a/1 as an example", err)
	}
}

// Else "snapshot remove refs/heads/main" would remove the branch main, also
// with refs/Heads where the file system ignores the case of letters, "git
// stash" could not make its ref, a snapshot would be in one worktree only,
// and one would be among the refs that a command of git, GitHub, GitLab or
// DVC reads or writes as its own.
func TestTheRefsThatAreTakenAreNoPlaceForSnapshots(t *testing.T) {
	repo := gittest.NewRepo(t)
	first := repo.Commit("first")
	repo.Git("tag", "v1")
	repo.Git("update-ref", "refs/remotes/origin/main", first)
	repo.Git("update-ref", "refs/notes/commits", first)
	refs := repo.Git("for-each-ref")
	repo.WriteFile("a.txt", "new\n")

	for _, ref := range []string{
		"refs/heads/main", "refs/heads/exp", "refs/heads/snapshots/exp", "refs/tags/v1", "refs/tags/exp", "refs/remotes/origin/main",
		"refs/Heads/main", "refs/HEADS/snapshots/exp", "refs/Tags/v1", "refs/Remotes/origin/main",
		"refs/stash/exp", "refs/Stash/snapshots/exp",
		"refs/notes/commits", "refs/notes/snapshots/exp", "refs/replace/exp", "refs/Replace/exp", "refs/original/exp", "refs/prefetch/origin/exp",
		"refs/bundles/exp", "refs/namespaces/team/refs/snapshots/exp", "refs/git-p4-tmp/exp",
		"refs/pull/1/head", "refs/Pull/snapshots/exp", "refs/merge-requests/1/head", "refs/keep-around/snapshots/exp", "refs/environments/exp",
		"refs/pipelines/1", "refs/tmp/exp", "refs/TMP/snapshots/exp", "refs/workloads/exp",
		"refs/for/main", "refs/for/main/topic", "refs/For/main/x", "refs/changes/01/1/1", "refs/meta/config", "refs/pull-requests/1/from",
		"refs/exps/ab/cdef/exp", "refs/exps/stash", "refs/exps/exec/EXEC_HEAD", "refs/Exps/snapshots/exp",
		"refs/bisect/bad", "refs/worktree/snapshots/exp", "refs/rewritten/exp", "refs/Worktree/exp",
	} {
		err := snapshot.CheckRef(ref)
		if err == nil || !strings.HasPrefix(err.Error(), "invalid snapshot ref '"+ref+"': a snapshot is outside of refs/heads, refs/tags, refs/remotes, ") {
			t.Errorf("CheckRef(%q) = %v, want an error that names the places that are taken", ref, err)
		}
		if err := snapshot.Remove(t.Context(), gitIn(repo.Dir), []string{ref}, &bytes.Buffer{}); err == nil || err.Error() != snapshot.CheckRef(ref).Error() {
			t.Errorf("Remove(%q) = %v, want the error of CheckRef", ref, err)
		}
		if err := createError(t, repo, ref); err.Error() != snapshot.CheckRef(ref).Error() {
			t.Errorf("Create(%q) = %v, want the error of CheckRef", ref, err)
		}
	}
	if got := repo.Git("for-each-ref"); got != refs {
		t.Errorf("refs =\n%s\nwant them as they were:\n%s", got, refs)
	}
}
