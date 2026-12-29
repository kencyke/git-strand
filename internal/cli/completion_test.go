package cli

import (
	"strings"
	"testing"
)

func TestCompletionScripts(t *testing.T) {
	tests := []struct {
		shell string
		want  []string
	}{
		// "complete ... git-strand" completes the binary; _git_strand is what git's completion calls.
		{shell: "bash", want: []string{"complete -o bashdefault -o default -F __git_strand_main git-strand\n", "\n_git_strand() {\n"}},
		// zsh's git completion calls _git-strand with "strand" as the first word.
		{shell: "zsh", want: []string{"#compdef git-strand\n", "request[1]=git-strand\n"}},
		{shell: "fish", want: []string{"complete -c git-strand "}},
	}
	for _, tt := range tests {
		t.Run(tt.shell, func(t *testing.T) {
			stdout, stderr, code := run(t, "completion", tt.shell)
			if code != exitOK || stderr != "" {
				t.Fatalf("exit code = %d, stderr = %q", code, stderr)
			}
			for _, want := range tt.want {
				if !strings.Contains(stdout, want) {
					t.Errorf("script lacks %q", want)
				}
			}
		})
	}
}

func TestCompletionUsageErrors(t *testing.T) {
	tests := []struct {
		name       string
		args       []string
		wantStderr string
	}{
		{name: "unknown shell", args: []string{"completion", "tcsh"}, wantStderr: "git-strand: 'tcsh' is not a git-strand completion command\nSee 'git-strand completion -h'.\n"},
		// There is no Windows build, so the library's PowerShell script is not offered.
		{name: "powershell", args: []string{"completion", "pwsh"}, wantStderr: "git-strand: 'pwsh' is not a git-strand completion command"},
		{name: "extra argument", args: []string{"completion", "bash", "extra"}, wantStderr: "git-strand: unexpected argument 'extra'\nSee 'git-strand completion bash -h'.\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stdout, stderr, code := run(t, tt.args...)
			if code != exitUsage || stdout != "" || !strings.HasPrefix(stderr, tt.wantStderr) {
				t.Errorf("exit code = %d, stdout = %q, stderr = %q, want usage error %q", code, stdout, stderr, tt.wantStderr)
			}
		})
	}
}

// The completion scripts ask the binary for candidates with this flag.
func TestCompletionCandidates(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want string
	}{
		{name: "commands", args: []string{"--generate-shell-completion"}, want: "worktree:create and remove worktrees that are ready to work in\nsnapshot:record a working tree as a commit, without moving its branch\nrecord:keep JSON records on commits, each checked against its schema\nman:print the manual page\nhelp:Shows a list of commands or help for one command\ncompletion:print a shell completion script\n"},
		{name: "shells", args: []string{"completion", "--generate-shell-completion"}, want: "bash:print the completion script for bash\nzsh:print the completion script for zsh\nfish:print the completion script for fish\nhelp:Shows a list of commands or help for one command\n"},
		{name: "commands of a command", args: []string{"worktree", "--generate-shell-completion"}, want: "add:create a worktree with its submodules and the ignored files it needs\npath:print the path of a worktree\nremove:remove a worktree unless work would be lost with it\nhelp:Shows a list of commands or help for one command\n"},
		{name: "flags", args: []string{"man", "-", "--generate-shell-completion"}, want: "--help:show help\n--verbose:print each git command before it runs\n"},
		// Not "help": after the name comes a <commit-ish>.
		{name: "nothing after a name", args: []string{"worktree", "add", "topic", "--generate-shell-completion"}, want: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stdout, stderr, code := run(t, tt.args...)
			if code != exitOK || stderr != "" || stdout != tt.want {
				t.Errorf("exit code = %d, stderr = %q, stdout = %q, want %q", code, stderr, stdout, tt.want)
			}
		})
	}
}
