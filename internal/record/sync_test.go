package record_test

import (
	"bytes"
	"errors"
	"fmt"
	"maps"
	"math/rand/v2"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/kencyke/git-strand/internal/record"
	"github.com/kencyke/git-strand/internal/testutil/gittest"
)

// shared returns the bare repository that several people push to, and a clone
// for each of them. All have the commits first and second, with any.json.
func shared(t *testing.T, people int) (remote gittest.Repo, clones []gittest.Repo, commits []string) {
	t.Helper()
	seed := recorded(t)
	commits = []string{seed.Commit("first"), seed.Commit("second")}
	remote = gittest.InitRepo(t)
	remote.Git("config", "core.bare", "true")
	seed.Git("push", "--quiet", remote.Dir, "main:refs/heads/main")
	for range people {
		clones = append(clones, cloneOf(t, remote))
	}
	return remote, clones, commits
}

// cloneOf returns a clone that has what a fetch brings, and not all objects
// of the remote, as one from a path has.
func cloneOf(t *testing.T, remote gittest.Repo) gittest.Repo {
	t.Helper()
	clone := gittest.InitRepo(t)
	clone.Git("remote", "add", "origin", "file://"+remote.Dir)
	clone.Git("fetch", "--quiet", "origin")
	clone.Git("checkout", "--quiet", "main")
	return clone
}

// fetch returns what Fetch tells the user.
func fetch(t *testing.T, repo gittest.Repo) string {
	t.Helper()
	var messages bytes.Buffer
	if err := record.Fetch(t.Context(), gitIn(repo.Dir), "origin", &messages); err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	return messages.String()
}

// push returns what Push tells the user.
func push(t *testing.T, repo gittest.Repo) string {
	t.Helper()
	var messages bytes.Buffer
	if err := record.Push(t.Context(), gitIn(repo.Dir), "origin", &messages); err != nil {
		t.Fatalf("Push: %v", err)
	}
	return messages.String()
}

// Whatever several people do, and in which order, everybody has the same
// records in the end: all that were added, and none that was taken out.
func TestPeopleEndUpWithTheSameRecords(t *testing.T) {
	for seed := range uint64(6) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			random := rand.New(rand.NewPCG(seed, 1)) //nolint:gosec // G404: a test that can be run again
			_, clones, commits := shared(t, 3)
			want := make(map[string]bool)
			for step := range 40 {
				repo := clones[random.IntN(len(clones))]
				switch random.IntN(6) {
				case 0, 1, 2:
					commit, text := commits[random.IntN(len(commits))], rec(fmt.Sprintf(`"step":%d`, step))
					add(t, repo, commit, text)
					want[commit+" "+text] = true
				case 3:
					if has := recordsOf(t, repo); len(has) > 0 {
						one := has[random.IntN(len(has))]
						commit, text, _ := strings.Cut(one, " ")
						remove(t, repo, commit, text)
						delete(want, one)
					}
				case 4:
					fetch(t, repo)
				case 5:
					push(t, repo)
				}
			}
			for _, repo := range clones {
				push(t, repo)
			}
			for i, repo := range clones {
				fetch(t, repo)
				if got, want := recordsOf(t, repo), slices.Sorted(maps.Keys(want)); !slices.Equal(got, want) {
					t.Errorf("clone %d has\n%s\nwant\n%s", i, strings.Join(got, "\n"), strings.Join(want, "\n"))
				}
				if refs := repo.Git("for-each-ref", "--format=%(refname)", "refs/notes"); refs != record.Ref {
					t.Errorf("clone %d has the refs %q", i, refs)
				}
			}
		})
	}
}

