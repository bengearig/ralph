# MCP and harness integration comparison

The MCP server and the files the harness integration installs, compared by `tools/parity`: every tool and prompt name, each tool's annotations, input schema and output schema, and the files, server registration, permission rule and CLAUDE.md markers that `init` installs. The wording of tool descriptions, prompts and command files is not compared. Names that differ on purpose (the binary name, the MCP server name, the command namespace, the project directory name) are normalised and never appear. See [README.md](README.md) for the other audit documents.

| Build | Version | Commit |
| --- | --- | --- |
| Proof of concept (`ralph` on PATH) | `ralph v0.8.0 (b65838a9e9fc)` | `b65838a9e9fc310a23353c99fd6beeca73f7e74d` (~/projects/ralph-cli) |
| New build (`ralph-next`) | `ralph-next dev (01b879c87ae2)` | `01b879c87ae240267f592f992a00218728a41550` |

## Method

Each binary runs `init` in its own temporary directory that is a git repository with one commit. `parity mcp` starts the binary's `mcp` command in that directory and lists its tools (with annotations and input and output schemas), prompts and resources over stdio. `parity install` runs `init` in a fresh temporary project and lists the files it created, the workflow files, the MCP server registration, the permission rule and the CLAUDE.md markers. `parity diff` compares the four inventories.

Statuses follow the decision 'Parity audit conventions' (D-54): planned (a milestone or task in the store covers it), renamed (a decision makes the difference deliberate), dropped (a decision excludes it), added (only in the new build, or a schema difference with the same behaviour) and gap (nothing covers it). Rows with no difference are not listed.

## Rerun

From the repository root, with the PoC installed as `ralph` on PATH:

```sh
T=$(mktemp -d)
ralph version
go build -o "$T/ralph-next" ./cmd/ralph-next
"$T/ralph-next" version
git rev-parse HEAD
git -C ~/projects/ralph-cli rev-parse HEAD
mkdir "$T/poc" "$T/new"
for d in poc new; do (cd "$T/$d" && git init -q && git commit -q --allow-empty -m init); done
(cd "$T/poc" && ralph init)
(cd "$T/new" && "$T/ralph-next" init)
go run ./tools/parity mcp --binary "$(command -v ralph)" --project-dir "$T/poc" --out "$T/poc-mcp.json"
go run ./tools/parity mcp --binary "$T/ralph-next" --project-dir "$T/new" --out "$T/new-mcp.json"
go run ./tools/parity install --binary "$(command -v ralph)" --out "$T/poc-install.json"
go run ./tools/parity install --binary "$T/ralph-next" --out "$T/new-install.json"
go run ./tools/parity diff --poc-mcp "$T/poc-mcp.json" --new-mcp "$T/new-mcp.json" --poc-install "$T/poc-install.json" --new-install "$T/new-install.json"
go run ./tools/parity diff --check docs/parity-audit/mcp.md --poc-mcp "$T/poc-mcp.json" --new-mcp "$T/new-mcp.json" --poc-install "$T/poc-install.json" --new-install "$T/new-install.json"
```

## Findings

- **Tools.** Both builds have the tools of the planning, knowledge, import, drift and search groups under the same names with the same annotations and input schemas, except for the rows below. `import_get`, `import_list`, `import_queue`, `import_resolve`, `task_import`, `search`, `milestone_drift` and `milestone_reconcile` exist in the new build (D-48 left them to later milestones, which have since added them) and have no row: their annotations and schemas are the same. `search` adds an output field `pending`, the number of chunks not yet embedded. `project_get` is new (D-48).
- **Cards.** `cards_sync` and the `card`, `card_warning`, `card_conflict` and `cards` output fields exist only because of the task manager. They are covered by the Jira card milestones in the events initiative (M-23 for creating and updating cards, M-24 for syncing, parent card and sprint); the parent card and sprint inputs and outputs belong to M-24, as in cli.md.
- **Deliberate differences.** `initiative_create` accepts `depends_on` in the PoC but its handler never passes it on, and the new build has no initiative dependency (D-59). `milestone_get` returns `waiting_on` in both builds. The PoC's `init` leaves a database backup (`ralph.db.pre-3-<timestamp>.bak`) that the new build does not write on a fresh database, and writes only before applying a pending migration to a database that holds data. No decision covers the `init` difference, so its row keeps the status gap.
- **Prompts.** Both builds serve the prompts `articulate`, `import`, `receive`, `reconcile`, `search` and `status` with the same arguments. Neither serves resources.
- **Installed files.** Both builds install the six command files, the settings permission rule, `.mcp.json`, the configuration file, the database, the `.gitignore` entries and the marked CLAUDE.md section under their own names. The only difference is the backup file above.

