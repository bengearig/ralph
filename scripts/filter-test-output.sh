#!/bin/sh
set -eu

usage() {
	cat <<'USAGE'
usage: filter-test-output.sh [JSONFILE]

Read 'go test -json' output from JSONFILE, or from standard input when no file
is given, and print what go test would have printed for the output events that
belong to no test (package results, build failures, panics, timeout dumps) and
for every test that failed, with its subtests and its parent, in the order go
test emitted them. Tests that passed or were skipped print nothing, and the bare
PASS lines are dropped. Exits 0 when it finished, even if the run had failures,
1 on invalid JSON, and 2 on a bad argument. Requires jq.

  -h, --help  show this help
USAGE
}

while [ "$#" -gt 0 ]; do
	case $1 in
	-h | --help)
		usage
		exit 0
		;;
	--)
		shift
		break
		;;
	-*)
		echo "error: unknown option: $1" >&2
		usage >&2
		exit 2
		;;
	*) break ;;
	esac
done

if [ "$#" -gt 1 ]; then
	echo "error: too many arguments" >&2
	usage >&2
	exit 2
fi
if [ "$#" -eq 1 ] && { [ ! -f "$1" ] || [ ! -r "$1" ]; }; then
	echo "error: cannot read $1" >&2
	usage >&2
	exit 2
fi

command -v jq >/dev/null 2>&1 || {
	echo "error: jq is required but was not found on the PATH" >&2
	usage >&2
	exit 2
}

jq -rj --slurp '
	([.[] | select(.Action == "fail" and .Test != null) | [.Package, .Test]]) as $failed
	| .[]
	| select(.Action == "output")
	| select(.Test == null or ([.Package, .Test] | IN($failed[])))
	| select(.Output != "PASS\n")
	| .Output
' ${1+"$@"} || {
	echo "error: invalid go test -json input" >&2
	exit 1
}
