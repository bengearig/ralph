---
title: Control cost and permissions
order: 11
---

# Control cost and permissions

The loop is about to work through your recipe app on its own. Before it does, decide which model it uses, how much it
may spend and what it may do on your machine.

You can ask the agent in Claude Code to change any setting here. Read the change before you accept it, because these
settings are your limits on the agent. After changing them, restart Claude Code.

## See what a run would use

```sh
ralph config steps
ralph loop --milestone M-1 --dry-run
```

The dry run prints the exact `claude` command of each session, without starting one.

## Choose the model

| Sessions | Model setting |
|---|---|
| The loop | `steps.loop.model`, or `harness.claude_code.model` when that is empty. |
| Interactive sessions that ralph starts, as `ralph receive` does | `harness.claude_code.model`. |

An empty setting uses Claude Code's own default. A `claude` you start yourself is not affected by either. To plan with
one model and run the loop with another, set the loop's in `.ralph/config.yaml`:

```yaml
steps:
  loop:
    model: sonnet
```

For a single run, use the environment:

```sh
RALPH_STEPS__LOOP__MODEL=opus ralph loop --milestone M-1
```

## Cap the spending

```yaml
loop:
  max_iterations: 10
  stall_threshold: 2
harness:
  claude_code:
    max_budget_usd: 3
```

| Setting | What it limits |
|---|---|
| `harness.claude_code.max_budget_usd` | One session. `0`, the default, is no cap. |
| `loop.max_iterations` | The sessions of one run; with `--merge`, of each milestone. |
| `loop.stall_threshold` | How many times in a row one task may fail before it is `BLOCKED`. `0` lets a failing task use up every iteration. |

No single setting caps a whole run. The budget times the iterations is roughly the most that one run of a milestone
spends. Interactive sessions have no cap from ralph.

A session that hits its budget before finishing counts as a failure. If that happens often, the tasks are too big:
[split them](change-a-plan.md) before you raise the cap.

Each task's line and the run's summary show the cost that Claude Code reported. A session that was interrupted or
crashed may report none, so your account's own usage records are the ones to trust.

## Choose what the agent may do

ralph passes `harness.claude_code.permission_mode` to Claude Code as `--permission-mode`. Nobody is there to answer a
permission prompt, so whatever would prompt is denied. The mode decides the rest. `claude --help` lists the modes your
version takes.

| Mode | In a loop session |
|---|---|
| `auto`, the default | Claude Code judges each action itself and refuses those it considers unsafe. |
| `acceptEdits` | Edits to files go through. Commands that need approval are denied unless you allow them. |
| `plan` | The agent does not change files, so tasks do not get done. |
| `bypassPermissions` | Nothing is checked. |

When the agent is refused something it needs, such as your test command, allow that one thing in
`.claude/settings.json`, next to ralph's own rule:

```json
{
  "permissions": {
    "allow": ["mcp__ralph", "Bash(npm test)"]
  }
}
```

The [transcripts](../systems/loop.md#transcripts) show what was refused.

ralph's rule, `mcp__ralph`, lets the agent change your plan without asking, including the status of its own task. ralph
itself limits [what a loop session may create](../systems/loop.md#what-a-session-may-create).

### The risk of `bypassPermissions`

With it, the agent can run any command as you. It can delete files outside the project, read the environment of the
shell that started the loop, tokens included, push to your remote and send anything anywhere. It reads text that others
wrote, such as a GitHub issue or an imported file, and such text can steer it.

Use it only in a sandbox: a container or virtual machine with no credentials and nothing you would mind losing. ralph
prints a warning when `permission_mode` is `bypassPermissions`. It prints none for a flag in `extra_args` that removes
the checks, such as `--dangerously-skip-permissions`.

The permission mode limits the agent, not ralph, and the other modes are not a sandbox either. Sessions inherit your
environment, so keep tokens the work does not need out of the shell you run the loop from.

## Watch the committed settings

`.ralph/config.yaml`, `.claude/settings.json` and `.mcp.json` are committed, so someone else's change to them acts on
your machine. Among other things, they set which program the loop runs, its arguments and permissions, and where Jira
requests and your text to embed are sent, along with which environment variable holds a token. Review changes to these
files as you would review code.

A setting in your environment [wins over the files](../configuration/README.md#layers):

```sh
export RALPH_HARNESS__CLAUDE_CODE__PERMISSION_MODE=auto
```

## When it goes differently

| What happens | Where to go |
|---|---|
| A task is blocked after failing again and again | [A task stalled](recover-when-stuck.md#a-task-stalled). |
| You want all the settings | [Loop and agent](../configuration/loop-and-agent.md). |
| You want to know where your text goes | [Look after your data](look-after-your-data.md#what-leaves-your-machine). |
