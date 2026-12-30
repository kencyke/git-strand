package record_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kencyke/git-strand/internal/record"
	"github.com/kencyke/git-strand/internal/testutil/gittest"
)

const (
	draft2020 = "https://json-schema.org/draft/2020-12/schema"
	draft7    = "http://json-schema.org/draft-07/schema#"

	// trainYAML is a schema as a user writes one.
	trainYAML = `# What a training run reports.
$schema: https://json-schema.org/draft/2020-12/schema
type: object
required: [metrics, seed]
properties:
  metrics:
    type: object
    required: [loss]
    properties:
      loss: {type: number, minimum: 0}
  seed: {type: integer}
  tags:
    items: {enum: [result, baseline]}
additionalProperties: false
`
)

// committed returns a repository with one commit that has files, and the
// commit.
func committed(t *testing.T, files map[string]string) (gittest.Repo, string) {
	t.Helper()
	repo := gittest.NewRepo(t)
	for name, content := range files {
		repo.WriteFile(name, content)
	}
	return repo, repo.Commit("schemas")
}

func TestCheckSchemaPathTakesThePathOfAFile(t *testing.T) {
	for _, path := range []string{"s.json", "schemas/train.schema.yaml", "a b/é.yml", "s/a:b^{tree}.json", ".hidden/..s.json", "no-extension", `say "s"\.json`, "--all"} {
		if err := record.CheckSchemaPath(path); err != nil {
			t.Errorf("CheckSchemaPath(%s): %v, want the path taken", path, err)
		}
	}
}

func TestCheckSchemaPathRefusesWhatIsNoPathOfAFile(t *testing.T) {
	tests := []struct{ name, path, want string }{
		{name: "empty", path: "", want: "and is empty"},
		{name: "from the directory at hand", path: "./s.json", want: "and has the part '.'"},
		{name: "above the top", path: "../s.json", want: "and has the part '..'"},
		{name: "above in the middle", path: "a/../s.json", want: "and has the part '..'"},
		{name: "from the root", path: "/s.json", want: "and has an empty part"},
		{name: "a directory", path: "schemas/", want: "and has an empty part"},
		{name: "a URL", path: "https://example.com/s.json", want: "and has an empty part"},
		{name: "a newline", path: "a\nb.json", want: "and has a control character"},
		{name: "a NUL", path: "a\x00b.json", want: "and has a control character"},
		// A command line has any bytes, and a line of a note is JSON.
		{name: "no UTF-8", path: "a\xffb.json", want: "and is no UTF-8"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := record.CheckSchemaPath(tt.path)
			if err == nil || !strings.HasSuffix(err.Error(), tt.want) || !strings.HasPrefix(err.Error(), `has to be the path of a file in the commit, as "schemas/train.schema.json", `) {
				t.Errorf("CheckSchemaPath(%q): %v, want an error with %q", tt.path, err, tt.want)
			}
			repo := recorded(t)
			repo.Commit("first")
			if _, err := record.Add(t.Context(), gitIn(repo.Dir), "HEAD", tt.path, rec("")); err == nil || !strings.HasPrefix(err.Error(), "the schema has to be the path of a file in the commit") {
				t.Errorf("Add with the schema %q: %v, want it refused as no path", tt.path, err)
			}
		})
	}
}

func TestAddTakesARecordThatIsWhatItsSchemaSays(t *testing.T) {
	trainJSON := `{"$schema":"` + draft2020 + `","type":"object","required":["metrics"],"properties":{"metrics":{"required":["accuracy"]}}}`
	repo, commit := committed(t, map[string]string{
		"schemas/train.schema.yaml": trainYAML,
		"schemas/eval.schema.json":  trainJSON,
		"schemas/eval.yml":          trainJSON,
		"deep/er/s":                 trainJSON,
		"a b/é:^{tree}.json":        trainJSON,
		`say "s"\.json`:             trainJSON,
		"--all":                     trainJSON,
	})
	records := []struct{ path, rest string }{
		{"schemas/train.schema.yaml", `"metrics":{"loss":0.12},"seed":1`},
		{"schemas/train.schema.yaml", `"metrics":{"loss":0,"accuracy":0.9},"seed":2,"tags":["result"]`},
		{"schemas/eval.schema.json", `"metrics":{"accuracy":0.9},"anything":[1,null]`},
		// JSON is YAML too.
		{"schemas/eval.yml", `"metrics":{"accuracy":0.9}`},
		{"deep/er/s", `"metrics":{"accuracy":0.9}`},
		{"a b/é:^{tree}.json", `"metrics":{"accuracy":0.9}`},
		// In a line of a note, the path is a string of JSON.
		{`say "s"\.json`, `"metrics":{"accuracy":0.9}`},
		{"--all", `"metrics":{"accuracy":0.9}`},
	}
	var lines []string
	var want strings.Builder
	for _, r := range records {
		addWith(t, repo, commit, r.path, rec(r.rest))
		lines = append(lines, stored(r.path, rec(r.rest)))
		want.WriteString(printed(repo, commit, stored(r.path, rec(r.rest))))
	}
	if !strings.Contains(lines[6], `{"schema":"say \"s\"\\.json",`) {
		t.Fatalf("the test has the line %s, want the path as JSON has it", lines[6])
	}
	if got, want := repo.Git("notes", "--ref=strand/records", "show", commit), strings.Join(lines, "\n"); got != want {
		t.Errorf("the note is\n%s\nwant\n%s", got, want)
	}
	out, messages, err := list(t, repo)
	if err != nil || messages != "" {
		t.Fatalf("List: %v, and it told the user %q", err, messages)
	}
	if out != want.String() {
		t.Errorf("List printed\n%swant\n%s", out, want.String())
	}
}

