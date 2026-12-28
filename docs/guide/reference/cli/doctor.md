---
title: ralph doctor
order: 6
---

<!-- Generated from the command tree; do not edit. Rewrite with: go test ./internal/cli -run Reference -update -->

# ralph doctor

The [global flags](README.md#global-flags) apply here too.

Check this checkout and say how to fix what is wrong

```text
ralph doctor [flags]
```

Checks that there is a project directory and that its configuration loads. It
checks git: that its version is recent enough, that the project is in a work
tree, that it knows who commits and that the base branch is ready for the loop,
judged by what was last fetched. It checks the database: that it is usable, its
schema matches this build, it holds this checkout's project and it is the one
the checkout last used. It checks that the loop can run: that the harness binary
and the command of the MCP server in .mcp.json are found, that the integration
files are current and that .gitignore has ralph's lines. Files listed in
init.ignore are not reported as stale, customized or lacking lines. It checks
the configured services: that the environment variables named for pull
requests, the issue tracker, the task manager and webhook secrets are set,
without showing their values, that Ollama answers and has the embedding model,
and that Vertex AI credentials give a token, without embedding anything. It
checks what is queued: that no delivery or index item has failed and, with
processor.auto false, that no event waits to be dispatched. It runs no
processing pass of its own.

With remote.url set, the server holds the plan, and the database checks are
skipped. The server is checked instead, with GET requests only: that the server
is approved on this machine and the API key is set, that the server answers and
takes the key, that remote.repository is the project's repository of the work
tree's git remote, and that no result waits to be reported. The base branch is
the one the server holds for that repository. Of the services only the pull
request one is checked, and of the queues only the failed webhook deliveries,
the rest being the server's.

Every check is listed with its status (ok, warning, failure or skipped), and
each problem with how to fix it. A check whose prerequisite failed is skipped.
It changes nothing.

Exit status:

```text
0  no check failed; warnings alone do not fail
1  the checks could not be run or the report could not be written
3  a check failed
```
