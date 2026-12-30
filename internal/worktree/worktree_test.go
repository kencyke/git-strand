package worktree_test

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/kencyke/git-strand/internal/git"
	"github.com/kencyke/git-strand/internal/proc"
	"github.com/kencyke/git-strand/internal/testutil/gittest"
	"github.com/kencyke/git-strand/internal/worktree"
)

// gitIn is the Git of a command that the user runs in dir.
func gitIn(dir string) git.Git {
	return git.New(proc.Runner{}).In(dir)
}

// add creates a worktree from the working tree at dir and returns its path
// and what the command told the user.
func add(t *testing.T, dir string, o worktree.AddOptions) (path, messages string) {
	t.Helper()
	var out bytes.Buffer
	path, err := worktree.Add(t.Context(), gitIn(dir), o, &out)
	if err != nil {
		t.Fatalf("Add(%+v): %v", o, err)
	}
	return path, out.String()
}

// filesIn lists the files and symbolic links below dir, without what git keeps for itself.
func filesIn(t *testing.T, dir string) []string {
	t.Helper()
	var files []string
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Name() == ".git" {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if !d.IsDir() {
			rel, err := filepath.Rel(dir, path)
			if err != nil {
				return err
			}
			files = append(files, filepath.ToSlash(rel))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(content)
}

func TestCheckName(t *testing.T) {
	for _, name := range []string{"fix-login", "v1.2", "a", "0_x"} {
		if err := worktree.CheckName(name); err != nil {
			t.Errorf("CheckName(%q) = %v, want it accepted", name, err)
		}
	}
	// A name is one directory, and never an option of git.
	for _, name := range []string{"", ".", "..", ".hidden", "-b", "a/b", "a b", "../up", "é"} {
		if err := worktree.CheckName(name); err == nil {
			t.Errorf("CheckName(%q) = nil, want it rejected", name)
		}
	}
}

func TestAddCopiesTheIgnoredFilesThatTheIncludeFileNames(t *testing.T) {
	repo := gittest.NewRepo(t)
	repo.WriteFile(".gitignore", ".env\nlocal/\n*.log\n")
	repo.WriteFile(".worktreeinclude", "# what a new worktree needs\n.env\nlocal/*\n!local/scratch.tmp\n*.json\ntracked.txt\n")
	repo.WriteFile("tracked.txt", "tracked")
	repo.Commit("first")
	repo.WriteFile(".env", "SECRET=1")
	repo.WriteFile("local/settings.json", "{}")
	repo.WriteFile("local/deep/more.json", "[]")
	repo.WriteFile("local/scratch.tmp", "excluded by the negated pattern")
	repo.WriteFile("debug.log", "ignored, but not named")
	repo.WriteFile("draft.json", "named, but not ignored")
	if err := os.Symlink("settings.json", filepath.Join(repo.Dir, "local", "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(repo.Dir, ".env"), 0o400); err != nil {
		t.Fatal(err)
	}

	path, messages := add(t, repo.Dir, worktree.AddOptions{Name: "topic"})

	if want := filepath.Join(repo.Dir, ".worktrees", "topic"); path != want {
		t.Errorf("path = %q, want %q", path, want)
	}
	want := []string{".env", ".gitignore", ".worktreeinclude", "local/deep/more.json", "local/link", "local/settings.json", "tracked.txt"}
	if got := filesIn(t, path); !slices.Equal(got, want) {
		t.Errorf("files of the worktree = %q, want %q", got, want)
	}
	if got := readFile(t, filepath.Join(path, ".env")); got != "SECRET=1" {
		t.Errorf(".env = %q, want the content of the original", got)
	}
	info, err := os.Lstat(filepath.Join(path, ".env"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o400 {
		t.Errorf("mode of .env = %v, want that of the original, 0400", info.Mode().Perm())
	}
	if target, err := os.Readlink(filepath.Join(path, "local", "link")); err != nil || target != "settings.json" {
		t.Errorf("local/link: target = %q, error = %v; want the symbolic link copied as one", target, err)
	}
	if !strings.Contains(messages, "Copied 4 ignored files that .worktreeinclude names.\n") {
		t.Errorf("messages = %q, want the number of files copied", messages)
	}
	if status, err := gitIn(path).Output(t.Context(), "status", "--porcelain"); err != nil || status != "" {
		t.Errorf("status of the worktree = %q, error = %v; want it clean", status, err)
	}
}

// git lists a directory that a pattern ignores as one thing, and does not look
// into it. A pattern without a slash, which matches at any level, is tried on
// what git lists; a pattern with a path leads wherever the path does.
func TestAddLooksIntoAnIgnoredDirectoryOnlyForAPath(t *testing.T) {
	repo := gittest.NewRepo(t)
	repo.WriteFile(".gitignore", ".env\nnode_modules/\nconfig/\nvendor/\n.worktreeinclude\n")
	repo.WriteFile("src/main.go", "package main\n")
	repo.Commit("first")
	repo.WriteFile(".env", "top")
	repo.WriteFile("src/.env", "next to a tracked file")
	// No pattern ignores the directory, only what is in it.
	repo.WriteFile("local/.env", "alone in its directory")
	repo.WriteFile("node_modules/pkg/.env", "of a package")
	repo.WriteFile("node_modules/pkg/index.js", "code")
	repo.WriteFile("config/secrets.json", "{}")
	repo.WriteFile("config/other.json", "{}")
	repo.WriteFile("vendor/a/config.json", "{}")
	repo.WriteFile("vendor/a/b.key", "key")

	for i, test := range []struct {
		include string
		want    []string
	}{
		{".env\n", []string{".env", "local/.env", "src/.env"}},
		{"config/secrets.json\n", []string{"config/secrets.json"}},
		{"/config/secrets.json", []string{"config/secrets.json"}},
		{"node_modules/\n", []string{"node_modules/pkg/.env", "node_modules/pkg/index.js"}},
		{"node_modules\n", []string{"node_modules/pkg/.env", "node_modules/pkg/index.js"}},
		// "**/name" means what "name" means.
		{"config.json\n", nil},
		{"**/config.json\n", nil},
		{"/**/config.json\n", nil},
		// A path after "**/" matches at any level as well, so it is tried on
		// what git lists: src/.env is a file there, vendor is a directory.
		{"**/a/config.json\n", nil},
		{"**/vendor/a/config.json\n", nil},
		{"!**/a/config.json\n**/a/config.json\n", nil},
		{"**/src/.env\n", []string{"src/.env"}},
		// So is a path that starts with any other wildcard: it names no
		// directory to look into.
		{"*/a/config.json\n", nil},
		{"*/**/config.json\n", nil},
		{"ven*/a/config.json\n", nil},
		{"v[e]ndor/a/config.json\n", nil},
		{"vendo?/a/config.json\n", nil},
		{"*/.env\n", []string{"local/.env", "src/.env"}},
		// A path that starts with a name leads into the directory.
		{"vendor/a/config.json\n", []string{"vendor/a/config.json"}},
		{"vendor/**/config.json\n", []string{"vendor/a/config.json"}},
		{"vendor/*/config.json\n", []string{"vendor/a/config.json"}},
		{"/vendor/a/*.json\n", []string{"vendor/a/config.json"}},
		{"*.json\n*.key\n", nil},
		// A pattern that takes a file back does so at any depth, as long as
		// no pattern matches a directory above the file.
		{"vendor/a/*\n!*.json\n", []string{"vendor/a/b.key"}},
		{"vendor/**\n!*.json\n", []string{"vendor/a/b.key", "vendor/a/config.json"}},
		{".env\n!local/.env\n", []string{".env", "src/.env"}},
		{"# config/\n\n.env \r\n", []string{".env", "local/.env", "src/.env"}},
	} {
		repo.WriteFile(".worktreeinclude", test.include)
		name := fmt.Sprintf("case-%d", i)

		path, messages := add(t, repo.Dir, worktree.AddOptions{Name: name})

		got := slices.DeleteFunc(filesIn(t, path), func(file string) bool {
			return file == ".gitignore" || file == "src/main.go"
		})
		if !slices.Equal(got, test.want) {
			t.Errorf("%q: copied %q, want %q", test.include, got, test.want)
		}
		if strings.Contains(messages, "arning") {
			t.Errorf("%q: messages = %q, want no warning", test.include, messages)
		}
	}
}

// The directory of the worktrees is none of the files that a worktree needs,
// whatever is in it.
func TestAddCopiesNothingOfTheDirectoryOfTheWorktrees(t *testing.T) {
	for _, dir := range []string{".worktrees", "tools/worktrees"} {
		t.Run(dir, func(t *testing.T) {
			repo := gittest.NewRepo(t)
			repo.WriteFile(".gitignore", ".env\ntools/\n")
			repo.WriteFile(".worktreeinclude", "*\n")
			repo.Commit("first")
			repo.Git("config", "strand.worktreeDir", dir)
			repo.WriteFile(".env", "top")
			repo.WriteFile("tools/bin/run", "ignored with its directory")
			add(t, repo.Dir, worktree.AddOptions{Name: "one"})
			// What a removal that failed half way leaves.
			repo.WriteFile(dir+"/leftover/.env", "not a worktree")

			path, messages := add(t, repo.Dir, worktree.AddOptions{Name: "two"})

			want := []string{".env", ".gitignore", ".worktreeinclude", "tools/bin/run"}
			if got := filesIn(t, path); !slices.Equal(got, want) {
				t.Errorf("files of the worktree = %q, want %q", got, want)
			}
			if strings.Contains(messages, "arning") {
				t.Errorf("messages = %q, want no warning", messages)
			}
		})
	}
}

// A user can have git take every pathspec as a pattern, or in any case. git
// refuses some commands then, and two of the variables together. The paths
// that are asked about here are taken as they are all the same.
func TestAddTakesPathsAsTheyAreWhateverTheEnvironmentSaysOfPathspecs(t *testing.T) {
	for _, variable := range []string{"GIT_LITERAL_PATHSPECS", "GIT_GLOB_PATHSPECS", "GIT_NOGLOB_PATHSPECS", "GIT_ICASE_PATHSPECS"} {
		t.Run(variable, func(t *testing.T) {
			repo := gittest.NewRepo(t)
			repo.WriteFile(".gitignore", "cache/\nCache/\n.env\n")
			repo.WriteFile(".worktreeinclude", "cache\n.env\n")
			repo.WriteFile("src/main.go", "package main\n")
			repo.Commit("first")
			repo.WriteFile("cache/data", "data")
			repo.WriteFile(".env", "SECRET=1")
			repo.WriteFile("src/.env", "SECRET=2")
			t.Setenv(variable, "1")

			path, _ := add(t, repo.Dir, worktree.AddOptions{Name: "topic"})

			want := []string{".env", ".gitignore", ".worktreeinclude", "cache/data", "src/.env", "src/main.go"}
			if got := filesIn(t, path); !slices.Equal(got, want) {
				t.Errorf("files of the worktree = %q, want %q", got, want)
			}
		})
	}
}

// A commit can have a link for its .worktreeinclude. One to a file is read
// as git reads it. One to what is no file, as a device without an end, is
// refused before anything is made.
func TestAddReadsOnlyAFileAsTheIncludeFile(t *testing.T) {
	t.Run("a link to a file", func(t *testing.T) {
		repo := gittest.NewRepo(t)
		repo.WriteFile(".gitignore", ".env\n")
		repo.WriteFile("include", ".env\n")
		if err := os.Symlink("include", filepath.Join(repo.Dir, ".worktreeinclude")); err != nil {
			t.Fatal(err)
		}
		repo.Commit("first")
		repo.WriteFile(".env", "SECRET=1")

		path, _ := add(t, repo.Dir, worktree.AddOptions{Name: "topic"})

		if got := readFile(t, filepath.Join(path, ".env")); got != "SECRET=1" {
			t.Errorf(".env of the worktree = %q, want the copy", got)
		}
	})

	t.Run("a link to a device", func(t *testing.T) {
		if _, err := os.Stat("/dev/zero"); err != nil {
			t.Skip("no /dev/zero")
		}
		repo := gittest.NewRepo(t)
		if err := os.Symlink("/dev/zero", filepath.Join(repo.Dir, ".worktreeinclude")); err != nil {
			t.Fatal(err)
		}
		repo.Commit("first")

		_, err := worktree.Add(t.Context(), gitIn(repo.Dir), worktree.AddOptions{Name: "topic"}, io.Discard)

		if err == nil || !strings.Contains(err.Error(), ".worktreeinclude is not a regular file") {
			t.Errorf("error = %v, want that .worktreeinclude is not a regular file", err)
		}
		if branches := repo.Git("branch", "--list", "topic"); branches != "" {
			t.Errorf("branches = %q, want nothing made", branches)
		}
	})

	// git takes no file of patterns of this size either. A file can be this
	// large and take no room, here as in a commit, which is compressed.
	t.Run("a file that is too large", func(t *testing.T) {
		repo := gittest.NewRepo(t)
		repo.WriteFile(".gitignore", ".env\n.worktreeinclude\n")
		repo.Commit("first")
		repo.WriteFile(".env", "SECRET=1")
		include := filepath.Join(repo.Dir, ".worktreeinclude")
		write(t, include, ".env\n")
		if err := os.Truncate(include, 100<<20); err != nil {
			t.Fatal(err)
		}

		_, err := worktree.Add(t.Context(), gitIn(repo.Dir), worktree.AddOptions{Name: "topic"}, io.Discard)

		if err == nil || !strings.Contains(err.Error(), ".worktreeinclude is too large") {
			t.Errorf("error = %v, want that .worktreeinclude is too large", err)
		}
		if branches := repo.Git("branch", "--list", "topic"); branches != "" {
			t.Errorf("branches = %q, want nothing made", branches)
		}

		// One byte less is read, and git takes it.
		if err := os.Truncate(include, 100<<20-1); err != nil {
			t.Fatal(err)
		}
		path, _ := add(t, repo.Dir, worktree.AddOptions{Name: "topic"})
		if got := readFile(t, filepath.Join(path, ".env")); got != "SECRET=1" {
			t.Errorf(".env of the worktree = %q, want the copy", got)
		}
	})
}

func TestAddCopiesNothingWithoutAnIncludeFile(t *testing.T) {
	repo := gittest.NewRepo(t)
	repo.WriteFile(".gitignore", ".env\n")
	repo.Commit("first")
	repo.WriteFile(".env", "SECRET=1")

	path, messages := add(t, repo.Dir, worktree.AddOptions{Name: "topic"})

	if got, want := filesIn(t, path), []string{".gitignore"}; !slices.Equal(got, want) {
		t.Errorf("files of the worktree = %q, want %q", got, want)
	}
	if strings.Contains(messages, "Copied") {
		t.Errorf("messages = %q, want nothing about copying", messages)
	}
}

// The commit that is checked out can track a file that the working tree the
// command runs in ignores.
func TestAddLeavesAFileOfTheCheckoutAlone(t *testing.T) {
	repo := gittest.NewRepo(t)
	repo.WriteFile(".gitignore", "config.json\n")
	repo.WriteFile(".worktreeinclude", "config.json\n")
	repo.Commit("first")
	repo.Git("switch", "--quiet", "-c", "tracks-it")
	repo.WriteFile("config.json", "tracked")
	repo.Git("add", "--force", "config.json")
	repo.Commit("track the file")
	repo.Git("switch", "--quiet", "main")
	repo.WriteFile("config.json", "local")

	path, messages := add(t, repo.Dir, worktree.AddOptions{Name: "topic", CommitIsh: new("tracks-it")})

	if got := readFile(t, filepath.Join(path, "config.json")); got != "tracked" {
		t.Errorf("config.json = %q, want the tracked content", got)
	}
	for _, want := range []string{"warning: not copying config.json: the worktree has a file of that name\n", "Copied 0 ignored files"} {
		if !strings.Contains(messages, want) {
			t.Errorf("messages = %q, want them to contain %q", messages, want)
		}
	}
}

// The commit that is checked out can lack the .gitignore of the working tree
// the command runs in. A copy would be untracked there, for "git add --all"
// to commit.
func TestAddLeavesOutAFileThatTheWorktreeDoesNotIgnore(t *testing.T) {
	repo := gittest.NewRepo(t)
	repo.WriteFile(".worktreeinclude", ".env\nlocal/\n")
	repo.Commit("first")
	repo.Git("branch", "ignores-less")
	repo.WriteFile(".gitignore", ".env\nlocal/\n")
	repo.Commit("ignore the files")
	repo.Git("switch", "--quiet", "ignores-less")
	repo.WriteFile(".gitignore", "local/\n")
	repo.Commit("ignore one of them")
	repo.Git("switch", "--quiet", "main")
	repo.WriteFile(".env", "SECRET=1")
	repo.WriteFile("local/settings.json", "{}")

	path, messages := add(t, repo.Dir, worktree.AddOptions{Name: "topic", CommitIsh: new("ignores-less")})

	if got, want := filesIn(t, path), []string{".gitignore", ".worktreeinclude", "local/settings.json"}; !slices.Equal(got, want) {
		t.Errorf("files of the worktree = %q, want %q", got, want)
	}
	for _, want := range []string{"warning: not copying .env: git does not ignore it in the worktree\n", "Copied 1 ignored file that"} {
		if !strings.Contains(messages, want) {
			t.Errorf("messages = %q, want them to contain %q", messages, want)
		}
	}
	if status := run(t, path, "status", "--porcelain"); status != "" {
		t.Errorf("status of the worktree = %q, want it clean", status)
	}
}

// A tool that makes a directory can have git ignore it with a .gitignore
// inside, as "python -m venv" does. The copy of that file is what has git
// ignore the other copies.
func TestAddCopiesWhatAGitignoreAmongTheCopiesHides(t *testing.T) {
	repo := gittest.NewRepo(t)
	repo.WriteFile(".worktreeinclude", ".venv/\n")
	repo.Commit("first")
	repo.WriteFile(".venv/.gitignore", "*\n")
	repo.WriteFile(".venv/bin/python", "#!")

	path, messages := add(t, repo.Dir, worktree.AddOptions{Name: "topic"})

	if got, want := filesIn(t, path), []string{".venv/.gitignore", ".venv/bin/python", ".worktreeinclude"}; !slices.Equal(got, want) {
		t.Errorf("files of the worktree = %q, want %q", got, want)
	}
	if !strings.Contains(messages, "Copied 2 ignored files that") {
		t.Errorf("messages = %q, want the number of files copied", messages)
	}
	if status := run(t, path, "status", "--porcelain"); status != "" {
		t.Errorf("status of the worktree = %q, want it clean", status)
	}
}

// A .gitignore among the copies can also have git show a file that the commit
// of the worktree hides.
func TestAddLeavesOutAFileThatAGitignoreAmongTheCopiesShows(t *testing.T) {
	repo := gittest.NewRepo(t)
	repo.WriteFile(".gitignore", "/conf/\n")
	repo.WriteFile(".worktreeinclude", "conf/\n")
	repo.Commit("first")
	repo.Git("switch", "--quiet", "-c", "ignores-the-files")
	repo.WriteFile(".gitignore", "conf/*\n")
	repo.Commit("ignore the files of conf, each by itself")
	repo.Git("switch", "--quiet", "main")
	repo.WriteFile("conf/.gitignore", "!secret\n")
	repo.WriteFile("conf/secret", "content")
	repo.WriteFile("conf/other", "content")

	path, messages := add(t, repo.Dir, worktree.AddOptions{Name: "topic", CommitIsh: new("ignores-the-files")})

	if got, want := filesIn(t, path), []string{".gitignore", ".worktreeinclude", "conf/.gitignore", "conf/other"}; !slices.Equal(got, want) {
		t.Errorf("files of the worktree = %q, want %q", got, want)
	}
	for _, want := range []string{"warning: not copying conf/secret: git does not ignore it in the worktree\n", "Copied 2 ignored files that"} {
		if !strings.Contains(messages, want) {
			t.Errorf("messages = %q, want them to contain %q", messages, want)
		}
	}
	if status := run(t, path, "status", "--porcelain"); status != "" {
		t.Errorf("status of the worktree = %q, want it clean", status)
	}
}

// What a .gitignore among the copies hides is not hidden any more once that
// file is left out itself.
func TestAddLeavesOutWhatAGitignoreThatIsLeftOutHides(t *testing.T) {
	repo := gittest.NewRepo(t)
	repo.WriteFile(".worktreeinclude", "local/\n")
	repo.Commit("first")
	repo.Git("branch", "ignores-nothing")
	repo.WriteFile(".gitignore", "/local/\n")
	repo.Commit("ignore the directory")
	repo.WriteFile("local/.gitignore", "*.key\n")
	repo.WriteFile("local/deep/id.key", "content")

	path, messages := add(t, repo.Dir, worktree.AddOptions{Name: "topic", CommitIsh: new("ignores-nothing")})

	// Nor are the directories left that were made for the copies.
	if entries, err := os.ReadDir(path); err != nil || len(entries) != 2 {
		t.Errorf("the worktree has %v, error = %v; want .git and .worktreeinclude alone", entries, err)
	}
	for _, want := range []string{
		"warning: not copying local/.gitignore: git does not ignore it in the worktree\n",
		"warning: not copying local/deep/id.key: git does not ignore it in the worktree\n",
		"Copied 0 ignored files",
	} {
		if !strings.Contains(messages, want) {
			t.Errorf("messages = %q, want them to contain %q", messages, want)
		}
	}
}

// git reads a path that starts with a colon as a pathspec with magic.
func TestAddCopiesAFileWhoseNameStartsWithAColon(t *testing.T) {
	repo := gittest.NewRepo(t)
	repo.WriteFile(".gitignore", ":memory:\n/:/\n")
	repo.WriteFile(".worktreeinclude", ":memory:\n:/\n")
	repo.Commit("first")
	repo.WriteFile(":memory:", "content")
	repo.WriteFile(":/x", "content")

	path, messages := add(t, repo.Dir, worktree.AddOptions{Name: "topic"})

	if got, want := filesIn(t, path), []string{".gitignore", ".worktreeinclude", ":/x", ":memory:"}; !slices.Equal(got, want) {
		t.Errorf("files of the worktree = %q, want %q", got, want)
	}
	if !strings.Contains(messages, "Copied 2 ignored files that") {
		t.Errorf("messages = %q, want the number of files copied", messages)
	}
}

// A copy must not go through a symbolic link that the checked-out commit
// tracks: not out of the worktree, and not to another directory of it, where
// git does not ignore the file.
func TestAddDoesNotWriteThroughASymlinkOfTheWorktree(t *testing.T) {
	tests := []struct {
		name string
		// target makes the directory that the link leads to, and returns what
		// the link has for it.
		target func(t *testing.T, repo gittest.Repo) (link, dir string)
	}{
		{
			name: "out of the worktree",
			target: func(t *testing.T, _ gittest.Repo) (string, string) {
				outside := t.TempDir()
				return outside, outside
			},
		},
		{
			name: "to a directory of the worktree",
			target: func(_ *testing.T, repo gittest.Repo) (string, string) {
				repo.WriteFile("docs/readme", "tracked")
				return "docs", filepath.Join(repo.Dir, ".worktrees", "topic", "docs")
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := gittest.NewRepo(t)
			repo.WriteFile(".gitignore", "/local/\n")
			repo.WriteFile(".worktreeinclude", "local/\n")
			repo.Commit("first")
			repo.Git("switch", "--quiet", "-c", "links")
			link, dir := tt.target(t, repo)
			if err := os.Symlink(link, filepath.Join(repo.Dir, "local")); err != nil {
				t.Fatal(err)
			}
			repo.Git("add", "--force", "--all")
			repo.Commit("track a link")
			repo.Git("switch", "--quiet", "main")
			repo.WriteFile("local/secret", "content")
			repo.WriteFile("local/deep/secret", "content")

			path, messages := add(t, repo.Dir, worktree.AddOptions{Name: "topic", CommitIsh: new("links")})

			for _, name := range []string{"secret", "deep"} {
				if _, err := os.Lstat(filepath.Join(dir, name)); !errors.Is(err, fs.ErrNotExist) {
					t.Errorf("%s where the link leads: error = %v, want nothing there", name, err)
				}
			}
			for _, want := range []string{
				"warning: not copying local/secret: the worktree has a symbolic link where its directory would be\n",
				"warning: not copying local/deep/secret: the worktree has a symbolic link where its directory would be\n",
				"Copied 0 ignored files",
			} {
				if !strings.Contains(messages, want) {
					t.Errorf("messages = %q, want them to contain %q", messages, want)
				}
			}
			if status := run(t, path, "status", "--porcelain"); status != "" {
				t.Errorf("status of the worktree = %q, want it clean", status)
			}
		})
	}
}

// git clones a submodule only into an empty directory.
func TestAddLeavesOutAFileWhereTheWorktreeHasASubmodule(t *testing.T) {
	repo := gittest.NewRepo(t)
	sub := gittest.InitRepo(t)
	sub.WriteFile("sub.txt", "sub")
	sub.Commit("sub")
	repo.WriteFile(".gitignore", "/cache/\n")
	repo.WriteFile(".worktreeinclude", "cache/\n")
	repo.Commit("first")
	repo.Git("switch", "--quiet", "-c", "has-submodule")
	repo.Git("submodule", "--quiet", "add", "--force", "--", sub.Dir, "cache")
	repo.Commit("a submodule where main has ignored files")
	repo.Git("switch", "--quiet", "main")
	if err := os.RemoveAll(filepath.Join(repo.Dir, "cache")); err != nil {
		t.Fatal(err)
	}
	repo.WriteFile("cache/token", "content")

	path, messages := add(t, repo.Dir, worktree.AddOptions{Name: "topic", CommitIsh: new("has-submodule")})

	if want := "warning: not copying cache/token: the worktree has a submodule there\n"; !strings.Contains(messages, want) {
		t.Errorf("messages = %q, want them to contain %q", messages, want)
	}
	if got, want := filesIn(t, filepath.Join(path, "cache")), []string{"sub.txt"}; !slices.Equal(got, want) {
		t.Errorf("files of the submodule = %q, want %q", got, want)
	}
}

// A file that others may read can be in a directory that keeps them out.
func TestAddCopiesADirectoryAsOpenAsTheOriginalAndNoMore(t *testing.T) {
	repo := gittest.NewRepo(t)
	repo.WriteFile(".gitignore", "/secrets/\n")
	repo.WriteFile(".worktreeinclude", "secrets/\n")
	repo.Commit("first")
	repo.WriteFile("secrets/keys/id", "content")
	// The owner still has to write the files into the copy of a directory
	// that is read-only.
	modes := map[string]fs.FileMode{"secrets/keys/id": 0o644, "secrets/keys": 0o500, "secrets": 0o700}
	for name, mode := range modes {
		if err := os.Chmod(filepath.Join(repo.Dir, name), mode); err != nil {
			t.Fatal(err)
		}
	}
	// The temporary directory of the test is removed with what is in it.
	t.Cleanup(func() {
		_ = os.Chmod(filepath.Join(repo.Dir, "secrets", "keys"), 0o700) //nolint:gosec // G302: a directory, which its owner has to enter
	})

	path, _ := add(t, repo.Dir, worktree.AddOptions{Name: "topic"})

	if got := readFile(t, filepath.Join(path, "secrets", "keys", "id")); got != "content" {
		t.Errorf("secrets/keys/id = %q, want the content of the original", got)
	}
	for _, name := range []string{"secrets", "secrets/keys"} {
		info, err := os.Lstat(filepath.Join(path, name))
		if err != nil {
			t.Fatal(err)
		}
		if got := info.Mode().Perm(); got != 0o700 {
			t.Errorf("mode of %s = %v, want it open to the owner alone, as the original is", name, got)
		}
	}
}

// modeOfNew returns the mode that a file made with mode gets: the umask of
// the test takes bits away.
func modeOfNew(t *testing.T, mode fs.FileMode) fs.FileMode {
	t.Helper()
	path := filepath.Join(t.TempDir(), "new")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close() //nolint:errcheck // nothing was written
	info, err := f.Stat()
	if err != nil {
		t.Fatal(err)
	}
	return info.Mode().Perm()
}

func modeOf(t *testing.T, path string) fs.FileMode {
	t.Helper()
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	return info.Mode().Perm()
}

// The directory that keeps others from a file can be one that the commit has
// files in. The checkout makes it, as open as the umask has it.
func TestAddClosesACopyToThoseWhomADirectoryOfTheOriginalKeepsOut(t *testing.T) {
	tests := []struct {
		name string
		// closed is the directory of the working tree that lets only its
		// owner through; "." is its top.
		closed string
	}{
		{name: "directory that the commit has a file in", closed: "config"},
		{name: "directory above that one", closed: "."},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := gittest.NewRepo(t)
			repo.WriteFile(".gitignore", "*.json\n")
			repo.WriteFile(".worktreeinclude", "*.json\n")
			repo.WriteFile("config/app.yml", "tracked")
			repo.WriteFile("open/app.yml", "tracked")
			repo.Commit("first")
			repo.WriteFile("config/secrets.json", "{}")
			repo.WriteFile("open/data.json", "{}")
			modes := map[string]fs.FileMode{"config/secrets.json": 0o644, "open/data.json": 0o644, "config": 0o755, "open": 0o755, ".": 0o755}
			modes[tt.closed] = 0o700
			for name, mode := range modes {
				if err := os.Chmod(filepath.Join(repo.Dir, name), mode); err != nil {
					t.Fatal(err)
				}
			}

			path, _ := add(t, repo.Dir, worktree.AddOptions{Name: "topic"})

			if got := modeOf(t, filepath.Join(path, "config", "secrets.json")); got != 0o600 {
				t.Errorf("mode of config/secrets.json = %v, want it open to the owner alone", got)
			}
			want := modeOfNew(t, 0o644)
			if tt.closed == "." {
				want = 0o600
			}
			if got := modeOf(t, filepath.Join(path, "open", "data.json")); got != want {
				t.Errorf("mode of open/data.json = %v, want %v", got, want)
			}
			// What git made is as git made it.
			if got, want := modeOf(t, filepath.Join(path, "config")), modeOf(t, filepath.Join(path, "open")); got != want {
				t.Errorf("mode of config in the worktree = %v, want that of a directory of the checkout, %v", got, want)
			}
		})
	}
}

// A copy is in the group of whoever makes it, or of its directory. The
// original can be open to another group.
func TestAddClosesACopyToAGroupThatIsNotThatOfTheOriginal(t *testing.T) {
	other := otherGroup(t)
	repo := gittest.NewRepo(t)
	repo.WriteFile(".gitignore", "/shared/\n/own/\n")
	repo.WriteFile(".worktreeinclude", "shared/\nown/\n")
	repo.Commit("first")
	// Each in a directory at 0750.
	repo.WriteFile("shared/key", "content")
	repo.WriteFile("own/key", "content")
	for _, name := range []string{"shared/key", "own/key"} {
		if err := os.Chmod(filepath.Join(repo.Dir, name), 0o640); err != nil { //nolint:gosec // G302: open to the group, which the test is about
			t.Fatal(err)
		}
	}
	for _, name := range []string{"shared", "shared/key"} {
		if err := os.Chown(filepath.Join(repo.Dir, name), -1, other); err != nil {
			t.Fatal(err)
		}
	}

	path, _ := add(t, repo.Dir, worktree.AddOptions{Name: "topic"})

	// The directories above the files let the group through only if the umask
	// leaves that to the top of the working tree.
	file, dir := modeOfNew(t, 0o640), modeOfNew(t, 0o750)
	if modeOf(t, repo.Dir)&0o010 == 0 {
		file, dir = 0o600, 0o700
	}
	want := map[string]fs.FileMode{"shared": 0o700, "shared/key": 0o600, "own": dir, "own/key": file}
	for name, mode := range want {
		if got := modeOf(t, filepath.Join(path, name)); got != mode {
			t.Errorf("mode of %s = %v, want %v", name, got, mode)
		}
	}
	if got := readFile(t, filepath.Join(path, "shared", "key")); got != "content" {
		t.Errorf("shared/key = %q, want the content of the original", got)
	}
}

// otherGroup returns a group that the user is in and that files are not made
// in, or skips the test if there is none.
func otherGroup(t *testing.T) int {
	t.Helper()
	groups, err := os.Getgroups()
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(groups, func(group int) bool { return group != os.Getegid() })
	if i < 0 {
		t.Skip("the user is in one group alone")
	}
	return groups[i]
}

// The members of the group of a copy are not those of the group of the
// original, or of a directory above it. Who is let through there by the bit
// for the group, and who by the one for others, is not known for them.
func TestAddGivesACopyInAnotherGroupWhatTheOriginalGivesToAll(t *testing.T) {
	other := otherGroup(t)
	repo := gittest.NewRepo(t)
	repo.WriteFile(".gitignore", "*.key\n")
	repo.WriteFile(".worktreeinclude", "*.key\n")
	// The checkout makes the directories, open to all.
	for _, dir := range []string{"closed", "open", "less"} {
		repo.WriteFile(dir+"/tracked.txt", "tracked")
	}
	repo.Commit("first")
	originals := []struct {
		name      string
		mode      fs.FileMode
		dir       fs.FileMode
		dirGroup  int
		fileGroup int
		// want is the mode of the copy where the umask takes nothing away.
		want fs.FileMode
	}{
		// Only who is in both groups gets to the original.
		{name: "closed/own.key", mode: 0o640, dir: 0o750, dirGroup: other, fileGroup: os.Getegid(), want: 0o600},
		// The other group gets through, as all do, and reads as all do.
		{name: "open/all.key", mode: 0o644, dir: 0o755, dirGroup: other, fileGroup: other, want: 0o644},
		// The other group is given less than the rest, who must not be given
		// what the group lacks: its members are among them now.
		{name: "less/group.key", mode: 0o604, dir: 0o755, dirGroup: os.Getegid(), fileGroup: other, want: 0o600},
		{name: "less/dir.key", mode: 0o644, dir: 0o755, dirGroup: os.Getegid(), fileGroup: other, want: 0o644},
	}
	for _, o := range originals {
		path, dir := filepath.Join(repo.Dir, o.name), filepath.Join(repo.Dir, filepath.Dir(o.name))
		write(t, path, "content")
		for _, err := range []error{os.Chown(path, -1, o.fileGroup), os.Chmod(path, o.mode), os.Chown(dir, -1, o.dirGroup), os.Chmod(dir, o.dir)} {
			if err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := os.Chmod(repo.Dir, 0o755); err != nil { //nolint:gosec // G302: a directory that lets all through, which the test is about
		t.Fatal(err)
	}

	path, _ := add(t, repo.Dir, worktree.AddOptions{Name: "topic"})

	for _, o := range originals {
		if got, want := modeOf(t, filepath.Join(path, o.name)), modeOfNew(t, o.want); got != want {
			t.Errorf("mode of %s = %v, want %v", o.name, got, want)
		}
	}
}

// Where a directory hands its group on, a copy can be in the group of the
// original although the user makes files in another one.
func TestAddKeepsACopyOpenToTheGroupThatItSharesWithTheOriginal(t *testing.T) {
	other := otherGroup(t)
	repo := gittest.NewRepo(t)
	repo.WriteFile(".gitignore", "/team/\n")
	repo.WriteFile(".worktreeinclude", "team/\n")
	repo.Commit("first")
	repo.WriteFile("team/key", "content")
	worktrees := filepath.Join(repo.Dir, ".worktrees")
	if err := os.Mkdir(worktrees, 0o755); err != nil { //nolint:gosec // G301: as git would make it
		t.Fatal(err)
	}
	team := filepath.Join(repo.Dir, "team")
	for _, path := range []string{team, filepath.Join(team, "key"), worktrees} {
		if err := os.Chown(path, -1, other); err != nil {
			t.Fatal(err)
		}
	}
	// After the group: the system takes the bit from a directory whose group changes.
	modes := map[string]fs.FileMode{filepath.Join(team, "key"): 0o640, repo.Dir: 0o755, worktrees: 0o755 | fs.ModeSetgid}
	for path, mode := range modes {
		if err := os.Chmod(path, mode); err != nil {
			t.Fatal(err)
		}
	}

	path, _ := add(t, repo.Dir, worktree.AddOptions{Name: "topic"})

	if got, want := modeOf(t, filepath.Join(path, "team", "key")), modeOfNew(t, 0o640); got != want {
		t.Errorf("mode of team/key = %v, want %v", got, want)
	}
	if got, want := modeOf(t, filepath.Join(path, "team")), modeOfNew(t, 0o750); got != want {
		t.Errorf("mode of team = %v, want %v", got, want)
	}
	if got := readFile(t, filepath.Join(path, "team", "key")); got != "content" {
		t.Errorf("team/key = %q, want the content of the original", got)
	}
}

// The system names the file in its error, as it is.
func TestAddQuotesThePathOfACopyThatFails(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads every file")
	}
	repo := gittest.NewRepo(t)
	repo.WriteFile(".gitignore", "/gen/\n")
	repo.WriteFile(".worktreeinclude", "gen/\n")
	repo.Commit("first")
	name := "gen/x\n  (nothing else)\x1b[1A\x1b[2Kclean"
	repo.WriteFile(name, "content")
	if err := os.Chmod(filepath.Join(repo.Dir, name), 0); err != nil {
		t.Fatal(err)
	}

	_, err := worktree.Add(t.Context(), gitIn(repo.Dir), worktree.AddOptions{Name: "topic"}, io.Discard)

	if _, ok := errors.AsType[*worktree.IncompleteError](err); !ok {
		t.Fatalf("error = %v, want an IncompleteError", err)
	}
	want := `copying "gen/x\n  (nothing else)\x1b[1A\x1b[2Kclean": `
	if message := err.Error(); !strings.Contains(message, want) || strings.ContainsAny(message, "\n\x1b") {
		t.Errorf("error = %q, want it to have %q and the name nowhere as it is", message, want)
	}
}

func TestAddChecksOutSubmodulesRecursively(t *testing.T) {
	repo := gittest.NewRepo(t)
	leaf := gittest.InitRepo(t)
	leaf.WriteFile("leaf.txt", "leaf")
	leaf.Commit("leaf")
	middle := gittest.InitRepo(t)
	middle.AddSubmodule(leaf, "deps/leaf")
	repo.AddSubmodule(middle, "vendor/middle")

	path, _ := add(t, repo.Dir, worktree.AddOptions{Name: "topic"})

	if got := readFile(t, filepath.Join(path, "vendor", "middle", "deps", "leaf", "leaf.txt")); got != "leaf" {
		t.Errorf("file of the nested submodule = %q, want %q", got, "leaf")
	}
}

func TestAddChoosesTheBranchAsGitWorktreeAddDoes(t *testing.T) {
	repo := gittest.NewRepo(t)
	first := repo.Commit("first")
	repo.Git("branch", "existing")
	second := repo.Commit("second")

	tests := []struct {
		options    worktree.AddOptions
		wantBranch string
		wantCommit string
	}{
		{options: worktree.AddOptions{Name: "new-name"}, wantBranch: "new-name", wantCommit: second},
		{options: worktree.AddOptions{Name: "existing"}, wantBranch: "existing", wantCommit: first},
		{options: worktree.AddOptions{Name: "new-branch", NewBranch: new("feature/x"), CommitIsh: new(first)}, wantBranch: "feature/x", wantCommit: first},
		{options: worktree.AddOptions{Name: "reset-branch", ResetBranch: new("feature/x")}, wantBranch: "feature/x", wantCommit: second},
		{options: worktree.AddOptions{Name: "detached", Detach: true, CommitIsh: new("existing")}, wantBranch: "", wantCommit: first},
	}
	for _, tt := range tests {
		t.Run(tt.options.Name, func(t *testing.T) {
			if tt.options.ResetBranch != nil {
				// The branch is checked out in the worktree of the case before.
				repo.Git("worktree", "remove", filepath.Join(".worktrees", "new-branch"))
			}
			path, _ := add(t, repo.Dir, tt.options)

			created := gitIn(path)
			branch, err := created.Output(t.Context(), "branch", "--show-current")
			if err != nil {
				t.Fatal(err)
			}
			commit, err := created.Output(t.Context(), "rev-parse", "HEAD")
			if err != nil {
				t.Fatal(err)
			}
			if branch != tt.wantBranch || commit != tt.wantCommit {
				t.Errorf("branch = %q at %s, want %q at %s", branch, commit, tt.wantBranch, tt.wantCommit)
			}
		})
	}
}

// git locks the worktree as it makes it, so the lock is there while the
// submodules are checked out.
func TestAddKeepsTheWorktreeLocked(t *testing.T) {
	tests := []struct {
		name       string
		reason     *string
		wantListed string
	}{
		// git gives a reason of its own.
		{name: "without a reason", wantListed: "\nlocked"},
		{name: "with a reason", reason: new("session 1"), wantListed: "\nlocked session 1\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := gittest.NewRepo(t)
			repo.Commit("first")

			path, _ := add(t, repo.Dir, worktree.AddOptions{Name: "topic", Lock: true, Reason: tt.reason})

			if listed := repo.Git("worktree", "list", "--porcelain"); !strings.Contains(listed, tt.wantListed) {
				t.Errorf("git lists the worktrees as %q, want %q in it", listed, tt.wantListed)
			}
			if err := remove(t, repo.Dir, worktree.RemoveOptions{Name: "topic"}); err == nil {
				t.Error("Remove of the locked worktree succeeded, want git's refusal")
			}
			repo.Git("worktree", "unlock", path)
			if err := remove(t, repo.Dir, worktree.RemoveOptions{Name: "topic"}); err != nil {
				t.Errorf("Remove after the unlock: %v", err)
			}
		})
	}
}

// Wherever the command runs, the worktree goes below the main working tree.
// HEAD and the ignored files are those of the working tree it runs in.
func TestAddFromALinkedWorktree(t *testing.T) {
	repo := gittest.NewRepo(t)
	repo.WriteFile(".gitignore", ".env\n")
	repo.WriteFile(".worktreeinclude", ".env\n")
	repo.Commit("first")
	repo.WriteFile(".env", "from the main working tree")
	first, _ := add(t, repo.Dir, worktree.AddOptions{Name: "first"})
	if err := os.WriteFile(filepath.Join(first, ".env"), []byte("from the linked worktree"), 0o600); err != nil {
		t.Fatal(err)
	}
	run(t, first, "commit", "--quiet", "--allow-empty", "-m", "only on first")

	second, _ := add(t, first, worktree.AddOptions{Name: "second"})

	if want := filepath.Join(repo.Dir, ".worktrees", "second"); second != want {
		t.Errorf("path = %q, want %q", second, want)
	}
	if got := readFile(t, filepath.Join(second, ".env")); got != "from the linked worktree" {
		t.Errorf(".env = %q, want the file of the working tree the command ran in", got)
	}
	if subject := run(t, second, "log", "-1", "--format=%s"); subject != "only on first" {
		t.Errorf("HEAD of the worktree = %q, want the HEAD of the working tree the command ran in", subject)
	}
}

func TestAddMakesGitIgnoreTheDirectoryOfTheWorktrees(t *testing.T) {
	repo := gittest.NewRepo(t)
	repo.Commit("first")
	exclude := filepath.Join(repo.Dir, ".git", "info", "exclude")
	// A last line without a newline must not be joined with the new one.
	if err := os.WriteFile(exclude, []byte("*.swp"), 0o600); err != nil {
		t.Fatal(err)
	}

	_, messages := add(t, repo.Dir, worktree.AddOptions{Name: "one"})
	_, again := add(t, repo.Dir, worktree.AddOptions{Name: "two"})

	if got, want := readFile(t, exclude), "*.swp\n/.worktrees/\n"; got != want {
		t.Errorf("info/exclude = %q, want %q", got, want)
	}
	if want := "Added /.worktrees/ to " + exclude; !strings.Contains(messages, want) {
		t.Errorf("messages = %q, want them to contain %q", messages, want)
	}
	if strings.Contains(again, "Added") {
		t.Errorf("messages of the second worktree = %q, want nothing added twice", again)
	}
	if status := repo.Git("status", "--porcelain"); status != "" {
		t.Errorf("status of the main working tree = %q, want the worktrees ignored", status)
	}
}

func TestAddLeavesExcludeAloneIfTheDirectoryIsIgnored(t *testing.T) {
	repo := gittest.NewRepo(t)
	repo.WriteFile(".gitignore", "/.worktrees/\n")
	repo.Commit("first")
	exclude := filepath.Join(repo.Dir, ".git", "info", "exclude")
	before := readFile(t, exclude)

	_, messages := add(t, repo.Dir, worktree.AddOptions{Name: "topic"})

	if after := readFile(t, exclude); after != before {
		t.Errorf("info/exclude = %q, want it unchanged: %q", after, before)
	}
	if strings.Contains(messages, "Added") {
		t.Errorf("messages = %q, want nothing added", messages)
	}
}

// A .gitignore that is a list of what is allowed ignores every file, and no
// directory. git cannot tell which of the two a path is before it exists. And
// what a .gitignore shows, info/exclude does not hide.
func TestAddWarnsOfWorktreesThatAnAllowListShows(t *testing.T) {
	repo := gittest.NewRepo(t)
	repo.WriteFile(".gitignore", "*\n!*/\n!.gitignore\n!*.go\n")
	repo.WriteFile("main.go", "package main\n")
	repo.Commit("first")
	exclude := filepath.Join(repo.Dir, ".git", "info", "exclude")
	before := readFile(t, exclude)

	_, messages := add(t, repo.Dir, worktree.AddOptions{Name: "one"})

	if status := repo.Git("status", "--porcelain"); status != "?? .worktrees/" {
		t.Fatalf("status of the main working tree = %q, want the case that the warning is for", status)
	}
	want := "Warning: git does not ignore " + filepath.Join(repo.Dir, ".worktrees") + ": the pattern !*/ in .gitignore shows it."
	if !strings.Contains(messages, want) {
		t.Errorf("messages = %q, want them to contain %q", messages, want)
	}
	if after := readFile(t, exclude); after != before {
		t.Errorf("info/exclude = %q, want it unchanged, as a line there has no effect: %q", after, before)
	}

	repo.WriteFile(".gitignore", "*\n!*/\n!.gitignore\n!*.go\n/.worktrees/\n")
	repo.Commit("ignore the worktrees")
	_, again := add(t, repo.Dir, worktree.AddOptions{Name: "two"})

	if again != "" {
		t.Errorf("messages = %q, want none once the .gitignore hides the worktrees", again)
	}
	if status := repo.Git("status", "--porcelain"); status != "" {
		t.Errorf("status of the main working tree = %q, want the worktrees ignored", status)
	}
}

// A pattern that shows the worktrees can also be in info/exclude or in the
// file that core.excludesFile names. A line in info/exclude comes after the
// one and before the other, and hides them.
func TestAddHidesWorktreesThatAnAllowListOutsideTheWorkingTreeShows(t *testing.T) {
	const allowed = "*\n!*/\n!*.go\n"
	tests := []struct {
		name string
		// list puts the list where git reads it for repo.
		list func(t *testing.T, repo gittest.Repo)
		// before is what info/exclude has before the line for the worktrees.
		before string
	}{
		{
			name: "in info/exclude",
			list: func(t *testing.T, repo gittest.Repo) {
				write(t, filepath.Join(repo.Dir, ".git", "info", "exclude"), allowed)
			},
			before: allowed,
		},
		{
			name: "in core.excludesFile",
			list: func(t *testing.T, repo gittest.Repo) {
				// A name that says nothing: only where the file is does.
				file := filepath.Join(t.TempDir(), ".gitignore")
				write(t, file, allowed)
				write(t, filepath.Join(repo.Dir, ".git", "info", "exclude"), "")
				repo.Git("config", "core.excludesFile", file)
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := gittest.NewRepo(t)
			repo.WriteFile("main.go", "package main\n")
			repo.Commit("first")
			tt.list(t, repo)

			_, messages := add(t, repo.Dir, worktree.AddOptions{Name: "one"})

			if got, want := readFile(t, filepath.Join(repo.Dir, ".git", "info", "exclude")), tt.before+"/.worktrees/\n"; got != want {
				t.Errorf("info/exclude = %q, want %q", got, want)
			}
			if !strings.Contains(messages, "Added /.worktrees/ to ") || strings.Contains(messages, "Warning") {
				t.Errorf("messages = %q, want the line added and no warning", messages)
			}
			if status := repo.Git("status", "--porcelain"); status != "" {
				t.Errorf("status of the main working tree = %q, want the worktrees ignored", status)
			}
		})
	}
}

func TestAddKeepsTheWorktreesWhereTheConfigurationSays(t *testing.T) {
	repo := gittest.NewRepo(t)
	repo.Commit("first")
	exclude := filepath.Join(repo.Dir, ".git", "info", "exclude")
	before := readFile(t, exclude)

	t.Run("relative to the main working tree", func(t *testing.T) {
		repo.Git("config", "strand.worktreeDir", "trees/[linked]")
		path, _ := add(t, repo.Dir, worktree.AddOptions{Name: "inside"})

		if want := filepath.Join(repo.Dir, "trees", "[linked]", "inside"); path != want {
			t.Errorf("path = %q, want %q", path, want)
		}
		// The pattern matches the directory itself, not a character class.
		if got, want := readFile(t, exclude), before+`/trees/\[linked]/`+"\n"; got != want {
			t.Errorf("info/exclude = %q, want %q", got, want)
		}
		if status := repo.Git("status", "--porcelain"); status != "" {
			t.Errorf("status of the main working tree = %q, want the worktrees ignored", status)
		}
	})

	t.Run("outside the main working tree", func(t *testing.T) {
		outside, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		repo.Git("config", "strand.worktreeDir", outside)
		excluded := readFile(t, exclude)
		path, _ := add(t, repo.Dir, worktree.AddOptions{Name: "outside"})

		if want := filepath.Join(outside, "outside"); path != want {
			t.Errorf("path = %q, want %q", path, want)
		}
		if got := readFile(t, exclude); got != excluded {
			t.Errorf("info/exclude = %q, want it unchanged: %q", got, excluded)
		}
		// Remove finds the worktree by the same rule.
		if err := remove(t, repo.Dir, worktree.RemoveOptions{Name: "outside"}); err != nil {
			t.Errorf("Remove: %v", err)
		}
	})

	t.Run("the main working tree itself", func(t *testing.T) {
		repo.Git("config", "strand.worktreeDir", ".")
		var messages bytes.Buffer
		_, err := worktree.Add(t.Context(), gitIn(repo.Dir), worktree.AddOptions{Name: "nowhere"}, &messages)

		if err == nil || !strings.Contains(err.Error(), "strand.worktreeDir") {
			t.Errorf("error = %v, want one about strand.worktreeDir", err)
		}
	})
}

func TestAddRefusesAPathThatExists(t *testing.T) {
	repo := gittest.NewRepo(t)
	repo.Commit("first")
	repo.WriteFile(".worktrees/topic/keep.txt", "not a worktree")

	var messages bytes.Buffer
	_, err := worktree.Add(t.Context(), gitIn(repo.Dir), worktree.AddOptions{Name: "topic"}, &messages)

	if err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Errorf("error = %v, want that the path already exists", err)
	}
	if branches := repo.Git("branch", "--list", "topic"); branches != "" {
		t.Errorf("branches = %q, want no branch created", branches)
	}
}

// What is left to do after a failure can take long, so the worktree stays.
func TestAddKeepsAWorktreeWhoseSubmodulesItCouldNotCheckOut(t *testing.T) {
	repo := gittest.NewRepo(t)
	sub := gittest.InitRepo(t)
	sub.Commit("sub")
	repo.AddSubmodule(sub, "vendor/sub")
	if err := os.RemoveAll(sub.Dir); err != nil {
		t.Fatal(err)
	}

	var messages bytes.Buffer
	_, err := worktree.Add(t.Context(), gitIn(repo.Dir), worktree.AddOptions{Name: "topic"}, &messages)

	incomplete, ok := errors.AsType[*worktree.IncompleteError](err)
	if !ok {
		t.Fatalf("error = %v, want an IncompleteError", err)
	}
	path := filepath.Join(repo.Dir, ".worktrees", "topic")
	if incomplete.Path != path || incomplete.Name != "topic" || !incomplete.SubmodulesPending {
		t.Errorf("error = %+v, want it to name the worktree and the pending submodules", incomplete)
	}
	if _, err := os.Stat(filepath.Join(path, ".gitmodules")); err != nil {
		t.Errorf("the worktree is not there: %v", err)
	}
}

// failingHook makes the post-checkout hook of repo fail.
func failingHook(t *testing.T, repo gittest.Repo) {
	t.Helper()
	hooks := filepath.Join(repo.Dir, ".git", "hooks")
	if err := os.MkdirAll(hooks, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(hooks, "post-checkout"), []byte("#!/bin/sh\nexit 1\n"), 0o700); err != nil { //nolint:gosec // G306: a hook is a program
		t.Fatal(err)
	}
}

// git fails if the post-checkout hook does, and has made the worktree by
// then. A caller is told that it is there, and git ignores it as any other.
func TestAddKeepsAWorktreeWhosePostCheckoutHookFails(t *testing.T) {
	repo := gittest.NewRepo(t)
	repo.WriteFile(".gitignore", ".env\n")
	repo.WriteFile(".worktreeinclude", ".env\n")
	repo.Commit("first")
	repo.WriteFile(".env", "SECRET=1")
	failingHook(t, repo)

	var messages bytes.Buffer
	_, err := worktree.Add(t.Context(), gitIn(repo.Dir), worktree.AddOptions{Name: "topic", Lock: true}, &messages)

	incomplete, ok := errors.AsType[*worktree.IncompleteError](err)
	if !ok {
		t.Fatalf("error = %v, want an IncompleteError", err)
	}
	path := filepath.Join(repo.Dir, ".worktrees", "topic")
	if incomplete.Path != path || incomplete.Name != "topic" || incomplete.SubmodulesPending || !incomplete.Locked {
		t.Errorf("error = %+v, want it to name the worktree, which is locked, and no pending submodules", incomplete)
	}
	if listed := repo.Git("worktree", "list", "--porcelain"); !strings.Contains(listed, "worktree "+path+"\n") || !strings.Contains(listed, "\nlocked") {
		t.Errorf("git lists %q, want the worktree %q, locked", listed, path)
	}
	if got := readFile(t, filepath.Join(repo.Dir, ".git", "info", "exclude")); !strings.HasSuffix(got, "\n/.worktrees/\n") {
		t.Errorf("info/exclude = %q, want /.worktrees/ at its end", got)
	}
	if status := repo.Git("status", "--porcelain"); status != "" {
		t.Errorf("status of the main working tree = %q, want the worktrees ignored", status)
	}
	if got, err := worktree.Path(t.Context(), gitIn(repo.Dir), "topic"); err != nil || got != path {
		t.Errorf("Path = %q, %v; want %q", got, err, path)
	}

	// git refuses a name that it lists already, and makes nothing: the
	// worktree on the list is not one that this command made.
	if err := os.RemoveAll(path); err != nil {
		t.Fatal(err)
	}
	_, err = worktree.Add(t.Context(), gitIn(repo.Dir), worktree.AddOptions{Name: "topic"}, &messages)
	if _, ok := errors.AsType[*worktree.IncompleteError](err); err == nil || ok {
		t.Errorf("error for a worktree that git lists already = %v, want one that is no IncompleteError", err)
	}
}

// Choosing the files to copy can take long. A worktree of the same name that
// another session makes meanwhile is its own: this command made nothing, and
// does not say how to remove it.
func TestAddLeavesAWorktreeThatAnotherCommandMadeMeanwhile(t *testing.T) {
	repo := gittest.NewRepo(t)
	repo.WriteFile(".gitignore", ".env\n")
	repo.WriteFile(".worktreeinclude", ".env\n")
	repo.Commit("first")
	path := filepath.Join(repo.Dir, ".worktrees", "same")
	// The other command runs as git is asked for the ignored files, once.
	realGit := filepath.Join(repo.Git("--exec-path"), "git")
	bin, marker := t.TempDir(), filepath.Join(t.TempDir(), "done")
	wrapper := "#!/bin/sh\n" +
		"if [ \"$1\" = status ] && [ ! -e '" + marker + "' ]; then\n" +
		"  : >'" + marker + "'\n" +
		"  '" + realGit + "' worktree add --quiet '" + path + "' >/dev/null 2>&1\n" +
		"fi\n" +
		"exec '" + realGit + "' \"$@\"\n"
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(wrapper), 0o700); err != nil { //nolint:gosec // G306: a program
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	_, err := worktree.Add(t.Context(), gitIn(repo.Dir), worktree.AddOptions{Name: "same"}, io.Discard)

	if _, statErr := os.Stat(marker); statErr != nil {
		t.Fatalf("the other command did not run: %v", statErr)
	}
	if _, ok := errors.AsType[*worktree.IncompleteError](err); err == nil || ok {
		t.Errorf("error = %v, want one that is no IncompleteError: the worktree is not of this command", err)
	}
	if listed := repo.Git("worktree", "list", "--porcelain"); !strings.Contains(listed, "worktree "+path+"\n") {
		t.Errorf("git lists %q, want the worktree of the other command, %q", listed, path)
	}
}

// refsOfSubmodule returns the refs of the submodule at dir.
func refsOfSubmodule(t *testing.T, dir string) string {
	t.Helper()
	return run(t, dir, "for-each-ref", "--format=%(refname)")
}

// git clones the submodules of a new worktree from their remotes, which lack
// a commit that was made here and not pushed. The main working tree has it.
func TestAddTakesACommitOfASubmoduleFromTheMainWorkingTree(t *testing.T) {
	tests := []struct {
		name string
		// work is done in the main working tree of repo, which has vendor/middle
		// and its submodule deps/leaf checked out. It leaves a branch "local"
		// and returns the subject of the commit that each submodule is at there.
		work func(t *testing.T, repo gittest.Repo) map[string]string
	}{
		{
			name: "commit that a branch of the submodule is at",
			work: func(t *testing.T, repo gittest.Repo) map[string]string {
				middle := filepath.Join(repo.Dir, "vendor", "middle")
				run(t, middle, "switch", "--quiet", "-c", "kept")
				run(t, middle, "commit", "--quiet", "--allow-empty", "-m", "local work")
				// The tag stays where it is: only the commit is taken.
				run(t, middle, "tag", "-m", "local tag", "local-tag")
				return map[string]string{"vendor/middle": "local work", "vendor/middle/deps/leaf": "leaf"}
			},
		},
		{
			// No ref is at it, so that git hands it out by its id alone.
			name: "commit below the one that the submodule is at",
			work: func(t *testing.T, repo gittest.Repo) map[string]string {
				middle := filepath.Join(repo.Dir, "vendor", "middle")
				run(t, middle, "commit", "--quiet", "--allow-empty", "-m", "local work")
				repo.Git("switch", "--quiet", "-c", "local")
				repo.Commit("use the local work")
				repo.Git("switch", "--quiet", "main")
				run(t, middle, "commit", "--quiet", "--allow-empty", "-m", "more local work")
				return map[string]string{"vendor/middle": "local work", "vendor/middle/deps/leaf": "leaf"}
			},
		},
		{
			name: "commits of a submodule and of its own submodule",
			work: func(t *testing.T, repo gittest.Repo) map[string]string {
				middle := filepath.Join(repo.Dir, "vendor", "middle")
				run(t, filepath.Join(middle, "deps", "leaf"), "commit", "--quiet", "--allow-empty", "-m", "local in the leaf")
				run(t, middle, "commit", "--quiet", "--all", "-m", "use the leaf")
				return map[string]string{"vendor/middle": "use the leaf", "vendor/middle/deps/leaf": "local in the leaf"}
			},
		},
		{
			// git checks out a submodule that it has just cloned whatever
			// update is configured, and rebases one that it finds cloned.
			name: "commit of a submodule that is configured to be rebased",
			work: func(t *testing.T, repo gittest.Repo) map[string]string {
				repo.Git("config", "submodule.vendor/middle.update", "rebase")
				run(t, filepath.Join(repo.Dir, "vendor", "middle"), "commit", "--quiet", "--allow-empty", "-m", "local work")
				return map[string]string{"vendor/middle": "local work", "vendor/middle/deps/leaf": "leaf"}
			},
		},
		{
			// A client that asks with an older version of the protocol gets
			// only what a ref is at.
			name: "commit below a branch, with version 0 of the protocol configured",
			work: func(t *testing.T, repo gittest.Repo) map[string]string {
				t.Setenv("GIT_CONFIG_COUNT", "3")
				t.Setenv("GIT_CONFIG_KEY_2", "protocol.version")
				t.Setenv("GIT_CONFIG_VALUE_2", "0")
				middle := filepath.Join(repo.Dir, "vendor", "middle")
				run(t, middle, "commit", "--quiet", "--allow-empty", "-m", "local work")
				repo.Git("switch", "--quiet", "-c", "local")
				repo.Commit("use the local work")
				repo.Git("switch", "--quiet", "main")
				run(t, middle, "commit", "--quiet", "--allow-empty", "-m", "more local work")
				return map[string]string{"vendor/middle": "local work", "vendor/middle/deps/leaf": "leaf"}
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo, plain := withSubmodules(t)
			repo.Git("submodule", "--quiet", "update", "--init", "--recursive")
			want := tt.work(t, repo)
			if repo.Git("branch", "--list", "local") == "" {
				repo.Git("switch", "--quiet", "-c", "local")
				repo.Commit("use the local work")
				repo.Git("switch", "--quiet", "main")
			}
			refs := refsOf(t, repo)

			path, messages := add(t, repo.Dir, worktree.AddOptions{Name: "local"})

			for submodule, subject := range want {
				dir := filepath.Join(path, filepath.FromSlash(submodule))
				if got := run(t, dir, "log", "-1", "--format=%s"); got != subject {
					t.Errorf("%s is at %q, want %q", submodule, got, subject)
				}
				// As a clone that git made, and nothing more: on no branch,
				// with the branches where the remote has them.
				if branch, _ := gitIn(dir).Output(t.Context(), "branch", "--show-current"); branch != "" {
					t.Errorf("%s is on the branch %q, want it on none", submodule, branch)
				}
				if unpushed, err := gitIn(dir).UnpublishedTips(t.Context(), "--branches"); err != nil || len(unpushed) > 0 {
					t.Errorf("branches of %s reach %q, %v, want only what the remote has", submodule, unpushed, err)
				}
				if got, want := refsOfSubmodule(t, dir), refsOfSubmodule(t, filepath.Join(plain, filepath.FromSlash(submodule))); got != want {
					t.Errorf("refs of %s = %q, want those of a clone, %q", submodule, got, want)
				}
			}
			if status, err := gitIn(path).Output(t.Context(), "status", "--porcelain"); err != nil || status != "" {
				t.Errorf("status of the worktree = %q, %v, want it clean", status, err)
			}
			if !strings.Contains(messages, " of vendor/middle from the main working tree: git did not get it from the remote.\n") {
				t.Errorf("messages = %q, want them to say that a commit of vendor/middle was taken", messages)
			}
			if got := refsOf(t, repo); got != refs {
				t.Errorf("refs of the main working tree after Add:\n%s\nwant them as before:\n%s", got, refs)
			}
		})
	}
}

// git does not hand out a commit from a repository whose work tree is gone,
// as that of a submodule which the main working tree does not have checked
// out. The checkout fails as it does without the main working tree.
// HEAD comes from the working tree that the command runs in, and so does a
// commit of a submodule that only that working tree has.
func TestAddTakesACommitOfASubmoduleFromTheWorkingTreeItRunsIn(t *testing.T) {
	repo, first := withSubmodules(t)
	middle := filepath.Join(first, "vendor", "middle")
	run(t, middle, "commit", "--quiet", "--allow-empty", "-m", "local work")
	run(t, first, "commit", "--quiet", "--all", "-m", "use the local work")
	before := refsOfSubmodule(t, middle)

	second, messages := add(t, first, worktree.AddOptions{Name: "second"})

	want := " of vendor/middle from the working tree " + first + ": git did not get it from the remote.\n"
	if !strings.Contains(messages, want) {
		t.Errorf("messages = %q, want them to contain %q", messages, want)
	}
	for submodule, want := range map[string]string{"vendor/middle": "local work", "vendor/middle/deps/leaf": "leaf"} {
		if subject := run(t, filepath.Join(second, filepath.FromSlash(submodule)), "log", "-1", "--format=%s"); subject != want {
			t.Errorf("%s is at %q, want %q", submodule, subject, want)
		}
	}
	if after := refsOfSubmodule(t, middle); after != before {
		t.Errorf("refs of vendor/middle where the command ran = %q, want them as before: %q", after, before)
	}
	if refs := refsOfSubmodule(t, filepath.Join(second, "vendor", "middle")); strings.Contains(refs, "refs/tags") || strings.Count(refs, "refs/heads/") != 1 {
		t.Errorf("refs of vendor/middle in the new worktree = %q, want those of a clone alone", refs)
	}
	// The main working tree does not have the commit, and is not asked for it.
	if _, err := gitIn(filepath.Join(repo.Dir, "vendor", "middle")).Output(t.Context(), "cat-file", "-e", "HEAD~0"); err != nil {
		t.Fatal(err)
	}
}

func TestAddLeavesASubmoduleThatTheMainWorkingTreeHasNotCheckedOut(t *testing.T) {
	repo, _ := withSubmodules(t)
	run(t, filepath.Join(repo.Dir, "vendor", "middle"), "commit", "--quiet", "--allow-empty", "-m", "local work")
	repo.Git("switch", "--quiet", "-c", "local")
	repo.Commit("use the local work")
	repo.Git("switch", "--quiet", "main")
	if err := os.RemoveAll(filepath.Join(repo.Dir, "vendor")); err != nil {
		t.Fatal(err)
	}

	_, err := worktree.Add(t.Context(), gitIn(repo.Dir), worktree.AddOptions{Name: "local"}, io.Discard)

	incomplete, ok := errors.AsType[*worktree.IncompleteError](err)
	if !ok || !incomplete.SubmodulesPending {
		t.Fatalf("error = %v, want an IncompleteError for the submodules", err)
	}
	// Another failure would be joined to it, on a line of its own.
	if strings.Contains(err.Error(), "\n") {
		t.Errorf("error = %v, want the failure of the checkout alone", err)
	}
}

// A commit that nobody has is still what stops the checkout.
func TestAddOfASubmoduleCommitThatTheMainWorkingTreeLacksToo(t *testing.T) {
	repo, _ := withSubmodules(t)
	repo.Git("switch", "--quiet", "-c", "lost")
	repo.Git("update-index", "--cacheinfo", "160000,"+strings.Repeat("1", 40)+",vendor/middle")
	repo.Git("commit", "--quiet", "-m", "record a commit that nobody has")
	repo.Git("switch", "--quiet", "main")

	_, err := worktree.Add(t.Context(), gitIn(repo.Dir), worktree.AddOptions{Name: "lost"}, io.Discard)

	incomplete, ok := errors.AsType[*worktree.IncompleteError](err)
	if !ok || !incomplete.SubmodulesPending {
		t.Fatalf("error = %v, want an IncompleteError for the submodules", err)
	}
}

// git lists the repository of a submodule, inside the one around it, as its
// main worktree.
func TestAddInASubmodule(t *testing.T) {
	repo, _ := withLibrary(t)
	lib := filepath.Join(repo.Dir, "vendor", "lib")

	path, _ := add(t, lib, worktree.AddOptions{Name: "fix"})

	if want := filepath.Join(lib, ".worktrees", "fix"); path != want {
		t.Errorf("path = %q, want %q", path, want)
	}
	if status := repo.Git("status", "--porcelain"); status != "" {
		t.Errorf("status of the repository around the submodule = %q, want it clean", status)
	}
	if err := remove(t, lib, worktree.RemoveOptions{Name: "fix"}); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	checkRemoved(t, path)
}

// git names the main working tree without symbolic links. The configuration may
// have one, as where the home directory is a link.
func TestAddSeesThroughALinkWhereTheDirectoryOfTheWorktreesIs(t *testing.T) {
	// linked has a repository, and a link to it that is not in it.
	linked := func(t *testing.T) (repo gittest.Repo, link string) {
		t.Helper()
		repo = gittest.NewRepo(t)
		repo.Commit("first")
		link = filepath.Join(t.TempDir(), "link")
		if err := os.Symlink(repo.Dir, link); err != nil {
			t.Fatal(err)
		}
		return repo, link
	}

	t.Run("inside the main working tree", func(t *testing.T) {
		repo, link := linked(t)
		// Neither directory exists yet.
		repo.Git("config", "strand.worktreeDir", filepath.Join(link, "trees", "linked"))

		path, _ := add(t, repo.Dir, worktree.AddOptions{Name: "topic"})

		if want := filepath.Join(repo.Dir, "trees", "linked", "topic"); path != want {
			t.Errorf("path = %q, want it without the link, %q", path, want)
		}
		if listed := repo.Git("worktree", "list", "--porcelain"); !strings.Contains(listed, "worktree "+path+"\n") {
			t.Errorf("git lists %q, want the path that add returned, %q", listed, path)
		}
		if got := readFile(t, filepath.Join(repo.Dir, ".git", "info", "exclude")); !strings.HasSuffix(got, "\n/trees/linked/\n") {
			t.Errorf("info/exclude = %q, want /trees/linked/ at its end", got)
		}
		if status := repo.Git("status", "--porcelain"); status != "" {
			t.Errorf("status of the main working tree = %q, want the worktrees ignored", status)
		}
	})

	t.Run("the main working tree itself", func(t *testing.T) {
		repo, link := linked(t)
		repo.Git("config", "strand.worktreeDir", link)

		_, err := worktree.Add(t.Context(), gitIn(repo.Dir), worktree.AddOptions{Name: "nowhere"}, io.Discard)

		if err == nil || !strings.Contains(err.Error(), "strand.worktreeDir") {
			t.Errorf("error = %v, want one about strand.worktreeDir", err)
		}
	})

	t.Run("outside, by a link in the main working tree", func(t *testing.T) {
		repo, _ := linked(t)
		outside, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, filepath.Join(repo.Dir, ".worktrees")); err != nil {
			t.Fatal(err)
		}

		path, messages := add(t, repo.Dir, worktree.AddOptions{Name: "topic"})

		// A caller that refuses a link below the top of the repository, as
		// Claude Code does for the path of a hook, takes this one.
		if want := filepath.Join(outside, "topic"); path != want {
			t.Errorf("path = %q, want it without the link, %q", path, want)
		}
		if strings.Contains(messages, "Added") {
			t.Errorf("messages = %q, want nothing added for a directory outside", messages)
		}
	})

	// git still lists the worktree, by the path without the link.
	t.Run("a worktree whose directory is gone", func(t *testing.T) {
		repo, link := linked(t)
		repo.Git("config", "strand.worktreeDir", filepath.Join(link, "trees"))
		path, _ := add(t, repo.Dir, worktree.AddOptions{Name: "topic"})
		if err := os.RemoveAll(path); err != nil {
			t.Fatal(err)
		}

		if err := remove(t, repo.Dir, worktree.RemoveOptions{Name: "topic"}); err != nil {
			t.Errorf("Remove: %v", err)
		}
	})
}

// The name of a worktree is all that a caller has: where the worktrees are
// kept is the configuration of each repository.
func TestPath(t *testing.T) {
	repo := gittest.NewRepo(t)
	repo.Commit("first")
	outside, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	repo.Git("config", "strand.worktreeDir", link)
	added, _ := add(t, repo.Dir, worktree.AddOptions{Name: "topic"})

	t.Run("of a worktree, as git lists it", func(t *testing.T) {
		// Asked in the worktree itself, as anywhere else in the repository.
		for _, dir := range []string{repo.Dir, added} {
			path, err := worktree.Path(t.Context(), gitIn(dir), "topic")
			if want := filepath.Join(outside, "topic"); err != nil || path != want || path != added {
				t.Errorf("in %s: Path = %q, %v; want %q, which Add returned as %q", dir, path, err, want, added)
			}
		}
	})

	t.Run("of a name that no worktree has", func(t *testing.T) {
		// A directory there is no worktree, and neither is one elsewhere.
		if err := os.Mkdir(filepath.Join(outside, "plain"), 0o700); err != nil {
			t.Fatal(err)
		}
		repo.Git("worktree", "add", "--quiet", filepath.Join(t.TempDir(), "elsewhere"))
		for _, name := range []string{"none", "plain", "elsewhere"} {
			path, err := worktree.Path(t.Context(), gitIn(repo.Dir), name)
			if err == nil || !strings.Contains(err.Error(), "there is no worktree '"+name+"'") || path != "" {
				t.Errorf("Path(%q) = %q, %v; want no path and an error that there is no such worktree", name, path, err)
			}
		}
		if _, err := worktree.Path(t.Context(), gitIn(repo.Dir), "../topic"); err == nil || !strings.Contains(err.Error(), "invalid worktree name") {
			t.Errorf("Path of a path: error = %v, want the name refused", err)
		}
	})

	// git still lists it, and there is nothing to open. Remove takes it off
	// the list.
	t.Run("of a worktree whose directory is gone", func(t *testing.T) {
		if err := os.RemoveAll(added); err != nil {
			t.Fatal(err)
		}
		path, err := worktree.Path(t.Context(), gitIn(repo.Dir), "topic")
		if err == nil || path != "" || !strings.Contains(err.Error(), "the directory of the worktree 'topic' is gone") {
			t.Errorf("Path = %q, %v; want no path of a directory that is gone", path, err)
		}
		if err := remove(t, repo.Dir, worktree.RemoveOptions{Name: "topic"}); err != nil {
			t.Fatalf("Remove: %v", err)
		}
		if _, err := worktree.Path(t.Context(), gitIn(repo.Dir), "topic"); err == nil {
			t.Error("Path after Remove: no error, want that there is no such worktree")
		}
	})
}

// There is nothing to open where the directory is gone, also of a worktree
// that git keeps on the list as it is locked, and where git finds no worktree
// in the directory. What is in that one is not said to be gone.
func TestPathOfAWorktreeThatIsNotThere(t *testing.T) {
	repo := gittest.NewRepo(t)
	repo.Commit("first")
	locked, _ := add(t, repo.Dir, worktree.AddOptions{Name: "locked"})
	repo.Git("worktree", "lock", locked)
	unlinked, _ := add(t, repo.Dir, worktree.AddOptions{Name: "unlinked"})
	if err := os.RemoveAll(locked); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(unlinked, ".git")); err != nil {
		t.Fatal(err)
	}
	file, _ := add(t, repo.Dir, worktree.AddOptions{Name: "file"})
	if err := os.RemoveAll(file); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{
		"file":     "git lists the worktree 'file' at " + file + ", and what is there is no directory",
		"locked":   "git lists the worktree 'locked' at " + locked + ", and no directory is there",
		"unlinked": "git lists the worktree 'unlinked' at " + unlinked + ", and finds none there: ",
	} {
		path, err := worktree.Path(t.Context(), gitIn(repo.Dir), name)
		if err == nil || path != "" || !strings.HasPrefix(err.Error(), want) || strings.Contains(err.Error(), "remove") {
			t.Errorf("Path(%s) = %q, %v; want %q", name, path, err, want)
		}
	}
}

