#!/bin/sh
set -eu

GOLANGCI_LINT_VERSION=v2.16.0

usage() {
	cat <<USAGE
Usage: scripts/lint.sh [fmt | RUN_ARGS...]

Runs golangci-lint $GOLANGCI_LINT_VERSION.

  (no arguments)  run the linters on ./...
  fmt             fail if any file needs formatting, showing the diff
  RUN_ARGS        passed to 'golangci-lint run'
  -h, --help      show this help
USAGE
}

case "${1-}" in
-h | --help)
	usage
	exit 0
	;;
fmt)
	if [ "$#" -gt 1 ]; then
		echo "lint.sh: fmt takes no arguments" >&2
		exit 2
	fi
	set -- fmt --diff
	;;
-*)
	echo "lint.sh: unknown option: $1" >&2
	usage >&2
	exit 2
	;;
*)
	if [ "$#" -eq 0 ]; then
		set -- ./...
	fi
	set -- run "$@"
	;;
esac

tool="github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$GOLANGCI_LINT_VERSION"

if [ "$1" = fmt ]; then
	status=0
	out=$(go run "$tool" "$@") || status=$?
	if [ -n "$out" ]; then
		printf '%s\n' "$out"
		exit 1
	fi
	exit "$status"
fi

exec go run "$tool" "$@"
