# Configuration comparison

The effective configuration of the proof of concept and of the new build, compared by `tools/parity`: every key from `config show --json` with its default and type, then the validation rules, the environment variable mapping and the layers, which a machine cannot extract and which were read from source and verified by running both binaries. The wording of human-readable output is not compared. Names that differ on purpose (the binary name, the project directory name) are normalised and never appear. See [README.md](README.md) for how to rerun.

| Build | Version | Commit |
| --- | --- | --- |
| Proof of concept (`ralph` on PATH) | `ralph v0.8.0 (b65838a9e9fc)` | `b65838a9e9fc310a23353c99fd6beeca73f7e74d` (~/projects/ralph-cli) |
| New build (`ralph-next`) | `ralph-next dev (9713b1a6d52d) dirty` | `9713b1a6d52de048db8c3cc05822a819ecf9c993` plus the uncommitted `tools/parity` config mode (the binary is unaffected) |

Statuses follow the decision 'Parity audit conventions' (D-54): planned (a milestone or task in the store covers it), renamed (a decision makes the difference deliberate), dropped (a decision excludes it), added (only in the new build, or a wording difference with the same behaviour) and gap (nothing covers it). Rows with no difference are not listed.

## Method

Each binary ran `config show --json` in a freshly initialised git project (`init --no-harness`), with a minimal environment (`PATH` and an empty `HOME`, so no `RALPH_*` variable and no global file):

```sh
T=$(mktemp -d)
go build -o "$T/ralph-next" ./cmd/ralph-next
mkdir "$T/p" "$T/n"; git -C "$T/p" init -q; git -C "$T/n" init -q
ralph --project-dir "$T/p" init --no-harness
"$T/ralph-next" --project-dir "$T/n" init --no-harness
go run ./tools/parity config --binary "$(command -v ralph)" --project-dir "$T/p" --out "$T/poc-config.json"
go run ./tools/parity config --binary "$T/ralph-next" --project-dir "$T/n" --out "$T/new-config.json"
go run ./tools/parity diff --poc-config "$T/poc-config.json" --new-config "$T/new-config.json" --map docs/parity-audit/config-map.json
go run ./tools/parity diff --check docs/parity-audit/config.md --poc-config "$T/poc-config.json" --new-config "$T/new-config.json" --map docs/parity-audit/config-map.json
```

The inventory lists every leaf key with its type and default; an array is one key. The proof of concept prints Go field names (`Loop.MaxIterations`), so the tool turns them into the YAML names (`loop.max_iterations`) before comparing. Durations are nanoseconds in both. Values that depend on the machine or the project (`project.name`, `storage.path`, and any value holding the project or home path) are recorded without a value and never compared; `storage.path` is `.ralph/ralph.db` in the proof of concept and empty in the new build, whose database location is computed (see `config-validate:storage.path`). A changed type gives only the `type` row. The `--map` file `config-map.json` lists the keys that moved on purpose: `loop.branch_template`, `loop.commit_template` and `loop.commit_trailer` became `git.branch_template`, `git.commit_template` and `git.commit_trailer`, and `pr.remote` and `pr.stale_base` became `git.remote` and `git.stale_base` (D-50, D-52); with identical defaults they give no row. The keys that both builds have with the same default and type (log, project, storage, harness, receive, import, init, embeddings, search, `loop.max_iterations`, `loop.stall_threshold`, `loop.commit_per_task`, `loop.prompt_template`, `pr.draft`, `pr.timeout`, `pr.github.*` and `pr.bitbucket_cloud.*`) give no row.

## Keys and defaults

