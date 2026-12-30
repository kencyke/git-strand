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
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"iter"
	"maps"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/kencyke/git-strand/internal/git"
	"github.com/kencyke/git-strand/internal/snapshot"
)

const (
	// Ref is the ref whose notes are the records.
	Ref = "refs/notes/strand/records"
	// maxTries bounds how often a change of the notes starts again because the
	// ref has moved. Each time it has, another change went in.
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

// maxNote is the size that the note of a commit can have, which is all its
// records with the paths of their schemas. List reads every note, and has
// what it reads several times over while it checks the records: ten times the
// size of a note was measured. One record of any size would be enough to have
// List end for want of memory, for everybody who fetches it.
//
// It bounds what one note takes, and not what many notes take.
var maxNote = 100 << 20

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
	if _, err := lineOf("", "", nil, "", string(value)); err != nil {
		return "", errTooDeep
	}
	if err := checkNumbers(value); err != nil {
		return "", err
	}
	// In one form, so that what List prints is what Remove takes.
	return string(escaped(value)), nil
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
	return string(escaped(line)), err
}

// idLength is how many digits the id of a record has.
const idLength = 2 * sha256.Size

// idOf returns the id of the record whose line in a note is line, as storedOf
// returns it: the SHA-256 of the line with its newline, which is what
// "sha256sum" prints for that line of "git notes show".
//
// The id is not stored: it is the line by another name. The records of a
// commit are a set of lines, so what is one record to Add and to Fetch has
// one id, and that is the same in every repository. A program that reads
// JSON gives it back as it is, which it does not do with the record: jq
// writes 3e-4, and a string with an escape, in another way.
func idOf(line string) string {
	sum := sha256.Sum256([]byte(line + "\n"))
	return hex.EncodeToString(sum[:])
}

// ID returns the id of the record that text is, with the schema at
// schemaPath: the one that List prints for it, and that Remove takes.
func ID(schemaPath, text string) (string, error) {
	if err := CheckSchemaPath(schemaPath); err != nil {
		return "", fmt.Errorf("the schema %w", err)
	}
	record, err := Check(text)
	if err != nil {
		return "", err
	}
	line, err := storedOf(schemaPath, record)
	if err != nil {
		return "", err
	}
	return idOf(line), nil
}

