# Issue drift

How ralph detects that a source issue's text has changed since it was last reviewed, from an on-demand command or a write-back pass. Equal text clears a flagged drift, and a flagged drift can also be cleared in the two ways that follow it: revising the brief through Receive, or accepting the difference.

```mermaid
flowchart TD
    O["Explicit on-demand command"] --> R["Read the issue's current title and body from the tracker"]
    W["Write-back pass: the processor has read the issue while updating it"] --> H
    R --> U{"Tracker reachable?"}
    U -- "No, unreachable" --> E["Fail with a clear error and do not pass silently"]
    U -- Yes --> H["Hash the issue's current title and body"]
    H --> Q{"Equal to the stored reviewed hash?"}

    Q -- Equal --> T1["Record the check time"]
    T1 --> F1{"Drift already flagged?"}
    F1 -- Yes --> C["Clear the drift flag and note that it did"]
    F1 -- No --> N["No drift"]

    Q -- Different --> T2["Record the check time"]
    T2 --> F2{"Drift already flagged?"}
    F2 -- No --> S["Set the drift flag"]
    F2 -- Yes --> K2["Keep the flag and its first-flagged time"]
    S --> B["The brief is never changed"]
    K2 --> B

    B --> D["Flagged drift awaits the user's decision"]

    D --> V["Revise the brief through Receive"]
    D --> A["Accept the difference"]
    V --> V1["Take a new snapshot of the issue as the brief"]
    V1 --> X["Clear the drift flag"]
    A --> A1["Record the issue's current hash as reviewed and keep the brief"]
    A1 --> X
```
