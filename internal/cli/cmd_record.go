package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/urfave/cli/v3"

	"github.com/kencyke/git-strand/internal/record"
)

const (
	flagSchema = "schema"
	flagStdin  = "stdin"
)

func recordCommand() *cli.Command {
	return &cli.Command{
		Name:  "record",
		Usage: "keep JSON records on commits, each checked against its schema",
		Description: `Some things about a commit are known only after it is made: how an experiment on it went, what a benchmark measured, what a review found. "git strand record add" writes such a thing down as a record on that commit, and "git strand record list" prints the records of all commits as JSON Lines, for a program to compare them.

A record is one JSON object, and it is added with the schema that says what it has to be:

    git strand record add --schema schemas/train.schema.yaml <commit-ish> '{"metrics":{"loss":0.12,"accuracy":0.97},"seed":1}'

--schema is the path, from the top of the repository, of a JSON Schema. It has to be there: no record is kept that was not checked. Everything in a record is yours to say, in the schema, and a schema that asks for nothing takes any object. A name that is there twice is refused, and so is a record that is nested more than 9999 levels deep, or that has a number whose last digit stands for more than 1e1000000 or for less than 1e-1000000: numbers are compared as they are written, and not beyond that. What a metric means, and whether more of it is better, is not recorded.

The record is checked against that file as it is in the commit that the record is on, and not as it is in the working tree. So the schema changes with the commits, each record keeps the one it was written for, and every clone gives the same answer. The schema is given the record and nothing else: its path is kept next to the record, and is no name in it. A commit from before the schema was committed has no such file and takes no record: make a snapshot of it with the schema, and add the record to that.

A schema is one JSON object, or the YAML of one if its name ends in .yaml or .yml. Its own "$schema" has to name the draft that it is written in: "https://json-schema.org/draft/2020-12/schema", or that of draft 2019-09, 7, 6 or 4. It can refer to its own parts, and to no other file or URL: nothing is read from elsewhere. A pattern is a regular expression of Go, and a format is enforced up to draft 7 only, as the drafts have it. A keyword that the draft does not have, as a misspelt one, is ignored, as JSON Schema has it. In YAML, a key has to be a string, and a value one that JSON has: a date without quotes is refused, and so is a number that YAML does not read as it is written, as 1e400 or one with more digits than a 64-bit floating-point number keeps. Write a schema with such a number in JSON, where numbers go as far as those of a record. A schema has at most 1 MiB. How long the check of a record takes is up to its schema, which can be written so that it does not end: the schemas are those of commits that you trust, as the code of these commits is. A schema that compares numbers as 1e1000000 takes its time for each of them as well. A check that has not ended after 10 seconds is given up. "git strand record add" then writes nothing. "git strand record list" names the record on standard error as a line that is no record, with its id, prints all others, and exits with status 1. After two such records with one schema, it does not check the further records with that schema, and names them in the same way: take out the two that it names first. "git strand record remove" takes such a record out, as it checks none. An interrupt, as with Ctrl-C, ends a check as well.

The records of a commit are the lines of its note in refs/notes/strand/records, each with the path of its schema:

    {"schema":"schemas/train.schema.yaml","record":{"metrics":{"loss":0.12,"accuracy":0.97},"seed":1}}

Every worktree of the repository has them. No push, fetch or clone of git carries them unless it names that ref. "git strand record push" publishes them to a remote, "git strand record fetch" gets those of others, and neither loses a record of anybody. "git strand record remove" takes one out, by the id that "git strand record list" prints for it. git shows them:

    git log --notes=strand/records                    with the commits
    git notes --ref=strand/records show <commit>      those of one commit, checked by nothing

"git notes" reads the note of the very object that <commit> names, and the records are on the commit: for an annotated tag, write "<tag>^{commit}".

Leave the writing to the commands here. "git notes" can write the ref as well, as with "edit" for a line that is no record, and does not look whether a record was added since it read the notes: that record is gone then, and neither command says so. "git notes merge" brings back what was taken out. "git notes prune" takes out the records of every commit that is not in this repository, also of one that was only never fetched, and the next push takes them from everybody. There is no need for it: "git strand record list" leaves such records out.

An ordinary "git fetch" takes records away if remote.<name>.fetch in the configuration writes that ref, as '+refs/notes/*:refs/notes/*' does: it puts those of the remote in place of those here. "add" and "fetch" warn of such a setting.

A record that was taken out is still in the commits of refs/notes/strand/records, here and where they were pushed, and "git log -p refs/notes/strand/records" shows it.`,
		Commands: []*cli.Command{
			recordAddCommand(),
			recordListCommand(),
			recordRemoveCommand(),
			recordPushCommand(),
			recordFetchCommand(),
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

The command prints the id of the record on standard output, which "git strand record remove" takes:

    id=$(git strand record add --schema schemas/train.schema.yaml refs/strand/snapshots/exp-a/1 '{"metrics":{"loss":0.12},"seed":1}')

The id is not stored. It is the SHA-256 of the line that the record is in the note of its commit, so a record has the same id wherever it is, and "git strand record list" prints it.

<json> is the record and nothing else. If it is "-", the record is read from standard input, so what a program has written goes in as it is, also where it is too long for an argument of a command:

    git strand record add --schema schemas/train.schema.yaml refs/strand/snapshots/exp-a/1 - <metrics.json
    train | git strand record add --schema schemas/train.schema.yaml refs/strand/snapshots/exp-a/1 -

The record is stored on one line, without the whitespace between its parts, with <path> next to it. A control character in a text, and one that turns the direction of the text, is stored as its escape, as \u009b for U+009B: a terminal acts on these, and the record is the same JSON. "git strand record list" prints a line that "git notes" has written in the same way. A commit can have many records, as one for each run of an experiment, and each of them once. Its note has at most 100 MiB, and the command fails for a record that it has no room for: "git strand record list" has every note in memory, several times its size. If the commit has the record already, the same to the letter and with the same <path>, the command adds nothing, says so on standard error, prints the id as before, and does not fail: run again, it leaves no second line. A record that is here already can be one that somebody has taken out on a remote in the meantime. It then goes with the next "git strand record fetch" or "git strand record push" of any session, and only that command says so: "git strand record list" tells whether a record is there. The same goes for the records of two people: where "git strand record fetch" puts them together, two records of a commit that are the same to the letter are one. A commit can be that of several people, as a snapshot of a working tree without changes is HEAD itself. So have in a record what tells its run from all others, as an id with the name of whoever runs it, and have the schema ask for it.

If <json> is no record, or not what its schema says, the command fails and says why, with the place in the record as a JSON pointer:

    invalid record: does not match schemas/train.schema.yaml: at '/metrics': missing property 'loss'

It also fails without --schema, if <commit-ish> has no such file, or if the file is no schema.

Commands that add records at once, to the same commit or to different ones, lose none of them. A "git notes" command that writes refs/notes/strand/records at the same moment can still drop one.

The record is in this repository alone until "git strand record push" publishes it.`,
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
			if err != nil {
				return err
			}
			if !added {
				if _, err := fmt.Fprintln(cmd.Root().ErrWriter, "Nothing is added: the commit has this record already, with this schema."); err != nil {
					return err
				}
			}
			// Also of a record that was there: asked again, the command
			// answers the same.
			id, err := record.ID(schemaPath, text)
			if err != nil {
				return err
			}
			if _, err := fmt.Fprintln(cmd.Root().Writer, id); err != nil {
				return err
			}
			return warnOfRefspecs(ctx, cmd)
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

// warnOfRefspecs warns the user of a configuration with which an ordinary "git
// fetch" takes records away.
func warnOfRefspecs(ctx context.Context, cmd *cli.Command) error {
	warnings, err := record.RiskyRefspecs(ctx, gitFrom(ctx))
	if err != nil {
		return err
	}
	return warn(cmd, warnings)
}

// warn prints each of warnings, sentences without their full stops.
func warn(cmd *cli.Command, warnings []string) error {
	for _, warning := range warnings {
		if _, err := fmt.Fprintf(cmd.Root().ErrWriter, "Warning: %s.\n", warning); err != nil {
			return err
		}
	}
	return nil
}

func recordRemoveCommand() *cli.Command {
	return &cli.Command{
		Name:      "remove",
		Usage:     "take a record out of the records of a commit",
		ArgsUsage: "<commit-ish> <id>",
		Description: `Takes the record with <id> out of those of the commit that <commit-ish> names. <id> is what "git strand record list" prints for the record as "id", and what "git strand record add" has printed:

    git strand record list refs/strand/snapshots/exp-a/1
    git strand record remove refs/strand/snapshots/exp-a/1 9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08

The id is written in full: its 64 digits, as they are printed. It is the SHA-256 of the line that the record is in the note of the commit, with its newline, so "sha256sum" prints it for a line of "git notes --ref=strand/records show <commit>" that "git strand record add" has written.

A line of the note goes by what "sha256sum" prints for it as well: also one that "git notes" has written in another way, and one that is no record. "git strand record list" names that id for each line that it leaves out. For a commit that the repository does not have, it names no line: there, the id is to be worked out. An empty line is none, and its id takes nothing out.

All other records stay, also those that somebody else has on the same commit, and those that are added at the same moment. If the commit has no such record, the command fails and writes nothing. If the repository does not have the commit any more, write its full id for <commit-ish>.

The record is not checked: one that is not what its schema says goes as well, and "git strand record list" names it on standard error with its id.

"git strand record push" publishes the change: whoever fetches the records then has the record no longer, also if they have added others to the same commit. The commits of refs/notes/strand/records still have it, here and where they were pushed.`,
		Action: func(ctx context.Context, cmd *cli.Command) error {
			args := cmd.Args().Slice()
			switch {
			case len(args) == 0:
				return newUsageError(cmd, errors.New("missing <commit-ish>"))
			case len(args) == 1:
				return newUsageError(cmd, errors.New("missing <id>"))
			case len(args) > 2:
				return newUsageError(cmd, fmt.Errorf("unexpected argument '%s'", args[2]))
			}
			if err := record.CheckID(args[1]); err != nil {
				return newUsageError(cmd, fmt.Errorf("invalid <id>: %w", err))
			}
			return record.Remove(ctx, gitFrom(ctx), args[0], args[1])
		},
	}
}

func recordPushCommand() *cli.Command {
	return &cli.Command{
		Name:      "push",
		Usage:     "publish the records to a remote, together with those that it has",
		ArgsUsage: "<remote>",
		Description: `Publishes the records of this repository to <remote>, which is a name or a URL, as git takes it. It gets the records of the remote first, as "git strand record fetch" does, so this repository has those of everybody afterwards.

    git strand record push origin

If the configuration has another repository in remote.<name>.pushurl, as a fork, the command gets the records from there and publishes them there. "git strand record fetch" and "git strand snapshot fetch" get what remote.<name>.url has, as "git fetch" does, and that has none of these records then. So people who share through a fork give it a name of its own with "git remote add", and use that name with every command.

The command publishes every record that this repository has: also those that came from another remote, and, in the history of refs/notes/strand/records, those that were taken out. So the records of a private repository go to a public one with a push from a clone that has fetched them.

If somebody else pushes at the same moment, the command starts again by itself. If it fails, it has published nothing, and the records are in this repository as before: run it again.

The commits are not pushed with the records, and nobody can list the records of a commit that they do not have. So push a snapshot first, with "git strand snapshot push". The command warns of the commits with records that no ref of the remote reaches, as far as this repository knows, and does not fail for it. Of a snapshot that is here and not on the remote, it does so each time, whichever session has added or pushed the records, until the snapshot is pushed, or removed here. It names up to ten commits, those with new records first. Where the remote has the commit by way of another ref, as of a later snapshot, the command says nothing, whether the snapshot itself is pushed or not: others then list the records without its ref. A snapshot of somebody else that is deleted on the remote, or made again there, is one of these: nothing here tells it from one of yours, so look whose it is before you push or remove it.

As with "git strand record fetch", the records that somebody has taken out are gone here afterwards, and are named on standard error, once: the sessions of a repository share the records, and only the command that gets the change names them.`,
		Action: func(ctx context.Context, cmd *cli.Command) error {
			remote, err := remoteArgument(cmd)
			if err != nil {
				return err
			}
			return record.Push(ctx, gitFrom(ctx), remote, cmd.Root().ErrWriter)
		},
	}
}

func recordFetchCommand() *cli.Command {
	return &cli.Command{
		Name:      "fetch",
		Usage:     "get the records of a remote, together with those that are here",
		ArgsUsage: "<remote>",
		Description: `Puts the records of <remote>, which is a name or a URL, as git takes it, together with those of this repository. Nothing is written to the remote, and a remote without records is no failure.

    git strand record fetch origin

No record is lost, on either side, also not one that is added while the command runs. A record that somebody has taken out is gone here as well, and is named on standard error, up to ten of them. Only the command that gets the change names it, and no other session of the repository. That is also so for one that was added here since: while the commit still has the record here, "git strand record add" has nothing to add. Add it again then. Where both sides have changed the records of one commit since they last were the same, these are in the order of their text afterwards, and two that are the same to the letter are one. Only a record that was taken out on both sides, and then added to one of them again, is taken for one that is to go.

"git strand record list" prints the records whose commits are here. "git strand snapshot fetch" gets the snapshots of others.`,
		Action: func(ctx context.Context, cmd *cli.Command) error {
			remote, err := remoteArgument(cmd)
			if err != nil {
				return err
			}
			if err := record.Fetch(ctx, gitFrom(ctx), remote, cmd.Root().ErrWriter); err != nil {
				return err
			}
			return warnOfRefspecs(ctx, cmd)
		},
	}
}

// remoteArgument returns the one argument <remote> of cmd.
func remoteArgument(cmd *cli.Command) (string, error) {
	args := cmd.Args().Slice()
	switch len(args) {
	case 0:
		return "", newUsageError(cmd, errors.New("missing <remote>"))
	case 1:
		return args[0], nil
	default:
		return "", newUsageError(cmd, fmt.Errorf("unexpected argument '%s'", args[1]))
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
		Name:      "list",
		Usage:     "print the records of all commits, or of the commits named, as JSON Lines",
		ArgsUsage: "[--stdin] [<commit-ish>...]",
		Flags: []cli.Flag{
			&cli.BoolFlag{Name: flagStdin, Usage: "read names of commits from standard input as well, one on each line, and print nothing if there is no name"},
		},
		Description: `Prints every record on standard output as JSON Lines: one JSON object on each line, and no array around them.

    {"commit":"1a2b3c4...","id":"9f86d08...","refs":["refs/strand/snapshots/exp-a/1"],"schema":"schemas/train.schema.yaml","record":{"metrics":{"loss":0.12},"seed":1}}

"commit" is the full id of the commit that the record is on, "id" is the id of the record, which "git strand record remove" takes, "refs" are the refs that are this commit, "schema" is the path of the schema that the record was added with, and "record" is the record as it is stored.

With <commit-ish>, the command prints the records of the commits that are named, and of no others. It reads the notes of these commits alone, however many records the repository has:

    git strand record list refs/strand/snapshots/exp-a/1

A name is read as git reads it, and is that of one commit. If a name is that of no commit, the command fails and prints nothing. A commit without records is no failure.

With --stdin, each line of standard input is a name as well, so the commits of a range are what "git rev-list" prints:

    git rev-list main..refs/strand/snapshots/exp-a/1 | git strand record list --stdin

Without a name, the command then prints nothing: a range without commits is not all commits. So do not put "$(git rev-list ...)" or xargs in the place of the names. With no name left, that is the command without names, which prints the records of all commits, and a loop that takes out what is printed takes out all of them.

The id of a record is the SHA-256 of its line in the note of the commit. It is in full, and the same in every repository. A program that reads JSON gives it back as it is, and need not do so with the record: jq writes a number as 3e-4, and a text with an escape in it, in another way. The lines are in the order of the commit ids, and those of one commit in the order of its note. Sorting and choosing are left to the reader:

    git strand record list | jq -s 'map(select(.record.metrics.loss? | numbers)) | sort_by(.record.metrics.loss)'

The records of all kinds are in the list, and jq has one without a loss come before all others. So the line leaves those out first.

The refs are all refs of the repository that are the commit, by their full names and in the order of these: a snapshot wherever its ref is, and a branch, a remote-tracking branch and a tag as well. An annotated tag is the commit that it names. So the lines are the same in every repository that has the same refs, and a ref goes to git, or to "git strand snapshot remove", as it is printed, as in "git merge refs/strand/snapshots/exp-a/1". A ref is not named if a part of its name is none that the ref of a snapshot can have, as one with a letter that is not of ASCII: git takes more in the name of a ref, and a fetch brings such a ref along.

"git notes" writes any text into a note. A record that it has written a second time, in another way, is printed once. A line that is none as "git strand record add" writes them is named on standard error and left out, and so is a record that is not what its schema says, or whose schema cannot be read, as a file that is no schema. Each is named with the id that "git strand record remove" takes it out by. The other records are printed, and the exit status is 1.

The note of a commit that has more than 100 MiB is not read: it is named on standard error, its records are left out, and the exit status is 1 as well. "git strand record add" makes no such note. "git strand record fetch" can make one, of the records that two repositories have for one commit, and so can "git notes". "git strand record remove" takes a record out of it.

A record whose commit is not in the repository is left out as well, as its schema is gone with the commit, and standard error says how many such records there are. That is no failure, and the exit status is not 1 for it: nothing is wrong with these records. A commit is not in the repository if the records were fetched and the commit was not, or if it was that of a snapshot that is removed and git has pruned it since, as "git gc" does by itself. "git strand snapshot fetch" gets the snapshots of others in the first case. In the second, the records can stay as they are.`,
		Action: func(ctx context.Context, cmd *cli.Command) error {
			names := cmd.Args().Slice()
			if cmd.Bool(flagStdin) {
				text, err := readAll(ctx, cmd.Root().Reader)
				if err != nil {
					return fmt.Errorf("standard input: %w", err)
				}
				for line := range strings.Lines(text) {
					names = append(names, strings.TrimSuffix(line, "\n"))
				}
			} else if len(names) == 0 {
				return record.List(ctx, gitFrom(ctx), cmd.Root().Writer, cmd.Root().ErrWriter)
			}
			// With --stdin and no name, there is nothing to print: the
			// names are all that another command has found.
			return record.ListOf(ctx, gitFrom(ctx), names, cmd.Root().Writer, cmd.Root().ErrWriter)
		},
	}
}
