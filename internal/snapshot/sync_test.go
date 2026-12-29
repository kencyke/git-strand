package snapshot_test

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/kencyke/git-strand/internal/snapshot"
	"github.com/kencyke/git-strand/internal/testutil/gittest"
)

const (
	aliceRef = "refs/strand/snapshots/alice/exp/1"
	bobRef   = "refs/strand/snapshots/bob/exp/1"
	all      = "refs/strand/snapshots/*"
)

// twoClones returns a bare repository with a commit, and two clones of it.
func twoClones(t *testing.T) (remote, alice, bob gittest.Repo) {
	t.Helper()
	remote = gittest.NewRepo(t)
	remote.WriteFile("a.txt", "a\n")
	remote.Commit("first")
	remote.Git("config", "core.bare", "true")
	clone := func() gittest.Repo {
		repo := gittest.InitRepo(t)
		repo.Git("remote", "add", "origin", "file://"+remote.Dir)
		repo.Git("fetch", "--quiet", "origin")
		repo.Git("checkout", "--quiet", "main")
		return repo
	}
	return remote, clone(), clone()
}

// commitAt makes a commit on main and has ref be it.
func commitAt(repo gittest.Repo, ref, text string) string {
	repo.WriteFile("a.txt", text)
	commit := repo.Commit(text)
	repo.Git("update-ref", ref, commit)
	return commit
}

func fetch(t *testing.T, repo gittest.Repo, patterns ...string) (string, error) {
	t.Helper()
	var messages bytes.Buffer
	err := snapshot.Fetch(t.Context(), gitIn(repo.Dir), "origin", patterns, &messages)
	return messages.String(), err
}

func push(t *testing.T, repo gittest.Repo, refs ...string) error {
	t.Helper()
	return snapshot.Push(t.Context(), gitIn(repo.Dir), "origin", refs)
}

func TestPushMakesARefAndMovesNone(t *testing.T) {
	remote, alice, bob := twoClones(t)
	alice.Git("config", "push.followTags", "true")
	first := commitAt(alice, aliceRef, "1")
	alice.Git("tag", "-a", "-m", "mine", "v1")
	for range 2 {
		if err := push(t, alice, aliceRef, aliceRef); err != nil {
			t.Fatal(err)
		}
	}
	// A commit that comes after the one that is there: a plain push moves it.
	if _, err := fetch(t, bob, all); err != nil {
		t.Fatal(err)
	}
	bob.Git("merge", "--quiet", "--ff-only", aliceRef)
	commitAt(bob, aliceRef, "2")
	mine := commitAt(bob, bobRef, "3")
	err := push(t, bob, aliceRef, bobRef)
	if err == nil || !strings.Contains(err.Error(), aliceRef+" is "+first+" there") || strings.Contains(err.Error(), bobRef) {
		t.Errorf("Push = %v, want the snapshot that is another commit there", err)
	}
	if got, want := remote.Git("for-each-ref", "--format=%(refname) %(objectname)", "refs/strand", "refs/tags"), aliceRef+" "+first+"\n"+bobRef+" "+mine; got != want {
		t.Errorf("the remote has\n%s\nwant\n%s", got, want)
	}
}

func TestPushRefusesWhatIsNoSnapshot(t *testing.T) {
	remote, alice, _ := twoClones(t)
	before := remote.Git("for-each-ref")
	for _, ref := range []string{"refs/heads/main", "main", aliceRef, all} {
		if err := push(t, alice, ref); err == nil {
			t.Errorf("Push(%s) succeeded", ref)
		}
	}
	if err := snapshot.Push(t.Context(), gitIn(alice.Dir), "--mirror", []string{aliceRef}); err == nil {
		t.Error("Push took an option for a remote")
	}
	if got := remote.Git("for-each-ref"); got != before {
		t.Errorf("the remote has the refs %q", got)
	}
}

