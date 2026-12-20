#!/usr/bin/env bash
# Builds the audit fixture project with the new binary's own commands.
# Usage: build-new.sh <ralph-next binary> <empty directory>
set -euo pipefail

if [ $# -ne 2 ]; then
  echo "usage: $0 <ralph-next binary> <empty directory>" >&2
  exit 2
fi
bin=$1
dir=$2
if [ ! -x "$bin" ]; then
  echo "build-new.sh: $bin is not an executable" >&2
  exit 1
fi
if [ ! -d "$dir" ] || [ -n "$(ls -A "$dir")" ]; then
  echo "build-new.sh: $dir must be an existing empty directory" >&2
  exit 1
fi
bin=$(cd "$(dirname "$bin")" && pwd)/$(basename "$bin")
dir=$(cd "$dir" && pwd)

step() {
  "$@" >/dev/null || {
    echo "build-new.sh: failed: $*" >&2
    exit 1
  }
}
r() { step "$bin" --project-dir "$dir" "$@"; }

step git -C "$dir" init -q
step git -C "$dir" config user.email parity@example.invalid
step git -C "$dir" config user.name parity
r init --no-harness

r initiative create "Fixture initiative" --brief "The instructions as received."
r milestone create I-1 "First milestone" --description "Delivers the first part."
r milestone create I-1 "Second milestone" --description "Delivers the second part." --depends-on M-1

r task create M-1 "Described task" --description "What to do and how." --criteria "How to tell it is done."
r task create M-1 "Proposed task"
r task create M-2 "Finished task" --description "Already done." --criteria "Nothing left."

r task note T-1 "A note on the described task."
r task status T-1 TODO
r task status T-3 TODO
r task status T-3 IN_PROGRESS
r task status T-3 DONE

r doc create "Project document" --kind reference --body "A project-wide document."
r doc create "Initiative document" --kind design --initiative I-1 --body "An initiative document."
