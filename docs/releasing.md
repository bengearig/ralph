# Releasing

A release is a pushed git tag. A workflow turns the tag into a GitHub release with one archive per platform and a
checksum file.

`<binary>` below is the product's command name: `names.Binary` in Go code, and the name of the one directory under
`cmd/`.

## Cutting a release

Choose a version tag of the form `vMAJOR.MINOR.PATCH`, such as `v1.2.3`. A suffix after the patch number makes a
pre-release, such as `v1.2.3-rc.1`. Build metadata (`+...`) is not used. The tag must match this pattern, which the
packaging script enforces:

```
^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$
```

Tag the commit to release and push the tag:

```sh
git tag v1.2.3
git push origin v1.2.3
```

Pushing the tag starts the release workflow in `.github/workflows/release.yml`. It runs the checks, then
`scripts/package-release.sh` with the tag, then publishes a GitHub release named after the tag with the archives and
`checksums.txt` attached. A tag with a suffix is marked as a pre-release.

Nothing creates a tag for you. The first release, and every later one, needs a person to push a tag.

### Dry run

The workflow also runs on `workflow_dispatch` with a `version` input and a `dry_run` input that defaults to true. A dry
run runs the same checks and the same packaging script, uploads `dist/` as a workflow artifact, and publishes nothing.
Only a pushed tag publishes.

## What a release contains

### Platforms

`os` is `linux`, `darwin`, or `windows`, and `arch` is `amd64` or `arm64`. Every combination is built with
`CGO_ENABLED=0`, `-trimpath`, and `-ldflags "-s -w ..."`. The binary needs no cgo.

### Archives

- Name: `<binary>_<tag>_<os>_<arch>.tar.gz` for linux and darwin, and `<binary>_<tag>_<os>_<arch>.zip` for windows. The
  tag keeps its `v`. For example, `<binary>_v1.2.3_linux_amd64.tar.gz` and `<binary>_v1.2.3_windows_arm64.zip`.
- Contents: one file at the archive root, `<binary>` (mode `0755`) or `<binary>.exe`. There is no directory prefix.

### Checksums

`checksums.txt` is in the format of `sha256sum`: the lowercase hex SHA-256, two spaces, and the archive file name, one
line per archive, sorted by file name in the C locale. It lists archives only, never itself.

```
<sha256>  <binary>_v1.2.3_linux_amd64.tar.gz
```

### Version

`<binary> version` in a release build reports the tag as pushed, with the leading `v`, and the commit. The packaging
script sets both with `-ldflags -X` on `<module>/internal/version.Version` and `.Commit`, where `<module>` is the
module path from `go list -m`, not the repository name.

### Latest

"Latest" means the newest stable release. Pre-releases and drafts are skipped, as they are by GitHub's latest-release
endpoint. The install scripts and the update command look for the latest release.

## Trying the packaging locally

Run the script from anywhere in a clone, with a tag of the same form:

```sh
scripts/package-release.sh v0.0.0-local
```

It needs `go`, `git`, `tar`, a SHA-256 tool (`sha256sum` or `shasum`), and `zip` or `python3` for the `.zip`
archives. It writes everything to `dist/` in the repository root, emptying it first, and prints the files it wrote, one
path per line. Progress goes to standard error. Verify the checksums from inside that directory:

```sh
cd dist
sha256sum -c checksums.txt
```

On a system without `sha256sum`, use `shasum -a 256 -c checksums.txt`.

Two environment variables narrow a run, which the packaging tests use to build one platform into a temporary
directory:

- `DIST_DIR` is the output directory instead of `dist/`. It is emptied first.
- `RELEASE_TARGETS` is a space-separated list of `os/arch` pairs instead of all six platforms. An unsupported pair is
  an error.

## Keep the names stable

The install scripts and the update command rely on the tag format, the archive names and contents, and the
`checksums.txt` format to find, download, and verify a release. Changing any of them breaks copies already installed.
