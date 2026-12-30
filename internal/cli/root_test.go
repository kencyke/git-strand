package cli

import (
	"bytes"
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/urfave/cli/v3"

	"github.com/kencyke/git-strand/internal/testutil/gittest"
)

// run executes the command line in-process and returns what a caller of the binary would see.
func run(t *testing.T, args ...string) (stdout, stderr string, code int) {
	t.Helper()
	return runWith(t, nil, args...)
}

// runWith is run for a command line that also has the extra commands.
func runWith(t *testing.T, extra []*cli.Command, args ...string) (stdout, stderr string, code int) {
	t.Helper()
	var out, errOut bytes.Buffer
	root := New(Options{Version: "v0.0.0-test", Stdin: strings.NewReader(""), Stdout: &out, Stderr: &errOut})
	root.Commands = append(root.Commands, extra...)
	err := root.Run(t.Context(), append([]string{rootName}, args...))
	code = report(err, &errOut)
	return out.String(), errOut.String(), code
}

func TestExitCodes(t *testing.T) {
	tests := []struct {
		name       string
		args       []string
		wantCode   int
		wantStdout string
		wantStderr string
	}{
		{name: "no arguments shows help", args: nil, wantCode: exitOK, wantStdout: "USAGE:"},
		{name: "help flag", args: []string{"-h"}, wantCode: exitOK, wantStdout: "git strand [global options]"},
		{name: "version", args: []string{"--version"}, wantCode: exitOK, wantStdout: "git-strand version v0.0.0-test\n"},
		{name: "unknown command", args: []string{"nope"}, wantCode: exitUsage, wantStderr: "git-strand: 'nope' is not a git-strand command\nSee 'git-strand -h'.\n"},
		{name: "unknown flag", args: []string{"--nope"}, wantCode: exitUsage, wantStderr: "See 'git-strand -h'.\n"},
		{name: "unknown help topic", args: []string{"help", "nope"}, wantCode: exitUsage, wantStderr: "No help topic for 'nope'"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stdout, stderr, code := run(t, tt.args...)
			if code != tt.wantCode {
				t.Errorf("exit code = %d, want %d (stderr: %q)", code, tt.wantCode, stderr)
			}
			if !strings.Contains(stdout, tt.wantStdout) {
				t.Errorf("stdout = %q, want it to contain %q", stdout, tt.wantStdout)
			}
			if !strings.Contains(stderr, tt.wantStderr) {
				t.Errorf("stderr = %q, want it to contain %q", stderr, tt.wantStderr)
			}
			if tt.wantCode == exitOK && stderr != "" {
				t.Errorf("stderr = %q, want it empty on success", stderr)
			}
			if tt.wantCode != exitOK && stdout != "" {
				t.Errorf("stdout = %q, want it empty on failure", stdout)
			}
		})
	}
}

// The probe stands in for a real command: it asks git one question through the
// Git every command action receives.
func runWithProbe(t *testing.T, args ...string) (stdout, stderr string, code int) {
	t.Helper()
	probe := &cli.Command{
		Name: "probe",
		Action: func(ctx context.Context, cmd *cli.Command) error {
			top, err := gitFrom(ctx).Output(ctx, "rev-parse", "--show-toplevel")
			if err != nil {
				return err
			}
			_, err = fmt.Fprintln(cmd.Root().Writer, top)
			return err
		},
	}
	return runWith(t, []*cli.Command{probe}, args...)
}

func TestCommandsRunGitInTheCurrentRepository(t *testing.T) {
	repo := gittest.NewRepo(t)
	t.Chdir(repo.Dir)

	stdout, stderr, code := runWithProbe(t, "probe")

	if code != exitOK || stdout != repo.Dir+"\n" || stderr != "" {
		t.Errorf("stdout = %q, stderr = %q, exit code = %d", stdout, stderr, code)
	}
}