// The path of the schema is next to the record, and no name in it: a schema
// that allows no other names takes a record as it is, and a record has
// "$schema" for what it likes, as a document that names a schema of its own.
func TestASchemaIsGivenTheRecordAndNothingElse(t *testing.T) {
	repo, commit := committed(t, map[string]string{
		"strict.json": `{"$schema":"` + draft2020 + `","properties":{"seed":true},"additionalProperties":false}`,
		"sarif.json":  `{"$schema":"` + draft2020 + `","required":["$schema","version"],"properties":{"$schema":{"const":"https://example.com/sarif.json"}}}`,
		"any.json":    anySchema,
	})
	document := rec(`"$schema":"https://example.com/sarif.json","version":"2.1.0","runs":[]`)
	addWith(t, repo, commit, "strict.json", rec(`"seed":1`))
	addWith(t, repo, commit, "sarif.json", document)
	addWith(t, repo, commit, "any.json", rec(`"schema":"s.json","record":{"schema":1}`))

	_, err := record.Add(t.Context(), gitIn(repo.Dir), commit, "strict.json", rec(`"$schema":"strict.json","seed":1`))
	if _, ok := errors.AsType[*record.MismatchError](err); !ok || !strings.Contains(err.Error(), "does not match strict.json: at '': additional properties '$schema' not allowed") {
		t.Errorf("Add of a record with a name that its schema does not allow: %v, want a MismatchError", err)
	}
	_, err = record.Add(t.Context(), gitIn(repo.Dir), commit, "sarif.json", rec(`"$schema":"sarif.json","version":"2.1.0"`))
	if _, ok := errors.AsType[*record.MismatchError](err); !ok || !strings.Contains(err.Error(), "at '/$schema': value must be 'https://example.com/sarif.json'") {
		t.Errorf("Add of a record with another \"$schema\" than its schema asks for: %v, want a MismatchError", err)
	}

	out, messages, err := list(t, repo)
	if err != nil || messages != "" {
		t.Fatalf("List: %v, and it told the user %q", err, messages)
	}
	want := printed(repo, commit, stored("strict.json", rec(`"seed":1`))) + printed(repo, commit, stored("sarif.json", document)) + printed(repo, commit, stored("any.json", rec(`"schema":"s.json","record":{"schema":1}`)))
	if out != want {
		t.Errorf("List printed\n%swant\n%s", out, want)
	}
}

func TestAddRefusesARecordThatIsNotWhatItsSchemaSays(t *testing.T) {
	repo, commit := committed(t, map[string]string{
		"schemas/train.schema.yaml": trainYAML,
	})
	const train = "schemas/train.schema.yaml"
	tests := []struct{ name, record, want string }{
		{name: "a name that is missing", record: rec(`"metrics":{"loss":0.1}`), want: "does not match schemas/train.schema.yaml: at '': missing property 'seed'"},
		{name: "a name that is missing further in", record: rec(`"metrics":{},"seed":1`), want: "does not match schemas/train.schema.yaml: at '/metrics': missing property 'loss'"},
		{name: "a number below the least", record: rec(`"metrics":{"loss":-1},"seed":1`), want: "at '/metrics/loss': minimum: got -1, want 0"},
		{name: "a number that is no integer", record: rec(`"metrics":{"loss":1},"seed":1.5`), want: "at '/seed': got number, want integer"},
		{name: "a name that the schema does not have", record: rec(`"metrics":{"loss":1},"seed":1,"lr":0.1`), want: "at '': additional properties 'lr' not allowed"},
		{name: "an element of an array", record: rec(`"metrics":{"loss":1},"seed":1,"tags":["result","other"]`), want: "at '/tags/1': value must be one of 'result', 'baseline'"},
		{name: "several places, in an order", record: rec(`"metrics":{},"seed":"a","lr":3`), want: "does not match schemas/train.schema.yaml: at '': additional properties 'lr' not allowed; at '/metrics': missing property 'loss'; at '/seed': got string, want integer"},
		{name: "more places than are named", record: rec(`"metrics":{"loss":1},"seed":1,"tags":["a","b","c","d","e"]`), want: "at '/tags/2': value must be one of 'result', 'baseline'; and 2 more"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := record.Add(t.Context(), gitIn(repo.Dir), commit, train, tt.record)
			if _, ok := errors.AsType[*record.MismatchError](err); !ok || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("Add(%s): %v, want a MismatchError with %q", tt.record, err, tt.want)
			}
			if err != nil && strings.Contains(err.Error(), "\n") {
				t.Errorf("Add(%s): %q, which is more than one line", tt.record, err)
			}
			if refs := repo.Git("for-each-ref", "refs/notes"); refs != "" {
				t.Errorf("a failed Add left %q", refs)
			}
		})
	}
}

