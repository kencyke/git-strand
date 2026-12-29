# Using git-strand

These are the situations the commands are made for. The manual page, which `git strand --help` opens, has every option and the exact rules, as does `-h` after a command, such as `git strand worktree add -h`.

## A second branch to work on, next to the first

`git worktree add` leaves the submodules of the new worktree unpopulated. `git strand worktree add` checks them out, recursively, and prints the path of the worktree:

```sh
dir=$(git strand worktree add fix-login) && cd "$dir"   # branch fix-login, created from HEAD if it does not exist
```

If the command fails, it prints no path, and `cd ""` would stay in the current directory without an error. Hence the `&&`.

The worktree is `.worktrees/fix-login` in the main working tree, and `git strand worktree path fix-login` prints that path again. The submodules are cloned from their remotes, which takes the network. Setup that is the project's own, such as installing dependencies, is left to the caller.

`git clean -ffdx` in the main working tree deletes `.worktrees` with all the work in it. And a tool that looks in the directories above, as Node.js does for `node_modules`, finds what the main working tree has. To avoid both, keep the worktrees outside:

```sh
git config strand.worktreeDir ../my-repo.worktrees   # relative to the main working tree
```

## Files that git ignores, in every new worktree

A new worktree has none of the files that git ignores, such as `.env`. `git strand worktree add` copies those that match a pattern in `.worktreeinclude`, a file in the syntax of `.gitignore` at the top of the working tree the command is run in:

```gitignore
.env
config/secrets.json
```

A file is copied only if git ignores it, in this working tree and in the new worktree, so `.worktreeinclude` can be committed.

A directory that git ignores as a whole, such as `node_modules`, is one thing to git: `git status --ignored` lists its name and not what is in it. A pattern is tried on the directory and not on its files. So `.env` above does not copy `node_modules/some-package/.env`, and the pattern `node_modules` would copy all of the directory. Only a pattern with a path that starts with a name, such as `config/secrets.json` or `vendor/**/config.json`, leads into an ignored directory as into any other: it says where to look. A path that starts with a wildcard, such as `*/.env` or `**/some-package/.env`, does not. For any depth, name the directory at the top: `packages/**/.env`.

Claude Code reads the same file for the worktrees that it makes itself, and copies the same files, or more: as of Claude Code 2.1.358, it also follows two kinds of pattern into an ignored directory that git-strand does not. One is `**/vendor/config.json`, where the path after `**/` has the name of the directory. The other is `ven*/config.json`, where the first name has a wildcard in it. Write the name out from the top, `vendor/config.json`, for both tools.

## A look at a commit, without a branch

```sh
dir=$(git strand worktree add review origin/main --detach) && cd "$dir"
```

That is for a commit you trust. `add` fetches the submodules from the URLs that the `.gitmodules` of the commit names, and puts the files that `.worktreeinclude` names next to its code. For the commit of someone else, such as the branch of a pull request, `git worktree add` does neither, and `git strand worktree remove` removes the worktree as any other:

```sh
git fetch origin pull/123/head:pr-123           # a branch, so that a ref reaches the commits
git worktree add .worktrees/pr-123 pr-123       # in the main working tree
git strand worktree remove pr-123               # the branch stays
git branch -D pr-123                            # or "git strand worktree add pr-123" takes it, as one you trust
```

Without the branch, no ref reaches the commit of the worktree, and `remove` lists it as work that would be lost.

## A worktree that is done with

```sh
git strand worktree remove fix-login
```

The branch is kept. If work would be lost with the worktree, `remove` lists it and removes nothing. `--force` removes the worktree at once, whatever is in it.

```text
git-strand: removing the worktree /repo/.worktrees/fix-login would lose:
   M main.go
  commit 1a2b3c4... in vendor/lib, which only this worktree has: Fix the parser
To remove it all the same: git strand worktree remove --force fix-login
```

Each submodule of a worktree has a repository of its own, which goes with the worktree. To keep a commit of a submodule, push it, or give it a branch in the main working tree, from where `git strand worktree add` also takes it for a new worktree:

```sh
git -C vendor/lib fetch "$PWD/.worktrees/fix-login/vendor/lib" 1a2b3c4...:refs/heads/fix-parser
```

