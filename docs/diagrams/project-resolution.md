# Project resolution

How a request becomes a project: local use, a hosted request, and a connected clone. MCP over HTTP is planned and not built. `ralph connect` is not shown: it is what sets up and approves a connection. Administration routes of the API act on the server and need an administrator, not a grant.

```mermaid
flowchart TD
    subgraph local["Local: a repository using its configured database"]
        l1["Command or stdio MCP started in the repository"] --> l2["Find the nearest .ralph directory above the working directory"]
        l2 --> conn{"remote.url set?"}
        conn -- no --> driver{"storage.driver?"}
        driver -- sqlite --> l3{"Project exists in the database?"}
        l3 -- no --> l4["Create the implicit project and bind this repository to it as its primary repository"]
        l3 -- yes --> l5["Use that project"]
        l4 --> l5
        driver -- postgres --> p1{"storage.postgres.project set?"}
        p1 -- no --> p2["Fail naming storage.postgres.project, for every command that works in a project, ralph init included"]
        p1 -- yes --> p3{"A project has that slug?"}
        p3 -- yes --> l5
        p3 -- no --> p4{"Is the command ralph init?"}
        p4 -- yes --> p5["Create the project and bind this repository to it as its primary repository"]
        p4 -- no --> p6["Fail naming storage.postgres.project and ralph init"]
        p5 --> l5
    end

    subgraph hosted["Hosted: an API request"]
        h1["Request to /v1/projects/{slug}/... with an API key"] --> h2{"API key valid?"}
        h2 -- no --> h3["Reject: unauthenticated"]
        h2 -- yes --> h4["Resolve the key to its principal"]
        h4 --> h5{"Principal has access to the project named in the path?"}
        h5 -- no --> h6["Reject: not found, the same for no project and no grant"]
        h5 -- yes --> h7["Use that project"]
    end

    subgraph remote["Connected clone: a checkout bound to a hosted project"]
        r1{"This machine approved the URL and key variable?"}
        r1 -- no --> r2["Fail naming ralph connect"]
        r1 -- yes --> r3{"Variable named by remote.key_env set?"}
        r3 -- no --> r4["Fail naming the variable"]
        r3 -- yes --> r5["Call the API at /v1/projects/{remote.project}/..., opening no local database"]
    end

    conn -- yes --> r1
    r5 --> h1
    l5 --> scope["Every application call carries the project, and every store query is scoped to it"]
    h7 --> scope
```

In a connected clone that fails one of these checks, `ralph mcp` still starts, outside a loop's session, and each tool call reports the reason.
