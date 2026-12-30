package snapshot_test

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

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

func TestPushElsewhereSaysWhatIsThere(t *testing.T) {
	remote, alice, bob := twoClones(t)
	fork := gittest.InitRepo(t)
	fork.Git("config", "core.bare", "true")
	fork.Git("fetch", "--quiet", remote.Dir, "main:refs/heads/main")
	first := commitAt(alice, aliceRef, "1")
	for _, repo := range []gittest.Repo{alice, bob} {
		repo.Git("config", "remote.origin.pushurl", "file://"+fork.Dir)
	}
	if err := push(t, alice, aliceRef); err != nil {
		t.Fatal(err)
	}
	commitAt(bob, aliceRef, "2")
	if err := push(t, bob, aliceRef); err == nil || !strings.Contains(err.Error(), aliceRef+" is "+first+" there") {
		t.Errorf("Push = %v, want the snapshot that is another commit there", err)
	}
}

func TestPushAndFetchLeaveOutWhoAURLIsFor(t *testing.T) {
	remote, alice, bob := twoClones(t)
	const url, shown = "https://me:SECRET@example.invalid/r.git", "https://example.invalid/r.git" //nolint:gosec // G101: the password that is not to be shown
	for _, repo := range []gittest.Repo{alice, bob} {
		repo.Git("config", "url.file://"+remote.Dir+".insteadOf", url)
	}
	commitAt(alice, aliceRef, "1")
	commitAt(bob, aliceRef, "2")
	var errs []error
	errs = append(errs, snapshot.Push(t.Context(), gitIn(alice.Dir), url, []string{aliceRef}))
	errs = append(errs, snapshot.Push(t.Context(), gitIn(bob.Dir), url, []string{aliceRef}))
	errs = append(errs, snapshot.Fetch(t.Context(), gitIn(bob.Dir), url, []string{aliceRef}, &bytes.Buffer{}))
	errs = append(errs, snapshot.Fetch(t.Context(), gitIn(bob.Dir), url, []string{bobRef}, &bytes.Buffer{}))
	if errs[0] != nil {
		t.Fatal(errs[0])
	}
	for i, want := range []string{shown + " has another commit", "these snapshots of " + shown + " are not fetched", shown + " has no snapshot"} {
		if err := errs[i+1]; err == nil || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), "SECRET") {
			t.Errorf("got %v, want %q and no password", err, want)
		}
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
	for _, ref := range []string{"a/1", "b", "c/1", "y", "z"} {
		remote.Git("update-ref", "refs/strand/snapshots/"+ref, head)
	}
	remote.Git("update-ref", "refs/strand/snapshots/日本語", head)
	bob.Git("update-ref", "refs/strand/snapshots/a", head)
	bob.Git("update-ref", "refs/strand/snapshots/b/1", head)
	bob.Git("update-ref", "refs/strand/snapshots/b/2", head)
	const (
		room   = "To make room for one, remove what is in its place here, and fetch again. Look first whether that is pushed: if it is not, nobody else has it.\n"
		remove = room + "A snapshot goes with: git strand snapshot remove <ref>\n"
		other  = room + "A ref with a name that no snapshot has goes with: git update-ref -d <ref>\n"
	)
	// What is in the way is one that no command here removes.
	bob.Git("update-ref", "refs/strand/snapshots/y/日本語", head)
	_, err := fetch(t, bob, "refs/strand/snapshots/y")
	if left, ok := errors.AsType[*snapshot.NotFetchedError](err); !ok || left.Advice() != other {
		t.Errorf("Fetch = %v, want the advice %q", err, other)
	}
	bob.Git("update-ref", "-d", "refs/strand/snapshots/y/日本語")
	messages, err := fetch(t, bob, all)
	left, ok := errors.AsType[*snapshot.NotFetchedError](err)
	if !ok || len(left.Reasons) != 3 || !strings.Contains(err.Error(), "refs/strand/snapshots/日本語: a snapshot has no such name") {
		t.Fatalf("Fetch = %v, want three snapshots that are left out", err)
	}
	// No command to paste: one of these can be a snapshot that is not pushed.
	if got := left.Advice(); got != remove {
		t.Errorf("the advice is %q, want %q", got, remove)
	}
	if strings.Count(messages, "Fetched ") != 3 {
		t.Errorf("Fetch says %q", messages)
	}
	bob.Git("rev-parse", "--verify", "refs/strand/snapshots/c/1", "--")
}

