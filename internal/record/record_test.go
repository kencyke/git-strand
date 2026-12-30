package record_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"unicode"

	"github.com/kencyke/git-strand/internal/git"
	"github.com/kencyke/git-strand/internal/proc"
	"github.com/kencyke/git-strand/internal/record"
	"github.com/kencyke/git-strand/internal/snapshot"
	"github.com/kencyke/git-strand/internal/testutil/gittest"
)

// gitIn is the Git of a command that the user runs in dir.
func gitIn(dir string) git.Git {
	return git.New(proc.Runner{}).In(dir)
}

// anySchema is a schema that takes every record.
const anySchema = `{"$schema":"https://json-schema.org/draft/2020-12/schema"}`

// recorded returns a repository whose commits have the schema any.json: a
// record has to name a file of its commit.
func recorded(t *testing.T) gittest.Repo {
	t.Helper()
	repo := gittest.NewRepo(t)
	repo.WriteFile("any.json", anySchema)
	return repo
}

// rec returns the record that has rest between its braces.
func rec(rest string) string {
	return "{" + rest + "}"
}

// stored returns the line of a note that has the record text with the schema at path.
func stored(path, text string) string {
	return fmt.Sprintf(`{"schema":"%s","record":%s}`, strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(path), text)
}

// kept returns the line of a note that has rec(rest) with the schema
// any.json, as add writes it.
func kept(rest string) string {
	return stored("any.json", rec(rest))
}

// printed returns what List prints for line, a line of the note of commit,
// with the refs of repo that are this commit.
func printed(repo gittest.Repo, commit, line string) string {
	refs := "[]"
	if names := repo.Git("for-each-ref", "--format=%(refname)", "--points-at="+commit); names != "" {
		refs = `["` + strings.ReplaceAll(names, "\n", `","`) + `"]`
	}
	return fmt.Sprintf("{\"commit\":\"%s\",\"id\":\"%s\",\"refs\":%s,%s\n", commit, idOf(line), refs, strings.TrimPrefix(line, "{"))
}

// idOf returns the id of the record that line, a line of a note, is: what
// "sha256sum" prints for the line.
func idOf(line string) string {
	sum := sha256.Sum256([]byte(line + "\n"))
	return hex.EncodeToString(sum[:])
}

// add adds a record to the records of a commit of repo, with the schema
// any.json.
func add(t *testing.T, repo gittest.Repo, commitish, text string) {
	t.Helper()
	addWith(t, repo, commitish, "any.json", text)
}

// addWith adds a record to the records of a commit of repo, with the schema
// at path.
func addWith(t *testing.T, repo gittest.Repo, commitish, path, text string) {
	t.Helper()
	if _, err := record.Add(t.Context(), gitIn(repo.Dir), commitish, path, text); err != nil {
		t.Fatalf("Add(%s, %s, %s): %v", commitish, path, text, err)
	}
}

// list returns what List prints for repo, what it tells the user, and its error.
func list(t *testing.T, repo gittest.Repo) (out, messages string, err error) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	err = record.List(t.Context(), gitIn(repo.Dir), &stdout, &stderr)
	return stdout.String(), stderr.String(), err
}

// listOf returns what ListOf prints for the commits of repo that commitishes
// name.
func listOf(t *testing.T, repo gittest.Repo, commitishes ...string) (out, messages string, err error) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	err = record.ListOf(t.Context(), gitIn(repo.Dir), commitishes, &stdout, &stderr)
	return stdout.String(), stderr.String(), err
}

