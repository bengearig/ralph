# Plan export, import and rebuild flow

How a plan travels between local clones as files: `ralph plan export` writes it, Git carries it, `ralph plan import` merges it, conflicts are settled by the person, `ralph plan rebuild` restores it into an empty database, and `ralph plan status` reports which side lags.

```mermaid
sequenceDiagram
    actor P as Person
    participant C as CLI
    participant A as Application services
    participant S as Store
    participant F as Plan files (.ralph/plan/ in the working tree)
    participant G as Git
    participant N as Notifiers (webhooks, cards, issue write-back, search index)

    Note over P,N: Export
    P->>C: ralph plan export
    C->>A: Export the plan
    A->>S: Read the plan
    Note over A,S: The per-clone git record, events, chunks, and delivery state are left out
    S-->>A: Plan resources
    A->>F: Read the file of each resource and the export counters
    A->>S: Read the sync base and the seen counters from plan_sync_base
    Note over A: For each resource compare the file on disk, the sync base, and what the database would write
    Note over A: The files are stale when a counter in them is below the one seen
    alt The files are stale, a resource file differs from the database, and --force is not given
        A-->>C: Refuse and name the stale stores
        C-->>P: Nothing written, update the checkout, exit 3
    else A file holds a change the database has not imported (it differs from both the base and the database) and --force is not given
        A-->>C: Refuse and list the files
        C-->>P: Nothing written, run ralph plan import first, exit 3
    else No such file, or --force is given
        opt Without --dry-run
            A->>F: Raise this clone's counter when a resource file is added, changed, or removed
            A->>F: Write one file per resource named by stable ID
            A->>F: Remove the files of deleted resources
            A->>S: Record each file's text and the counter in plan_sync_base
            Note over A,F: Export also writes this clone's own ID file under .ralph/plan/ids/ and never touches another clone's. An ID file is not subject to the unimported-change check
        end
        A-->>C: Files added, changed, and removed
        C-->>P: Print the report (with --dry-run only the report is printed)
    end

    Note over P,N: Share
    P->>G: Commit the plan files and push
    G->>G: Another clone pulls the commits
    Note over P,G: ralph never runs git here

    Note over P,N: Import (in the other clone)
    P->>C: ralph plan import
    C->>A: Import the plan
    A->>F: Read the files and the export counters
    A->>S: Read the sync base and the seen counters from plan_sync_base
    A->>S: Read the local plan
    alt The files are stale, a resource file differs from the database, and --allow-stale is not given
        A-->>C: Refuse and name the stale stores
        C-->>P: Nothing applied, update the checkout, exit 3 (--dry-run still lists the changes)
    end
    loop Each resource, comparing base, local, and incoming
        alt Unchanged on both sides
            Note over A: Nothing to do
        else Changed on one side only
            Note over A: Take that side
        else Added on one side
            Note over A,S: Add it with a local display ID, and record the other clones' display IDs in origin_ids, read by the services from every clone's ID file under .ralph/plan/ids/
        else Deleted in the files and the local copy equals the base
            Note over A: Delete it through the service guards
        else Only times that each clone records for itself differ, such as merged_at or a source's checked_at
            Note over A: Settle by time, with no conflict
        else Changed on both sides to different values, or deleted against a local edit, or a delete is refused
            Note over A,S: A conflict, reported, left as it is locally, and its base is not advanced
        end
    end
    A->>S: Begin a transaction
    A->>S: Apply the changes through the services
    A->>S: Insert domain events into the event outbox
    A->>S: Advance the base for every applied resource, and record the seen counters
    A->>S: Commit
    A->>N: Events and the search index follow the changes
    A-->>C: Changes and conflicts
    C-->>P: Print the changes and the conflicts, exit 0, or exit 3 when conflicts remain

    Note over P,N: Settle a conflict
    alt Edit locally
        P->>C: The usual update commands on the resource
        C->>A: Update the resource
        A->>S: Write the change in a transaction
    else Take the incoming value
        P->>C: ralph plan import --take theirs
        C->>A: Apply the incoming value through the service
        A->>S: Write the change and advance the base
        A->>N: Events and the search index follow
    else Keep the local value
        P->>C: ralph plan import --take ours
        C->>A: Keep the local value
        A->>S: Write the incoming file text to plan_sync_base
        Note over A,F: The next export publishes it
    end

    Note over P,N: Rebuild
    opt In an empty database
        P->>C: ralph plan rebuild
        C->>A: Rebuild the plan from the files
        alt The database already holds a plan
            A-->>C: Refuse
            C-->>P: Nothing changed
        else The database is empty
            A->>F: Read the files
            A->>S: Begin a transaction
            A->>S: Load the files through the restore path
            A->>S: Verify the loaded plan against the files
            A->>S: Write the base and the counters to plan_sync_base
            A->>S: Commit
            Note over A,N: No events are emitted
            A-->>C: Plan restored
            C-->>P: Next step is ralph index --rebuild
        end
    end

    Note over P,N: Status
    P->>C: ralph plan status (or ralph status)
    C->>A: Compare the plan
    A->>F: Read the files
    A->>S: Read the database and the base
    alt The files are stale and differ
        A-->>C: Update the checkout
    else The files lag the database
        A-->>C: Run ralph plan export
    else The database lags the files
        A-->>C: Run ralph plan import
    else Both lag
        A-->>C: Import first, then export
    else Neither lags
        A-->>C: In step
    end
    C-->>P: Print the state
```
