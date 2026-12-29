package record

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"maps"
	"math"
	"math/big"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"go.yaml.in/yaml/v4"

	"github.com/kencyke/git-strand/internal/git"
)

const (
	// maxSchema is the size that a schema can have. Whoever adds a record
	// names its schema, and so could have any file of its commit read.
	maxSchema = 1 << 20
	// maxReasons is how many places a MismatchError names. A record with a
	// long array can differ from its schema in every element.
	maxReasons = 3
	// schemaBase is what a reference in a schema is relative to. Nothing is
	// there, so that a reference to another document is one that fails.
	schemaBase = "git-strand:///"
	schemaURL  = schemaBase + "schema"
	// keyDraft is the name in a schema that says which draft it is written in.
	keyDraft = "$schema"
)

// checkLimit is how long the check of one record can take, and the reading of
// one schema. A session of an agent has nobody who interrupts it: without the
// limit, one schema that somebody has pushed keeps every session from the
// records, for good.
var checkLimit = 10 * time.Second

// maxGivenUp is after how many checks that were given up List checks no
// further record with the same schema.
const maxGivenUp = 2

// errTooLong is why work has not ended: within has given it up.
var errTooLong = errors.New("not ended in time")

// drafts are the values of "$schema" in a schema, by what is left of them
// without "http://" or "https://" and without an empty fragment. The name
// that stands for the newest draft is not among them: what it means changes.
var drafts = []string{
	"json-schema.org/draft/2020-12/schema",
	"json-schema.org/draft/2019-09/schema",
	"json-schema.org/draft-07/schema",
	"json-schema.org/draft-06/schema",
	"json-schema.org/draft-04/schema",
}

// draftNames says which drafts there are, for a message.
const draftNames = `"https://json-schema.org/draft/2020-12/schema", or that of draft 2019-09, 7, 6 or 4`

// whyNoSchemaPath says why path cannot name the schema of a record, and
// nothing if it can: see CheckSchemaPath.
func whyNoSchemaPath(path string) string {
	if path == "" {
		return "is empty"
	}
	for part := range strings.SplitSeq(path, "/") {
		switch part {
		case "":
			return "has an empty part"
		case ".", "..":
			return fmt.Sprintf("has the part '%s'", part)
		}
	}
	// A name that git reads from a line ends where the line does.
	if strings.ContainsFunc(path, unicode.IsControl) {
		return "has a control character"
	}
	// And a line of a note is JSON, which has no other text.
	if !utf8.ValidString(path) {
		return "is no UTF-8"
	}
	return ""
}

// isYAML reports whether the schema at path is read as YAML.
func isYAML(path string) bool {
	return strings.HasSuffix(path, ".yaml") || strings.HasSuffix(path, ".yml")
}

// MismatchError reports that a record is not what its schema says.
type MismatchError struct {
	// Path is the schema, as it was named for the record.
	Path string
	// Reasons say where the record differs, and how.
	Reasons string
}

func (e *MismatchError) Error() string {
	return fmt.Sprintf("does not match %s: %s", git.Printable(e.Path), e.Reasons)
}

// SchemaError reports that the schema of a record cannot be used.
type SchemaError struct {
	Path string
	Why  string
	// cause is errTooLong where a check with the schema was given up.
	cause error
}

func (e *SchemaError) Error() string {
	return fmt.Sprintf("schema '%s': %s", git.Printable(e.Path), e.Why)
}

func (e *SchemaError) Unwrap() error { return e.cause }

// notChecked is why a record is not checked: the checks of maxGivenUp others
// with the same schema were given up, and still run.
func notChecked(path string) error {
	return &SchemaError{Path: path, Why: fmt.Sprintf("the checks of %d records with it have not ended, and this one is not checked", maxGivenUp), cause: errTooLong}
}

// errNoCommit is why a source has no schema where git does not have its
// commit: the notes were fetched and the commit was not, or git has pruned
// it. Whether a record of it is what its schema says is not known then.
var errNoCommit = errors.New("the commit is not in this repository")

// source is where a schema is: a file of a commit.
type source struct {
	commit string
	path   string
}

