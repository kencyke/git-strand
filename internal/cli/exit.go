package cli

import (
	"errors"
	"fmt"
	"io"

	"github.com/urfave/cli/v3"

	"github.com/kencyke/git-strand/internal/proc"
	"github.com/kencyke/git-strand/internal/snapshot"
	"github.com/kencyke/git-strand/internal/worktree"
)

// Exit codes. Add a command-specific code here when a command needs one that a
// caller is meant to branch on.
const (
	exitOK      = 0
	exitFailure = 1
	// exitUsage: the command line itself is wrong (unknown command or flag, missing argument).
	exitUsage = 2
	// exitUnsaved: "worktree remove" found work that would be lost with the
	// worktree, and removed nothing.
	exitUnsaved = 3
	// exitIncomplete: "worktree add" created the worktree and could not finish
	// it. The worktree is there, unlike after any other failure.
	exitIncomplete = 4
	// exitLeftOut: "snapshot fetch" got all snapshots but those that it named.
	exitLeftOut = 5
	// exitSignal plus the number of the signal is what a shell reports for a
	// program that died of the signal: 130 for Ctrl-C, 143 for SIGTERM. A
	// command that such a signal ends dies of it, and exits with this code
	// only where it cannot.
	exitSignal = 128
)

const libraryUnknownHelpTopic = 3

// usageError marks an error as a mistake in the command line. command is the
// full name of the command whose help explains the correct usage.
type usageError struct {
	err     error
	command string
}

func (e *usageError) Error() string { return e.err.Error() }
func (e *usageError) Unwrap() error { return e.err }

func newUsageError(cmd *cli.Command, err error) error {
	return &usageError{err: err, command: cmd.FullName()}
}

// report prints err the way git prints its own errors and returns the exit code.
func report(err error, stderr io.Writer) int {
	if err == nil {
		return exitOK
	}
	message := fmt.Sprintf("%s: %v\n", rootName, err)
	code := exitFailure
	if usage, ok := errors.AsType[*usageError](err); ok {
		message += fmt.Sprintf("See '%s -h'.\n", usage.command)
		code = exitUsage
	}
	if unsaved, ok := errors.AsType[*worktree.UnsavedError](err); ok {
		message += fmt.Sprintf("To remove it all the same: git strand worktree remove --force %s\n", unsaved.Name)
		code = exitUnsaved
	}
	if incomplete, ok := errors.AsType[*worktree.IncompleteError](err); ok {
		if incomplete.SubmodulesPending {
			message += fmt.Sprintf("To go on: git -C %s submodule update --init --recursive\n", proc.Quote(incomplete.Path))
		}
		code = exitIncomplete
		// With --force: a submodule that git cloned and could not check out
		// looks to "remove" like one whose every file was deleted. And
		// unlocked first: "remove" leaves a locked worktree alone.
		unlock := ""
		if incomplete.Locked {
			unlock = fmt.Sprintf("git worktree unlock %s && ", proc.Quote(incomplete.Path))
		}
		message += fmt.Sprintf("To start again, first: %sgit strand worktree remove --force %s\n", unlock, incomplete.Name)
	}
	if exists, ok := errors.AsType[*snapshot.ExistsError](err); ok {
		message += fmt.Sprintf("To use the ref again, first: git strand snapshot remove %s\n", exists.Ref)
		message += "Take another ref if the snapshot was pushed: whoever has fetched it keeps the commit that it was.\n"
	}
	if left, ok := errors.AsType[*snapshot.NotFetchedError](err); ok {
		message += "All others are fetched.\n" + left.Advice()
		code = exitLeftOut
	}
	// The only exit code urfave/cli picks itself is 3, for "help <unknown topic>".
	// A program that was run has an exit code as well, which says nothing of
	// the command line: a hook of git can exit with 3.
	if _, ran := errors.AsType[*proc.Error](err); !ran {
		if coder, ok := errors.AsType[cli.ExitCoder](err); ok && coder.ExitCode() == libraryUnknownHelpTopic {
			code = exitUsage
		}
	}
	// A failed write to stderr has nowhere left to be reported.
	_, _ = io.WriteString(stderr, message)
	return code
}
