---
title: Knowledge base
order: 2
---

# Knowledge base

The [documents](../concepts.md#documents) ralph keeps with your plan: what they are for, where they belong, and how to
bring your existing files in. The agent reads them through [search](search.md) when it plans and builds.

## Kinds

| Kind | For |
|---|---|
| `brief` | Clarifications of the instructions you gave. |
| `architecture` | How the system is put together. |
| `design` | How something is to work. |
| `decision` | A choice that was made, and why. |
| `reference` | Material to consult. |
| `note` | Anything else. |

The kind is a label to filter by. It changes nothing else, except that ralph suggests keeping design and decision
documents when you [archive an initiative](planning.md#archive).

The initiative's own brief, your instructions word for word, is part of the initiative and not a document.

## Project-wide or for one initiative

A document belongs either to one initiative or to the whole project. Make it project-wide when later work needs it too,
such as an overall architecture or a team convention. Keep it with the initiative when it only matters there; it is
hidden when the initiative is archived.

## Write and edit

`/ralph:receive` and `/ralph:articulate` record your answers and decisions as documents. You can also ask the agent to
write one, find one or update one.

In a shell:

```sh
ralph doc create "Error messages" --kind decision --body-file errors.md
ralph doc create "Greeting design" --kind design --initiative <initiative ID> --body "..."
ralph doc list
ralph doc show <document ID>
ralph doc update <document ID> --body-file errors.md
```

Without `--initiative`, a new document is project-wide. `--body` and `--body-file` replace the whole body. `ralph doc
list` takes `--initiative`, `--project`, `--kind` and `--archived` to narrow or widen what it shows.

## Promote and return

Promoting makes an initiative's document project-wide and remembers where it came from. Returning moves it back. Ask
the agent, or:

```sh
ralph doc promote <document ID>
ralph doc return <document ID>
```

Each document has a short name, its slug, which is unique within its initiative or among the project-wide documents. If
the slug is taken where the document is going, add `--slug` with a new one.

You can also promote documents as you [archive their initiative](planning.md#archive).

## Archive and delete

Archive a document that is out of date: it leaves lists and search, and cannot be edited until you unarchive it.

```sh
ralph doc archive <document ID>
ralph doc unarchive <document ID>
```

A document of an archived initiative stays hidden until the initiative is unarchived, whatever its own setting.

Delete only a mistake, such as a duplicate, because it cannot be undone:

```sh
ralph doc delete <document ID>
```

## Import your files

Importing turns notes, designs or task lists that you already have into documents and plan items. In Claude Code:

```
/ralph:import docs/design notes.md
```

The agent queues the files, then works through them one at a time. It adds to the documents ralph already has or creates
new ones, and asks you before changing anything that contradicts them. A list of work items becomes its own initiative
with milestones and tasks. Run `/ralph:import` without arguments to carry on with what is left in the queue.

After importing, ralph's documents are what counts. Your files are not changed, and later edits to them reach ralph only
if you import them again.

### The queue

To queue files without starting on them, in a shell:

```sh
ralph import --dir docs/design --file notes.md
```

Each file must be inside the project and be UTF-8 text, no bigger than
[`import.max_file_bytes`](../configuration/receive-import-and-init.md#import). Symlinks are skipped. A directory
contributes the files that git does not ignore. ralph reports what it skipped and why.

The queue keeps a copy of each file as it was when queued, and each record has a state:

| State | Meaning |
|---|---|
| `pending` | Waiting to be integrated. |
| `deferred` | Partly done: a contradiction is still open. |
| `done` | Integrated. |
| `skipped` | Nothing in it was worth importing. |

Only the agent integrates and resolves records, so ask it what is in the queue. Queueing a file again does nothing when
it has not changed. A changed file goes back to `pending`.

### Import a file as it is

To make each file one document, with no merging and no agent:

```sh
ralph import --as-new --file notes.md --kind reference
ralph import --as-new --dir docs/design --initiative <initiative ID>
```

The documents are `reference` and project-wide unless you say otherwise, and take their title from the file's first
top-level heading, or else its name. A file already imported is left alone if unchanged, and refused if it has changed,
with exit code `3`. Use `/ralph:import` to merge the changes, or `--again` to create another document.
