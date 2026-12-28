---
title: Command line
order: 1
---

<!-- Generated from the command tree; do not edit. Rewrite with: go test ./internal/cli -run Reference -update -->

# Command line

Every `ralph` command, with its usage and flags. Each command also prints this with `--help`.

## Commands

- [ralph cards](cards.md): Work with the cards that mirror the plan in the task manager
- [ralph config](config.md): Inspect how configuration is resolved
- [ralph connect](connect.md): Connect this clone to a project on a hosted ralph
- [ralph db](db.md): Administer a Postgres database
- [ralph doc](doc.md): Manage documents
- [ralph doctor](doctor.md): Check this checkout and say how to fix what is wrong
- [ralph import](import.md): Queue files and directories for import as documents
- [ralph index](index.md): Embed every chunk that is not embedded yet
- [ralph init](init.md): Set up ralph in a directory
- [ralph initiative](initiative.md): Manage initiatives
- [ralph loop](loop.md): Run the RALPH loop over a milestone's tasks or a one-off task
- [ralph mcp](mcp.md): Serve the project's store to an agent harness over MCP (stdio)
- [ralph migrate](migrate.md): Migrate a plan from another version
- [ralph milestone](milestone.md): Manage milestones
- [ralph note](note.md): Manage task notes
- [ralph plan](plan.md): Share the plan between clones as files
- [ralph pr](pr.md): Open pull requests for milestones, initiatives and one-off tasks
- [ralph process](process.md): Embed queued text and deliver recorded events
- [ralph project](project.md): Show the project and manage its repositories
- [ralph receive](receive.md): Create an initiative, or with --task a one-off, from an issue
- [ralph remote](remote.md): Administer a server over its API
- [ralph search](search.md): Search initiatives, milestones, tasks and documents
- [ralph serve](serve.md): Serve the HTTP API, and MCP at /projects/\<slug>/mcp
- [ralph server](server.md): Administer a server's database
- [ralph source](source.md): Check and accept differences in an initiative's source issue
- [ralph status](status.md): Summarize initiatives, milestones, and task progress
- [ralph sync](sync.md): Fast-forward the base branch to its remote
- [ralph task](task.md): Manage tasks
- [ralph update](update.md): Update ralph to the latest release
- [ralph version](version.md): Print the version
- [ralph webhook](webhook.md): Manage the webhooks that receive the project's events

## Global flags

Every command takes these.

| Flag | Shorthand | Type | Default | Description |
|---|---|---|---|---|
| `--config` |  | string |  | extra configuration file |
| `--json` |  | bool | `false` | write results as JSON |
| `--log-level` |  | string |  | log level: debug, info, warn, or error |
| `--project-dir` |  | string |  | project directory (default: the working directory) |
