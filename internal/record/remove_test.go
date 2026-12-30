package record_test

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/kencyke/git-strand/internal/record"
	"github.com/kencyke/git-strand/internal/testutil/gittest"
)

// idWith returns the id of the record text with the schema at path.
func idWith(t *testing.T, path, text string) string {
	t.Helper()
	id, err := record.ID(path, text)
	if err != nil {
		t.Fatalf("ID(%s, %s): %v", path, text, err)
	}
	return id
}

// remove takes the record text, with the schema any.json, out of the records
// of a commit of repo, by its id.
func remove(t *testing.T, repo gittest.Repo, commitish, text string) {
	t.Helper()
	if err := record.Remove(t.Context(), gitIn(repo.Dir), commitish, idWith(t, "any.json", text)); err != nil {
		t.Fatalf("Remove(%s, %s): %v", commitish, text, err)
	}
}

// recordsOf returns the lines that List prints for repo without the refs,
// sorted.
func recordsOf(t *testing.T, repo gittest.Repo) []string {
	t.Helper()
	out, messages, err := list(t, repo)
	if err != nil || messages != "" {
		t.Fatalf("List: %v, with messages %q", err, messages)
	}
	var lines []string
	for line := range strings.Lines(out) {
		commit, _, _ := strings.Cut(strings.TrimPrefix(line, `{"commit":"`), `"`)
		_, rest, _ := strings.Cut(line, `"record":`)
		lines = append(lines, commit+" "+strings.TrimSuffix(rest, "}\n"))
	}
	slices.Sort(lines)
	return lines
}

func TestRemoveTakesOutOneRecord(t *testing.T) {
	repo := recorded(t)
	commit := repo.Commit("first")
	other := repo.Commit("second")
	repo.WriteFile("other.json", anySchema)
	add(t, repo, commit, rec(`"n":1`))
	add(t, repo, commit, rec(`"n":2`))
	add(t, repo, other, rec(`"n":1`))
	before := repo.Git("rev-parse", record.Ref)
	g := gitIn(repo.Dir)
	one := idWith(t, "any.json", rec(`"n":1`))
	for _, test := range []struct{ commit, id string }{
		{commit, idWith(t, "any.json", rec(`"n":3`))},
		// The same number, written in another way, is another record.
		{commit, idWith(t, "any.json", rec(`"n":1.0`))},
		{commit, idWith(t, "other.json", rec(`"n":1`))},
		{"nope", one},
		{strings.Repeat("1", 40), one},
		// Not as an id is written.
		{commit, one[:12]},
		{commit, strings.ToUpper(one)},
		{commit, one + "0"},
		{commit, rec(`"n":1`)},
		{commit, ""},
	} {
		if err := record.Remove(t.Context(), g, test.commit, test.id); err == nil {
			t.Errorf("Remove(%+v) succeeded", test)
		}
	}
	if got := repo.Git("rev-parse", record.Ref); got != before {
		t.Errorf("a failed Remove has written %s", record.Ref)
	}
	if err, want := record.Remove(t.Context(), g, commit, idWith(t, "any.json", rec(`"n":3`))), "commit "+commit+" has no record "+idWith(t, "any.json", rec(`"n":3`)); err == nil || err.Error() != want {
		t.Errorf("Remove of a record that is not there: %v, want %q", err, want)
	}
	remove(t, repo, commit, "{ \"n\" : 1 }\n")
	if got := repo.Git("notes", "--ref=strand/records", "show", commit); got != kept(`"n":2`) {
		t.Errorf("the note is %q", got)
	}
	// With the last record, the note goes, and the last note of all as well.
	remove(t, repo, commit, rec(`"n":2`))
	remove(t, repo, other, rec(`"n":1`))
	if got := repo.Git("notes", "--ref=strand/records", "list"); got != "" {
		t.Errorf("there are the notes %q", got)
	}
}

