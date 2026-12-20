#!/bin/sh
set -eu

usage() {
	cat <<'USAGE'
usage: check-test-times.sh [-l SECONDS] [-a ALLOWFILE] [JSONFILE]

Read 'go test -json' output from JSONFILE, or from standard input when no file
is given, and print each top-level test that took longer than SECONDS (default
72, whole or fractional) as '<package> <Test> took N.NNs, over the Ms limit'.
Exits 1 when it prints any. Subtests are ignored. Tests listed in ALLOWFILE
(default slow-tests.allow beside this script) are skipped; each line of it is
'<package import path suffix> <TestName> <reason>', and blank lines and lines
starting with # are ignored. Exits 2 on a bad argument or allowlist. Requires jq.

  -h, --help  show this help
USAGE
}

limit=72
allow=$(dirname -- "$0")/slow-tests.allow
while [ "$#" -gt 0 ]; do
	case $1 in
	-h | --help)
		usage
		exit 0
		;;
	-l | -a)
		[ "$#" -ge 2 ] || {
			echo "error: $1 needs a value" >&2
			usage >&2
			exit 2
		}
		if [ "$1" = -l ]; then limit=$2; else allow=$2; fi
		shift 2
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

case $limit in
'' | . | *[!0-9.]* | *.*.*)
	echo "error: SECONDS must be a number: $limit" >&2
	usage >&2
	exit 2
	;;
esac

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
if [ ! -f "$allow" ] || [ ! -r "$allow" ]; then
	echo "error: cannot read allowlist $allow" >&2
	usage >&2
	exit 2
fi

command -v jq >/dev/null 2>&1 || {
	echo "error: jq is required but was not found on the PATH" >&2
	usage >&2
	exit 2
}

tab=$(printf '\t')
entries=
lineno=0
while IFS= read -r line || [ -n "$line" ]; do
	lineno=$((lineno + 1))
	read -r suffix name reason <<EOF_LINE || true
$line
EOF_LINE
	case $suffix in '' | '#'*) continue ;; esac
	if [ -z "$reason" ]; then
		echo "error: $allow:$lineno: want '<package suffix> <TestName> <reason>'" >&2
		usage >&2
		exit 2
	fi
	entries="$entries$suffix$tab$name
"
done <"$allow"

out=$(jq -R -r --argjson limit "$limit" --arg allow "$entries" '
	($allow | split("\n") | map(select(length > 0) | split("\t"))) as $allowed
	| fromjson?
	| select(.Test != null and (.Test | contains("/") | not) and .Elapsed != null
		and (.Action == "pass" or .Action == "fail") and .Elapsed > $limit)
	| . as $e
	| select(any($allowed[]; . as $a | $e.Test == $a[1] and ($e.Package | endswith($a[0]))) | not)
	| [.Package, .Test, .Elapsed] | @tsv
' ${1+"$@"}) || exit 2

[ -n "$out" ] || exit 0
printf '%s\n' "$out" | while IFS=$tab read -r pkg name secs; do
	printf '%s %s took %.2fs, over the %ss limit\n' "$pkg" "$name" "$secs" "$limit"
done
exit 1
