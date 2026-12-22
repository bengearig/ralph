---
title: ralph webhook
order: 27
---

<!-- Generated from the command tree; do not edit. Rewrite with: go test ./internal/cli -run Reference -update -->

# ralph webhook

The [global flags](README.md#global-flags) apply here too.

Manage the webhooks that receive the project's events

```text
ralph webhook [flags]
```

Subcommands:

- [ralph webhook add](#ralph-webhook-add): Add a webhook
- [ralph webhook deliveries](#ralph-webhook-deliveries): List the deliveries of the webhooks, newest first
- [ralph webhook disable](#ralph-webhook-disable): Turn a webhook off
- [ralph webhook enable](#ralph-webhook-enable): Turn a webhook on
- [ralph webhook list](#ralph-webhook-list): List the webhooks
- [ralph webhook remove](#ralph-webhook-remove): Remove a webhook and its delivery history
- [ralph webhook test](#ralph-webhook-test): Send a test ping to a webhook

## ralph webhook add

Add a webhook

```text
ralph webhook add <name> <url> [flags]
```

Add a webhook that receives the project's events as signed HTTP requests. Without --event it receives every event type. The signing secret is read from the environment variable named by --secret-env when an event is delivered.

| Flag | Shorthand | Type | Default | Description |
|---|---|---|---|---|
| `--event` |  | stringArray | `[]` | event type to send, such as task.created; repeat for several (default: all) |
| `--secret-env` |  | string |  | name of the environment variable that holds the signing secret (required) |

## ralph webhook deliveries

List the deliveries of the webhooks, newest first

```text
ralph webhook deliveries [name] [flags]
```

List what was sent to the webhooks and how it went, for one webhook or for all of them.

| Flag | Shorthand | Type | Default | Description |
|---|---|---|---|---|
| `--failed` |  | bool | `false` | show only deliveries that failed |
| `--limit` |  | int | `20` | most deliveries to show |

## ralph webhook disable

Turn a webhook off

```text
ralph webhook disable <name> [flags]
```

## ralph webhook enable

Turn a webhook on

```text
ralph webhook enable <name> [flags]
```

## ralph webhook list

List the webhooks

```text
ralph webhook list [flags]
```

## ralph webhook remove

Remove a webhook and its delivery history

```text
ralph webhook remove <name> [flags]
```

| Flag | Shorthand | Type | Default | Description |
|---|---|---|---|---|
| `--yes` | `-y` | bool | `false` | skip the confirmation prompt |

## ralph webhook test

Send a test ping to a webhook

```text
ralph webhook test <name> [flags]
```

Send a signed webhook.ping event to the webhook, even when it is disabled, and report the response. Nothing is recorded in the delivery history.