## Tools the workflows call

The tools named by the PoC's workflow templates (`internal/workflow/workflows/*.md.tmpl` in ~/projects/ralph-cli, which render the installed command files and the MCP prompts), the workflows that call them, and the fields they pass or read. Present: the new build has a tool of the same name and every field the workflow passes or reads. Differs: the new build has the tool but a field differs (the row is in the table). Missing: no tool of that name.

| Tool | Workflows | Fields passed or read | New build |
| --- | --- | --- | --- |
| doc_create | import, receive | | present |
| doc_get | articulate, import, search | | present |
| doc_list | articulate, import, receive | `project_only`, `include_archived` | present |
| doc_update | import | | present |
| import_get | import | | present |
| import_list | import | | present |
| import_queue | import | | present |
| import_resolve | import | | present |
| initiative_create | import, receive | `parent_card`, `sprint`, reads `confirm_outline` | differs (`parent_card` and `sprint` inputs: planned M-24) |
| initiative_get | articulate, import, receive, search | | differs (output `card`, `card_warning`, `parent_card`, `sprint`; the workflows read none of them) |
| initiative_update | receive | `parent_card`, `sprint` | differs (`parent_card` and `sprint` inputs: planned M-24) |
| milestone_create | import, receive | `depends_on` | present |
| milestone_delete | receive | | present |
| milestone_drift | reconcile | | present |
| milestone_get | articulate, import, reconcile, search | | differs (output `card`, `card_warning`: planned M-23; the workflows read none of them) |
| milestone_list | receive | | present |
| milestone_reconcile | reconcile | | present |
| milestone_update | articulate, receive | `depends_on` | differs (output `card`, `card_warning`: planned M-23) |
| search | articulate, import, receive, search | `kinds`, `initiative_id`, `include_archived` | present |
| status | articulate, import, receive, reconcile, status | `initiative_id`, `include_archived` | present |
| task_add_note | articulate | | differs (output `card`, `card_conflict`, `card_warning`: planned M-23) |
| task_create | articulate, receive | | differs (output `card`, `card_conflict`, `card_warning`: planned M-23) |
| task_delete | articulate, receive | | differs (output `cards`: planned M-23) |
| task_get | articulate, receive, search, status | | differs (output `card`, `card_conflict`, `card_warning`: planned M-23) |
| task_import | import | | differs (output `card`, `card_conflict`, `card_warning`: planned M-23) |
| task_list | import, receive, status | | present |
| task_set_status | articulate, receive | | differs (output `card`, `card_conflict`, `card_warning`: planned M-23) |
| task_update | articulate, receive | | differs (output `card`, `card_conflict`, `card_warning`: planned M-23) |

The only mismatches in what the workflows pass are the `parent_card` and `sprint` inputs of `initiative_create` and `initiative_update`, which the cards milestone adds. No workflow tool is missing.

## Differences