// git takes more in the name of a ref than a terminal shows as it is: one
// that turns the text around, or that begins a code. A ref here can be from
// anywhere, as from a "git fetch" with a refspec.
func TestFetchNamesWhatIsInThePlaceWithoutItsCodes(t *testing.T) {
	remote, _, bob := twoClones(t)
	head := remote.Git("rev-parse", "main")
	remote.Git("update-ref", "refs/strand/snapshots/a", head)
	for _, name := range []string{"x\u202ey", "z\u009b2J"} {
		bob.Git("update-ref", "refs/strand/snapshots/a/"+name, head)
	}
	_, err := fetch(t, bob, all)
	left, ok := errors.AsType[*snapshot.NotFetchedError](err)
	if !ok {
		t.Fatalf("Fetch = %v, want a snapshot that is left out", err)
	}
	const want = `refs/strand/snapshots/a: "refs/strand/snapshots/a/x\u202ey", "refs/strand/snapshots/a/z\u009b2J" is below it here`
	if len(left.Reasons) != 1 || left.Reasons[0] != want {
		t.Errorf("the reasons are %q, want %q", left.Reasons, want)
	}
	// The refs themselves are as git has them, for whoever removes them.
	if len(left.InPlace) != 2 || left.InPlace[0] != "refs/strand/snapshots/a/x\u202ey" {
		t.Errorf("in the place are %q", left.InPlace)
	}
}

// A commit of a submodule that nobody else has is missing where the submodule
// is checked out, and keeps nobody from the snapshots: also not from that one.
func TestFetchLeavesTheSubmodulesAlone(t *testing.T) {
	remote, alice, bob := twoClones(t)
	lib := gittest.InitRepo(t)
	lib.Commit("lib")
	alice.AddSubmodule(lib, "lib")
	alice.Git("push", "--quiet", "origin", "main")
	bob.Git("pull", "--quiet", "origin", "main")
	bob.Git("submodule", "--quiet", "update", "--init")
	bob.Git("config", "fetch.recurseSubmodules", "true")
	gittest.Git(t, alice.Dir+"/lib", "commit", "--quiet", "--allow-empty", "-m", "not pushed")
	alice.Git("update-ref", aliceRef, alice.Commit("moves lib"))
	// git itself lets it through from a working tree without the submodule.
	alice.Git("push", "--quiet", "--recurse-submodules=no", "origin", aliceRef)
	remote.Git("update-ref", bobRef, "main")

	messages, err := fetch(t, bob, all)
	if err != nil || strings.Count(messages, "Fetched ") != 2 {
		t.Errorf("Fetch: %v, with messages %q, want both snapshots", err, messages)
	}
}

// Sessions of one repository start with the same fetch, at the same moment.
func TestFetchAtOnceGetsAll(t *testing.T) {
	bob, errs := fetchAtOnce(t, "")
	if err := errors.Join(errs...); err != nil {
		t.Error(err)
	}
	if got := strings.Count(bob.Git("for-each-ref", "refs/strand"), "refs/"); got != manySnapshots {
		t.Errorf("%d snapshots are here, want %d", got, manySnapshots)
	}
}

// Every session names the one that git does not make, and none that another
// session has made.
func TestFetchAtOnceNamesOnlyWhatIsNotHere(t *testing.T) {
	const stuck = "refs/strand/snapshots/alice/7"
	bob, errs := fetchAtOnce(t, stuck)
	for _, err := range errs {
		if left, ok := errors.AsType[*snapshot.NotFetchedError](err); !ok || len(left.Reasons) != 1 || !strings.HasPrefix(left.Reasons[0], stuck+": git does not make it: ") {
			t.Errorf("Fetch = %v, want only %s", err, stuck)
		}
	}
	if got := strings.Count(bob.Git("for-each-ref", "refs/strand"), "refs/"); got != manySnapshots-1 {
		t.Errorf("%d snapshots are here, want %d", got, manySnapshots-1)
	}
}

const manySnapshots = 30

// fetchAtOnce has eight sessions of one repository fetch the same snapshots.
// The ref stuck, if there is one, has a lock that nobody releases.
func fetchAtOnce(t *testing.T, stuck string) (bob gittest.Repo, errs []error) {
	t.Helper()
	remote, _, bob := twoClones(t)
	const sessions = 8
	for i := range manySnapshots {
		remote.Git("update-ref", fmt.Sprintf("refs/strand/snapshots/alice/%d", i), "main")
	}
	if stuck != "" {
		bob.WriteFile(filepath.Join(".git", filepath.FromSlash(stuck)+".lock"), "")
	}
	var wg sync.WaitGroup
	errs = make([]error, sessions)
	for i := range sessions {
		wg.Go(func() {
			errs[i] = snapshot.Fetch(t.Context(), gitIn(bob.Dir), "origin", []string{all}, &bytes.Buffer{})
		})
	}
	wg.Wait()
	return bob, errs
}

