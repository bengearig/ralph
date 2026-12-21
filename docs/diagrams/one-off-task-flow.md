# One-off task flow

The whole life of a one-off task, from `ralph task quick` to merge, with the issue path marked and the conversion to an initiative at the end.

```mermaid
sequenceDiagram
    actor P as Person
    participant H as Agent harness
    participant I as CLI or stdio MCP
    participant A as Application services
    participant S as SQLite store
    participant G as Git
    participant R as Pull request host
    participant T as Issue tracker

    Note over P,T: Create
    P->>I: ralph task quick with a title, a description, and acceptance criteria
    H->>I: Same command, from the Receive workflow
    I->>A: Create the one-off
    A->>S: Begin a transaction
    A->>S: Insert an implicit initiative, its implicit milestone, and the task already TODO
    A->>S: Commit
    A-->>I: Task ID
    I-->>P: Print only the task ID
    Note over I,S: The implicit parents are never named or shown

    opt Created from an issue, needs the issue tracker milestones
        P->>I: ralph task quick with an issue reference instead of the detail
        I->>A: Create the one-off from the issue
        A->>T: Read the issue through the issue tracker port
        T-->>A: Title, body, state, URL, and revision marker
        Note over A,S: The task's description is taken from the issue
        A->>S: Insert the INITIATIVE_SOURCE row on the implicit initiative
    end

    Note over P,T: Loop
    P->>I: ralph loop with the task ID
    I->>A: Plan the loop
    A->>S: Find the task's milestone
    A->>G: Create a branch named from the task ID
    Note over A,G: Drift, reconcile, and the loop lock behave as for any milestone
    A->>S: Mark the task IN_PROGRESS
    A->>H: Start a fresh headless session with the task
    H->>I: Read the task and documents over MCP
    H->>G: Edit files and run the tests
    H->>I: Record notes and mark the task DONE
    A->>G: Commit with the task trailer
    A->>S: Record the commit

    Note over P,T: Pull request
    P->>I: ralph pr create with the task ID
    I->>A: Check readiness and drift
    A->>G: Push the branch
    A->>R: Open the pull request
    A->>S: Record the pull request on the implicit milestone
    opt Created from an issue
        Note over A,R: The pull request body refers to the issue
    end

    Note over P,T: Merge
    P->>R: Review and merge
    P->>I: ralph sync
    I->>A: Record merges
    A->>G: Fetch the base branch and check the branch against it
    Note over A,G: Merged by ancestry, task trailer, or patch identity
    G-->>A: Merged
    A->>S: Mark the implicit milestone merged and queue domain events
    I-->>P: Merge reported by task ID
    opt Created from an issue
        A->>T: Processor updates the status comment
        A->>T: Close the issue once its last milestone has merged
    end

    alt The one-off needs more than one task
        P->>I: ralph task convert with the task ID
        I->>A: Convert the one-off
        A->>S: Clear the implicit marker on the initiative
        A-->>I: Task ID and the IDs of the initiative and milestone
        I-->>P: Print the task ID and the IDs of the initiative and milestone that are now real
        Note over A,S: The task keeps its ID, notes, commit, and source link, and the initiative and the milestone keep the titles they had, to be renamed with the usual update commands
        Note over P,S: Conversion is one way
        P->>I: The usual milestone and task commands now apply
    else The one-off stays a single task
        Note over P,S: Nothing changes and the parents stay hidden
    end
```