Files that git ignores are not listed, and go with the worktree. So write what is to stay, such as the output of a long run, somewhere else.

`remove` does not know whether a worktree is in use. A lock says so, and `remove` leaves a locked worktree alone. `git strand worktree add --lock` locks the worktree as it is made, and `git worktree lock` one that exists.

## Claude Code sessions in these worktrees

Claude Code makes a worktree for `claude --worktree <name>` and for a subagent that works in one of its own. It leaves the submodules unpopulated. With these hooks in `.claude/settings.json`, it asks git-strand for the worktree, and to remove it when the session ends:

```json
{
  "hooks": {
    "WorktreeCreate": [
      {
        "hooks": [
          {
            "type": "command",
            "command": "name=$(jq -r .name) && { git strand worktree path \"$name\" 2>/dev/null || git strand worktree add \"$name\"; }"
          }
        ]
      }
    ],
    "WorktreeRemove": [
      {
        "hooks": [
          {
            "type": "command",
            "command": "git strand worktree remove \"$(basename \"$(jq -r .worktree_path)\")\""
          }
        ]
      }
    ]
  }
}
```

The hooks need `jq`. Claude Code gives the first one a name and works in the directory whose path it prints. It runs the hook again for a name that has a worktree already, hence `path` before `add`.

What differs from the worktrees that Claude Code makes itself:

- The branch has the name of the worktree and starts at `HEAD`. Claude Code's own is `worktree-<name>` and starts at the default branch of the remote. For that start, the hook runs `git strand worktree add -b "$name" "$name" origin/HEAD`.
- A name with a `/`, which Claude Code takes, is no name of a worktree here. `add` refuses it, and Claude Code shows the message.
- With a hook, Claude Code does not read `.worktreeinclude`. `add` does, in the working tree that the hook runs in.
- git runs the filters that the configuration of the repository names, as for any `git worktree add`. Claude Code turns them off for its own worktrees.
- If `add` cannot finish a worktree, it keeps it and exits with status 4. Claude Code shows the message, which says how to go on. Do that, or remove the worktree, before the next session with that name: the hook would open the worktree as it is.
- When a session ends and the worktree is to go, `remove` leaves it alone if work would be lost with it, and the worktree stays. Run `git strand worktree remove` to see what that is. The branch stays in any case.
- Claude Code does not run the second hook for the worktree of a subagent. Remove it with `git strand worktree remove`; `git worktree list` has the names.

## An experiment on work that is not committed

`git strand snapshot create` records the working tree, with the changes that are not committed and the files that are not tracked, as a commit that a ref of its own names. The branch, `HEAD` and the index stay as they are, so the work goes on while the experiment runs:

```sh
commit=$(git strand snapshot create refs/strand/snapshots/fix-login) &&
  git push --recurse-submodules=check origin refs/strand/snapshots/fix-login  # the experiment runs on $commit, fetched from origin
```

A snapshot is named by its ref, in full, as git is given it. Where the ref is is yours to say each time: no setting says it, and no shorter name stands for a ref, so the same words name the same snapshot here, to git, and in every clone. The examples keep the snapshots below `refs/strand/snapshots`. A ref has two or more parts below `refs/`, and is outside of the refs that git, GitHub, GitLab and DVC keep for themselves, as `refs/heads`, `refs/tags`, `refs/notes`, `refs/pull` and `refs/exps`: `create` and `remove` take no ref there, so neither makes or removes a branch.

Files that git ignores are not in the snapshot. All others are, whatever their size, so have git ignore checkpoints and data.

A snapshot records a submodule as the commit that it is at, which the experiment has to fetch as well. With `--recurse-submodules=check`, git refuses the push if it finds that the commit was not pushed. `create` warns of it too, also where git cannot tell, as in a submodule without remote-tracking branches.

## The result of a snapshot, kept or dropped

Every worktree of the repository has the ref, and git does the rest:

| To | Run |
|---|---|
| take the snapshot into a branch | `git cherry-pick refs/strand/snapshots/fix-login`, or `git merge refs/strand/snapshots/fix-login` to take the commits below it as well |
| make it the commit of the branch it was made on | `git reset refs/strand/snapshots/fix-login` in that working tree, while nothing has changed there since |
| list the snapshots | `git for-each-ref refs/strand/snapshots` |