// schema is what a source has: a schema to match records with, or the reason
// why there is none.
type schema struct {
	compiled *jsonschema.Schema
	err      error
}

// match reports how record, whose schema is the one at path, differs from it.
func (s schema) match(ctx context.Context, path, record string) error {
	if s.err != nil {
		return &SchemaError{Path: path, Why: s.err.Error()}
	}
	// With its numbers as they are written, as the schema has its own.
	value, err := jsonschema.UnmarshalJSON(strings.NewReader(record))
	if err != nil {
		return err
	}
	_, err = within(ctx, func() (struct{}, error) {
		err := s.compiled.Validate(value)
		// To say what differs takes its time as well, with many numbers.
		if failed, ok := errors.AsType[*jsonschema.ValidationError](err); ok {
			err = &MismatchError{Path: path, Reasons: reasonsOf(failed)}
		}
		return struct{}{}, err
	})
	if errors.Is(err, errTooLong) {
		return &SchemaError{Path: path, Why: fmt.Sprintf("the check of a record with it has not ended after %s", checkLimit), cause: errTooLong}
	}
	return err
}

// within returns what work returns, or the reason why ctx is done if that
// comes first, or errTooLong if checkLimit does. The library takes no context,
// and a schema can be written so that the check of a record does not end while
// anyone waits: a few lines that each refer to the next one twice double the
// work with every line. Without this, the user's interrupt would end nothing.
//
// Work that is given up goes on until the program ends, and takes a processor
// until then: nothing stops it.
//
// If work panics, that is the error. Nothing could recover it from here
// otherwise, and List would end at one record without a word on the others.
func within[T any](ctx context.Context, work func() (T, error)) (T, error) {
	type outcome struct {
		value T
		err   error
	}
	done := make(chan outcome, 1)
	go func() {
		defer func() {
			if failure := recover(); failure != nil {
				done <- outcome{err: fmt.Errorf("the check has failed, which is a mistake in git-strand or in what it is built with: %v", failure)}
			}
		}()
		value, err := work()
		done <- outcome{value: value, err: err}
	}()
	// The cause tells the limit from the end of ctx.
	limited, cancel := context.WithTimeoutCause(ctx, checkLimit, errTooLong)
	defer cancel()
	select {
	case o := <-done:
		return o.value, o.err
	case <-limited.Done():
		var none T
		return none, context.Cause(limited)
	}
}

// reasonsOf returns where a value differs from a schema, on one line: the
// places at the end of what the library found, each as "at '/metrics/loss':
// minimum: got -1, want 0". The place is a JSON pointer into the value.
func reasonsOf(failed *jsonschema.ValidationError) string {
	var reasons []string
	var collect func(*jsonschema.ValidationError)
	collect = func(e *jsonschema.ValidationError) {
		if len(e.Causes) == 0 {
			reasons = append(reasons, e.Error())
			return
		}
		for _, cause := range e.Causes {
			collect(cause)
		}
	}
	collect(failed)
	// The library goes through an object in no order.
	slices.Sort(reasons)
	reasons = slices.Compact(reasons)
	more := ""
	if len(reasons) > maxReasons {
		more = fmt.Sprintf("; and %d more", len(reasons)-maxReasons)
		reasons = reasons[:maxReasons]
	}
	return git.Printable(strings.Join(reasons, "; ") + more)
}

