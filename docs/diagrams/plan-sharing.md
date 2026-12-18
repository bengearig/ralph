# Plan sharing

The three ways clones share one plan, and how IDs stay distinguishable.

```mermaid
flowchart TB
    subgraph hostedroute["Hosted ralph"]
        ha["Clone A in remote mode"] --> hapi["Hosted API with API keys"]
        hb["Clone B in remote mode"] --> hapi
        hapi --> hpg[("Postgres store: one plan for the project")]
    end

    subgraph exportroute["Committed export"]
        ea["Clone A: local database"] -- export --> files["Tracked plan files in git"]
        files -- import --> eb["Clone B: local database"]
        eb -- export --> files
        files --> merge["On import: match resources by stable unique ID, renumber display IDs for the importing database, and report conflicts instead of overwriting"]
    end

    subgraph pathroute["Shared database path"]
        pa["Clone A"] --> pdb[("One shared SQLite file")]
        pb["Clone B"] --> pdb
        pdb --- pl["File locking and the store identifier keep concurrent use safe"]
    end

    ids["IDs stay distinguishable: the store identifier on each database, and a stable unique ID on every exported resource"]
    hostedroute ~~~ ids
    exportroute ~~~ ids
    pathroute ~~~ ids
```
