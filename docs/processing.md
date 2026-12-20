# Processing queued work

Writes queue work instead of doing it: text to embed for search, and (as consumers are added) events to deliver.
The processor does that work, retrying failures with backoff and never dropping them.

## `ralph process`

| Command | Behaviour |
| --- | --- |
| `ralph process` | Runs every `processor.interval` until interrupted (exit code 130). Prints `processed: 2 embedded, 0 delivered, 0 failed` for each pass that did anything. |
| `ralph process --once` | Makes one pass, prints the same line (zeros included) and returns. |
| `--retry-now` | Either mode: ignores the wait before retrying failed items. In the background mode it applies to the first pass only. |
| `--json` | One JSON object per printed pass: `embedded`, `dispatched`, `delivered`, `failed`. |

A failed item stays queued and does not fail the command; a store error does.

`ralph process status` prints how many deliveries and index items are queued and failed, then a line for each failed
item (newest first, up to 20) with its attempts, next try and error; a next try still ahead is marked `waiting`. With
`--json` it prints `queued_deliveries`, `failed_deliveries`, `queued_index`, `failed_index` and `failed`. It exits 0
even when items failed. An auto pass that fails items also warns on standard error and points to this command.

## Auto mode

Before every command that opens the project, except `process` and `mcp`, ralph makes one pass bounded by
`processor.auto_timeout`. A failure or the timeout is a warning on standard error and the command still runs; whatever
the pass did not finish stays queued.

## Settings

| Key | Default | Environment variable | Meaning |
| --- | --- | --- | --- |
| `processor.interval` | `5s` | `RALPH_PROCESSOR__INTERVAL` | Wait between passes in the background mode; must be positive. |
| `processor.auto` | `true` | `RALPH_PROCESSOR__AUTO` | Make a pass before commands; `false` turns auto mode off. |
| `processor.auto_timeout` | `5s` | `RALPH_PROCESSOR__AUTO_TIMEOUT` | Longest an auto pass may take; must be positive. |

With `embeddings.provider` set to `none` nothing is queued for embedding, and passes run without an indexer.
