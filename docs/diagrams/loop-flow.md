# Loop flow

One loop run for a milestone, from the pre-checks through the per-task iterations to the ways it ends, and how an initiative run drives its milestones in order.

## One milestone

```mermaid
flowchart TD
    s0(["ralph loop for a milestone"]) --> lock{"Project loop lock free?"}
    lock -- no --> refuse["Refuse and report why, changing nothing"]
    lock -- yes --> c1

    subgraph checks["Pre-checks, in order"]
        c1{"Milestone and its initiative not archived?"}
        c2{"Every milestone dependency merged?"}
        c3{"Branch matches the recorded git state, with no drift?"}
        c4{"Local repository base not stale?"}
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
    c5 -- yes --> catch{"Initiative has a branch, and the milestone branch is new or unstarted?"}
    catch -- no --> prep
    catch -- yes --> moved{"Initiative branch against the repository base?"}
    moved -- "has every base commit" --> prep
    moved -- "only behind" --> forward["Fast-forward the initiative branch"]
    moved -- diverged --> refuse
    forward --> prep
    prep["Create or adopt the milestone branch from the initiative branch if there is one, else the repository base, and record its base commit"]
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
        session --> suggest["Read the task's notes and report each new SUGGESTION; warn if they cannot be read"]
        suggest --> verified{"Acceptance criteria verified and task marked DONE?"}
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
    finish["Return to the starting branch, release the lock, and report, listing the run's suggestions"]
```

In a connected clone with `remote.push_after_task` true, a run pushes the milestone branch before its first task if an earlier run left commits unpushed, and again after each task commit is recorded. A failed push stops the run for a person, keeping the commit. A run with no `TODO` task but an unpushed commit goes on to push it.

A connected clone's run also claims the milestone on the server after taking the lock, and releases the claim when it ends. It reports what an earlier run could not before it prepares the branch. See [connected clones](../architecture.md#connected-clones).

A run that ends early, such as an interrupted one or one whose session cannot reach ralph's tools, lists its suggestions too.

## Work a session finds

The iteration prompt tells a session what to do with work beyond its task.

```mermaid
flowchart TD
    found(["A session finds other work"]) --> fix{"A requirement or genuine bug, needing no discussion, that fits this iteration?"}
    fix -- yes --> now["Fix and verify it, and say so in a NOTE on the task"]
    fix -- no --> required{"Required, needing no discussion, but too big?"}
    required -- yes --> oneoff{"One-off loop?"}
    oneoff -- no --> create["Create a task in the looped milestone, and block the current task if it cannot finish without it"]
    oneoff -- yes --> blocked["Mark the current task BLOCKED"]
    required -- no --> decide{"Needs discussion or approval, and the current task cannot finish without it?"}
    decide -- yes --> blocked2["Mark the current task BLOCKED, stating what has to be decided"]
    decide -- no --> suggestion["Add a SUGGESTION note to the current task, and create nothing"]
    suggestion --> person(["The loop reports it for a person to go through"])
```

"Required" means required by the looped milestone, or by the task in a one-off loop.

## What a session may create

The loop sets `RALPH_LOOP_SESSION` on each session's harness process, naming the store, the looped milestone and whether it is a one-off. The `ralph mcp` server and CLI commands that the session starts inherit it, and the service, or in a connected clone the API client, limits what they create in that store only. Other stores, such as one in a temporary repository, and processes outside a session are not limited.

```mermaid
flowchart TD
    create(["A session asks ralph to create something"]) --> same{"Session marker names this store?"}
    same -- no --> allow["Create it"]
    same -- yes --> what{"What is it?"}
    what -- "document or note" --> allow
    what -- "task in the looped milestone" --> oneoff{"One-off loop?"}
    oneoff -- no --> allow
    oneoff -- yes --> deny
    what -- "one-off task, task in another milestone, milestone or initiative" --> deny["Refuse, storing nothing, and say what to do instead"]
```

Converting a one-off into an initiative is refused too. Task updates and status changes are not limited.

## An initiative

`ralph loop --initiative` runs one milestone per invocation. With `--merge` it carries on until the initiative is complete or something stops it. The initiative branch is not pushed.

```mermaid
flowchart TD
    i0(["ralph loop --initiative"]) --> stale{"Local repository base not stale?"}
    stale -- no --> stopped
    stale -- yes --> read["Read every milestone's state, judging merged against the initiative branch if there is one, else the repository base"]
    read --> first{"First milestone neither merged nor cancelled?"}
    first -- none --> complete(["Complete: exit 0"])
    read -- "step limit reached" --> failed
    first -- "blocked, waiting or not ready" --> stopped
    first -- ready --> mode{"With --merge?"}
    first -- "DONE, not merged" --> mergemode{"With --merge?"}

    mergemode -- no --> stopped
    mergemode -- yes --> empty{"No commits on its branch and commit per task off?"}
    empty -- yes --> stopped
    empty -- no --> ensuremerge

    mode -- no --> single["Run the milestone loop once"]
    single --> ran(["Exit with the run's result"])
    mode -- yes --> ensurerun

    subgraph chain["With --merge: run or merge, then read again"]
        ensurerun{"Initiative branch ready, creating it now if none is recorded?"}
        ensuremerge{"Initiative branch ready, creating it now if none is recorded?"}
        run["Run the milestone loop"]
        done{"Milestone DONE?"}
        merge{"Fast-forward the initiative branch to the milestone branch, without switching the checkout"}

        ensurerun -- yes --> run
        run --> done
        ensuremerge -- yes --> merge
    end

    ensurerun -- no --> stopped
    ensuremerge -- no --> stopped
    done -- yes --> read
    done -- no --> stopped
    merge -- merged --> read
    merge -- refused --> stopped

    run -- "needs a person, including a diverged repository base" --> stopped
    run -- interrupted --> interrupted(["Interrupted: exit 130"])
    run -- "other error" --> failed(["Error: exit 1"])
    merge -- "other error" --> failed
    stopped(["Stopped for a person: report why and the fix, exit 3"])
```

The initiative branch is not ready, and nothing is created, when a milestone belongs to a repository other than the primary one, a milestone records a pull request that is not merged into the repository base, an unrecorded branch of that name has commits the repository base lacks, or the recorded branch is missing locally. An unrecorded branch without such commits is fast-forwarded to the repository base and adopted.

A dry run prints the milestones and the next step, and creates and changes nothing.