| Key | Kind | PoC | New | Status | Reference |
| --- | --- | --- | --- | --- | --- |
| `config:loop.commit_card_trailer` | only-poc | boolean false |  | planned | M-23 |
| `config:pr.base_branch` | only-poc | string "main" |  | dropped | D-52 |
| `config:pr.provider default` | changed | "bitbucket_cloud" | "" | renamed | D-52 |
| `config:steps.articulate.harness` | only-poc | string "" |  | gap | T-185 |
| `config:steps.articulate.model` | only-poc | string "" |  | gap | T-185 |
| `config:steps.pr.harness` | only-poc | string "" |  | gap | T-185 |
| `config:steps.pr.model` | only-poc | string "" |  | gap | T-185 |
| `config:steps.receive.harness` | only-poc | string "" |  | gap | T-185 |
| `config:steps.receive.model` | only-poc | string "" |  | gap | T-185 |
| `config:task_manager.card_kinds` | only-poc | array [ "initiative", "milestone" ] |  | planned | M-23 |
| `config:task_manager.jira.assign_on_start` | only-poc | boolean false |  | planned | M-24 |
| `config:task_manager.jira.base_url` | only-poc | string "" |  | planned | M-23 |
| `config:task_manager.jira.canceled_status` | only-poc | string "" |  | planned | M-23 |
| `config:task_manager.jira.email_env` | only-poc | string "RALPH_JIRA_EMAIL" |  | planned | M-23 |
| `config:task_manager.jira.issue_types.initiative` | only-poc | string "Epic" |  | planned | M-23 |
| `config:task_manager.jira.issue_types.milestone` | only-poc | string "Task" |  | planned | M-23 |
| `config:task_manager.jira.issue_types.task` | only-poc | string "Sub-task" |  | planned | M-23 |
| `config:task_manager.jira.labels` | only-poc | array [] |  | planned | M-23 |
| `config:task_manager.jira.original_estimate.initiative` | only-poc | string "" |  | planned | M-23 |
| `config:task_manager.jira.original_estimate.milestone` | only-poc | string "" |  | planned | M-23 |
| `config:task_manager.jira.original_estimate.task` | only-poc | string "" |  | planned | M-23 |
| `config:task_manager.jira.project_key` | only-poc | string "" |  | planned | M-23 |
| `config:task_manager.jira.sprint.board` | only-poc | number 0 |  | planned | M-24 |
| `config:task_manager.jira.sprint.when` | only-poc | string "created" |  | planned | M-24 |
| `config:task_manager.jira.status_map.done` | only-poc | array [ "Done" ] |  | planned | M-23 |
| `config:task_manager.jira.status_map.in_progress` | only-poc | array [ "In Progress" ] |  | planned | M-23 |
| `config:task_manager.jira.status_map.todo` | only-poc | array [ "To Do" ] |  | planned | M-23 |
| `config:task_manager.jira.token_env` | only-poc | string "RALPH_JIRA_TOKEN" |  | planned | M-23 |
| `config:task_manager.provider` | only-poc | string "none" |  | planned | M-23 |
| `config:task_manager.store_id` | only-poc | string "" |  | planned | M-24 |
| `config:task_manager.timeout` | only-poc | number 10000000000 |  | planned | M-23 |
| `config:ui.progress` | only-poc | string "auto" |  | planned | T-82 |

## Validation rules

Read from `internal/config/config.go` (`Validate` and `PRConfig.validate`) in the new build and from `internal/config/config.go` (`Validate`, `validateCardKinds`) in `~/projects/ralph-cli`. One row for each key whose rules differ; the rules of every other key are the same (`log.level`, `log.format`, `embeddings.provider`, `embeddings.timeout`, `embeddings.chunk.overlap_chars`, the Ollama URL and model, `search.limit`, `harness.claude_code.binary`, `harness.claude_code.max_budget_usd`, `import.max_file_bytes`, `init.update`, `init.ignore`, `loop.max_iterations`, the two templates, `pr.timeout` and the token and email variable names). Both builds decode strictly with weak typing, so a value of the wrong type is an error before validation, and both report every validation problem at once.