// The id is the SHA-256 of the line of the note, with its newline, which is
// what "sha256sum" prints for the line. Add, List and Remove have the same.
func TestTheIDOfARecordIsTheSHA256OfItsLine(t *testing.T) {
	repo := recorded(t)
	commit := repo.Commit("first")
	text := "{ \"lr\": 3e-4, \"by\": \"caf\\u00e9 a\\/b\" }"
	const line = `{"schema":"any.json","record":{"lr":3e-4,"by":"caf\u00e9 a\/b"}}`
	add(t, repo, commit, text)
	if got := repo.Git("notes", "--ref=strand/records", "show", commit); got != line {
		t.Fatalf("the note is %q, want %q", got, line)
	}
	sum := sha256.Sum256([]byte(line + "\n"))
	want := hex.EncodeToString(sum[:])
	if got := idWith(t, "any.json", text); got != want {
		t.Errorf("ID = %s, want %s", got, want)
	}
	out, _, err := list(t, repo)
	if err != nil || !strings.Contains(out, `"id":"`+want+`"`) {
		t.Errorf("List prints %q, %v, want the id %s", out, err, want)
	}
	// As a program that reads JSON hands it on, where it would write the
	// record itself in another way.
	if err := record.Remove(t.Context(), gitIn(repo.Dir), commit, want); err != nil {
		t.Fatal(err)
	}
	if got := repo.Git("notes", "--ref=strand/records", "list"); got != "" {
		t.Errorf("there are the notes %q", got)
	}
	for _, id := range []string{"", want[:63], want + "0", strings.ToUpper(want), strings.Repeat("g", 64)} {
		if err := record.CheckID(id); err == nil {
			t.Errorf("CheckID(%q) = nil", id)
		}
	}
	if err := record.CheckID(want); err != nil {
		t.Errorf("CheckID(%q) = %v", want, err)
	}
}

// What List prints for a line that was written by hand goes as well, and
// with it every line that is the same record.
func TestRemoveTakesOutARecordOfACommitThatIsGone(t *testing.T) {
	repo := recorded(t)
	repo.Commit("first")
	gone := strings.Repeat("ab", 20)
	notesTree(t, repo, map[string]string{gone: `{"record": {"n": 1}, "schema": "any.json"}` + "\n" + kept(`"n":2`) + "\n" + kept(`"n":1`)})
	remove(t, repo, strings.ToUpper(gone), rec(`"n":1`))
	if got := repo.Git("cat-file", "blob", record.Ref+":"+gone); got != kept(`"n":2`) {
		t.Errorf("the note is %q", got)
	}
}

// List prints no id for the records of a commit that is gone, and none for a
// line that is no record. "sha256sum" prints one for every line of the note,
// and that takes the line out.
func TestRemoveTakesOutALineByTheIDOfTheLineAsItIs(t *testing.T) {
	repo := recorded(t)
	repo.Commit("first")
	gone := strings.Repeat("ab", 20)
	const byHand, noRecord = `{"schema": "any.json", "record": {"lr": 3e-4}}`, "loss 0.12"
	notesTree(t, repo, map[string]string{gone: byHand + "\n" + kept(`"n":2`) + "\n" + noRecord + "\n" + noRecord})
	g := gitIn(repo.Dir)

	// The line as Add would write it is another text, and has another id.
	if idOf(byHand) == idWith(t, "any.json", rec(`"lr":3e-4`)) {
		t.Fatal("the line by hand has the id of the record")
	}
	if err := record.Remove(t.Context(), g, gone, idOf(byHand)); err != nil {
		t.Fatal(err)
	}
	if got, want := repo.Git("cat-file", "blob", record.Ref+":"+gone), kept(`"n":2`)+"\n"+noRecord+"\n"+noRecord; got != want {
		t.Errorf("the note is %q, want %q", got, want)
	}
	// Each line that is the same text.
	if err := record.Remove(t.Context(), g, gone, idOf(noRecord)); err != nil {
		t.Fatal(err)
	}
	if got := repo.Git("cat-file", "blob", record.Ref+":"+gone); got != kept(`"n":2`) {
		t.Errorf("the note is %q", got)
	}
	// A part of a line is no line.
	if err := record.Remove(t.Context(), g, gone, idOf(`{"n":2}`)); err == nil {
		t.Error("Remove by the id of the record without its schema succeeded")
	}
}

