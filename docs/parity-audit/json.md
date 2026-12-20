# JSON shape comparison

The key paths and value types of the `--json` output of the read commands, run on a fixture project built the same way with each binary and compared by `tools/parity`. Values are not compared, and neither is the wording of human-readable output. A field that is optional in one build and required in the other is not a difference. Names that differ on purpose are normalised and never appear. See [README.md](README.md) for the other audit documents.

| Build | Version | Commit |
| --- | --- | --- |
| Proof of concept (`ralph` on PATH) | `ralph v0.8.0 (b65838a9e9fc)` | `b65838a9e9fc310a23353c99fd6beeca73f7e74d` (~/projects/ralph-cli) |
| New build (`ralph-next`) | `ralph-next dev (8018a384b69c)` | `8018a384b69c44b1ba4d207aa4147e33c15257ce` |

## Method

The commands in [tools/parity/fixtures/commands.txt](../../tools/parity/fixtures/commands.txt) are run with `--json` against the fixture project of each binary. The fixture holds one initiative with a brief, two milestones (the second depends on the first), three tasks (TODO with a description and criteria, PROPOSED, DONE) with one note on the first, one project-wide document and one initiative document. It is built by `build-poc.sh` and `build-new.sh` in the same directory, each from its own binary's `--help`.

`note list` is not in `commands.txt`: neither binary has it (`note` has only `delete`; a task's notes are part of `task show`). A command that exists in one binary only is a row; `project show` is one.

Statuses follow the decision 'Parity audit conventions' (D-54): planned (a milestone or task in the store covers it), renamed (a decision makes the difference deliberate), dropped (a decision excludes it), added (only in the new build) and gap (nothing covers it). Rows with no difference are not listed.

## Rerun

From the repository root, with the PoC installed as `ralph` on PATH:

```sh
T=$(mktemp -d)
ralph version
go build -o "$T/ralph-next" ./cmd/ralph-next
"$T/ralph-next" version
mkdir "$T/poc" "$T/new"
tools/parity/fixtures/build-poc.sh "$(command -v ralph)" "$T/poc"
tools/parity/fixtures/build-new.sh "$T/ralph-next" "$T/new"
go run ./tools/parity shape --binary "$(command -v ralph)" --project-dir "$T/poc" --commands tools/parity/fixtures/commands.txt --out "$T/poc.json"
go run ./tools/parity shape --binary "$T/ralph-next" --project-dir "$T/new" --commands tools/parity/fixtures/commands.txt --out "$T/new.json"
go run ./tools/parity diff --poc-shape "$T/poc.json" --new-shape "$T/new.json"
go run ./tools/parity diff --check docs/parity-audit/json.md --poc-shape "$T/poc.json" --new-shape "$T/new.json"
```

## Findings

- `config show --json`: the PoC writes its Go field names (`Loop.MaxIterations`), the new build writes the configuration file's names (`loop.max_iterations`), and the branch, commit and remote settings sit under `git` (D-59), so every key that exists in both builds appears twice and is renamed. Settings with no counterpart are classified by what covers them: the task manager (Jira) settings and the card trailer belong to M-23; the PoC's `Steps.Articulate`, `Steps.PR`, `Steps.Receive` are dropped (D-59) and `PR.BaseBranch` is dropped (D-52). The key rules and defaults themselves are audited in config.md.
- `initiative show --json` nests the milestones and task counts under `status` in both builds and no longer differs.
- `project show` exists only in the new build (D-46).
- `status`, `initiative list`, `milestone list`, `milestone show`, `task list`, `task show`, `doc list`, `doc show`, `config path` and `version` have the same key paths and types in both builds.

## Differences

| Key | Kind | PoC | New | Status | Reference |
| --- | --- | --- | --- | --- | --- |
| `json:config show:.Embeddings` | only-poc | object |  | renamed | D-59 |
| `json:config show:.Embeddings.Chunk` | only-poc | object |  | renamed | D-59 |
| `json:config show:.Embeddings.Chunk.MaxChars` | only-poc | number |  | renamed | D-59 |
| `json:config show:.Embeddings.Chunk.OverlapChars` | only-poc | number |  | renamed | D-59 |
| `json:config show:.Embeddings.Ollama` | only-poc | object |  | renamed | D-59 |
| `json:config show:.Embeddings.Ollama.BaseURL` | only-poc | string |  | renamed | D-59 |
| `json:config show:.Embeddings.Ollama.DocumentPrefix` | only-poc | string |  | renamed | D-59 |
| `json:config show:.Embeddings.Ollama.Model` | only-poc | string |  | renamed | D-59 |
| `json:config show:.Embeddings.Ollama.QueryPrefix` | only-poc | string |  | renamed | D-59 |
| `json:config show:.Embeddings.Provider` | only-poc | string |  | renamed | D-59 |
| `json:config show:.Embeddings.Timeout` | only-poc | number |  | renamed | D-59 |
| `json:config show:.Harness` | only-poc | object |  | renamed | D-59 |
| `json:config show:.Harness.ClaudeCode` | only-poc | object |  | renamed | D-59 |
| `json:config show:.Harness.ClaudeCode.Binary` | only-poc | string |  | renamed | D-59 |
| `json:config show:.Harness.ClaudeCode.ExtraArgs` | only-poc | array |  | renamed | D-59 |
| `json:config show:.Harness.ClaudeCode.MaxBudgetUSD` | only-poc | number |  | renamed | D-59 |
| `json:config show:.Harness.ClaudeCode.Model` | only-poc | string |  | renamed | D-59 |
| `json:config show:.Harness.ClaudeCode.PermissionMode` | only-poc | string |  | renamed | D-59 |
| `json:config show:.Harness.Default` | only-poc | string |  | renamed | D-59 |
| `json:config show:.Import` | only-poc | object |  | renamed | D-59 |
| `json:config show:.Import.MaxFileBytes` | only-poc | number |  | renamed | D-59 |
| `json:config show:.Init` | only-poc | object |  | renamed | D-59 |
| `json:config show:.Init.Ignore` | only-poc | array |  | renamed | D-59 |
| `json:config show:.Init.Update` | only-poc | string |  | renamed | D-59 |
| `json:config show:.Log` | only-poc | object |  | renamed | D-59 |
| `json:config show:.Log.Format` | only-poc | string |  | renamed | D-59 |
| `json:config show:.Log.Level` | only-poc | string |  | renamed | D-59 |
| `json:config show:.Loop` | only-poc | object |  | renamed | D-59 |
| `json:config show:.Loop.BranchTemplate` | only-poc | string |  | renamed | D-59 |
| `json:config show:.Loop.CommitCardTrailer` | only-poc | boolean |  | planned | M-23 |
| `json:config show:.Loop.CommitPerTask` | only-poc | boolean |  | renamed | D-59 |
| `json:config show:.Loop.CommitTemplate` | only-poc | string |  | renamed | D-59 |
| `json:config show:.Loop.CommitTrailer` | only-poc | boolean |  | renamed | D-59 |
| `json:config show:.Loop.MaxIterations` | only-poc | number |  | renamed | D-59 |
| `json:config show:.Loop.PromptTemplate` | only-poc | string |  | renamed | D-59 |
| `json:config show:.Loop.StallThreshold` | only-poc | number |  | renamed | D-59 |
| `json:config show:.PR` | only-poc | object |  | renamed | D-59 |
| `json:config show:.PR.BaseBranch` | only-poc | string |  | dropped | D-52 |
| `json:config show:.PR.BitbucketCloud` | only-poc | object |  | renamed | D-59 |
| `json:config show:.PR.BitbucketCloud.Auth` | only-poc | string |  | renamed | D-59 |
| `json:config show:.PR.BitbucketCloud.EmailEnv` | only-poc | string |  | renamed | D-59 |
| `json:config show:.PR.BitbucketCloud.RepoSlug` | only-poc | string |  | renamed | D-59 |
| `json:config show:.PR.BitbucketCloud.TokenEnv` | only-poc | string |  | renamed | D-59 |
| `json:config show:.PR.BitbucketCloud.Workspace` | only-poc | string |  | renamed | D-59 |
| `json:config show:.PR.Draft` | only-poc | boolean |  | renamed | D-59 |
| `json:config show:.PR.GitHub` | only-poc | object |  | renamed | D-59 |
| `json:config show:.PR.GitHub.Owner` | only-poc | string |  | renamed | D-59 |
| `json:config show:.PR.GitHub.Repo` | only-poc | string |  | renamed | D-59 |
| `json:config show:.PR.GitHub.TokenEnv` | only-poc | string |  | renamed | D-59 |
| `json:config show:.PR.Provider` | only-poc | string |  | renamed | D-59 |
| `json:config show:.PR.Remote` | only-poc | string |  | renamed | D-59 |
| `json:config show:.PR.StaleBase` | only-poc | string |  | renamed | D-59 |
| `json:config show:.PR.Timeout` | only-poc | number |  | renamed | D-59 |
| `json:config show:.Project` | only-poc | object |  | renamed | D-59 |
| `json:config show:.Project.Name` | only-poc | string |  | renamed | D-59 |
| `json:config show:.Receive` | only-poc | object |  | renamed | D-59 |
| `json:config show:.Receive.ConfirmOutline` | only-poc | boolean |  | renamed | D-59 |
| `json:config show:.Search` | only-poc | object |  | renamed | D-59 |
| `json:config show:.Search.Limit` | only-poc | number |  | renamed | D-59 |
| `json:config show:.Steps` | only-poc | object |  | renamed | D-59 |
| `json:config show:.Steps.Articulate` | only-poc | object |  | dropped | D-59 |
| `json:config show:.Steps.Articulate.Harness` | only-poc | string |  | dropped | D-59 |
| `json:config show:.Steps.Articulate.Model` | only-poc | string |  | dropped | D-59 |
| `json:config show:.Steps.Loop` | only-poc | object |  | renamed | D-59 |
| `json:config show:.Steps.Loop.Harness` | only-poc | string |  | renamed | D-59 |
| `json:config show:.Steps.Loop.Model` | only-poc | string |  | renamed | D-59 |
| `json:config show:.Steps.PR` | only-poc | object |  | dropped | D-59 |
| `json:config show:.Steps.PR.Harness` | only-poc | string |  | dropped | D-59 |
| `json:config show:.Steps.PR.Model` | only-poc | string |  | dropped | D-59 |
| `json:config show:.Steps.Receive` | only-poc | object |  | dropped | D-59 |
| `json:config show:.Steps.Receive.Harness` | only-poc | string |  | dropped | D-59 |
| `json:config show:.Steps.Receive.Model` | only-poc | string |  | dropped | D-59 |
| `json:config show:.Storage` | only-poc | object |  | renamed | D-59 |
| `json:config show:.Storage.Path` | only-poc | string |  | renamed | D-59 |
| `json:config show:.TaskManager` | only-poc | object |  | planned | M-23 |
| `json:config show:.TaskManager.CardKinds` | only-poc | array |  | planned | M-23 |
| `json:config show:.TaskManager.CardKinds[]` | only-poc | string |  | planned | M-23 |
| `json:config show:.TaskManager.Jira` | only-poc | object |  | planned | M-23 |
| `json:config show:.TaskManager.Jira.AssignOnStart` | only-poc | boolean |  | planned | M-23 |
| `json:config show:.TaskManager.Jira.BaseURL` | only-poc | string |  | planned | M-23 |
| `json:config show:.TaskManager.Jira.CanceledStatus` | only-poc | string |  | planned | M-23 |
| `json:config show:.TaskManager.Jira.EmailEnv` | only-poc | string |  | planned | M-23 |
| `json:config show:.TaskManager.Jira.IssueTypes` | only-poc | object |  | planned | M-23 |
| `json:config show:.TaskManager.Jira.IssueTypes.Initiative` | only-poc | string |  | planned | M-23 |
| `json:config show:.TaskManager.Jira.IssueTypes.Milestone` | only-poc | string |  | planned | M-23 |
| `json:config show:.TaskManager.Jira.IssueTypes.Task` | only-poc | string |  | planned | M-23 |
| `json:config show:.TaskManager.Jira.Labels` | only-poc | array |  | planned | M-23 |
| `json:config show:.TaskManager.Jira.OriginalEstimate` | only-poc | object |  | planned | M-23 |
| `json:config show:.TaskManager.Jira.OriginalEstimate.Initiative` | only-poc | string |  | planned | M-23 |
| `json:config show:.TaskManager.Jira.OriginalEstimate.Milestone` | only-poc | string |  | planned | M-23 |
| `json:config show:.TaskManager.Jira.OriginalEstimate.Task` | only-poc | string |  | planned | M-23 |
| `json:config show:.TaskManager.Jira.ProjectKey` | only-poc | string |  | planned | M-23 |
| `json:config show:.TaskManager.Jira.Sprint` | only-poc | object |  | planned | M-23 |
| `json:config show:.TaskManager.Jira.Sprint.Board` | only-poc | number |  | planned | M-23 |
| `json:config show:.TaskManager.Jira.Sprint.When` | only-poc | string |  | planned | M-23 |
| `json:config show:.TaskManager.Jira.StatusMap` | only-poc | object |  | planned | M-23 |
| `json:config show:.TaskManager.Jira.StatusMap.DONE` | only-poc | array |  | planned | M-23 |
| `json:config show:.TaskManager.Jira.StatusMap.DONE[]` | only-poc | string |  | planned | M-23 |
| `json:config show:.TaskManager.Jira.StatusMap.IN_PROGRESS` | only-poc | array |  | planned | M-23 |
| `json:config show:.TaskManager.Jira.StatusMap.IN_PROGRESS[]` | only-poc | string |  | planned | M-23 |
| `json:config show:.TaskManager.Jira.StatusMap.TODO` | only-poc | array |  | planned | M-23 |
| `json:config show:.TaskManager.Jira.StatusMap.TODO[]` | only-poc | string |  | planned | M-23 |
| `json:config show:.TaskManager.Jira.TokenEnv` | only-poc | string |  | planned | M-23 |
| `json:config show:.TaskManager.Provider` | only-poc | string |  | planned | M-23 |
| `json:config show:.TaskManager.StoreID` | only-poc | string |  | planned | M-23 |
| `json:config show:.TaskManager.Timeout` | only-poc | number |  | planned | M-23 |
| `json:config show:.UI` | only-poc | object |  | renamed | D-59 |
| `json:config show:.UI.Progress` | only-poc | string |  | renamed | D-59 |
| `json:config show:.embeddings` | only-new |  | object | renamed | D-59 |
| `json:config show:.embeddings.chunk` | only-new |  | object | renamed | D-59 |
| `json:config show:.embeddings.chunk.max_chars` | only-new |  | number | renamed | D-59 |
| `json:config show:.embeddings.chunk.overlap_chars` | only-new |  | number | renamed | D-59 |
| `json:config show:.embeddings.ollama` | only-new |  | object | renamed | D-59 |
| `json:config show:.embeddings.ollama.base_url` | only-new |  | string | renamed | D-59 |
| `json:config show:.embeddings.ollama.document_prefix` | only-new |  | string | renamed | D-59 |
| `json:config show:.embeddings.ollama.model` | only-new |  | string | renamed | D-59 |
| `json:config show:.embeddings.ollama.query_prefix` | only-new |  | string | renamed | D-59 |
| `json:config show:.embeddings.provider` | only-new |  | string | renamed | D-59 |
| `json:config show:.embeddings.timeout` | only-new |  | number | renamed | D-59 |
| `json:config show:.git` | only-new |  | object | renamed | D-59 |
| `json:config show:.git.branch_template` | only-new |  | string | renamed | D-59 |
| `json:config show:.git.commit_template` | only-new |  | string | renamed | D-59 |
| `json:config show:.git.commit_trailer` | only-new |  | boolean | renamed | D-59 |
| `json:config show:.git.remote` | only-new |  | string | renamed | D-59 |
| `json:config show:.git.stale_base` | only-new |  | string | renamed | D-59 |
| `json:config show:.harness` | only-new |  | object | renamed | D-59 |
| `json:config show:.harness.claude_code` | only-new |  | object | renamed | D-59 |
| `json:config show:.harness.claude_code.binary` | only-new |  | string | renamed | D-59 |
| `json:config show:.harness.claude_code.extra_args` | only-new |  | array | renamed | D-59 |
| `json:config show:.harness.claude_code.max_budget_usd` | only-new |  | number | renamed | D-59 |
| `json:config show:.harness.claude_code.model` | only-new |  | string | renamed | D-59 |
| `json:config show:.harness.claude_code.permission_mode` | only-new |  | string | renamed | D-59 |
| `json:config show:.harness.default` | only-new |  | string | renamed | D-59 |
| `json:config show:.import` | only-new |  | object | renamed | D-59 |
| `json:config show:.import.max_file_bytes` | only-new |  | number | renamed | D-59 |
| `json:config show:.init` | only-new |  | object | renamed | D-59 |
| `json:config show:.init.ignore` | only-new |  | array | renamed | D-59 |
| `json:config show:.init.update` | only-new |  | string | renamed | D-59 |
| `json:config show:.log` | only-new |  | object | renamed | D-59 |
| `json:config show:.log.format` | only-new |  | string | renamed | D-59 |
| `json:config show:.log.level` | only-new |  | string | renamed | D-59 |
| `json:config show:.loop` | only-new |  | object | renamed | D-59 |
| `json:config show:.loop.commit_per_task` | only-new |  | boolean | renamed | D-59 |
| `json:config show:.loop.max_iterations` | only-new |  | number | renamed | D-59 |
| `json:config show:.loop.prompt_template` | only-new |  | string | renamed | D-59 |
| `json:config show:.loop.stall_threshold` | only-new |  | number | renamed | D-59 |
| `json:config show:.pr` | only-new |  | object | renamed | D-59 |
| `json:config show:.pr.bitbucket_cloud` | only-new |  | object | renamed | D-59 |
| `json:config show:.pr.bitbucket_cloud.auth` | only-new |  | string | renamed | D-59 |
| `json:config show:.pr.bitbucket_cloud.email_env` | only-new |  | string | renamed | D-59 |
| `json:config show:.pr.bitbucket_cloud.repo_slug` | only-new |  | string | renamed | D-59 |
| `json:config show:.pr.bitbucket_cloud.token_env` | only-new |  | string | renamed | D-59 |
| `json:config show:.pr.bitbucket_cloud.workspace` | only-new |  | string | renamed | D-59 |
| `json:config show:.pr.draft` | only-new |  | boolean | renamed | D-59 |
| `json:config show:.pr.github` | only-new |  | object | renamed | D-59 |
| `json:config show:.pr.github.owner` | only-new |  | string | renamed | D-59 |
| `json:config show:.pr.github.repo` | only-new |  | string | renamed | D-59 |
| `json:config show:.pr.github.token_env` | only-new |  | string | renamed | D-59 |
| `json:config show:.pr.provider` | only-new |  | string | renamed | D-59 |
| `json:config show:.pr.timeout` | only-new |  | number | renamed | D-59 |
| `json:config show:.project` | only-new |  | object | renamed | D-59 |
| `json:config show:.project.name` | only-new |  | string | renamed | D-59 |
| `json:config show:.receive` | only-new |  | object | renamed | D-59 |
| `json:config show:.receive.confirm_outline` | only-new |  | boolean | renamed | D-59 |
| `json:config show:.search` | only-new |  | object | renamed | D-59 |
| `json:config show:.search.limit` | only-new |  | number | renamed | D-59 |
| `json:config show:.steps` | only-new |  | object | renamed | D-59 |
| `json:config show:.steps.loop` | only-new |  | object | renamed | D-59 |
| `json:config show:.steps.loop.harness` | only-new |  | string | renamed | D-59 |
| `json:config show:.steps.loop.model` | only-new |  | string | renamed | D-59 |
| `json:config show:.storage` | only-new |  | object | renamed | D-59 |
| `json:config show:.storage.path` | only-new |  | string | renamed | D-59 |
| `json:config show:.ui` | only-new |  | object | renamed | D-59 |
| `json:config show:.ui.progress` | only-new |  | string | renamed | D-59 |
| `json:project show` | only-poc | ralph: unknown command "project" for "ralph" |  | added | D-46 |