func TestAddRefusesASchemaThatIsNone(t *testing.T) {
	head := "$schema: " + draft2020 + "\n"
	files := map[string]string{
		"dir/file.json":    `{}`,
		"nodraft.json":     `{"type":"object"}`,
		"nodraft.yaml":     "type: object\n",
		"draft-number":     `{"$schema":5}`,
		"draft-other":      `{"$schema":"https://example.com/my-schema"}`,
		"draft-newest":     `{"$schema":"https://json-schema.org/schema"}`,
		"draft-no-scheme":  `{"$schema":"json-schema.org/draft-07/schema#"}`,
		"draft-3":          `{"$schema":"http://json-schema.org/draft-03/schema#"}`,
		"text.json":        "loss 0.12\n",
		"empty.json":       "",
		"array.json":       `[{"$schema":"` + draft2020 + `"}]`,
		"true.json":        `true`,
		"twice.json":       `{"$schema":"` + draft2020 + `","type":"object","type":"array"}`,
		"yaml-in.json":     head + "type: object\n",
		"bad.yaml":         "a: [1\n",
		"empty.yaml":       "# nothing\n",
		"two.yaml":         head + "---\ntype: object\n",
		"twice.yaml":       head + "type: object\ntype: array\n",
		"date.yaml":        head + "default: 2026-12-28\n",
		"nan.yaml":         head + "maximum: .nan\n",
		"inf.yaml":         head + "properties:\n  a: {maximum: .inf}\n",
		"key.yaml":         head + "properties:\n  1: true\n",
		"null-key.yaml":    head + "properties:\n  null: true\n",
		"list.yaml":        "- 1\n",
		"ref-file.yaml":    head + "properties:\n  a: {$ref: other.json}\n",
		"ref-above.yaml":   head + "$ref: ../../etc/passwd\n",
		"ref-url.json":     `{"$schema":"` + draft2020 + `","$ref":"https://example.com/s.json"}`,
		"ref-fileurl.json": `{"$schema":"` + draft2020 + `","$ref":"file:///etc/passwd"}`,
		"ref-id.json":      `{"$schema":"` + draft2020 + `","$id":"https://example.com/a/s.json","$ref":"t.json"}`,
		"ref-nothing.json": `{"$schema":"` + draft2020 + `","$ref":"#/$defs/none"}`,
		"type.yaml":        head + "type: objekt\n",
		"required.json":    `{"$schema":"` + draft2020 + `","required":"loss"}`,
		"pattern.json":     `{"$schema":"` + draft2020 + `","pattern":"(a)\\1"}`,
		"items.json":       `{"$schema":"` + draft2020 + `","items":[{"type":"string"}]}`,
		"big.json":         `{"$schema":"` + draft2020 + `","description":"` + strings.Repeat("a", 1<<20) + `"}`,
		"digits.yaml":      head + "properties:\n  a: {const: 0.1234567890123456789012}\n",
		"digits-int.yaml":  head + "const: 123456789012345678901234567890\n",
		"digits-tag.yaml":  head + "const: !!float 9007199254740993\n",
		"digits-long.yaml": head + "const: 0." + strings.Repeat("1", 100) + "\n",
		"large.yaml":       head + "maximum: 1e400\n",
		"large-hex.yaml":   head + "enum: [-0x1ffffffffffffffff]\n",
		"small.yaml":       head + "exclusiveMinimum: 1_0e-400\n",
		"anchor.yaml":      head + "properties:\n  a: &a {maximum: 1e400}\n  b: *a\n",
		"far.json":         `{"$schema":"` + draft2020 + `","properties":{"a":{"maximum":1e-1000001}}}`,
		"far-multiple":     `{"$schema":"` + draft2020 + `","multipleOf":1e1000001}`,
		"far-const.json":   `{"$schema":"` + draft2020 + `","const":[1e1000001]}`,
	}
	repo, commit := committed(t, files)
	if err := os.Symlink("nodraft.json", filepath.Join(repo.Dir, "link.json")); err != nil {
		t.Fatal(err)
	}
	commit = repo.Commit("a link")
	tests := []struct{ path, want string }{
		{path: "nosuch.json", want: "schema 'nosuch.json': the commit has no such file"},
		{path: "dir", want: "schema 'dir': it is no file in the commit"},
		{path: "dir/file.json/more", want: "the commit has no such file"},
		{path: "nodraft.json", want: `schema 'nodraft.json': it has no "$schema", which has to name the draft: "https://json-schema.org/draft/2020-12/schema", or that of draft 2019-09, 7, 6 or 4`},
		{path: "nodraft.yaml", want: `it has no "$schema", which has to name the draft`},
		{path: "draft-number", want: `its "$schema" is 5, and has to name the draft`},
		{path: "draft-other", want: `its "$schema" is "https://example.com/my-schema", and has to name the draft`},
		{path: "draft-newest", want: `its "$schema" is "https://json-schema.org/schema", and has to name the draft`},
		{path: "draft-no-scheme", want: `and has to name the draft`},
		{path: "draft-3", want: `and has to name the draft`},
		{path: "text.json", want: "it is not one JSON value"},
		{path: "empty.json", want: "it is not one JSON value"},
		{path: "array.json", want: "a schema is an object, and this is an array"},
		{path: "true.json", want: "a schema is an object, and this is a boolean"},
		{path: "twice.json", want: "duplicate"},
		{path: "yaml-in.json", want: "it is not one JSON value"},
		{path: "bad.yaml", want: "it is no YAML"},
		{path: "empty.yaml", want: "it is no YAML"},
		{path: "two.yaml", want: "it is no YAML"},
		{path: "twice.yaml", want: "it is no YAML"},
		{path: "date.yaml", want: "the value at '/default' is a date in YAML; put it in quotes for a string"},
		{path: "nan.yaml", want: "the value at '/maximum' is no number that JSON has"},
		{path: "inf.yaml", want: "the value at '/properties/a/maximum' is no number that JSON has"},
		// YAML has another number for each of these, or a string.
		{path: "digits.yaml", want: "schema 'digits.yaml': the number 0.1234567890123456789012 in line 3 is not read from YAML as it is written; put it in quotes for a string, or write the schema in JSON"},
		{path: "digits-int.yaml", want: "the number 123456789012345678901234... in line 2 is not read"},
		{path: "digits-tag.yaml", want: "the number 9007199254740993 in line 2 is not read"},
		{path: "digits-long.yaml", want: "the number 0.1111111111111111111111... in line 2 is not read"},
		{path: "large.yaml", want: "the number 1e400 in line 2 is not read"},
		{path: "large-hex.yaml", want: "the number -0x1ffffffffffffffff in line 2 is not read"},
		{path: "small.yaml", want: "the number 1_0e-400 in line 2 is not read"},
		{path: "anchor.yaml", want: "the number 1e400 in line 3 is not read"},
		{path: "key.yaml", want: "the key 1 at '/properties' is no string in YAML; put it in quotes"},
		{path: "null-key.yaml", want: "at '/properties' is no string in YAML; put it in quotes"},
		{path: "list.yaml", want: "a schema is an object, and this is an array"},
		{path: "ref-file.yaml", want: "it refers to another document, 'other.json', and a schema is one file"},
		{path: "ref-above.yaml", want: "it refers to another document, 'etc/passwd', and a schema is one file"},
		{path: "ref-url.json", want: "it refers to another document, 'https://example.com/s.json', and a schema is one file"},
		{path: "ref-fileurl.json", want: "it refers to another document, 'file:///etc/passwd', and a schema is one file"},
		{path: "ref-id.json", want: "it refers to another document, 'https://example.com/a/t.json', and a schema is one file"},
		{path: "ref-nothing.json", want: `json-pointer in "#/$defs/none" not found`},
		{path: "type.yaml", want: "it is no schema of its draft: at '/type':"},
		{path: "required.json", want: "it is no schema of its draft: at '/required': got string, want array"},
		{path: "pattern.json", want: "it is no schema of its draft: at '/pattern':"},
		{path: "items.json", want: "it is no schema of its draft: at '/items': got array, want boolean or object"},
		{path: "big.json", want: "bytes, and a schema has at most 1048576"},
		// The library would leave the limit out, or stop the program at it.
		{path: "far.json", want: "schema 'far.json': the number 1e-1000001 cannot be compared with another: its last digit stands for more than 1e1000000 or for less than 1e-1000000"},
		{path: "far-multiple", want: "the number 1e1000001 cannot be compared with another"},
		{path: "far-const.json", want: "the number 1e1000001 cannot be compared with another"},
		// What a link has is where it leads, and git does not follow it.
		{path: "link.json", want: "it is not one JSON value"},
	}
	for _, tt := range tests {
		t.Run(tt.path, func(t *testing.T) {
			_, err := record.Add(t.Context(), gitIn(repo.Dir), commit, tt.path, rec(""))
			if _, ok := errors.AsType[*record.SchemaError](err); !ok || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("Add: %v, want a SchemaError with %q", err, tt.want)
			}
			if err != nil && (!strings.HasPrefix(err.Error(), "commit "+commit+": schema '") || strings.Contains(err.Error(), "\n")) {
				t.Errorf("Add: %q, want one line that starts with the commit and the schema", err)
			}
			if refs := repo.Git("for-each-ref", "refs/notes"); refs != "" {
				t.Errorf("a failed Add left %q", refs)
			}
		})
	}
}

