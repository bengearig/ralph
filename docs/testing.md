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

The table records one moment, not a standing budget. It was taken before any speed fix, as the baseline later changes
are compared with. Plain run is `scripts/slowest-tests.sh -n 15` and Race run is `scripts/slowest-tests.sh --race -n 15`,
each on a machine with nothing else running. The rows are the ten slowest packages in the plain run, in seconds.

| Package                    | Plain run | Race run |
| -------------------------- | --------: | -------: |
| `internal/cli`             |     25.79 |    80.53 |
| `cmd/ralph`                |     13.78 |    35.71 |
| `internal/migrate`         |     13.13 |    27.28 |
| `internal/basebranch`      |     12.71 |    41.08 |
| `internal/ci`              |     12.42 |    22.37 |
| `internal/drift`           |     10.77 |    39.27 |
| `internal/loop`            |      9.37 |    37.01 |
| `internal/store/sqlite`    |      8.24 |    36.15 |
| `internal/service`         |      7.54 |    37.26 |
| `internal/pullrequest`     |      7.47 |    21.46 |
| **Total wall**             |   **30**  |  **91**  |

- Date: 2026-12-20
- Commit: `be1b292`
- Cores (`nproc`): 16
- Temporary directory: on disk (ext4)

Per-package times of the whole suite are longer than the same package run alone because packages run in parallel, so a
package is only compared with itself run the same way.

## Conventions

- **No real network.** Use `httptest` or a fake. Never point a test at a port that may hang instead of refusing the
  connection: a closed local port is not guaranteed to refuse, and on some machines it holds the connection until a
  default timeout expires, so tests that only needed a failure wait for that timeout. Use a local server that answers
  with an error.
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
- **The CLI takes its streams, environment and working directory in a runtime value.** Tests pass in their own values,
  so they need no `t.Setenv`, no `os.Chdir`, and no capture of the process's standard streams, and they can run in
  parallel.
- **Keep `git` calls in helpers to what the assertion needs.** Tests that spawn `git` spend their time in process
  startup, so a helper that runs several commands where one would do, or re-reads a ref the test already knows,
  multiplies across every test that uses it.
- **Keep a test that asserts a timeout on its own short timeout.** Other tests set a short timeout only as a backstop,
  so one test sets a small timeout against a server that stalls and asserts the command returns promptly. That keeps
  the configured timeout covered without every test paying for it.

## The test time guard

`scripts/check-test-times.sh [-l SECONDS] [-a ALLOWFILE] [JSONFILE]` reads `go test -json` output and fails, naming the
package and test, when a top-level test took longer than the limit (10 seconds by default). Subtests are not counted.
CI runs it on the output of the same `go test` run that executes the tests, so the suite does not run twice. A test
that must be slow is listed in `scripts/slow-tests.allow`, one line per test as
`<package import path suffix> <TestName> <reason>`; the reason is required, and a line without one fails the check. An
entry that matches no test is ignored. To run the guard locally:

```sh
go test -json ./... | scripts/check-test-times.sh
```

## What CI checks

Pull requests run these checks, defined in `.github/workflows`:

- **build**, **vet** and **test** with the race detector (`go build ./...`, `go vet ./...`,
  `go test -race -count=1 ./...`), plus the sleep check `scripts/check-test-conventions.sh`. The test step runs
  `go test -json` once and keeps its output, and a following step runs the time guard on that output.
- **cross-compile** without cgo for Linux, macOS and Windows on amd64 and arm64.
- **lint** and **format**, `scripts/lint.sh` and `scripts/lint.sh fmt`, with the pinned linter.
- **signatures**, `scripts/check-signatures.sh`, which asks GitHub for each commit's verification verdict and fails
  on any commit without a verified signature. The public key must be registered on the author's GitHub account as a
  Signing key.

Making these checks required to merge is branch protection, set in GitHub by a person; the workflows only report.
