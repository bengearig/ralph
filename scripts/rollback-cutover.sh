#!/bin/sh
set -eu

usage() {
	cat <<'USAGE'
Usage: scripts/rollback-cutover.sh [--repo DIR] [--dry-run]

Undoes the cutover's moves. The new store's database files and runs directory
go to DIR/.ralph-rolled-back/<UTC timestamp> (nothing is deleted), and
everything in DIR/.ralph-poc moves back into DIR/.ralph. Tracked files are
never edited and no binary is installed or replaced.

  --repo DIR   the repository (default: the current directory)
  --dry-run    print the planned moves and change nothing
  -h, --help   show this help
USAGE
}

fail() {
	echo "rollback: $*" >&2
	exit 1
}

repo=.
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
		if [ "$#" -lt 2 ]; then
			echo "rollback: --repo needs a directory" >&2
			usage >&2
			exit 2
		fi
		repo=$2
		shift
		;;
	--repo=*)
		repo=${1#--repo=}
		;;
	*)
		echo "rollback: unknown option: $1" >&2
		usage >&2
		exit 2
		;;
	esac
	shift
done

store=$repo/.ralph
poc=$repo/.ralph-poc
kept_root=$repo/.ralph-rolled-back
timestamp=$(date -u +%Y%m%dT%H%M%SZ)
kept=$kept_root/$timestamp

[ -d "$store" ] || fail "$store does not exist; $repo is not a ralph repository"
[ -f "$poc/ralph.db" ] || fail "$poc/ralph.db does not exist; nothing to roll back"
if [ -e "$store/loop.lock" ]; then
	echo "rollback: $store/loop.lock exists; a loop of the new binary may be running:" >&2
	cat "$store/loop.lock" >&2 || true
	exit 1
fi
[ ! -e "$kept" ] || fail "$kept already exists; try again in a second"

moved_away() {
	case "$1" in
	ralph.db | ralph.db-wal | ralph.db-shm | ralph.db.store_id | runs) return 0 ;;
	esac
	return 1
}

for entry in "$poc"/* "$poc"/.[!.]* "$poc"/..?*; do
	[ -e "$entry" ] || [ -L "$entry" ] || continue
	name=${entry##*/}
	if [ -e "$store/$name" ] || [ -L "$store/$name" ]; then
		moved_away "$name" || fail "$store/$name already exists and would be overwritten by $entry"
	fi
done

if [ "$dry_run" -eq 1 ]; then
	echo "==> dry run: nothing will be changed"
	echo "==> would create $kept"
fi

say() {
	if [ "$dry_run" -eq 1 ]; then
		echo "==> would $1"
	else
		echo "==> $1"
	fi
}

say "create $kept"
[ "$dry_run" -eq 1 ] || mkdir -p "$kept"

for name in ralph.db ralph.db-wal ralph.db-shm ralph.db.store_id runs; do
	if [ -e "$store/$name" ] || [ -L "$store/$name" ]; then
		say "move $store/$name to $kept/$name"
		[ "$dry_run" -eq 1 ] || mv "$store/$name" "$kept/$name"
	fi
done

for entry in "$poc"/* "$poc"/.[!.]* "$poc"/..?*; do
	[ -e "$entry" ] || [ -L "$entry" ] || continue
	say "move $entry to $store/${entry##*/}"
	[ "$dry_run" -eq 1 ] || mv "$entry" "$store/${entry##*/}"
done

say "remove the empty $poc"
[ "$dry_run" -eq 1 ] || rmdir "$poc"

if [ "$dry_run" -eq 1 ]; then
	echo "==> dry run complete"
	exit 0
fi

echo "next: git revert the cutover commits (the rename, the integration files and the configuration) or check out the commit before them; reinstall the proof of concept binary that you kept; restart your Claude Code sessions"
