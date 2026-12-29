// Package record keeps JSON records on commits: what is known of a commit
// only after it is made, as the result of an experiment that ran on it.
//
// The records are the lines of the notes of one ref, so git shows, publishes
// and merges them as any other notes. What this package adds is a check of
// each record, and an Add that loses no record when several are added at once.
package record

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/kencyke/git-strand/internal/git"
	"github.com/kencyke/git-strand/internal/snapshot"
)

const (
	// Ref is the ref whose notes are the records.
	Ref = "refs/notes/strand/records"
	// maxTries bounds how often Add starts again because the ref has moved.
	// Each time it has, another record went in.
	maxTries = 1000

	// keySchema and keyRecord are the names in a line of a note, and in what
	// List prints for it.
	keySchema = "schema"
	keyRecord = "record"

	// maxDepth is how deep a record can be nested. jsontext takes 10000
	// levels, and the record is one level down in the line of a note and in
	// the line that List prints.
	maxDepth = 9999

	// A new note is in a directory by the first two digits of its id from
	// manyNotes notes, and in two of them from veryManyNotes: the numbers of
	// fast-import. git reads a note at any depth.
	manyNotes     = 256
	veryManyNotes = 65536
)

// Check returns the record that text is, on one line: the same JSON without
// the whitespace between its tokens. It reports why text is no record.
//
// A record is one JSON object. Its names are the caller's, with any value,
// and what they have to be is for its schema to say.
//
// Whether the record is what its schema says takes the commit: Add and List
// look at that.
func Check(text string) (string, error) {
	value := jsontext.Value(text)
	// Strings and numbers stay as they are written. A name that is there
	// twice is refused: which of the two counts depends on who reads it.
	if err := value.Format(jsontext.PreserveRawStrings(true)); err != nil {
		return "", fmt.Errorf("not one JSON value: %w", syntax(err))
	}
	return checkRecord(value)
}

// checkRecord returns the record that value is, which is on one line.
func checkRecord(value jsontext.Value) (string, error) {
	if value.Kind() != '{' {
		return "", fmt.Errorf("a record is a JSON object, and this is %s", kindOf(value))
	}
	// What List cannot print is no record: it would stop there, at a line
	// that "git notes" wrote as well as at one that Add took.
	if _, err := lineOf("", nil, "", string(value)); err != nil {
		return "", errTooDeep
	}
	if err := checkNumbers(value); err != nil {
		return "", err
	}
	return string(value), nil
}

// errTooDeep reports a record that is nested deeper than maxDepth.
var errTooDeep = fmt.Errorf("a record is nested %d deep at most", maxDepth)

// checkNumbers reports the first number in value, which is JSON, that cannot
// be compared with another.
//
// The numbers of a record and of a schema are compared as they are written,
// with math/big, which reads none whose last digit stands for more than
// 1e1000000 or for less than 1e-1000000. The library that checks a record
// goes on without a number that was not read: it stops the program at one in
// a record, and leaves out what a schema asks for with one. So such a number
// is refused here.
func checkNumbers(value jsontext.Value) error {
	decoder := jsontext.NewDecoder(bytes.NewReader(value))
	for {
		token, err := decoder.ReadToken()
		if errors.Is(err, io.EOF) {
			return nil
		} else if err != nil {
			return syntax(err)
		}
		if token.Kind() != '0' {
			continue
		}
		if number := token.String(); !canBeCompared(number) {
			return fmt.Errorf("the number %s cannot be compared with another: its last digit stands for more than 1e1000000 or for less than 1e-1000000", shortened(number))
		}
	}
}

// canBeCompared reports whether math/big reads number, which is one of JSON, as
// a big.Rat. It goes by the place of the last digit, as math/big does, and
// does not have the number read: that takes some 10 ms for 1e1000000, and a
// record can have any number of them.
func canBeCompared(number string) bool {
	digits, exponent, _ := strings.Cut(strings.ToLower(number), "e")
	last, err := strconv.ParseInt(cmp.Or(exponent, "0"), 10, 64)
	if err != nil {
		return false
	}
	if strings.Trim(digits, "-0.") == "" {
		return true
	}
	const most = 1_000_000
	_, fraction, _ := strings.Cut(digits, ".")
	// Without a sum that can overflow.
	return last <= most+int64(len(fraction)) && last >= int64(len(fraction))-most
}