// Sessions of one repository and people with clones of their own push at once.
func TestPushAtOnceLosesNoRecord(t *testing.T) {
	remote, clones, commits := shared(t, 3)
	// The first clone has four sessions.
	sessions := slices.Concat(clones, []gittest.Repo{clones[0], clones[0], clones[0]})
	const rounds = 5
	var wg sync.WaitGroup
	errs := make([]error, len(sessions))
	for i, repo := range sessions {
		wg.Go(func() {
			for round := range rounds {
				g := gitIn(repo.Dir)
				_, err := record.Add(t.Context(), g, commits[round%2], "any.json", rec(fmt.Sprintf(`"session":%d,"round":%d`, i, round)))
				errs[i] = errors.Join(errs[i], err, record.Push(t.Context(), g, "origin", &bytes.Buffer{}))
			}
		})
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		t.Fatal(err)
	}
	reader := cloneOf(t, remote)
	fetch(t, reader)
	if got := len(recordsOf(t, reader)); got != len(sessions)*rounds {
		t.Errorf("the remote has %d records, want %d", got, len(sessions)*rounds)
	}
}

// "git notes merge -s cat_sort_uniq" brings the record back.
func TestARecordThatWasTakenOutStaysOutWhereOthersWereAdded(t *testing.T) {
	_, clones, commits := shared(t, 2)
	alice, bob := clones[0], clones[1]
	add(t, alice, commits[0], rec(`"n":1`))
	add(t, alice, commits[0], rec(`"n":2`))
	push(t, alice)
	fetch(t, bob)
	remove(t, alice, commits[0], rec(`"n":1`))
	push(t, alice)
	add(t, bob, commits[0], rec(`"n":3`))
	push(t, bob)
	fetch(t, alice)
	want := []string{commits[0] + " " + rec(`"n":2`), commits[0] + " " + rec(`"n":3`)}
	for _, repo := range clones {
		if got := recordsOf(t, repo); !slices.Equal(got, want) {
			t.Errorf("the records are %q, want %q", got, want)
		}
	}
}

// Whoever still has a record that somebody has taken out is told that it goes:
// an Add of the same record has written nothing, and the user takes it for
// added.
func TestARecordThatIsGoneIsNamed(t *testing.T) {
	_, clones, commits := shared(t, 2)
	alice, bob := clones[0], clones[1]
	long := rec(`"text":"` + strings.Repeat("語", 300) + `"`)
	for i := range 11 {
		add(t, alice, commits[1], rec(fmt.Sprintf(`"n":%d`, i)))
	}
	add(t, alice, commits[0], rec(`"r":1`))
	add(t, alice, commits[0], long)
	push(t, alice)
	if got := fetch(t, bob); got != "" {
		t.Errorf("Fetch says %q of records that are new", got)
	}

	// Bob has nothing of his own: his records become those of the remote.
	remove(t, alice, commits[0], rec(`"r":1`))
	if got := push(t, alice); got != "" {
		t.Errorf("Push says %q to the one who has taken the record out", got)
	}
	if added, err := record.Add(t.Context(), gitIn(bob.Dir), commits[0], "any.json", rec(`"r":1`)); err != nil || added {
		t.Fatalf("Add = %t, %v, want that the commit has the record", added, err)
	}
	want := "1 record is gone here, as it was taken out on origin:\n  " + commits[0] + " " + kept(`"r":1`) + "\n\"git log -p " + record.Ref + "\" shows them in full. To have one all the same, add it again.\n"
	if got := push(t, bob); got != want {
		t.Errorf("Push says %q, want %q", got, want)
	}
	add(t, bob, commits[0], rec(`"r":1`))
	push(t, bob)
	if got := recordsOf(t, bob); !slices.Contains(got, commits[0]+" "+rec(`"r":1`)) {
		t.Errorf("the record that was added again is not in %q", got)
	}

	// Bob has records of his own, on the same commit and on none of these.
	remove(t, alice, commits[0], long)
	for i := range 11 {
		remove(t, alice, commits[1], rec(fmt.Sprintf(`"n":%d`, i)))
	}
	push(t, alice)
	add(t, bob, commits[0], rec(`"by":"bob"`))
	got := fetch(t, bob)
	if !strings.HasPrefix(got, "12 records are gone here, as they were taken out on origin:\n") || !strings.Contains(got, "\n  2 more records\n") {
		t.Errorf("Fetch says %q, want how many records are gone", got)
	}
	if strings.Contains(got, `"by":"bob"`) || strings.Contains(got, long) {
		t.Errorf("Fetch says %q, want no record that is still here, and none in full that is long", got)
	}
	if got := fetch(t, bob); got != "" {
		t.Errorf("Fetch says %q once more", got)
	}
}