func TestCheckReturnsTheRecordOnOneLine(t *testing.T) {
	tests := []struct{ name, text, want string }{
		{name: "nothing in it", text: `{}`, want: `{}`},
		{name: "whitespace between the tokens", text: "{\n  \"metrics\": { \"loss\": 0.12 },\n  \"seed\": 1\n}\n", want: `{"metrics":{"loss":0.12},"seed":1}`},
		// No name means anything here: the schema is no part of the record.
		{name: "any value under any name", text: `{"metrics":["low",null,1e999],"tags":"result","description":{},"ok":true,"status":null}`, want: `{"metrics":["low",null,1e999],"tags":"result","description":{},"ok":true,"status":null}`},
		{name: "the names of a line and of a schema", text: `{"$schema":"https://example.com/s.json","schema":1,"record":[]}`, want: `{"$schema":"https://example.com/s.json","schema":1,"record":[]}`},
		{name: "numbers and strings as they are written", text: `{"metrics":{"loss":0.10},"note":"\u00e9 a b"}`, want: `{"metrics":{"loss":0.10},"note":"\u00e9 a b"}`},
		{name: "a newline in a string", text: `{"description":"a\nb"}`, want: `{"description":"a\nb"}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := record.Check(tt.text)
			if err != nil {
				t.Fatalf("Check(%s): %v", tt.text, err)
			}
			if got != tt.want {
				t.Errorf("Check(%s) = %s, want %s", tt.text, got, tt.want)
			}
			if strings.Contains(got, "\n") {
				t.Errorf("Check(%s) = %q, which is more than one line", tt.text, got)
			}
			if again, err := record.Check(got); err != nil || again != got {
				t.Errorf("Check(%s) = %s, %v, want the record that it was given", got, again, err)
			}
		})
	}
}

func TestCheckRefusesWhatIsNoRecord(t *testing.T) {
	tests := []struct{ name, text, want string }{
		{name: "no JSON", text: `loss 0.12`, want: "not one JSON value"},
		{name: "empty", text: ``, want: "not one JSON value"},
		{name: "two values", text: `{"a":1} {"b":2}`, want: "not one JSON value"},
		{name: "NaN", text: `{"metrics":{"loss":NaN}}`, want: "not one JSON value"},
		{name: "a name twice", text: `{"seed":1,"seed":2}`, want: "duplicate"},
		{name: "an array", text: `[{"metrics":{}}]`, want: "a record is a JSON object, and this is an array"},
		{name: "a string", text: `"loss"`, want: "a record is a JSON object, and this is a string"},
		{name: "null", text: `null`, want: "a record is a JSON object, and this is null"},
		{name: "a name twice further in", text: `{"metrics":{"loss":1,"loss":2}}`, want: "duplicate"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := record.Check(tt.text)
			if err == nil {
				t.Fatalf("Check(%s) = %s, want an error", tt.text, got)
			}
			if !strings.Contains(err.Error(), tt.want) {
				t.Errorf("Check(%s): %v, want an error with %q", tt.text, err, tt.want)
			}
		})
	}
}

func TestAddPutsEachRecordOnALineOfTheNoteOfItsCommit(t *testing.T) {
	repo := recorded(t)
	first := repo.Commit("first")
	second := repo.Commit("second")

	add(t, repo, "HEAD", `{ "metrics": {"loss": 0.2} }`)
	add(t, repo, second, rec(`"metrics":{"loss":0.1},"seed":2`))
	add(t, repo, "HEAD^", rec(`"baseline":true`))

	if got, want := repo.Git("notes", "--ref=strand/records", "show", second), kept(`"metrics":{"loss":0.2}`)+"\n"+kept(`"metrics":{"loss":0.1},"seed":2`); got != want {
		t.Errorf("the note of the second commit is %q, want %q", got, want)
	}
	if got, want := repo.Git("notes", "--ref=strand/records", "show", first), kept(`"baseline":true`); got != want {
		t.Errorf("the note of the first commit is %q, want %q", got, want)
	}
	// One commit of the notes for each record, by the one who added it.
	if got := repo.Git("log", "--format=%an: %s", record.Ref); got != strings.TrimSuffix(strings.Repeat("Test Author: Notes added by 'git strand record add'\n", 3), "\n") {
		t.Errorf("the history of the notes is %q", got)
	}
}

// The records of a commit are a set, as "git notes merge -s cat_sort_uniq" has
// them. With a second line for a record that is added again, how many lines
// a record has would depend on which repository pushed first.
func TestAddAddsNoRecordThatTheCommitHas(t *testing.T) {
	repo := recorded(t)
	repo.WriteFile("other.json", anySchema)
	first := repo.Commit("first")
	second := repo.Commit("second")
	add(t, repo, second, rec(`"seed":1,"loss":0.1`))
	add(t, repo, second, rec(`"seed":2`))
	// A line that "git notes" wrote is one as well.
	repo.Git("notes", "--ref=strand/records", "append", "-m", kept(`"by":"hand"`), second)
	tip := repo.Git("rev-parse", record.Ref)
	note := repo.Git("notes", "--ref=strand/records", "show", second)

	// However it is spaced: a record is stored without the whitespace.
	for _, text := range []string{rec(`"seed":1,"loss":0.1`), `{ "seed": 1, "loss": 0.1 }`, rec(`"seed":2`), rec(`"by":"hand"`)} {
		if added, err := record.Add(t.Context(), gitIn(repo.Dir), "HEAD", "any.json", text); added || err != nil {
			t.Errorf("Add(%s) = %t, %v, want false and no error: the commit has the record", text, added, err)
		}
	}
	if got := repo.Git("rev-parse", record.Ref); got != tip {
		t.Errorf("%s is at %s, want it left at %s", record.Ref, got, tip)
	}

	// Another record is one whose text is another one, or its schema, or its commit.
	for _, tt := range []struct{ commitish, path, text string }{
		{commitish: second, path: "any.json", text: rec(`"loss":0.1,"seed":1`)},
		{commitish: second, path: "any.json", text: rec(`"seed":1,"loss":0.10`)},
		{commitish: second, path: "other.json", text: rec(`"seed":1,"loss":0.1`)},
		{commitish: first, path: "any.json", text: rec(`"seed":1,"loss":0.1`)},
	} {
		if added, err := record.Add(t.Context(), gitIn(repo.Dir), tt.commitish, tt.path, tt.text); !added || err != nil {
			t.Errorf("Add(%s, %s, %s) = %t, %v, want true and no error", tt.commitish, tt.path, tt.text, added, err)
		}
	}
	want := note + "\n" + kept(`"loss":0.1,"seed":1`) + "\n" + kept(`"seed":1,"loss":0.10`) + "\n" + stored("other.json", rec(`"seed":1,"loss":0.1`))
	if got := repo.Git("notes", "--ref=strand/records", "show", second); got != want {
		t.Errorf("the note of the second commit is %q, want %q", got, want)
	}
	if got, want := repo.Git("notes", "--ref=strand/records", "show", first), kept(`"seed":1,"loss":0.1`); got != want {
		t.Errorf("the note of the first commit is %q, want %q", got, want)
	}
}

// git takes the name of a ref as one below refs/heads as well. The commits of
// such a branch are no notes, and the records do not go on top of them.
func TestABranchNamedAsTheRefHasNoRecords(t *testing.T) {
	repo := recorded(t)
	base := repo.Commit("base")
	repo.Git("update-ref", "refs/heads/"+record.Ref, base)

	if out, messages, err := list(t, repo); out != "" || messages != "" || err != nil {
		t.Errorf("List printed %q and said %q, %v, want nothing: there are no records", out, messages, err)
	}
	add(t, repo, base, rec(`"seed":1`))

	if got := repo.Git("for-each-ref", "--format=%(parent)%(refname)", record.Ref); got != record.Ref {
		t.Errorf("the commit of the records has the parents and the name %q, want no parent and %s", got, record.Ref)
	}
	if got := repo.Git("ls-tree", "-r", "--name-only", "refs/notes/strand/records^{tree}"); got != base {
		t.Errorf("the records have the files %q, want the note of %s alone", got, base)
	}
	if out, _, err := list(t, repo); out != printed(repo, base, kept(`"seed":1`)) || err != nil {
		t.Errorf("List printed %q, %v, want the record", out, err)
	}
}

func TestAddGoesOnWhereGitNotesHasWritten(t *testing.T) {
	repo := recorded(t)
	commit := repo.Commit("first")
	// git puts an empty line before what it appends, and none at the end of
	// a note that it is given without one.
	repo.Git("notes", "--ref=strand/records", "add", "-m", kept(`"by":"git"`), commit)
	repo.Git("notes", "--ref=strand/records", "append", "-m", kept(`"by":"git again"`), commit)

	add(t, repo, commit, rec(`"by":"add"`))
	repo.Git("notes", "--ref=strand/records", "append", "-m", kept(`"by":"git at last"`), commit)

	out, messages, err := list(t, repo)
	if err != nil || messages != "" {
		t.Fatalf("List: %v, with messages %q", err, messages)
	}
	var want strings.Builder
	for _, by := range []string{"git", "git again", "add", "git at last"} {
		want.WriteString(printed(repo, commit, kept(fmt.Sprintf(`"by":"%s"`, by))))
	}
	if out != want.String() {
		t.Errorf("List printed\n%swant\n%s", out, want.String())
	}
}

// manyCommits makes count commits that have the schema any.json, on a branch
// of their own, and returns them. Their ids are the same in every run.
func manyCommits(t *testing.T, repo gittest.Repo, count int) []string {
	t.Helper()
	var stream strings.Builder
	for i := range count {
		fmt.Fprintf(&stream, "commit refs/heads/many\ncommitter T <t@example.com> %d +0000\ndata 1\nc\nM 100644 inline any.json\ndata %d\n%s\n", 1700000000+i, len(anySchema), anySchema)
	}
	if _, err := gitIn(repo.Dir).WithStdin(strings.NewReader(stream.String())).Output(t.Context(), "fast-import", "--quiet"); err != nil {
		t.Fatal(err)
	}
	return strings.Fields(repo.Git("rev-list", "many"))
}

// notesTree makes the notes a commit with the files of paths, each with its
// record and a newline: a tree as another program than git can leave it. more
// are commands of fast-import for what else the tree has.
func notesTree(t *testing.T, repo gittest.Repo, paths map[string]string, more ...string) {
	t.Helper()
	var stream strings.Builder
	fmt.Fprintf(&stream, "commit %s\ncommitter T <t@example.com> 1700000000 +0000\ndata 1\nn\n", record.Ref)
	for path, text := range paths {
		fmt.Fprintf(&stream, "M 100644 inline %s\ndata %d\n%s\n\n", path, len(text)+1, text)
	}
	for _, command := range more {
		stream.WriteString(command + "\n")
	}
	if _, err := gitIn(repo.Dir).WithStdin(strings.NewReader(stream.String())).Output(t.Context(), "fast-import", "--quiet"); err != nil {
		t.Fatal(err)
	}
}

// notePaths returns the files of the notes tree that are the note of object.
func notePaths(repo gittest.Repo, object string) []string {
	var paths []string
	for path := range strings.SplitSeq(repo.Git("ls-tree", "-r", "--name-only", record.Ref), "\n") {
		if strings.EqualFold(strings.ReplaceAll(path, "/", ""), object) {
			paths = append(paths, path)
		}
	}
	return paths
}

// git has the notes in directories by the start of the id once they are many:
// from about 80 of them, by how the ids are spread. Add has a new one there
// from 256, by their number. A note is found wherever either has put it.
func TestAddAndListFindANoteAmongMany(t *testing.T) {
	for _, count := range []int{100, 300} {
		t.Run(fmt.Sprint(count), func(t *testing.T) {
			repo := recorded(t)
			repo.Commit("first")
			commits := manyCommits(t, repo, count)
			for _, commit := range commits[1:] {
				repo.Git("notes", "--ref=strand/records", "add", "-m", kept(`"n":1`), commit)
			}
			if paths := repo.Git("ls-tree", "-r", "--name-only", record.Ref); !strings.Contains(paths, "/") {
				t.Fatalf("git has %d notes in no directories; the test needs more of them", len(commits)-1)
			}

			add(t, repo, commits[0], rec(`"n":2`))
			add(t, repo, commits[1], rec(`"n":3`))
			add(t, repo, commits[1], rec(`"n":4`))

			if paths := notePaths(repo, commits[1]); len(paths) != 1 {
				t.Errorf("the commit has the notes %q, want one", paths)
			}
			if got, want := repo.Git("notes", "--ref=strand/records", "show", commits[1]), kept(`"n":1`)+"\n"+kept(`"n":3`)+"\n"+kept(`"n":4`); got != want {
				t.Errorf("the note that was there is %q, want %q", got, want)
			}
			// git writes all notes anew, and has each record once.
			repo.Git("notes", "--ref=strand/records", "append", "-m", kept(`"n":5`), commits[2])
			out, messages, err := list(t, repo)
			if err != nil || messages != "" {
				t.Fatalf("List: %v, with messages %q", err, messages)
			}
			if got, want := strings.Count(out, "\n"), len(commits)+3; got != want {
				t.Errorf("List printed %d records, want %d", got, want)
			}
			for n := 1; n <= 4; n++ {
				if line := printed(repo, commits[1], kept(fmt.Sprintf(`"n":%d`, n))); (n != 2) != (strings.Count(out, line) == 1) {
					t.Errorf("List printed %d times\n%s", strings.Count(out, line), line)
				}
			}
			if got := repo.Git("notes", "--ref=strand/records", "list"); strings.Count(got, "\n")+1 != len(commits) {
				t.Errorf("git lists %d notes, want %d", strings.Count(got, "\n")+1, len(commits))
			}
		})
	}
}

// The other way round: more notes than Add has without directories, in a
// tree that has none.
func TestAddFindsANoteThatIsLessDeepThanItsNumberSays(t *testing.T) {
	repo := recorded(t)
	repo.Commit("first")
	commits := manyCommits(t, repo, 300)
	paths := make(map[string]string, len(commits)-1)
	for _, commit := range commits[1:] {
		paths[commit] = kept(`"n":1`)
	}
	notesTree(t, repo, paths)

	add(t, repo, commits[1], rec(`"n":2`))
	add(t, repo, commits[1], rec(`"n":3`))
	add(t, repo, commits[0], rec(`"n":4`))

	if paths := notePaths(repo, commits[1]); len(paths) != 1 {
		t.Errorf("the commit has the notes %q, want one", paths)
	}
	want := kept(`"n":1`) + "\n" + kept(`"n":2`) + "\n" + kept(`"n":3`)
	if got := repo.Git("notes", "--ref=strand/records", "show", commits[1]); got != want {
		t.Errorf("git shows %q, want %q", got, want)
	}
	out, messages, err := list(t, repo)
	if err != nil || messages != "" {
		t.Fatalf("List: %v, with messages %q", err, messages)
	}
	if got, want := strings.Count(out, "\n"), len(commits)+2; got != want {
		t.Errorf("List printed %d records, want %d", got, want)
	}
	for n := 1; n <= 3; n++ {
		if line := printed(repo, commits[1], kept(fmt.Sprintf(`"n":%d`, n))); strings.Count(out, line) != 1 {
			t.Errorf("List printed %d times\n%s", strings.Count(out, line), line)
		}
	}
}

// A tree can have a note of one commit at more than one depth. git reads
// them as one note, and so do List and Add, which leaves one.
func TestTwoNotesOfOneCommitAreOne(t *testing.T) {
	repo := recorded(t)
	commit := repo.Commit("first")
	other := repo.Commit("second")
	deep, deeper := commit[:2]+"/"+commit[2:], commit[:2]+"/"+commit[2:4]+"/"+commit[4:]
	// No note to git: a directory of a note has two digits.
	noNote := other[:3] + "/" + other[3:]
	notesTree(t, repo, map[string]string{commit: kept(`"at":"top"`), deep: kept(`"at":"deep"`), deeper: kept(`"at":"deeper"`), noNote: "no record"})

	shown := repo.Git("notes", "--ref=strand/records", "show", commit)
	var want strings.Builder
	for line := range strings.SplitSeq(shown, "\n") {
		if line != "" {
			want.WriteString(printed(repo, commit, line))
		}
	}
	if strings.Count(want.String(), "\n") != 3 {
		t.Fatalf("git shows %q, want the three notes", shown)
	}
	out, messages, err := list(t, repo)
	if err != nil || messages != "" {
		t.Fatalf("List: %v, with messages %q", err, messages)
	}
	if out != want.String() {
		t.Errorf("List printed\n%swant, as git shows the note,\n%s", out, want.String())
	}

	add(t, repo, commit, rec(`"at":"last"`))
	add(t, repo, other, rec(`"on":"the other"`))

	if paths := notePaths(repo, commit); len(paths) != 1 {
		t.Errorf("the commit has the notes %q, want one", paths)
	}
	if got, want := repo.Git("notes", "--ref=strand/records", "show", commit), shown+"\n"+kept(`"at":"last"`); got != want {
		t.Errorf("git shows %q, want %q", got, want)
	}
	if got := repo.Git("cat-file", "blob", record.Ref+":"+noNote); got != "no record" {
		t.Errorf("the file that is no note has %q", got)
	}
	out, messages, err = list(t, repo)
	if err != nil || messages != "" {
		t.Fatalf("List: %v, with messages %q", err, messages)
	}
	if want := want.String() + printed(repo, commit, kept(`"at":"last"`)); !strings.Contains(out, want) || strings.Count(out, "\n") != 5 {
		t.Errorf("List printed\n%swant the four records of the commit, and one more:\n%s", out, want)
	}
}

// in is the path of the note of object in a directory by its first two digits.
func in(object string) string {
	return object[:2] + "/" + object[2:]
}

// fast-import moves all notes into directories at 256 of them, if it is told
// of a note and not of a file. A commit with a note in a directory and one
// outside then has both at one path, which is one of them.
func TestAddLosesNoNoteOfAnotherCommitWhereTheNotesGetMany(t *testing.T) {
	repo := recorded(t)
	repo.Commit("first")
	commits := manyCommits(t, repo, 260)
	twice := commits[0]
	paths := map[string]string{in(twice): kept(`"at":"deep"`)}
	for i, commit := range commits[:254] {
		paths[commit] = kept(fmt.Sprintf(`"n":%d`, i))
	}
	notesTree(t, repo, paths)
	shown := repo.Git("notes", "--ref=strand/records", "show", twice)
	if strings.Count(shown, `"schema"`) != 2 {
		t.Fatalf("git shows %q, want the two notes", shown)
	}

	for _, commit := range commits[254:] {
		add(t, repo, commit, rec(`"new":true`))
	}

	if got := repo.Git("notes", "--ref=strand/records", "show", twice); got != shown {
		t.Errorf("git shows %q for the commit with two notes, want as before %q", got, shown)
	}
	out, messages, err := list(t, repo)
	if err != nil || messages != "" {
		t.Fatalf("List: %v, with messages %q", err, messages)
	}
	if got, want := strings.Count(out, "\n"), len(paths)+len(commits[254:]); got != want {
		t.Errorf("List printed %d records, want %d", got, want)
	}
}

// git takes a file for the note of a commit if it is a regular one and its
// directories have two digits each. fast-import takes more for one: a
// symbolic link, a submodule, a directory of four digits. Told of a note, it
// puts such a file where the note of the commit is, or the note where the
// file is.
func TestAddLeavesTheFilesThatAreNoNotes(t *testing.T) {
	repo := recorded(t)
	repo.Commit("first")
	commits := manyCommits(t, repo, 262)
	// With the four files below, 254 that fast-import takes for notes.
	const noted = 250
	paths := make(map[string]string, noted)
	for i, commit := range commits[:noted] {
		paths[in(commit)] = kept(fmt.Sprintf(`"n":%d`, i))
	}
	link, wide, module, taken := commits[0], commits[1], commits[2], commits[noted]
	notesTree(t, repo, paths,
		// Of commits that have a note, where fast-import would look for it.
		"M 120000 inline "+link+"\ndata 1\nx",
		"M 100644 inline "+wide[:4]+"/"+wide[4:]+"\ndata 9\nno record",
		"M 160000 "+module+" "+module,
		// Of a commit that has none, where its note would go.
		"M 120000 inline "+taken+"\ndata 1\nx",
	)
	others := func() string {
		var lines []string
		for line := range strings.SplitSeq(repo.Git("ls-tree", "-r", record.Ref), "\n") {
			if _, path, _ := strings.Cut(line, "\t"); !strings.HasPrefix(line, "100644 ") || path == wide[:4]+"/"+wide[4:] {
				lines = append(lines, line)
			}
		}
		return strings.Join(lines, "\n")
	}
	before := others()
	if strings.Count(before, "\n") != 3 {
		t.Fatalf("the tree has these files that are no notes, want four:\n%s", before)
	}

	// One to a commit with such a file, one where such a file is in the
	// way, and the others take the notes past 256.
	add(t, repo, link, rec(`"new":"link"`))
	for _, commit := range commits[noted:] {
		add(t, repo, commit, rec(`"new":true`))
	}

	if after := others(); after != before {
		t.Errorf("the files that are no notes are\n%s\nwant as before\n%s", after, before)
	}
	for i, commit := range []string{link, wide, module} {
		want := kept(fmt.Sprintf(`"n":%d`, i))
		if commit == link {
			want += "\n" + kept(`"new":"link"`)
		}
		if got := repo.Git("notes", "--ref=strand/records", "show", commit); got != want {
			t.Errorf("git shows %q for commit %d, want %q", got, i, want)
		}
	}
	if got, want := repo.Git("notes", "--ref=strand/records", "show", taken), kept(`"new":true`); got != want {
		t.Errorf("git shows %q for the commit whose place was taken, want %q", got, want)
	}
	out, messages, err := list(t, repo)
	if err != nil || messages != "" {
		t.Fatalf("List: %v, with messages %q", err, messages)
	}
	if got, want := strings.Count(out, "\n"), noted+1+len(commits[noted:]); got != want {
		t.Errorf("List printed %d records, want %d", got, want)
	}
}

// A new note goes into a directory once the notes are many, and the notes
// that are there stay where they are: git reads a note at any depth.
func TestAddPutsANoteIntoADirectoryOnceTheNotesAreMany(t *testing.T) {
	repo := recorded(t)
	repo.Commit("first")
	commits := manyCommits(t, repo, 260)
	paths := make(map[string]string, 256)
	for i, commit := range commits[:256] {
		paths[commit] = kept(fmt.Sprintf(`"n":%d`, i))
	}
	// A file where the directory of a note would be.
	inTheWay := commits[257]
	notesTree(t, repo, paths, "M 100644 inline "+inTheWay[:2]+"\ndata 9\nno record")

	add(t, repo, commits[0], rec(`"new":true`))
	add(t, repo, commits[256], rec(`"new":true`))
	add(t, repo, inTheWay, rec(`"new":true`))

	for commit, want := range map[string]string{commits[0]: commits[0], commits[1]: commits[1], commits[256]: in(commits[256]), inTheWay: inTheWay} {
		if got := notePaths(repo, commit); len(got) != 1 || got[0] != want {
			t.Errorf("the note of %s is at %q, want at %s", commit, got, want)
		}
	}
	if got := repo.Git("cat-file", "blob", record.Ref+":"+inTheWay[:2]); got != "no record" {
		t.Errorf("the file that is no note has %q", got)
	}
	if got := repo.Git("notes", "--ref=strand/records", "list"); strings.Count(got, "\n")+1 != 258 {
		t.Errorf("git lists %d notes, want 258", strings.Count(got, "\n")+1)
	}
	out, messages, err := list(t, repo)
	if err != nil || messages != "" {
		t.Fatalf("List: %v, with messages %q", err, messages)
	}
	if got := strings.Count(out, "\n"); got != 259 {
		t.Errorf("List printed %d records, want 259", got)
	}
}

// A record is one level down in the line of a note and in the line that List
// prints, and a line is 10000 levels deep at most. A record that List cannot
// print is none, by Add or in a note.
func TestARecordIsNoDeeperThanListCanPrint(t *testing.T) {
	deep := func(levels int) string {
		return rec(`"x":` + strings.Repeat("[", levels-1) + strings.Repeat("]", levels-1))
	}
	const want = "a record is nested 9999 deep at most"
	if _, err := record.Check(deep(10000)); err == nil || err.Error() != want {
		t.Errorf("Check of a record that is 10000 deep: %v, want %q", err, want)
	}
	repo := recorded(t)
	first, second := repo.Commit("first"), repo.Commit("second")
	if first > second {
		first, second = second, first
	}
	add(t, repo, first, deep(9999))
	if _, err := record.Add(t.Context(), gitIn(repo.Dir), first, "any.json", deep(10000)); err == nil || err.Error() != want {
		t.Errorf("Add of a record that is 10000 deep: %v, want %q", err, want)
	}
	if _, err := gitIn(repo.Dir).WithStdin(strings.NewReader(stored("any.json", deep(10000)))).Output(t.Context(), "notes", "--ref=strand/records", "append", "-F", "-", first); err != nil {
		t.Fatal(err)
	}
	add(t, repo, second, rec(`"seed":1`))

	out, messages, err := list(t, repo)
	if invalid, ok := errors.AsType[*record.InvalidError](err); !ok || invalid.Lines != 1 {
		t.Fatalf("List: %v, want an InvalidError of 1 line", err)
	}
	wantOut := printed(repo, first, stored("any.json", deep(9999))) + printed(repo, second, kept(`"seed":1`))
	if out != wantOut {
		t.Errorf("List printed %d lines, want the record that is 9999 deep and the one of the other commit", strings.Count(out, "\n"))
	}
	// The line is deeper than a JSON value is read.
	tooDeep := strings.Split(repo.Git("notes", "--ref=strand/records", "show", first), "\n")[2]
	if wantMessages := fmt.Sprintf("refs/notes/strand/records: line 3 of the note of %s (line %s): not one JSON value: exceeded max depth\n", first, idOf(tooDeep)); messages != wantMessages {
		t.Errorf("List told the user\n%swant\n%s", messages, wantMessages)
	}
}

// git takes the digits of an id in a path in either case, so a note can be at
// a path with capital letters, which another program than git has written.
// List prints what git shows, and Add leaves one note with all of it.
func TestANoteAtAPathWithCapitalLettersIsANote(t *testing.T) {
	// An id with a letter in its first two digits and one after them.
	letters := func(text string) bool { return strings.ToUpper(text) != text }
	tests := []struct {
		name  string
		paths func(id string) []string
	}{
		{"alone", func(id string) []string { return []string{strings.ToUpper(id)} }},
		{"some of them", func(id string) []string { return []string{strings.ToUpper(id[:20]) + id[20:]} }},
		{"next to the one in small letters", func(id string) []string { return []string{strings.ToUpper(id), id} }},
		{"in a directory", func(id string) []string { return []string{strings.ToUpper(in(id))} }},
		{"in a directory in small letters, next to another", func(id string) []string {
			return []string{id[:2] + "/" + strings.ToUpper(id[2:]), in(id)}
		}},
		{"in a directory of its own, next to another", func(id string) []string {
			return []string{strings.ToUpper(id[:2]) + "/" + id[2:], in(id)}
		}},
		{"at three depths", func(id string) []string {
			return []string{strings.ToUpper(id), in(id), strings.ToUpper(id[:2] + "/" + id[2:4] + "/" + id[4:])}
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := recorded(t)
			repo.Commit("first")
			var commit string
			for _, id := range manyCommits(t, repo, 40) {
				if letters(id[:2]) && letters(id[2:20]) && letters(id[20:]) {
					commit = id
					break
				}
			}
			if commit == "" {
				t.Fatal("no commit has letters all over its id; the test needs more commits")
			}
			paths := make(map[string]string)
			for i, path := range tt.paths(commit) {
				paths[path] = kept(fmt.Sprintf(`"n":%d`, i))
			}
			notesTree(t, repo, paths)

			shown := repo.Git("notes", "--ref=strand/records", "show", commit)
			var want strings.Builder
			for line := range strings.SplitSeq(shown, "\n") {
				if line != "" {
					want.WriteString(printed(repo, commit, line))
				}
			}
			if strings.Count(want.String(), "\n") != len(paths) {
				t.Fatalf("git shows %q, want the %d notes", shown, len(paths))
			}
			out, messages, err := list(t, repo)
			if err != nil || messages != "" {
				t.Fatalf("List: %v, with messages %q", err, messages)
			}
			if out != want.String() {
				t.Errorf("List printed\n%swant, as git shows the note,\n%s", out, want.String())
			}

			add(t, repo, commit, rec(`"at":"last"`))

			if paths := notePaths(repo, commit); len(paths) != 1 {
				t.Errorf("the commit has the notes %q, want one", paths)
			}
			if got, want := repo.Git("notes", "--ref=strand/records", "show", commit), shown+"\n"+kept(`"at":"last"`); got != want {
				t.Errorf("git shows %q, want %q", got, want)
			}
		})
	}
}

func TestAddAtOnceLosesNoRecord(t *testing.T) {
	repo := recorded(t)
	one := repo.Commit("one")
	commits := []string{one}
	for i := range 4 {
		commits = append(commits, repo.Commit(fmt.Sprintf("other %d", i)))
	}
	const writers = 24

	// The first ones find no ref, and all of them the commit of another.
	var wg sync.WaitGroup
	errs := make([]error, writers)
	for i := range writers {
		wg.Go(func() {
			_, errs[i] = record.Add(t.Context(), gitIn(repo.Dir), commits[i%len(commits)], "any.json", rec(fmt.Sprintf(`"writer":%d`, i)))
		})
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		t.Fatal(err)
	}

	out, messages, err := list(t, repo)
	if err != nil || messages != "" {
		t.Fatalf("List: %v, with messages %q", err, messages)
	}
	for i := range writers {
		want := printed(repo, commits[i%len(commits)], kept(fmt.Sprintf(`"writer":%d`, i)))
		if !strings.Contains(out, want) {
			t.Errorf("the record of writer %d is lost: List printed\n%s", i, out)
		}
	}
	if got := strings.Count(out, "\n"); got != writers {
		t.Errorf("List printed %d records, want %d", got, writers)
	}
	if got := repo.Git("rev-list", "--count", record.Ref); got != fmt.Sprint(writers) {
		t.Errorf("the notes have %s commits, want one for each of the %d records", got, writers)
	}
}

// An Add that was too late starts again, and finds the record that it was to
// add: those that add one record at once leave it there once. More than one
// of them can have added it, with the very same commit of the notes, which
// two make in the same second.
func TestAddAtOnceOfOneRecordAddsItOnce(t *testing.T) {
	repo := recorded(t)
	commit := repo.Commit("one")
	const writers = 12

	var wg sync.WaitGroup
	errs := make([]error, writers)
	added := make([]bool, writers)
	for i := range writers {
		wg.Go(func() {
			added[i], errs[i] = record.Add(t.Context(), gitIn(repo.Dir), commit, "any.json", rec(`"seed":1`))
		})
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		t.Fatal(err)
	}

	if !slices.Contains(added, true) {
		t.Errorf("none of %d has added the record", writers)
	}
	if got := repo.Git("notes", "--ref=strand/records", "show", commit); got != kept(`"seed":1`) {
		t.Errorf("the note is %q, want the record once", got)
	}
	if got := repo.Git("rev-list", "--count", record.Ref); got != "1" {
		t.Errorf("the notes have %s commits, want one", got)
	}
}

// A snapshot at refs/origin/main has the short name of the remote-tracking
// branch refs/remotes/origin/main, and git takes the snapshot. It says so to
// whoever runs "git notes add origin/main", and Add passes that on.
func TestAddShowsWhatGitWarnsOfTheNameOfTheCommit(t *testing.T) {
	repo := recorded(t)
	base := repo.Commit("base")
	repo.Git("update-ref", "refs/remotes/origin/main", base)
	repo.WriteFile("rate.txt", "0.1\n")
	tried := repo.Commit("tried")
	repo.Git("update-ref", "refs/origin/main", tried)
	var warnings bytes.Buffer
	g := git.New(proc.Runner{Stderr: &warnings}).In(repo.Dir)

	if _, err := record.Add(t.Context(), g, "origin/main", "any.json", rec(`"seed":1`)); err != nil {
		t.Fatal(err)
	}
	if got := repo.Git("notes", "--ref=strand/records", "list"); !strings.HasSuffix(got, " "+tried) || strings.Contains(got, "\n") {
		t.Errorf("the notes are %q, want one, on the commit that git takes origin/main for, %s", got, tried)
	}
	if got := warnings.String(); !strings.Contains(got, "origin/main") || strings.Count(got, "\n") != 1 {
		t.Errorf("the user was told %q, want the one line of git on the name origin/main", got)
	}

	// Nothing where git has nothing to say, and nothing twice where it fails.
	warnings.Reset()
	if _, err := record.Add(t.Context(), g, "refs/remotes/origin/main", "any.json", rec(`"seed":2`)); err != nil {
		t.Fatal(err)
	}
	if _, err := record.Add(t.Context(), g, "nosuch", "any.json", rec(`"seed":3`)); err == nil || err.Error() != "'nosuch' names no commit" {
		t.Errorf("Add(nosuch) = %v, want that it names no commit", err)
	}
	if got := warnings.String(); got != "" {
		t.Errorf("the user was told %q, want nothing", got)
	}
}

func TestAddRefusesAndWritesNothing(t *testing.T) {
	repo := recorded(t)
	repo.Commit("first")
	blob := repo.Git("rev-parse", "HEAD:")
	tests := []struct{ name, commitish, schema, record, want string }{
		{name: "what is no record", commitish: "HEAD", schema: "any.json", record: `["loss",0.12]`, want: "a record is a JSON object, and this is an array"},
		{name: "no schema", commitish: "HEAD", schema: "", record: rec(""), want: `the schema has to be the path of a file in the commit, as "schemas/train.schema.json", and is empty`},
		{name: "a schema that the commit lacks", commitish: "HEAD", schema: "nosuch.json", record: rec(""), want: "schema 'nosuch.json': the commit has no such file"},
		{name: "a name of nothing", commitish: "nosuch", schema: "any.json", record: rec(""), want: "'nosuch' names no commit"},
		{name: "a tree", commitish: blob, schema: "any.json", record: rec(""), want: "names no commit"},
		{name: "an option of git", commitish: "--all", schema: "any.json", record: rec(""), want: "'--all' names no commit"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := record.Add(t.Context(), gitIn(repo.Dir), tt.commitish, tt.schema, tt.record)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("Add(%s, %s, %s): %v, want an error with %q", tt.commitish, tt.schema, tt.record, err, tt.want)
			}
			if refs := repo.Git("for-each-ref", "refs/notes"); refs != "" {
				t.Errorf("a failed Add left %q", refs)
			}
		})
	}
}

func TestListNamesTheRefsOfACommit(t *testing.T) {
	repo := recorded(t)
	base := repo.Commit("base")
	var messages bytes.Buffer
	// Two names for one commit: a snapshot of a working tree without changes
	// is HEAD itself.
	for _, name := range []string{"start", "base"} {
		if _, err := snapshot.Create(t.Context(), gitIn(repo.Dir), snapshot.CreateOptions{Ref: "refs/strand/snapshots/" + name}, &messages); err != nil {
			t.Fatal(err)
		}
	}
	// An annotated tag is another object than its commit.
	repo.Git("tag", "-a", "-m", "the start", "v1", base)
	repo.WriteFile("rate.txt", "0.1\n")
	tried, err := snapshot.Create(t.Context(), gitIn(repo.Dir), snapshot.CreateOptions{Ref: "refs/strand/snapshots/exp-a/1"}, &messages)
	if err != nil {
		t.Fatal(err)
	}
	repo.Git("update-ref", "refs/remotes/origin/exp", tried)
	add(t, repo, "strand/snapshots/exp-a/1", rec(`"metrics":{"loss":0.1}`))
	add(t, repo, base, rec(`"metrics":{"loss":0.3}`))
	// A commit that no ref is.
	repo.WriteFile("rate.txt", "0.2\n")
	last := repo.Commit("last")
	repo.Git("reset", "--quiet", "--hard", base)
	add(t, repo, last, rec(`"metrics":{"loss":0.2}`))

	out, _, err := list(t, repo)
	if err != nil {
		t.Fatal(err)
	}
	lines := []string{
		fmt.Sprintf(`{"commit":"%s","id":"%s","refs":["refs/remotes/origin/exp","refs/strand/snapshots/exp-a/1"],"schema":"any.json","record":{"metrics":{"loss":0.1}}}`, tried, idOf(kept(`"metrics":{"loss":0.1}`))),
		fmt.Sprintf(`{"commit":"%s","id":"%s","refs":["refs/heads/main","refs/strand/snapshots/base","refs/strand/snapshots/start","refs/tags/v1"],"schema":"any.json","record":{"metrics":{"loss":0.3}}}`, base, idOf(kept(`"metrics":{"loss":0.3}`))),
		fmt.Sprintf(`{"commit":"%s","id":"%s","refs":[],"schema":"any.json","record":{"metrics":{"loss":0.2}}}`, last, idOf(kept(`"metrics":{"loss":0.2}`))),
	}
	// By the id of the commit, as git has the notes.
	slices.Sort(lines)
	if want := strings.Join(lines, "\n") + "\n"; out != want {
		t.Errorf("List printed\n%swant\n%s", out, want)
	}
}

// Each person keeps snapshots somewhere, and all of them read the same
// records: a line names a snapshot by its ref, wherever it is.
func TestListNamesTheSnapshotsOfEverybodyByTheirRefs(t *testing.T) {
	repo := recorded(t)
	base := repo.Commit("base")
	repo.Git("update-ref", "refs/strand/snapshots/alice/exp/1", base)
	repo.Git("update-ref", "refs/bob/exp/1", base)
	add(t, repo, base, rec(`"seed":1`))

	want := fmt.Sprintf("{\"commit\":\"%s\",\"id\":\"%s\",\"refs\":[\"refs/bob/exp/1\",\"refs/heads/main\",\"refs/strand/snapshots/alice/exp/1\"],\"schema\":\"any.json\",\"record\":{\"seed\":1}}\n", base, idOf(kept(`"seed":1`)))
	if out, messages, err := list(t, repo); out != want || messages != "" || err != nil {
		t.Errorf("List printed\n%sand told the user %q, with error %v; want\n%s", out, messages, err, want)
	}
}

// git takes more in the name of a ref than "snapshot create" does, and a
// fetch brings such a ref along. A name that is no UTF-8 is
// none that JSON has.
func TestListLeavesOutTheRefsWithOtherNamesThanSnapshotsHave(t *testing.T) {
	repo := recorded(t)
	base := repo.Commit("base")
	for _, ref := range []string{
		"refs/strand/snapshots/exp-a/1", "refs/strand/snapshots/exp-\xff/1", "refs/strand/snapshots/\xfe", "refs/strand/snapshots/日本語/1", "refs/strand/snapshots/x$(id);y",
		"refs/heads/\xff", "refs/tags/v1+2", "refs/-x/1",
	} {
		repo.Git("update-ref", ref, base)
	}
	add(t, repo, base, rec(`"seed":1`))

	out, messages, err := list(t, repo)
	want := fmt.Sprintf("{\"commit\":\"%s\",\"id\":\"%s\",\"refs\":[\"refs/heads/main\",\"refs/strand/snapshots/exp-a/1\"],\"schema\":\"any.json\",\"record\":{\"seed\":1}}\n", base, idOf(kept(`"seed":1`)))
	if out != want || messages != "" || err != nil {
		t.Errorf("List printed\n%sand told the user %q, with error %v; want\n%s", out, messages, err, want)
	}
}

// JSON takes U+007F and U+0080 to U+009F as they are in a text, and a terminal
// takes some of them for the start of a command, as U+009B. A record of
// somebody else can have them.
func TestControlCharactersAreEscapes(t *testing.T) {
	repo := recorded(t)
	commit := repo.Commit("first")
	// U+202E turns the text around, and the others are controls. A space of
	// another kind and a letter with an accent are no such characters.
	const text, shown = "a\u009b2Jb\u007fc\u0085\u202ed 日本語　é", `a\u009b2Jb\u007fc\u0085\u202ed 日本語　é`
	add(t, repo, commit, rec(`"k":"`+text+`"`))
	if got, want := repo.Git("notes", "--ref=strand/records", "show", commit), kept(`"k":"`+shown+`"`); got != want {
		t.Fatalf("the note is %q, want %q", got, want)
	}
	// "git notes" writes them as they are.
	repo.Git("notes", "--ref=strand/records", "append", "-m", kept(`"other":"`+text+`"`), commit)
	out, messages, err := list(t, repo)
	if err != nil || messages != "" {
		t.Fatalf("List: %v, with messages %q", err, messages)
	}
	if strings.ContainsFunc(out, func(r rune) bool { return r != '\n' && (unicode.IsControl(r) || r == 0x202e) }) {
		t.Errorf("List prints %q", out)
	}
	// What List prints is what Add has already, and what Remove takes.
	for _, name := range []string{"k", "other"} {
		for _, written := range []string{text, shown} {
			if added, err := record.Add(t.Context(), gitIn(repo.Dir), commit, "any.json", rec(`"`+name+`":"`+written+`"`)); err != nil || added {
				t.Errorf("Add of %s = %t, %v, want that the commit has the record", name, added, err)
			}
		}
		if !strings.Contains(out, `"record":{"`+name+`":"`+shown+`"}`) {
			t.Errorf("List prints %q, want %s with %s", out, name, shown)
		}
		remove(t, repo, commit, rec(`"`+name+`":"`+shown+`"`))
	}
	if got := recordsOf(t, repo); len(got) != 0 {
		t.Errorf("the records %q are left", got)
	}
}

// JSON takes no character below U+0020 as it is in a text, so a line of "git
// notes" with one is no record, and List prints none for it. Add does not
// take it for the record that has the character as an escape.
func TestAddAddsWhatALineThatIsNoJSONLooksLike(t *testing.T) {
	repo := recorded(t)
	commit := repo.Commit("first")
	const text, shown = "\x1b[31mFAIL\x1b[0m", `\u001b[31mFAIL\u001b[0m`
	repo.Git("notes", "--ref=strand/records", "add", "-m", kept(`"log":"`+text+`"`), commit)

	if added, err := record.Add(t.Context(), gitIn(repo.Dir), commit, "any.json", rec(`"log":"`+shown+`"`)); err != nil || !added {
		t.Fatalf("Add = %t, %v, want the record added", added, err)
	}

	out, messages, err := list(t, repo)
	if want := printed(repo, commit, kept(`"log":"`+shown+`"`)); out != want {
		t.Errorf("List printed\n%swant\n%s", out, want)
	}
	// The line of "git notes" is still there, and still named.
	if _, invalid := errors.AsType[*record.InvalidError](err); !invalid || !strings.Contains(messages, "line 1 of the note of "+commit) {
		t.Errorf("List = %v, with messages %q, want line 1 named as no record", err, messages)
	}
	if added, err := record.Add(t.Context(), gitIn(repo.Dir), commit, "any.json", rec(`"log":"`+shown+`"`)); err != nil || added {
		t.Errorf("a second Add = %t, %v, want that the commit has the record", added, err)
	}
	remove(t, repo, commit, rec(`"log":"`+shown+`"`))
	if out, _, _ := list(t, repo); out != "" {
		t.Errorf("after Remove, List printed %q, want nothing", out)
	}
}

func TestListPrintsNothingWithoutRecords(t *testing.T) {
	repo := recorded(t)
	repo.Commit("first")
	if out, messages, err := list(t, repo); out != "" || messages != "" || err != nil {
		t.Errorf("List printed %q and %q, with error %v; want nothing", out, messages, err)
	}
}

// With names, List prints the records of the commits that they are, and of
// no others, in the order that it has without names.
func TestListPrintsTheRecordsOfTheCommitsThatAreNamed(t *testing.T) {
	repo := recorded(t)
	first := repo.Commit("first")
	second := repo.Commit("second")
	third := repo.Commit("third")
	repo.Git("update-ref", "refs/strand/snapshots/exp-a/1", second)
	repo.Git("tag", "-a", "-m", "v1", "v1", first)
	add(t, repo, first, rec(`"n":1`))
	add(t, repo, second, rec(`"n":2`))
	add(t, repo, second, rec(`"n":3`))

	of := map[string]string{
		first:  printed(repo, first, kept(`"n":1`)),
		second: printed(repo, second, kept(`"n":2`)) + printed(repo, second, kept(`"n":3`)),
	}
	both := []string{first, second}
	slices.Sort(both)
	all := of[both[0]] + of[both[1]]
	if out, messages, err := list(t, repo); out != all || messages != "" || err != nil {
		t.Errorf("List printed\n%sand told the user %q, with error %v; want\n%s", out, messages, err, all)
	}
	for _, tt := range []struct {
		name        string
		commitishes []string
		want        string
	}{
		// A range without commits is not all commits.
		{"no name", nil, ""},
		{"a ref", []string{"refs/strand/snapshots/exp-a/1"}, of[second]},
		{"an id", []string{first}, of[first]},
		{"an annotated tag is its commit", []string{"v1"}, of[first]},
		{"what git reads as a commit", []string{"HEAD~1", "HEAD^^"}, all},
		{"a commit twice", []string{second, "refs/strand/snapshots/exp-a/1", "HEAD~1"}, of[second]},
		{"a commit without records", []string{third}, ""},
		{"with one without records", []string{third, first}, of[first]},
	} {
		t.Run(tt.name, func(t *testing.T) {
			out, messages, err := listOf(t, repo, tt.commitishes...)
			if out != tt.want || messages != "" || err != nil {
				t.Errorf("List printed\n%sand told the user %q, with error %v; want\n%s", out, messages, err, tt.want)
			}
		})
	}
}

// A name that is misspelt is no commit without records.
func TestListFailsForANameOfNoCommit(t *testing.T) {
	repo := recorded(t)
	first := repo.Commit("first")
	tree := repo.Git("rev-parse", first+"^{tree}")
	for _, withRecords := range []bool{false, true} {
		if withRecords {
			add(t, repo, first, rec(`"n":1`))
		}
		for _, name := range []string{"nosuch", tree, strings.Repeat("1", 40), "", "--all", first + ".." + first} {
			out, messages, err := listOf(t, repo, first, name)
			if want := "'" + name + "' names no commit"; err == nil || err.Error() != want || out != "" || messages != "" {
				t.Errorf("List(%q) with records %t printed %q and %q, with error %v; want %q and nothing else", name, withRecords, out, messages, err, want)
			}
		}
	}
}

// The names can be the commits of a range: one git reads them all, and says
// what it warns of a name.
func TestListOfReadsManyNamesAndShowsWhatGitWarnsOfThem(t *testing.T) {
	repo := recorded(t)
	base := repo.Commit("base")
	repo.Git("update-ref", "refs/remotes/origin/main", base)
	add(t, repo, base, rec(`"n":1`))
	names := make([]string, 0, 2001)
	for range 2000 {
		repo.Git("commit", "--quiet", "--allow-empty", "-m", "more")
		names = append(names, "HEAD~"+fmt.Sprint(len(names)))
	}
	tried := repo.Git("rev-parse", "HEAD")
	repo.Git("update-ref", "refs/origin/main", tried)
	add(t, repo, tried, rec(`"n":2`))
	var out, messages, warnings bytes.Buffer
	g := git.New(proc.Runner{Stderr: &warnings}).In(repo.Dir)

	if err := record.ListOf(t.Context(), g, append(names, base), &out, &messages); err != nil {
		t.Fatal(err)
	}
	both := []string{printed(repo, base, kept(`"n":1`)), printed(repo, tried, kept(`"n":2`))}
	slices.Sort(both)
	if got := out.String(); got != both[0]+both[1] || messages.Len() != 0 || warnings.Len() != 0 {
		t.Errorf("ListOf printed\n%sand %q, and git warned %q; want the two records", got, messages.String(), warnings.String())
	}

	// git takes origin/main for the ref that is no branch of a remote.
	out.Reset()
	if err := record.ListOf(t.Context(), g, []string{"origin/main"}, &out, &messages); err != nil {
		t.Fatal(err)
	}
	if got := out.String(); got != printed(repo, tried, kept(`"n":2`)) {
		t.Errorf("ListOf(origin/main) printed %q, want the record of %s", got, tried)
	}
	if got := warnings.String(); !strings.Contains(got, "origin/main") || strings.Count(got, "\n") != 1 {
		t.Errorf("the user was told %q, want the one line of git on the name origin/main", got)
	}

	// Nothing of git where a name is no commit: the error says it.
	warnings.Reset()
	out.Reset()
	tree := repo.Git("rev-parse", "HEAD^{tree}")
	for _, name := range []string{tree, "HEAD\nHEAD", "HEAD\x00"} {
		err := record.ListOf(t.Context(), g, []string{"origin/main", name}, &out, &messages)
		// As a terminal can show it: the name can be a line of another program.
		if want := "'" + git.Printable(name) + "' names no commit"; err == nil || err.Error() != want || strings.ContainsAny(want, "\n\x00") || out.Len() != 0 || warnings.Len() != 0 {
			t.Errorf("ListOf(%q) = %v, printed %q, and git warned %q; want %q alone", name, err, out.String(), warnings.String(), want)
		}
	}
}

// "git notes" writes a record that the commit has once more, in another way.
// The records of a commit are a set: it is printed once, and goes at once.
func TestARecordOnTwoLinesIsOne(t *testing.T) {
	repo := recorded(t)
	commit := repo.Commit("first")
	add(t, repo, commit, rec(`"n":1`))
	add(t, repo, commit, rec(`"n":2`))
	repo.Git("notes", "--ref=strand/records", "append", "-m", `{"schema": "any.json", "record": {"n":1}}`, "-m", `{"record":{"n":1},"schema":"any.json"}`, commit)

	want := printed(repo, commit, kept(`"n":1`)) + printed(repo, commit, kept(`"n":2`))
	for _, names := range [][]string{nil, {commit}} {
		out, messages, err := list(t, repo)
		if names != nil {
			out, messages, err = listOf(t, repo, names...)
		}
		if out != want || messages != "" || err != nil {
			t.Errorf("List of %q printed\n%sand %q, with error %v; want\n%s", names, out, messages, err, want)
		}
	}
	remove(t, repo, commit, rec(`"n":1`))
	// The empty lines that "git notes append" has put in stay.
	if got := strings.TrimSpace(repo.Git("notes", "--ref=strand/records", "show", commit)); got != kept(`"n":2`) {
		t.Errorf("the note is %q", got)
	}
}

// The notes of the other commits are not read: what is wrong with them is
// said where they are asked for.
func TestListOfACommitLooksAtNoOtherNote(t *testing.T) {
	repo := recorded(t)
	first := repo.Commit("first")
	second := repo.Commit("second")
	add(t, repo, first, rec(`"n":1`))
	repo.Git("notes", "--ref=strand/records", "add", "-m", "no record", second)
	repo.Git("notes", "--ref=strand/records", "add", "-m", "no record", repo.Git("rev-parse", first+"^{tree}"))

	if out, messages, err := listOf(t, repo, first); out != printed(repo, first, kept(`"n":1`)) || messages != "" || err != nil {
		t.Errorf("List of the first printed %q and %q, with error %v", out, messages, err)
	}
	out, messages, err := listOf(t, repo, second)
	if invalid, ok := errors.AsType[*record.InvalidError](err); !ok || invalid.Lines != 1 || out != "" || !strings.Contains(messages, "line 1 of the note of "+second+" (line "+idOf("no record")+"): ") {
		t.Errorf("List of the second printed %q and %q, with error %v; want the one line that is no record", out, messages, err)
	}
}

func TestListNamesTheLinesThatAreNoRecords(t *testing.T) {
	repo := recorded(t)
	commit := repo.Commit("first")
	add(t, repo, commit, rec(`"metrics":{"loss":0.1}`))
	// As "git notes" has them: with an empty line before each.
	lines := []struct{ text, why string }{
		{"loss 0.12", "not one JSON value: invalid character 'l' at start of value"},
		{kept(`"seed":1,"seed":2`), "not one JSON value: duplicate object member name"},
		{`{"schema":"any.json","schema":"any.json","record":{}}`, "not one JSON value: duplicate object member name"},
		// A record alone, and one that names a schema as a file does.
		{`{"metrics":{"loss":0.15}}`, `a line is {"schema":<path>,"record":<record>}, and this has no "schema"`},
		{`{"$schema":"any.json","metrics":{"loss":0.15}}`, `a line is {"schema":<path>,"record":<record>}, and this has no "schema"`},
		{`{"schema":"any.json"}`, `a line is {"schema":<path>,"record":<record>}, and this has no "record"`},
		{`{"schema":"any.json","record":{},"seed":1}`, `a line is {"schema":<path>,"record":<record>}, and this has "seed" as well`},
		{`[` + kept("") + `]`, `a line is {"schema":<path>,"record":<record>}, and this is an array`},
		{`{"schema":["any.json"],"record":{}}`, `"schema" has to be the path of a file in the commit, and is an array`},
		{`{"schema":"./any.json","record":{}}`, `"schema" has to be the path of a file in the commit, as "schemas/train.schema.json", and has the part '.'`},
		{`{"schema":"any.json","record":[{}]}`, "a record is a JSON object, and this is an array"},
		{`{"schema":"any.json","record":null}`, "a record is a JSON object, and this is null"},
	}
	arguments := []string{"notes", "--ref=strand/records", "append"}
	var wantMessages strings.Builder
	for i, l := range lines {
		arguments = append(arguments, "-m", l.text)
		// With the id of the line as it is, which takes it out.
		fmt.Fprintf(&wantMessages, "refs/notes/strand/records: line %d of the note of %s (line %s): %s\n", 3+2*i, commit, idOf(l.text), l.why)
	}
	// The names in the other order are a line as well.
	arguments = append(arguments, "-m", `{"record":{"metrics":{"loss":0.15}},"schema":"any.json"}`)
	repo.Git(append(arguments, commit)...)
	add(t, repo, commit, rec(`"metrics":{"loss":0.2}`))

	out, messages, err := list(t, repo)
	invalid, ok := errors.AsType[*record.InvalidError](err)
	if !ok || invalid.Lines != len(lines) {
		t.Fatalf("List: %v, want an InvalidError of %d lines", err, len(lines))
	}
	if want := fmt.Sprintf("refs/notes/strand/records has %d lines that are no records", len(lines)); err.Error() != want {
		t.Errorf("the error is %q, want %q", err, want)
	}
	wantOut := printed(repo, commit, kept(`"metrics":{"loss":0.1}`)) + printed(repo, commit, kept(`"metrics":{"loss":0.15}`)) + printed(repo, commit, kept(`"metrics":{"loss":0.2}`))
	if out != wantOut {
		t.Errorf("List printed\n%swant\n%s", out, wantOut)
	}
	if messages != wantMessages.String() {
		t.Errorf("List told the user\n%swant\n%s", messages, wantMessages.String())
	}
}

func TestANotesRefThatIsNoCommitIsRefused(t *testing.T) {
	repo := recorded(t)
	repo.Commit("first")
	repo.Git("update-ref", record.Ref, repo.Git("rev-parse", "HEAD^{tree}"))

	const want = "refs/notes/strand/records is no commit"
	if _, err := record.Add(t.Context(), gitIn(repo.Dir), "HEAD", "any.json", rec("")); err == nil || err.Error() != want {
		t.Errorf("Add: %v, want %q", err, want)
	}
	if _, _, err := list(t, repo); err == nil || err.Error() != want {
		t.Errorf("List: %v, want %q", err, want)
	}
}

// List has every note in memory, several times over. One that is too large is
// not read, and keeps nobody from the records of the other commits.
func TestListLeavesOutANoteThatIsTooLarge(t *testing.T) {
	repo := recorded(t)
	first := repo.Commit("first")
	repo.WriteFile("a.txt", "a\n")
	second := repo.Commit("second")
	add(t, repo, first, rec(`"n":1`))
	add(t, repo, first, rec(`"n":2`))
	add(t, repo, second, rec(`"n":1`))
	// The note of first has two lines.
	size := 2 * (len(kept(`"n":1`)) + 1)
	record.SetMaxNote(t, size)
	if out, messages, err := list(t, repo); err != nil || messages != "" || strings.Count(out, "\n") != 3 {
		t.Fatalf("List of a note that is as large as one can be: %v, %q, %q", err, messages, out)
	}

	record.SetMaxNote(t, size-1)
	out, messages, err := list(t, repo)
	if invalid, ok := errors.AsType[*record.InvalidError](err); !ok || invalid.Lines != 0 || invalid.Notes != 1 {
		t.Fatalf("List: %v, want an InvalidError of 1 note", err)
	}
	if want := "refs/notes/strand/records has 1 note that is too large"; err.Error() != want {
		t.Errorf("List: %v, want %q", err, want)
	}
	if want := printed(repo, second, kept(`"n":1`)); out != want {
		t.Errorf("List printed\n%swant\n%s", out, want)
	}
	want := fmt.Sprintf("refs/notes/strand/records: the note of %s has %d bytes, and a note has at most %d: its records are left out\n", first, size, size-1)
	if messages != want {
		t.Errorf("List told the user\n%swant\n%s", messages, want)
	}

	// Remove takes a record out of it all the same, and List reads it again.
	remove(t, repo, first, rec(`"n":2`))
	if out, messages, err := list(t, repo); err != nil || messages != "" || strings.Count(out, "\n") != 2 {
		t.Errorf("List after a record is taken out: %v, %q, %q", err, messages, out)
	}
}

func TestInvalidErrorCountsLinesAndNotes(t *testing.T) {
	tests := []struct {
		err  record.InvalidError
		want string
	}{
		{record.InvalidError{Lines: 1}, "refs/notes/strand/records has 1 line that is no record"},
		{record.InvalidError{Lines: 2}, "refs/notes/strand/records has 2 lines that are no records"},
		{record.InvalidError{Notes: 2}, "refs/notes/strand/records has 2 notes that are too large"},
		{record.InvalidError{Lines: 3, Notes: 1}, "refs/notes/strand/records has 3 lines that are no records, and 1 note that is too large"},
	}
	for _, test := range tests {
		if got := test.err.Error(); got != test.want {
			t.Errorf("%+v says %q, want %q", test.err, got, test.want)
		}
	}
}

// Add makes no note that List does not read.
func TestAddMakesNoNoteThatIsTooLarge(t *testing.T) {
	repo := recorded(t)
	commit := repo.Commit("first")
	repo.WriteFile("a.txt", "a\n")
	other := repo.Commit("second")
	g := gitIn(repo.Dir)
	line := len(kept(`"n":1`)) + 1
	record.SetMaxNote(t, 2*line)
	add(t, repo, commit, rec(`"n":1`))
	add(t, repo, commit, rec(`"n":2`))
	before := repo.Git("rev-parse", record.Ref)

	_, err := record.Add(t.Context(), g, commit, "any.json", rec(`"n":3`))
	want := fmt.Sprintf("with the record, the note of commit %s would have %d bytes, and a note has at most %d", commit, 3*line, 2*line)
	if err == nil || err.Error() != want {
		t.Errorf("Add to a note that has no room: %v, want %q", err, want)
	}
	// A record that is there is none to add, as before.
	if added, err := record.Add(t.Context(), g, commit, "any.json", rec(`"n":2`)); err != nil || added {
		t.Errorf("Add of a record that the commit has: %t, %v", added, err)
	}
	if got := repo.Git("rev-parse", record.Ref); got != before {
		t.Errorf("%s has moved", record.Ref)
	}
	// The note of another commit has room.
	add(t, repo, other, rec(`"n":3`))
	if out, messages, err := list(t, repo); err != nil || messages != "" || strings.Count(out, "\n") != 3 {
		t.Errorf("List: %v, %q, %q", err, messages, out)
	}

	// A note that is too large already is not read for one more record.
	record.SetMaxNote(t, 2*line-1)
	_, err = record.Add(t.Context(), g, commit, "any.json", rec(`"n":2`))
	want = fmt.Sprintf("the note of commit %s has %d bytes, and a note has at most %d", commit, 2*line, 2*line-1)
	if err == nil || err.Error() != want {
		t.Errorf("Add to a note that is too large: %v, want %q", err, want)
	}
}
