---
title: ralph mcp
order: 11
---

<!-- Generated from the command tree; do not edit. Rewrite with: go test ./internal/cli -run Reference -update -->

# ralph mcp

The [global flags](README.md#global-flags) apply here too.

Serve the project's store to an agent harness over MCP (stdio)

```text
ralph mcp [flags]
```

Runs an MCP server on stdin/stdout for the project in the current directory.
Agent harnesses launch it themselves; `ralph init` registers it with Claude Code.
In a connected clone it works on the server's project. When the server is not approved on this machine
or the API key is missing, it still starts and every tool call reports why. In a loop's session it does not
start unless the server answers, so that the loop counts no failure against the task.
Logs go to stderr because stdout carries the protocol.