// The configuration of the user is for the fetches and pushes of branches.
func TestFetchAndPushGoByNoConfiguration(t *testing.T) {
	remote, clones, commits := shared(t, 2)
	alice, bob := clones[0], clones[1]
	bob.Git("config", "--add", "remote.origin.fetch", "+refs/notes/*:refs/notes/*")
	bob.Git("config", "fetch.prune", "true")
	bob.Git("config", "push.followTags", "true")
	bob.Git("config", "notes.mergeStrategy", "ours")
	bob.Git("tag", "-a", "-m", "mine", "v1")
	add(t, bob, commits[0], rec(`"by":"bob"`))
	fetch(t, bob) // the remote has no records yet
	add(t, alice, commits[0], rec(`"by":"alice"`))
	push(t, alice)
	fetch(t, bob)
	if got := recordsOf(t, bob); len(got) != 2 {
		t.Errorf("after Fetch, the records are %q, want both", got)
	}
	push(t, bob)
	if got := remote.Git("for-each-ref", "--format=%(refname)"); got != "refs/heads/main\n"+record.Ref {
		t.Errorf("the remote has the refs %q", got)
	}
	if got := bob.Git("for-each-ref", "--format=%(refname)", "refs/notes", "refs/tags"); got != record.Ref+"\nrefs/tags/v1" {
		t.Errorf("the clone has the refs %q", got)
	}
}

func TestRiskyRefspecs(t *testing.T) {
	const notes = "refs/notes/*:refs/notes/*"
	for _, test := range []struct {
		name, refspec, prune, want string
	}{
		{name: "none"},
		{name: "forced", refspec: "+" + notes, want: "replaces"},
		{name: "a mirror", refspec: "+refs/*:refs/*", want: "replaces"},
		{name: "git refuses", refspec: notes},
		{name: "pruned", refspec: notes, prune: "true", want: "removes"},
		{name: "kept elsewhere", refspec: "+refs/notes/*:refs/remotes/origin/notes/*"},
		{name: "other notes", refspec: "+refs/notes/commits:refs/notes/commits"},
		{name: "forced, and git fails", refspec: "+" + notes, prune: "sometimes", want: "replaces"},
		{name: "git fails", refspec: notes, prune: "sometimes"},
	} {
		t.Run(test.name, func(t *testing.T) {
			repo := gittest.NewRepo(t)
			repo.Git("remote", "add", "origin", "gone")
			if test.refspec != "" {
				repo.Git("config", "--add", "remote.origin.fetch", test.refspec)
			}
			if test.prune != "" {
				repo.Git("config", "remote.origin.prune", test.prune)
			}
			got, err := record.RiskyRefspecs(t.Context(), gitIn(repo.Dir))
			if err != nil {
				t.Fatal(err)
			}
			if test.want == "" && len(got) != 0 || test.want != "" && (len(got) != 1 || !strings.Contains(got[0], test.want)) {
				t.Errorf("RiskyRefspecs = %q, want %q", got, test.want)
			}
		})
	}
}

