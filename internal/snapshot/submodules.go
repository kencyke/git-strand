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

	"github.com/kencyke/git-strand/internal/git"
	"github.com/kencyke/git-strand/internal/proc"
)

// gitlink is a submodule as a tree records it.
type gitlink struct {
	// path is relative to the top of the working tree, with slashes.
	path   string
	commit string
}

// addSubmodules puts each submodule of the working tree at top that is checked
// out into the index as the commit it is at. "git add" passes over one that has
// "ignore = all" in .gitmodules, and "git update-index" does not look there.
func addSubmodules(ctx context.Context, g git.Git, top string) error {
	entries, err := g.OutputZ(ctx, "ls-files", "--stage", "-z")
	if err != nil {
		return err
	}
	var paths strings.Builder
	for _, entry := range entries {
		// "<mode> <object> <stage>\t<path>"
		meta, path, _ := strings.Cut(entry, "\t")
		if !strings.HasPrefix(meta, git.GitlinkMode+" ") {
			continue
		}
		if is, err := isCheckedOut(submoduleDir(top, path)); err != nil {
			return err
		} else if is {
			paths.WriteString(path + "\x00")
		}
	}
	if paths.Len() == 0 {
		return nil
	}
	_, err = g.WithStdin(strings.NewReader(paths.String())).Output(ctx, "update-index", "-z", "--stdin")
	return err
}

// submoduleDir returns the directory of the submodule at path, as git writes
// it, in the working tree at top.
func submoduleDir(top, path string) string { return filepath.Join(top, filepath.FromSlash(path)) }

// isCheckedOut reports whether the submodule at dir has a .git of its own.
// Without one, git there would answer for the repository around it.
func isCheckedOut(dir string) (bool, error) {
	path := filepath.Join(dir, ".git")
	if _, err := os.Lstat(path); errors.Is(err, fs.ErrNotExist) {
		return false, nil
	} else if err != nil {
		return false, fmt.Errorf("%s: %w", git.Printable(path), proc.WithoutPath(err))
	}
	return true, nil
}

// checkSubmodules reports what of the working tree at top the tree cannot
// carry. A tree records a submodule only as the commit it is at: changes in
// the submodule are left out, and so are the files of a repository that
// .gitmodules does not declare. A submodule that is not checked out is recorded
// as the index has it.
//
// It returns a warning for each submodule that the tree moves to a commit that
// no remote is known to have. That is no error, as a snapshot can stay where it
// is made, and "git push --recurse-submodules=check" asks when it does not.
func checkSubmodules(ctx context.Context, g git.Git, top, tree, head string) (warnings []string, err error) {
	gitlinks, err := gitlinksOf(ctx, g, tree)
	if err != nil {
		return nil, err
	}
	recorded, err := gitlinksOf(ctx, g, head)
	if err != nil {
		return nil, err
	}
	declared, err := declaredSubmodules(ctx, g, tree)
	if err != nil {
		return nil, err
	}
	// Cut loose from this repository once, for all the submodules.
	other, err := g.InOtherRepo(ctx, top)
	if err != nil {
		return nil, err
	}
	for _, link := range gitlinks {
		if !slices.Contains(declared, link.path) {
			return nil, fmt.Errorf("%s is a git repository that .gitmodules does not declare, so nothing says where to fetch it from. Remove it, have git ignore it, or add it as a submodule", git.Printable(link.path))
		}
		dir := submoduleDir(top, link.path)
		if is, err := isCheckedOut(dir); err != nil {
			return nil, err
		} else if !is {
			continue
		}
		sub := other.In(dir)
		// The options fix what the user's configuration could hide. Without
		// renames, every record is one path, which git gives as it is.
		changes, err := sub.OutputZ(ctx, "status", "--porcelain=v1", "-z", "--no-renames", "--untracked-files=normal", "--ignore-submodules=none")
		if err != nil {
			return nil, err
		}
		if len(changes) > 0 {
			for i, record := range changes {
				// "XY <path>": two status letters and a space.
				if len(record) > 3 {
					changes[i] = record[:3] + git.Printable(record[3:])
				}
			}
			return nil, fmt.Errorf("the submodule %s has changes, which a snapshot cannot carry:\n  %s", git.Printable(link.path), strings.Join(changes, "\n  "))
		}
		if slices.Contains(recorded, link) {
			continue
		}
		unpublished, err := sub.UnpublishedTips(ctx, link.commit)
		if err != nil {
			return nil, err
		}
		if len(unpublished) > 0 {
			warnings = append(warnings, fmt.Sprintf("the submodule %s is at %s, which none of its remote-tracking branches reaches", git.Printable(link.path), link.commit))
		}
	}
	return warnings, nil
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
		if fields := strings.Fields(meta); len(fields) == 3 && fields[0] == git.GitlinkMode {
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