| Key | Kind | PoC | New | Status | Reference |
| --- | --- | --- | --- | --- | --- |
| `config-validate:embeddings.chunk.max_chars` | changed | at least 1 | at least 100 | added |  |
| `config-validate:loop.stall_threshold` | changed | at least 1 | at least 0; 0 turns the stall check off | added |  |
| `config-validate:storage.path` | changed | must not be blank | may be empty; the database is then `<project>/.ralph/ralph.db` | added |  |
| `config-validate:harness.default` | changed | one of the registered harnesses (`claude_code`) | must not be blank; an unknown name fails only when a step is resolved | gap | T-186 |
| `config-validate:steps.loop.harness` | changed | when set, one of the registered harnesses, checked at load | not checked at load; an unknown name fails when the step is resolved | gap | T-186 |
| `config-validate:pr.provider` | changed | always one of `bitbucket_cloud`, `github` | empty is accepted; an empty or unknown value is an error when a pull request is opened | renamed | D-52 |
| `config-validate:pr.github.owner` | changed | required when the provider is `github` | `owner` and `repo` both set or both empty; empty falls back to the remote URL | renamed | D-52 |
| `config-validate:pr.github.repo` | changed | required when the provider is `github` | `owner` and `repo` both set or both empty; empty falls back to the remote URL | renamed | D-52 |
| `config-validate:pr.bitbucket_cloud.auth` | changed | one of `basic`, `bearer`, checked only when the provider is `bitbucket_cloud` | checked always | renamed | D-52 |
| `config-validate:pr.bitbucket_cloud.workspace` | changed | no rule | `workspace` and `repo_slug` both set or both empty; empty falls back to the remote URL | renamed | D-52 |
| `config-validate:pr.bitbucket_cloud.repo_slug` | changed | no rule | `workspace` and `repo_slug` both set or both empty; empty falls back to the remote URL | renamed | D-52 |
| `config-validate:pr.base_branch` | only-poc | must not be blank |  | dropped | D-52 |
| `config-validate:pr.remote` | changed | must not be blank (as `pr.remote`) | must not be blank and contain no whitespace (as `git.remote`) | renamed | D-52 |
| `config-validate:ui.progress` | only-poc | one of `auto`, `never` |  | planned | T-82 |
| `config-validate:task_manager.provider` | only-poc | one of `none`, `jira` |  | planned | M-23 |
| `config-validate:task_manager.timeout` | only-poc | must be positive |  | planned | M-23 |
| `config-validate:task_manager.card_kinds` | only-poc | each of `initiative`, `milestone`, `task`, no repeats, a kind needs its parent kind |  | planned | M-23 |
| `config-validate:task_manager.store_id` | only-poc | 2 to 6 lowercase letters or digits (or empty) |  | planned | M-24 |
| `config-validate:task_manager.jira.base_url` | only-poc | an http(s) URL, when the provider is `jira` |  | planned | M-23 |
| `config-validate:task_manager.jira.project_key` | only-poc | must not be empty, when the provider is `jira` |  | planned | M-23 |
| `config-validate:task_manager.jira.email_env` | only-poc | must name an environment variable, when the provider is `jira` |  | planned | M-23 |
| `config-validate:task_manager.jira.token_env` | only-poc | must name an environment variable, when the provider is `jira` |  | planned | M-23 |
| `config-validate:task_manager.jira.issue_types.initiative` | only-poc | must not be empty, when the provider is `jira` |  | planned | M-23 |
| `config-validate:task_manager.jira.issue_types.milestone` | only-poc | must not be empty, when the provider is `jira` |  | planned | M-23 |
| `config-validate:task_manager.jira.issue_types.task` | only-poc | must not be empty, when the provider is `jira` |  | planned | M-23 |
| `config-validate:task_manager.jira.original_estimate.initiative` | only-poc | empty or a Jira duration such as `5m` or `1d 4h` |  | planned | M-23 |
| `config-validate:task_manager.jira.original_estimate.milestone` | only-poc | empty or a Jira duration such as `5m` or `1d 4h` |  | planned | M-23 |
| `config-validate:task_manager.jira.original_estimate.task` | only-poc | empty or a Jira duration such as `5m` or `1d 4h` |  | planned | M-23 |
| `config-validate:task_manager.jira.sprint.board` | only-poc | must not be negative |  | planned | M-24 |
| `config-validate:task_manager.jira.sprint.when` | only-poc | one of `created`, `started` |  | planned | M-24 |
| `config-validate:task_manager.jira.labels` | only-poc | no empty label and no whitespace in a label |  | planned | M-23 |
| `config-validate:task_manager.jira.status_map` | only-poc | keys are task or milestone statuses (not `CANCELLED`); no blank status in a multi-step path |  | planned | M-23 |