func TestPushWarnsOfARecordWhoseCommitTheRemoteLacks(t *testing.T) {
	_, clones, commits := shared(t, 1)
	repo := clones[0]
	add(t, repo, commits[0], rec(`"n":1`))
	if got := push(t, repo); got != "" {
		t.Errorf("Push says %q of a commit that a branch of the remote reaches", got)
	}
	const ref = "refs/strand/snapshots/exp/1"
	commit := repo.Commit("mine")
	repo.Git("update-ref", ref, commit)
	add(t, repo, commit, rec(`"n":2`))
	got := push(t, repo)
	if !strings.Contains(got, commit+" "+ref+"\n") || !strings.Contains(got, "git strand snapshot push origin <ref>\n") {
		t.Errorf("Push says %q, want the commit and how to publish it", got)
	}
	repo.Git("push", "--quiet", "origin", ref)
	add(t, repo, commit, rec(`"n":3`))
	if got := push(t, repo); got != "" {
		t.Errorf("Push says %q of a commit that the remote has", got)
	}
}

// The session that made the snapshot is told as well, if another session of
// the repository was the one to push the records.
func TestPushWarnsUntilTheSnapshotIsPushed(t *testing.T) {
	_, clones, _ := shared(t, 1)
	repo := clones[0]
	const count = 12
	var refs []string
	for i := range count {
		commit := repo.Commit(fmt.Sprintf("tried %d", i))
		repo.Git("reset", "--quiet", "--hard", "HEAD~")
		ref := fmt.Sprintf("refs/strand/snapshots/exp/%d", i)
		repo.Git("update-ref", ref, commit)
		refs = append(refs, ref)
		add(t, repo, commit, rec(fmt.Sprintf(`"n":%d`, i)))
	}
	first := push(t, repo)
	if !strings.Contains(first, "\n  2 more commits\n") {
		t.Errorf("Push says %q, want how many commits it does not name", first)
	}
	if again := push(t, repo); again != first {
		t.Errorf("with nothing to push, Push says %q, want as before %q", again, first)
	}

	// The one that has just got its record is named, whatever its id is: those
	// that others have deleted on the remote may be many.
	for i := range 5 {
		commit := repo.Commit(fmt.Sprintf("new %d", i))
		repo.Git("reset", "--quiet", "--hard", "HEAD~")
		ref := fmt.Sprintf("refs/strand/snapshots/new/%d", i)
		repo.Git("update-ref", ref, commit)
		refs = append(refs, ref)
		add(t, repo, commit, rec(`"new":true`))
		if got := push(t, repo); !strings.Contains(got, ":\n  "+commit+" "+ref+"\n") {
			t.Errorf("Push says %q, want %s first", got, ref)
		}
	}
	repo.Git(slices.Concat([]string{"push", "--quiet", "origin"}, refs)...)
	if got := push(t, repo); got != "" {
		t.Errorf("Push says %q of snapshots that are all pushed", got)
	}
}

// What the push meets is where it goes, and not where a fetch comes from: the
// records of a fork that several people push to are not those of the origin.
func TestPushGoesByWhereItPushes(t *testing.T) {
	remote, clones, commits := shared(t, 2)
	fork := gittest.InitRepo(t)
	fork.Git("config", "core.bare", "true")
	fork.Git("fetch", "--quiet", remote.Dir, "main:refs/heads/main")
	const ref = "refs/strand/snapshots/exp/1"
	for i, repo := range clones {
		repo.Git("config", "remote.origin.pushurl", "file://"+fork.Dir)
		commit := commits[0]
		if i == 0 {
			commit = repo.Commit("tried")
			repo.Git("update-ref", ref, commit)
			repo.Git("push", "--quiet", "origin", ref)
		}
		add(t, repo, commit, rec(fmt.Sprintf(`"n":%d`, i)))
		for range 2 {
			if got := push(t, repo); got != "" {
				t.Errorf("Push of %d says %q", i, got)
			}
		}
	}
	if got, want := len(strings.Fields(fork.Git("notes", "--ref=strand/records", "list"))), 2*2; got != want {
		t.Errorf("the fork has %d words of notes, want %d", got, want)
	}
	if got := remote.Git("for-each-ref", record.Ref); got != "" {
		t.Errorf("the origin has %q", got)
	}
}

