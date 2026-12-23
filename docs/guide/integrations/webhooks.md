---
title: Webhooks
order: 4
---

# Webhooks

A webhook tells another system about changes to your plan: ralph sends a signed HTTP request for each
[event](../systems/events-and-processing.md#what-an-event-is).

## Add a webhook

Ask the agent to run these for you, or run them in a shell. Choose a long random secret, give it to the receiver, and
put it in an environment variable where ralph runs. ralph stores only the variable's name.

```sh
ralph webhook add build-bot https://example.com/hooks/ralph --secret-env RALPH_WEBHOOK_SECRET
ralph webhook add merges https://example.com/hooks/merged --secret-env RALPH_WEBHOOK_SECRET --event milestone.merged --event task.merged
```

A name is lowercase letters, digits and hyphens. The URL is `http` or `https`; use `https` outside your own machine, as
the request carries your plan's text. A URL with a user name or password, a query (`?`) or a fragment (`#`) is refused.
Without `--event`, the webhook receives every type. Webhooks are kept in your database, so another clone does not have
them.

A path can hold a secret, as some services' webhook URLs do, so ralph shows a URL as its scheme and host only, such as
`https://example.com/***`. You cannot read the rest back.

```sh
ralph webhook list
ralph webhook disable build-bot
ralph webhook enable build-bot
ralph webhook remove build-bot
```

To change a URL or the event types, remove the webhook and add it again. Removing it also removes its delivery history.

## Test it

```sh
ralph webhook test build-bot
```

This sends a `webhook.ping` event at once, even to a disabled webhook, and prints the response. It needs the secret
variable, and is not recorded in the delivery history.

## Events

| About | Types |
|---|---|
| Initiatives | `initiative.created`, `initiative.updated`, `initiative.archived`, `initiative.unarchived`, `initiative.deleted`, `initiative.source_linked`, `initiative.source_updated` |
| Milestones | `milestone.created`, `milestone.updated`, `milestone.status_changed`, `milestone.merged`, `milestone.deleted` |
| Tasks | `task.created`, `task.updated`, `task.status_changed`, `task.merged`, `task.deleted` |
| Documents | `document.created`, `document.updated`, `document.archived`, `document.unarchived`, `document.deleted` |
| Pull requests | `pull_request.recorded`, `pull_request.cleared` |

## The request

Each event is a `POST` with a JSON body:

```json
{
  "id": 12,
  "project_id": 1,
  "type": "task.status_changed",
  "version": 1,
  "kind": "task",
  "resource_id": 7,
  "payload": {
    "resource": {"id": "T-7", "title": "Add the flag", "status": "DONE"},
    "from": "IN_PROGRESS",
    "to": "DONE"
  },
  "created_at": "2026-01-15T10:30:00Z"
}
```

`payload.resource` is the item as it was recorded with the change, shortened here; it can include briefs, descriptions
and document bodies. `from` and `to` come with status changes, and `previous_title` with a rename. A test ping has
`{"message":"ping from ralph"}` as its `payload`.

| Header | Value |
|---|---|
| `Content-Type` | `application/json` |
| `User-Agent` | `ralph-webhook` |
| `X-Ralph-Event` | The event type. |
| `X-Ralph-Delivery` | Identifies this event for this webhook, and stays the same on a retry. |
| `X-Ralph-Timestamp` | When the request was sent, in Unix seconds. |
| `X-Ralph-Signature` | `sha256=` followed by the signature in hexadecimal. |

## Verify the signature

The signature is HMAC-SHA256, keyed with your secret, over the value of `X-Ralph-Timestamp`, then a `.`, then the body
exactly as received. Compute it from the raw bytes before parsing the JSON, and compare in constant time.

```python
import hashlib
import hmac
import time


def verify(secret: bytes, headers, body: bytes) -> bool:
    timestamp = headers.get("X-Ralph-Timestamp", "")
    signature = headers.get("X-Ralph-Signature", "")
    signed = timestamp.encode() + b"." + body
    expected = "sha256=" + hmac.new(secret, signed, hashlib.sha256).hexdigest()
    if not hmac.compare_digest(expected.encode(), signature.encode()):
        return False
    return abs(time.time() - int(timestamp)) <= 300
```

The last line refuses old requests, so that a captured one cannot be replayed later. The window is your choice. Each
attempt is signed with its own timestamp.

## Delivery and retries

Answer with any `2xx` status within 10 seconds. Anything else is a failure, including a redirect, which ralph does not
follow. A failed delivery is [retried](../systems/events-and-processing.md#retries) until it succeeds, and only to the
webhooks that failed. If a receiver's response repeats the signing secret or the URL's path, ralph records `[redacted]`
in its place.

The same event can arrive more than once, and a retried one can arrive after later events. Use `X-Ralph-Delivery` to
ignore repeats.

Requests are sent by a [processing pass](../systems/events-and-processing.md#when-the-work-is-done), so keep
`ralph process` running to deliver as things happen. A disabled webhook misses the events delivered while it is off.

```sh
ralph webhook deliveries
ralph webhook deliveries build-bot --failed
ralph process --once --retry-now
```

## Related

- [`ralph webhook`](../reference/cli/webhook.md)