func TestASchemaMeansWhatItsDraftSays(t *testing.T) {
	// In draft 7, what stands next to a $ref is ignored.
	besideRef := `,"definitions":{"s":{"type":"object"}},"properties":{"a":{"$ref":"#/definitions/s","required":["x"]}}}`
	files := map[string]string{
		"beside-7.json":    `{"$schema":"` + draft7 + `"` + besideRef,
		"beside-2020.json": `{"$schema":"` + draft2020 + `"` + besideRef,
		"format-7.json":    `{"$schema":"` + draft7 + `","properties":{"mail":{"format":"email"}}}`,
		"format-2019.json": `{"$schema":"https://json-schema.org/draft/2019-09/schema","properties":{"mail":{"format":"email"}}}`,
		"format-2020.json": `{"$schema":"` + draft2020 + `","properties":{"mail":{"format":"email"}}}`,
		"draft-4.json":     `{"$schema":"http://json-schema.org/draft-04/schema#","properties":{"n":{"minimum":0,"exclusiveMinimum":true}}}`,
		"draft-6.json":     `{"$schema":"http://json-schema.org/draft-06/schema#","properties":{"n":{"exclusiveMinimum":0}}}`,
		"draft-2019.json":  `{"$schema":"https://json-schema.org/draft/2019-09/schema","dependentRequired":{"a":["b"]}}`,
		"spelling-1.json":  `{"$schema":"http://json-schema.org/draft-07/schema","required":["a"]}`,
		"spelling-2.json":  `{"$schema":"https://json-schema.org/draft-07/schema#","required":["a"]}`,
		"spelling-3.json":  `{"$schema":"http://json-schema.org/draft/2020-12/schema#","required":["a"]}`,
		"meta.json":        `{"$schema":"` + draft2020 + `","properties":{"inner":{"$ref":"` + draft2020 + `"}}}`,
		"unknown.json":     `{"$schema":"` + draft2020 + `","requiredProperties":["a"]}`,
	}
	repo, commit := committed(t, files)
	tests := []struct{ path, rest, want string }{
		{path: "beside-7.json", rest: `"a":{}`},
		{path: "beside-2020.json", rest: `"a":{}`, want: "at '/a': missing property 'x'"},
		{path: "format-7.json", rest: `"mail":"nobody"`, want: "at '/mail': 'nobody' is not valid email"},
		{path: "format-2019.json", rest: `"mail":"nobody"`},
		{path: "format-2020.json", rest: `"mail":"nobody"`},
		{path: "draft-4.json", rest: `"n":0`, want: "at '/n': exclusiveMinimum: got 0, want 0"},
		{path: "draft-4.json", rest: `"n":1`},
		{path: "draft-6.json", rest: `"n":0`, want: "at '/n': exclusiveMinimum: got 0, want 0"},
		{path: "draft-2019.json", rest: `"a":1`, want: "properties 'b' required, if 'a' exists"},
		{path: "spelling-1.json", rest: `"b":1`, want: "missing property 'a'"},
		{path: "spelling-2.json", rest: `"b":1`, want: "missing property 'a'"},
		{path: "spelling-3.json", rest: `"b":1`, want: "missing property 'a'"},
		// The schema of a draft is with the library, and no URL is read for it.
		{path: "meta.json", rest: `"inner":{"type":"object"}`},
		{path: "meta.json", rest: `"inner":{"type":5}`, want: "at '/inner/type':"},
		// JSON Schema ignores a keyword that it does not have.
		{path: "unknown.json", rest: `"b":1`},
	}
	for _, tt := range tests {
		t.Run(tt.path+" "+tt.rest, func(t *testing.T) {
			_, err := record.Add(t.Context(), gitIn(repo.Dir), commit, tt.path, rec(tt.rest))
			switch {
			case tt.want == "" && err != nil:
				t.Errorf("Add: %v, want the record taken", err)
			case tt.want != "" && (err == nil || !strings.Contains(err.Error(), tt.want)):
				t.Errorf("Add: %v, want an error with %q", err, tt.want)
			}
		})
	}
}

func TestASchemaTakesNumbersAsTheyAreWritten(t *testing.T) {
	files := map[string]string{
		"s.json": `{"$schema":"` + draft2020 + `","properties":{
			"big":{"const":9007199254740993},
			"int":{"type":"integer"},
			"tenth":{"multipleOf":0.1},
			"huge":{"maximum":1e30}}}`,
		// YAML reads numbers its own way, and words are strings.
		"s.yaml": "$schema: " + draft2020 + "\nproperties:\n  octal: {const: 010}\n  grouped: {const: 1_000}\n  word: {enum: [yes, no, on]}\n  flag: {const: true}\n  whole: {const: 1.0}\n",
		// What a float64 or an integer of 64 bits has as it is written, and
		// text that looks like a number and is none, or is in quotes.
		"t.yaml": "$schema: " + draft2020 + "\nproperties:\n  tenth: {multipleOf: 0.1}\n  big: {const: 9007199254740993}\n  bigger: {const: 18446744073709551615}\n  huge: {maximum: 1e30}\n  least: {const: -.5e-300}\n  text: {enum: [\"1e400\", '0.1234567890123456789012', !!str 1e400, 1/3, 1.2.3, v1e400]}\n",
	}
	repo, commit := committed(t, files)
	tests := []struct{ path, rest, want string }{
		{path: "s.json", rest: `"big":9007199254740993`},
		{path: "s.json", rest: `"big":9007199254740992`, want: "at '/big': value must be 9007199254740993"},
		{path: "s.json", rest: `"int":1.0`},
		{path: "s.json", rest: `"int":1e2`},
		{path: "s.json", rest: `"int":123456789012345678901234567890`},
		{path: "s.json", rest: `"int":1.5`, want: "at '/int': got number, want integer"},
		{path: "s.json", rest: `"tenth":0.3`},
		{path: "s.json", rest: `"tenth":0.35`, want: "at '/tenth': multipleOf"},
		{path: "s.json", rest: `"huge":123456789012345678901234567890123`, want: "at '/huge': maximum"},
		{path: "s.yaml", rest: `"octal":8,"grouped":1000,"word":"yes","flag":true,"whole":1`},
		{path: "s.yaml", rest: `"octal":10`, want: "at '/octal': value must be 8"},
		{path: "t.yaml", rest: `"tenth":0.3,"big":9007199254740993,"bigger":18446744073709551615,"huge":1e30,"least":-5e-301`},
		{path: "t.yaml", rest: `"tenth":0.35`, want: "at '/tenth': multipleOf"},
		{path: "t.yaml", rest: `"big":9007199254740992`, want: "at '/big': value must be 9007199254740993"},
		{path: "t.yaml", rest: `"huge":1000000000000000000000000000001`, want: "at '/huge': maximum"},
		{path: "t.yaml", rest: `"text":"1e400"`},
		{path: "t.yaml", rest: `"text":"1/3"`},
		{path: "t.yaml", rest: `"text":1e400`, want: "at '/text': value must be one of"},
		{path: "s.yaml", rest: `"word":true`, want: "at '/word': value must be one of 'yes', 'no', 'on'"},
	}
	for _, tt := range tests {
		t.Run(tt.path+" "+tt.rest, func(t *testing.T) {
			_, err := record.Add(t.Context(), gitIn(repo.Dir), commit, tt.path, rec(tt.rest))
			switch {
			case tt.want == "" && err != nil:
				t.Errorf("Add: %v, want the record taken", err)
			case tt.want != "" && (err == nil || !strings.Contains(err.Error(), tt.want)):
				t.Errorf("Add: %v, want an error with %q", err, tt.want)
			}
		})
	}
}