| Key | Kind | PoC | New | Status | Reference |
| --- | --- | --- | --- | --- | --- |
| `init:.ralph/ralph.db.pre-3-<timestamp>.bak` | only-poc |  |  | renamed | D-59 |
| `mcp:tool cards_sync` | only-poc | Sync cards |  | planned | M-24 |
| `mcp:tool doc_delete output cards` | only-poc | array, null of object |  | planned | M-23 |
| `mcp:tool initiative_archive output card` | only-poc | null, object |  | planned | M-23 |
| `mcp:tool initiative_archive output card_warning` | only-poc | string |  | planned | M-23 |
| `mcp:tool initiative_archive output parent_card` | only-poc | string |  | planned | M-24 |
| `mcp:tool initiative_archive output sprint` | only-poc | string |  | planned | M-24 |
| `mcp:tool initiative_create input depends_on` | only-poc | array, null of string |  | dropped | D-59 |
| `mcp:tool initiative_create input parent_card` | only-poc | string |  | planned | M-24 |
| `mcp:tool initiative_create input sprint` | only-poc | string |  | planned | M-24 |
| `mcp:tool initiative_create output card` | only-poc | null, object |  | planned | M-23 |
| `mcp:tool initiative_create output card_warning` | only-poc | string |  | planned | M-23 |
| `mcp:tool initiative_create output parent_card` | only-poc | string |  | planned | M-24 |
| `mcp:tool initiative_create output sprint` | only-poc | string |  | planned | M-24 |
| `mcp:tool initiative_delete output cards` | only-poc | array, null of object |  | planned | M-23 |
| `mcp:tool initiative_get output card` | only-poc | null, object |  | planned | M-23 |
| `mcp:tool initiative_get output card_warning` | only-poc | string |  | planned | M-23 |
| `mcp:tool initiative_get output parent_card` | only-poc | string |  | planned | M-24 |
| `mcp:tool initiative_get output sprint` | only-poc | string |  | planned | M-24 |
| `mcp:tool initiative_unarchive output card` | only-poc | null, object |  | planned | M-23 |
| `mcp:tool initiative_unarchive output card_warning` | only-poc | string |  | planned | M-23 |
| `mcp:tool initiative_unarchive output parent_card` | only-poc | string |  | planned | M-24 |
| `mcp:tool initiative_unarchive output sprint` | only-poc | string |  | planned | M-24 |
| `mcp:tool initiative_update input parent_card` | only-poc | null, string |  | planned | M-24 |
| `mcp:tool initiative_update input sprint` | only-poc | null, string |  | planned | M-24 |
| `mcp:tool initiative_update output card` | only-poc | null, object |  | planned | M-23 |
| `mcp:tool initiative_update output card_warning` | only-poc | string |  | planned | M-23 |
| `mcp:tool initiative_update output parent_card` | only-poc | string |  | planned | M-24 |
| `mcp:tool initiative_update output sprint` | only-poc | string |  | planned | M-24 |
| `mcp:tool milestone_create output card` | only-poc | null, object |  | planned | M-23 |
| `mcp:tool milestone_create output card_warning` | only-poc | string |  | planned | M-23 |
| `mcp:tool milestone_delete output cards` | only-poc | array, null of object |  | planned | M-23 |
| `mcp:tool milestone_get output card` | only-poc | null, object |  | planned | M-23 |
| `mcp:tool milestone_get output card_warning` | only-poc | string |  | planned | M-23 |
| `mcp:tool milestone_update output card` | only-poc | null, object |  | planned | M-23 |
| `mcp:tool milestone_update output card_warning` | only-poc | string |  | planned | M-23 |
| `mcp:tool note_delete output cards` | only-poc | array, null of object |  | planned | M-23 |
| `mcp:tool project_get` | only-new |  | Get project | added |  |
| `mcp:tool search output pending` | only-new |  | integer (required) | added |  |
| `mcp:tool task_add_note output card` | only-poc | null, object |  | planned | M-23 |
| `mcp:tool task_add_note output card_conflict` | only-poc | null, object |  | planned | M-23 |
| `mcp:tool task_add_note output card_warning` | only-poc | string |  | planned | M-23 |
| `mcp:tool task_create output card` | only-poc | null, object |  | planned | M-23 |
| `mcp:tool task_create output card_conflict` | only-poc | null, object |  | planned | M-23 |
| `mcp:tool task_create output card_warning` | only-poc | string |  | planned | M-23 |
| `mcp:tool task_delete output cards` | only-poc | array, null of object |  | planned | M-23 |
| `mcp:tool task_get output card` | only-poc | null, object |  | planned | M-23 |
| `mcp:tool task_get output card_conflict` | only-poc | null, object |  | planned | M-23 |
| `mcp:tool task_get output card_warning` | only-poc | string |  | planned | M-23 |
| `mcp:tool task_import output card` | only-poc | null, object |  | planned | M-23 |
| `mcp:tool task_import output card_conflict` | only-poc | null, object |  | planned | M-23 |
| `mcp:tool task_import output card_warning` | only-poc | string |  | planned | M-23 |
| `mcp:tool task_next output task required` | changed | false | true | added |  |
| `mcp:tool task_set_status output card` | only-poc | null, object |  | planned | M-23 |
| `mcp:tool task_set_status output card_conflict` | only-poc | null, object |  | planned | M-23 |
| `mcp:tool task_set_status output card_warning` | only-poc | string |  | planned | M-23 |
| `mcp:tool task_update output card` | only-poc | null, object |  | planned | M-23 |
| `mcp:tool task_update output card_conflict` | only-poc | null, object |  | planned | M-23 |
| `mcp:tool task_update output card_warning` | only-poc | string |  | planned | M-23 |
