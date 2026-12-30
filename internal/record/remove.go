package record

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/kencyke/git-strand/internal/git"
)

// Remove takes the record with id, as List prints it and ID returns it, out
// of the records of the commit that commitish names.
//
// A line of the note goes by its own id as well: the SHA-256 of the line as
// it is, which "sha256sum" prints for it. For a line that Add has written,
// that is the id of the record. For one that "git notes" has written in
// another way, and for one that is no record, it is the id that there is
// where List does not print the record, as for a commit that is gone. An
// empty line is no line in this.
//
// Every other record of the commit stays, whoever has added it: a commit can
// be that of several people, as a snapshot of a working tree without changes
// is HEAD itself. It is an error if the commit has no such record, and
// nothing is written then.
//
// The record is not checked against its schema: one that is not what its
// schema says can be taken out as well, and List names it with its id. Where
// "git notes" has written the same record on two lines, both go.
//
// If the repository does not have the commit any more, its full id names it.
//
// As with Add, no record that is added at the same moment is lost.
func Remove(ctx context.Context, g git.Git, commitish, id string) error {
	if err := CheckID(id); err != nil {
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
			// An empty line is none to List, and there is one where there
			// is no note: its id takes nothing out.
			if strings.TrimSpace(line) != "" && has(line, id) {
				found = true
				continue
			}
			left = append(left, line)
		}
		if !found {
			return fmt.Errorf("commit %s has no record %s", commit, id)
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

// has reports whether line, a line of a note, is the record with id, or has
// id as it is written.
func has(line, id string) bool {
	if idOf(line) == id {
		return true
	}
	record, schemaPath, err := parseLine(line)
	if err != nil {
		return false
	}
	stored, err := storedOf(schemaPath, record)
	return err == nil && idOf(stored) == id
}

// isFullID reports whether name is written as the full id of an object, of
// SHA-1 or of SHA-256.
func isFullID(name string) bool {
	return (len(name) == 40 || len(name) == 64) && strings.Trim(name, "0123456789abcdefABCDEF") == ""
}