// git does not list the symbolic ref, and makes no ref in its place. It stands
// for whatever keeps git from making one, as two names that are one file.
func TestFetchGetsAllButWhatGitDoesNotMake(t *testing.T) {
	remote, _, bob := twoClones(t)
	remote.Git("update-ref", aliceRef, "main")
	remote.Git("update-ref", bobRef, "main")
	bob.Git("symbolic-ref", aliceRef, "refs/strand/snapshots/gone/1")
	for _, want := range []string{"Fetched " + bobRef + " (" + remote.Git("rev-parse", "main") + ")\n", ""} {
		messages, err := fetch(t, bob, all)
		left, ok := errors.AsType[*snapshot.NotFetchedError](err)
		if !ok || len(left.Reasons) != 1 || !strings.HasPrefix(left.Reasons[0], aliceRef+": git does not make it: cannot lock ref") {
			t.Errorf("Fetch = %v, want the ref that git does not make", err)
		}
		if messages != want {
			t.Errorf("Fetch says %q, want %q", messages, want)
		}
	}
}

// Another session holds the lock of a ref for longer than git waits for it.
func TestFetchWaitsForALock(t *testing.T) {
	remote, _, bob := twoClones(t)
	remote.Git("update-ref", aliceRef, "main")
	lock := filepath.Join(bob.Dir, ".git", filepath.FromSlash(aliceRef)+".lock")
	bob.WriteFile(filepath.Join(".git", filepath.FromSlash(aliceRef)+".lock"), "")
	released := time.AfterFunc(400*time.Millisecond, func() { _ = os.Remove(lock) })
	defer released.Stop()
	if messages, err := fetch(t, bob, all); err != nil || strings.Count(messages, "Fetched ") != 1 {
		t.Errorf("Fetch: %v, with messages %q", err, messages)
	}
}

// One ref is never made, and another session takes longer with a second one
// than the first round of tries lasts. As the others are made in that round,
// the second one gets another.
func TestFetchWaitsForALockNextToOneThatStays(t *testing.T) {
	remote, _, bob := twoClones(t)
	const slow, stuck = "refs/strand/snapshots/alice/6", "refs/strand/snapshots/alice/7"
	for _, ref := range []string{aliceRef, slow, stuck} {
		remote.Git("update-ref", ref, "main")
	}
	lockOf := func(ref string) string { return filepath.Join(".git", filepath.FromSlash(ref)+".lock") }
	bob.WriteFile(lockOf(slow), "")
	bob.WriteFile(lockOf(stuck), "")
	released := time.AfterFunc(2500*time.Millisecond, func() { _ = os.Remove(filepath.Join(bob.Dir, lockOf(slow))) })
	defer released.Stop()
	messages, err := fetch(t, bob, all)
	if left, ok := errors.AsType[*snapshot.NotFetchedError](err); !ok || len(left.Reasons) != 1 || !strings.HasPrefix(left.Reasons[0], stuck+": ") {
		t.Errorf("Fetch = %v, want only %s", err, stuck)
	}
	if strings.Count(messages, "Fetched ") != 2 {
		t.Errorf("Fetch says %q, want two snapshots", messages)
	}
}

// Another session removes the snapshots as soon as each is made, after git
// has refused to make them together. The fetch has made and named them all,
// so it has left none out: it is no failure without a single reason.
func TestFetchLeavesNothingOutWhenItsSnapshotsAreRemovedAtOnce(t *testing.T) {
	remote, _, bob := twoClones(t)
	remote.Git("update-ref", aliceRef, "main")
	remote.Git("update-ref", bobRef, "main")
	// A git that makes one ref but not two at once, and removes what it made.
	bin := t.TempDir()
	script := fmt.Sprintf("#!/bin/sh\nPATH=%q\ncase \" $* \" in *\" update-ref --no-deref --stdin \"*)\n"+
		"  creates=$(cat)\n"+
		"  if [ \"$(printf '%%s\\n' \"$creates\" | wc -l)\" -gt 1 ]; then echo 'fatal: not two at once' >&2; exit 1; fi\n"+
		"  printf '%%s\\n' \"$creates\" | git \"$@\" || exit\n"+
		"  set -- $creates\n"+
		"  exec git update-ref -d \"$2\" ;;\n"+
		"esac\nexec git \"$@\"\n", os.Getenv("PATH"))
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o700); err != nil { //nolint:gosec // G306: a script to run
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	messages, err := fetch(t, bob, all)
	if err != nil || strings.Count(messages, "Fetched ") != 2 {
		t.Errorf("Fetch = %v, with %q, want no error and two snapshots", err, messages)
	}
	if got := bob.Git("for-each-ref", "refs/strand"); got != "" {
		t.Errorf("the snapshots here are\n%s\nwant none: the test has removed them", got)
	}
}