A snapshot is the record of what was tried, also if it failed. Once that is not needed any more, remove it:

```sh
git strand snapshot remove refs/strand/snapshots/fix-login
git push origin --delete refs/strand/snapshots/fix-login
```

`remove` says which commit the snapshot was. Until git prunes that commit, `git update-ref refs/strand/snapshots/fix-login <commit>` brings the snapshot back.

## Multiple sessions that try something at once

Each session works in a worktree of its own. All of them start from the same commit, so that their results can be compared:

```sh
base=$(git rev-parse --verify main) || exit                    # the same for every session
dir=$(git strand worktree add exp-a "$base" --detach) || exit  # no branch, as the snapshots name the commits
cd "$dir" || exit

# Each iteration, under a ref of its own:
# ... edit ...
ref=refs/strand/snapshots/exp-a/1
commit=$(git strand snapshot create "$ref") || exit
git push --recurse-submodules=check origin "$ref" || exit
git reset "$commit"                                            # the next snapshot has this one as its parent
# ... run the experiment on $commit ...
# The result, as a record on the commit:
git strand record add --schema schemas/train.schema.yaml "$commit" '{"metrics":{"loss":0.12,"accuracy":0.97},"seed":1}'
git push origin refs/notes/strand/records ||                   # the records, which no other push carries
  git push origin refs/notes/strand/records || exit            # once more, if another session pushed at that moment
```

