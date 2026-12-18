# Issue tracker port

The issue tracker port, its three operations, the GitHub Issues adapter behind it, and the part of the application that calls each operation.

```mermaid
flowchart LR
    recv["Receive"]
    proc["Event processor"]

    subgraph itp["Issue tracker port, separate from the task manager port"]
        op1["Read an issue"]
        op2["Upsert the status comment"]
        op3["Close an issue"]
    end

    subgraph tmp["Task manager port"]
        tm["Cards mirrored outward"]
    end

    gh["GitHub Issues adapter"]

    recv --> op1
    proc --> op2
    proc --> op3
    op1 --> gh
    op2 --> gh
    op3 --> gh
    proc -.-> tm
```