func TestVerboseTracesGitCommands(t *testing.T) {
	repo := gittest.NewRepo(t)
	t.Chdir(repo.Dir)

	for _, args := range [][]string{{"--verbose", "probe"}, {"probe", "--verbose"}} {
		stdout, stderr, code := runWithProbe(t, args...)

		if code != exitOK || stdout != repo.Dir+"\n" {
			t.Errorf("%v: stdout = %q, exit code = %d", args, stdout, code)
		}
		if want := "+ git rev-parse --show-toplevel\n"; stderr != want {
			t.Errorf("%v: stderr = %q, want %q", args, stderr, want)
		}
	}
}

func TestGitFailureIsReportedOnce(t *testing.T) {
	gittest.Isolate(t)
	t.Chdir(t.TempDir())

	stdout, stderr, code := runWithProbe(t, "probe")

	if code != exitFailure || stdout != "" {
		t.Errorf("stdout = %q, exit code = %d, want failure without output", stdout, code)
	}
	if !strings.HasPrefix(stderr, "git-strand: `git rev-parse --show-toplevel` exited with 128: ") || strings.Count(stderr, "\n") != 1 {
		t.Errorf("stderr = %q, want one line naming the failed git command", stderr)
	}
}

// The library gives every command a "help" command with the alias "h". Where
// a command takes a name or a ref, the first argument is the user's.
func TestHelpIsANameLikeAnyOther(t *testing.T) {
	for _, name := range []string{"help", "h"} {
		t.Run(name, func(t *testing.T) {
			repo := gittest.NewRepo(t)
			repo.WriteFile(".gitignore", ".worktrees\n")
			head := repo.Commit("first")
			t.Chdir(repo.Dir)

			// No ref, and so a mistake in the command line: not a request for help.
			for _, command := range []string{"create", "remove"} {
				stdout, stderr, code := run(t, "snapshot", command, name)
				if want := "git-strand: invalid snapshot ref '" + name + "': a snapshot is named by its ref, as refs/strand/snapshots/" + name + ", "; code != exitUsage || stdout != "" || !strings.HasPrefix(stderr, want) {
					t.Errorf("snapshot %s: exit code = %d, stdout = %q, stderr = %q, want a usage error that starts with %q", command, code, stdout, stderr, want)
				}
			}
			ref := "refs/strand/" + name
			stdout, stderr, code := run(t, "snapshot", "create", ref)
			if code != exitOK || stdout != head+"\n" {
				t.Errorf("snapshot create: exit code = %d, stdout = %q, stderr = %q, want the commit %q alone", code, stdout, stderr, head)
			}
			if got := repo.Git("rev-parse", ref); got != head {
				t.Errorf("%s = %q, want %q", ref, got, head)
			}

			path := filepath.Join(repo.Dir, ".worktrees", name)
			stdout, stderr, code = run(t, "worktree", "add", name)
			if code != exitOK || stdout != path+"\n" {
				t.Errorf("worktree add: exit code = %d, stdout = %q, stderr = %q, want the path %q alone", code, stdout, stderr, path)
			}

			if stdout, stderr, code = run(t, "worktree", "remove", name); code != exitOK || stdout != "" {
				t.Errorf("worktree remove: exit code = %d, stdout = %q, stderr = %q", code, stdout, stderr)
			}
			if stdout, stderr, code = run(t, "snapshot", "remove", ref); code != exitOK || stdout != "" {
				t.Errorf("snapshot remove: exit code = %d, stdout = %q, stderr = %q", code, stdout, stderr)
			}
		})
	}
}

// A command that takes no arguments does not take "help" either.
func TestHelpIsNoArgumentOfACommandWithoutCommands(t *testing.T) {
	for _, args := range [][]string{{"man", "help"}, {"completion", "bash", "h"}} {
		stdout, stderr, code := run(t, args...)
		want := "git-strand: unexpected argument '" + args[len(args)-1] + "'\n"
		if code != exitUsage || stdout != "" || !strings.HasPrefix(stderr, want) {
			t.Errorf("%q: exit code = %d, stdout = %q, stderr = %q, want a usage error that starts with %q", args, code, stdout, stderr, want)
		}
	}
}