// Where nothing tells whether the directory is there, it is not said to be
// there, nor to be gone: a directory above it became a file, and git keeps the
// worktree on the list as it is locked.
func TestPathOfAWorktreeThatCannotBeLookedAt(t *testing.T) {
	repo := gittest.NewRepo(t)
	repo.Commit("first")
	outside, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(outside, "worktrees")
	repo.Git("config", "strand.worktreeDir", dir)
	added, _ := add(t, repo.Dir, worktree.AddOptions{Name: "topic", Lock: true})
	if err := os.Rename(dir, dir+".moved"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dir, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	path, err := worktree.Path(t.Context(), gitIn(repo.Dir), "topic")

	want := "git lists the worktree 'topic' at " + added + ", which cannot be looked at: stat: "
	if err == nil || path != "" || !strings.HasPrefix(err.Error(), want) || !errors.Is(err, syscall.ENOTDIR) {
		t.Errorf("Path = %q, %v; want no path and %q with what the system says", path, err, want)
	}
	// The error of the system would name it once more, as it is.
	if err != nil && strings.Count(err.Error(), added) != 1 {
		t.Errorf("error = %v, want the path in it once", err)
	}
}

// git lists a worktree by the path that it was made at. The directory of the
// worktrees can be moved since, with a link where it was: the worktree works
// as before, and has its name still.
func TestPathOfAWorktreeBelowADirectoryThatBecameALink(t *testing.T) {
	repo := gittest.NewRepo(t)
	repo.Commit("first")
	parent, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir, moved := filepath.Join(parent, "trees"), filepath.Join(parent, "moved")
	repo.Git("config", "strand.worktreeDir", dir)
	added, _ := add(t, repo.Dir, worktree.AddOptions{Name: "topic"})
	if err := os.Rename(dir, moved); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(moved, dir); err != nil {
		t.Fatal(err)
	}

	path, err := worktree.Path(t.Context(), gitIn(repo.Dir), "topic")
	if err != nil || path != added {
		t.Errorf("Path = %q, %v; want %q, which git lists", path, err, added)
	}
	if _, err := worktree.Path(t.Context(), gitIn(repo.Dir), "other"); err == nil {
		t.Error("Path of a name that no worktree has: no error")
	}
	if err := remove(t, repo.Dir, worktree.RemoveOptions{Name: "topic"}); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	checkRemoved(t, filepath.Join(moved, "topic"))
}

// A worktree can be moved away, with a link where it was, and
// "git worktree repair" has git list it where it is now. The name leads there.
func TestPathOfAWorktreeThatIsALinkToWhereItWasMoved(t *testing.T) {
	repo := gittest.NewRepo(t)
	repo.Commit("first")
	added, _ := add(t, repo.Dir, worktree.AddOptions{Name: "topic"})
	parent, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	moved := filepath.Join(parent, "elsewhere")
	if err := os.Rename(added, moved); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(moved, added); err != nil {
		t.Fatal(err)
	}
	run(t, moved, "worktree", "repair")
	if listed := repo.Git("worktree", "list", "--porcelain"); !strings.Contains(listed, "worktree "+moved+"\n") {
		t.Fatalf("git lists %q, want the worktree where it is now, %q", listed, moved)
	}

	path, err := worktree.Path(t.Context(), gitIn(repo.Dir), "topic")
	if err != nil || path != moved {
		t.Errorf("Path = %q, %v; want %q, which git lists", path, err, moved)
	}
	if err := remove(t, repo.Dir, worktree.RemoveOptions{Name: "topic"}); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	checkRemoved(t, moved)
}

// Nothing in a repository that was made with --separate-git-dir says where its
// main working tree is, nor whether the directory of the worktrees is inside it.
func TestAddInARepositoryThatDoesNotNameItsWorkingTree(t *testing.T) {
	upstream := gittest.NewRepo(t)
	upstream.Commit("first")
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	main, gitDir := filepath.Join(dir, "main"), filepath.Join(dir, "repo.git")
	upstream.Git("clone", "--quiet", "--separate-git-dir="+gitDir, upstream.Dir, main)

	_, err = worktree.Add(t.Context(), gitIn(main), worktree.AddOptions{Name: "topic"}, io.Discard)

	if err == nil || !strings.Contains(err.Error(), "strand.worktreeDir") {
		t.Errorf("error = %v, want one that names strand.worktreeDir", err)
	}
	if _, err := os.Stat(filepath.Join(gitDir, ".worktrees")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the directory of the repository was touched: %v", err)
	}

	run(t, main, "config", "strand.worktreeDir", filepath.Join(dir, "worktrees"))
	path, messages := add(t, main, worktree.AddOptions{Name: "topic"})
	if want := filepath.Join(dir, "worktrees", "topic"); path != want {
		t.Errorf("path = %q, want %q", path, want)
	}
	if want := "Warning: git does not tell where the main working tree is, so " + filepath.Join(dir, "worktrees") + " is not listed in info/exclude"; !strings.Contains(messages, want) {
		t.Errorf("messages = %q, want them to have %q", messages, want)
	}
	if err := remove(t, main, worktree.RemoveOptions{Name: "topic"}); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	checkRemoved(t, path)
}

// The clone in the new worktree starts at a later commit than the shallow
// submodule of the main working tree, and lacks what the commit was made on.
func TestAddTakesACommitOfAShallowSubmoduleWithItsHistory(t *testing.T) {
	repo := gittest.NewRepo(t)
	upstream := gittest.InitRepo(t)
	upstream.Commit("first")
	upstream.Commit("second")
	url := "file://" + upstream.Dir
	repo.Git("submodule", "--quiet", "add", "--depth", "1", "--", url, "vendor/lib")
	repo.Git("config", "--file", ".gitmodules", "submodule.vendor/lib.shallow", "true")
	run(t, filepath.Join(repo.Dir, "vendor", "lib"), "commit", "--quiet", "--allow-empty", "-m", "local work")
	repo.Commit("use the local work")
	upstream.Commit("third")

	path, _ := add(t, repo.Dir, worktree.AddOptions{Name: "topic"})

	log, err := gitIn(filepath.Join(path, "vendor", "lib")).Output(t.Context(), "log", "--format=%s")
	if want := "local work\nsecond"; err != nil || log != want {
		t.Errorf("history of the submodule = %q, %v, want %q", log, err, want)
	}
	if err := remove(t, repo.Dir, worktree.RemoveOptions{Name: "topic"}); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	checkRemoved(t, path)
}
