#!/bin/sh
# Builds what a release distributes besides the APK, as archives in dist/:
# the daemon and the server for each platform, and the web client.
#
# Usage: scripts/build-dist.sh
#
# These are for other people's deployments, so nothing of ours goes in:
# the web client is built without a default server, and the server comes
# with the templates of deploy/self-host/ rather than with
# deploy/. scripts/package-release.sh scans the result before it is published.
set -eu
ROOT=$(cd "$(dirname "$0")/.." && pwd)
cd "$ROOT"
# Localized resources are embedded in the existing binaries and web assets;
# no language packs or extra archive members are downloaded or distributed.
python3 scripts/i18n.py generate --check
python3 scripts/i18n.py lint
python3 scripts/palette.py generate --check
python3 scripts/palette.py check
# Translator notes and source text must meet the same public-data policy.
python3 scripts/public_scan.py i18n
tag=v$(sed -n 's/^version=//p' version.properties)
mkdir -p dist
rm -f dist/remote-agent-*.tar.gz
stage=$(mktemp -d)
trap 'rm -rf "$stage"' EXIT

# Archives name no user of the machine that made them.
if tar --version 2>/dev/null | grep -q 'GNU tar'; then
	owner='--owner=0 --group=0 --numeric-owner'
else
	owner='--uid 0 --gid 0 --uname root --gname root'
fi
pack() {
	# shellcheck disable=SC2086
	COPYFILE_DISABLE=1 tar -C "$stage" $owner -czf "dist/$1.tar.gz" "$1"
}

# Build and pack Go targets in parallel (bounded so CI runners stay responsive
# without oversubscribing Go's own per-invocation parallelism).
jobs=${RA_DIST_JOBS:-4}
pids=
running=0
fail=0

wait_one_or_all() {
	for pid in $pids; do
		wait "$pid" || fail=1
	done
	pids=
	running=0
}

run_bg() {
	"$@" &
	pids="$pids $!"
	running=$((running + 1))
	if [ "$running" -ge "$jobs" ]; then
		wait_one_or_all
	fi
}

build_daemon_target() {
	os=$1
	arch=$2
	name=remote-agent-$tag-$os-$arch
	mkdir "$stage/$name"
	RA_BUILD_CHANNEL=release CGO_ENABLED=0 GOOS=$os GOARCH=$arch scripts/build-go.sh "$stage/$name/remote-agent" ./cmd/remote-agent
	cp scripts/daemon.sh "$stage/$name/remote-agent-service"
	chmod 755 "$stage/$name/remote-agent-service"
	GOOS=$os GOARCH=$arch scripts/notices.py go ./cmd/remote-agent >"$stage/$name/THIRD_PARTY_NOTICES.txt"
	pack "$name"
}

build_server_target() {
	arch=$1
	name=remote-agent-server-$tag-linux-$arch
	mkdir "$stage/$name"
	RA_BUILD_CHANNEL=release CGO_ENABLED=0 GOOS=linux GOARCH=$arch scripts/build-go.sh "$stage/$name/remote-agent-server" ./cmd/remote-agent-server
	for f in Dockerfile .dockerignore compose.yaml stun.compose.yaml Caddyfile env.example; do
		cp "deploy/self-host/$f" "$stage/$name/"
	done
	GOOS=linux GOARCH=$arch scripts/notices.py go ./cmd/remote-agent-server >"$stage/$name/THIRD_PARTY_NOTICES.txt"
	pack "$name"
}

for target in darwin/arm64 darwin/amd64 linux/arm64 linux/amd64; do
	run_bg build_daemon_target "${target%/*}" "${target#*/}"
done

for arch in arm64 amd64; do
	run_bg build_server_target "$arch"
done

wait_one_or_all
[ "$fail" -eq 0 ] || exit 1

# Built last: the Go builds above call a checkout with changed files dirty.
name=remote-agent-web-$tag
# Vite reads settings from these files as well as from the environment, and
# one left by a deployment of ours would put its server in the bundle.
for f in web/.env*; do
	[ ! -e "$f" ] || {
		echo "$f would be built into the public web client; move it away first" >&2
		exit 1
	}
done
(cd web && pnpm install --frozen-lockfile --prefer-offline --silent && env -u VITE_DEFAULT_SERVER -u VITE_SAME_ORIGIN_API RA_OFFICIAL_RELEASE=true pnpm build)
cp -R web/dist "$stage/$name"
scripts/notices.py web >"$stage/$name/licenses/THIRD_PARTY_NOTICES.txt"
pack "$name"

ls -l dist/remote-agent-*.tar.gz
