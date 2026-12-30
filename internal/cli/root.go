// Package cli defines the git-strand command line: its commands, flags and help.
//
// Files here only translate a command line into a call. What a command does
// lives in its own package under internal/.
package cli

import (
	"context"
	"errors"
	"io"
	"os"
	"os/signal"
	"syscall"

	"github.com/urfave/cli/v3"

	"github.com/kencyke/git-strand/internal/buildinfo"
	"github.com/kencyke/git-strand/internal/git"
	"github.com/kencyke/git-strand/internal/proc"
)

const rootName = "git-strand"

// Options are the process-level inputs of the command line.
type Options struct {
	Version string
	Stdin   io.Reader
	Stdout  io.Writer
	Stderr  io.Writer
}

// Main runs the command line. It returns the exit code and, if Ctrl-C or
// SIGTERM ended the command, that signal: the caller is to die of it, as git
// does, and exits with the code only where it cannot.
func Main(args []string, stdin io.Reader, stdout, stderr io.Writer) (code int, ended os.Signal) {
	ctx, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)
	// Not stopped before the process ends: a second Ctrl-C, while the
	// programs that were started end, is to end nothing in the middle.
	received := make(chan os.Signal, 1)
	signal.Notify(received, os.Interrupt, syscall.SIGTERM)
	go func() {
		select {
		case sig := <-received:
			cancel(&signalError{signal: sig})
		case <-ctx.Done():
		}
	}()
	root := New(Options{Version: buildinfo.Version(), Stdin: stdin, Stdout: stdout, Stderr: stderr})
	err := root.Run(ctx, args)
	if by, ok := errors.AsType[*signalError](context.Cause(ctx)); ok {
		// The user ended the command; whatever error that produced on the
		// way out is not worth reading.
		return by.exitCode(), by.signal
	}
	return report(err, stderr), nil
}

// signalError is why the context of a command ended: a signal was received.
type signalError struct {
	signal os.Signal
}

func (e *signalError) Error() string { return "received signal: " + e.signal.String() }

// exitCode is what a shell reports for a program that died of the signal.
func (e *signalError) exitCode() int {
	number, ok := e.signal.(syscall.Signal)
	if !ok {
		return exitFailure
	}
	return exitSignal + int(number)
}

// New builds the command tree.
//
// Command and flag definitions must not vary by operating system: the man page
// shipped in every release archive is generated once, on the build host.
func New(o Options) *cli.Command {
	root := &cli.Command{
		Name:      rootName,
		Usage:     "git commands for coding agent sessions that work in parallel",
		UsageText: "git strand [global options] <command> [command options] [arguments]",
		Description: `The commands are for multiple sessions of a coding agent that work in one repository at once, each in a worktree of its own. Run a command as "git strand <command>".

Where a remote is given as a URL with a password or a token, the messages of the commands leave that part out, as those of git do. An "@" in a password is written as %40: git itself shows what comes after another "@".

"git strand -h" prints a summary of the commands and "git strand <command> -h" the options of one command. "git strand --help" opens the manual page.`,
		Version: o.Version,
		Commands: []*cli.Command{
			worktreeCommand(),
			snapshotCommand(),
			recordCommand(),
			manCommand(),
		},
		EnableShellCompletion:           true,
		ConfigureShellCompletionCommand: configureCompletion,
		Reader:                          o.Stdin,
		Writer:                          o.Stdout,
		ErrWriter:                       o.Stderr,
		Flags: []cli.Flag{
			&cli.BoolFlag{Name: flagVerbose, Usage: "print each git command before it runs"},
		},
		ArgValidator: validateArguments,
		// Errors are printed and turned into an exit code in one place, report.
		ExitErrHandler: func(context.Context, *cli.Command, error) {},
		OnUsageError: func(_ context.Context, cmd *cli.Command, err error, _ bool) error {
			return newUsageError(cmd, err)
		},
		Before: func(ctx context.Context, cmd *cli.Command) (context.Context, error) {
			runner := proc.Runner{Stdin: o.Stdin, Stdout: o.Stdout, Stderr: o.Stderr}
			if cmd.Bool(flagVerbose) {
				runner.Trace = o.Stderr
			}
			return context.WithValue(ctx, gitKey{}, git.New(runner)), nil
		},
	}
	withoutHelpCommand(root)
	return root
}

// withoutHelpCommand keeps the library from adding its "help" command, and
// the alias "h", to the commands below cmd that have no commands of their
// own. There the first argument is the user's: "git strand snapshot create h"
// makes the snapshot h. Help for these commands is "-h".
func withoutHelpCommand(cmd *cli.Command) {
	if len(cmd.Commands) == 0 {
		cmd.HideHelpCommand = true
		return
	}
	for _, sub := range cmd.Commands {
		withoutHelpCommand(sub)
	}
}

const flagVerbose = "verbose"

type gitKey struct{}

// gitFrom returns the Git for the repository the user ran the command in.
// Every command action gets its Git here, so that --verbose applies to all of them.
func gitFrom(ctx context.Context) git.Git {
	g, ok := ctx.Value(gitKey{}).(git.Git)
	if !ok {
		panic("cli: gitFrom called outside a command action")
	}
	return g
}