// git pushes to each of the URLs, and the fork has what the origin has, or
// less.
func TestPushToTheOriginAndAFork(t *testing.T) {
	remote, clones, commits := shared(t, 2)
	fork := gittest.InitRepo(t)
	fork.Git("config", "core.bare", "true")
	alice, bob := clones[0], clones[1]
	add(t, alice, commits[0], rec(`"n":1`))
	push(t, alice)
	bob.Git("config", "remote.origin.pushurl", "file://"+fork.Dir)
	bob.Git("config", "--add", "remote.origin.pushurl", "file://"+remote.Dir)
	add(t, bob, commits[0], rec(`"n":2`))
	push(t, bob)
	for _, repo := range []gittest.Repo{remote, fork} {
		if got, want := repo.Git("rev-parse", record.Ref), bob.Git("rev-parse", record.Ref); got != want {
			t.Errorf("%s has the records %s, want %s", repo.Dir, got, want)
		}
	}
}

// The filter of a partial clone is that of the origin.
func TestPushOfAPartialCloneElsewhere(t *testing.T) {
	remote, clones, commits := shared(t, 1)
	fork := gittest.InitRepo(t)
	fork.Git("config", "core.bare", "true")
	fork.Git("fetch", "--quiet", remote.Dir, "main:refs/heads/main")
	alice := clones[0]
	alice.Git("config", "remote.origin.pushurl", "file://"+fork.Dir)
	remote.Git("config", "uploadpack.allowFilter", "true")
	partial := gittest.InitRepo(t)
	partial.Git("clone", "--quiet", "--filter=blob:none", "file://"+remote.Dir, "clone")
	partial.Dir = filepath.Join(partial.Dir, "clone")
	partial.Git("config", "remote.origin.pushurl", "file://"+fork.Dir)
	for round := range 3 {
		for i, repo := range []gittest.Repo{alice, partial} {
			add(t, repo, commits[0], rec(fmt.Sprintf(`"round":%d,"by":%d`, round, i)))
			push(t, repo)
		}
	}
	partial.Git("gc", "--quiet", "--prune=now")
	if got, want := len(recordsOf(t, partial)), 6; got != want {
		t.Errorf("%d records are here, want %d", got, want)
	}
}

// A remote can be a URL with a password or a token in it. What is said of it
// goes to the log of a CI, and git leaves that part out of its own messages.
func TestPushAndFetchLeaveOutWhoAURLIsFor(t *testing.T) {
	remote, clones, commits := shared(t, 2)
	alice, bob := clones[0], clones[1]
	const url, shown = "https://me:SECRET@example.invalid/r.git", "https://example.invalid/r.git" //nolint:gosec // G101: the password that is not to be shown
	for _, repo := range clones {
		repo.Git("config", "url.file://"+remote.Dir+".insteadOf", url)
	}
	commit := alice.Commit("tried")
	alice.Git("update-ref", "refs/strand/snapshots/exp/1", commit)
	add(t, alice, commit, rec(`"n":1`))
	add(t, alice, commits[0], rec(`"n":2`))
	var messages bytes.Buffer
	for _, step := range []func() error{
		func() error { return record.Push(t.Context(), gitIn(alice.Dir), url, &messages) },
		func() error { return record.Fetch(t.Context(), gitIn(bob.Dir), url, &messages) },
		func() error { remove(t, alice, commits[0], rec(`"n":2`)); return nil },
		func() error { return record.Push(t.Context(), gitIn(alice.Dir), url, &messages) },
		func() error { return record.Fetch(t.Context(), gitIn(bob.Dir), url, &messages) },
	} {
		if err := step(); err != nil {
			t.Fatal(err)
		}
	}
	// With no remote there: git says so, and the command is in the message.
	err := record.Fetch(t.Context(), gitIn(bob.Dir), "https://me:SECRET@localhost:1/r.git", &messages)
	if err == nil {
		t.Fatal("Fetch from nowhere succeeded")
	}
	got := messages.String() + err.Error()
	for _, want := range []string{"Warning: " + shown + " has no ref", "git strand snapshot push " + shown + " <ref>", "taken out on " + shown + ":"} {
		if !strings.Contains(got, want) {
			t.Errorf("got %q, want %q in it", got, want)
		}
	}
	if strings.Contains(got, "SECRET") {
		t.Errorf("the password is in %q", got)
	}
}

