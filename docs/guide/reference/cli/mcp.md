---
title: ralph mcp
order: 10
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
Logs go to stderr because stdout carries the protocol.