// schemasOf returns the schema of each of sources. A file is compiled once,
// however many commits have it.
func schemasOf(ctx context.Context, g git.Git, sources []source) (map[source]schema, error) {
	if len(sources) == 0 {
		return nil, nil
	}
	// Whether the object is there, and whether it is a commit, is asked on
	// its own: git says the same of a file that a commit lacks as of a file
	// of a commit that is not there, and reads a file of a tag or of a tree
	// as well. The commit that a tag names has a note of its own.
	//
	// And it is asked first, of the repository alone. A partial clone would
	// go to its remote for each object that it lacks, with one fetch for each
	// name, and a commit that is not here is one whose records List leaves
	// out. The file of a commit that is here is fetched if it has to be, as
	// for any other command that reads it.
	var commits []string
	var names strings.Builder
	asked := make(map[string]bool, len(sources))
	for _, s := range sources {
		if !asked[s.commit] {
			asked[s.commit] = true
			commits = append(commits, s.commit)
			names.WriteString(s.commit + "\n")
		}
	}
	answers, err := batchCheck(ctx, g.WithoutLazyFetch(), names.String(), len(commits))
	if err != nil {
		return nil, err
	}
	schemas := make(map[source]schema, len(sources))
	noCommit := make(map[string]error, len(commits))
	for i, commit := range commits {
		_, kind, _, there := objectOf(answers[i])
		switch {
		case !there:
			noCommit[commit] = errNoCommit
		case kind != "commit":
			noCommit[commit] = fmt.Errorf("the note is on a %s, and a schema is a file of a commit", kind)
		}
	}
	var files []source
	names.Reset()
	for _, s := range sources {
		if err := noCommit[s.commit]; err != nil {
			schemas[s] = schema{err: err}
			continue
		}
		files = append(files, s)
		fmt.Fprintf(&names, "%s:%s\n", s.commit, s.path)
	}
	if len(files) == 0 {
		return schemas, nil
	}
	if answers, err = batchCheck(ctx, g, names.String(), len(files)); err != nil {
		return nil, err
	}
	blobs := make(map[source]string, len(files))
	var wanted []string
	for i, s := range files {
		id, kind, size, there := objectOf(answers[i])
		switch {
		case !there:
			schemas[s] = schema{err: errors.New("the commit has no such file")}
		case kind != "blob":
			schemas[s] = schema{err: errors.New("it is no file in the commit")}
		case size > maxSchema:
			schemas[s] = schema{err: fmt.Errorf("it has %d bytes, and a schema has at most %d", size, maxSchema)}
		default:
			blobs[s] = id
			if !slices.Contains(wanted, id) {
				wanted = append(wanted, id)
			}
		}
	}
	if len(wanted) == 0 {
		return schemas, nil
	}
	contents, err := g.WithStdin(strings.NewReader(strings.Join(wanted, "\n")+"\n")).Output(ctx, "cat-file", "--batch")
	if err != nil {
		return nil, err
	}
	texts := make(map[string]string, len(wanted))
	for _, id := range wanted {
		if texts[id], contents, err = nextBlob(contents); err != nil {
			return nil, err
		}
	}
	// A file is YAML or JSON by its name, and two names can be one file.
	type format struct {
		blob string
		yaml bool
	}
	compiled := make(map[format]schema, len(wanted))
	for s, id := range blobs {
		as := format{blob: id, yaml: isYAML(s.path)}
		if _, ok := compiled[as]; !ok {
			c, err := within(ctx, func() (*jsonschema.Schema, error) { return compile(texts[id], as.yaml) })
			if ctx.Err() != nil {
				return nil, err
			}
			if errors.Is(err, errTooLong) {
				err = fmt.Errorf("to read it has not ended after %s", checkLimit)
			}
			compiled[as] = schema{compiled: c, err: err}
		}
		schemas[s] = compiled[as]
	}
	return schemas, nil
}

// batchCheck returns what "git cat-file --batch-check" says of each of the
// count names, which are the lines of names.
func batchCheck(ctx context.Context, g git.Git, names string, count int) ([]string, error) {
	out, err := g.WithStdin(strings.NewReader(names)).Output(ctx, "cat-file", "--batch-check")
	if err != nil {
		return nil, err
	}
	answers := strings.Split(out, "\n")
	if len(answers) != count {
		return nil, fmt.Errorf("git cat-file --batch-check: %d answers to %d names", len(answers), count)
	}
	return answers, nil
}

// objectOf reads an answer of "git cat-file --batch-check": "<object> <type>
// <size>", or the name that was asked for and that it is missing.
func objectOf(answer string) (id, kind string, size int, there bool) {
	fields := strings.Fields(answer)
	if len(fields) != 3 || strings.HasSuffix(answer, " missing") {
		return "", "", 0, false
	}
	size, err := strconv.Atoi(fields[2])
	if err != nil {
		return "", "", 0, false
	}
	return fields[0], fields[1], size, true
}

// noDocuments is what a schema loads other documents with: none.
type noDocuments struct{}

