package cli

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/urfave/cli/v3"

	"github.com/kencyke/git-strand/internal/record"
)

const flagSchema = "schema"

func recordCommand() *cli.Command {
	return &cli.Command{
		Name:  "record",
		Usage: "keep JSON records on commits, each checked against its schema",
		Description: `Some things about a commit are known only after it is made: how an experiment on it went, what a benchmark measured, what a review found. "git strand record add" writes such a thing down as a record on that commit, and "git strand record list" prints the records of all commits as JSON Lines, for a program to compare them.

A record is one JSON object, and it is added with the schema that says what it has to be:

    git strand record add --schema schemas/train.schema.yaml <commit-ish> '{"metrics":{"loss":0.12,"accuracy":0.97},"seed":1}'

--schema is the path, from the top of the repository, of a JSON Schema. It has to be there: no record is kept that was not checked. Everything in a record is yours to say, in the schema, and a schema that asks for nothing takes any object. A name that is there twice is refused, and so is a record that is nested more than 9999 levels deep, or that has a number whose last digit stands for more than 1e1000000 or for less than 1e-1000000: numbers are compared as they are written, and not beyond that. What a metric means, and whether more of it is better, is not recorded.

The record is checked against that file as it is in the commit that the record is on, and not as it is in the working tree. So the schema changes with the commits, each record keeps the one it was written for, and every clone gives the same answer. The schema is given the record and nothing else: its path is kept next to the record, and is no name in it. A commit from before the schema was committed has no such file and takes no record: make a snapshot of it with the schema, and add the record to that.

A schema is one JSON object, or the YAML of one if its name ends in .yaml or .yml. Its own "$schema" has to name the draft that it is written in: "https://json-schema.org/draft/2020-12/schema", or that of draft 2019-09, 7, 6 or 4. It can refer to its own parts, and to no other file or URL: nothing is read from elsewhere. A pattern is a regular expression of Go, and a format is enforced up to draft 7 only, as the drafts have it. A keyword that the draft does not have, as a misspelt one, is ignored, as JSON Schema has it. In YAML, a key has to be a string, and a value one that JSON has: a date without quotes is refused, and so is a number that YAML does not read as it is written, as 1e400 or one with more digits than a 64-bit floating-point number keeps. Write a schema with such a number in JSON, where numbers go as far as those of a record. A schema has at most 1 MiB. How long the check of a record takes is up to its schema, which can be written so that it does not end: the schemas are those of commits that you trust, as the code of these commits is. A schema that compares numbers as 1e1000000 takes its time for each of them as well. An interrupt, as with Ctrl-C, ends the check.

The records of a commit are the lines of its note in refs/notes/strand/records, each with the path of its schema:

    {"schema":"schemas/train.schema.yaml","record":{"metrics":{"loss":0.12,"accuracy":0.97},"seed":1}}

Every worktree of the repository has them, and git does the rest. That includes printing the records of one commit, which no command here does:

    git log --notes=strand/records                    shows the records with the commits
    git notes --ref=strand/records show <commit>      prints those of one commit, checked by nothing
    git notes --ref=strand/records edit <commit>      changes them
    git notes --ref=strand/records prune              takes out those of all commits that are not in this repository
    git push <remote> refs/notes/strand/records       publishes them

"git strand record remove" takes one record out, and leaves those of others on the same commit. "git notes" reads the note of the very object that <commit> names, and the records are on the commit: for an annotated tag, write "<tag>^{commit}".

"prune" does not ask why a commit is not here. It also takes out the records of a commit that was only never fetched, and the next push takes them from the remote. So fetch the commits first whose records are to stay. This prints the refs of the remote whose commits are not here, wherever they are, as those of snapshots that somebody keeps outside of refs/strand/snapshots:

    git ls-remote <remote> | while read -r commit ref; do git cat-file -e "$commit" 2>/dev/null || echo "$ref"; done

A commit that nobody has pushed is not among them, and its records go with "prune" as well. So where several people add records, take out those of a snapshot of your own with "git strand record remove", and leave "prune" alone.

"git notes" writes without looking whether a record was added since it read the notes, also when it merges. A "git strand record add" at that moment loses its record, and neither command says so. While sessions add records, merge those that were fetched from a remote into a copy of the ref, which git puts in place only if nothing was added:

    copy=refs/notes/strand/records-merge-$$
    old=$(git rev-parse refs/notes/strand/records) &&
      git update-ref "$copy" "$old" &&
      git notes --ref="$copy" merge -s cat_sort_uniq FETCH_HEAD &&
      git update-ref refs/notes/strand/records "$copy" "$old"
    git update-ref -d "$copy"

If the last command but one fails, a record was added: run them all again. "$$" gives the copy a name for each shell, so run all of the commands in one. Under one name for all, another session can reset or delete the copy in between: records are gone then, and no command says so.

A record that was taken out is still in the commits of refs/notes/strand/records, here and where they were pushed. A push carries the change to the remote, and a repository that fetches from there and merges with "git notes merge -s cat_sort_uniq" has the record no longer, unless it has added a record to the same commit in the meantime: then the merge brings the record back.`,
		Commands: []*cli.Command{
			recordAddCommand(),
			recordListCommand(),
			recordRemoveCommand(),
		},
	}
}

