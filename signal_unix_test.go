//go:build unix

package main

import (
	"bytes"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/kencyke/git-strand/internal/testutil/gittest"
)

// A hook that tells that it runs and then does not end: the command is in the
// middle of "git worktree add" for as long as the test wants.
const waitingHook = "#!/bin/sh\necho hook started >&2\nexec sleep 600\n"

// limit is how long a test waits for the command, to start the hook and to end.
const limit = time.Minute

// A shell that runs a script takes a command that died of SIGINT as the wish
// of the user to end the script, and goes on with the next command after one
// that exited, whatever its exit code. So the command dies of the signal that
// ends it, as git does, and for SIGTERM a shell then reports 143 and not 130.
//
// The test runs git-strand without git in front: run as "git strand", the git
// in front dies of a signal that it gets itself, whatever this program does.
func TestACommandThatASignalEndsDiesOfTheSignal(t *testing.T) {
	for _, sig := range []syscall.Signal{syscall.SIGINT, syscall.SIGTERM} {
		t.Run(sig.String(), func(t *testing.T) {
			if signal.Ignored(sig) {
				t.Skipf("%v is ignored in the test, and so in the command that it starts", sig)
			}
			status, stderr := endWorktreeAddWith(t, sig, nil)
			if !status.Signaled() || status.Signal() != sig {
				t.Errorf("the command ended with %s, want it to die of %v", describe(status), sig)
			}
			wantNoErrorMessage(t, stderr)
		})
	}
}

// A program that is started with SIGINT ignored, as a shell without job
// control starts "command &", cannot die of it. The exit code is then what a
// shell reports for the death.
func TestACommandThatCannotDieOfTheSignalExitsWithItsCode(t *testing.T) {
	ignoring := []string{"/bin/sh", "-c", `trap "" INT; exec "$@"`, "sh"}
	status, stderr := endWorktreeAddWith(t, syscall.SIGINT, ignoring)
	if !status.Exited() || status.ExitStatus() != 128+int(syscall.SIGINT) {
		t.Errorf("the command ended with %s, want exit status %d", describe(status), 128+int(syscall.SIGINT))
	}
	wantNoErrorMessage(t, stderr)
}

// endWorktreeAddWith starts "git-strand worktree add" behind the command line
// in wrapper, sends sig to it once git waits for the post-checkout hook, and
// returns how the command ended and what it wrote to standard error.
func endWorktreeAddWith(t *testing.T, sig syscall.Signal, wrapper []string) (syscall.WaitStatus, string) {
	t.Helper()
	repo := gittest.NewRepo(t)
	repo.Commit("one")
	hook := filepath.Join(repo.Dir, ".git", "hooks", "post-checkout")
	if err := os.WriteFile(hook, []byte(waitingHook), 0o700); err != nil { //nolint:gosec // G306: a hook has to be executable
		t.Fatal(err)
	}

	// The test binary is git-strand when that is its name: see TestMain.
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	program := filepath.Join(t.TempDir(), "git-strand")
	if err := os.Symlink(self, program); err != nil {
		t.Fatal(err)
	}
	argv := slices.Concat(wrapper, []string{program, "worktree", "add", "one"})

	errPath := filepath.Join(t.TempDir(), "stderr")
	errFile, err := os.Create(errPath)
	if err != nil {
		t.Fatal(err)
	}
	defer errFile.Close() //nolint:errcheck // the command writes the file, and the test reads it by its path
	devNull, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer devNull.Close() //nolint:errcheck // nothing was written

	// A process group of its own: the hook outlives git, and the group is how
	// the test ends it.
	process, err := os.StartProcess(argv[0], argv, &os.ProcAttr{
		Dir:   repo.Dir,
		Files: []*os.File{devNull, devNull, errFile},
		Sys:   &syscall.SysProcAttr{Setpgid: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	killGroup := func() { _ = syscall.Kill(-process.Pid, syscall.SIGKILL) }
	t.Cleanup(killGroup)
	// A command that the signal does not end is not waited for without end.
	deadline := time.Now().Add(limit)
	defer time.AfterFunc(limit, killGroup).Stop()

	// Sent before the command listens for signals, the signal would end it
	// as it ends any program, and the test would show nothing.
	for !bytes.Contains(readFile(t, errPath), []byte("hook started")) {
		if time.Now().After(deadline) {
			t.Fatalf("the hook did not start; standard error:\n%s", readFile(t, errPath))
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := process.Signal(sig); err != nil {
		t.Fatal(err)
	}
	state, err := process.Wait()
	if err != nil {
		t.Fatal(err)
	}
	status, ok := state.Sys().(syscall.WaitStatus)
	if !ok {
		t.Fatalf("the system tells the end of a process as %T", state.Sys())
	}
	return status, string(readFile(t, errPath))
}

func readFile(t *testing.T, path string) []byte {
	t.Helper()
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return content
}

// wantNoErrorMessage fails the test if the command reported an error: what
// fails on the way out of a command that the user ended is not worth reading,
// and it is no worktree that could not be finished.
func wantNoErrorMessage(t *testing.T, stderr string) {
	t.Helper()
	for line := range strings.Lines(stderr) {
		if strings.HasPrefix(line, "git-strand: ") || strings.HasPrefix(line, "To ") {
			t.Errorf("standard error has %q, want no message of an error:\n%s", line, stderr)
		}
	}
}

func describe(status syscall.WaitStatus) string {
	if status.Signaled() {
		return "a death of " + status.Signal().String()
	}
	return fmt.Sprintf("exit status %d", status.ExitStatus())
}
