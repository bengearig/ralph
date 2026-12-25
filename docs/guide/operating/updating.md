---
title: Updating
order: 1
---

# Updating

An installed release updates itself. In Claude Code, ask the agent to check for a ralph update or to install one; in a
shell, run:

```sh
ralph update --check
ralph update
```

`ralph update` finds the newest stable release through the GitHub API, downloads the archive for your platform and
`checksums.txt`, verifies the archive's SHA-256, and replaces the running program in place. It asks no questions. It
works anywhere, inside a project or not: it opens no database, reads no project configuration, and changes no project.

A program that is already running, such as the MCP server of an open Claude Code session or a loop, stays on the old
version until it is restarted.

## Options

| Flag | Meaning |
|---|---|
| `--check` | Report the latest version and whether an update is available; install nothing. |
| `--version <tag>` | Install exactly this release, including an older one or a pre-release. |
| `--pre` | Pick the newest release including pre-releases, by semantic version. Cannot be combined with `--version`. |
| `--force` | Reinstall the version you are running, or replace a build that is not a release build. It does not downgrade. |

The global flags, such as `--json`, work as they do for other commands.

## What you see

An update prints the change, where the program is, what changed, and a reminder about your projects:

```
$ ralph update
updating ralph v1.2.3 -> v1.3.0
installed /home/me/.local/bin/ralph

v1.2.4
  - [PROJ-41] M-4: Fix the watch redraw
v1.3.0
  - [PROJ-44] M-5: Add a changelog to ralph update
  - [PROJ-47] M-6: Report progress on standard error

projects refresh their integration files with ralph init
```

Installing an older release with `--version` says `downgrading` in place of `updating`.

Sometimes there is nothing to do, and `ralph update` says so and changes nothing:

- You already run the newest release, or the one you named with `--version`.
- You run something newer than the newest release, such as a pre-release ahead of the latest stable one. Name a tag with
  `--version` if you want to go back.

`--check` prints the version you run and the latest one, then either that an update is available, followed by the
changelog, or that ralph is up to date. It exits `0` either way. A build that is not a release build cannot be compared
with a release, so no update is reported for it, and the output says it is not a release build.

### JSON output

With `--json`, `--check` reports the running version, the latest version, whether an update is available, whether the
running build is a release build, and the changelog when an update is available:

```
$ ralph update --check --json
{"current":"v1.2.3","latest":"v1.3.0","update_available":true,"release_build":true,"changelog":[{"tag":"v1.2.4","lines":["[PROJ-41] M-4: Fix the watch redraw"]},{"tag":"v1.3.0","lines":["[PROJ-44] M-5: Add a changelog to ralph update","[PROJ-47] M-6: Report progress on standard error"]}]}
```

An update reports the previous version, the installed version, the path, and the changelog:

```
$ ralph update --json
{"previous":"v1.2.3","installed":"v1.3.0","path":"/home/me/.local/bin/ralph","changelog":[{"tag":"v1.2.4","lines":["[PROJ-41] M-4: Fix the watch redraw"]},{"tag":"v1.3.0","lines":["[PROJ-44] M-5: Add a changelog to ralph update","[PROJ-47] M-6: Report progress on standard error"]}]}
```

`changelog` is an array with one `{"tag", "lines"}` object per version, oldest first, and is left out when there is
none to show. When the notes could not be read, `changelog_error` holds the reason and `changelog` is left out:

```
$ ralph update --json
{"previous":"v1.2.3","installed":"v1.3.0","path":"/home/me/.local/bin/ralph","changelog_error":"GitHub returned 403 Forbidden"}
```

When there is nothing to install, an update prints nothing with `--json`.

### The changelog

The changelog comes from the release notes GitHub publishes with each release. They list one line per merged pull
request, and ralph opens one pull request per milestone, so a line is usually a milestone's title.

- It covers every release after the one you run, up to the one installed, oldest first.
- Lines are shown as published, including card keys and milestone IDs. Author handles, pull request links, the
  new-contributors section and the full-changelog link are left out.