func recordAddCommand() *cli.Command {
	return &cli.Command{
		Name:      "add",
		Usage:     "add a record to the records of a commit",
		ArgsUsage: "--schema <path> <commit-ish> <json>",
		Description: `Adds the record <json> to those of the commit that <commit-ish> names, which need not be a snapshot, if it is what the schema at <path> in that commit says:

    git strand record add --schema schemas/train.schema.yaml refs/strand/snapshots/exp-a/1 '{"metrics":{"loss":0.12},"seed":1}'

<commit-ish> is read as git reads it, and what git warns of it is shown: a name that two refs have is ambiguous, as "origin/main" with a snapshot refs/origin/main, where git takes the snapshot and not the branch of the remote.

<json> is the record and nothing else. If it is "-", the record is read from standard input, so what a program has written goes in as it is, whatever its size:

    git strand record add --schema schemas/train.schema.yaml refs/strand/snapshots/exp-a/1 - <metrics.json
    train | git strand record add --schema schemas/train.schema.yaml refs/strand/snapshots/exp-a/1 -

The record is stored on one line, without the whitespace between its parts, with <path> next to it. A commit can have any number of records, as one for each run of an experiment, and each of them once. If the commit has the record already, the same to the letter and with the same <path>, the command adds nothing, says so on standard error, and does not fail: run again, it leaves no second line. git has it the same way where it merges the lines: after "git notes merge -s cat_sort_uniq", which puts the records of two repositories together, two records of a commit that are the same to the letter are one, and the records of a commit are in the order of their text. So have in a record what tells its run from the others, as a seed, a time or an id, and have the schema ask for it.

If <json> is no record, or not what its schema says, the command fails and says why, with the place in the record as a JSON pointer:

    invalid record: does not match schemas/train.schema.yaml: at '/metrics': missing property 'loss'

It also fails without --schema, if <commit-ish> has no such file, or if the file is no schema.

Commands that add records at once, to the same commit or to different ones, lose none of them. A "git notes" command that writes refs/notes/strand/records at the same moment can still drop one.`,
		Flags: []cli.Flag{
			&cli.StringFlag{Name: flagSchema, Usage: "check the record against the schema at `path` in the commit, which has to be given"},
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			commitish, schemaPath, text, err := recordArguments(ctx, cmd)
			if err != nil {
				return err
			}
			added, err := record.Add(ctx, gitFrom(ctx), commitish, schemaPath, text)
			// The schema is in the commit: only Add knows of this one.
			if _, ok := errors.AsType[*record.MismatchError](err); ok {
				return newUsageError(cmd, fmt.Errorf("invalid record: %w", err))
			}
			if err != nil || added {
				return err
			}
			_, err = fmt.Fprintln(cmd.Root().ErrWriter, "Nothing is added: the commit has this record already, with this schema.")
			return err
		},
	}
}

// recordArguments returns the arguments --schema <path> <commit-ish> <json> of
// cmd, with standard input in place of a <json> that stands for it.
func recordArguments(ctx context.Context, cmd *cli.Command) (commitish, schemaPath, text string, err error) {
	usage := func(err error) (string, string, string, error) { return "", "", "", newUsageError(cmd, err) }
	args := cmd.Args().Slice()
	switch {
	case len(args) == 0:
		return usage(errors.New("missing <commit-ish>"))
	case len(args) == 1:
		return usage(errors.New("missing <json>"))
	case len(args) > 2:
		return usage(fmt.Errorf("unexpected argument '%s'", args[2]))
	}
	// No setting switches this off: what "list" prints has been checked.
	if !cmd.IsSet(flagSchema) {
		return usage(errors.New(`missing --schema <path>: the schema of the record, a file in the commit, as "schemas/train.schema.json"`))
	}
	schemaPath = cmd.String(flagSchema)
	if err := record.CheckSchemaPath(schemaPath); err != nil {
		return usage(fmt.Errorf("--%s %w", flagSchema, err))
	}
	text = args[1]
	if text == stdinArgument {
		if text, err = readAll(ctx, cmd.Root().Reader); err != nil {
			return "", "", "", fmt.Errorf("standard input: %w", err)
		}
	}
	if _, err := record.Check(text); err != nil {
		return usage(fmt.Errorf("invalid record: %w", err))
	}
	return args[0], schemaPath, text, nil
}

