# Hosted request flow

A request to `ralph serve` from authentication and authorization to response, for project routes and administration routes, and the background delivery of webhooks from the event outbox. `GET /v1/health` and `GET /v1/openapi.yaml` need no key and are not shown. The MCP endpoint is shown under [MCP over HTTP](#mcp-over-http).

```mermaid
sequenceDiagram
    actor C as Client
    participant API as API server
    participant Au as Identity and access
    participant A as Application services and identity administration
    participant S as Store
    participant D as Inbox and outbox processor
    participant W as Webhook receiver

    C->>API: Request with a bearer API key
    API->>Au: Authenticate the key
    Au->>S: Look up the key and its principal
    alt Key missing, malformed, unknown, revoked or expired, or principal disabled
        Au-->>API: Rejected
        API-->>C: Reject as unauthenticated
    else Key valid
        Au-->>API: The principal

        alt The Ralph-Version header names a build that does not go with the server's
            API-->>C: Reject as a version mismatch
        else Route of a project's plan, under /v1/projects/{slug}/..., reading the project included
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
            else The project is archived, and the request changes it
                Au-->>API: Refused
                API-->>C: Reject as archived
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
                    alt Change carries an If-Match tag and the resource has changed
                        A->>S: Roll back
                        A-->>API: Version mismatch
                        API-->>C: Reject as changed since it was read
                    else Delete, archive or convert of work with a claimed milestone
                        A->>S: Roll back
                        A-->>API: Claimed
                        API-->>C: Reject as claimed, naming the holder
                    else Change allowed
                        A->>S: Write rows scoped to the project
                        A->>S: Insert events into the outbox, naming the principal who made the change
                        A->>S: Commit
                        A-->>API: Result
                        API-->>C: Response
                    end
                end
            end

        else Administration route: projects and their repository records, principals, keys and grants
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
                    else Change carries an If-Match tag and the resource has changed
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
    Note over D,W: It also updates cards and issues, embeds queued text and runs the card jobs requested through the API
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

## MCP over HTTP

A `POST` to `/projects/{slug}/mcp` on `ralph serve`, on the same listener as the API. There are no MCP sessions. Each request is authenticated and authorized by itself and gets a server built from the current grant, and the server sends nothing to the client on its own. As for the API, a `Ralph-Version` header that does not go with the server is refused; MCP clients send none, so the diagram leaves it out.

```mermaid
sequenceDiagram
    actor C as MCP client
    participant API as API server
    participant Au as Identity and access
    participant M as MCP server for the request
    participant A as Application services
    participant S as Store

    C->>API: POST to /projects/{slug}/mcp with a bearer API key
    alt Host name neither loopback nor listed in the server's settings, or a cross-origin browser request
        API-->>C: Refuse
    else Host name and origin allowed
        API->>Au: Authenticate the key
        Au->>S: Look up the key and its principal
        alt Key missing, malformed, unknown, revoked or expired, or principal disabled
            Au-->>API: Rejected
            API-->>C: Reject as unauthenticated
            Note over C,S: The key is checked on every request, so one revoked since the last request is rejected here
        else Key valid
            Au-->>API: The principal
            API->>Au: Authorize the principal for the project in the path
            Au->>S: Look up the project and the grant
            alt Project does not exist, or the principal has no grant on it
                Au-->>API: No project to show
                API-->>C: Reject as not found, the same answer for both, so existence is not revealed
            else Grant held
                Au-->>API: The project and the role granted on it
                alt Write grant, and the project is not archived
                    API->>M: Build a server with the read and write tools
                else Read-only grant, or the project is archived
                    API->>M: Build a server with the read tools only
                end
                Note over M: Tools that need a checkout are not registered
                API->>M: Pass on the MCP message
                opt The message calls a tool that the server registers
                    M->>A: Run the use case for the project, with the principal as actor
                    A->>S: Read or write rows scoped to the project
                    A-->>M: Result
                end
                M-->>API: MCP response
                API-->>C: Plain JSON response
            end
        end
    end
```
