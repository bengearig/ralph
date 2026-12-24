# Testing

The suite is meant to stay fast enough to run before every commit. This page covers how to run it, how to see where the
time goes, and the conventions that keep it quick.

## Running tests

```sh
go test ./...                                # the whole suite
go test ./internal/config                    # one package
go test ./internal/config -run TestLoad      # tests whose name matches a regular expression
go test -race ./...                          # with the race detector
```

Tests that run `go build`, such as the release packaging tests, are skipped by `go test -short`.

Add `-count=1` to bypass the test cache, and `-v` to see each test's time. The race detector is several times slower,
so use it on the packages you changed while iterating and on everything before a pull request.

## PostgreSQL tests

The tests of the PostgreSQL store need a PostgreSQL 16 or later server with pgvector 0.8 or later. They read its
connection URL from `RALPH_TEST_POSTGRES_URL` and skip with a message when it is unset. With
`RALPH_TEST_REQUIRE_POSTGRES=1` they fail instead, which keeps a run that was meant to include them from passing
without them.

With Docker, `scripts/test-postgres.sh` starts a `pgvector/pgvector:pg16` container, or reuses the one it started
before, and prints its URL:

```sh
RALPH_TEST_POSTGRES_URL=$(scripts/test-postgres.sh) RALPH_TEST_REQUIRE_POSTGRES=1 \
    go test ./internal/store/postgres/...
```

Remove the container with `docker rm -f ralph-test-postgres`. For a server of your own, give the `postgres://` URL of a
superuser: the tests create databases and install the `vector` extension in them.

Each test works in a schema, or for a few in a database, of its own and drops it when it ends. The conformance test runs
the groups of `internal/store/storetest` that are listed in `internal/store/postgres/conformance_test.go`; add a group
there when its methods are written. A parity test compares the table and column names of the SQLite and PostgreSQL
schemas, so a new SQLite migration needs a matching PostgreSQL one. A difference that is meant to stay is listed in
`internal/store/postgres/parity_test.go`.

## The generated CLI reference

The pages under `docs/guide/reference` are generated from the command tree by a test in `internal/cli`, which fails
when a page is changed, missing or extra. After changing a command, a flag or its help text, rewrite them:

```sh
go test ./internal/cli -run Reference -update
```

## Seeing where the time goes

`scripts/slowest-tests.sh` runs `go test -count=1 -json` and prints the packages by elapsed time, then the slowest
top-level tests, then the wall time of the run as `Total wall: Ns`. It needs `jq`, takes `--race` to run with the race
detector, `-n COUNT` (default 15) and optional package arguments (default `./...`), and exits with the status of
`go test`.

```sh
scripts/slowest-tests.sh -n 10 ./internal/cli
```

What to look for:

- A test that takes about as long as a round number of seconds (a default timeout, a sleep) is waiting, not working.
- Compare wall time with CPU time, for example with `time go test -count=1 ./internal/cli`. When the wall time is far
  above the user plus system time, the package is waiting on something such as a timeout, a sleep or a disk sync. When both are
  close to the wall time, it is doing real work, and the fix is to do less of it.
- A package whose wall time is high but whose CPU use is a fraction of one core is usually bound by spawning
  processes such as `git`, and benefits from parallel tests.
- Packages run in parallel with each other, so a package's elapsed time in a whole-suite run is longer than when it is
  run alone. Compare like with like.

## Measured timings

The table records two moments, not a standing budget. Before was taken before any speed fix, and After once the speed
fixes were in. Plain run is `scripts/slowest-tests.sh -n 15` and Race run is `scripts/slowest-tests.sh --race -n 15`,
each on a machine with nothing else running. The rows are the ten slowest packages of the Before plain run, in seconds.

