---
title: Quick start
order: 2
---

# Quick start

This page takes one tiny piece of work through the whole [method](concepts.md#the-method): a script that greets whoever
runs it. You plan it in Claude Code, let ralph's loop carry it out, review the result and merge it.

Search here is by keyword, so all you need is git, Claude Code and ralph. For [search by meaning](systems/search.md),
run [Ollama](https://ollama.com) with the `nomic-embed-text` model and leave the embeddings setting at its default, or
[use Vertex AI](configuration/search-and-embeddings.md#vertex-ai).

Shell commands are in blocks marked `sh`; the `/ralph:` commands are typed at the prompt inside Claude Code. The shell
commands are written for Linux and macOS. IDs such as `M-1` are what a new project hands out; if yours differ, use the
ones you see.

## Install ralph

Follow [Installation](installation.md), then check that your shell finds both programs:

```sh
ralph version
claude --version
```

Each prints a version. Claude Code also has to be signed in.

## Set up a project

Make an empty repository to practise in. ralph expects the base branch to be called `main`, and the branch needs a
commit for the loop to start from. Before the loop starts, ralph also fetches `main` from the `origin` remote, to check
that yours is not behind it, so give the practice repository a remote on your own disk:

```sh
git init --bare -b main greeter-origin.git
git init -b main greeter
cd greeter
git commit --allow-empty -m "Start"
git remote add origin ../greeter-origin.git
git push -u origin main
ralph init
```

`ralph init` prints a table of what it created: the `.ralph` directory with its configuration and database, the Claude
Code integration files, and `.gitignore` entries that keep the database, loop transcripts and loop lock out of git.

Turn embeddings off, so search uses keywords. The file `ralph init` wrote has every setting commented out, so you can
add yours at the end:

```sh
printf '\nembeddings:\n  provider: none\n' >> .ralph/config.yaml
ralph config validate
ralph status
```

`ralph config validate` reports `configuration is valid`, and `ralph status` reports `no initiatives`.

Commit the setup. The loop will not start on a working tree with uncommitted changes.

```sh
git add -A
git commit -m "Set up ralph"
```

`git status` now reports a clean working tree.

Check the setup:

```sh
ralph doctor
```

It lists what it checked, and here ends with `0 failure(s), 0 warning(s)`. If it does not, do what the `fix:` lines
say; [check a setup with doctor](operating/doctor.md) explains the report.

## Open Claude Code

In the project directory, run:

```sh
claude
```

Claude Code asks whether you trust the folder, and whether to use the MCP server named `ralph` that the project
declares. Approve both: the server is how the agent reads and writes your plan, and the loop needs it too. Type `/mcp`
to see that `ralph` is connected.

## Receive: plan the work

In Claude Code, type:

```
/ralph:receive Add greet.sh, a shell script that prints "Hello, NAME!" for the name it is given, and "Hello, world!" without one. Describe how to use it in README.md.
```

A request this small may get an offer to record it as a one-off task. Say no, so that you see the whole method. The
agent may ask a few questions; answer them, and ask for a single milestone.

You should end up with the initiative `I-1`, holding your request word for word, a milestone `M-1` and one or more
tasks such as `T-1`. The tasks are `PROPOSED`: they have titles, but are not yet detailed enough to work on.

## Articulate: detail the tasks

```
/ralph:articulate M-1
```

The agent goes through the tasks with you and writes a description and acceptance criteria for each. A good criterion
is one that a command can prove, such as `sh greet.sh Ada` printing `Hello, Ada!`.

When it finishes, the tasks are `TODO` and it suggests the loop command. `/ralph:status` shows where everything stands.
If you asked for changes to project files along the way, commit them before going on.

## Loop: let ralph do the work

In a shell, in the project directory (leave Claude Code with `/exit`, or use another terminal):

```sh
ralph loop --milestone M-1
```

The loop creates a branch for the milestone from `main`, and for each task starts a fresh, headless Claude Code session,
which uses your Claude Code account. You see the progress of each session, a `DONE` line for each task that passes its
criteria, and the commit ralph makes for it. It ends with a summary that says the milestone completed, and puts you back
on `main`.

If it stops because a task needs you, `ralph task show T-1` gives the task's notes, which say why. Sort it out with the
agent in Claude Code, then run the loop again. [Recover when stuck](journeys/recover-when-stuck.md) covers the usual
causes.

## Review the work

```sh
ralph milestone show M-1
```

This shows the milestone as `DONE`, with its branch and tasks. Read what changed, putting that branch's name in place of
the one below:

```sh
git log --oneline main..ralph/add-the-greeting-script
git diff main...ralph/add-the-greeting-script
```

You see one commit for each task that changed files. To see how the agent got there, look in `.ralph/runs/M-1/`: each
session left its prompt (`.prompt.md`) and its full transcript (`.jsonl`). `ralph task show T-1` shows the notes on a
task.

## Finish: merge the milestone

Choose one of these.

### Merge locally

For work that does not go through a hosting service, such as this practice one:

```sh
ralph milestone merge M-1
git log --oneline
```

ralph fast-forwards `main` to the milestone's branch and records the milestone as merged. The log on `main` now has the
task commits, and `sh greet.sh Ada` runs your script. The branch is kept.

### Open a pull request

This needs a repository on GitHub or Bitbucket Cloud. Point `origin` at it, using its own address, and push `main`:

```sh
git remote set-url origin git@github.com:your-account/greeter.git
git push -u origin main
```

Tell ralph which service and repository to open the pull request on, by adding this to `.ralph/config.yaml`:

```yaml
pr:
  provider: github
  github:
    owner: your-account
    repo: greeter
```

Put a token that may read and write the repository's pull requests in the environment variable `RALPH_GITHUB_TOKEN`.
For Bitbucket Cloud, set `provider: bitbucket_cloud`, give `workspace` and `repo_slug` under `bitbucket_cloud:`, and
put your account email in `RALPH_BITBUCKET_EMAIL` and an API token in `RALPH_BITBUCKET_TOKEN`. Then:

```sh
ralph pr create --milestone M-1
```

ralph pushes the branch with your usual git credentials, opens a draft pull request and prints its link. Review and
merge it on the hosting service, then bring the merge home. [Branches and pull requests](systems/pull-requests.md) has
the details.

```sh
ralph sync
```

`ralph sync` fast-forwards your local `main` and records the milestones it finds merged.

### Review a whole initiative at once

An initiative with several milestones can be run and reviewed as one change:

```sh
ralph loop --initiative I-1 --merge
ralph pr create --initiative I-1
```

The first command runs the milestones and merges each into a branch for the initiative. The second opens one pull request
from that branch, and needs the settings above. See [initiative branches](concepts.md#initiative-branches).

## Next

[Concepts](concepts.md) explains the pieces you have just used, and the [journeys](journeys/README.md) walk through
particular jobs.