// The numbers of a record are compared with those of its schema by math/big,
// which reads none whose last digit is more than a million places from the
// point. The library goes on without such a number, and the program stopped
// at it: in Add, and in every List once "git notes" had written one.
func TestANumberThatCannotBeComparedIsInNoRecord(t *testing.T) {
	const why = ": its last digit stands for more than 1e1000000 or for less than 1e-1000000"
	point := "0." + strings.Repeat("0", 1000000) + "1"
	tests := []struct{ rest, want string }{
		{rest: `"y":1e1000000`},
		{rest: `"y":1e-1000000`},
		{rest: `"y":15e1000000`},
		{rest: `"y":-1.5E+1000001`},
		{rest: `"text":"1e1000001"`},
		{rest: `"y":1e1000001`, want: "the number 1e1000001 cannot be compared with another" + why},
		{rest: `"y":-1e-1000001`, want: "the number -1e-1000001 cannot be compared with another" + why},
		{rest: `"y":1.5e-1000000`, want: "the number 1.5e-1000000 cannot be compared with another" + why},
		{rest: `"deep":[{"y":1E99999999999999999999}]`, want: "the number 1E99999999999999999999 cannot be compared with another" + why},
		{rest: `"y":` + point, want: "the number 0.0000000000000000000000... cannot be compared with another" + why},
	}
	for _, tt := range tests {
		_, err := record.Check(rec(tt.rest))
		switch {
		case tt.want == "" && err != nil:
			t.Errorf("Check(%.40s): %v, want the record", tt.rest, err)
		case tt.want != "" && (err == nil || err.Error() != tt.want):
			t.Errorf("Check(%.40s): %v, want %q", tt.rest, err, tt.want)
		}
	}

	// Each of these keywords has the library read the number.
	repo, commit := committed(t, map[string]string{
		"any.json":    anySchema,
		"limit.json":  `{"$schema":"` + draft2020 + `","properties":{"y":{"minimum":0}}}`,
		"whole.json":  `{"$schema":"` + draft2020 + `","properties":{"y":{"type":"integer"}}}`,
		"unique.json": `{"$schema":"` + draft2020 + `","properties":{"y":{"uniqueItems":true}}}`,
	})
	many := "[1e1000001" + strings.Repeat(",1", 20) + "]"
	lines := []struct{ path, rest string }{
		{path: "limit.json", rest: `"y":1e1000001`},
		{path: "whole.json", rest: `"y":1e1000001`},
		{path: "unique.json", rest: `"y":` + many},
		{path: "any.json", rest: `"y":1e1000001`},
	}
	addWith(t, repo, commit, "limit.json", rec(`"y":1`))
	for _, l := range lines {
		if _, err := record.Add(t.Context(), gitIn(repo.Dir), commit, l.path, rec(l.rest)); err == nil || !strings.Contains(err.Error(), "the number 1e1000001 cannot be compared with another") {
			t.Errorf("Add(%s, %.40s): %v, want the number refused", l.path, l.rest, err)
		}
		if _, err := gitIn(repo.Dir).WithStdin(strings.NewReader(stored(l.path, rec(l.rest)))).Output(t.Context(), "notes", "--ref=strand/records", "append", "-F", "-", commit); err != nil {
			t.Fatal(err)
		}
	}
	addWith(t, repo, commit, "limit.json", rec(`"y":1e1000000`))

	// List names each of the lines, and prints the records around them.
	out, messages, err := list(t, repo)
	if invalid, ok := errors.AsType[*record.InvalidError](err); !ok || invalid.Lines != len(lines) {
		t.Fatalf("List: %v, want an InvalidError of %d lines", err, len(lines))
	}
	if want := printed(repo, commit, stored("limit.json", rec(`"y":1`))) + printed(repo, commit, stored("limit.json", rec(`"y":1e1000000`))); out != want {
		t.Errorf("List printed\n%swant\n%s", out, want)
	}
	if got := strings.Count(messages, "the number 1e1000001 cannot be compared with another"+why+"\n"); got != len(lines) {
		t.Errorf("List named %d lines for their numbers, want %d:\n%s", got, len(lines), messages)
	}
}

