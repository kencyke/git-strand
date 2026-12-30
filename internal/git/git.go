// Package git runs the git program found on PATH and splits its
// machine-readable output.
//
// git is looked up on PATH on purpose: a wrapper placed there, for instance to
// enforce a repository's hooks, then applies to everything git-strand runs.
//
// Only output that git documents as stable is meant to be parsed: plumbing
// commands, --porcelain formats and -z. Messages written for people change
// between git versions and with the user's language.
package git

import (
	"context"
	"errors"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/kencyke/git-strand/internal/proc"
)

// WorktreeRefs name, below refs/, the refs that each worktree has for itself,
// as those of a bisect or of a rebase that is going on. All other refs are
// shared by the worktrees of a repository.
var WorktreeRefs = []string{"bisect", "worktree", "rewritten"}

// GitlinkMode is the mode of a tree or index entry that is a submodule: a
// commit of another repository.
const GitlinkMode = "160000"

// pathspecVariables change what a pathspec means to every git command: with
// one of them set, a path is a pattern, or matches in any case. git-strand
// writes the pathspecs of the commands whose output it reads, so those run
// without the variables. git also refuses some of the commands with one set,
// as check-ignore, and some of the variables together.
var pathspecVariables = []string{"GIT_LITERAL_PATHSPECS", "GIT_GLOB_PATHSPECS", "GIT_NOGLOB_PATHSPECS", "GIT_ICASE_PATHSPECS"}

// Git runs git commands with a fixed working directory, environment and input.
// The zero value is not usable; create one with New. Methods that return a Git
// leave the receiver unchanged.
type Git struct {
	runner proc.Runner
	dir    string
	env    []string
	unset  []string
	stdin  io.Reader
}

// New returns a Git that runs in the current directory with the inherited
// environment, which is the repository the user invoked "git strand" in:
// git passes on what it was told with -C, --git-dir and --work-tree.
func New(runner proc.Runner) Git {
	return Git{runner: runner}
}

// In returns a Git that runs in dir, a directory of the same repository. If git
// was told where the repository is, a relative path does not hold in dir; use
// AtTop to go to the top of the working tree.
//
// For a directory of another repository, including another worktree and a
// submodule, use InOtherRepo. A Git that came from there is cut loose from the
// repository git-strand was started in, and In then holds for any directory.
func (g Git) In(dir string) Git {
	g.dir = dir
	return g
}

// AtTop returns a Git that runs in top, the top of the working tree that g runs
// in. "git --git-dir=../.git --work-tree=.." passes on both paths as they are,
// relative to the directory it was started in, so they are made absolute.
func (g Git) AtTop(ctx context.Context, top string) (Git, error) {
	_, hasGitDir := os.LookupEnv("GIT_DIR")
	_, hasWorkTree := os.LookupEnv("GIT_WORK_TREE")
	if hasGitDir || hasWorkTree {
		gitDir, err := g.Output(ctx, "rev-parse", "--absolute-git-dir")
		if err != nil {
			return Git{}, err
		}
		g = g.WithEnv("GIT_DIR="+gitDir, "GIT_WORK_TREE="+top)
	}
	return g.In(top), nil
}

// InOtherRepo returns a Git that runs in dir and finds its repository from
// there. Variables such as GIT_DIR and GIT_INDEX_FILE, which git sets when it
// was started with --git-dir or runs a hook, would otherwise keep pointing at
// the repository git-strand was started in.
func (g Git) InOtherRepo(ctx context.Context, dir string) (Git, error) {
	out, err := g.Output(ctx, "rev-parse", "--local-env-vars")
	if err != nil {
		return Git{}, err
	}
	g.dir = dir
	g.unset = slices.Clip(g.unset)
	g.env = slices.Clone(g.env)
	for name := range strings.FieldsSeq(out) {
		// Configuration given on the command line ("git -c key=value strand")
		// is the user's and still applies. git makes the same exception when
		// it runs a command in a submodule.
		if name == "GIT_CONFIG_PARAMETERS" || name == "GIT_CONFIG_COUNT" {
			continue
		}
		g.unset = append(g.unset, name)
		// What AtTop has set comes after what is unset.
		g.env = slices.DeleteFunc(g.env, func(entry string) bool { return strings.HasPrefix(entry, name+"=") })
	}
	return g, nil
}

