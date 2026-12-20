#!/usr/bin/env bash
# Builds the audit fixture project with the proof of concept's own commands.
# Usage: build-poc.sh <ralph binary> <empty directory>
set -euo pipefail

if [ $# -ne 2 ]; then
  echo "usage: $0 <ralph binary> <empty directory>" >&2
  exit 2
fi
bin=$1
dir=$2
if [ ! -x "$bin" ]; then
  echo "build-poc.sh: $bin is not an executable" >&2
  exit 1
fi
if [ ! -d "$dir" ] || [ -n "$(ls -A "$dir")" ]; then
  echo "build-poc.sh: $dir must be an existing empty directory" >&2
  exit 1
fi
bin=$(cd "$(dirname "$bin")" && pwd)/$(basename "$bin")
dir=$(cd "$dir" && pwd)

step() {
  "$@" >/dev/null || {
    echo "build-poc.sh: failed: $*" >&2
    exit 1
  }
}
r() { step "$bin" --project-dir "$dir" "$@"; }

step git -C "$dir" init -q
step git -C "$dir" config user.email parity@example.invalid
step git -C "$dir" config user.name parity
r init --no-harness

r initiative create --title "Fixture initiative" --brief "The instructions as received."
r milestone create --initiative I-1 --title "First milestone" --description "Delivers the first part."
r milestone create --initiative I-1 --title "Second milestone" --description "Delivers the second part." --depends-on M-1

r task create --milestone M-1 --title "Described task" --description "What to do and how." --criteria "How to tell it is done."
r task create --milestone M-1 --title "Proposed task"
r task create --milestone M-2 --title "Finished task" --description "Already done." --criteria "Nothing left."

r task note T-1 "A note on the described task."
r task status T-1 TODO
r task status T-3 TODO
r task status T-3 IN_PROGRESS
r task status T-3 DONE

r doc create --title "Project document" --kind reference --body "A project-wide document."
r doc create --title "Initiative document" --kind design --initiative I-1 --body "An initiative document."
