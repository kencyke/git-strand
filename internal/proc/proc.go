// Package proc starts external programs. It is the only package that imports
// os/exec, so every child process is traced, cancelled and given its
// environment the same way.
package proc

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// waitAfterInterrupt is how long an interrupted child gets to exit before it is killed.
const waitAfterInterrupt = 10 * time.Second

// Command describes one program invocation.
type Command struct {
	Name string
	Args []string
	// Dir is the working directory; empty means the current one.
	Dir string
	// Env holds KEY=VALUE entries added to the inherited environment.
	Env []string
	// Unset names variables removed from the inherited environment.
	Unset []string
	// Stdin is the input of the program. If nil, Run falls back to the
	// Runner's Stdin and Output gives the program no input.
	Stdin io.Reader
}

// Runner starts programs on behalf of one invocation of git-strand.
type Runner struct {
	// Stdin, Stdout and Stderr are what Run connects a program to.
	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer
	// Trace, if set, receives one line per program started.
	Trace io.Writer
}

// Error reports a program that could not be started or exited unsuccessfully.
type Error struct {
	Name string
	Args []string
	Dir  string
	// ExitCode is -1 if the program did not start or was ended by a signal.
	ExitCode int
	// Stdout and Stderr are what the program wrote there. They are empty for
	// Run, which lets the program write to the user directly. Only Stderr is
	// in the message.
	Stdout string
	Stderr string
	Err    error
}

func (e *Error) Error() string {
	var b strings.Builder
	fmt.Fprintf(&b, "`%s`", commandLine(e.Name, e.Args))
	if e.Dir != "" {
		fmt.Fprintf(&b, " in %s", Printable(e.Dir))
	}
	if _, exited := errors.AsType[*exec.ExitError](e.Err); exited && e.ExitCode >= 0 {
		fmt.Fprintf(&b, " exited with %d", e.ExitCode)
	} else {
		// The path is the directory, if that is not there, and the message
		// has it already.
		fmt.Fprintf(&b, " failed: %v", WithoutPath(e.Err))
	}
	if stderr := strings.TrimSpace(e.Stderr); stderr != "" {
		// git cuts a URL at its first '@', and a password can have one.
		fmt.Fprintf(&b, ": %s", WithoutUser(stderr))
	}
	return b.String()
}

func (e *Error) Unwrap() error { return e.Err }

// Output runs the program and returns what it wrote to stdout. Its stderr is
// not shown; it becomes part of the error if the program fails.
func (r Runner) Output(ctx context.Context, c Command) ([]byte, error) {
	stdout, _, err := r.output(ctx, c)
	return stdout, err
}

// OutputWithWarnings is Output for a program whose warnings are for the user:
// once it has succeeded, what it wrote to stderr goes to the Runner's Stderr.
// If it fails, that is part of the error and nothing else, as with Output.
func (r Runner) OutputWithWarnings(ctx context.Context, c Command) ([]byte, error) {
	stdout, stderr, err := r.output(ctx, c)
	if err != nil || len(stderr) == 0 || r.Stderr == nil {
		return stdout, err
	}
	if _, err := r.Stderr.Write(stderr); err != nil {
		return nil, err
	}
	return stdout, nil
}

// output runs the program and returns what it wrote to stdout and, if it
// succeeded, to stderr.
func (r Runner) output(ctx context.Context, c Command) (stdout, stderr []byte, err error) {
	var out, errOut bytes.Buffer
	cmd := r.prepare(ctx, c)
	cmd.Stdin = c.Stdin
	cmd.Stdout = &out
	cmd.Stderr = &errOut
	if err := cmd.Run(); err != nil {
		failed := newError(c, cmd, err, errOut.String())
		failed.Stdout = out.String()
		return nil, nil, failed
	}
	return out.Bytes(), errOut.Bytes(), nil
}

// Run runs the program connected to the Runner's streams, so the user sees its
// output as it is produced and can answer its prompts.
func (r Runner) Run(ctx context.Context, c Command) error {
	cmd := r.prepare(ctx, c)
	cmd.Stdin = cmp.Or(c.Stdin, r.Stdin)
	cmd.Stdout = r.Stdout
	cmd.Stderr = r.Stderr
	if err := cmd.Run(); err != nil {
		return newError(c, cmd, err, "")
	}
	return nil
}

func (r Runner) prepare(ctx context.Context, c Command) *exec.Cmd {
	if r.Trace != nil {
		// Tracing is diagnostic output; failing to write it must not fail the command.
		_, _ = fmt.Fprintln(r.Trace, traceLine(c))
	}
	// The program name and arguments are built by this module, never by a shell.
	cmd := exec.CommandContext(ctx, c.Name, c.Args...) //nolint:gosec // G204: running caller-chosen programs is this package's purpose
	cmd.Dir = c.Dir
	if len(c.Env) > 0 || len(c.Unset) > 0 {
		cmd.Env = environment(os.Environ(), c.Unset, c.Env)
	}
	// On cancellation ask the program to stop, as Ctrl-C in a terminal would,
	// rather than killing it mid-write.
	cmd.Cancel = func() error { return cmd.Process.Signal(os.Interrupt) }
	cmd.WaitDelay = waitAfterInterrupt
	return cmd
}