// shortened returns number for a message: it can have a million digits.
func shortened(number string) string {
	const shown = 24
	if len(number) > shown {
		return number[:shown] + "..."
	}
	return number
}

// CheckSchemaPath reports why path cannot name the schema of a record: it is
// not what "git ls-tree" prints for a file, from the top of the commit.
func CheckSchemaPath(path string) error {
	if why := whyNoSchemaPath(path); why != "" {
		return fmt.Errorf(`has to be the path of a file in the commit, as "schemas/train.schema.json", and %s`, why)
	}
	return nil
}

// stored is a line of a note: a record, and the path of the schema that it
// was checked against when it was added.
//
// The schema is next to the record and not a name in it. So a schema is given
// nothing but the record, and a record has every name for itself, "$schema"
// among them.
type stored struct {
	Schema string         `json:"schema"`
	Record jsontext.Value `json:"record"`
}

// storedOf returns the line of a note for record, which Check has returned,
// and the path of its schema, without its newline.
func storedOf(schemaPath, record string) (string, error) {
	line, err := json.Marshal(stored{Schema: schemaPath, Record: jsontext.Value(record)}, jsontext.PreserveRawStrings(true))
	return string(line), err
}

// parseLine returns the record that text, a line of a note, has, as Check
// returns it, and the path of its schema. It reports why text is no line as
// Add writes them.
func parseLine(text string) (record, schemaPath string, err error) {
	const shape = `a line is {"schema":<path>,"record":<record>}, and this `
	value := jsontext.Value(text)
	if err := value.Format(jsontext.PreserveRawStrings(true)); err != nil {
		return "", "", fmt.Errorf("not one JSON value: %w", syntax(err))
	}
	if value.Kind() != '{' {
		return "", "", errors.New(shape + "is " + kindOf(value))
	}
	var members map[string]jsontext.Value
	if err := json.Unmarshal(value, &members); err != nil {
		return "", "", err
	}
	// No setting switches the schema off: what List prints has been checked.
	for _, name := range []string{keySchema, keyRecord} {
		if _, ok := members[name]; !ok {
			return "", "", fmt.Errorf(`%shas no "%s"`, shape, name)
		}
	}
	// A name that List does not print would be gone without a word.
	for _, name := range slices.Sorted(maps.Keys(members)) {
		if name != keySchema && name != keyRecord {
			return "", "", fmt.Errorf(`%shas "%s" as well`, shape, git.Printable(name))
		}
	}
	if path := members[keySchema]; path.Kind() != '"' {
		return "", "", fmt.Errorf(`"%s" has to be the path of a file in the commit, and is %s`, keySchema, kindOf(path))
	} else if err := json.Unmarshal(path, &schemaPath); err != nil {
		return "", "", err
	}
	if err := CheckSchemaPath(schemaPath); err != nil {
		return "", "", fmt.Errorf(`"%s" %w`, keySchema, err)
	}
	if record, err = checkRecord(members[keyRecord]); err != nil {
		return "", "", err
	}
	return record, schemaPath, nil
}

// kindOf names what a JSON value is, for a message.
func kindOf(value jsontext.Value) string {
	switch value.Kind() {
	case '{':
		return "an object"
	case '[':
		return "an array"
	case '"':
		return "a string"
	case '0':
		return "a number"
	case 'n':
		return "null"
	case 't', 'f':
		return "a boolean"
	default:
		return "no JSON value"
	}
}

// syntax returns what is wrong with a text that is no JSON, without the name
// of the package that found it.
func syntax(err error) error {
	if syntactic, ok := errors.AsType[*jsontext.SyntacticError](err); ok && syntactic.Err != nil {
		return syntactic.Err
	}
	return err
}

