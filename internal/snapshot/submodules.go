package snapshot

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/kencyke/git-drill/internal/git"
)

// gitlinkMode is the mode of a tree entry that is a commit of another repository.
const gitlinkMode = "160000"

// gitlink is a submodule as a tree records it.
type gitlink struct {
	// path is relative to the top of the working tree, with slashes.
	path   string
	commit string
}

// checkSubmodules reports what of the working tree at top the tree cannot
// carry. A tree records a submodule only as the commit it is at: changes in
// the submodule are left out, and whoever checks the snapshot out has to
// fetch that commit from where .gitmodules says the submodule is.
func checkSubmodules(ctx context.Context, g git.Git, top, tree string) error {
	gitlinks, err := gitlinksOf(ctx, g, tree)
	if err != nil {
		return err
	}
	declared, err := declaredSubmodules(ctx, g, tree)
	if err != nil {
		return err
	}
	for _, path := range declared {
		if !slices.ContainsFunc(gitlinks, func(l gitlink) bool { return l.path == path }) {
			return fmt.Errorf(".gitmodules declares the submodule %s, but the working tree has no repository there. First: git submodule update --init", path)
		}
	}
	for _, link := range gitlinks {
		if !slices.Contains(declared, link.path) {
			return fmt.Errorf("%s is a git repository that .gitmodules does not declare, so nothing says where to fetch it from. Remove it, have git ignore it, or add it as a submodule", link.path)
		}
		dir := filepath.Join(top, filepath.FromSlash(link.path))
		// Without a .git of its own, git there would answer for the repository around it.
		if _, err := os.Lstat(filepath.Join(dir, ".git")); errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("the submodule %s is not checked out. First: git submodule update --init", link.path)
		} else if err != nil {
			return err
		}
		sub, err := g.InOtherRepo(ctx, dir)
		if err != nil {
			return err
		}
		changes, err := sub.Output(ctx, "status", "--porcelain")
		if err != nil {
			return err
		}
		if changes != "" {
			return fmt.Errorf("the submodule %s has changes, which a snapshot cannot carry:\n  %s", link.path, strings.ReplaceAll(changes, "\n", "\n  "))
		}
		remote, err := sub.Output(ctx, "for-each-ref", "--count=1", "--contains", link.commit, "--format=%(refname)", "refs/remotes/")
		if err != nil {
			return err
		}
		if remote == "" {
			return fmt.Errorf("the submodule %s is at %s, which is on none of its remote-tracking branches: the commit can be fetched from nowhere. Push it first", link.path, link.commit)
		}
	}
	return nil
}

// gitlinksOf lists the submodules that tree records, at any depth.
func gitlinksOf(ctx context.Context, g git.Git, tree string) ([]gitlink, error) {
	records, err := g.OutputZ(ctx, "ls-tree", "-r", "-z", tree)
	if err != nil {
		return nil, err
	}
	var gitlinks []gitlink
	for _, record := range records {
		// "<mode> <type> <object>\t<path>"
		meta, path, _ := strings.Cut(record, "\t")
		if fields := strings.Fields(meta); len(fields) == 3 && fields[0] == gitlinkMode {
			gitlinks = append(gitlinks, gitlink{path: path, commit: fields[2]})
		}
	}
	return gitlinks, nil
}

// declaredSubmodules lists the paths that the .gitmodules of tree has a
// submodule for.
func declaredSubmodules(ctx context.Context, g git.Git, tree string) ([]string, error) {
	listed, err := g.Output(ctx, "ls-tree", tree, "--", ".gitmodules")
	if err != nil || listed == "" {
		return nil, err
	}
	records, err := g.OutputZ(ctx, "config", "--blob", tree+":.gitmodules", "--null", "--list")
	if err != nil {
		return nil, err
	}
	var declared []string
	for _, record := range records {
		// "<key>\n<value>", with the key in lower case but for the name in its middle.
		key, value, _ := strings.Cut(record, "\n")
		if strings.HasPrefix(key, "submodule.") && strings.HasSuffix(key, ".path") {
			declared = append(declared, value)
		}
	}
	return declared, nil
}
