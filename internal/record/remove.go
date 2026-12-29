package record

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/kencyke/git-strand/internal/git"
)

// Remove takes the record that text is, with the schema at schemaPath, out of
// the records of the commit that commitish names. It is what undoes an Add
// with the same arguments.
//
// Every other record of the commit stays, whoever has added it: a commit can
// be that of several people, as a snapshot of a working tree without changes
// is HEAD itself. It is an error if the commit has no such record, and
// nothing is written then.
//
// The record is compared as List prints it, so the whitespace between its
// parts makes no difference. It is not checked against the schema: a record
// that is not what its schema says can be taken out as well.
//
// If the repository does not have the commit any more, its full id names it.
//
// As with Add, no record that is added at the same moment is lost.
func Remove(ctx context.Context, g git.Git, commitish, schemaPath, text string) error {
	if err := CheckSchemaPath(schemaPath); err != nil {
		return fmt.Errorf("the schema %w", err)
	}
	record, err := Check(text)
	if err != nil {
		return err
	}
	commit, err := commitOf(ctx, g.WithoutLazyFetch(), commitish)
	if _, none := errors.AsType[*noCommitError](err); none && isFullID(commitish) {
		commit = strings.ToLower(commitish)
	} else if err != nil {
		return err
	}
	return update(ctx, g, func(tip string) error {
		files, err := treeAt(ctx, g, tip)
		if err != nil {
			return err
		}
		existing := files.notes[commit]
		content, err := contentOf(ctx, g, existing)
		if err != nil {
			return err
		}
		var left []string
		found := false
		for line := range strings.SplitSeq(content, "\n") {
			if has, path, err := parseLine(line); err == nil && has == record && path == schemaPath {
				found = true
				continue
			}
			left = append(left, line)
		}
		if !found {
			return fmt.Errorf("commit %s has no such record with the schema %s", commit, git.Printable(schemaPath))
		}
		lines := strings.Join(left, "\n")
		if strings.TrimSpace(lines) == "" {
			lines = ""
		}
		c := notesCommit{tip: tip, message: "Notes removed by 'git strand record remove'"}
		if err := c.write(files.places(), commit, existing, lines); err != nil {
			return err
		}
		return c.make(ctx, g)
	})
}

// isFullID reports whether name is written as the full id of an object, of
// SHA-1 or of SHA-256.
func isFullID(name string) bool {
	return (len(name) == 40 || len(name) == 64) && strings.Trim(name, "0123456789abcdefABCDEF") == ""
}