// Add adds the record that text is to the records of the commit that
// commitish names.
//
// The record has to be what the schema at schemaPath says, as that file is in
// the commit: if it is not, Add returns a MismatchError, and a SchemaError if
// the file is no schema or the commit has none.
//
// The record is one more line of the note that Ref has for the commit, with
// the path of its schema next to it. Of
// several Adds at once, none is lost: git takes a new commit for the ref only
// if it has the one that the ref is at, and an Add that was too late starts
// again. A "git notes" command that writes the ref at the same moment gives
// no such answer, and can drop what an Add has just written.
//
// The records of a commit are a set. If the note has the line already, the
// same to the letter, Add writes nothing and reports that it has added none.
// "git notes merge -s cat_sort_uniq" has two such lines as one: with a second
// line, how many there are would depend on which repository pushed first.
//
// Nothing else in the notes changes: the note stays at its path, a new one
// goes where no file is, and every other file is left where it is.
func Add(ctx context.Context, g git.Git, commitish, schemaPath, text string) (added bool, err error) {
	if err := CheckSchemaPath(schemaPath); err != nil {
		return false, fmt.Errorf("the schema %w", err)
	}
	record, err := Check(text)
	if err != nil {
		return false, err
	}
	line, err := storedOf(schemaPath, record)
	if err != nil {
		return false, err
	}
	commit, err := g.Output(ctx, "rev-parse", "--verify", "--quiet", "--end-of-options", commitish+"^{commit}")
	if git.ExitedWith(err, 1) {
		return false, fmt.Errorf("'%s' names no commit", commitish)
	} else if err != nil {
		return false, err
	}
	// Once more for what git warns of the name, as that it is one of two refs
	// and not the one that the user may mean: --quiet, which has the exit
	// status say that there is no such commit, leaves the warnings out.
	if _, err := g.OutputWithWarnings(ctx, "rev-parse", "--verify", "--end-of-options", commitish+"^{commit}"); err != nil {
		return false, err
	}
	at := source{commit: commit, path: schemaPath}
	schemas, err := schemasOf(ctx, g, []source{at})
	if err != nil {
		return false, err
	}
	err = schemas[at].match(ctx, schemaPath, record)
	if _, unusable := errors.AsType[*SchemaError](err); unusable {
		return false, fmt.Errorf("commit %s: %w", commit, err)
	} else if err != nil {
		return false, err
	}
	// Whoever adds the record is the committer of the commit that records it.
	committer, err := g.Output(ctx, "var", "GIT_COMMITTER_IDENT")
	if err != nil {
		return false, err
	}
	for range maxTries {
		tip, err := tipOf(ctx, g)
		if err != nil {
			return false, err
		}
		files, err := treeAt(ctx, g, tip)
		if err != nil {
			return false, err
		}
		existing := files.notes[commit]
		texts := make([]string, len(existing))
		for i, n := range existing {
			// Without its last newline, which a note may also lack.
			if texts[i], err = g.Output(ctx, "cat-file", "blob", n.blob); err != nil {
				return false, err
			}
		}
		content := joined(texts)
		// Also the line of an Add that was faster, which this one starts
		// again for.
		if slices.Contains(strings.Split(content, "\n"), line) {
			return false, nil
		}
		lines := line + "\n"
		if content != "" {
			lines = content + "\n" + lines
		}
		// The note stays where it is. If the commit has more than one, the
		// first has them all from now on.
		var at string
		var others []string
		if len(existing) > 0 {
			at = existing[0].path
			for _, n := range existing[1:] {
				others = append(others, n.path)
			}
		} else if at, err = files.placeFor(commit); err != nil {
			return false, err
		}
		_, err = g.WithStdin(strings.NewReader(importOf(tip, committer, at, others, lines))).Output(ctx, "fast-import", "--quiet", "--date-format=raw")
		if err == nil {
			return true, nil
		}
		// fast-import says the same for a ref that has moved as for all else
		// that keeps it from updating one.
		if now, tipErr := tipOf(ctx, g); tipErr != nil || now == tip {
			return false, err
		}
	}
	return false, fmt.Errorf("%s has moved %d times while a record was to be added to it", Ref, maxTries)
}

