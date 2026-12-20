#!/bin/sh
set -eu

usage() {
	cat <<'USAGE'
Usage: scripts/cutover.sh [--repo DIR] --new BINARY [--dry-run]

Switches a repository from the proof of concept's store to the new binary's.
The proof of concept's database files and runs directory move to DIR/.ralph-poc,
then the new binary initializes the store and migrates the plan from there.
If a step fails the rollback script runs and the repository is left as it was.
Tracked files are never edited and no binary is installed or replaced.

  --repo DIR    the repository (default: the current directory)
  --new BINARY  path to the new binary (required)
  --dry-run     run the preflight and the read-only dry-run of the migration
                against the live database, and change nothing
  -h, --help    show this help
USAGE
}

fail() {
	echo "cutover: $*" >&2
	exit 1
}

bad_usage() {
	echo "cutover: $*" >&2
	usage >&2
	exit 2
}

repo=.
new=
dry_run=0
while [ "$#" -gt 0 ]; do
	case "$1" in
	-h | --help)
		usage
		exit 0
		;;
	--dry-run)
		dry_run=1
		;;
	--repo)
		[ "$#" -ge 2 ] || bad_usage "--repo needs a directory"
		repo=$2
		shift
		;;
	--repo=*)
		repo=${1#--repo=}
		;;
	--new)
		[ "$#" -ge 2 ] || bad_usage "--new needs a path"
		new=$2
		shift
		;;
	--new=*)
		new=${1#--new=}
		;;
	*)
		bad_usage "unknown option: $1"
		;;
	esac
	shift
done

[ -n "$new" ] || bad_usage "--new BINARY is required"

here=$(cd "$(dirname "$0")" && pwd)
rollback=$here/rollback-cutover.sh

[ -d "$repo" ] || fail "$repo is not a directory; pass the repository with --repo"
repo=$(cd "$repo" && pwd -P)

# Preflight: nothing changes until every check has passed.
if ! top=$(git -C "$repo" rev-parse --show-toplevel 2>/dev/null); then
	fail "$repo is not a git work tree; run this in the repository's root or pass it with --repo"
fi
top=$(cd "$top" && pwd -P)
[ "$top" = "$repo" ] || fail "$repo is not the root of a git work tree (the root is $top); pass the root with --repo"

for marker in MERGE_HEAD CHERRY_PICK_HEAD REVERT_HEAD rebase-merge rebase-apply; do
	path=$(git -C "$repo" rev-parse --git-path "$marker")
	case "$path" in
	/*) ;;
	*) path=$repo/$path ;;
	esac
	if [ -e "$path" ]; then
		fail "a merge, rebase or similar operation is in progress in $repo ($marker); finish or abort it and run this again"
	fi
done

status=$(git -C "$repo" status --porcelain) || fail "git status failed in $repo"
if [ -n "$status" ]; then
	printf '%s\n' "$status" >&2
	fail "the working tree in $repo is not clean; commit or stash these changes and run this again"
fi

store=$repo/.ralph
poc=$repo/.ralph-poc
[ -f "$store/ralph.db" ] || fail "$store/ralph.db does not exist; this is not a proof of concept repository (or the cutover already ran)"
[ ! -e "$poc" ] || fail "$poc already exists; a cutover may have run. Check it, then move it away or run scripts/rollback-cutover.sh"

if [ -e "$store/loop.lock" ]; then
	echo "cutover: $store/loop.lock exists; a loop may be running or may have died. Its content:" >&2
	cat "$store/loop.lock" >&2 || true
	echo "cutover: check that no loop is running, then remove the file by hand and run this again" >&2
	exit 1
fi

[ -f "$new" ] && [ -x "$new" ] || fail "$new is not an executable file; pass the new binary with --new"
if ! help=$("$new" migrate --help 2>&1); then
	printf '%s\n' "$help" >&2
	fail "$new migrate --help failed; this is not the new binary. Build it and pass it with --new"
fi
case "$help" in
*poc*) ;;
*) fail "$new migrate --help does not mention poc; this is not the new binary. Build it and pass it with --new" ;;
esac

if ! cfg=$("$new" --project-dir "$repo" config show --json 2>&1); then
	printf '%s\n' "$cfg" >&2
	fail "the configuration does not load (the repository's $store/config.yaml and your global configuration); fix it and run this again"
fi

[ -f "$rollback" ] || fail "$rollback does not exist; scripts/rollback-cutover.sh must be next to this script"

bin=${new##*/}
poc_db=$poc/ralph.db