// A partial clone fetches an object that it is asked about and lacks, one
// fetch for each name. List asks about the commit of every record: where the
// commit is not in the repository, its records are left out, and no fetch
// finds out that the remote has it. The schema of a commit that is here is a
// file as any other, and is fetched when it is read.
func TestListFetchesNoCommitInAPartialClone(t *testing.T) {
	origin, base := committed(t, map[string]string{"s.yaml": "$schema: " + draft2020 + "\n"})
	origin.Git("config", "uploadpack.allowFilter", "true")
	addWith(t, origin, base, "s.yaml", rec(`"seed":1`))
	tried := origin.Git("commit-tree", "-p", base, "-m", "tried", base+"^{tree}")
	origin.Git("update-ref", "refs/strand/snapshots/exp/1", tried)
	addWith(t, origin, tried, "s.yaml", rec(`"seed":2`))

	// The clone has the branch without its files, and the records without
	// the snapshot that one of them is on.
	clone := gittest.InitRepo(t)
	clone.Git("remote", "add", "origin", "file://"+origin.Dir)
	clone.Git("config", "remote.origin.promisor", "true")
	clone.Git("config", "remote.origin.partialclonefilter", "blob:none")
	clone.Git("fetch", "--quiet", "--filter=blob:none", "origin", "main", record.Ref+":"+record.Ref)
	here := func(object string) bool {
		_, err := gitIn(clone.Dir).WithoutLazyFetch().Output(t.Context(), "cat-file", "-e", object)
		return err == nil
	}
	if schemaBlob := origin.Git("rev-parse", base+":s.yaml"); here(schemaBlob) || here(tried) {
		t.Fatal("the clone has the schema or the snapshot before it is asked for them")
	}

	out, messages, err := list(t, clone)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if want := printed(clone, base, stored("s.yaml", rec(`"seed":1`))); out != want {
		t.Errorf("List printed\n%swant\n%s", out, want)
	}
	if want := "refs/notes/strand/records: 1 record is left out, as its commit is not in this repository\n"; messages != want {
		t.Errorf("List told the user\n%swant\n%s", messages, want)
	}
	if here(tried) {
		t.Error("List fetched the commit of a record that the repository did not have")
	}

	// With the snapshot, its record is there.
	clone.Git("fetch", "--quiet", "origin", "refs/strand/snapshots/exp/1:refs/strand/snapshots/exp/1")
	out, messages, err = list(t, clone)
	if err != nil || messages != "" || strings.Count(out, "\n") != 2 {
		t.Errorf("List with the snapshot: %v, it told the user %q and printed\n%s", err, messages, out)
	}
}

func TestASchemaIsTheOneOfTheCommitOfTheRecord(t *testing.T) {
	repo := gittest.NewRepo(t)
	repo.WriteFile("s.yaml", "$schema: "+draft2020+"\nrequired: [loss]\n")
	first := repo.Commit("loss")
	repo.WriteFile("s.yaml", "$schema: "+draft2020+"\nrequired: [accuracy]\n")
	second := repo.Commit("accuracy")
	// What is not committed is in no commit.
	repo.WriteFile("s.yaml", "$schema: "+draft2020+"\nrequired: [neither]\n")

	loss, accuracy := rec(`"loss":1`), rec(`"accuracy":1`)
	addWith(t, repo, first, "s.yaml", loss)
	addWith(t, repo, second, "s.yaml", accuracy)
	for commit, text := range map[string]string{first: accuracy, second: loss} {
		_, err := record.Add(t.Context(), gitIn(repo.Dir), commit, "s.yaml", text)
		if _, ok := errors.AsType[*record.MismatchError](err); !ok {
			t.Errorf("Add(%s, %s): %v, want a MismatchError", commit, text, err)
		}
	}

	out, messages, err := list(t, repo)
	if err != nil || messages != "" {
		t.Fatalf("List: %v, and it told the user %q", err, messages)
	}
	for commit, text := range map[string]string{first: loss, second: accuracy} {
		if line := printed(repo, commit, stored("s.yaml", text)); !strings.Contains(out, line) {
			t.Errorf("List printed\n%swithout\n%s", out, line)
		}
	}
}

func TestListLeavesOutTheRecordsThatAreNotWhatTheirSchemaSays(t *testing.T) {
	repo, commit := committed(t, map[string]string{
		"s.yaml":   "$schema: " + draft2020 + "\nrequired: [loss]\n",
		"bad.json": `{"type":"object"}`,
	})
	good := rec(`"loss":1`)
	addWith(t, repo, commit, "s.yaml", good)
	repo.Git("notes", "--ref=strand/records", "append",
		"-m", stored("s.yaml", rec(`"accuracy":1`)),
		"-m", stored("gone.json", rec("")),
		"-m", stored("bad.json", rec("")),
		"-m", stored("./s.yaml", rec(`"loss":1`)),
		commit)
	last := rec(`"loss":2`)
	addWith(t, repo, commit, "s.yaml", last)

	out, messages, err := list(t, repo)
	invalid, ok := errors.AsType[*record.InvalidError](err)
	if !ok || invalid.Lines != 4 {
		t.Fatalf("List: %v, want an InvalidError of 4 lines", err)
	}
	wantOut := printed(repo, commit, stored("s.yaml", good)) + printed(repo, commit, stored("s.yaml", last))
	if out != wantOut {
		t.Errorf("List printed\n%swant\n%s", out, wantOut)
	}
	// A line that is read as a record has an id, which takes it out.
	at := "refs/notes/strand/records: line %d of the note of " + commit
	wantMessages := fmt.Sprintf(at+" (record %s): does not match s.yaml: at '': missing property 'loss'\n", 3, idOf(stored("s.yaml", rec(`"accuracy":1`)))) +
		fmt.Sprintf(at+" (record %s): schema 'gone.json': the commit has no such file\n", 5, idOf(stored("gone.json", rec("")))) +
		fmt.Sprintf(at+" (record %s): schema 'bad.json': it has no \"$schema\", which has to name the draft: \"https://json-schema.org/draft/2020-12/schema\", or that of draft 2019-09, 7, 6 or 4\n", 7, idOf(stored("bad.json", rec("")))) +
		fmt.Sprintf(at+" (line %s): \"schema\" has to be the path of a file in the commit, as \"schemas/train.schema.json\", and has the part '.'\n", 9, idOf(stored("./s.yaml", rec(`"loss":1`))))
	if messages != wantMessages {
		t.Errorf("List told the user\n%swant\n%s", messages, wantMessages)
	}
}

func TestListWithoutTheCommitOfARecord(t *testing.T) {
	repo, commit := committed(t, map[string]string{"s.yaml": "$schema: " + draft2020 + "\n"})
	addWith(t, repo, commit, "s.yaml", rec(`"seed":1`))
	addWith(t, repo, commit, "s.yaml", rec(`"seed":2`))

	// The notes come with a fetch of their ref, and the commits they are on
	// do not. Without the commit there is no schema to check a record with.
	other := gittest.InitRepo(t)
	other.Git("fetch", "--quiet", repo.Dir, record.Ref+":"+record.Ref)

	// That is nothing wrong with the lines, so no error.
	out, messages, err := list(t, other)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if out != "" {
		t.Errorf("List printed\n%swant nothing", out)
	}
	if want := "refs/notes/strand/records: 2 records are left out, as their commits are not in this repository\n"; messages != want {
		t.Errorf("List told the user\n%swant\n%s", messages, want)
	}

	// With the commit, the same records are there.
	other.Git("fetch", "--quiet", repo.Dir, commit)
	out, messages, err = list(t, other)
	if err != nil || messages != "" || strings.Count(out, "\n") != 2 {
		t.Errorf("List with the commit: %v, it told the user %q and printed\n%s", err, messages, out)
	}
}