// importOf returns what has "git fast-import" make the commit that has lines
// in the file at of the notes, on top of tip, and move Ref to it. Without
// --force, it does that only while Ref is at tip, or does not exist if tip is
// empty. others are the other notes of the same commit, which the file is in
// place of as well.
//
// The file is named by its path ("M"), and not as the note of its commit
// ("N"). Told of a note, fast-import puts all notes as deep in directories as
// their number has it, and moves them once that changes, at 256 notes. It
// takes more for a note than git does: a symbolic link, a submodule, a file
// in a directory of four digits. Where two files end at one path, one is
// gone: the second note that a commit has at another depth, or the note of a
// commit for such a file. Named by its path, the file is all that changes.
func importOf(tip, committer, at string, others []string, lines string) string {
	const message = "Notes added by 'git strand record add'\n"
	var b strings.Builder
	fmt.Fprintf(&b, "commit %s\n", Ref)
	fmt.Fprintf(&b, "committer %s\n", committer)
	fmt.Fprintf(&b, "data %d\n%s", len(message), message)
	if tip != "" {
		fmt.Fprintf(&b, "from %s\n", tip)
	}
	for _, path := range others {
		fmt.Fprintf(&b, "D %s\n", path)
	}
	fmt.Fprintf(&b, "M 100644 inline %s\n", at)
	fmt.Fprintf(&b, "data %d\n%s\n", len(lines), lines)
	return b.String()
}

// tipOf returns the commit that Ref is at, which is empty if there is no Ref.
func tipOf(ctx context.Context, g git.Git) (string, error) {
	at, err := g.RefValue(ctx, Ref)
	if err != nil || at == "" {
		return "", err
	}
	// Asked of the object and not of the ref again, which another Add may
	// have made in between. git also reads notes from a ref that is a tree,
	// and writes none there.
	tip, err := g.Output(ctx, "rev-parse", "--verify", "--quiet", at+"^{commit}")
	if git.ExitedWith(err, 1) {
		return "", fmt.Errorf("%s is no commit", Ref)
	}
	return tip, err
}

// note is a note as a notes tree has it: a file.
type note struct {
	path string
	blob string
}

// tree is what the commit of a notes ref has.
type tree struct {
	// notes are the notes, by the object that they are on.
	//
	// An object has one note, and can have more in a tree that was not
	// written by git alone: one for each depth of directories. git reads them
	// as one note, see joined. They are in the order of the tree, which is
	// the order of git.
	notes map[string][]note
	// paths are the paths of all files, the notes among them.
	paths []string
}

// treeAt returns what the commit tip of a notes ref has, which is nothing for
// an empty tip.
func treeAt(ctx context.Context, g git.Git, tip string) (tree, error) {
	if tip == "" {
		return tree{}, nil
	}
	entries, err := g.OutputZ(ctx, "ls-tree", "-r", "-z", "--full-tree", tip)
	if err != nil {
		return tree{}, err
	}
	files := tree{notes: make(map[string][]note, len(entries)), paths: make([]string, 0, len(entries))}
	for _, entry := range entries {
		// "<mode> <type> <object>\t<path>"
		meta, path, _ := strings.Cut(entry, "\t")
		files.paths = append(files.paths, path)
		fields := strings.Fields(meta)
		// A note is a file. A symbolic link is a blob as well, and none to git.
		if len(fields) != 3 || fields[1] != "blob" || !strings.HasPrefix(fields[0], "100") {
			continue
		}
		if object, ok := objectOfNote(path, len(tip)); ok {
			files.notes[object] = append(files.notes[object], note{path: path, blob: fields[2]})
		}
	}
	return files, nil
}

// placeFor returns the path for the note of object, which has none: its id,
// in directories by the number of notes.
//
// If a file is there, which is no note, or one where a directory would be,
// the note goes to another depth. git would put a note in place of such a
// file. Add leaves every file that it is not asked about.
func (t tree) placeFor(object string) (string, error) {
	files := make(map[string]bool, len(t.paths))
	directories := make(map[string]bool)
	for _, path := range t.paths {
		files[path] = true
		for directory, _, below := strings.CutLast(path, "/"); below; directory, _, below = strings.CutLast(directory, "/") {
			directories[directory] = true
		}
	}
	free := func(place string) bool {
		if files[place] || directories[place] {
			return false
		}
		for directory, _, below := strings.CutLast(place, "/"); below; directory, _, below = strings.CutLast(directory, "/") {
			if files[directory] {
				return false
			}
		}
		return true
	}
	count := 0
	for of := range maps.Values(t.notes) {
		count += len(of)
	}
	places := []string{object, object[:2] + "/" + object[2:], object[:2] + "/" + object[2:4] + "/" + object[4:]}
	first := 0
	switch {
	case count >= veryManyNotes:
		first = 2
	case count >= manyNotes:
		first = 1
	}
	for _, place := range slices.Concat(places[first:first+1], places) {
		if free(place) {
			return place, nil
		}
	}
	return "", fmt.Errorf("%s has a file that is no note at each of the places for a note of %s", Ref, object)
}

