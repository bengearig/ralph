# Task state machine

How a task moves between statuses, and how a milestone's status follows from its tasks.

## Task statuses

```mermaid
stateDiagram-v2
    [*] --> PROPOSED
    PROPOSED --> TODO: articulated
    PROPOSED --> CANCELLED
    TODO --> IN_PROGRESS: loop picks it up
    TODO --> PROPOSED: needs more articulation
    TODO --> CANCELLED
    IN_PROGRESS --> DONE: criteria verified
    IN_PROGRESS --> TODO: iteration failed, failure count plus one
    IN_PROGRESS --> BLOCKED: needs a human
    IN_PROGRESS --> BLOCKED: stall threshold reached
    IN_PROGRESS --> PROPOSED: kickback
    BLOCKED --> TODO
    BLOCKED --> PROPOSED
    BLOCKED --> CANCELLED
    DONE --> TODO: reopened by reconcile
    DONE --> [*]
    CANCELLED --> [*]
```

Guards:

- Moving to TODO requires a non-empty description and non-empty acceptance criteria.
- Moving to BLOCKED requires a reason.
- Stall Statute: when a failed iteration would bring a task's failure count to the stall threshold, the task moves to BLOCKED instead of TODO, with a recorded reason.
- Only the loop moves a task to IN_PROGRESS.
- DONE returns to TODO only through reconcile, which requires a reason, resets the failure count, clears the blocked reason, and clears the recorded commit. No ordinary status change leaves DONE.
- DONE and CANCELLED tasks cannot be edited.
- A status change made with a reason is recorded as a task note. A move to BLOCKED, or back to PROPOSED from a later state, is a kickback.

## Milestone status

A milestone's status is derived from its tasks and never stored. The checks run top to bottom and the first match wins.

```mermaid
flowchart TD
    tasks["A milestone's tasks"] --> c1{"No tasks?"}
    c1 -- yes --> m_empty["EMPTY"]
    c1 -- no --> c2{"Every task CANCELLED?"}
    c2 -- yes --> m_cancelled["CANCELLED"]
    c2 -- no --> c3{"Every task DONE or CANCELLED,<br/>and at least one DONE?"}
    c3 -- yes --> m_done["DONE"]
    c3 -- no --> c4{"Any task BLOCKED?"}
    c4 -- yes --> m_blocked["BLOCKED"]
    c4 -- no --> c5{"Any task IN_PROGRESS, or some DONE<br/>and others remaining?"}
    c5 -- yes --> m_inprogress["IN_PROGRESS"]
    c5 -- no --> c6{"Any task PROPOSED?"}
    c6 -- yes --> m_articulating["ARTICULATING"]
    c6 -- no --> m_ready["READY: every remaining task is TODO"]
```