// A fetch that ends well without the commits is no fetch of snapshots that
// have no place here: they are not named as such, with the status for that.
func TestFetchFailsWithoutTheCommits(t *testing.T) {
	_, alice, bob := twoClones(t)
	alice.Commit("more")
	alice.Git("push", "--quiet", "origin", "HEAD:"+aliceRef)
	bin := t.TempDir()
	script := fmt.Sprintf("#!/bin/sh\nPATH=%q\ncase \" $* \" in *\" fetch \"*) exit 0 ;; esac\nexec git \"$@\"\n", os.Getenv("PATH"))
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o700); err != nil { //nolint:gosec // G306: a script to run
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	messages, err := fetch(t, bob, all)
	if _, left := errors.AsType[*snapshot.NotFetchedError](err); left || err == nil || !strings.Contains(err.Error(), "the fetch from origin has ended without the commits of its snapshots") || messages != "" {
		t.Errorf("Fetch = %v, with %q", err, messages)
	}
}

// A pattern that names nothing is taken, as git takes it, and not without a
// word: it can be one with a mistake in it.
func TestFetchSaysWhichPatternNamesNothing(t *testing.T) {
	remote, _, bob := twoClones(t)
	remote.Git("update-ref", aliceRef, "main")
	messages, err := fetch(t, bob, "refs/strand/snapshot/*", all, "refs/x/*")
	want := "origin has no snapshot below refs/strand/snapshot\n" +
		"origin has no snapshot below refs/x\n" +
		"Fetched " + aliceRef + " (" + bob.Git("rev-parse", "main") + ")\n"
	if err != nil || messages != want {
		t.Errorf("Fetch: %v, with %q, want %q", err, messages, want)
	}
}

// A fetch that fails for a reason of its own says that reason, also while
// others push snapshots that it is not about.
func TestFetchSaysWhyItFailsWhileOthersPush(t *testing.T) {
	remote, alice, bob := twoClones(t)
	// Bob lacks the commit, so that there is something to fetch.
	alice.Commit("more")
	alice.Git("push", "--quiet", "origin", "HEAD:"+aliceRef)
	bin := t.TempDir()
	script := fmt.Sprintf("#!/bin/sh\nPATH=%q\ncase \" $* \" in *\" fetch \"*) n=$(cat %q 2>/dev/null); n=$((n + 1)); echo $n >%q\ngit -C %q update-ref refs/strand/snapshots/other/$n main\necho 'fatal: the reason of this fetch' >&2; exit 128 ;; esac\nexec git \"$@\"\n",
		os.Getenv("PATH"), filepath.Join(bin, "n"), filepath.Join(bin, "n"), remote.Dir)
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o700); err != nil { //nolint:gosec // G306: a script to run
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	_, err := fetch(t, bob, all)
	if err == nil || !strings.Contains(err.Error(), "the reason of this fetch") {
		t.Errorf("Fetch = %v, want the reason", err)
	}
	if n, _ := os.ReadFile(filepath.Join(bin, "n")); strings.TrimSpace(string(n)) != "1" {
		t.Errorf("git fetched %s times, want once", n)
	}
}

