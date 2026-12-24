---
title: Configuration
order: 8
---

# Configuration

Every setting has a built-in default, so you only write down what you want to change. This page is about where settings
come from and how to check them. The pages listed below describe each setting.

There is no slash command for configuration. Ask the agent in Claude Code to show or change a setting, or run the
commands here in a shell.

## Pages

- [Project and storage](project-and-storage.md): `project`, `storage` and `plan`.
- [Loop and agent](loop-and-agent.md): `loop`, `harness` and `steps`.
- [Git and pull requests](git-and-pull-requests.md): `git` and `pr`.
- [Task manager](task-manager.md): `task_manager`.
- [Issue tracker](issue-tracker.md): `issue_tracker`.
- [Receive, import and init](receive-import-and-init.md): `receive`, `import` and `init`.
- [Search and embeddings](search-and-embeddings.md): `embeddings` and `search`.
- [Processing and output](processing-and-output.md): `processor`, `log` and `ui`.
- [Server](server.md): `server`.

## Config files

| File | Where it is | Use it for |
|---|---|---|
| Project | `.ralph/config.yaml` in the project directory. | What everyone on the project shares. It is meant to be committed. |
| Global | `ralph/config.yaml` in your user configuration directory. | What you want in every project on this machine. |
| Extra | Any file you name with `--config`. | A one-off variation of a run. It must exist. |

The user configuration directory is `$XDG_CONFIG_HOME`, or `~/.config` when that is not set, on Linux;
`~/Library/Application Support` on macOS; and `%AppData%` on Windows. A missing project or global file is fine.

`ralph init` writes a project file with every setting commented out, at its default. To change one, remove the `# ` from
its line and from the line of each section it sits in:

```yaml
loop:
  max_iterations: 20
```

A section line on its own, or a setting without its section, is refused as an unknown setting. So is a misspelled key.

Commands that open your plan look for the `.ralph` directory in the current directory and its parents. The
`ralph config` commands do not: they read the project file of the current directory only, so run them from the project
directory or pass `--project-dir`.

ralph's MCP server reads the configuration when it starts. After a change, restart your Claude Code session.

## Layers

Settings are merged in this order, and a later layer wins:

1. Built-in defaults.
2. The global file.
3. The project file.
4. The `--config` file.
5. Environment variables.
6. Flags.

A later layer changes only the keys it names. A list is replaced as a whole.

## Environment variables

The variable for a setting is `RALPH_`, then the key in upper case with each dot written as two underscores:

```sh
export RALPH_LOG__LEVEL=debug
export RALPH_LOOP__MAX_ITERATIONS=20
export RALPH_TASK_MANAGER__CARD_KINDS=initiative,milestone
```

- Write a list as comma-separated values. An empty value is an empty list.
- Write a duration with its unit, such as `30s` or `2m`.
- A variable that matches no setting is ignored without a message, so check the spelling with `ralph config show`.
- The entries of [`task_manager.jira.status_map`](task-manager.md#status-map) cannot be set this way. Use a file.

## Flags

Some flags set a setting:

| Flag | Setting | Commands |
|---|---|---|
| `--log-level` | `log.level` | Any command. |
| `--db` | `storage.path` | [`ralph serve`](server.md) and [`ralph server`](server.md#flags-and-the-database). |
| `--listen` | `server.listen` | [`ralph serve`](server.md). |
| `--no-processor` | `server.processor`, as `false` | [`ralph serve`](server.md). |

Other flags, such as `--json`, `--project-dir`, `--config` and `ralph serve --allow-non-loopback`, say how a command runs
and are not settings.

## Secrets

Settings never hold a secret. They hold the name of an environment variable, and ralph reads the secret from that
variable when it needs it.

| Variable | Named by | What to put in it |
|---|---|---|
| `RALPH_GITHUB_TOKEN` | `pr.github.token_env` and `issue_tracker.github.token_env` | A GitHub token. |
| `RALPH_BITBUCKET_EMAIL` | `pr.bitbucket_cloud.email_env` | The email of your Bitbucket Cloud account. |
| `RALPH_BITBUCKET_TOKEN` | `pr.bitbucket_cloud.token_env` | A Bitbucket Cloud token. |
| `RALPH_JIRA_EMAIL` | `task_manager.jira.email_env` | The email of your Jira account. |
| `RALPH_JIRA_TOKEN` | `task_manager.jira.token_env` | A Jira API token. |
| `RALPH_POSTGRES_URL` | `storage.postgres.url_env` | A Postgres connection URL. Keeping the plan in Postgres is planned: only `ralph db migrate` connects with it yet. |

Set them in the environment ralph runs in, including the shell you start Claude Code from. To read a secret from another
variable, change the setting to its name. A webhook names its secret variable when you add it, not in these settings.

## Check your settings

```sh
ralph config path
ralph config show
ralph config validate
ralph config steps
```

- `ralph config path` lists the layers, the files they came from, and which of them contributed.
- `ralph config show` prints the merged settings. It shows the names of secret variables, not their contents.
- `ralph config validate` loads the settings and reports every invalid value. It contacts no service and does not check
  credentials.
- `ralph config steps` shows the [harness and model](loop-and-agent.md#steps) each step uses.

Each takes `--json`.
