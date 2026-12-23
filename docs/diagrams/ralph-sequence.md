# RALPH sequence

The whole method on the happy path, for local use, with a pull request per milestone or one for an initiative, and for a hosted deployment. Kickbacks are not shown.

## Local

```mermaid
sequenceDiagram
    actor P as Person
    participant H as Agent harness
    participant I as CLI or stdio MCP
    participant A as Application services
    participant S as SQLite store
    participant G as Git
    participant R as Pull request host

    Note over P,R: Receive
    P->>H: Brief
    H->>I: initiative_create with the brief verbatim
    I->>A: Create the initiative
    A->>S: Insert the initiative
    H->>P: High-level questions
    P->>H: Answers
    H->>I: doc_create, milestone_create, and task_create
    I->>A: Record decisions, milestones, and unplanned tasks
    A->>S: Insert documents, milestones, and PROPOSED tasks

    Note over P,R: Articulate
    H->>P: Questions about each task's details
    P->>H: Answers
    H->>I: task_update, then task_set_status TODO
    I->>A: Save the details and promote the task
    A->>S: Update the task, guarded by a description and acceptance criteria

    Note over P,R: Loop
    P->>I: ralph loop for a milestone
    I->>A: Plan the loop
    A->>S: Read the milestone and its TODO tasks
    A->>G: Create the milestone branch from the base
    loop For each TODO task in order
        A->>S: Mark the task IN_PROGRESS
        A->>H: Start a fresh headless session with the task
        H->>I: Read the task and documents over MCP
        H->>G: Edit files and run the tests
        H->>I: Record notes and mark the task DONE
        A->>G: Commit with the task trailer
        A->>S: Record the commit
    end

    Note over P,R: Pull request
    P->>I: ralph pr create for the milestone
    I->>A: Check readiness and drift
    A->>G: Push the branch
    A->>R: Open the pull request
    A->>S: Record the pull request

    Note over P,R: Human review
    P->>R: Review and merge
```

## Local, one pull request for the initiative

Receive and Articulate are as above.

```mermaid
sequenceDiagram
    actor P as Person
    participant H as Agent harness
    participant I as CLI or stdio MCP
    participant A as Application services
    participant S as SQLite store
    participant G as Git
    participant R as Pull request host

    Note over P,R: Loop and merge
    P->>I: ralph loop --initiative --merge
    I->>A: Plan the next step
    A->>S: Read the initiative and its milestones
    A->>G: Create the initiative branch from the repository base
    A->>S: Record the branch and its base commit
    loop For each milestone in order
        A->>G: Catch the initiative branch up with the repository base
        A->>G: Create the milestone branch from the initiative branch
        loop For each TODO task in order
            A->>S: Mark the task IN_PROGRESS
            A->>H: Start a fresh headless session with the task
            H->>I: Read the task, record notes, and mark it DONE
            H->>G: Edit files and run the tests
            A->>G: Commit with the task trailer
            A->>S: Record the commit
        end
        A->>G: Fast-forward the initiative branch to the milestone branch
    end

    Note over P,R: Pull request
    P->>I: ralph pr create for the initiative
    I->>A: Check readiness and drift
    A->>G: Push the initiative branch
    A->>R: Open the pull request
    A->>S: Record the pull request on each contained milestone

    Note over P,R: Human review
    P->>R: Review and merge

    Note over P,R: After the merge
    P->>I: ralph sync
    I->>A: Sync the repository base
    A->>G: Fetch and fast-forward the repository base
    A->>S: Record the milestones as merged
    A->>S: Clear the initiative's branch record
```

## Hosted

Remote mode and MCP over HTTP are planned and not built.

```mermaid
sequenceDiagram
    actor P as Person
    participant H as Agent harness
    participant L as CLI or stdio MCP in remote mode (planned)
    participant API as API server (HTTP MCP planned)
    participant Au as Identity and access
    participant A as Application services
    participant S as Store: SQLite (Postgres planned)
    participant G as Local git
    participant R as Pull request host

    Note over P,R: Receive and Articulate
    P->>H: Brief
    H->>API: MCP tool call with an API key (planned)
    API->>Au: Authenticate the key
    Au-->>API: The principal and its project access
    API->>A: Run the use case for the project
    A->>S: Write rows scoped to the project
    A-->>H: Structured result (planned)
    H->>P: Questions, then answers, repeated for each task

    Note over P,R: Loop
    P->>L: ralph loop for a milestone
    L->>API: Read the milestone and its TODO tasks
    L->>G: Create the milestone branch from the base
    loop For each TODO task in order
        L->>API: Mark the task IN_PROGRESS
        L->>H: Start a fresh headless session with the task
        H->>API: Read the task and documents over HTTP MCP (planned)
        H->>G: Edit files and run the tests
        L->>G: Commit with the task trailer
        L->>API: Record the commit and mark the task DONE
    end

    Note over P,R: Pull request
    P->>L: ralph pr create for the milestone
    L->>G: Push the branch
    L->>R: Open the pull request
    L->>API: Record the pull request

    Note over P,R: Human review
    P->>R: Review and merge
```