// The remote has the commit, by way of a snapshot that comes after it or of a
// branch. Whether a ref here that it lacks is a snapshot, or a ref that
// another tool keeps for the commit, nothing says: Push does not guess.
func TestPushSaysNothingOfACommitThatTheRemoteReaches(t *testing.T) {
	_, clones, commits := shared(t, 1)
	repo := clones[0]
	below := repo.Commit("first try")
	above := repo.Commit("second try")
	repo.Git("update-ref", "refs/strand/snapshots/exp/1", below)
	repo.Git("update-ref", "refs/strand/snapshots/exp/2", above)
	repo.Git("update-ref", "refs/jj/keep/abc", commits[0])
	repo.Git("push", "--quiet", "origin", "refs/strand/snapshots/exp/2")
	for _, commit := range []string{below, above, commits[0]} {
		add(t, repo, commit, rec(`"n":1`))
	}
	if got := push(t, repo); got != "" {
		t.Errorf("Push says %q", got)
	}
}

// Nothing here tells a snapshot that the user has yet to push from one of
// somebody else that is deleted on the remote. A command to paste would bring
// back the one, or remove the only ref of the other.
func TestPushDoesNotTakeOneSnapshotForAnother(t *testing.T) {
	_, clones, commits := shared(t, 1)
	repo := clones[0]
	const (
		first, second = "refs/strand/snapshots/a/1", "refs/strand/snapshots/b/1"
		publish       = "To publish one of yours: git strand snapshot push origin <ref>\n"
		taken         = "Where the ref is another commit there, make a new one for yours first: git update-ref <new ref> <commit> ''\n"
		remove        = "Remove one only if it is of somebody else, and was deleted or made again there: git strand snapshot remove <ref>\n"
	)
	commit := repo.Commit("tried")
	repo.Git("reset", "--quiet", "--hard", "HEAD~")
	repo.Git("update-ref", first, commit)
	add(t, repo, commit, rec(`"n":1`))
	const warning = "Warning: origin has no ref that reaches these commits, so nobody else can list the records on them:\n  "
	if got, want := push(t, repo), warning+commit+" "+first+"\n"+publish+remove; got != want {
		t.Errorf("Push says %q, want %q", got, want)
	}
	repo.Git("push", "--quiet", "origin", commits[0]+":"+first)
	if got, want := push(t, repo), warning+commit+" "+first+", which is another commit there\n"+publish+taken+remove; got != want {
		t.Errorf("with the ref taken, Push says %q, want %q", got, want)
	}
	// As the message has it. The ref that can be pushed is the one to name.
	repo.Git("update-ref", second, commit, "")
	if got, want := push(t, repo), warning+commit+" "+second+"\n"+publish+remove; got != want {
		t.Errorf("with another ref, Push says %q, want %q", got, want)
	}
	// One that is removed stays quiet, though its records stay.
	repo.Git("update-ref", "-d", first)
	repo.Git("update-ref", "-d", second)
	if got := push(t, repo); got != "" {
		t.Errorf("Push says %q of a snapshot that is removed", got)
	}
}