The record is in a note of the commit, which every worktree of the repository has. Sessions that add records at once lose none of them. `--schema` names a file of the commit that says what a record has to be, [as below](#records-that-a-program-can-compare).

`git strand record add` writes the record in this repository and nowhere else, as `git strand snapshot create` does with the snapshot. A `git push`, `git fetch` or `git clone` that does not name `refs/notes/strand/records` leaves the records where they are, so the push above names it. The sessions share that ref, so the push of one carries the records of all of them so far.

A push that git refuses has published nothing. The record is in this repository as before, and it is on the remote once a push goes through, whoever makes it. So a session pushes again, as above, and what counts is that the last push of all went through. There are two ways to be refused:

- Another session of this repository pushed at the same moment, and the remote took that push first. If it had the record of this session as well, the second push has nothing to add. If it had the records from before that one, the remote rejects this push with `incorrect old value provided`, and the second push carries the record.
- The remote has records that this repository lacks, as those of another machine. Then the second push is refused as well. Fetch and merge them, [as below](#records-on-another-machine-and-records-of-commits-that-are-gone), and push again.

After the `git reset`, the worktree has no changes and a snapshot reaches its `HEAD`. So `remove` needs no `--force`, whether the experiment did well or not:

```sh
git strand worktree remove exp-a
```

To compare them and take the best one, in the main working tree:

```sh
git strand record list | jq -c -s 'sort_by(.record.metrics.loss) | .[] | [.record.metrics.loss, .refs]'
git merge --ff-only refs/strand/snapshots/exp-a/1              # a ref, as the list names it
```

`main` is now the very commit that the experiment ran on. If `main` has moved on since, git refuses: nobody has tried the two together. Start the next round from the new `main`, or try the two together.

## Records that a program can compare

A note of git takes any text. `git strand record add` takes a record: one JSON object, and only if it is what its schema says. So the first thing is the schema. Which names a record has, and what their values are, depends on what is recorded, and git-strand checks none of them by itself. The result of an experiment is the example here; what a benchmark measured or what a review found is a record as well, with a schema of its own. A JSON Schema says it, as a file of the repository in YAML or JSON:

```yaml
# schemas/train.schema.yaml
$schema: https://json-schema.org/draft/2020-12/schema
type: object
required: [metrics, seed]
properties:
  metrics:
    type: object
    required: [loss, accuracy]
  seed: {type: integer}
  tags: true
  description: true
additionalProperties: false
```

Commit it, so that the worktrees and the snapshots that start from that commit have it. `--schema` names it, by the path from the top of the repository:

```sh
git strand record add --schema schemas/train.schema.yaml "$commit" '{"metrics":{"loss":0.12,"accuracy":0.97},"tags":["warmup"],"description":"500 steps of warmup","seed":1}'
git strand record add --schema schemas/train.schema.yaml "$commit" '{"metrics":{"loss":0.14,"accuracy":0.96},"tags":["warmup"],"seed":2}'                                      # one record for each run
git strand record add --schema schemas/train.schema.yaml main '{"metrics":{"loss":0.30,"accuracy":0.91},"seed":1}'                                                       # any commit that has the schema, such as the one to beat
```

The record is the JSON object and nothing else: the schema is no name in it. So what a program has written goes in as it is. With `-` for the record, it is read from standard input, which takes a record of any size, where an argument of a command has a limit:

```sh
git strand record add --schema schemas/train.schema.yaml "$commit" - <metrics.json
train | git strand record add --schema schemas/train.schema.yaml "$commit" -
```

A record without a schema is refused, and so is one that is not what its schema says. The reason is in the message, so that a session corrects the record while it still knows the result:

```sh
git strand record add "$commit" '{"metrics":{"loss":0.12,"accuracy":0.97},"seed":1}'
# git-strand: missing --schema <path>: the schema of the record, a file in the commit, as "schemas/train.schema.json"
git strand record add --schema schemas/train.schema.yaml "$commit" '{"metrics":{"loss":0.12},"seed":1}'
# git-strand: invalid record: does not match schemas/train.schema.yaml: at '/metrics': missing property 'accuracy'
```

No setting switches this off. What it asks for is that a schema is named, and how much the schema asks for is yours to say. One that takes any object is one line:

```yaml
# schemas/any.schema.yaml
$schema: https://json-schema.org/draft/2020-12/schema
```

`git strand record list` prints the records of all commits as JSON Lines: one JSON object on each line, and no array around them. Each line has a record with the full id of its commit, the refs that are this commit, and the path of its schema:

```jsonl
{"commit":"1a2b3c4...","refs":["refs/strand/snapshots/exp-a/1"],"schema":"schemas/train.schema.yaml","record":{"metrics":{"loss":0.12,"accuracy":0.97},"tags":["warmup"],"description":"500 steps of warmup","seed":1}}
```

The refs are all refs of the repository that are the commit, by their full names: a snapshot wherever its ref is, and a branch, a remote-tracking branch and a tag as well, where an annotated tag is the commit that it names. So the lines are the same in every repository that has the same refs, and a ref goes to git, or to `git strand snapshot remove`, as it is printed. A ref is not named if a part of its name is none that the ref of a snapshot can have, as one with a letter that is not of ASCII: git takes more in the name of a ref, and a fetch brings such a ref along.

The command does not sort or choose: which metric counts, and whether more of it is better, is the project's to say. `jq` reads the lines, as does anything that loads JSON:

```sh
git strand record list | jq -s 'sort_by(.record.metrics.loss)[0]'                                    # the record with the least loss
git strand record list | jq -r 'select(.record.tags | index("warmup")) | .refs[] | select(startswith("refs/strand/snapshots/"))' | sort -u   # the snapshots with that tag
```

One repository can have a schema for each kind of run. The path of the schema is in each line, which makes lines of one shape for a table:

```sh
git strand record list | jq -c 'select(.schema == "schemas/train.schema.yaml") | .record'
```

For a coding agent, two sentences in its instructions do: before you start, run `git strand record list` to see what was tried and how it did; when a run ends, add its result with `git strand record add --schema schemas/train.schema.yaml`.

### The schema is that of the commit

A record is checked against the schema as the commit of the record has it, whatever the working tree has. Four things follow:

- A snapshot has the files of its working tree, so an experiment that reports something new changes the schema along with the code, and its records are checked against the changed one.
- The records of older commits keep the schemas of those commits. A schema that asks for more does not turn them into mistakes.
- Another clone gives the same answers with nothing to set up.
- A commit that does not have the file takes no record that names it. That is every commit from before the schema was committed.

To add a record to such an older commit, make a snapshot of it with the schema, and add the record to the snapshot:

```sh
dir=$(git strand worktree add base v1.0 --detach) && cd "$dir"
git checkout main -- schemas/train.schema.yaml                      # the schema, from a commit that has it
commit=$(git strand snapshot create refs/strand/snapshots/base/1)   # v1.0 and the schema
git strand record add --schema schemas/train.schema.yaml "$commit" '{"metrics":{"loss":0.30,"accuracy":0.91},"seed":1}'
```

The schema's own `$schema` has to be there: it names the draft, and validators do not agree on what a schema without one means. A schema is one file, which refers to its own parts only. Nothing is read from another file or from the network for it. A schema is still something that its commit brings along, as the code is: it can be written so that the check of a record takes longer than anyone waits, and Ctrl-C ends that. A schema in YAML has the numbers that YAML reads: one that would become another number or a string, as `1e400` or one with more digits than a 64-bit floating-point number keeps, is refused, and a schema in JSON takes it. A schema is given the record and nothing else: the path of the schema is kept next to the record, and not in it. So a schema with `additionalProperties: false` lists the names of the record alone, as above, and a record can have a `$schema` of its own, as a document that says what it is.

### Records on another machine, and records of commits that are gone

The records are notes in `refs/notes/strand/records`, so `git log --notes=strand/records` shows them with the commits, and git carries them to another machine and back. A machine that runs the experiment fetches the snapshot and the records, adds its own, and pushes:

```sh
git fetch origin refs/strand/snapshots/exp-a/1:refs/strand/snapshots/exp-a/1 refs/notes/strand/records:refs/notes/strand/records
# ... run the experiment ...
git strand record add --schema schemas/train.schema.yaml refs/strand/snapshots/exp-a/1 '{"metrics":{"loss":0.11,"accuracy":0.97},"seed":3}'
git push origin refs/notes/strand/records
```

Leave out `refs/notes/strand/records` from the first fetch if the remote has no records yet. git refuses the push if the remote has records that this machine lacks. Then merge them, by their lines, and push again:

```sh
git fetch origin refs/notes/strand/records
copy=refs/notes/strand/records-merge-$$                             # a copy of the ref, which no other shell has
old=$(git rev-parse refs/notes/strand/records) &&
  git update-ref "$copy" "$old" &&
  git notes --ref="$copy" merge -s cat_sort_uniq FETCH_HEAD &&
  git update-ref refs/notes/strand/records "$copy" "$old"           # fails if a record was added: run it all again
git update-ref -d "$copy"
git push origin refs/notes/strand/records
```

The merge is made on a copy of the ref, which git puts in place only if no record was added since. `git notes merge` writes its ref without looking whether more has come in: on `strand/records` itself, a record that a session adds while the merge runs is gone, and neither command says so. Where nothing adds records in the meantime, that one command does:

```sh
git notes --ref=strand/records merge -s cat_sort_uniq FETCH_HEAD
```

The copy has a name for each shell. Under one name for all, a session whose copy another one has just deleted would merge into nothing, and put the records of the remote in place of those of this repository.

The records of a commit are a set. `git strand record add` adds no record that the commit has, to the letter and with the same schema: it says so, and that is no failure, so a command that is run again leaves no second line. The merge has it the same way: after it the records of a commit are sorted as text, and two that are the same to the letter are one. A commit with `{"passed":true}` from each of three runs has it once. So what tells one run from another, as a seed, a time or an id, belongs in the record. The schema can ask for it, as the one above does with `seed`.

`git strand record list` prints a record only where the commit of the record is in the repository, as the schema is read from it. The records of commits that are not there are left out, and standard error says how many they are:

```text
refs/notes/strand/records: 2 records are left out, as their commits are not in this repository
```

That is no failure: nothing is wrong with these records, and the exit status is 0 if nothing else is. There are two ways to get there:

- The records were fetched and the commits were not. Fetch the snapshots as well, as above, or all of them with `git fetch --no-prune origin 'refs/strand/snapshots/*:refs/strand/snapshots/*'`, where `--no-prune` keeps the snapshots here that are not pushed yet. That is all of them only if nobody keeps snapshots outside of `refs/strand/snapshots`.
- A snapshot was removed. `git strand snapshot remove` leaves its records where they are, with the id of its commit, and `list` prints them as long as git has the commit. git prunes it some time later, by itself or with `git gc`, and from then on `git notes --ref=strand/records prune` removes the records. Do not run that in the first case: it would remove the records that only lack their commits, and the next push would remove them from the remote. If both cases are there, fetch the commits first.

Neither the message nor `prune` tells the two cases apart. This does, for the first one: it prints the refs of the remote whose commits are not here, wherever they are.

```sh
git ls-remote origin | while read -r commit ref; do git cat-file -e "$commit" 2>/dev/null || echo "$ref"; done
```

Fetch what it prints, until it prints nothing. A commit that nobody has pushed is still not here, and `prune` takes out its records as well: [where several people add records](#several-people-in-one-repository), take out those of your own snapshots, by their commits, and leave `prune` alone.

### The records of one commit, and records to take out

git-strand has no command for either. The records of a commit are the lines of its note, each with the path of its schema, and `git notes` reads and writes them:

```sh
git notes --ref=strand/records show refs/strand/snapshots/exp-a/1     # the lines as they are stored, checked by nothing
git strand record list | jq -c --arg c "$(git rev-parse refs/strand/snapshots/exp-a/1)" 'select(.commit == $c) | .record'   # those that are records
```

`git notes show` fails with "no note found" for a commit without records. It reads the note of the very object that it is given, and the records are on the commit: for an annotated tag, write `v1.0^{commit}`, in `git rev-parse` as well.

To take records out:

```sh
git notes --ref=strand/records remove refs/strand/snapshots/exp-a/1   # all records of the commit

# One record, by its line: the other lines are written back, once the note is read and has the line.
line='{"schema":"schemas/train.schema.yaml","record":{"metrics":{"loss":0.12,"accuracy":0.97},"seed":1}}'
lines=$(git notes --ref=strand/records show refs/strand/snapshots/exp-a/1) &&
  printf '%s\n' "$lines" | LC_ALL=C grep -qxF "$line" &&
  printf '%s\n' "$lines" | LC_ALL=C grep -vxF "$line" | git notes --ref=strand/records add -f -F - refs/strand/snapshots/exp-a/1
```

The line is the one that `git notes show` prints: the schema, and the record without the whitespace between its parts, as `git strand record add` stores it. A record alone is no line of the note, and neither is a line with the record as it was typed, with spaces: the second command finds no such line, and the commands fail and write nothing. They do the same if `git notes show` fails, as for a ref or a commit that is misspelt. If the line was the last one of the commit, the note goes with it, and a line that is there more than once goes as often.

Keep the three commands together, with their `&&`. `git notes add -f -F -` removes the whole note if it is given nothing. That is what the last record of a commit needs, and it is also what a `git notes show` that failed gives to a pipe: all records of the commit would be gone, with exit status 0.

Keep the `LC_ALL=C` as well. Without it, GNU `grep` prints no line that is not text in the encoding of the locale, as one that was written by hand in another encoding, and says only `binary file matches`, with exit status 0: such a line would go from the note with the record. With it, a line is its bytes, in any locale.

Three things that git leaves to you:

- `git notes` reads the records and writes them back, and does not look whether more have come in between. A record that a session adds at that moment is gone, and neither command says so. The second form above is open to this from its `show` to its `add`. So take records out while no session adds any, or as below.
- The record is out of `git strand record list` and still in the commits of `refs/notes/strand/records`, where `git log -p refs/notes/strand/records` shows it. A remote that it was pushed to has it there as well.
- `git push origin refs/notes/strand/records` carries the change, and a clone that fetches and merges, as above, has the record no longer. One that has added a record to the same commit in the meantime keeps it: the merge puts the lines of both sides together, and with the next push the record is back. Take it out again there.

While sessions add records, make the change on a copy of the ref. git puts the copy in place only if no record was added since:

```sh
copy=refs/notes/strand/records-edit-$$                              # a copy of the ref, which no other shell has
old=$(git rev-parse refs/notes/strand/records) &&
  git update-ref "$copy" "$old" &&
  git notes --ref="$copy" remove refs/strand/snapshots/exp-a/1 &&        # or the commands above for one record, with --ref="$copy"
  git update-ref refs/notes/strand/records "$copy" "$old"           # fails if a record was added: run it all again
git update-ref -d "$copy"
```

As for a merge, the copy has a name for each shell, so run the commands in one. Under one name for all, another session can reset or delete the copy in between: the record that was taken out is back then, or the records of all other commits are gone, with exit status 0.

## Results of more than one session, tried together

A snapshot is a commit, so a worktree starts from one as from any other, and git puts a second one on top:

```sh
dir=$(git strand worktree add mix refs/strand/snapshots/exp-b/2 --detach) && cd "$dir"
git merge refs/strand/snapshots/exp-a/2             # or git cherry-pick, for the last iteration alone
commit=$(git strand snapshot create refs/strand/snapshots/mix/1)   # the merge itself, as the working tree has nothing else
```

If `git merge` stops at a conflict, resolve it and `git add` the files. The snapshot is the merge then as well, and `git reset "$commit"` makes it the commit of the worktree.

From here it is an iteration like the others: push it, run the experiment on `$commit`, and take it with `git merge --ff-only` if it did better than both.

## Several people in one repository

In the sections above, one person runs the sessions, and `refs/strand/snapshots/exp-a/1` is one snapshot. Several people who push to one remote would make that ref for different commits, and the remote takes the first one. So each of them makes snapshots below a part of their own, and all of them below `refs/strand/snapshots`:

```sh
ref=refs/strand/snapshots/alice/exp-a/1             # each person, with their own name
commit=$(git strand snapshot create "$ref") || exit
git push --recurse-submodules=check origin "$ref" || exit
```

Nothing is set up for that: the place is in the ref, and the ref is the same to everybody.

The records of all of them are in the one ref `refs/notes/strand/records`, which each one fetches, merges and pushes [as above](#records-on-another-machine-and-records-of-commits-that-are-gone). Once the snapshots are fetched as well, every clone prints the same list. Each line names its snapshot by the ref, which goes to git as it is printed, whoever made the snapshot:

```sh
git fetch --no-prune origin 'refs/strand/snapshots/*:refs/strand/snapshots/*'   # the snapshots of everybody
git for-each-ref refs/strand/snapshots/alice                                    # those of one person
git strand record list | jq -c -s 'sort_by(.record.metrics.loss) | .[] | [.record.metrics.loss, .refs]'
# [0.11,["refs/strand/snapshots/bob/exp-a/2"]]
# [0.12,["refs/strand/snapshots/alice/exp-a/1"]]
git merge --ff-only refs/strand/snapshots/bob/exp-a/2
```

What to know about the refs:

- git has either a ref or refs below it under one name. With `refs/strand/snapshots/alice/exp-a/1`, there is no snapshot `refs/strand/snapshots/alice`, and a remote refuses whichever of the two is pushed second, with `refname conflict`: if that one is pushed first, every snapshot that Alice pushes, until it is deleted on the remote. So nobody makes a snapshot at the place that somebody else's are below.
- A snapshot with one part before its name, as `refs/alice/main`, changes what other names mean. git reads `alice/main` as `refs/alice/main` first: it is this snapshot then, and no longer the branch `alice/main` or the branch `main` of a remote `alice`. git warns that the name is ambiguous and goes on with the snapshot, also where `git strand record add` or `git strand worktree add` is given the name. Below `refs/strand/snapshots`, the short name is `strand/snapshots/alice/main`, which no branch is likely to have.
- Keep the `--no-prune` of the fetch above. Where `fetch.prune` or `remote.<name>.prune` is set, the fetch without it removes every snapshot below `refs/strand/snapshots` that the remote does not have, as one that is not pushed yet, and prints its ref without the id of its commit.
- The fetch above brings the snapshots below `refs/strand/snapshots` and no others. The records of a snapshot elsewhere are left out of the list until its ref is fetched, and [the command above](#records-on-another-machine-and-records-of-commits-that-are-gone) prints such refs.
- `git notes --ref=strand/records prune` takes out the records of every commit that is not in the repository it runs in, and the next push takes them from everybody. That includes the records of a snapshot that somebody has not pushed yet, which nothing here can know of. So take out the records of a snapshot of your own when you remove it, by the commit that `remove` names, [as above](#the-records-of-one-commit-and-records-to-take-out):

```sh
git strand snapshot remove refs/strand/snapshots/alice/exp-a/1   # Removed refs/strand/snapshots/alice/exp-a/1 (was 1a2b3c4...)
git notes --ref=strand/records remove 1a2b3c4...                 # the records of that commit, and of no other
```
