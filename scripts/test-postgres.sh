#!/bin/sh
set -eu

image=pgvector/pgvector:pg16
name=ralph-test-postgres
password=ralph-test-secret
ready_seconds=60

usage() {
	cat <<USAGE
Usage: scripts/test-postgres.sh

Starts a $image container named $name, or reuses the one
there is, and prints its connection URL on standard output. The server listens
on a free port of 127.0.0.1 and keeps nothing worth saving; remove it with
'docker rm -f $name'.

  -h, --help  show this help
USAGE
}

fail() {
	echo "test-postgres.sh: $*" >&2
	exit 1
}

case "${1-}" in
-h | --help)
	usage
	exit 0
	;;
'') ;;
*)
	echo "test-postgres.sh: unknown argument: $1" >&2
	usage >&2
	exit 2
	;;
esac

command -v docker >/dev/null 2>&1 || fail "Docker is required and was not found on the PATH"
docker info >/dev/null 2>&1 || fail "Docker is unavailable: 'docker info' failed; start Docker and check that you may use it"

exists() {
	docker container inspect "$name" >/dev/null 2>&1
}

if ! exists; then
	# fsync is off because the data is thrown away; parallel test packages need
	# more than the default connections.
	if ! docker run -d --name "$name" -e POSTGRES_PASSWORD="$password" -p 127.0.0.1::5432 \
		"$image" -c max_connections=300 -c fsync=off >/dev/null; then
		# Another run may have created it in the meantime.
		exists || fail "could not start the $image container"
	fi
fi
docker start "$name" >/dev/null || fail "could not start the container $name; remove it with 'docker rm -f $name'"

# The image's setup server listens only on the socket, so ask over TCP.
waited=0
until docker exec "$name" pg_isready -q -h 127.0.0.1 -U postgres >/dev/null 2>&1; do
	[ "$waited" -lt "$ready_seconds" ] || fail "the server did not become ready; see 'docker logs $name'"
	sleep 1
	waited=$((waited + 1))
done

address=$(docker port "$name" 5432/tcp | head -n 1)
[ -n "$address" ] || fail "the container $name publishes no port; remove it with 'docker rm -f $name'"
echo "postgres://postgres:$password@$address/postgres?sslmode=disable"