// A remote that does not answer, and one that takes no push, are failures,
// and the records stay.
func TestPushFails(t *testing.T) {
	remote, clones, commits := shared(t, 1)
	repo := clones[0]
	add(t, repo, commits[0], rec(`"n":1`))
	g := gitIn(repo.Dir)
	for _, name := range []string{"file://" + filepath.Join(remote.Dir, "gone"), "--upload-pack=true", ""} {
		if err := record.Push(t.Context(), g, name, &bytes.Buffer{}); err == nil {
			t.Errorf("Push to %q succeeded", name)
		}
		if err := record.Fetch(t.Context(), g, name, &bytes.Buffer{}); err == nil {
			t.Errorf("Fetch from %q succeeded", name)
		}
	}
	remote.Git("config", "transfer.hideRefs", "refs/notes")
	if err := record.Push(t.Context(), g, "origin", &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "hidden ref") {
		t.Errorf("Push = %v, want what the remote says", err)
	}
	if got := recordsOf(t, repo); len(got) != 1 {
		t.Errorf("the records are %q, want the one as before", got)
	}
}

// The notes of the two sides are at different depths, and files that are no
// notes are among them.
func TestFetchMergesManyNotes(t *testing.T) {
	remote, clones, _ := shared(t, 2)
	alice, bob := clones[0], clones[1]
	commits := manyCommits(t, alice, 300)
	alice.Git("push", "--quiet", "origin", commits[0]+":refs/heads/many")
	bob.Git("fetch", "--quiet", "origin")
	flat, deep := make(map[string]string), make(map[string]string)
	for i, commit := range commits {
		if i < 200 {
			flat[commit] = kept(fmt.Sprintf(`"alice":%d`, i))
		}
		if i >= 100 {
			deep[in(commit)] = kept(fmt.Sprintf(`"bob":%d`, i))
		}
	}
	notesTree(t, alice, flat, "M 100644 inline README\ndata 2\na\n", "M 100644 inline \"a\\nb\"\ndata 2\na\n")
	notesTree(t, bob, deep, "M 100644 inline README\ndata 2\nb\n", "M 100644 inline dir/bob file\ndata 2\nb\n")
	push(t, alice)
	push(t, bob)
	fetch(t, alice)
	if a, b := alice.Git("rev-parse", record.Ref), bob.Git("rev-parse", record.Ref); a != b || a != remote.Git("rev-parse", record.Ref) {
		t.Errorf("the notes are at %s and %s, want one commit everywhere", a, b)
	}
	for i, commit := range commits {
		var want []string
		if i < 200 {
			want = append(want, kept(fmt.Sprintf(`"alice":%d`, i)))
		}
		if i >= 100 {
			want = append(want, kept(fmt.Sprintf(`"bob":%d`, i)))
		}
		if i%50 != 0 && i != 299 {
			continue // git takes a while for each
		}
		if got := bob.Git("notes", "--ref=strand/records", "show", commit); got != strings.Join(want, "\n") {
			t.Errorf("git shows %q for commit %d, want %q", got, i, want)
		}
	}
	if out, messages, err := list(t, bob); err != nil || messages != "" || strings.Count(out, "\n") != 400 {
		t.Errorf("List: %v, with messages %q and %d records, want 400", err, messages, strings.Count(out, "\n"))
	}
	for path, want := range map[string]string{"README": "b", "dir/bob file": "b", "a\nb": "a"} {
		if got := bob.Git("cat-file", "blob", record.Ref+":"+path); got != want {
			t.Errorf("%q has %q, want %q", path, got, want)
		}
	}
}

