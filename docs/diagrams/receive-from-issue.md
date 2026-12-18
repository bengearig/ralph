# Receive from an issue

How `ralph receive --issue <ref>` reads an issue, creates the initiative and its source link, and hands off to the harness for the Receive questions.

```mermaid
sequenceDiagram
    actor P as Person
    participant C as CLI
    participant A as Application services
    participant T as Issue tracker (GitHub Issues)
    participant S as SQLite store
    participant H as Agent harness

    P->>C: ralph receive --issue <ref>
    C->>A: Receive the issue
    A->>T: Read the issue through the issue tracker port

    alt The issue cannot be read: missing token, unreachable tracker, or no such issue
        T-->>A: Error
        A-->>C: Failure
        C-->>P: Clear error, nothing is created
    else The issue is read
        T-->>A: Title, body, state, URL, and revision marker
        Note over A,S: An issue that already sources another initiative is accepted
        A->>S: Insert the initiative with the issue's title, a blank line, and its body as the brief
        A->>S: Insert the INITIATIVE_SOURCE row with the snapshot hash
        S-->>A: Initiative and source link stored
        A-->>C: Initiative created
        C->>H: Hand off to the harness
        H->>P: Ask high-level questions, as in the Receive step
    end
```
