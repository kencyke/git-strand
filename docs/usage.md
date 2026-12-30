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
ref=refs/strand/snapshots/fix-login
commit=$(git strand snapshot create "$ref") &&
  git strand snapshot push origin "$ref"   # the experiment runs on $commit, fetched from origin
```

A snapshot is named by its ref, in full, as git is given it. Where the ref is is yours to say each time: no setting says it, and no shorter name stands for a ref, so the same words name the same snapshot here, to git, and in every clone. The examples keep the snapshots below `refs/strand/snapshots`. A ref has two or more parts below `refs/`, and is outside of the refs that git, the hosts and DVC keep for themselves, as `refs/heads`, `refs/tags`, `refs/notes`, `refs/pull`, `refs/for` and `refs/exps`: no command of `git strand snapshot` takes a ref there, so none makes, removes or publishes a branch.

Files that git ignores are not in the snapshot. All others are, whatever their size, so have git ignore checkpoints and data.

A snapshot records a submodule as the commit that it is at, which the experiment has to fetch as well. `git strand snapshot push` has git look, and git refuses the push if it finds that the commit was not pushed. `create` warns of it too, also where git cannot tell, as in a submodule without remote-tracking branches.

No command here moves a snapshot. The remote takes the ref only if it has none of that name, and a push of the snapshot that it has already does nothing. A plain `git push origin "$ref"` would move a ref that the remote has to a commit that comes after it, also the snapshot of somebody else.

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

`remove` says which commit the snapshot was. Until git prunes that commit, `git update-ref refs/strand/snapshots/fix-login <commit>` brings the snapshot back. Whoever has not fetched the snapshot before it is deleted on the remote never gets it, and does not see its records either.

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
git strand snapshot push origin "$ref"
git reset "$commit"                                            # the next snapshot has this one as its parent
# ... run the experiment on $commit ...
# The result, as a record on the commit:
git strand record add --schema schemas/train.schema.yaml "$commit" '{"run":"alice-exp-a-1","metrics":{"loss":0.12,"accuracy":0.97},"seed":1}' &&
  git strand record push origin                                # the records, which no push of git carries by itself
```

Sessions that start at once make their worktrees at once, and git then fails now and then: it reads the worktrees of the repository while another `git worktree add` is still writing one, and ends with `fatal: failed to read .git/worktrees/exp-b/commondir`, or `locked` in place of `commondir`. With twelve at once, that was about one command in a hundred. `git strand worktree add` exits with status 1 then and has made no worktree, so run it again.

A line ends in `|| exit` where the next ones would go on with nothing, as with an empty `$commit`. The others need none: while the snapshot is not pushed, `record push` warns of it each time, and with `&&`, a record that is refused is not pushed, and the script fails.