// CheckID reports why id is not written as the id of a record is.
func CheckID(id string) error {
	if len(id) != idLength || strings.Trim(id, "0123456789abcdef") != "" {
		return fmt.Errorf("the id of a record has %d digits of 0-9 and a-f, as \"git strand record list\" prints it", idLength)
	}
	return nil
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
// the path of its schema next to it. Of several Adds at once, none is lost: git
// takes a new commit for the ref only if it has the one that the ref is at, and
// an Add that was too late starts again. A "git notes" command that writes the
// ref at the same moment gives no such answer, and can drop what an Add has
// just written.
//
// The records of a commit are a set. If the note has the line already, the
// same to the letter, Add writes nothing and reports that it has added none.
// Fetch, which puts the records of two repositories together, has two such
// lines as one, as "git notes merge -s cat_sort_uniq" has them: with a second
// line, how many there are would depend on which repository pushed first.
//
// Nothing else in the notes changes: the note stays at its path, a new one
// goes where no file is, and every other file is left where it is.
//
// A note has maxNote bytes at most: Add fails for a record that the note of
// the commit has no room for.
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
	commit, err := commitOf(ctx, g, commitish)
	if err != nil {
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
	err = update(ctx, g, func(tip string) error {
		added = false
		files, err := treeAt(ctx, g, tip)
		if err != nil {
			return err
		}
		existing := files.notes[commit]
		// A note that is too large is not read, as in List.
		sizes, err := sizesOf(ctx, g, [][]note{existing})
		if err != nil {
			return err
		}
		if sizes[0] > maxNote {
			return fmt.Errorf("the note of commit %s has %d bytes, and a note has at most %d", commit, sizes[0], maxNote)
		}
		content, err := contentOf(ctx, g, existing)
		if err != nil {
			return err
		}
		// Also the line of an Add that was faster, which this one starts
		// again for.
		for has := range strings.SplitSeq(content, "\n") {
			if isLine(has, line) {
				return nil
			}
		}
		lines := line
		if content != "" {
			lines = content + "\n" + lines
		}
		// With the newline at its end, as write has it.
		if size := len(lines) + 1; size > maxNote {
			return fmt.Errorf("with the record, the note of commit %s would have %d bytes, and a note has at most %d", commit, size, maxNote)
		}
		c := notesCommit{tip: tip, message: "Notes added by 'git strand record add'"}
		if err := c.write(files.places(), commit, existing, lines); err != nil {
			return err
		}
		added = true
		return c.make(ctx, g)
	})
	return added && err == nil, err
}

// isLine reports whether has, a line of a note, is the record whose line is
// line, as storedOf returns it.
//
// A line of "git notes" can have a character as it is that Check has as an
// escape. With one below U+0020 the line is no JSON, and so no record to
// List: the commit does not have the record then.
func isLine(has, line string) bool {
	if has == line {
		return true
	}
	if string(escaped([]byte(has))) != line {
		return false
	}
	_, _, err := parseLine(has)
	return err == nil
}

// commitOf returns the id of the commit that commitish names, and shows what
// git warns of the name.
func commitOf(ctx context.Context, g git.Git, commitish string) (string, error) {
	commit, err := g.Output(ctx, "rev-parse", "--verify", "--quiet", "--end-of-options", commitish+"^{commit}")
	if git.ExitedWith(err, 1) {
		return "", &noCommitError{commitish}
	} else if err != nil {
		return "", err
	}
	// Once more for what git warns of the name, as that it is one of two refs
	// and not the one that the user may mean: --quiet, which has the exit
	// status say that there is no such commit, leaves the warnings out.
	_, err = g.OutputWithWarnings(ctx, "rev-parse", "--verify", "--end-of-options", commitish+"^{commit}")
	return commit, err
}

// noCommitError reports that a name is that of no commit.
type noCommitError struct{ commitish string }

// The name is that of the user, and with ListOf it is what another program
// has written: a terminal acts on what such a text can have.
func (e *noCommitError) Error() string {
	return fmt.Sprintf("'%s' names no commit", git.Printable(e.commitish))
}

// contentOf returns the text of the one note that git reads notes as, those of
// one object, without its last newline, which a note may also lack.
func contentOf(ctx context.Context, g git.Git, notes []note) (string, error) {
	texts := make([]string, len(notes))
	for i, n := range notes {
		var err error
		if texts[i], err = g.Output(ctx, "cat-file", "blob", n.blob); err != nil {
			return "", err
		}
	}
	return joined(texts), nil
}

// sizesOf returns the size of each note of notes: the files that git reads
// as the one note of an object, added up. A file that the repository does not
// have counts as nothing: to read it is what fails.
func sizesOf(ctx context.Context, g git.Git, notes [][]note) ([]int, error) {
	var blobs strings.Builder
	count := 0
	for _, files := range notes {
		for _, n := range files {
			blobs.WriteString(n.blob + "\n")
			count++
		}
	}
	sizes := make([]int, len(notes))
	if count == 0 {
		return sizes, nil
	}
	answers, err := batchCheck(ctx, g, blobs.String(), count)
	if err != nil {
		return nil, err
	}
	for i, files := range notes {
		for range files {
			_, _, size, _ := objectOf(answers[0])
			sizes[i] += size
			answers = answers[1:]
		}
	}
	return sizes, nil
}

// update has try make a commit of the notes on top of tip, the commit that Ref
// is at, which is empty if there is no Ref. If Ref has moved by the time that
// the commit is made, git refuses it, and try is called again.
func update(ctx context.Context, g git.Git, try func(tip string) error) error {
	for range maxTries {
		tip, err := tipOf(ctx, g)
		if err != nil {
			return err
		}
		err = try(tip)
		if _, refused := errors.AsType[*writeError](err); !refused {
			return err
		}
		// git says the same for a ref that has moved as for all else that
		// keeps it from updating one.
		if now, tipErr := tipOf(ctx, g); tipErr != nil || now == tip {
			return err
		}
	}
	return fmt.Errorf("%s has moved %d times while it was to be changed", Ref, maxTries)
}

// writeError reports that git has not moved Ref.
type writeError struct{ err error }

func (e *writeError) Error() string { return e.err.Error() }
func (e *writeError) Unwrap() error { return e.err }

// notesCommit is a commit of the notes that is to be made on top of tip.
type notesCommit struct {
	tip string
	// merged is another commit of notes that the commit merges, if any.
	merged  string
	message string
	// deleted are the paths of the files that go. A path in changes can be
	// among them: the file is there then.
	deleted []string
	changes []fileChange
}

// fileChange is a file of a notesCommit: an object that git has, with its
// mode, or a file with the text.
type fileChange struct {
	path         string
	mode, object string
	text         string
}

// write has the commit have lines, without the last newline, as the note of
// object, for which the tree has the notes existing. Without lines, the note
// goes.
//
// The note stays where it is. If the object has more than one, the first has
// them all from now on.
func (c *notesCommit) write(p *places, object string, existing []note, lines string) error {
	for i, n := range existing {
		if i > 0 || lines == "" {
			c.deleted = append(c.deleted, n.path)
		}
	}
	if lines == "" {
		return nil
	}
	var at string
	if len(existing) > 0 {
		at = existing[0].path
	} else {
		var err error
		if at, err = p.forNote(object); err != nil {
			return err
		}
	}
	c.changes = append(c.changes, fileChange{path: at, text: lines + "\n"})
	return nil
}

// make makes the commit and moves Ref to it. It returns a writeError if git
// has not, as it does if Ref is no longer at the tip.
func (c *notesCommit) make(ctx context.Context, g git.Git) error {
	// Whoever runs the command is the committer.
	committer, err := g.Output(ctx, "var", "GIT_COMMITTER_IDENT")
	if err != nil {
		return err
	}
	_, err = g.WithStdin(strings.NewReader(c.importStream(committer))).Output(ctx, "fast-import", "--quiet", "--date-format=raw")
	if err != nil {
		return &writeError{err}
	}
	return nil
}

// importStream returns what has "git fast-import" make the commit and move Ref
// to it. Without --force, it does that only while Ref is at a commit that the
// new one comes after, or does not exist: a commit that another command has
// made on top of the tip is none of these.
//
// A file is named by its path ("M"), and not as the note of its commit ("N").
// Told of a note, fast-import puts all notes as deep in directories as their
// number has it, and moves them once that changes, at 256 notes. It takes more
// for a note than git does: a symbolic link, a submodule, a file in a
// directory of four digits. Where two files end at one path, one is gone: the
// second note that a commit has at another depth, or the note of a commit for
// such a file. Named by its path, the file is all that changes.
func (c *notesCommit) importStream(committer string) string {
	message := c.message + "\n"
	var b strings.Builder
	fmt.Fprintf(&b, "commit %s\n", Ref)
	fmt.Fprintf(&b, "committer %s\n", committer)
	fmt.Fprintf(&b, "data %d\n%s", len(message), message)
	if c.tip != "" {
		fmt.Fprintf(&b, "from %s\n", c.tip)
	}
	if c.merged != "" {
		fmt.Fprintf(&b, "merge %s\n", c.merged)
	}
	for _, path := range c.deleted {
		fmt.Fprintf(&b, "D %s\n", importPath(path))
	}
	for _, f := range c.changes {
		if f.object != "" {
			fmt.Fprintf(&b, "M %s %s %s\n", f.mode, f.object, importPath(f.path))
			continue
		}
		fmt.Fprintf(&b, "M 100644 inline %s\n", importPath(f.path))
		fmt.Fprintf(&b, "data %d\n%s\n", len(f.text), f.text)
	}
	return b.String()
}

// importPath returns path as fast-import takes it: in quotes if it starts with
// one or has a newline.
func importPath(path string) string {
	if !strings.HasPrefix(path, `"`) && !strings.Contains(path, "\n") {
		return path
	}
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`).Replace(path) + `"`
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
	// others are the files that are no notes, by their paths.
	others map[string]fileChange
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
	files := tree{notes: make(map[string][]note, len(entries)), others: make(map[string]fileChange)}
	for _, entry := range entries {
		// "<mode> <type> <object>\t<path>"
		meta, path, _ := strings.Cut(entry, "\t")
		fields := strings.Fields(meta)
		if len(fields) != 3 {
			return tree{}, fmt.Errorf("git ls-tree: unexpected '%s'", git.Printable(entry))
		}
		// A note is a file. A symbolic link is a blob as well, and none to git.
		if fields[1] == "blob" && strings.HasPrefix(fields[0], "100") {
			if object, ok := objectOfNote(path, len(tip)); ok {
				files.notes[object] = append(files.notes[object], note{path: path, blob: fields[2]})
				continue
			}
		}
		files.others[path] = fileChange{path: path, mode: fields[0], object: fields[2]}
	}
	return files, nil
}

// places tells where a new file can go in a tree.
type places struct {
	files, directories map[string]bool
	// notes is how many of the files are notes.
	notes int
}

func (t tree) places() *places {
	p := &places{files: make(map[string]bool), directories: make(map[string]bool)}
	for of := range maps.Values(t.notes) {
		for _, n := range of {
			p.take(n.path)
			p.notes++
		}
	}
	for path := range t.others {
		p.take(path)
	}
	return p
}

// take has the tree have a file at path.
func (p *places) take(path string) {
	p.files[path] = true
	for directory := range directoriesOf(path) {
		p.directories[directory] = true
	}
}

// isFree reports whether the tree has nothing at path, and no file where a
// directory of it would be.
func (p *places) isFree(path string) bool {
	if p.files[path] || p.directories[path] {
		return false
	}
	for directory := range directoriesOf(path) {
		if p.files[directory] {
			return false
		}
	}
	return true
}

// directoriesOf returns the directories that the file at path is in.
func directoriesOf(path string) iter.Seq[string] {
	return func(yield func(string) bool) {
		for directory, _, below := strings.CutLast(path, "/"); below; directory, _, below = strings.CutLast(directory, "/") {
			if !yield(directory) {
				return
			}
		}
	}
}

// forNote takes a place for the note of object, which has none, and returns
// its path: the id, in directories by the number of notes.
//
// If a file is there, which is no note, or one where a directory would be,
// the note goes to another depth. git would put a note in place of such a
// file. A file that nobody asked about is left here.
func (p *places) forNote(object string) (string, error) {
	paths := []string{object, object[:2] + "/" + object[2:], object[:2] + "/" + object[2:4] + "/" + object[4:]}
	first := 0
	switch {
	case p.notes >= veryManyNotes:
		first = 2
	case p.notes >= manyNotes:
		first = 1
	}
	for _, path := range slices.Concat(paths[first:first+1], paths) {
		if p.isFree(path) {
			p.take(path)
			p.notes++
			return path, nil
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
	ID     string         `json:"id"`
	Refs   []string       `json:"refs"`
	Schema string         `json:"schema"`
	Record jsontext.Value `json:"record"`
}

// lineOf returns the line that List prints for the record with id of commit,
// which refs are, without its newline.
func lineOf(commit, id string, refs []string, schemaPath, record string) ([]byte, error) {
	line, err := json.Marshal(listed{Commit: commit, ID: id, Refs: refs, Schema: schemaPath, Record: jsontext.Value(record)}, jsontext.PreserveRawStrings(true))
	return escaped(line), err
}

// actedOn reports whether a terminal does something with r other than to show
// it: a control character, or one that turns the direction of the text.
func actedOn(r rune) bool {
	return unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r)
}

// escaped returns text, which is JSON, with each character that a terminal
// acts on written as an escape. That is the same JSON to whoever reads it.
//
// JSON has U+007F and U+0080 to U+009F in a string as they are, and a terminal
// takes some of these for the start of a command, as U+009B: a record of
// somebody else could clear the screen of whoever lists it, or show its
// letters in another order. Check returns a record in this form, so Add stores
// it so, and List prints a line of "git notes" in it as well.
func escaped(text []byte) []byte {
	if !bytes.ContainsFunc(text, actedOn) {
		return text
	}
	out := make([]byte, 0, len(text)+16)
	for len(text) > 0 {
		r, size := utf8.DecodeRune(text)
		if actedOn(r) {
			out = fmt.Appendf(out, `\u%04x`, r)
		} else {
			out = append(out, text[:size]...)
		}
		text = text[size:]
	}
	return out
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
		if !snapshot.IsPlainName(ref) {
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

// InvalidError reports that List found lines that are no records, or notes
// that are too large to read.
type InvalidError struct {
	Lines int
	Notes int
}

func (e *InvalidError) Error() string {
	var found []string
	switch {
	case e.Lines == 1:
		found = append(found, "1 line that is no record")
	case e.Lines > 1:
		found = append(found, fmt.Sprintf("%d lines that are no records", e.Lines))
	}
	switch {
	case e.Notes == 1:
		found = append(found, "1 note that is too large")
	case e.Notes > 1:
		found = append(found, fmt.Sprintf("%d notes that are too large", e.Notes))
	}
	return Ref + " has " + strings.Join(found, ", and ")
}

// List writes every record to out as a line of JSON: an object with the
// commit that the record is on, the id of the record, the refs that are this
// commit, as refsOf has them, the path of the schema of the record, and the
// record itself.
//
// A record that the note of a commit has on two lines, as one that "git
// notes" has written in another way, is written once: the records of a commit
// are a set, and Remove takes both lines out by the one id.
//
// "git notes" writes any text. A line that is none as Add writes them is
// named in messages and left out, and List returns an InvalidError once all
// records are written. So is a record that is not what its schema says, or
// whose schema cannot be read, as the file of its commit is no schema. Each
// is named with the id that Remove takes for it: that of the record, or that
// of the line as it is.
//
// The records of a commit that the repository does not have are left out as
// well, as their schemas are gone with it, and messages say how many. That
// is no error: nothing is wrong with these lines, and "git gc" gets a
// repository there by itself, once a snapshot with records is removed.
//
// A note of more than maxNote bytes is not read: it is named in messages, and
// counted in the InvalidError. Add makes no such note. A merge of the notes of
// two repositories can, and so can "git notes".
func List(ctx context.Context, g git.Git, out, messages io.Writer) error {
	return list(ctx, g, nil, out, messages)
}

// ListOf is List for the commits that commitishes name: it writes their
// records and no others, and reads no other note. A name of no commit is an
// error, and nothing is written then.
//
// Without a name it writes nothing. That is what tells it from List: the
// names can be what another command has found, as the commits of a range,
// and a range without commits is not all commits.
func ListOf(ctx context.Context, g git.Git, commitishes []string, out, messages io.Writer) error {
	// The names first: one that is no commit is an error where there are no
	// records as well.
	wanted, err := commitsOf(ctx, g, commitishes)
	if err != nil {
		return err
	}
	return list(ctx, g, wanted, out, messages)
}

// commitsOf returns the ids of the commits that commitishes name, and shows
// what git warns of the names. It asks this repository alone, as List does
// for the commits of the records.
//
// One git reads all names: there can be as many as a range has commits, and a
// git for each of them takes longer than to list every record.
func commitsOf(ctx context.Context, g git.Git, commitishes []string) (map[string]bool, error) {
	commits := make(map[string]bool, len(commitishes))
	if len(commitishes) == 0 {
		return commits, nil
	}
	var names strings.Builder
	for _, commitish := range commitishes {
		// A line is a name to "git cat-file --batch-check".
		if strings.ContainsAny(commitish, "\n\x00") {
			return nil, &noCommitError{commitish}
		}
		names.WriteString(commitish + "^{commit}\n")
	}
	g = g.WithoutLazyFetch()
	answers, err := batchCheck(ctx, g, names.String(), len(commitishes))
	if err != nil {
		return nil, err
	}
	for i, answer := range answers {
		id, kind, _, there := objectOf(answer)
		if !there || kind != "commit" {
			return nil, &noCommitError{commitishes[i]}
		}
		commits[id] = true
	}
	// Once more for what git warns of a name, as that it is one of two refs.
	// It says why a name is no commit in the same place, which the error
	// above has said.
	if _, err := g.WithStdin(strings.NewReader(names.String())).OutputWithWarnings(ctx, "cat-file", "--batch-check"); err != nil {
		return nil, err
	}
	return commits, nil
}

// list writes the records of the commits in wanted, which are all commits if
// wanted is nil, as List has it.
func list(ctx context.Context, g git.Git, wanted map[string]bool, out, messages io.Writer) error {
	tip, err := tipOf(ctx, g)
	if err != nil {
		return err
	}
	files, err := treeAt(ctx, g, tip)
	if err != nil {
		return err
	}
	notes := files.notes
	if wanted != nil {
		maps.DeleteFunc(notes, func(commit string, _ []note) bool { return !wanted[commit] })
	}
	if len(notes) == 0 {
		return nil
	}
	refs, err := refsOf(ctx, g)
	if err != nil {
		return err
	}
	// In the order of git: by the id of the commit.
	commits := slices.Sorted(maps.Keys(notes))
	ofCommits := make([][]note, len(commits))
	for i, commit := range commits {
		ofCommits[i] = notes[commit]
	}
	sizes, err := sizesOf(ctx, g, ofCommits)
	if err != nil {
		return err
	}
	var blobs strings.Builder
	for i, commit := range commits {
		if sizes[i] > maxNote {
			continue
		}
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
		// id is the id of the record, and for a line that is no record that
		// of the line as it is: what Remove takes for it.
		id       string
		isRecord bool
		err      error
		// tooLarge is the size of the note if it is not read. There is no
		// line then.
		tooLarge int
	}
	var lines []line
	var sources []source
	// Each commit with records is a source, so to look through sources for
	// every record would take the square of their number.
	seen := make(map[source]bool)
	for i, commit := range commits {
		if sizes[i] > maxNote {
			lines = append(lines, line{commit: commit, tooLarge: sizes[i]})
			continue
		}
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
			id, isRecord := idOf(text), false
			if err == nil {
				// As Add would store it, which a line of "git notes" need
				// not be: Remove finds the record by this id.
				var stored string
				if stored, err = storedOf(schemaPath, record); err == nil {
					id, isRecord = idOf(stored), true
				}
			}
			lines = append(lines, line{commit: commit, number: number, record: record, schemaPath: schemaPath, id: id, isRecord: isRecord, err: err})
			if at := (source{commit: commit, path: schemaPath}); err == nil && !seen[at] {
				seen[at] = true
				sources = append(sources, at)
			}
		}
	}
	schemas, err := schemasOf(ctx, g, sources)
	if err != nil {
		return err
	}
	invalid, large, gone := 0, 0, 0
	// How many checks with a schema were given up. After maxGivenUp, each
	// further record of that schema would take as long, next to the checks
	// that still run. One is not enough to tell: a record can be the one
	// that takes long, with a schema that is quick for all others.
	givenUp := map[*jsonschema.Schema]int{}
	// The records that are written, by commit and id.
	written := make(map[[2]string]bool, len(lines))
	for _, l := range lines {
		if l.tooLarge > 0 {
			large++
			if _, err := fmt.Fprintf(messages, "%s: the note of %s has %d bytes, and a note has at most %d: its records are left out\n", Ref, l.commit, l.tooLarge, maxNote); err != nil {
				return err
			}
			continue
		}
		if l.err == nil {
			at := schemas[source{commit: l.commit, path: l.schemaPath}]
			if errors.Is(at.err, errNoCommit) {
				gone++
				continue
			}
			if at.compiled != nil && givenUp[at.compiled] >= maxGivenUp {
				l.err = notChecked(l.schemaPath)
			} else {
				l.err = at.match(ctx, l.schemaPath, l.record)
				// Not a word on the record: the user has stopped the command.
				if ctx.Err() != nil {
					return l.err
				}
				if errors.Is(l.err, errTooLong) {
					givenUp[at.compiled]++
				}
			}
		}
		if l.err != nil {
			invalid++
			// With the id that takes it out. To have the user work it out
			// goes wrong for the last line of a note without a newline at
			// its end, and for a line that is counted wrongly.
			what := "line"
			if l.isRecord {
				what = "record"
			}
			at := fmt.Sprintf("line %d of the note of %s (%s %s)", l.number, l.commit, what, l.id)
			if _, err := fmt.Fprintf(messages, "%s: %s: %v\n", Ref, at, l.err); err != nil {
				return err
			}
			continue
		}
		if written[[2]string{l.commit, l.id}] {
			continue
		}
		written[[2]string{l.commit, l.id}] = true
		entry, err := lineOf(l.commit, l.id, refs[l.commit], l.schemaPath, l.record)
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
	if invalid > 0 || large > 0 {
		return &InvalidError{Lines: invalid, Notes: large}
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
	if err != nil || size < 0 || size > len(rest) {
		return "", "", fmt.Errorf("git cat-file --batch: unexpected '%s'", git.Printable(header))
	}
	// Output has left out the newline after the last blob.
	return rest[:size], strings.TrimPrefix(rest[size:], "\n"), nil
}