// InGitDir returns a Git for the repository at gitDir that does not look for
// its work tree. The repository of a submodule names its work tree, and git
// fails if that is gone, as it is while the working tree is on a branch
// without the submodule. Only what needs no work tree runs there.
func (g Git) InGitDir(gitDir string) Git {
	return g.In(gitDir).WithEnv("GIT_DIR="+gitDir, "GIT_WORK_TREE="+gitDir)
}

// WithEnv returns a Git that adds the KEY=VALUE entries to git's environment.
func (g Git) WithEnv(env ...string) Git {
	g.env = append(slices.Clip(g.env), env...)
	return g
}

// WithStdin returns a Git whose commands read from stdin.
func (g Git) WithStdin(stdin io.Reader) Git {
	g.stdin = stdin
	return g
}

// StdoutToStderr returns a Git whose Run sends what git prints on its standard
// output to the user's standard error. A command whose own standard output is
// for another program to read uses it for the git commands it shows to the
// user.
func (g Git) StdoutToStderr() Git {
	g.runner.Stdout = g.runner.Stderr
	return g
}

// Output runs git and returns what it printed, without the final newline.
// git's stderr is not shown; it becomes part of the error if git fails.
//
// A pathspec means what it means without the variables of the user that
// change it, as GIT_ICASE_PATHSPECS. Set one with WithEnv to have it.
func (g Git) Output(ctx context.Context, args ...string) (string, error) {
	out, err := g.runner.Output(ctx, g.read(args))
	if err != nil {
		return "", err
	}
	return strings.TrimSuffix(string(out), "\n"), nil
}

// OutputWithWarnings is Output, and shows the user what git wrote to its
// stderr if it succeeded: a warning, as that the name of a commit is one of
// two refs.
func (g Git) OutputWithWarnings(ctx context.Context, args ...string) (string, error) {
	out, err := g.runner.OutputWithWarnings(ctx, g.read(args))
	if err != nil {
		return "", err
	}
	return strings.TrimSuffix(string(out), "\n"), nil
}

// OutputZ runs git with arguments that make it print NUL-terminated records,
// such as -z, and returns the records.
func (g Git) OutputZ(ctx context.Context, args ...string) ([]string, error) {
	out, err := g.runner.Output(ctx, g.read(args))
	if err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return nil, nil
	}
	return strings.Split(strings.TrimSuffix(string(out), "\x00"), "\x00"), nil
}

// RefValue returns the object that ref is at, which is empty if the repository
// has no ref of that very name.
//
// "git rev-parse" takes a name as that of a ref below refs/tags, refs/heads
// and refs/remotes as well: without the ref refs/notes/x, it answers with the
// branch refs/heads/refs/notes/x.
func (g Git) RefValue(ctx context.Context, ref string) (string, error) {
	// The refs below ref are listed as well.
	refs, err := g.Output(ctx, "for-each-ref", "--format=%(objectname) %(refname)", ref)
	if err != nil {
		return "", err
	}
	for line := range strings.Lines(refs) {
		if object, name, _ := strings.Cut(strings.TrimSuffix(line, "\n"), " "); name == ref {
			return object, nil
		}
	}
	return "", nil
}

// Printable returns s as a message for the user has it. git prints a path or
// the subject of a commit as it is where it is asked for NUL-terminated
// records, and with core.quotePath off it leaves much in a path that it
// quotes itself. See proc.Printable for what is quoted.
func Printable(s string) string { return proc.Printable(s) }

// PrintableRemote returns remote, a name or a URL, as a message has it:
// without the password or the token that a URL can have.
func PrintableRemote(remote string) string { return proc.Printable(proc.WithoutUser(remote)) }

// Run runs git connected to the user's terminal. Use it for commands whose
// output is for the user to read, such as push or worktree add.
func (g Git) Run(ctx context.Context, args ...string) error {
	return g.runner.Run(ctx, g.command(args))
}

// ExitedWith reports whether err is a program that ran and exited with code.
// git uses 1 for an answer of "no" to commands that ask a question.
func ExitedWith(err error, code int) bool {
	failed, ok := errors.AsType[*proc.Error](err)
	return ok && failed.ExitCode == code
}

func (g Git) command(args []string) proc.Command {
	return proc.Command{Name: "git", Args: args, Dir: g.dir, Env: g.env, Unset: g.unset, Stdin: g.stdin}
}

// read is the command of args whose output is read here.
func (g Git) read(args []string) proc.Command {
	c := g.command(args)
	c.Unset = slices.Concat(c.Unset, pathspecVariables)
	return c
}
