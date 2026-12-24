---
title: ralph index
order: 7
---

<!-- Generated from the command tree; do not edit. Rewrite with: go test ./internal/cli -run Reference -update -->

# ralph index

The [global flags](README.md#global-flags) apply here too.

Embed every chunk that is not embedded yet

```text
ralph index [flags]
```

Embed the chunks written while the embedding provider was down, or after the model changed. With --rebuild, first rewrite every chunk from the current text.

A connected clone refuses it: the server does this work.

| Flag | Shorthand | Type | Default | Description |
|---|---|---|---|---|
| `--no-progress` |  | bool | `false` | do not show progress on standard error |
| `--rebuild` |  | bool | `false` | rewrite every chunk before embedding |