## Environment variables

Read from `internal/config/load.go` in both code bases: a variable `RALPH_<KEY>` sets a key, with `__` standing for a dot and the name lowercased (`RALPH_LOOP__MAX_ITERATIONS` is `loop.max_iterations`). A `RALPH_*` variable that does not name a known key is dropped, so tokens named by `*_env` settings never enter the configuration. The new build has the same code apart from the renamed keys.

Experiment, run with `env -i HOME=<empty directory> PATH=$PATH` in each initialised project, then `config show --json` (the exact variables of the task, whose keys exist in both builds):

```sh
env -i HOME="$T/h" "PATH=$PATH" RALPH_LOOP__MAX_ITERATIONS=7 RALPH_PR__DRAFT=false \
  RALPH_BOGUS__KEY=1 RALPH_NOPE=x RALPH_PR__NOPE=1 ralph --project-dir "$T/p" config show --json
env -i HOME="$T/h" "PATH=$PATH" RALPH_LOOP__MAX_ITERATIONS=7 RALPH_PR__DRAFT=false \
  RALPH_BOGUS__KEY=1 RALPH_NOPE=x RALPH_PR__NOPE=1 "$T/ralph-next" --project-dir "$T/n" config show --json
```

- Proof of concept (`ralph v0.8.0 (b65838a9e9fc)`): exit 0; `loop.max_iterations` is 7 and `pr.draft` is false. The unknown variables (`RALPH_BOGUS__KEY`, `RALPH_NOPE`, `RALPH_PR__NOPE`) are ignored without a message.
- New build (`ralph-next dev (9713b1a6d52d)`): exit 0; `loop.max_iterations` is 7 and `pr.draft` is false. The unknown variables are ignored without a message.
- Both: a single-underscore name (`RALPH_LOOP_MAX_ITERATIONS=9`) is unknown and ignored; a lowercase name (`RALPH_loop__max_iterations=9`) works; a value of the wrong type (`RALPH_PR__DRAFT=maybe`) fails with the same decoding error (`'pr.draft' cannot parse value as 'bool'`); `config path` reports the environment layer present only when a known key is set.
- The renamed keys show as variables: with `RALPH_LOOP__BRANCH_TEMPLATE`, `RALPH_PR__REMOTE`, `RALPH_PR__STALE_BASE`, `RALPH_UI__PROGRESS`, `RALPH_STEPS__PR__HARNESS` and `RALPH_TASK_MANAGER__PROVIDER=jira` set, the new build ignored all of them (`git.branch_template` stayed at its default, `git.stale_base` at `refuse`, no `ui` and no `task_manager` section), and `RALPH_GIT__REMOTE=gr` set `git.remote`; the proof of concept read its own names (and failed validation on `RALPH_TASK_MANAGER__PROVIDER=jira` without a Jira URL and project key). Because an unknown variable is ignored, a stale variable under an old name changes nothing silently; the rows below record each name that stops working. The variable names that both builds read are not listed.

