#!/bin/sh
# Runs on the relay, in its directory, before next/ replaces the running
# server. Fails if the next version no longer accepts the security state of an
# account that the running version accepts. deploy.sh sends it over ssh.
set -eu
[ -f data/remote-agent.db ] || exit 0 # first deployment
[ "${RA_ALLOW_RETIRED:-}" != 1 ] || { echo "skipped the retired account check"; exit 0; }

image=remote-agent-server:next
docker build -q -t "$image" next >/dev/null
trap 'docker image rm "$image" >/dev/null 2>&1 || true' EXIT
next=$(docker run --rm --network none --entrypoint /remote-agent-server -v "$PWD/data:/data" "$image" admin -db /data/remote-agent.db retired) || {
	echo "deploy: the next server cannot read this relay's accounts; nothing was changed" >&2
	exit 1
}
status=0
now=$(docker compose exec -T remote-agent-server /remote-agent-server admin -db /data/remote-agent.db retired 2>/dev/null </dev/null) || status=$?
if [ "$status" = 2 ]; then
	echo "accounts the next server refuses: $next (the running server is too old to compare)"
	exit 0
fi
[ "$status" = 0 ] || {
	echo "deploy: the running server did not answer the retired account check; nothing was changed (RA_ALLOW_RETIRED=1 skips it)" >&2
	exit 1
}
if [ "$next" -gt "$now" ]; then
	echo "deploy: the next server refuses $next accounts, the running one $now; upgrade those accounts first (RA_ALLOW_RETIRED=1 overrides). Nothing was changed." >&2
	exit 1
fi
echo "accounts the next server refuses: $next, unchanged"
