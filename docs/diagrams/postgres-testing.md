# Postgres testing

How the tests that need a Postgres server run, locally and in CI, and what happens when no server is given.

```mermaid
flowchart TD
    subgraph locally["Local"]
        dev(["Developer"]) --> choice{"Run the Postgres tests?"}
        choice -- yes --> script["scripts/test-postgres.sh starts a pgvector/pgvector:pg16 container,<br/>or reuses it, and prints its URL"]
        script --> export["Set RALPH_TEST_POSTGRES_URL to that URL"]
        choice -- no --> noset["Leave RALPH_TEST_POSTGRES_URL unset"]
    end

    subgraph ci["CI"]
        job["Job that runs the tests"] --> service["Service container: pgvector/pgvector:pg16"]
        service --> vars["Set RALPH_TEST_POSTGRES_URL to the service<br/>and RALPH_TEST_REQUIRE_POSTGRES=1"]
    end

    export --> gotest["go test"]
    noset --> gotest
    vars --> gotest

    subgraph package["Each test package that needs Postgres"]
        main["internal/store/postgres/postgrestest reads<br/>RALPH_TEST_POSTGRES_URL once per test process"] --> set{"URL set?"}
        set -- yes --> schema["Each test gets a schema of its own,<br/>or for a few a database"]
        schema --> run["The test, such as a store conformance case,<br/>runs in it"]
        run --> drop["Drop it"]
        set -- no --> required{"RALPH_TEST_REQUIRE_POSTGRES=1?"}
        required -- yes --> fail["The Postgres tests fail"]
        required -- no --> skip["The Postgres tests skip with a message"]
    end

    gotest --> main
```
