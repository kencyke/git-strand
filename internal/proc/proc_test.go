package proc

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func sh(script string) Command {
	return Command{Name: "sh", Args: []string{"-c", script}}
}

func TestOutputReturnsStdout(t *testing.T) {
	out, err := Runner{}.Output(t.Context(), sh("printf 'a\\n'; printf 'noise' >&2"))
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != "a\n" {
		t.Errorf("output = %q, want %q", out, "a\n")
	}
}

func TestOutputFailureCarriesExitCodeAndStderr(t *testing.T) {
	_, err := Runner{}.Output(t.Context(), sh("echo reason >&2; exit 3"))
	procErr, ok := errors.AsType[*Error](err)
	if !ok {
		t.Fatalf("error = %v, want *Error", err)
	}
	if procErr.ExitCode != 3 {
		t.Errorf("ExitCode = %d, want 3", procErr.ExitCode)
	}
	want := "`sh -c 'echo reason >&2; exit 3'` exited with 3: reason"
	if err.Error() != want {
		t.Errorf("message = %q, want %q", err.Error(), want)
	}
}

func TestOutputWithWarningsShowsStderrOnceTheProgramHasSucceeded(t *testing.T) {
	var stderr bytes.Buffer
	r := Runner{Stderr: &stderr}

	out, err := r.OutputWithWarnings(t.Context(), Command{Name: "sh", Args: []string{"-c", "echo out; echo warning >&2"}})
	if err != nil || string(out) != "out\n" || stderr.String() != "warning\n" {
		t.Errorf("OutputWithWarnings = %q, %v, and the user was told %q; want the output, and the warning for the user", out, err, stderr.String())
	}

	// What a program that fails has to say is in the error, and there alone.
	stderr.Reset()
	_, err = r.OutputWithWarnings(t.Context(), Command{Name: "sh", Args: []string{"-c", "echo why >&2; exit 3"}})
	if failed, ok := errors.AsType[*Error](err); !ok || failed.ExitCode != 3 || failed.Stderr != "why\n" || stderr.Len() > 0 {
		t.Errorf("OutputWithWarnings = %v, and the user was told %q; want an error with the exit code 3 and stderr, and nothing for the user", err, stderr.String())
	}

	// Without a place for it, a warning is dropped, as Output drops it.
	if out, err := (Runner{}).OutputWithWarnings(t.Context(), Command{Name: "sh", Args: []string{"-c", "echo out; echo warning >&2"}}); err != nil || string(out) != "out\n" {
		t.Errorf("without Stderr, OutputWithWarnings = %q, %v, want the output", out, err)
	}
}

func TestOutputFailureToStart(t *testing.T) {
	_, err := Runner{}.Output(t.Context(), Command{Name: "git-strand-no-such-program"})
	procErr, ok := errors.AsType[*Error](err)
	if !ok {
		t.Fatalf("error = %v, want *Error", err)
	}
	if procErr.ExitCode != -1 {
		t.Errorf("ExitCode = %d, want -1", procErr.ExitCode)
	}
	if !strings.Contains(err.Error(), "failed:") {
		t.Errorf("message = %q, want it to say the program failed to run", err.Error())
	}
}

func TestRunStreamsToTheRunner(t *testing.T) {
	var stdout, stderr bytes.Buffer
	r := Runner{Stdin: strings.NewReader("from runner"), Stdout: &stdout, Stderr: &stderr}
	if err := r.Run(t.Context(), sh("cat; echo err >&2")); err != nil {
		t.Fatal(err)
	}
	if stdout.String() != "from runner" || stderr.String() != "err\n" {
		t.Errorf("stdout = %q, stderr = %q", stdout.String(), stderr.String())
	}
}

func TestCommandStdinOverridesTheRunner(t *testing.T) {
	var stdout bytes.Buffer
	r := Runner{Stdin: strings.NewReader("from runner"), Stdout: &stdout}
	c := sh("cat")
	c.Stdin = strings.NewReader("from command")
	if err := r.Run(t.Context(), c); err != nil {
		t.Fatal(err)
	}
	if stdout.String() != "from command" {
		t.Errorf("stdout = %q", stdout.String())
	}
}

