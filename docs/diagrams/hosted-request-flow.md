# Hosted request flow

A hosted request from authentication and authorization to response, for project routes and administration routes, and the background delivery of webhooks from the event outbox.

```mermaid
sequenceDiagram
    actor C as Client
    participant API as API or HTTP MCP server
    participant Au as Identity and access
    participant A as Application services
    participant S as Store
    participant D as Inbox and outbox processor
    participant W as Webhook receiver

    C->>API: Request with a bearer API key
    API->>Au: Authenticate the key
    Au->>S: Look up the key and its principal
    alt Key unknown, revoked or expired, or principal disabled
        Au-->>API: Rejected
        API-->>C: Reject as unauthenticated
    else Key valid
        Au-->>API: The principal

        alt Project route, under /v1/projects/{slug}/...
            API->>Au: Authorize the principal for the project in the path
            alt Project does not exist, or the principal has no grant on it
                Au-->>API: No project to show
                API-->>C: Reject as not found, the same answer for both, so existence is not revealed
            else Read-only grant, and the request stores anything
                Au-->>API: Denied
                API-->>C: Reject as forbidden
            else Webhook management, and the principal is not an admin with write access to the project
                Au-->>API: Denied
                API-->>C: Reject as forbidden
            else Allowed
                Au-->>API: Allowed
                API->>A: Run the use case for the project
                alt Request only reads
                    A->>S: Read rows scoped to the project
                    A-->>API: Result
                    API-->>C: Response, with a version tag for a single resource
                else Request stores
                    A->>S: Begin a transaction
                    A->>S: Read what the request changes
                    alt Update carries a version tag and the resource has changed
                        A->>S: Roll back
                        A-->>API: Version mismatch
                        API-->>C: Reject as changed since it was read
                    else No version tag, or it still matches
                        A->>S: Write rows scoped to the project
                        A->>S: Insert events into the outbox, naming the principal who made the change
                        A->>S: Commit
                        A-->>API: Result
                        API-->>C: Response
                    end
                end
            end

        else Route under /v1 outside a project: projects, principals, keys and grants
            API->>Au: Require an admin principal
            alt Principal is not an admin
                Au-->>API: Denied
                API-->>C: Reject as forbidden
            else Principal is an admin
                Au-->>API: Allowed
                Note over Au,A: The admin right alone gives no access to a project's plan. Reading or writing one takes a grant.
                API->>A: Run the administration use case
                alt Request only reads
                    A->>S: Read what was asked for
                    A-->>API: Result
                    API-->>C: Response, with a version tag for a single resource
                else Request stores
                    A->>S: Begin a transaction
                    A->>S: Read what the request changes
                    alt Change would leave no active admin with a usable key
                        A->>S: Roll back
                        A-->>API: Refused
                        API-->>C: Reject as removing the last admin
                        Note over C,S: Recovery is through the server's own CLI, which opens the database directly
                    else Update carries a version tag and the resource has changed
                        A->>S: Roll back
                        A-->>API: Version mismatch
                        API-->>C: Reject as changed since it was read
                    else Change allowed
                        A->>S: Write the change
                        A->>S: Commit
                        A-->>API: Result
                        API-->>C: Response
                    end
                end
            end
        end
    end

    Note over D,W: The processor runs inside the ralph serve process for every project, unless turned off, outside the request
    loop Poll the outbox of each project
        D->>S: Read events with deliveries that are due
        D->>W: Send the signed event, which names the principal
        alt Receiver accepts
            W-->>D: Success
            D->>S: Mark the delivery done
        else Receiver fails
            W-->>D: Error or timeout
            D->>S: Record the attempt and schedule a retry
        end
    end
```
