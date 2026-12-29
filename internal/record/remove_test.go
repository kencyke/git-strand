package record_test

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/kencyke/git-strand/internal/record"
	"github.com/kencyke/git-strand/internal/testutil/gittest"
)

func remove(t *testing.T, repo gittest.Repo, commitish, text string) {
	t.Helper()
	if err := record.Remove(t.Context(), gitIn(repo.Dir), commitish, "any.json", text); err != nil {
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
	for _, test := range []struct{ commit, schema, text string }{
		{commit, "any.json", rec(`"n":3`)},
		{commit, "any.json", rec(`"n":1.0`)},
		{commit, "other.json", rec(`"n":1`)},
		{"nope", "any.json", rec(`"n":1`)},
		{strings.Repeat("1", 40), "any.json", rec(`"n":1`)},
	} {
		if err := record.Remove(t.Context(), g, test.commit, test.schema, test.text); err == nil {
			t.Errorf("Remove(%+v) succeeded", test)
		}
	}
	if got := repo.Git("rev-parse", record.Ref); got != before {
		t.Errorf("a failed Remove has written %s", record.Ref)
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

// What List prints for a line that was written by hand goes as well.
func TestRemoveTakesOutARecordOfACommitThatIsGone(t *testing.T) {
	repo := recorded(t)
	repo.Commit("first")
	gone := strings.Repeat("ab", 20)
	notesTree(t, repo, map[string]string{gone: `{"record": {"n": 1}, "schema": "any.json"}` + "\n" + kept(`"n":2`)})
	remove(t, repo, strings.ToUpper(gone), rec(`"n":1`))
	if got := repo.Git("cat-file", "blob", record.Ref+":"+gone); got != kept(`"n":2`) {
		t.Errorf("the note is %q", got)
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
		wg.Go(func() {
			errs[i] = record.Remove(t.Context(), gitIn(repo.Dir), commit, "any.json", rec(fmt.Sprintf(`"old":%d`, i)))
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
