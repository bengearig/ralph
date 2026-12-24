---
title: ralph connect
order: 3
---

<!-- Generated from the command tree; do not edit. Rewrite with: go test ./internal/cli -run Reference -update -->

# ralph connect

The [global flags](README.md#global-flags) apply here too.

Connect this clone to a project on a hosted ralph

```text
ralph connect [url] [flags]
```

Connects a git work tree to a project on a server run with `ralph serve`. The API key is
read from the environment variable --key-env names, RALPH_API_KEY unless set otherwise, and the key
itself is never written to a file. Before the key is sent anywhere you are asked to approve the URL
and variable for this machine.

With a URL, the clone's git remote (git.remote) is bound to the project as a repository, then the
remote.\* settings are written to .ralph/config.yaml, the configured agent harness is wired in as
init does, and the files that belong to one clone are added to .gitignore. A repository the server
does not have yet is added, which needs a key with write access. Its name is that of the last part of
the remote's URL, and its base branch the one the remote's HEAD points at, or main. Settings that
differ from those already in config.yaml are refused without --force. The git remote's URL must not
carry credentials.

Without a URL, in a clone that is already configured, it approves the configured server on this
machine and checks it, writing only remote.repository when that is missing.

A local database is neither opened nor changed. To disconnect, remove the remote settings.

Examples:

```sh
ralph connect https://ralph.example.com --project recipes
ralph connect
```

| Flag | Shorthand | Type | Default | Description |
|---|---|---|---|---|
| `--base-branch` |  | string |  | base branch of the repository, if it is added |
| `--force` |  | bool | `false` | replace different remote settings in config.yaml |
| `--key-env` |  | string |  | environment variable holding the API key (default: remote.key_env) |
| `--project` |  | string |  | slug of the project on the server |
| `--repo-name` |  | string |  | name of this clone's repository in the project |
| `--yes` |  | bool | `false` | approve the server and key variable without asking |