| Key | Kind | PoC | New | Status | Reference |
| --- | --- | --- | --- | --- | --- |
| `config-env:RALPH_LOOP__BRANCH_TEMPLATE` | only-poc | sets `loop.branch_template` | ignored; the setting is `git.branch_template`, so `RALPH_GIT__BRANCH_TEMPLATE` | renamed | D-50 |
| `config-env:RALPH_LOOP__COMMIT_TEMPLATE` | only-poc | sets `loop.commit_template` | ignored; use `RALPH_GIT__COMMIT_TEMPLATE` | renamed | D-50 |
| `config-env:RALPH_LOOP__COMMIT_TRAILER` | only-poc | sets `loop.commit_trailer` | ignored; use `RALPH_GIT__COMMIT_TRAILER` | renamed | D-50 |
| `config-env:RALPH_LOOP__COMMIT_CARD_TRAILER` | only-poc | sets `loop.commit_card_trailer` | ignored | planned | M-23 |
| `config-env:RALPH_PR__REMOTE` | only-poc | sets `pr.remote` | ignored; use `RALPH_GIT__REMOTE` | renamed | D-52 |
| `config-env:RALPH_PR__STALE_BASE` | only-poc | sets `pr.stale_base` | ignored; use `RALPH_GIT__STALE_BASE` | renamed | D-52 |
| `config-env:RALPH_PR__BASE_BRANCH` | only-poc | sets `pr.base_branch` | ignored; there is no base branch setting | dropped | D-52 |
| `config-env:RALPH_UI__PROGRESS` | only-poc | sets `ui.progress` | ignored | planned | T-82 |
| `config-env:RALPH_STEPS__RECEIVE__*` | only-poc | `RALPH_STEPS__RECEIVE__HARNESS` and `__MODEL` set the step override | ignored | gap | T-185 |
| `config-env:RALPH_STEPS__ARTICULATE__*` | only-poc | `RALPH_STEPS__ARTICULATE__HARNESS` and `__MODEL` set the step override | ignored | gap | T-185 |
| `config-env:RALPH_STEPS__PR__*` | only-poc | `RALPH_STEPS__PR__HARNESS` and `__MODEL` set the step override | ignored | gap | T-185 |
| `config-env:RALPH_TASK_MANAGER__*` | only-poc | every `task_manager.*` key has a variable (for example `RALPH_TASK_MANAGER__PROVIDER=jira`) | ignored | planned | M-23 |

## Layers and file locations

Read from `config path` (plain and `--json`) and `Load` in both builds, and exercised with a global file (`loop.max_iterations: 10`, `loop.stall_threshold: 4`), a project file (`loop.max_iterations: 20`), an extra file given with `--config` (`loop.max_iterations: 30`, `log.level: warn`), `RALPH_LOOP__MAX_ITERATIONS=7`, `RALPH_LOG__LEVEL=error` and `--log-level debug`.

Layers, lowest to highest precedence, are the same in both builds: defaults, global file, project file, extra file (`--config`, which must exist; listed only when given), environment, flags. The experiment gave the same results in both: global and project gave 20 (stall threshold 4 from the global file), the extra file gave 30 and `warn`, the environment gave 7 and `error`, and `--log-level debug` beat the environment. Only `--log-level` is a configuration flag in both (`FlagKeys`), and the flags layer is present only when it was changed. A missing extra file is an error in both (`extra config: stat ...: no such file or directory`). A directory in place of a file is an error in both.

File locations: the global file is `<os.UserConfigDir>/ralph/config.yaml` (`$XDG_CONFIG_HOME` honoured on Linux) and the project file is `<project>/.ralph/config.yaml`; the new build uses `ralph-next` and `.ralph-next` until cutover (D-40), which the built-in name normalisation does not report. `config path --json` has the same shape in both (`name`, `path`, `present`); the plain output differs in wording only (a table in the proof of concept, one line per layer in the new build). Layers that match exactly, the order and the locations give no row.

| Key | Kind | PoC | New | Status | Reference |
| --- | --- | --- | --- | --- | --- |
| `config-layer:file-unknown-keys` | changed | an unknown key in a file fails the load with one error naming the nesting (`'loop' has invalid keys: bogus`) and not the file | an unknown key in a file fails the load with one error per key naming the file and the dotted key (`unknown setting "loop.bogus"`) | added |  |
| `config-layer:debug-log` | only-new |  | `--log-level debug` logs `config loaded` with the layer count | added |  |