| Package                 | Plain Before | Plain After | Race Before | Race After |
| ----------------------- | -----------: | ----------: | ----------: | ---------: |
| `internal/cli`          |        25.79 |       22.56 |       80.53 |      73.96 |
| `cmd/ralph`             |        13.78 |       13.25 |       35.71 |      25.47 |
| `internal/migrate`      |        13.13 |        3.93 |       27.28 |      17.02 |
| `internal/basebranch`   |        12.71 |       11.13 |       41.08 |      36.80 |
| `internal/ci`           |        12.42 |       10.82 |       22.37 |      17.08 |
| `internal/drift`        |        10.77 |        9.40 |       39.27 |      36.38 |
| `internal/loop`         |         9.37 |        7.80 |       37.01 |      33.17 |
| `internal/store/sqlite` |         8.24 |        5.52 |       36.15 |      35.71 |
| `internal/service`      |         7.54 |        6.03 |       37.26 |      34.72 |
| `internal/pullrequest`  |         7.47 |        5.36 |       21.46 |      19.83 |
| **Total wall**          |       **30** |      **27** |      **91** |     **83** |

- Before: 2026-12-20, commit `be1b292`
- After: 2026-12-20, commit `2e6b1c1`
- Cores (`nproc`): 16
- Temporary directory: on disk (ext4)

Per-package times of the whole suite are longer than the same package run alone because packages run in parallel, so a
package is only compared with itself run the same way.

## Conventions

