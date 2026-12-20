# Parity audit

Compares the proof of concept (PoC) with the new build and records every difference, as decided in 'Parity audit conventions' (D-54). The audit covers the CLI commands and flags ([cli.md](cli.md)), the JSON output shapes ([json.md](json.md)), the MCP tools, prompts and harness integration ([mcp.md](mcp.md)), and the configuration keys, defaults, validation rules, environment variables and layers ([config.md](config.md), with the renamed keys in [config-map.json](config-map.json)).

## Versions compared

| Build | Version | Commit |
| --- | --- | --- |
| Proof of concept (`ralph` on PATH) | `ralph v0.8.0 (b65838a9e9fc)` | `b65838a9e9fc310a23353c99fd6beeca73f7e74d` (`git -C ~/projects/ralph-cli rev-parse HEAD`) |
| New build (`ralph-next`) | `ralph-next dev (5f99d05e7b5d)` | `5f99d05e7b5debd811af3d6284d572562973de19` |

## Rerun

From the repository root, with the PoC installed as `ralph` on PATH:

```sh
T=$(mktemp -d)
ralph version
go build -o "$T/ralph-next" ./cmd/ralph-next
"$T/ralph-next" version
git rev-parse HEAD
git -C ~/projects/ralph-cli rev-parse HEAD
go run ./tools/parity cli --binary "$(command -v ralph)" --out "$T/poc.json"
go run ./tools/parity cli --binary "$T/ralph-next" --out "$T/new.json"
go run ./tools/parity diff --poc "$T/poc.json" --new "$T/new.json"
go run ./tools/parity diff --check docs/parity-audit/cli.md --poc "$T/poc.json" --new "$T/new.json"
```

The configuration inventories, their diff and the check are in the 'Method' section of [config.md](config.md).

The `diff` without `--check` prints the table that cli.md records with its Status and Reference columns filled.

## Summary

To be filled by the last audit task.