func newError(c Command, cmd *exec.Cmd, err error, stderr string) *Error {
	// ProcessState is nil if the program did not start; ExitCode is then -1.
	return &Error{Name: c.Name, Args: c.Args, Dir: c.Dir, ExitCode: cmd.ProcessState.ExitCode(), Stderr: stderr, Err: err}
}

// environment returns base without the variables named in unset, followed by add.
func environment(base, unset, add []string) []string {
	env := make([]string, 0, len(base)+len(add))
	for _, entry := range base {
		name, _, _ := strings.Cut(entry, "=")
		if !slices.Contains(unset, name) {
			env = append(env, entry)
		}
	}
	return append(env, add...)
}

func traceLine(c Command) string {
	var b strings.Builder
	b.WriteString("+ ")
	for _, entry := range c.Env {
		name, value, _ := strings.Cut(entry, "=")
		b.WriteString(name + "=" + Quote(value) + " ")
	}
	b.WriteString(commandLine(c.Name, c.Args))
	if c.Dir != "" {
		// Quoted for a shell too: an interactive zsh knows no comments, unless
		// told to, and takes this for more arguments.
		b.WriteString("  # in " + Quote(c.Dir))
	}
	return b.String()
}

// userOfURL is who a URL is for, up to the last '@' before its path.
var userOfURL = regexp.MustCompile(`([A-Za-z][A-Za-z0-9+.-]*://)[^/\s]*@`)

// accountSchemes are the schemes of a URL for ssh, in lower case. Who such a
// URL is for is the name of an account, and no password.
var accountSchemes = []string{"ssh", "git+ssh", "ssh+git"}

// WithoutUser returns s without the part of each URL in it that says who the
// URL is for, which can be a password or a token with any scheme but ssh. git leaves it out of its own messages as well: a message goes to
// more people than the configuration or the command line that has the URL, as
// with the log of a CI.
func WithoutUser(s string) string {
	return userOfURL.ReplaceAllStringFunc(s, func(found string) string {
		scheme, _, _ := strings.Cut(found, "://")
		if slices.Contains(accountSchemes, strings.ToLower(scheme)) {
			return found
		}
		return scheme + "://"
	})
}

// commandLine returns the command for a message, without who a URL is for.
func commandLine(name string, args []string) string {
	words := make([]string, 0, 1+len(args))
	words = append(words, Quote(name))
	for _, arg := range args {
		words = append(words, Quote(WithoutUser(arg)))
	}
	return strings.Join(words, " ")
}

// Printable returns s as a message for the user has it: quoted, as a string
// of Go is, if it has anything that is not a character to show. A path or an
// argument can have a newline in it, or the codes that make a terminal move
// its cursor and erase a line, and the message would show a line that nobody
// wrote, or hide one.
//
// The result is not for a shell, which runs what is in such quotes. A word of
// a command goes through Quote instead.
func Printable(s string) string {
	if isPrintable(s) {
		return s
	}
	return strconv.Quote(s)
}

// isPrintable reports whether s has nothing but characters to show.
func isPrintable(s string) bool {
	return utf8.ValidString(s) && !strings.ContainsFunc(s, func(r rune) bool { return !unicode.IsPrint(r) })
}

// WithoutPath returns err without the paths in it, if it is an error of the
// system. The system names a path as it is, so a message that is to say which
// one it was has the path as Printable returns it, and this after it.
func WithoutPath(err error) error {
	if failed, ok := errors.AsType[*fs.PathError](err); ok {
		return fmt.Errorf("%s: %w", failed.Op, failed.Err)
	}
	if failed, ok := errors.AsType[*os.LinkError](err); ok {
		return fmt.Errorf("%s: %w", failed.Op, failed.Err)
	}
	return err
}

// Quote renders a word so that pasting it into a POSIX shell gives the same
// word, and so that a message can have it: like that of Printable, the result
// has nothing but characters to show.
func Quote(word string) string {
	if !isPrintable(word) {
		return quoteEscaped(word)
	}
	const safe = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789%+,-./:=@_^"
	if word != "" && strings.Trim(word, safe) == "" {
		return word
	}
	return "'" + strings.ReplaceAll(word, "'", `'\''`) + "'"
}

// quoteEscaped is Quote for a word that has something that is not a character
// to show. The escapes of $'...' are in POSIX since 2024, and bash and zsh
// have long had them. An older shell, as dash, takes them for what they look
// like. It gets another word then, but runs nothing in it: there is no single
// quote before the last one, as that of the word is an escape by its number.
func quoteEscaped(word string) string {
	var b strings.Builder
	b.WriteString("$'")
	for len(word) > 0 {
		r, size := utf8.DecodeRuneInString(word)
		char := word[:size]
		word = word[size:]
		switch {
		case r == '\n':
			b.WriteString(`\n`)
		case r == '\t':
			b.WriteString(`\t`)
		case r == '\\':
			b.WriteString(`\\`)
		case r != '\'' && isPrintable(char):
			b.WriteString(char)
		default:
			// Three digits each, so that no digit after them is taken for one more.
			for _, c := range []byte(char) {
				fmt.Fprintf(&b, `\%03o`, c)
			}
		}
	}
	b.WriteString("'")
	return b.String()
}