- **No real network.** The local server of the [PostgreSQL tests](#postgresql-tests) is the exception. Use `httptest`
  or a fake. Never point a test at a port that may hang instead of refusing the connection: a closed local port is not
  guaranteed to refuse, and on some machines it holds the connection until a default timeout expires, so tests that only
  needed a failure wait for that timeout. Use a local server that answers with an error.
- **No fixed `time.Sleep` to wait for something.** Poll for the condition with a deadline. A fixed sleep is either too
  long on every run or too short on a slow one. The narrow exception is a sleep that cannot be replaced by polling,
  marked on the same line with `// allow-sleep: <reason>` and a non-empty reason.
  `scripts/check-test-conventions.sh [ROOT]` finds every `time.Sleep(` in a `*_test.go` file without that comment and
  exits 1 when it prints any. CI runs it in the `test` job.
- **A helper that waits for completion must be safe to call after the result was already read.** Signal completion by
  closing a channel and keep the result in a field, rather than sending one value that the first reader consumes. A
  helper that waits on a channel a test has already drained always waits out its full limit. Have such a helper report
  an error when the wait times out.
- **Share environment once in `TestMain`, and call `t.Parallel()` in independent tests.** `t.Setenv` cannot be used in
  a parallel test, so settings every test needs, such as the home directory and the git author and committer identity,
  are set once in the package's `TestMain`. Every other test uses its own `t.TempDir()`, shares no mutable package
  state, and calls `t.Parallel()` as the first statement. A test that cannot, because it changes a package-level
  variable, the environment or the working directory, says why with `// allow-serial: <reason>` on its func line;
  `scripts/check-test-conventions.sh` fails a top-level `TestXxx` that does neither. Run `go test -race -shuffle=on -count=3` on a package after making its tests
  parallel to expose hidden sharing.
- **The CLI takes its streams, environment, working directory and store options in a runtime value.** Tests pass in
  their own values, so they need no `t.Setenv`, no `os.Chdir`, and no capture of the process's standard streams, and
  they can run in parallel. The CLI test runtime sets `StoreOptions` to `sqlite.WithoutSync()`.
- **Tests that open a store pass `sqlite.WithoutSync()`.** Syncing every write to disk is what a real store needs and
  a test does not, and it was a large share of the time of the packages that open many stores.
- **Build the end-to-end binary once.** The tests that run the real `ralph` binary build it once per test process and
  share it, rather than running `go build` per test.
- **Take repositories from `internal/gittest` templates.** Build the repository a group of tests starts from once
  with `gittest.NewTemplate`, and restore a copy per test, instead of running the same `git init`, `git config` and
  commit commands in each test. Keep `git` calls in helpers to what the assertion needs, because every call is a
  process start.
- **Write a file that will be executed with `testexec.WriteFile`** (`internal/testexec`), whether the test runs it or a
  child such as git or a shell script does, because a parallel test that forks while the file is open for writing makes
  running it fail with `text file busy`.
- **Keep a test that asserts a timeout on its own short timeout.** Other tests set a short timeout only as a backstop,
  so one test sets a small timeout against a server that stalls and asserts the command returns promptly. That keeps
  the configured timeout covered without every test paying for it.

## The test time guard

`scripts/check-test-times.sh [-l SECONDS] [-a ALLOWFILE] [JSONFILE]` reads `go test -json` output and fails, naming the
package and test, when a top-level test took longer than the limit (72 seconds by default). Subtests are not counted. The default is twice the slowest top-level test of the race run
at the time it was set, rounded up to a whole second, so a test that has grown far past its neighbours is caught
without failing on a slow machine. A test that is over it for a reason that cannot be removed is listed in the
allowlist; the limit is not raised to cover it.
CI runs it on the output of the same `go test` run that executes the tests, so the suite does not run twice. A test
that must be slow is listed in `scripts/slow-tests.allow`, one line per test as
`<package import path suffix> <TestName> <reason>`; the reason is required, and a line without one fails the check. An
entry that matches no test is ignored. A test goes on the list only when its time comes from work it must do, such as
building binaries, and not from waiting; the reason on its line says which. The limit was set from a run on a machine
with many cores, so a test that is slow only on a CI runner is a candidate for the list when the cause is work. To run
the guard locally:

```sh
go test -json ./... | scripts/check-test-times.sh
```

## What CI checks

Pull requests run these checks, defined in `.github/workflows`. A push or merge to `main` runs only the cache workflow,
which runs no tests.

- **vet** and **test** with the race detector (`go vet ./...`, `go test -race`), plus the sleep check
  `scripts/check-test-conventions.sh`. The tests are split into two jobs that run in parallel: `test-cli` runs
  `./internal/cli`, and `test` runs every other package, as listed by `go list ./...`, along with vet and the sleep
  check. Each test step runs `go test -json` once and keeps its output in a JSON file, and a following step runs the
  time guard on that file. The log shows only the package results and the output of failed tests, filtered by
  `scripts/filter-test-output.sh`; the full per-test output is in the JSON file.
  Each job that runs tests, in this workflow and the release workflow, has a `pgvector/pgvector:pg16` service and sets
  both variables of the [PostgreSQL tests](#postgresql-tests), so none of them is skipped there.
- **cross-compile** without cgo, for linux/amd64 only. To save Actions minutes, the test steps also set
  `CI_NATIVE_ONLY`, which skips the packaging tests that build for another platform.
- **lint** and **format**, `scripts/lint.sh` and `scripts/lint.sh fmt`, with the pinned linter.
- **signatures**, `scripts/check-signatures.sh`, which asks GitHub for each commit's verification verdict and fails
  on any commit without a verified signature. The public key must be registered on the author's GitHub account as a
  Signing key.

A pushed version tag runs the release workflow. It runs build (`go build ./...`), vet, the sleep check and the race
tests, including the cross-platform packaging tests, then builds every release platform. Lint, format and the test time
guard run on pull requests only.

Making these checks required to merge is branch protection, set in GitHub by a person; the workflows only report.

### The SQLite engine is not race-instrumented

Every race run in the workflows passes `-gcflags='modernc.org/sqlite/lib=-race=false'`. That package is the SQLite
engine, C translated to Go, and instrumenting it made the race tests of packages that use a store much slower. The cost
is that races inside the engine are not detected. ralph's own code and the database driver around the engine are still
instrumented. Do not widen the pattern to `modernc.org/...`: that also uninstruments the C runtime that does the
engine's locking, and the detector then reports data races that are not there. To run the race tests as CI does:

```sh
go test -race -gcflags='modernc.org/sqlite/lib=-race=false' ./...
```

### The Go caches

Pull requests restore the Go caches and never save them. The cache workflow, `cache.yml`, fills them on each push to
`main`: one for the test jobs, one for lint and one for cross-compile. Each key ends in the commit, so a pull request
restores the newest cache for the same Go version and `go.sum`, or failing that for the same Go version. The test cache
is built by compiling and linking the test binaries without running them (`go test -exec true`). The release and
signatures workflows do not use these caches.