func (noDocuments) Load(url string) (any, error) {
	return nil, errors.New("a schema is one file")
}

// compile returns the schema that text is. It reports why text is none.
//
// A schema is one JSON object, or the YAML of one, with a "$schema" that names
// its draft. It can refer to its own parts and to the schema of a draft, which
// the library has, and to nothing else: no file and no URL is read.
func compile(text string, fromYAML bool) (*jsonschema.Schema, error) {
	if fromYAML {
		converted, err := yamlToJSON(text)
		if err != nil {
			return nil, err
		}
		text = converted
	}
	value := jsontext.Value(text)
	// A name that is there twice is refused, as in a record.
	if err := value.Format(jsontext.PreserveRawStrings(true)); err != nil {
		return nil, fmt.Errorf("it is not one JSON value: %w", syntax(err))
	}
	if value.Kind() != '{' {
		return nil, fmt.Errorf("a schema is an object, and this is %s", kindOf(value))
	}
	// A limit that is such a number would be none, without a word.
	if err := checkNumbers(value); err != nil {
		return nil, err
	}
	var members map[string]jsontext.Value
	if err := json.Unmarshal(value, &members); err != nil {
		return nil, err
	}
	if err := checkDraft(members[keyDraft]); err != nil {
		return nil, err
	}
	document, err := jsonschema.UnmarshalJSON(strings.NewReader(string(value)))
	if err != nil {
		return nil, err
	}
	compiler := jsonschema.NewCompiler()
	compiler.UseLoader(noDocuments{})
	if err := compiler.AddResource(schemaURL, document); err != nil {
		return nil, err
	}
	compiled, err := compiler.Compile(schemaURL)
	if err != nil {
		return nil, compileError(err)
	}
	return compiled, nil
}

// checkDraft reports why value, the "$schema" of a schema, names no draft.
// Without one, a schema means what the validator at hand takes it for, and
// validators differ.
func checkDraft(value jsontext.Value) error {
	if value == nil {
		return fmt.Errorf(`it has no "%s", which has to name the draft: %s`, keyDraft, draftNames)
	}
	if value.Kind() == '"' {
		var name string
		if err := json.Unmarshal(value, &name); err != nil {
			return err
		}
		rest, secure := strings.CutPrefix(name, "https://")
		plain := false
		if !secure {
			rest, plain = strings.CutPrefix(name, "http://")
		}
		if (secure || plain) && slices.Contains(drafts, strings.TrimSuffix(rest, "#")) {
			return nil
		}
	}
	return fmt.Errorf(`its "%s" is %s, and has to name the draft: %s`, keyDraft, git.Printable(string(value)), draftNames)
}

// compileError returns err, which the library gave for a schema, as a message
// without the URL that the schema was compiled at.
func compileError(err error) error {
	if loading, ok := errors.AsType[*jsonschema.LoadURLError](err); ok {
		return fmt.Errorf("it refers to another document, '%s', and a schema is one file", git.Printable(strings.TrimPrefix(loading.URL, schemaBase)))
	}
	if invalid, ok := errors.AsType[*jsonschema.SchemaValidationError](err); ok {
		if failed, ok := errors.AsType[*jsonschema.ValidationError](invalid.Err); ok {
			return fmt.Errorf("it is no schema of its draft: %s", reasonsOf(failed))
		}
	}
	return errors.New(git.Printable(strings.ReplaceAll(err.Error(), schemaURL, "")))
}

// yamlToJSON returns the JSON of the YAML document text. YAML has what JSON
// lacks: text with one of these is refused, and not turned into something
// else.
func yamlToJSON(text string) (string, error) {
	var document any
	// One document, and no key twice in a mapping.
	if err := yaml.Load([]byte(text), &document); err != nil {
		return "", fmt.Errorf("it is no YAML: %s", git.Printable(err.Error()))
	}
	if err := checkJSONValue(document, ""); err != nil {
		return "", err
	}
	// The numbers as they are written are only in the nodes.
	var node yaml.Node
	if err := yaml.Load([]byte(text), &node); err != nil {
		return "", fmt.Errorf("it is no YAML: %s", git.Printable(err.Error()))
	}
	if err := checkYAMLNumbers(&node); err != nil {
		return "", err
	}
	out, err := json.Marshal(document)
	if err != nil {
		return "", err
	}
	return string(out), nil
}

