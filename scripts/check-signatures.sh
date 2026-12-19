#!/usr/bin/env bash
set -euo pipefail

usage() {
	cat <<'USAGE'
Usage: scripts/check-signatures.sh <owner/repo> <pull-request-number>

Fails when a commit in the pull request has no verified signature, as judged by
GitHub. Prints one line per unverified commit: '<sha> <subject> (<reason>)'.

Environment:
  GITHUB_TOKEN    token that can read the pull request (required)
  GITHUB_API_URL  API base URL (default https://api.github.com)

  -h, --help  show this help
USAGE
}

case "${1-}" in
-h | --help)
	usage
	exit 0
	;;
esac

if [ "$#" -ne 2 ]; then
	usage >&2
	exit 2
fi
if [ -z "${GITHUB_TOKEN-}" ]; then
	echo "error: GITHUB_TOKEN is required" >&2
	exit 2
fi

repo=$1
number=$2
api=${GITHUB_API_URL:-https://api.github.com}
api=${api%/}

total=0
bad=0
hint=0
page=1
while :; do
	if ! body=$(curl --silent --show-error --fail-with-body \
		-H @<(printf 'Authorization: Bearer %s\n' "$GITHUB_TOKEN") \
		-H 'Accept: application/vnd.github+json' \
		-H 'X-GitHub-Api-Version: 2022-11-28' \
		"$api/repos/$repo/pulls/$number/commits?per_page=100&page=$page"); then
		printf '%s\n' "$body" >&2
		exit 1
	fi

	count=$(jq 'length' <<<"$body")
	total=$((total + count))

	lines=$(jq -r '.[]
		| select(.commit.verification.verified != true)
		| "\(.sha[0:12]) \(.commit.message | split("\n")[0]) (\(.commit.verification.reason // "unknown"))"' <<<"$body")
	if [ -n "$lines" ]; then
		printf '%s\n' "$lines"
		bad=$((bad + $(wc -l <<<"$lines")))
	fi
	if [ "$(jq '[.[] | select(.commit.verification.verified != true)
		| .commit.verification.reason | select(. == "unknown_key" or . == "no_user")] | length' <<<"$body")" -gt 0 ]; then
		hint=1
	fi

	if [ "$count" -lt 100 ]; then
		break
	fi
	page=$((page + 1))
done

if [ "$bad" -gt 0 ]; then
	if [ "$hint" -eq 1 ]; then
		echo "the public key must be registered on the author's GitHub account as a Signing key, not only as an Authentication key"
	fi
	exit 1
fi
echo "all $total commits are verified"
