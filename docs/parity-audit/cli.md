# CLI comparison

The command tree of the proof of concept and of the new build, compared by `tools/parity`: every command path, flag (name, shorthand, type, default, scope), argument usage and the exit codes stated in the long help. The wording of human-readable output is not compared. Names that differ on purpose (the binary name, the project directory name) are normalised and never appear. See [README.md](README.md) for the versions compared and how to rerun.

| Build | Version | Commit |
| --- | --- | --- |
| Proof of concept (`ralph` on PATH) | `ralph v0.8.0 (b65838a9e9fc)` | `b65838a9e9fc310a23353c99fd6beeca73f7e74d` (~/projects/ralph-cli) |
| New build (`ralph-next`) | `ralph-next dev (01b879c87ae2)` | `01b879c87ae240267f592f992a00218728a41550` |

Statuses follow the decision 'Parity audit conventions' (D-54): planned (a milestone or task in the store covers it), renamed (a decision makes the difference deliberate), dropped (a decision excludes it), added (only in the new build, or a wording difference with the same behaviour) and gap (nothing covers it). Rows with no difference are not listed.

## Differences

| Key | Kind | PoC | New | Status | Reference |
| --- | --- | --- | --- | --- | --- |
| `cli:cards` | only-poc | Work with task manager cards |  | planned | M-23 |
| `cli:cards id` | only-poc | Shows the store identifier and where it comes from. |  | planned | M-24 |
| `cli:cards reconcile` | only-poc | Finds open Jira cards carrying all of the configured labels whose ralph resource |  | planned | M-24 |
| `cli:cards sync` | only-poc | Creates task manager cards (for example Jira issues) for work that has none and |  | planned | M-24 |
| `cli:doc create --body-file` | only-new |  | --body-file string | added | |
| `cli:doc create --file` | only-poc | --file string |  | renamed | D-59 |
| `cli:doc create --title` | only-poc | --title string |  | renamed | D-59 |
| `cli:doc create args` | changed |  | <title> | renamed | D-59 |
| `cli:doc delete --force` | only-new |  | --force bool | added | |
| `cli:doc update --body-file` | only-new |  | --body-file string | added | |
| `cli:doc update --file` | only-poc | --file string |  | renamed | D-59 |
| `cli:index --no-progress` | only-new |  | --no-progress bool | added | |
| `cli:init --ralph-command type` | changed | ralph mcp | string | added | |
| `cli:initiative create --parent-card` | only-poc | --parent-card string |  | planned | M-24 |
| `cli:initiative create --sprint` | only-poc | --sprint string |  | planned | M-24 |
| `cli:initiative create --title` | only-poc | --title string |  | renamed | D-59 |
| `cli:initiative create args` | changed |  | <title> | renamed | D-59 |
| `cli:initiative show --interval` | only-new |  | --interval duration (default 1s) | added | |
| `cli:initiative show --until-done` | only-new |  | --until-done bool | added | |
| `cli:initiative show --watch` | only-new |  | -w, --watch bool | added | |
| `cli:initiative show exit-codes` | changed |  | Exit codes: 0 the item finished with --until-done, or the output was closed 3 the item is stuck and needs a person (with --until-done) 130 interrupted 1 any other error, including an item that no longer exists | added | |
| `cli:initiative update --parent-card` | only-poc | --parent-card string |  | planned | M-24 |
| `cli:initiative update --sprint` | only-poc | --sprint string |  | planned | M-24 |
| `cli:initiative watch` | only-poc | Watch an initiative and its progress live. |  | renamed | D-55 |
| `cli:loop --merge` | changed | --merge bool | --merge bool | renamed | D-106 |
| `cli:loop exit-codes` | changed | Exit codes: 0 when the milestone is done, 3 when tasks need a person (BLOCKED, PROPOSED, or the iteration limit), 1 on errors. An interrupted run leaves its task IN_PROGRESS; rerun to resume it. Progress goes to stderr and full transcripts to .ralph/runs/. | Exit codes: 0 when the milestone is done, 3 when a person is needed (BLOCKED or PROPOSED tasks, the iteration limit, an unmerged dependency or a stale base), 1 on errors, 130 when interrupted. An interrupted run leaves its task IN_PROGRESS; rerun to resume it. Progress goes to stderr and full transcripts to .ralph-next/runs/. | added | |
| `cli:migrate` | only-new |  | Migrate a plan from another version | added | |
| `cli:migrate poc` | only-new |  | Copy the proof of concept's plan into this project, keeping its display IDs, statuses, times, notes, | added | |
| `cli:migrate verify` | only-new |  | Compare the proof of concept's plan with this project, field by field, and print the differences. It | added | |
| `cli:milestone create --initiative` | only-poc | --initiative string |  | renamed | D-59 |
| `cli:milestone create --title` | only-poc | --title string |  | renamed | D-59 |
| `cli:milestone create args` | changed |  | <initiative> <title> | renamed | D-59 |
| `cli:milestone show --interval` | only-new |  | --interval duration (default 1s) | added | |
| `cli:milestone show --until-done` | only-new |  | --until-done bool | added | |
| `cli:milestone show --watch` | only-new |  | -w, --watch bool | added | |
| `cli:milestone show exit-codes` | changed |  | Exit codes: 0 the item finished with --until-done, or the output was closed 3 the item is stuck and needs a person (with --until-done) 130 interrupted 1 any other error, including an item that no longer exists | added | |
| `cli:milestone watch` | only-poc | Watch a milestone and its tasks live. |  | renamed | D-55 |
| `cli:note delete --force` | only-new |  | --force bool | added | |
| `cli:pr create args` | changed |  | --milestone M-n | added | |
| `cli:pr unlink args` | changed |  | --milestone M-n | added | |
| `cli:project` | only-new |  | Show the project and manage its repositories | added | |
| `cli:project repo` | only-new |  | Manage the project's repositories | added | |
| `cli:project repo add` | only-new |  | Add a repository | added | |
| `cli:project repo list` | only-new |  | List the project's repositories | added | |
| `cli:project repo primary` | only-new |  | Make a repository the primary one | added | |
| `cli:project repo remove` | only-new |  | Remove a repository | added | |
| `cli:project repo update` | only-new |  | Update a repository | added | |
| `cli:project show` | only-new |  | Show the project and its repositories | added | |
| `cli:task create --milestone` | only-poc | --milestone string |  | renamed | D-59 |
| `cli:task create --title` | only-poc | --title string |  | renamed | D-59 |
| `cli:task create args` | changed |  | <milestone> <title> | renamed | D-59 |
| `cli:task next --milestone` | only-poc | --milestone string |  | renamed | D-59 |
| `cli:task next args` | changed |  | <milestone> | renamed | D-59 |
| `cli:task show --interval` | only-new |  | --interval duration (default 1s) | added | |
| `cli:task show --until-done` | only-new |  | --until-done bool | added | |
| `cli:task show --watch` | only-new |  | -w, --watch bool | added | |
| `cli:task show exit-codes` | changed |  | Exit codes: 0 the item finished with --until-done, or the output was closed 3 the item is stuck and needs a person (with --until-done) 130 interrupted 1 any other error, including an item that no longer exists | added | |
| `cli:task watch` | only-poc | Watch a task and its notes live. |  | renamed | D-55 |

## Notes

- `cards`: the events initiative moved Jira card sync to its milestones (D-35, D-39); `cards` itself is covered by M-23 and card sync, reconcile, store identifier, parent card and sprint by M-24.
- `watch` commands became `--watch` flags on the show, list and status commands (D-55); the new `show` commands also take `--interval` and `--until-done`, with their own exit codes, which the proof of concept lacks.
- `loop --merge`: the new build has it, but merges into an initiative branch rather than the base branch (D-106).
- `loop exit-codes`: the new build states a superset of the proof of concept's codes (an unmerged dependency or a stale base also exit 3, and 130 on interrupt).
- `create` and `next` arguments: the new build takes the title, milestone and initiative positionally where the proof of concept took `--title`, `--milestone` and `--initiative` flags, and `doc create`/`doc update` take `--body-file` where the proof of concept took `--file`. These are deliberate (D-59).
- `pr create args`, `pr unlink args` and `init --ralph-command type` differ only in usage or help text; the flags themselves match.
- `import`, `index`, `search`, `sync`, `update` and `mcp` exist in both builds with the same flags, and so do `pr` and `loop` apart from the rows above.
