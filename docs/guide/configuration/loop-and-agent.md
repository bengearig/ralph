---
title: Loop and agent
order: 2
---

# Loop and agent

How far the loop goes, and how it runs Claude Code. [The loop](../systems/loop.md) covers what a run does.

## Loop

| Key | Default | Meaning |
|---|---|---|
| `loop.max_iterations` | `50` | A whole number, at least 1. The most iterations of one loop run; with `--merge`, of each milestone. |
| `loop.stall_threshold` | `3` | A whole number, 0 or more. After this many failed iterations in a row a task is blocked instead of returning to `TODO`. 0 turns the check off. |
| `loop.commit_per_task` | `true` | `true` or `false`. `true` commits after each completed task. With `false` the loop commits nothing and the changes stay in the work tree. |
| `loop.prompt_template` | `""` | A file holding your own iteration prompt, as a Go `text/template`. Empty uses the built-in prompt. A relative path is taken from the project directory. |

A custom template is read when the loop renders a prompt, so `ralph config validate` does not check it. A field that
does not exist is an error. To see the result without running anything:

```sh
ralph loop --milestone <ID> --dry-run --show-prompt
```

## Harness

The harness is the agent program ralph installs into your project and drives.

| Key | Default | Meaning |
|---|---|---|
| `harness.default` | `claude_code` | The harness to use. `claude_code` is the only one. |
| `harness.claude_code.binary` | `claude` | The Claude Code program, as a name on your `PATH` or a path. Must not be blank. |
| `harness.claude_code.model` | `""` | The model, passed as `--model`. Empty uses Claude Code's own default. |
| `harness.claude_code.permission_mode` | `auto` | Passed as `--permission-mode` to the loop's sessions. Empty passes none. ralph does not check the value. |
| `harness.claude_code.max_budget_usd` | `0` | A number, 0 or more. The spending cap of one loop iteration in US dollars, passed as `--max-budget-usd`. 0 means no cap. |
| `harness.claude_code.extra_args` | `[]` | More arguments, appended as written to each loop session. Empty adds none. |

The loop's sessions have nobody to answer a permission prompt, so a prompt is denied. With
`permission_mode: bypassPermissions` the agent can run anything unprompted; ralph warns, and you should use it only in a
sandbox.

An interactive session that ralph starts, as `ralph receive` does, gets the binary and the model, not the permission
mode, the budget or the extra arguments.

## Steps

A step is a phase of the work that can run on its own harness and model. The loop is the step you can configure.

| Key | Default | Meaning |
|---|---|---|
| `steps.loop.harness` | `""` | The loop's harness: `claude_code`, or empty to use `harness.default`. |
| `steps.loop.model` | `""` | The loop's model. Empty uses the model of the step's harness. |

To see what each step ends up with:

```sh
ralph config steps
```