// Somebody deletes a snapshot, or makes it again, between the moment that the
// remote says what it has and the fetch. git then fails for the one, and gets
// another commit than the one that was named for the other.
func TestFetchWhileTheRemoteChanges(t *testing.T) {
	for _, test := range []struct{ name, change, want string }{
		{name: "deleted", change: "update-ref -d " + aliceRef},
		{name: "made again", change: "update-ref " + aliceRef + " refs/heads/again", want: "again"},
	} {
		t.Run(test.name, func(t *testing.T) {
			remote, alice, bob := twoClones(t)
			// Bob has neither commit of the snapshot of Alice, and the new one
			// does not come after the old one: a fetch of it brings one only.
			base := alice.Git("rev-parse", "HEAD")
			alice.WriteFile("a.txt", "first\n")
			alice.Commit("first")
			alice.Git("push", "--quiet", "origin", "HEAD:"+aliceRef, base+":"+bobRef)
			alice.Git("reset", "--quiet", "--hard", base)
			alice.WriteFile("a.txt", "again\n")
			again := alice.Commit("again")
			alice.Git("push", "--quiet", "origin", "HEAD:refs/heads/again")
			// A git that changes the remote before its first fetch.
			bin := t.TempDir()
			script := fmt.Sprintf("#!/bin/sh\nPATH=%q\ncase \" $* \" in *\" fetch \"*) if [ ! -e %q ]; then : >%q; git -C %q %s || exit; fi ;; esac\nexec git \"$@\"\n",
				os.Getenv("PATH"), filepath.Join(bin, "done"), filepath.Join(bin, "done"), remote.Dir, test.change)
			if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o700); err != nil { //nolint:gosec // G306: a script to run
				t.Fatal(err)
			}
			t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
			if _, err := fetch(t, bob, all); err != nil {
				t.Fatalf("Fetch: %v", err)
			}
			want := bobRef + " " + bob.Git("rev-parse", "main")
			if test.want != "" {
				want = aliceRef + " " + again + "\n" + want
			}
			if got := bob.Git("for-each-ref", "--format=%(refname) %(objectname)", "refs/strand"); got != want {
				t.Errorf("the snapshots here are\n%s\nwant\n%s", got, want)
			}
		})
	}
}

func TestPruningRefspecs(t *testing.T) {
	const refs = "refs/strand/*:refs/strand/*"
	for _, test := range []struct {
		name, refspec, but, prune, pruneOfRemote string
		want                                     bool
	}{
		{name: "none", prune: "true"},
		{name: "forced", refspec: "+" + refs},
		{name: "pruned", refspec: refs, prune: "true", want: true},
		{name: "forced and pruned", refspec: "+" + refs, pruneOfRemote: "true", want: true},
		{name: "not from this remote", refspec: "+" + refs, prune: "true", pruneOfRemote: "false"},
		{name: "kept elsewhere", refspec: "+refs/strand/*:refs/remotes/origin/strand/*", prune: "true"},
		{name: "git fails", refspec: "+" + refs, prune: "sometimes"},
		{name: "left out", refspec: "+" + refs, but: "^refs/strand/snapshots/alice/*", prune: "true"},
		{name: "another left out", refspec: "+" + refs, but: "^refs/strand/snapshots/bob/*", prune: "true", want: true},
		{name: "those of others", refspec: "+refs/strand/snapshots/bob/*:refs/strand/snapshots/bob/*", prune: "true"},
	} {
		t.Run(test.name, func(t *testing.T) {
			repo := gittest.NewRepo(t)
			repo.Git("remote", "add", "origin", "gone")
			for key, value := range map[string]string{"fetch.prune": test.prune, "remote.origin.prune": test.pruneOfRemote} {
				if value != "" {
					repo.Git("config", key, value)
				}
			}
			if test.refspec != "" {
				repo.Git("config", "--add", "remote.origin.fetch", test.refspec)
			}
			if test.but != "" {
				repo.Git("config", "--add", "remote.origin.fetch", test.but)
			}
			got, err := snapshot.PruningRefspecs(t.Context(), gitIn(repo.Dir), aliceRef)
			if err != nil {
				t.Fatal(err)
			}
			if !test.want && len(got) != 0 || test.want && (len(got) != 1 || !strings.Contains(got[0], "removes "+aliceRef+" here")) {
				t.Errorf("PruningRefspecs = %q, want a warning: %t", got, test.want)
			}
		})
	}
}

func TestFetchTakesRefsAndPlaces(t *testing.T) {
	remote, _, bob := twoClones(t)
	remote.Git("update-ref", aliceRef, "main")
	// What "git ls-remote" also prints for the pattern.
	remote.Git("update-ref", "refs/x/"+aliceRef, "main")
	messages, err := fetch(t, bob, aliceRef, "refs/strand/*", "refs/none/*")
	if want := "origin has no snapshot below refs/none\nFetched " + aliceRef + " (" + bob.Git("rev-parse", "main") + ")\n"; err != nil || messages != want {
		t.Errorf("Fetch: %v, with messages %q, want %q", err, messages, want)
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