// "git notes append" puts an empty line before what it adds, and a commit
// without records has no line. The id of an empty line takes nothing out: it
// would succeed for every commit, and make the ref where there is none.
func TestRemoveTakesOutNoEmptyLine(t *testing.T) {
	repo := recorded(t)
	commit := repo.Commit("first")
	g := gitIn(repo.Dir)
	for _, empty := range []string{"", " ", "\t"} {
		if err := record.Remove(t.Context(), g, commit, idOf(empty)); err == nil {
			t.Errorf("Remove of the empty line %q succeeded for a commit without records", empty)
		}
	}
	if got := repo.Git("for-each-ref", "refs/notes"); got != "" {
		t.Fatalf("Remove has made %q", got)
	}
	add(t, repo, commit, rec(`"n":1`))
	repo.Git("notes", "--ref=strand/records", "append", "-m", "loss 0.12", commit)
	before := repo.Git("rev-parse", record.Ref)
	if err := record.Remove(t.Context(), g, commit, idOf("")); err == nil {
		t.Error("Remove of the empty line succeeded")
	}
	if got := repo.Git("rev-parse", record.Ref); got != before {
		t.Errorf("a failed Remove has written %s", record.Ref)
	}
}

// List names each line that it leaves out with the id that takes it out, also
// the last line of a note that has no newline at its end, for which "sed -n
// Np | sha256sum" prints another one.
func TestRemoveTakesOutWhatListNames(t *testing.T) {
	repo := recorded(t)
	commit := repo.Commit("first")
	blob, err := gitIn(repo.Dir).WithStdin(strings.NewReader(kept(`"n":1`)+"\n"+stored("gone.json", rec(""))+"\nby hand")).Output(t.Context(), "hash-object", "-w", "--stdin")
	if err != nil {
		t.Fatal(err)
	}
	repo.Git("notes", "--ref=strand/records", "add", "-C", blob, commit)

	out, messages, err := listOf(t, repo, commit)
	if invalid, ok := errors.AsType[*record.InvalidError](err); !ok || invalid.Lines != 2 || out != printed(repo, commit, kept(`"n":1`)) {
		t.Fatalf("List printed %q, with error %v; want the one record and two lines that are none", out, err)
	}
	for line := range strings.Lines(messages) {
		_, rest, _ := strings.Cut(line, " (")
		id, _, _ := strings.Cut(strings.TrimPrefix(strings.TrimPrefix(rest, "record "), "line "), ")")
		if err := record.Remove(t.Context(), gitIn(repo.Dir), commit, id); err != nil {
			t.Errorf("Remove of what List names as %q: %v", line, err)
		}
	}
	if out, messages, err := listOf(t, repo, commit); err != nil || messages != "" || out != printed(repo, commit, kept(`"n":1`)) {
		t.Errorf("List then printed %q and %q, with error %v", out, messages, err)
	}
}

func TestAddAndRemoveAtOnceLoseNoRecord(t *testing.T) {
	repo := recorded(t)
	commit := repo.Commit("first")
	const writers = 10
	for i := range writers {
		add(t, repo, commit, rec(fmt.Sprintf(`"old":%d`, i)))
	}
	var wg sync.WaitGroup
	errs := make([]error, 2*writers)
	for i := range writers {
		id := idWith(t, "any.json", rec(fmt.Sprintf(`"old":%d`, i)))
		wg.Go(func() {
			errs[i] = record.Remove(t.Context(), gitIn(repo.Dir), commit, id)
		})
		wg.Go(func() {
			_, errs[writers+i] = record.Add(t.Context(), gitIn(repo.Dir), commit, "any.json", rec(fmt.Sprintf(`"new":%d`, i)))
		})
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		t.Fatal(err)
	}
	got := recordsOf(t, repo)
	if len(got) != writers || strings.Contains(strings.Join(got, " "), "old") {
		t.Errorf("the records are %q, want the %d new ones", got, writers)
	}
}
