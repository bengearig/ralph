# Project resolution

How a request becomes a project: local use, a hosted request, and remote mode. Remote mode, MCP over HTTP, and project selection with the postgres storage driver are planned and not built. Administration routes of the API act on the server and need an administrator, not a grant.

```mermaid
flowchart TD
    subgraph local["Local: a repository using its configured database"]
        l1["Command or stdio MCP started in the repository"] --> l2["Find the nearest .ralph directory above the working directory"]
        l2 --> driver{"storage.driver?"}
        driver -- sqlite --> l3{"Project exists in the database?"}
        l3 -- no --> l4["Create the implicit project and bind this repository to it as its primary repository"]
        l3 -- yes --> l5["Use that project"]
        l4 --> l5
        driver -. "postgres (planned)" .-> p1{"storage.postgres.project set?"}
        p1 -. no .-> p2["Fail naming storage.postgres.project, for every command, ralph init included"]
        p1 -. yes .-> p3{"A project has that slug?"}
        p3 -. yes .-> l5
        p3 -. no .-> p4{"Is the command ralph init?"}
        p4 -. yes .-> p5["Create the project and bind this repository to it as its primary repository"]
        p4 -. no .-> p6["Fail naming storage.postgres.project and ralph init"]
        p5 -.-> l5
    end

    subgraph hosted["Hosted: an API request"]
        h1["Request to /v1/projects/{slug}/... with an API key"] --> h2{"API key valid?"}
        h2 -- no --> h3["Reject: unauthenticated"]
        h2 -- yes --> h4["Resolve the key to its principal"]
        h4 --> h5{"Principal has access to the project named in the path?"}
        h5 -- no --> h6["Reject: not found, the same for no project and no grant"]
        h5 -- yes --> h7["Use that project"]
    end

    subgraph remote["Remote mode (planned): a local clone bound to a hosted project"]
        r1["Command or stdio MCP started in the clone"] --> r2["Read the hosted URL, the project slug, and the API key variable name from local configuration"]
        r2 --> r3["Read the API key from that environment variable"]
        r3 --> r4["Call the hosted API at /v1/projects/{slug}/..."]
    end

    r4 --> h1
    l5 --> scope["Every application call carries the project, and every store query is scoped to it"]
    h7 --> scope
```