func recordRemoveCommand() *cli.Command {
	return &cli.Command{
		Name:      "remove",
		Usage:     "take a record out of the records of a commit",
		ArgsUsage: "--schema <path> <commit-ish> <json>",
		Description: `Takes the record <json> out of those of the commit that <commit-ish> names. The arguments are those that the record was added with, and are what "git strand record list" prints for it:

    git strand record remove --schema schemas/train.schema.yaml refs/strand/snapshots/exp-a/1 '{"metrics":{"loss":0.12},"seed":1}'

The whitespace between the parts of <json> makes no difference, and all else does: a number is the same only as it is written. If <json> is "-", it is read from standard input.

All other records stay, also those that somebody else has on the same commit, and those that are added at the same moment. If the commit has no such record, the command fails and writes nothing. If the repository does not have the commit any more, write its full id for <commit-ish>.

The commits of refs/notes/strand/records still have the record, here and where they were pushed.`,
		Flags: []cli.Flag{
			&cli.StringFlag{Name: flagSchema, Usage: "the `path` of the schema that the record was added with, which has to be given"},
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			commitish, schemaPath, text, err := recordArguments(ctx, cmd)
			if err != nil {
				return err
			}
			return record.Remove(ctx, gitFrom(ctx), commitish, schemaPath, text)
		},
	}
}

// stdinArgument is the <json> that stands for standard input. It is no
// record, so no record is lost to it.
const stdinArgument = "-"

// readAll returns all that in has. It stops waiting when ctx is done: a read
// from a terminal does not end by the user's interrupt, which the command
// line takes as the end of ctx and not as that of the process.
func readAll(ctx context.Context, in io.Reader) (string, error) {
	type outcome struct {
		text []byte
		err  error
	}
	done := make(chan outcome, 1)
	go func() {
		text, err := io.ReadAll(in)
		done <- outcome{text: text, err: err}
	}()
	select {
	case o := <-done:
		return string(o.text), o.err
	case <-ctx.Done():
		return "", context.Cause(ctx)
	}
}

func recordListCommand() *cli.Command {
	return &cli.Command{
		Name:  "list",
		Usage: "print the records of all commits as JSON Lines",
		Description: `Prints every record on standard output as JSON Lines: one JSON object on each line, and no array around them.

    {"commit":"1a2b3c4...","refs":["refs/strand/snapshots/exp-a/1"],"schema":"schemas/train.schema.yaml","record":{"metrics":{"loss":0.12},"seed":1}}

"commit" is the full id of the commit that the record is on, "refs" are the refs that are this commit, "schema" is the path of the schema that the record was added with, and "record" is the record as it was added. The lines are in the order of the commit ids, and those of one commit in the order of its note. Sorting and choosing are left to the reader:

    git strand record list | jq -s 'sort_by(.record.metrics.loss)'

The refs are all refs of the repository that are the commit, by their full names and in the order of these: a snapshot wherever its ref is, and a branch, a remote-tracking branch and a tag as well. An annotated tag is the commit that it names. So the lines are the same in every repository that has the same refs, and a ref goes to git, or to "git strand snapshot remove", as it is printed, as in "git merge refs/strand/snapshots/exp-a/1". A ref is not named if a part of its name is none that the ref of a snapshot can have, as one with a letter that is not of ASCII: git takes more in the name of a ref, and a fetch brings such a ref along.

"git notes" writes any text into a note. A line that is none as "git strand record add" writes them is named on standard error and left out, and so is a record that is not what its schema says, or whose schema cannot be read, as a file that is no schema. The other records are printed, and the exit status is 1.

A record whose commit is not in the repository is left out as well, as its schema is gone with the commit, and standard error says how many such records there are. That is no failure, and the exit status is not 1 for it: nothing is wrong with these records. A commit is not in the repository if the records were fetched and the commit was not, or if it was that of a snapshot that is removed and git has pruned it since, as "git gc" does by itself. Fetch the commits in the first case. In the second, "git notes --ref=strand/records prune" takes the records out. It does so for every commit that is not in the repository, so not before the commits of the first case are fetched: their records would be gone as well.`,
		Action: func(ctx context.Context, cmd *cli.Command) error {
			return record.List(ctx, gitFrom(ctx), cmd.Root().Writer, cmd.Root().ErrWriter)
		},
	}
}