- A release with no recognisable lines shows `no release notes`.
- It is shown after an update, and by `--check` when an update is available. A downgrade or a reinstall shows none.
- Replacing a build that is not a release build, with `--force`, shows the new release's notes only.
- Only the first page of releases GitHub returns is read, so from a very old version you see the releases on that page.
- Pre-releases in between are listed only with `--pre`, or when the release being installed is itself a pre-release.
- If the notes cannot be read, you get one warning on standard error, `warning: changelog unavailable: <reason>`. The
  update is not failed or undone.

## When it refuses

In each of these cases nothing is replaced, ralph prints a message saying what happened, and it exits `1`.

| Situation | What to do |
|---|---|
| The running ralph is not a release build, such as one from `go install` or a local build. | Install a release with the [install script](../installation.md). To replace your build anyway, pass `--force`. |
| The directory holding ralph is not writable. The message names it. | Reinstall with the install script and `--dir` set to a directory you can write to, or run ralph with permission to write where it is. |
| The checksum does not match, or `checksums.txt` has no line for the archive. | Try again later. If it persists, the release is damaged; report it rather than working around it. |
| No release is found, or the release has no archive for your platform or no `checksums.txt`. | Check that the release exists. You can name one with `--version`, or use the install script. |
| A network request fails, including GitHub's rate limit for anonymous requests. | Retry later. A rate limit message says when the limit resets, when GitHub reports it. |
| `--version` is not a release tag such as `v1.2.3`, or is given with `--pre`. | Correct the tag, or drop one of the flags. |

`ralph update` never uses elevated privileges and never suggests `sudo`. It writes to the directory that holds the
program and to a temporary file for the download, and removes its temporary files when it fails or you interrupt it with
Ctrl-C.

## How the program is replaced

Before downloading anything, `ralph update` checks that it can write to the program's directory. It writes the new
program to a temporary file there, gives it the old one's permissions, and renames it over the old one in one step. If
the program is a symbolic link, the file it points to is replaced.

Windows will not overwrite a running program, so there the old file is first renamed to `ralph.exe.old`, the new one is
renamed into place, and the old one is put back if that fails. The next update removes the leftover `ralph.exe.old`. If
that file is still running, the update fails; close the other ralph processes and try again.

## Your projects

`ralph update` replaces the program. A project's integration files, which are its Claude Code configuration, slash
commands and `CLAUDE.md` section, are written by `ralph init`.

After an update they are brought up to date for you: by default, the next time you run a command that opens the project,
or Claude Code starts ralph's MCP server there, ralph updates the files that need it. Slash commands and a ralph MCP
server entry that you changed are left alone and reported. ralph's own section of `CLAUDE.md`, between its markers, is
rewritten, and the rest of that file stays as it is. ralph also adds any of its lines that `.gitignore` lacks; commit
that file, because the first loop run after an upgrade may stop until you do. To keep ralph away from a file altogether, list it in
[`init.ignore`](../integrations/claude-code.md#updating-the-files). With `init.update: manual` in the configuration,
ralph only warns that files are out of date, and you run:

```sh
ralph init
```

`ralph init` treats your changes the same way. With `--force` it replaces the changed files, and also resets your
project's `config.yaml` to the default. Add `--dry-run` to see what it would do first.

## Database backups

This is about SQLite; a [Postgres](postgres.md#prepare-and-upgrade-the-database) database is upgraded only by
`ralph db migrate`, and [backing it up](postgres.md#backups) is yours to do.

A new release may change the database schema. The first command to open an existing database then makes the change,
after saving a copy of the database beside it, named like `ralph.db.pre-<n>-<timestamp>.bak`, where `<n>` is the number
of the schema change and the time is in UTC. ralph never deletes these copies. They are not regular backups; see
[back it up](../journeys/look-after-your-data.md#back-it-up).

An older release refuses to open a database whose schema is newer than it supports. Keep that in mind before you
downgrade: the backup holds your data as it was before the change, without anything you did afterwards.
