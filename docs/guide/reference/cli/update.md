---
title: ralph update
order: 28
---

<!-- Generated from the command tree; do not edit. Rewrite with: go test ./internal/cli -run Reference -update -->

# ralph update

The [global flags](README.md#global-flags) apply here too.

Update ralph to the latest release

```text
ralph update [flags]
```

| Flag | Shorthand | Type | Default | Description |
|---|---|---|---|---|
| `--check` |  | bool | `false` | report the latest version without installing |
| `--force` |  | bool | `false` | reinstall the same version, or replace a non-release build |
| `--pre` |  | bool | `false` | consider pre-releases when picking the newest release |
| `--version` |  | string |  | install this release tag, a downgrade or pre-release included |