// objectOfNote returns the id of the object that the file at path of a notes
// tree is the note of, which has size digits. The path of a note is the id,
// with directories of two digits each once the notes are many. git takes the
// digits in either case, and writes them in small letters, as the id is here.
// git keeps any other file as it is, and so does Add.
func objectOfNote(path string, size int) (string, bool) {
	directories, _, below := strings.CutLast(path, "/")
	if below {
		for directory := range strings.SplitSeq(directories, "/") {
			if len(directory) != 2 {
				return "", false
			}
		}
	}
	object := strings.ReplaceAll(path, "/", "")
	if len(object) != size || strings.Trim(object, "0123456789abcdefABCDEF") != "" {
		return "", false
	}
	return strings.ToLower(object), true
}

// joined returns the one note that git reads several notes of an object as:
// one after the other, with an empty line between them, and without those
// that are empty.
func joined(texts []string) string {
	var all string
	for _, text := range texts {
		switch {
		case text == "":
		case all == "":
			all = text
		default:
			all = strings.TrimSuffix(all, "\n") + "\n\n" + text
		}
	}
	return all
}

// listed is a line of what List prints.
type listed struct {
	Commit string         `json:"commit"`
	Refs   []string       `json:"refs"`
	Schema string         `json:"schema"`
	Record jsontext.Value `json:"record"`
}

// lineOf returns the line that List prints for a record of commit, which
// refs are, without its newline.
func lineOf(commit string, refs []string, schemaPath, record string) ([]byte, error) {
	return json.Marshal(listed{Commit: commit, Refs: refs, Schema: schemaPath, Record: jsontext.Value(record)}, jsontext.PreserveRawStrings(true))
}

// refsOf returns the names of the refs of the repository, sorted, by the
// commit that each ref is. An annotated tag is the commit that it names.
//
// They are the full names, and all refs: where the snapshots of the user are
// makes no difference, so the same refs give everybody the same lines.
//
// A ref is left out if its name has another part than the name of a snapshot
// has. git takes more in the name of a ref, as bytes that are no UTF-8, which
// JSON does not have, and a fetch brings such a ref along.
func refsOf(ctx context.Context, g git.Git) (map[string][]string, error) {
	// "<object> <ref>", or "<tag> <object> <ref>" for an annotated tag.
	out, err := g.Output(ctx, "for-each-ref", "--format=%(objectname) %(*objectname) %(refname)")
	if err != nil {
		return nil, err
	}
	refs := make(map[string][]string)
	for line := range strings.Lines(out) {
		at, ref, _ := strings.CutLast(strings.TrimSuffix(line, "\n"), " ")
		if !snapshot.PlainName(ref) {
			continue
		}
		if _, named, tag := strings.Cut(at, " "); tag && named != "" {
			at = named
		}
		commit := strings.TrimSpace(at)
		refs[commit] = append(refs[commit], ref)
	}
	return refs, nil
}

// InvalidError reports that List found lines that are no records.
type InvalidError struct {
	Lines int
}

func (e *InvalidError) Error() string {
	if e.Lines == 1 {
		return fmt.Sprintf("%s has 1 line that is no record", Ref)
	}
	return fmt.Sprintf("%s has %d lines that are no records", Ref, e.Lines)
}