// checkYAMLNumbers reports the first number in node that YAML is not read with
// as it is written. The library has a float64 for each number that is no
// integer of 64 bits: one with more digits becomes another number, and one
// that is too close to 0 becomes 0. One that is too large becomes a string.
func checkYAMLNumbers(node *yaml.Node) error {
	if node.Kind == yaml.ScalarNode && !yamlNumberStays(node) {
		return fmt.Errorf("the number %s in line %d is not read from YAML as it is written; put it in quotes for a string, or write the schema in JSON", git.Printable(shortened(node.Value)), node.Line)
	}
	// What an alias stands for is in the tree where its anchor is.
	for _, child := range node.Content {
		if err := checkYAMLNumbers(child); err != nil {
			return err
		}
	}
	return nil
}

// yamlNumberStays reports whether the scalar node, if it is written as a
// number, has that value once it is read.
func yamlNumberStays(node *yaml.Node) bool {
	written := strings.ReplaceAll(node.Value, "_", "")
	switch node.ShortTag() {
	case "!!float":
		var read float64
		if err := node.Decode(&read); err != nil {
			return false
		}
		if math.IsInf(read, 0) || math.IsNaN(read) {
			// It is ".inf" or ".nan", which checkJSONValue reports.
			return true
		}
		was, ok := new(big.Rat).SetString(written)
		if !ok {
			return false
		}
		// As it is in the JSON: with the fewest digits that are this float64.
		is, ok := new(big.Rat).SetString(strconv.FormatFloat(read, 'g', -1, 64))
		return ok && was.Cmp(is) == 0
	case "!!str":
		const said = yaml.TaggedStyle | yaml.DoubleQuotedStyle | yaml.SingleQuotedStyle | yaml.LiteralStyle | yaml.FoldedStyle
		if node.Style&said != 0 {
			return true
		}
		// Text without quotes is a string if it is no number, or if it is one
		// that is out of the range of both kinds.
		_, notFloat := strconv.ParseFloat(written, 64)
		_, notInteger := strconv.ParseUint(strings.TrimPrefix(strings.TrimPrefix(written, "+"), "-"), 0, 64)
		return !errors.Is(notFloat, strconv.ErrRange) && !errors.Is(notInteger, strconv.ErrRange)
	default:
		return true
	}
}

// pointerEscapes writes a name as a part of a JSON pointer.
var pointerEscapes = strings.NewReplacer("~", "~0", "/", "~1")

// checkJSONValue reports what in value, which YAML was loaded into, JSON
// cannot say. at is the JSON pointer of value.
func checkJSONValue(value any, at string) error {
	switch v := value.(type) {
	case nil, bool, string, int, int64, uint64:
		return nil
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return fmt.Errorf("the value at '%s' is no number that JSON has", git.Printable(at))
		}
		return nil
	case time.Time:
		return fmt.Errorf("the value at '%s' is a date in YAML; put it in quotes for a string", git.Printable(at))
	case []any:
		for i, element := range v {
			if err := checkJSONValue(element, at+"/"+strconv.Itoa(i)); err != nil {
				return err
			}
		}
		return nil
	case map[string]any:
		// In an order, for the same message each time.
		for _, name := range slices.Sorted(maps.Keys(v)) {
			if err := checkJSONValue(v[name], at+"/"+pointerEscapes.Replace(name)); err != nil {
				return err
			}
		}
		return nil
	case map[any]any:
		// YAML takes 1, true and null for keys, and they are not the strings.
		for key := range maps.Keys(v) {
			if _, ok := key.(string); !ok {
				return fmt.Errorf("the key %v at '%s' is no string in YAML; put it in quotes", key, git.Printable(at))
			}
		}
		return fmt.Errorf("the mapping at '%s' has a key that is no string", git.Printable(at))
	default:
		return fmt.Errorf("the value at '%s' is a %T, which JSON does not have", git.Printable(at), value)
	}
}