func TestDirEnvAndUnset(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PROC_TEST_INHERITED", "inherited")
	t.Setenv("PROC_TEST_REMOVED", "removed")
	c := sh(`pwd -P; echo "${PROC_TEST_INHERITED-unset} ${PROC_TEST_REMOVED-unset} ${PROC_TEST_ADDED-unset}"`)
	c.Dir = dir
	c.Env = []string{"PROC_TEST_ADDED=added"}
	c.Unset = []string{"PROC_TEST_REMOVED"}
	out, err := Runner{}.Output(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	// macOS reaches its temporary directory through a symlink; `pwd -P` prints the target.
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	want := resolved + "\ninherited unset added\n"
	if string(out) != want {
		t.Errorf("output = %q, want %q", out, want)
	}
}

func TestTrace(t *testing.T) {
	var trace bytes.Buffer
	c := Command{Name: "true", Args: []string{"plain", "two words", "", "it's"}, Dir: "/", Env: []string{"KEY=a value"}}
	if err := (Runner{Trace: &trace}).Run(t.Context(), c); err != nil {
		t.Fatal(err)
	}
	want := `+ KEY='a value' true plain 'two words' '' 'it'\''s'  # in /` + "\n"
	if trace.String() != want {
		t.Errorf("trace = %q, want %q", trace.String(), want)
	}
}

// The directory can be that of a submodule, whose path is the commit's to choose.
func TestErrorAndTraceQuoteWhatIsNotACharacterToShow(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "v\x1b[1A\x1b[2Kx")
	var trace bytes.Buffer
	run := func() error {
		_, err := Runner{Trace: &trace}.Output(t.Context(), Command{Name: "sh", Args: []string{"-c", "exit 3", "a\nb"}, Dir: dir})
		return err
	}
	// The system names the directory in its error too.
	missing := run()
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	trace.Reset()
	exited := run()

	tests := []struct{ name, message, dir string }{
		{name: "error of a directory that is not there", message: missing.Error(), dir: `v\x1b[1A\x1b[2Kx"`},
		{name: "error of an exit", message: exited.Error(), dir: `v\x1b[1A\x1b[2Kx"`},
		// Some shells take a comment for more arguments, so it is quoted for them.
		{name: "trace", message: strings.TrimSuffix(trace.String(), "\n"), dir: `v\033[1A\033[2Kx'`},
	}
	for _, tt := range tests {
		if strings.ContainsAny(tt.message, "\n\x1b") {
			t.Errorf("%s = %q, want the directory and the argument quoted", tt.name, tt.message)
		}
		for _, want := range []string{tt.dir, `$'a\nb'`} {
			if !strings.Contains(tt.message, want) {
				t.Errorf("%s = %q, want %s in it", tt.name, tt.message, want)
			}
		}
	}
}

// quoted are words and what Quote makes of them.
var quoted = []struct{ word, want string }{
	{"plain/word-1.txt", `plain/word-1.txt`},
	{"", `''`},
	{"two words", `'two words'`},
	{"it's", `'it'\''s'`},
	{`$(echo run) \n`, `'$(echo run) \n'`},
	{"日本語", `'日本語'`},
	{"a\nb\tc", `$'a\nb\tc'`},
	{"v\x1b[2Kx", `$'v\033[2Kx'`},
	// The digit is not a part of the escape.
	{"\x011", `$'\0011'`},
	{"gpj.\u202eexe", `$'gpj.\342\200\256exe'`},
	{"日本\n", `$'日本\n'`},
	{"\xff", `$'\377'`},
	{"\ufffd\n", "$'\ufffd\\n'"},
	{"'$(echo run)`echo run`\\\x1b", "$'\\047$(echo run)`echo run`\\\\\\033'"},
}

