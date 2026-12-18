# Hosted request flow

A hosted request from authentication to response, and the background delivery of webhooks from the event outbox.

```mermaid
sequenceDiagram
    actor C as Client
    participant API as API or HTTP MCP server
    participant Au as Identity and access
    participant A as Application services
    participant S as Postgres store
    participant D as Inbox and outbox processor
    participant W as Webhook receiver

    C->>API: Request to a project's URL path with an API key
    API->>Au: Authenticate the key
    alt Key invalid
        Au-->>API: Rejected
        API-->>C: Reject as unauthenticated
    else Key valid
        Au-->>API: The principal
        API->>Au: Authorize the principal for the project in the path
        alt No access
            Au-->>API: Denied
            API-->>C: Reject as no such project or no access
        else Access granted
            API->>A: Run the use case for the project
            A->>S: Begin a transaction
            A->>S: Write rows scoped to the project
            A->>S: Insert events into the outbox
            A->>S: Commit
            A-->>API: Result
            API-->>C: Response
        end
    end

    Note over D,W: Delivery runs in the shared processor, in the server process in background mode, outside the request
    loop Poll the outbox
        D->>S: Read events with deliveries that are due
        D->>W: Send the signed event
        alt Receiver accepts
            W-->>D: Success
            D->>S: Mark the delivery done
        else Receiver fails
            W-->>D: Error or timeout
            D->>S: Record the attempt and schedule a retry
        end
    end
```
