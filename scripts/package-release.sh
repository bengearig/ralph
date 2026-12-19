#!/bin/sh
set -eu

usage() {
	echo "usage: $0 <tag>" >&2
	exit 2
}

[ "$#" -eq 1 ] || usage
tag=$1

nl='
'
case $tag in
*"$nl"*)
	echo "invalid tag: $tag" >&2
	exit 2
	;;
esac
if ! printf '%s\n' "$tag" | grep -Eq '^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$'; then
	echo "invalid tag: $tag" >&2
	exit 2
fi

start=$(pwd)
cd "$(dirname "$0")/.."
root=$(pwd)

need() {
	command -v "$1" >/dev/null 2>&1 || {
		echo "missing required tool: $1" >&2
		exit 1
	}
}

need go
need git
need tar

if command -v sha256sum >/dev/null 2>&1; then
	sha256() { sha256sum "$@"; }
elif command -v shasum >/dev/null 2>&1; then
	sha256() { shasum -a 256 "$@"; }
else
	echo "missing required tool: sha256sum or shasum" >&2
	exit 1
fi

if command -v zip >/dev/null 2>&1; then
	make_zip() { zip -q -X "$1" "$2"; }
elif command -v python3 >/dev/null 2>&1; then
	make_zip() { python3 -m zipfile -c "$1" "$2"; }
else
	echo "missing required tool: zip or python3 (needed to create .zip archives)" >&2
	exit 1
fi

binary=
for d in cmd/*/; do
	[ -d "$d" ] || continue
	if [ -n "$binary" ]; then
		echo "expected one directory under cmd/, found more than one" >&2
		exit 1
	fi
	binary=$(basename "$d")
done
if [ -z "$binary" ]; then
	echo "expected one directory under cmd/, found none" >&2
	exit 1
fi

targets=${RELEASE_TARGETS:-linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64 windows/arm64}
for target in $targets; do
	case $target in
	linux/amd64 | linux/arm64 | darwin/amd64 | darwin/arm64 | windows/amd64 | windows/arm64) ;;
	*)
		echo "unsupported release target: $target" >&2
		exit 1
		;;
	esac
done
if [ -z "$targets" ]; then
	echo "RELEASE_TARGETS lists no targets" >&2
	exit 1
fi

dist=${DIST_DIR:-$root/dist}
case $dist in
/*) ;;
*) dist=$start/$dist ;;
esac
case $dist in
/ | "$root" | "$start")
	echo "refusing to empty $dist" >&2
	exit 1
	;;
esac

module=$(go list -m)
commit=$(git rev-parse HEAD)

rm -rf "$dist"
mkdir -p "$dist"

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
trap 'exit 1' INT TERM HUP

ldflags="-s -w -X ${module}/internal/version.Version=${tag} -X ${module}/internal/version.Commit=${commit}"

archives=
for target in $targets; do
	goos=${target%/*}
	goarch=${target#*/}
	bin=$binary
	ext=tar.gz
	if [ "$goos" = windows ]; then
		bin=$binary.exe
		ext=zip
	fi
	archive=${binary}_${tag}_${goos}_${goarch}.${ext}
	dir=$work/${goos}_${goarch}
	mkdir -p "$dir"

	echo "building $target" >&2
	if ! CGO_ENABLED=0 GOOS=$goos GOARCH=$goarch \
		go build -trimpath -ldflags "$ldflags" -o "$dir/$bin" "./cmd/$binary"; then
		echo "build failed for $target" >&2
		exit 1
	fi
	chmod 0755 "$dir/$bin"

	echo "archiving $archive" >&2
	if [ "$ext" = zip ]; then
		(cd "$dir" && make_zip "$dist/$archive" "$bin")
	else
		(cd "$dir" && tar -czf "$dist/$archive" "$bin")
	fi || {
		echo "archive failed for $target" >&2
		exit 1
	}
	archives="$archives $archive"
done

echo "writing checksums.txt" >&2
(
	cd "$dist"
	files=$(printf '%s\n' $archives | LC_ALL=C sort)
	# shellcheck disable=SC2086
	sha256 $files >checksums.txt
) || {
	echo "checksum failed" >&2
	exit 1
}

printf '%s\n' $archives | LC_ALL=C sort | while IFS= read -r f; do
	printf '%s\n' "$dist/$f"
done
printf '%s\n' "$dist/checksums.txt"
