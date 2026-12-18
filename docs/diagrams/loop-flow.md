# Loop flow

One loop run for a milestone: the pre-checks, the per-task iterations, and the ways it ends. Running an initiative repeats this for each milestone in order.

```mermaid
flowchart TD
    s0(["ralph loop for a milestone"]) --> lock{"Project loop lock free?"}
    lock -- no --> refuse["Refuse and report why, changing nothing"]
    lock -- yes --> c1

    subgraph checks["Pre-checks, in order"]
        c1{"Milestone and its initiative not archived?"}
        c2{"Every milestone dependency merged?"}
        c3{"Branch matches the recorded git state, with no drift?"}
        c4{"Local base branch not stale?"}
        c5{"At least one TODO task?"}
        c1 -- yes --> c2
        c2 -- yes --> c3
        c3 -- yes --> c4
        c4 -- yes --> c5
    end

    c1 -- no --> refuse
    c2 -- no --> refuse
    c3 -- no --> refuse
    c4 -- no --> refuse
    c5 -- no --> refuse
    c5 -- yes --> prep["Create or adopt the milestone branch and record its base commit"]
    prep --> pick

    subgraph iteration["One iteration"]
        pick["Take the next TODO task by position"] --> mark["Mark the task IN_PROGRESS"]
        mark --> exec

        subgraph executor["Executor port"]
            exec["Hand the task to the executor"]
            local["Local process executor"]
            hosted["Hosted worker executor, future"]
            exec --> local
            exec -.-> hosted
        end

        local --> session["Fresh headless harness session: read the task and documents, edit, run the tests"]
        hosted -.-> session
        session --> verified{"Acceptance criteria verified and task marked DONE?"}
        verified -- yes --> commit["Commit with the task trailer and record the commit and branch head"]
        verified -- no --> fail["Return the task to TODO, add one to its failure count, add an iteration note, and stash unfinished changes"]
    end

    commit --> more{"More TODO tasks?"}
    more -- yes --> pick
    more -- no --> finish
    fail --> stall{"Failure count reached the stall threshold?"}
    stall -- yes --> block["Move the task to BLOCKED with a reason and stop to ask for help"]
    stall -- no --> limit{"Iteration or budget limit reached?"}
    limit -- yes --> halt["Stop with all work recorded"]
    limit -- no --> pick
    block --> finish
    halt --> finish
    finish["Return to the starting branch, release the lock, and report"]
```