// Whatever the configuration of the user, a fetch leaves alone what is here.
func TestFetchMovesAndRemovesNoSnapshot(t *testing.T) {
	_, alice, bob := twoClones(t)
	bob.Git("config", "fetch.prune", "true")
	bob.Git("config", "--add", "remote.origin.fetch", "+refs/strand/*:refs/strand/*")
	first := commitAt(alice, aliceRef, "1")
	if err := push(t, alice, aliceRef); err != nil {
		t.Fatal(err)
	}
	mine := commitAt(bob, bobRef, "mine")
	messages, err := fetch(t, bob, all)
	if err != nil || messages != "Fetched "+aliceRef+" ("+first+")\n" {
		t.Fatalf("Fetch: %v, with messages %q", err, messages)
	}
	if messages, err := fetch(t, bob, all); err != nil || messages != "" {
		t.Errorf("Fetch again: %v, with messages %q", err, messages)
	}

	// Alice makes the snapshot again, after the old one, and another one.
	again := commitAt(alice, aliceRef, "2")
	alice.Git("push", "--quiet", "origin", aliceRef)
	const next = "refs/strand/snapshots/alice/exp/2"
	commitAt(alice, next, "3")
	if err := push(t, alice, next); err != nil {
		t.Fatal(err)
	}
	messages, err = fetch(t, bob, all)
	left, ok := errors.AsType[*snapshot.NotFetchedError](err)
	if !ok || len(left.Reasons) != 1 || left.Reasons[0] != aliceRef+": it is "+again+" there, and "+first+" here" {
		t.Errorf("Fetch = %v, want the snapshot that is another commit", err)
	}
	if !strings.HasPrefix(messages, "Fetched "+next+" ") {
		t.Errorf("Fetch says %q, want the other snapshot", messages)
	}
	if got, want := bob.Git("rev-parse", aliceRef, bobRef), first+"\n"+mine; got != want {
		t.Errorf("the snapshots are %q, want as before %q", got, want)
	}
	bob.Git("update-ref", "-d", aliceRef)
	if _, err := fetch(t, bob, aliceRef); err != nil || bob.Git("rev-parse", aliceRef) != again {
		t.Errorf("Fetch once the old one is removed: %v", err)
	}
}

// git has either a ref or refs below it under one name. One that somebody has
// put in the wrong place keeps nobody from the others.
func TestFetchGetsAllButWhatHasNoPlace(t *testing.T) {
	remote, _, bob := twoClones(t)
	head := remote.Git("rev-parse", "main")
	for _, ref := range []string{"a/1", "b", "c/1", "z"} {
		remote.Git("update-ref", "refs/strand/snapshots/"+ref, head)
	}
	remote.Git("update-ref", "refs/strand/snapshots/日本語", head)
	bob.Git("update-ref", "refs/strand/snapshots/a", head)
	bob.Git("update-ref", "refs/strand/snapshots/b/1", head)
	bob.Git("update-ref", "refs/strand/snapshots/b/2", head)
	messages, err := fetch(t, bob, all)
	left, ok := errors.AsType[*snapshot.NotFetchedError](err)
	if !ok || len(left.Reasons) != 2 {
		t.Fatalf("Fetch = %v, want two snapshots that are left out", err)
	}
	if got, want := left.RemoveCommand(), "git strand snapshot remove refs/strand/snapshots/a refs/strand/snapshots/b/1 refs/strand/snapshots/b/2"; got != want {
		t.Errorf("the command is %q, want %q", got, want)
	}
	if !strings.Contains(messages, "Left out refs/strand/snapshots/日本語") || strings.Count(messages, "Fetched ") != 2 {
		t.Errorf("Fetch says %q", messages)
	}
	bob.Git("rev-parse", "--verify", "refs/strand/snapshots/c/1", "--")
}

func TestFetchTakesRefsAndPlaces(t *testing.T) {
	remote, _, bob := twoClones(t)
	remote.Git("update-ref", aliceRef, "main")
	// What "git ls-remote" also prints for the pattern.
	remote.Git("update-ref", "refs/x/"+aliceRef, "main")
	if messages, err := fetch(t, bob, aliceRef, "refs/strand/*", "refs/none/*"); err != nil || strings.Count(messages, "\n") != 1 {
		t.Errorf("Fetch: %v, with messages %q, want one snapshot", err, messages)
	}
	if _, err := fetch(t, bob, bobRef); err == nil || !strings.Contains(err.Error(), "origin has no snapshot "+bobRef) {
		t.Errorf("Fetch of one that is not there = %v", err)
	}
	for _, pattern := range []string{"refs/*", "refs/heads/*", "refs/notes/strand/*", "*", "refs/strand/*/1", "refs/strand/snap*", "+" + all, "refs/heads/main"} {
		if err := snapshot.CheckPattern(pattern); err == nil {
			t.Errorf("CheckPattern(%s) takes it", pattern)
		}
	}
}