// A clone that has a part of the history, or of the files, loses no record.
func TestFetchInAPartOfAClone(t *testing.T) {
	remote, clones, commits := shared(t, 1)
	alice := clones[0]
	remote.Git("config", "uploadpack.allowFilter", "true")
	for i := range 3 {
		add(t, alice, commits[1], rec(fmt.Sprintf(`"alice":%d`, i)))
	}
	push(t, alice)
	for name, options := range map[string][]string{"shallow": {"--depth=1"}, "partial": {"--filter=blob:none"}, "treeless": {"--filter=tree:0"}} {
		t.Run(name, func(t *testing.T) {
			repo := gittest.InitRepo(t)
			repo.Git(slices.Concat([]string{"clone", "--quiet"}, options, []string{"file://" + remote.Dir, "clone"})...)
			repo.Dir = filepath.Join(repo.Dir, "clone")
			add(t, repo, commits[1], rec(fmt.Sprintf(`"by":"%s"`, name)))
			fetch(t, repo)
			remove(t, repo, commits[1], rec(`"alice":0`))
			push(t, repo)
			got := strings.Join(recordsOf(t, repo), "\n")
			if strings.Contains(got, `"alice":0`) || !strings.Contains(got, `"alice":1`) || !strings.Contains(got, name) {
				t.Errorf("the records are\n%s", got)
			}
			add(t, repo, commits[1], rec(`"alice":0`))
			push(t, repo)
		})
	}
	fetch(t, alice)
	if got := recordsOf(t, alice); len(got) != 6 {
		t.Errorf("the records are %q, want six", got)
	}
}

// The notes are read, so a partial clone gets them all in the one fetch: git
// would start another one for each, and Fetch reads what it replaces as well.
func TestFetchGetsTheNotesOfAPartialCloneAtOnce(t *testing.T) {
	remote, clones, commits := shared(t, 1)
	alice := clones[0]
	remote.Git("config", "uploadpack.allowFilter", "true")
	partial := gittest.InitRepo(t)
	partial.Git("clone", "--quiet", "--filter=blob:none", "file://"+remote.Dir, "clone")
	partial.Dir = filepath.Join(partial.Dir, "clone")
	for round := range 3 {
		for i, commit := range commits {
			add(t, alice, commit, rec(fmt.Sprintf(`"round":%d,"n":%d`, round, i)))
		}
		push(t, alice)
		if err := record.Fetch(t.Context(), gitIn(partial.Dir).WithoutLazyFetch(), "origin", &bytes.Buffer{}); err != nil {
			t.Fatalf("round %d: Fetch: %v", round, err)
		}
	}
	if got, want := len(recordsOf(t, partial)), 3*len(commits); got != want {
		t.Errorf("%d records are here, want %d", got, want)
	}
	if got := partial.Git("config", "remote.origin.partialclonefilter"); got != "blob:none" {
		t.Errorf("the filter of the clone is %q", got)
	}
}

// Somebody merges with "git notes", somebody puts the records of the remote
// back to where they were, and somebody deletes them there: the records that a
// clone has are pushed again.
func TestPushBringsBackWhatTheRemoteHasLost(t *testing.T) {
	remote, clones, commits := shared(t, 2)
	alice, bob := clones[0], clones[1]
	add(t, alice, commits[0], rec(`"n":1`))
	push(t, alice)
	first := remote.Git("rev-parse", record.Ref)
	add(t, bob, commits[0], rec(`"n":2`))
	bob.Git("fetch", "--quiet", "origin", record.Ref)
	bob.Git("notes", "--ref=strand/records", "merge", "--quiet", "-s", "cat_sort_uniq", "FETCH_HEAD")
	bob.Git("push", "--quiet", "origin", record.Ref)
	add(t, alice, commits[0], rec(`"n":3`))
	// In this order: Alice gets the record of Bob with the first push. She has
	// nothing to bring back if the remote loses it before that.
	for _, change := range []struct {
		name string
		args []string
	}{
		{"nothing", []string{"rev-parse", "HEAD"}},
		{"reset", []string{"update-ref", record.Ref, first}},
		{"deleted", []string{"update-ref", "-d", record.Ref}},
	} {
		remote.Git(change.args...)
		push(t, alice)
		if got, want := remote.Git("notes", "--ref=strand/records", "show", commits[0]), kept(`"n":1`)+"\n"+kept(`"n":2`)+"\n"+kept(`"n":3`); got != want {
			t.Errorf("%s: the remote has\n%s\nwant\n%s", change.name, got, want)
		}
	}
}