// "git gc" gets a repository there by itself, some time after a snapshot
// with records is removed.
func TestListGoesOnOnceGitHasPrunedTheCommitOfARecord(t *testing.T) {
	repo, commit := committed(t, map[string]string{"s.yaml": "$schema: " + draft2020 + "\n"})
	addWith(t, repo, commit, "s.yaml", rec(`"seed":1`))
	tried := repo.Git("commit-tree", "-p", commit, "-m", "tried", commit+"^{tree}")
	repo.Git("update-ref", "refs/strand/snapshots/exp/1", tried)
	addWith(t, repo, "strand/snapshots/exp/1", "s.yaml", rec(`"seed":2`))
	// A line that is no record stays one, whatever has become of its commit.
	repo.Git("notes", "--ref=strand/records", "append", "-m", "loss 0.12", tried)

	repo.Git("update-ref", "-d", "refs/strand/snapshots/exp/1")
	repo.Git("gc", "--quiet", "--prune=now")

	out, messages, err := list(t, repo)
	if invalid, ok := errors.AsType[*record.InvalidError](err); !ok || invalid.Lines != 1 {
		t.Fatalf("List: %v, want an InvalidError of 1 line", err)
	}
	if want := printed(repo, commit, stored("s.yaml", rec(`"seed":1`))); out != want {
		t.Errorf("List printed\n%swant\n%s", out, want)
	}
	want := "refs/notes/strand/records: line 3 of the note of " + tried + " (line " + idOf("loss 0.12") + "): not one JSON value: invalid character 'l' at start of value\n" +
		"refs/notes/strand/records: 1 record is left out, as its commit is not in this repository\n"
	if messages != want {
		t.Errorf("List told the user\n%swant\n%s", messages, want)
	}

	// git removes what it cannot show any more.
	repo.Git("notes", "--ref=strand/records", "prune")
	out, messages, err = list(t, repo)
	if err != nil || messages != "" || strings.Count(out, "\n") != 1 {
		t.Errorf("List after the prune: %v, it told the user %q and printed\n%s", err, messages, out)
	}
}

// "git notes" puts a note on any object, and only a commit has a schema.
func TestListNamesARecordThatIsOnNoCommit(t *testing.T) {
	repo, commit := committed(t, map[string]string{"s.yaml": "$schema: " + draft2020 + "\n"})
	// git reads "<object>:s.yaml" for the tree and for the tag as well.
	repo.Git("tag", "-a", "-m", "v1", "v1", commit)
	for kind, name := range map[string]string{"blob": commit + ":s.yaml", "tree": commit + "^{tree}", "tag": "v1"} {
		t.Run(kind, func(t *testing.T) {
			object := repo.Git("rev-parse", name)
			repo.Git("notes", "--ref=strand/records", "add", "-m", stored("s.yaml", rec(`"seed":1`)), object)
			defer repo.Git("notes", "--ref=strand/records", "remove", object)

			out, messages, err := list(t, repo)
			if invalid, ok := errors.AsType[*record.InvalidError](err); !ok || invalid.Lines != 1 {
				t.Fatalf("List: %v, want an InvalidError of 1 line", err)
			}
			if out != "" {
				t.Errorf("List printed\n%swant nothing", out)
			}
			if want := "refs/notes/strand/records: line 1 of the note of " + object + " (record " + idOf(stored("s.yaml", rec(`"seed":1`))) + "): schema 's.yaml': the note is on a " + kind + ", and a schema is a file of a commit\n"; messages != want {
				t.Errorf("List told the user\n%swant\n%s", messages, want)
			}
		})
	}
}

func TestListReadsTheSchemasOfManyCommits(t *testing.T) {
	repo := gittest.NewRepo(t)
	repo.WriteFile("s.yaml", "$schema: "+draft2020+"\nrequired: [n]\nproperties:\n  n: {type: integer}\n")
	var want []string
	for i := range 40 {
		// Every fourth commit has a schema of its own, and those after it
		// have the same file.
		if i%4 == 3 {
			repo.WriteFile("s.yaml", fmt.Sprintf("$schema: %s\nrequired: [n]\nproperties:\n  n: {minimum: %d}\n", draft2020, i))
		}
		commit := repo.Commit(fmt.Sprintf("commit %d", i))
		text := rec(fmt.Sprintf(`"n":%d`, i))
		addWith(t, repo, commit, "s.yaml", text)
		want = append(want, commit+" "+text)
	}
	// Once the branch is where it stays: a line has the refs of its commit.
	for i, line := range want {
		commit, text, _ := strings.Cut(line, " ")
		want[i] = strings.TrimSuffix(printed(repo, commit, stored("s.yaml", text)), "\n")
	}
	out, messages, err := list(t, repo)
	if err != nil || messages != "" {
		t.Fatalf("List: %v, and it told the user %q", err, messages)
	}
	got := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	if len(got) != len(want) {
		t.Fatalf("List printed %d lines, want %d:\n%s", len(got), len(want), out)
	}
	for _, line := range want {
		if !strings.Contains(out, line+"\n") {
			t.Errorf("List printed\n%swithout\n%s", out, line)
		}
	}
}

// endless returns a schema whose check of a record does not end while anyone
// waits. Each part refers to the next one twice: 2^60 checks of the record.
func endless() string {
	var defs strings.Builder
	for i := range 60 {
		fmt.Fprintf(&defs, `"a%d":{"allOf":[{"$ref":"#/$defs/a%d"},{"$ref":"#/$defs/a%d"}]},`, i, i+1, i+1)
	}
	return `{"$schema":"` + draft2020 + `","$ref":"#/$defs/a0","$defs":{` + defs.String() + `"a60":{"type":"object"}}}`
}

