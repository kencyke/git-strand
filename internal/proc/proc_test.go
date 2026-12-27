package proc

import (
	"bytes"
	"context"
	"errors"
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

	messages := map[string]string{"error of a directory that is not there": missing.Error(), "error of an exit": exited.Error(), "trace": strings.TrimSuffix(trace.String(), "\n")}
	for name, message := range messages {
		if strings.ContainsAny(message, "\n\x1b") {
			t.Errorf("%s = %q, want the directory and the argument quoted", name, message)
		}
		for _, want := range []string{`v\x1b[1A\x1b[2Kx"`, `"'a\nb'"`} {
			if !strings.Contains(message, want) {
				t.Errorf("%s = %q, want %s in it", name, message, want)
			}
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
