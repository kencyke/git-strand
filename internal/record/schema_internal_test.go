package record

import (
	"errors"
	"math/big"
	"strings"
	"testing"

	"github.com/kencyke/git-strand/internal/git"
	"github.com/kencyke/git-strand/internal/proc"
	"github.com/kencyke/git-strand/internal/testutil/gittest"
)

func TestSchemasOfCompilesAFileOnce(t *testing.T) {
	repo := gittest.NewRepo(t)
	const text = `{"$schema":"https://json-schema.org/draft/2020-12/schema","type":"object"}`
	repo.WriteFile("s.json", text)
	repo.WriteFile("copy.json", text)
	// The same file, and YAML by its name.
	repo.WriteFile("copy.yaml", text)
	first := repo.Commit("first")
	repo.WriteFile("other.json", `{"$schema":"https://json-schema.org/draft/2020-12/schema","type":"array"}`)
	second := repo.Commit("second")

	sources := []source{
		{commit: first, path: "s.json"},
		{commit: second, path: "s.json"},
		{commit: second, path: "copy.json"},
		{commit: second, path: "copy.yaml"},
		{commit: second, path: "other.json"},
		{commit: first, path: "other.json"},
	}
	schemas, err := schemasOf(t.Context(), git.New(proc.Runner{}).In(repo.Dir), sources)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range sources[:5] {
		if schemas[s].err != nil || schemas[s].compiled == nil {
			t.Fatalf("the schema of %v: %v", s, schemas[s].err)
		}
	}
	same := schemas[sources[0]].compiled
	for _, s := range sources[1:3] {
		if schemas[s].compiled != same {
			t.Errorf("the schema of %v was compiled again, and is the file of %v", s, sources[0])
		}
	}
	for _, s := range sources[3:5] {
		if schemas[s].compiled == same {
			t.Errorf("the schema of %v is that of %v", s, sources[0])
		}
	}
	if schemas[sources[5]].err == nil {
		t.Errorf("the schema of %v is there, and the commit has no such file", sources[5])
	}
}

// The library reads the numbers of a record with math/big, and stops the
// program at one that math/big does not take.
func TestCanBeComparedAgreesWithMathBig(t *testing.T) {
	zeros := strings.Repeat("0", 1000)
	for _, number := range []string{
		"0", "-0", "0.0", "1", "-12.50", "1e5", "1E+5", "1e-5", "10e00005",
		"1e1000000", "1e1000001", "-1e1000000", "-1e+1000001", "1e-1000000", "1e-1000001",
		"1.5e1000001", "1.5e1000002", "1.5e-999999", "1.5e-1000000", "1.0e-1000000",
		"0." + zeros + "1e-998999", "0." + zeros + "1e-999000", "0." + zeros + "1e1001001", "0." + zeros + "1e1001002",
		"0e1000001", "-0.00e-1000001", "0e9223372036854775807", "0e9223372036854775808",
		"1e9223372036854775807", "1.5e-9223372036854775808", "1e99999999999999999999",
	} {
		_, want := new(big.Rat).SetString(number)
		if got := canBeCompared(number); got != want {
			t.Errorf("canBeCompared(%.40s) = %t, and math/big says %t", number, got, want)
		}
	}
}

// The library that checks a record runs in a goroutine of its own, where
// nothing else could recover a mistake of it: the program would stop in the
// middle of what List prints.
func TestWithinReturnsAPanicAsAnError(t *testing.T) {
	var none *struct{ value int }
	_, err := within(t.Context(), func() (int, error) { return none.value, nil })
	if err == nil || !strings.HasPrefix(err.Error(), "the check has failed, which is a mistake in git-strand or in what it is built with: ") || !strings.Contains(err.Error(), "nil pointer") {
		t.Errorf("within: %v, want the panic as an error", err)
	}
	failed := errors.New("failed")
	if value, err := within(t.Context(), func() (int, error) { return 1, failed }); value != 1 || !errors.Is(err, failed) {
		t.Errorf("within: %d and %v, want what the work returned", value, err)
	}
}

// A size is how much of the text the blob is. One that is more than there is,
// or less than nothing, is an error and nothing to cut the text at.
func TestNextBlobRefusesASizeThatTheTextDoesNotHave(t *testing.T) {
	if blob, rest, err := nextBlob("abc blob 2\nhi\nabd blob 0\n"); err != nil || blob != "hi" || rest != "abd blob 0\n" {
		t.Errorf("nextBlob = %q, %q, %v", blob, rest, err)
	}
	for _, header := range []string{"abc blob 3", "abc blob -1", "abc blob x", "abc tree 2", "abc missing"} {
		if _, _, err := nextBlob(header + "\nhi"); err == nil || !strings.Contains(err.Error(), header) {
			t.Errorf("nextBlob(%q) = %v, want an error that has the header", header, err)
		}
	}
}
