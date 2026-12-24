# Plan sharing

The three ways clones share one plan, and how IDs stay distinguishable.

```mermaid
flowchart TB
    subgraph hostedroute["Hosted ralph"]
        ha["Connected clone A"] --> hapi["Hosted API with API keys"]
        hb["Connected clone B"] --> hapi
        hapi --- hclaim["A clone claims a milestone while its loop runs it, and another is refused"]
        ha -- "milestone branches, pushed after each task by default" --> hgit[("Git remote")]
        hgit -- "fetched before the milestone is worked" --> hb
        hapi --> hpg[("SQLite on the server's disk, or a Postgres database holding several projects: one plan per project")]
    end

    subgraph exportroute["Committed export"]
        subgraph clonea["Clone A"]
            ea[("Local database")]
            ebasea["sync base: the plan as last exported or imported"]
            ea --- ebasea
        end
        subgraph cloneb["Clone B"]
            eb[("Local database")]
            ebaseb["sync base: the plan as last exported or imported"]
            eb --- ebaseb
        end
        files["Tracked plan files in .ralph/plan/: one text file per resource, named by stable ID"]
        idfile["ID file per clone: .ralph/plan/ids/{store identifier}.md maps each display ID to a stable ID, written only by its own clone, so clones never conflict on it. Resource files carry no display ID"]
        empty[("Empty database: no events, then index --rebuild")]
        merge["Three-way merge by stable ID against the sync base. A field changed on both sides is a conflict that is reported and left local, exit code 3, settled by editing or --take theirs or ours. Deletes apply through the service guards. Display IDs are renumbered and the other clones' IDs from their ID files are kept as origin IDs. Applied through the service so events and the search index follow"]
        travels["Travels: plan, task statuses, pull request record, merged state, card records, issue source link. Stays local: branch and commit records, events, search index, runs, delivery state, sync base"]

        ea -- "ralph plan export" --> files
        files -- "ralph plan import" --> eb
        eb -- "ralph plan export" --> files
        files -- "ralph plan rebuild" --> empty
        clonea -- "commit, push, pull" --- files
        cloneb -- "commit, push, pull" --- files
        files --> merge
        files --- travels
        files --- idfile
    end

    subgraph pathroute["Shared database path"]
        pa["Clone A"] --> pdb[("One shared SQLite file")]
        pb["Clone B"] --> pdb
        pdb --- pscope["For several checkouts on one machine. A network share or synced folder is refused with an explanation"]
        pdb --- pid["The store identifier is checked when a checkout opens the file"]
        pdb --- pl["File locking keeps concurrent use safe, and the loop lock lives with the database"]

        pc["Clone A"] --> pgdb[("One shared Postgres database, several projects")]
        pd["Clone B"] --> pgdb
        pgdb --- pgid["The store identifier is checked when a checkout opens the database"]
        pgdb --- pgscope["Each checkout names its project with storage.postgres.project. For one machine or people who coordinate"]
        pgdb --- pglock["A database lock serializes writes. The loop lock is a file in the .ralph directory and does not stop a second machine"]
    end

    ids["IDs stay distinguishable: the store identifier on each database, a stable unique ID on every exported resource, and the origin ID recorded on an imported resource"]
    hostedroute ~~~ ids
    exportroute ~~~ ids
    pathroute ~~~ ids
```