// Nobody interrupts a session of an agent. One schema that somebody has pushed
// keeps no other record from the list, and costs its time once.
func TestAddAndListGiveUpACheckThatDoesNotEnd(t *testing.T) {
	record.SetCheckLimit(t, 500*time.Millisecond)
	repo, commit := committed(t, map[string]string{"s.json": endless(), "any.json": anySchema})
	const gaveUp = "schema 's.json': the check of a record with it has not ended after 500ms"
	added, err := record.Add(t.Context(), gitIn(repo.Dir), commit, "s.json", rec(""))
	if added || err == nil || !strings.HasSuffix(err.Error(), gaveUp) {
		t.Errorf("Add = %t, %v; want %q", added, err, gaveUp)
	}
	if got := recordsOf(t, repo); len(got) != 0 {
		t.Errorf("Add has written %q", got)
	}

	addWith(t, repo, commit, "any.json", rec(`"n":1`))
	repo.Git("notes", "--ref=strand/records", "append", "-m", stored("s.json", rec(`"n":2`)), commit)
	repo.Git("notes", "--ref=strand/records", "append", "-m", stored("s.json", rec(`"n":3`)), commit)
	repo.Git("notes", "--ref=strand/records", "append", "-m", stored("s.json", rec(`"n":4`)), commit)
	out, messages, err := list(t, repo)
	if invalid, ok := errors.AsType[*record.InvalidError](err); !ok || invalid.Lines != 3 {
		t.Errorf("List: %v, want three lines that are no records", err)
	}
	if want := printed(repo, commit, stored("any.json", rec(`"n":1`))); out != want {
		t.Errorf("List printed %q, want %q", out, want)
	}
	// Each with its id, as that is what takes it out.
	ids := make([]string, 3)
	for i := range ids {
		ids[i] = idOf(stored("s.json", rec(fmt.Sprintf(`"n":%d`, i+2))))
	}
	want := record.Ref + ": line 3 of the note of " + commit + " (record " + ids[0] + "): " + gaveUp + "\n" +
		record.Ref + ": line 5 of the note of " + commit + " (record " + ids[1] + "): " + gaveUp + "\n" +
		record.Ref + ": line 7 of the note of " + commit + " (record " + ids[2] + "): schema 's.json': the checks of 2 records with it have not ended, and this one is not checked\n"
	if messages != want {
		t.Errorf("List told the user\n%swant\n%s", messages, want)
	}
	// What is in the way goes without its check.
	for _, id := range ids {
		if err := record.Remove(t.Context(), gitIn(repo.Dir), commit, id); err != nil {
			t.Errorf("Remove(%s): %v", id, err)
		}
	}
	if _, messages, err := list(t, repo); err != nil || messages != "" {
		t.Errorf("List without them: %v, and it told the user %q", err, messages)
	}
}

// A record can be the one that takes long, with a schema that is quick for all
// others: those are listed.
func TestListGivesUpOneRecordAndChecksTheOthersOfItsSchema(t *testing.T) {
	record.SetCheckLimit(t, 500*time.Millisecond)
	repo, commit := committed(t, map[string]string{
		"limit.json": `{"$schema":"` + draft2020 + `","properties":{"y":{"items":{"minimum":0}}}}`,
	})
	// Each of the numbers takes some 10 ms to compare.
	slow := rec(`"y":[1e1000000` + strings.Repeat(",1e1000000", 500) + `]`)
	addWith(t, repo, commit, "limit.json", rec(`"y":[1]`))
	if _, err := gitIn(repo.Dir).WithStdin(strings.NewReader(stored("limit.json", slow))).Output(t.Context(), "notes", "--ref=strand/records", "append", "-F", "-", commit); err != nil {
		t.Fatal(err)
	}
	repo.Git("notes", "--ref=strand/records", "append", "-m", stored("limit.json", rec(`"y":[2]`)), commit)
	out, messages, err := list(t, repo)
	if invalid, ok := errors.AsType[*record.InvalidError](err); !ok || invalid.Lines != 1 || strings.Count(messages, "\n") != 1 || !strings.Contains(messages, ": line 3 of the note of ") {
		t.Errorf("List: %v, and it told the user %q, want the one line", err, messages)
	}
	if want := printed(repo, commit, stored("limit.json", rec(`"y":[1]`))) + printed(repo, commit, stored("limit.json", rec(`"y":[2]`))); out != want {
		t.Errorf("List printed %q, want %q", out, want)
	}
}

func TestAddAndListEndWhenTheUserInterruptsACheckThatDoesNot(t *testing.T) {
	repo, commit := committed(t, map[string]string{"s.json": endless()})
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	if _, err := record.Add(ctx, gitIn(repo.Dir), commit, "s.json", rec("")); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("Add: %v, want it to end as its context does", err)
	}

	repo.Git("notes", "--ref=strand/records", "add", "-m", stored("s.json", rec("")), commit)
	ctx, cancel = context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	var out, messages strings.Builder
	if err := record.List(ctx, gitIn(repo.Dir), &out, &messages); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("List: %v, want it to end as its context does", err)
	}
	if out.String() != "" || messages.String() != "" {
		t.Errorf("List printed %q and told the user %q of a record that it did not check", out.String(), messages.String())
	}
}

// Each of the numbers takes some 10 ms to read. A schema that does not ask for
// them has nobody wait, and where one does, the user's interrupt ends it.
func TestManyNumbersThatAreFarFromThePoint(t *testing.T) {
	repo, commit := committed(t, map[string]string{
		"any.json":   anySchema,
		"limit.json": `{"$schema":"` + draft2020 + `","properties":{"y":{"items":{"minimum":0}}}}`,
	})
	many := rec(`"y":[1e1000000` + strings.Repeat(",1e1000000", 20000) + `]`)
	addWith(t, repo, commit, "any.json", many)
	if out, messages, err := list(t, repo); err != nil || messages != "" || out != printed(repo, commit, stored("any.json", many)) {
		t.Errorf("List: %v, it told the user %q and printed %d bytes", err, messages, len(out))
	}

	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	if _, err := record.Add(ctx, gitIn(repo.Dir), commit, "limit.json", many); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("Add: %v, want it to end as its context does", err)
	}
	// On standard input: an argument of a command is not that long.
	if _, err := gitIn(repo.Dir).WithStdin(strings.NewReader(stored("limit.json", many))).Output(t.Context(), "notes", "--ref=strand/records", "add", "-f", "-F", "-", commit); err != nil {
		t.Fatal(err)
	}
	ctx, cancel = context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	if err := record.List(ctx, gitIn(repo.Dir), io.Discard, io.Discard); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("List: %v, want it to end as its context does", err)
	}
}
