#!/bin/sh
set -eu

usage() {
	cat <<'USAGE'
Usage: scripts/check-test-conventions.sh [ROOT]

Fails when a *_test.go file under ROOT (default .) calls time.Sleep without an
'// allow-sleep: <reason>' comment on the same line, or declares a top-level
'func TestXxx(t *testing.T) {' whose next line does not call t.Parallel() and
whose func line has no '// allow-serial: <reason>' comment. Skips .git and vendor.

  -h, --help  show this help
USAGE
}

case "${1-}" in
-h | --help)
	usage
	exit 0
	;;
-*)
	echo "error: unknown option: $1" >&2
	usage >&2
	exit 2
	;;
esac

root=${1-.}

out=$(
	find "$root" \( -name .git -o -name vendor \) -type d -prune -o -type f -name '*_test.go' -print |
		sort |
		while IFS= read -r file; do
			awk -v file="$file" '
				function check() {
					if (pending && index($0, "t.Parallel()") == 0) {
						printf "%s:%d: test does not call t.Parallel() first; call it, or mark the func line with // allow-serial: <reason>\n", file, pending
					}
					pending = 0
				}
				{ check() }
				/^func Test[A-Za-z0-9_]*\(t \*testing\.T\) \{/ && $0 !~ /\/\/ allow-serial: *[^ \t]/ { pending = FNR }
				index($0, "time.Sleep(") && $0 !~ /\/\/ allow-sleep: *[^ \t]/ {
					printf "%s:%d: time.Sleep in a test; poll for the condition with a deadline\n", file, FNR
				}
				END {
					if (pending) {
						printf "%s:%d: test does not call t.Parallel() first; call it, or mark the func line with // allow-serial: <reason>\n", file, pending
					}
				}
			' "$file"
		done
)
if [ -n "$out" ]; then
	printf '%s\n' "$out"
	exit 1
fi