// List writes every record to out as a line of JSON: an object with the
// commit that the record is on, the refs that are this commit, as refsOf
// has them, the path of the schema of the record, and the record itself.
//
// "git notes" writes any text. A line that is none as Add writes them is
// named in messages and left out, and List returns an InvalidError once all
// records are written. So is a record that is not what its schema says, or
// whose schema cannot be read, as the file of its commit is no schema.
//
// The records of a commit that the repository does not have are left out as
// well, as their schemas are gone with it, and messages say how many. That
// is no error: nothing is wrong with these lines, and "git gc" gets a
// repository there by itself, once a snapshot with records is removed.
func List(ctx context.Context, g git.Git, out, messages io.Writer) error {
	tip, err := tipOf(ctx, g)
	if err != nil {
		return err
	}
	files, err := treeAt(ctx, g, tip)
	if err != nil || len(files.notes) == 0 {
		return err
	}
	notes := files.notes
	refs, err := refsOf(ctx, g)
	if err != nil {
		return err
	}
	// In the order of git: by the id of the commit.
	commits := slices.Sorted(maps.Keys(notes))
	var blobs strings.Builder
	for _, commit := range commits {
		for _, n := range notes[commit] {
			blobs.WriteString(n.blob + "\n")
		}
	}
	contents, err := g.WithStdin(strings.NewReader(blobs.String())).Output(ctx, "cat-file", "--batch")
	if err != nil {
		return err
	}
	// The records first: which schemas to read is known only with all of them.
	type line struct {
		commit     string
		number     int
		record     string
		schemaPath string
		err        error
	}
	var lines []line
	var sources []source
	for _, commit := range commits {
		// The lines are counted as "git notes show" has them.
		texts := make([]string, len(notes[commit]))
		for i := range texts {
			if texts[i], contents, err = nextBlob(contents); err != nil {
				return err
			}
		}
		number := 0
		for text := range strings.SplitSeq(joined(texts), "\n") {
			number++
			// "git notes append" puts an empty line before what it adds.
			if strings.TrimSpace(text) == "" {
				continue
			}
			record, schemaPath, err := parseLine(text)
			lines = append(lines, line{commit: commit, number: number, record: record, schemaPath: schemaPath, err: err})
			if at := (source{commit: commit, path: schemaPath}); err == nil && !slices.Contains(sources, at) {
				sources = append(sources, at)
			}
		}
	}
	schemas, err := schemasOf(ctx, g, sources)
	if err != nil {
		return err
	}
	invalid, gone := 0, 0
	for _, l := range lines {
		if l.err == nil {
			at := schemas[source{commit: l.commit, path: l.schemaPath}]
			if errors.Is(at.err, errNoCommit) {
				gone++
				continue
			}
			l.err = at.match(ctx, l.schemaPath, l.record)
			// Not a word on the record: the user has stopped the command.
			if ctx.Err() != nil {
				return l.err
			}
		}
		if l.err != nil {
			invalid++
			if _, err := fmt.Fprintf(messages, "%s: line %d of the note of %s: %v\n", Ref, l.number, l.commit, l.err); err != nil {
				return err
			}
			continue
		}
		entry, err := lineOf(l.commit, refs[l.commit], l.schemaPath, l.record)
		if err != nil {
			return err
		}
		if _, err := fmt.Fprintf(out, "%s\n", entry); err != nil {
			return err
		}
	}
	if gone > 0 {
		if _, err := fmt.Fprintf(messages, "%s: %s\n", Ref, goneMessage(gone)); err != nil {
			return err
		}
	}
	if invalid > 0 {
		return &InvalidError{Lines: invalid}
	}
	return nil
}

// goneMessage says that List has left out count records whose commits the
// repository does not have.
func goneMessage(count int) string {
	if count == 1 {
		return "1 record is left out, as its commit is not in this repository"
	}
	return fmt.Sprintf("%d records are left out, as their commits are not in this repository", count)
}

// nextBlob returns the first blob of what "git cat-file --batch" printed, and
// what comes after it.
func nextBlob(batch string) (blob, rest string, err error) {
	// "<object> blob <size>\n<contents>\n"
	header, rest, _ := strings.Cut(batch, "\n")
	fields := strings.Fields(header)
	if len(fields) != 3 || fields[1] != "blob" {
		return "", "", fmt.Errorf("git cat-file --batch: unexpected '%s'", git.Printable(header))
	}
	size, err := strconv.Atoi(fields[2])
	if err != nil || size > len(rest) {
		return "", "", fmt.Errorf("git cat-file --batch: unexpected '%s'", git.Printable(header))
	}
	// Output has left out the newline after the last blob.
	return rest[:size], strings.TrimPrefix(rest[size:], "\n"), nil
}
