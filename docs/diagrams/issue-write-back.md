# Issue write-back

How a linked initiative's progress reaches its issue: the pull request cross-link, merges recorded by `ralph sync`, the status comment, drift checking, and closing the issue.

```mermaid
sequenceDiagram
    participant D as Delivery
    participant Y as ralph sync
    participant G as Git (remote and local repository)
    participant A as Application services
    participant S as SQLite store
    participant P as Processor
    participant H as Pull request host
    participant T as Issue tracker (GitHub Issues)

    D->>H: Open the milestone's pull request
    Note over D,H: The pull request body includes a line referring to the issue
    D->>A: Record the pull request on the milestone
    A->>S: Begin a transaction
    A->>S: Write the pull request link
    A->>S: Insert domain events into the event outbox
    A->>S: Commit

    Note over Y,G: ralph sync recognises merges from git and does not ask the pull request host
    Y->>G: Fetch the base branch
    G-->>Y: Updated base branch
    Y->>G: Check each recorded milestone branch against the base branch
    Note over Y,G: Merged by ancestry; a squash or rebase merge by task trailers or patch identity
    G-->>Y: Merged or not
    Y->>A: Record each merge found
    A->>S: Begin a transaction
    A->>S: Mark the milestone merged
    A->>S: Insert domain events into the event outbox in the same transaction
    A->>S: Commit

    Note over P,T: The processor runs outside the change that queued the events
    loop Drain the outbox
        P->>S: Read outbox items that are due
        loop Each initiative with a source
            P->>T: Upsert the initiative's status comment, listing milestones with status and pull request link
            alt Delivery succeeds
                T-->>P: Comment created or replaced
                P->>T: Read the issue
                T-->>P: Title, body, state, URL, and revision marker
                P->>S: Compare the current hash with the last reviewed hash and store the drift state
            else Delivery fails
                T-->>P: Error or unreachable
                P->>S: Keep the item queued and record its error
                Note over P,S: The change that caused the event still completed
            end
        end
        opt Every initiative sourced from the issue has merged its last milestone
            P->>T: Close the issue through the issue tracker port
            alt Delivery succeeds
                T-->>P: Issue closed
                P->>S: Mark the item done
            else Delivery fails
                T-->>P: Error or unreachable
                P->>S: Keep the item queued and record its error
                Note over P,S: The merge that caused it is still recorded
            end
        end
    end
```