// git leaves out who a URL is for as well. A message of the CI or of an agent
// goes to more people than the configuration that has the URL.
func TestErrorAndTraceLeaveOutWhoAURLIsFor(t *testing.T) {
	var trace strings.Builder
	args := []string{"-c", "exit 3", "https://me:secret@example.com/a/b.git", "http://token@example.com/", "ssh://git@example.com/a@b", "https://example.com/a@b", "https://me:p@ss@example.com/c", "ftp://me:secret@example.com/d", "HTTPS://me@example.com/e", "sftp://me:secret@example.com/f", "s3://key:secret@bucket/g", "SSH://git@example.com/h"}
	_, err := Runner{Trace: &trace}.Output(t.Context(), Command{Name: "sh", Args: args})
	if err == nil {
		t.Fatal("no error")
	}
	const want = "https://example.com/a/b.git http://example.com/ ssh://git@example.com/a@b https://example.com/a@b https://example.com/c ftp://example.com/d HTTPS://example.com/e sftp://example.com/f s3://bucket/g SSH://git@example.com/h"
	for _, got := range []string{err.Error(), trace.String()} {
		if !strings.Contains(got, want) {
			t.Errorf("got %q, want %q in it", got, want)
		}
	}
}

func TestErrorLeavesOutWhoAURLIsForInWhatTheProgramSays(t *testing.T) {
	_, err := Runner{}.Output(t.Context(), Command{Name: "sh", Args: []string{"-c", `echo "fatal: unable to access 'https://ss@example.com/r.git/'" >&2; exit 3`}})
	if err == nil || !strings.HasSuffix(err.Error(), "exited with 3: fatal: unable to access 'https://example.com/r.git/'") {
		t.Errorf("got %v", err)
	}
}

func TestQuote(t *testing.T) {
	for _, tt := range quoted {
		if got := Quote(tt.word); got != tt.want {
			t.Errorf("Quote(%q) = %s, want %s", tt.word, got, tt.want)
		}
	}
}

// A shell that does not know $'...', as dash, gets another word from it. No
// shell may run what is in the word.
func TestAShellTakesWhatQuoteReturnsForTheWord(t *testing.T) {
	for _, shell := range []string{"sh", "bash", "zsh"} {
		t.Run(shell, func(t *testing.T) {
			knows, err := Runner{}.Output(t.Context(), Command{Name: shell, Args: []string{"-c", `printf %s $'\047'`}})
			if err != nil {
				t.Skipf("no %s: %v", shell, err)
			}
			for _, tt := range quoted {
				out, err := Runner{}.Output(t.Context(), Command{Name: shell, Args: []string{"-c", "printf %s " + Quote(tt.word)}})
				if err != nil {
					t.Errorf("%q: %v", tt.word, err)
					continue
				}
				got := string(out)
				if string(knows) == "'" && got != tt.word {
					t.Errorf("the shell takes %s for %q, want %q", Quote(tt.word), got, tt.word)
				}
				if strings.Count(got, "echo run") != strings.Count(tt.word, "echo run") {
					t.Errorf("the shell takes %s for %q: it ran what is in the word", Quote(tt.word), got)
				}
			}
		})
	}
}

func TestWithoutPath(t *testing.T) {
	other := errors.New("other")
	tests := []struct {
		name string
		err  error
		is   error
		want string
	}{
		{name: "of a path", err: &fs.PathError{Op: "open", Path: "x\x1b", Err: fs.ErrPermission}, is: fs.ErrPermission, want: "open: permission denied"},
		{name: "of two paths", err: &os.LinkError{Op: "symlink", Old: "x\x1b", New: "y\x1b", Err: fs.ErrExist}, is: fs.ErrExist, want: "symlink: file already exists"},
		{name: "of no path", err: other, is: other, want: "other"},
	}
	for _, tt := range tests {
		if got := WithoutPath(tt.err); got.Error() != tt.want || !errors.Is(got, tt.is) {
			t.Errorf("%s: WithoutPath = %q, want %q, which is %v", tt.name, got, tt.want, tt.is)
		}
	}
}

func TestCancellationStopsTheProgram(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	time.AfterFunc(100*time.Millisecond, cancel)
	start := time.Now()
	err := Runner{}.Run(ctx, Command{Name: "sleep", Args: []string{"30"}})
	if err == nil {
		t.Fatal("Run returned nil for a cancelled program")
	}
	// The program ends by the interrupt signal, so there is no exit code.
	procErr, ok := errors.AsType[*Error](err)
	if !ok || procErr.ExitCode != -1 {
		t.Errorf("error = %v, want *Error with ExitCode -1", err)
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Errorf("Run took %v to return after cancellation", elapsed)
	}
}