The record is in a note of the commit, which every worktree of the repository has. Sessions that add records at once lose none of them. `--schema` names a file of the commit that says what a record has to be, [as below](#records-that-a-program-can-compare).

`git strand record add` writes the record in this repository and nowhere else, as `git strand snapshot create` does with the snapshot, and `git strand record push` publishes it. The sessions share the records, so the push of one carries those of all of them so far. Push the snapshot first: nobody can list the records of a commit that they do not have, and `record push` warns of such a commit, each time until its snapshot is pushed, or removed here. A snapshot of somebody else that is deleted on the remote is named as well, as nothing here tells it from one that you have yet to push. Look whose it is: remove that one here, and do not push it.

Any number of sessions and people can push at once. `git strand record push` puts the records of the remote together with those here, and starts again if somebody was faster. If it fails, it has published nothing, and the record is in this repository as before: once the reason is gone, the next push of any session carries it.

After the `git reset`, the worktree has no changes and a snapshot reaches its `HEAD`. So `remove` needs no `--force`, whether the experiment did well or not:

```sh
git strand worktree remove exp-a
```

To compare them and take the best one, in the main working tree:

```sh
git strand record list | jq -c -s 'map(select(.record.metrics.loss? | numbers)) | sort_by(.record.metrics.loss) | .[] | [.record.metrics.loss, .refs]'
git merge --ff-only refs/strand/snapshots/exp-a/1              # a ref, as the list names it
```

`main` is now the very commit that the experiment ran on. If `main` has moved on since, git refuses: nobody has tried the two together. Start the next round from the new `main`, or try the two together.

## Records that a program can compare

A note of git takes any text. `git strand record add` takes a record: one JSON object, and only if it is what its schema says. So the first thing is the schema. Which names a record has, and what their values are, depends on what is recorded, and git-strand checks none of them by itself. The result of an experiment is the example here; what a benchmark measured or what a review found is a record as well, with a schema of its own. A JSON Schema says it, as a file of the repository in YAML or JSON:

```yaml
# schemas/train.schema.yaml
$schema: https://json-schema.org/draft/2020-12/schema
type: object
required: [run, metrics, seed]
properties:
  run: {type: string}        # who ran it, and which run it was: no two records have the same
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
git strand record add --schema schemas/train.schema.yaml "$commit" '{"run":"alice-exp-a-1","metrics":{"loss":0.12,"accuracy":0.97},"tags":["warmup"],"description":"500 steps of warmup","seed":1}'
git strand record add --schema schemas/train.schema.yaml "$commit" '{"run":"alice-exp-a-2","metrics":{"loss":0.14,"accuracy":0.96},"tags":["warmup"],"seed":2}'                # one record for each run
git strand record add --schema schemas/train.schema.yaml main '{"run":"alice-main-1","metrics":{"loss":0.30,"accuracy":0.91},"seed":1}'                                  # any commit that has the schema, such as the one to beat
```

The record is the JSON object and nothing else: the schema is no name in it. So what a program has written goes in as it is. With `-` for the record, it is read from standard input, which takes a record that is too long for an argument of a command:

```sh
git strand record add --schema schemas/train.schema.yaml "$commit" - <metrics.json
train | git strand record add --schema schemas/train.schema.yaml "$commit" -
```

The records of one commit have 100 MiB at most, as they are stored: `add` fails for one more, and `git strand record list` reads no note that is larger.

A record without a schema is refused, and so is one that is not what its schema says. The reason is in the message, so that a session corrects the record while it still knows the result:

```sh
git strand record add "$commit" '{"run":"alice-exp-a-1","metrics":{"loss":0.12,"accuracy":0.97},"seed":1}'
# git-strand: missing --schema <path>: the schema of the record, a file in the commit, as "schemas/train.schema.json"
git strand record add --schema schemas/train.schema.yaml "$commit" '{"run":"alice-exp-a-1","metrics":{"loss":0.12},"seed":1}'
# git-strand: invalid record: does not match schemas/train.schema.yaml: at '/metrics': missing property 'accuracy'
```

No setting switches this off. What it asks for is that a schema is named, and how much the schema asks for is yours to say. One that takes any object is one line:

```yaml
# schemas/any.schema.yaml
$schema: https://json-schema.org/draft/2020-12/schema
```

`git strand record list` prints the records of all commits as JSON Lines: one JSON object on each line, and no array around them. Each line has a record with the full id of its commit, an id of its own, the refs that are this commit, and the path of its schema:

```jsonl
{"commit":"1a2b3c4...","id":"9f86d08...","refs":["refs/strand/snapshots/exp-a/1"],"schema":"schemas/train.schema.yaml","record":{"run":"alice-exp-a-1","metrics":{"loss":0.12,"accuracy":0.97},"tags":["warmup"],"description":"500 steps of warmup","seed":1}}
```

The id of a record is the SHA-256 of its line in the note of the commit, in full. Nothing stores it, and a record has the same id in every repository. `git strand record add` prints it, and `git strand record remove` takes it.

The refs are all refs of the repository that are the commit, by their full names: a snapshot wherever its ref is, and a branch, a remote-tracking branch and a tag as well, where an annotated tag is the commit that it names. So the lines are the same in every repository that has the same refs, and a ref goes to git, or to `git strand snapshot remove`, as it is printed. A ref is not named if a part of its name is none that the ref of a snapshot can have, as one with a letter that is not of ASCII: git takes more in the name of a ref, and a fetch brings such a ref along.

The command does not sort or choose: which metric counts, and whether more of it is better, is the project's to say. `jq` reads the lines, as does anything that loads JSON:

```sh
git strand record list | jq -s 'map(select(.record.metrics.loss? | numbers)) | sort_by(.record.metrics.loss)[0]'   # the record with the least loss
git strand record list | jq -r 'select(.record.tags | arrays | any(. == "warmup")) | .refs[] | select(startswith("refs/strand/snapshots/"))' | sort -u   # the snapshots with that tag
```

The list has the records of all kinds, and `sort_by` puts one that has no loss before all others. So `select` leaves out first what has no number there, or no list of tags.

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
dir=$(git strand worktree add base v1.0 --detach) && cd "$dir" || exit
git checkout main -- schemas/train.schema.yaml                      # the schema, from a commit that has it
commit=$(git strand snapshot create refs/strand/snapshots/base/1)   # v1.0 and the schema
git strand record add --schema schemas/train.schema.yaml "$commit" '{"run":"alice-base-1","metrics":{"loss":0.30,"accuracy":0.91},"seed":1}'
```

The schema's own `$schema` has to be there: it names the draft, and validators do not agree on what a schema without one means. A schema is one file, which refers to its own parts only. Nothing is read from another file or from the network for it. A schema is still something that its commit brings along, as the code is: it can be written so that the check of a record takes longer than anyone waits. A check is given up after 10 seconds: `git strand record add` writes nothing then, and `git strand record list` names the record on standard error, prints the others, and exits with status 1, until `git strand record remove` has taken it out. After two such records with one schema, the list leaves out the further ones with that schema as well, and names them. A schema in YAML has the numbers that YAML reads: one that would become another number or a string, as `1e400` or one with more digits than a 64-bit floating-point number keeps, is refused, and a schema in JSON takes it. A schema is given the record and nothing else: the path of the schema is kept next to the record, and not in it. So a schema with `additionalProperties: false` lists the names of the record alone, as above, and a record can have a `$schema` of its own, as a document that says what it is.

### Records on another machine, and records of commits that are gone

The records are notes in `refs/notes/strand/records`, so `git log --notes=strand/records` shows them with the commits. `git strand record fetch` gets those of a remote, and `git strand record push` publishes those that are here. A machine that runs the experiment gets the snapshot and the records, adds its own, and pushes:

```sh
git strand snapshot fetch origin refs/strand/snapshots/exp-a/1
git strand record fetch origin
# ... run the experiment ...
git strand record add --schema schemas/train.schema.yaml refs/strand/snapshots/exp-a/1 '{"run":"gpu1-exp-a-3","metrics":{"loss":0.11,"accuracy":0.97},"seed":3}' &&
  git strand record push origin
```

Without the `record fetch`, a new clone has no records: `git strand record list` prints nothing there, and that is no failure.

Where the two machines share no remote, a bundle of git carries the snapshot and the records as a file, and the file is the `<remote>` of both `fetch` commands:

```sh
git bundle create exp-a.bundle refs/strand/snapshots/exp-a/1 refs/notes/strand/records   # here
git strand snapshot fetch exp-a.bundle refs/strand/snapshots/exp-a/1                      # there
git strand record fetch exp-a.bundle
```

Nothing is pushed to a bundle: the way back is a bundle from there.

Both commands put the records of the two sides together, and lose none, also not one that a session adds at that moment. A record that somebody has taken out is gone on both sides. The command that gets the change names the record on standard error, and no other session of the repository is told: if it was added here again in the meantime, add it once more. Do not have git do it with a line such as `fetch = +refs/notes/*:refs/notes/*` in the configuration: each `git fetch`, also the one that an editor runs by itself, then puts the records of the remote in place of those here, and those that were not pushed are gone. `record add` and `record fetch` warn of such a line.

The records of a commit are a set. `git strand record add` adds no record that the commit has, to the letter and with the same schema: it says so, and that is no failure, so a command that is run again leaves no second line. It is the same where the records of two people are put together. A commit with `{"passed":true}` from each of three runs has it once, and nothing says who ran it. So what tells one run from all others belongs in the record, and the schema can ask for it, as the one above does with `run`.

`git strand record list` prints a record only where the commit of the record is in the repository, as the schema is read from it. The records of commits that are not there are left out, and standard error says how many they are:

```text
refs/notes/strand/records: 2 records are left out, as their commits are not in this repository
```

That is no failure: nothing is wrong with these records, and the exit status is 0 if nothing else is. There are two ways to get there:

- The records were fetched and the commits were not. Fetch the snapshots as well, as above, or all of them with `git strand snapshot fetch origin 'refs/strand/snapshots/*'`. That is all of them only if nobody keeps snapshots outside of `refs/strand/snapshots`, or has a record on a commit that is not pushed.
- A snapshot was removed. `git strand snapshot remove` leaves its records where they are, with the id of its commit, and `list` prints them as long as git has the commit. git prunes it some time later, by itself or with `git gc`. The records can stay: they are left out, and cost nothing.

Neither the message nor git tells the two cases apart. This does, for the first one: it prints the refs of the remote whose commits are not here, wherever they are.

```sh
refs=$(git ls-remote origin) || exit
printf '%s\n' "$refs" | while read -r commit ref; do GIT_NO_LAZY_FETCH=1 git cat-file -e "$commit" 2>/dev/null || echo "$ref"; done
```

A host lists refs of its own as well, as `refs/pull/` on GitHub for each pull request, and they are printed with the others: a record can be on such a commit, too.

Without `GIT_NO_LAZY_FETCH=1`, git fetches each commit that it is asked about in a partial clone, as one with `--filter=blob:none`, and nothing is missing.

Leave `git notes prune` alone. It takes out the records of every commit that is not in the repository it runs in, also of a snapshot that somebody has not pushed yet, and the next push takes them from everybody.

### The records of one commit, and records to take out

With the name of a commit, `git strand record list` prints the records of that commit and of no other. It reads that one note, however many records the repository has:

```sh
git strand record list refs/strand/snapshots/exp-a/1
git strand record list main refs/strand/snapshots/exp-a/1     # those of both
```

A name is read as git reads it, and is that of one commit: an annotated tag is the commit that it names. A name of no commit is a failure, and a commit without records is none.

With `--stdin`, the lines of standard input are names as well, which is how the records of a range are listed:

```sh
git rev-list main..refs/strand/snapshots/exp-a/1 | git strand record list --stdin
```

A range without commits has no records, and the command prints nothing for it. Do not write `$(git rev-list ...)` or `xargs` where the names go: without a commit, that is `git strand record list` with no name, which prints the records of all commits, and a loop that takes out what it is given then takes out all of them.

To take a record out, give `git strand record remove` its commit and its id, as the list has them:

```sh
git strand record remove refs/strand/snapshots/exp-a/1 9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08 &&
  git strand record push origin
```

That one record goes, and every other one stays: those of others on the same commit, and those that sessions add at that moment. The commit can be that of others, as a snapshot of a working tree without changes is `HEAD` itself, so there is no command for all records of a commit. If the commit has no such record, the command fails and writes nothing.

- After the push, the record is gone wherever the records are fetched, also where others were added to the same commit.
- It is out of `git strand record list` and still in the commits of `refs/notes/strand/records`, where `git log -p refs/notes/strand/records` shows it. A remote that it was pushed to has it there as well.
- What `git strand record list` leaves out is named on standard error with an id, and goes in the same way: a record that is not what its schema says, and a line that is no record.

`git strand record add` prints the id of the record that it adds, so a script that keeps it needs no list to take the record back:

```sh
id=$(git strand record add --schema schemas/train.schema.yaml "$commit" - <metrics.json) || exit
git strand record remove "$commit" "$id"
```

A script takes out the records that `jq` chooses, each by its commit and its id:

```sh
git strand record list |
  jq -r 'select(.record.run == "alice-exp-a-1") | "\(.commit) \(.id)"' |
  while read -r commit id; do git strand record remove "$commit" "$id" || exit; done
```

Hand on the id, and not the record. `jq` gives a text of digits back as it is. It writes a record anew, and a number as `3e-4`, or a text with `\u00e9` in it, comes out in another way than it is stored.

The records of a commit are the lines of its note, each with the path of its schema, and `git notes` shows them as they are stored, checked by nothing. `git strand record remove` takes any line of the note by what `sha256sum` prints for it, which is the id of a record that `git strand record add` has written:

```sh
git notes --ref=strand/records show refs/strand/snapshots/exp-a/1
git notes --ref=strand/records show refs/strand/snapshots/exp-a/1 | sed -n 2p | sha256sum     # the id of the second record
```

`git notes show` fails with "no note found" for a commit without records. It reads the note of the very object that it is given, and the records are on the commit: for an annotated tag, write `v1.0^{commit}`. That is the way to what the list names no id for: the records of a commit that the repository does not have. For a commit that git has pruned, write its full id, for `git notes show` and for `git strand record remove`. An empty line is no line, and `sha256sum` has another id for a last line without a newline at its end, as `sed` adds none.

A record that `git notes` has written a second time, in another way, is one record: the list prints it once, and its id takes both lines out.

Leave the writing to `git strand record`. `git notes` can remove and merge as well, and does not look whether a record was added since it read the notes: that record is gone then, and neither command says so.

## Results of more than one session, tried together

A snapshot is a commit, so a worktree starts from one as from any other, and git puts a second one on top:

```sh
dir=$(git strand worktree add mix refs/strand/snapshots/exp-b/2 --detach) && cd "$dir" || exit
git merge refs/strand/snapshots/exp-a/2             # or git cherry-pick, for the last iteration alone
commit=$(git strand snapshot create refs/strand/snapshots/mix/1)   # the merge itself, as the working tree has nothing else
```

If `git merge` stops at a conflict, resolve it and `git add` the files. The snapshot is the merge then as well, and `git reset "$commit"` makes it the commit of the worktree.

From here it is an iteration like the others: push it, run the experiment on `$commit`, and take it with `git merge --ff-only` if it did better than both.

## Several people in one repository

Everybody here pushes to the remote that they fetch from. Where `remote.<name>.pushurl` names another repository, as a fork, what is pushed goes there and a fetch does not bring it. To share through a fork, give it a name of its own with `git remote add`, and use that name with every command. `git strand record push` sends every record that the clone has, also those that were fetched from another remote and, in the history of the ref, those that were taken out: do not push to a public repository from a clone that has the records of a private one.

In the sections above, one person runs the sessions, and `refs/strand/snapshots/exp-a/1` is one snapshot. Several people who push to one remote would make that ref for different commits. The remote takes the first one, and `git strand snapshot push` fails for the others. So each of them makes snapshots below a part of their own, and all of them below `refs/strand/snapshots`:

```sh
ref=refs/strand/snapshots/alice/exp-a/1             # each person, with their own name
commit=$(git strand snapshot create "$ref") || exit
git strand snapshot push origin "$ref"
# ... run the experiment on $commit ...
git strand record add --schema schemas/train.schema.yaml "$commit" '{"run":"alice-exp-a-1","metrics":{"loss":0.12,"accuracy":0.97},"seed":1}' &&
  git strand record push origin
```

Nothing is set up for that: the place is in the ref, and the ref is the same to everybody. The records of all of them are in the one ref `refs/notes/strand/records`, and `git strand record push` puts them together.

With the records and the snapshots of everybody, every clone prints the same records. That is also how a session starts, to see what was tried: without the first two commands, the list has what this clone has, which is nothing in a new one. Each line names its snapshot by the ref, which goes to git as it is printed, whoever made the snapshot:

```sh
git strand record fetch origin || exit                           # the records of everybody
git strand snapshot fetch origin 'refs/strand/snapshots/*' || [ $? -eq 5 ] || exit   # the snapshots of everybody: with status 5, all but those that it names
git for-each-ref refs/strand/snapshots/alice                     # those of one person
git strand record list | jq -c -s 'map(select(.record.metrics.loss? | numbers)) | sort_by(.record.metrics.loss) | .[] | [.record.metrics.loss, .refs]'
# [0.11,["refs/strand/snapshots/bob/exp-a/2"]]
# [0.12,["refs/strand/snapshots/alice/exp-a/1"]]
git merge --ff-only refs/strand/snapshots/bob/exp-a/2
```

Two people who start from the same commit, without changes, have one commit under two refs. Its records are those of both, and each line names both refs: `run` says whose record it is.

What to know about the refs:

- A ref that was pushed is not used again: take another one, as with the next number. `create` says how to use a ref again, with `git strand snapshot remove`, and that is for a snapshot that nobody else has. Whoever has fetched it keeps the commit that it was: `git strand snapshot fetch` leaves it alone, names it, and exits with status 5 once it has all others. To follow a snapshot that somebody has made again all the same, remove it here with `git strand snapshot remove` and fetch.
- git has either a ref or refs below it under one name. With `refs/strand/snapshots/alice/exp-a/1`, there is no snapshot `refs/strand/snapshots/alice`, and a remote refuses whichever of the two is pushed second, with `refname conflict`: if that one is pushed first, every snapshot that Alice pushes, until it is deleted on the remote. Each clone that has fetched it keeps it, and `git strand snapshot fetch` leaves out what Alice has below it and names the ref that is in the way. So nobody makes a snapshot at the place that somebody else's are below.
- A snapshot that is deleted on the remote stays in every clone that has fetched it, and goes there with `git strand snapshot remove`. This prints the snapshots here that the remote does not have as they are here, those that are not pushed yet among them, so look before you remove one:

  ```sh
  there=$(git ls-remote origin 'refs/strand/snapshots/*') || exit
  git for-each-ref --format='%(objectname)%09%(refname)' refs/strand/snapshots | grep -vxF "$there"
  ```

- Leave the fetch of snapshots to `git strand snapshot fetch`. Where `fetch.prune` or `remote.<name>.prune` is set, `git fetch origin 'refs/strand/snapshots/*:refs/strand/snapshots/*'` removes every snapshot here that the remote does not have, as one that is not pushed yet, and prints its ref without the id of its commit. So does every plain `git fetch` where the configuration has these refs in `remote.<name>.fetch`, and `git strand snapshot create` warns of that. It also moves a snapshot that was made again, if the new commit comes after the old one.
- A snapshot with one part before its name, as `refs/alice/main`, changes what other names mean. git reads `alice/main` as `refs/alice/main` first: it is this snapshot then, and no longer the branch `alice/main` or the branch `main` of a remote `alice`. git warns that the name is ambiguous and goes on with the snapshot, also where `git strand record add` or `git strand worktree add` is given the name. Below `refs/strand/snapshots`, the short name is `strand/snapshots/alice/main`, which no branch is likely to have.
- The fetch above brings the snapshots below `refs/strand/snapshots` and no others. The records of a snapshot elsewhere are left out of the list until its ref is fetched, and [the command above](#records-on-another-machine-and-records-of-commits-that-are-gone) prints such refs.