# step echoes a command, runs it and prints its output; the output goes to
# standard error when the command fails.
step() {
	echo "==> $*"
	rc=0
	out=$("$@" 2>&1) || rc=$?
	if [ "$rc" -eq 0 ]; then
		[ -z "$out" ] || printf '%s\n' "$out"
	else
		[ -z "$out" ] || printf '%s\n' "$out" >&2
	fi
	return "$rc"
}

if [ "$dry_run" -eq 1 ]; then
	echo "==> dry run: nothing will be changed"
	echo "==> would create $poc"
	for name in ralph.db ralph.db-wal ralph.db-shm runs; do
		if [ -e "$store/$name" ]; then
			echo "==> would move $store/$name to $poc/$name"
		fi
	done
	echo "==> would run $new --project-dir $repo init"
	echo "==> would run $new --project-dir $repo migrate poc --from $poc_db --dry-run"
	echo "==> would run $new --project-dir $repo migrate poc --from $poc_db"
	echo "==> would run $new --project-dir $repo migrate verify --from $poc_db"
	# The live database sits at the new store's path, so the target is a
	# scratch project outside the repository; the source is read in place.
	scratch=$(mktemp -d "${TMPDIR:-/tmp}/cutover-dry-run.XXXXXX") || fail "cannot create a scratch directory"
	trap 'rm -rf "$scratch"' EXIT
	mkdir "$scratch/.ralph"
	cp "$store/config.yaml" "$scratch/.ralph/config.yaml" 2>/dev/null || true
	echo "==> using the scratch project $scratch as the migration target"
	if ! step "$new" --project-dir "$scratch" init ||
		! step "$new" --project-dir "$scratch" migrate poc --from "$store/ralph.db" --dry-run; then
		fail "the dry-run migration failed; nothing was changed"
	fi
	echo "==> dry run complete"
	exit 0
fi

abort() {
	echo "cutover: $1 failed; rolling back" >&2
	if [ -f "$poc_db" ]; then
		if "$rollback" --repo "$repo"; then
			echo "cutover: the rollback succeeded; $repo is as it was" >&2
		else
			echo "cutover: the rollback FAILED; see its output above and restore $poc by hand" >&2
		fi
	else
		rmdir "$poc" 2>/dev/null || true
		echo "cutover: the rollback succeeded; $repo is as it was" >&2
	fi
	exit 1
}

move() {
	step mv "$1" "$2" || abort "moving $1"
}

step mkdir "$poc" || abort "creating $poc"
for name in ralph.db ralph.db-wal ralph.db-shm runs; do
	if [ -e "$store/$name" ]; then
		move "$store/$name" "$poc/$name"
	fi
done

step "$new" --project-dir "$repo" init || abort "init"
step "$new" --project-dir "$repo" migrate poc --from "$poc_db" --dry-run || abort "the dry-run migration"
step "$new" --project-dir "$repo" migrate poc --from "$poc_db" || abort "the migration"
step "$new" --project-dir "$repo" migrate verify --from "$poc_db" || abort "the verification"

echo "next: run \"$bin index --rebuild\" to build the search index, and restart your Claude Code sessions so they start the new MCP server"

status=$(git -C "$repo" status --porcelain) || fail "git status failed in $repo"
if [ -n "$status" ]; then
	printf '%s\n' "$status" >&2
	fail "the working tree changed during the cutover (paths above); it was not rolled back. Inspect them, or run scripts/rollback-cutover.sh"
fi
