#!/bin/bash
# Run every check in containers. Needs docker and nothing else.
#   ./test.sh            all checks
#   ./test.sh mutate     take one defence away at a time: the checks must fail each time
#   ./test.sh mutate cap validate   only these
# BUILD_HOST=user@host runs them there; BUILD_WRAP goes before each command there, ex. a lock, and
# LIGHT_WRAP before the runs against rsyslog, which need little memory and mostly wait.
set -euo pipefail
cd "$(dirname "$0")"
go_image=golang:1.27-bookworm@sha256:d545147393d9f53226bb60624f0f53a6173493c9d3eb456ec800e15b9152036e
node=node:22-bookworm-slim@sha256:c88745c2d38bc82ba20d2bdfdb18423b1d2b8968dbcfc6dbae140044ed14b31e
limits="--memory=1500m --memory-swap=1500m"
small="--memory=500m --memory-swap=500m"
light() { BUILD_WRAP=${LIGHT_WRAP:-${BUILD_WRAP:-}} on "$@"; }
on() { if [ -n "${BUILD_HOST:-}" ]; then ssh -o BatchMode=yes "$BUILD_HOST" "${BUILD_WRAP:-} $*"; else bash -c "$*"; fi; }

# The image: Debian 13 (MOS is Devuan 6, the same packages) with MOS's own rsyslog files.
tar -c -C test Dockerfile rsyslog.init | light "docker build -q -t mos-log-keeper-test - >/dev/null"

if [ "${1:-}" = mutate ]; then
	shift
	tar -c --exclude=./dist --exclude=./page --exclude=./.git . |
		on "docker run --init --rm -i $limits $go_image timeout -k 10 600 sh -euc 'mkdir /s; cd /s; tar x; sh test/mutate.sh /out >&2; tar -C /out -c .'" >dist.mutants.tar
	bins=$(tar -tf dist.mutants.tar | sed -n 's#^\./\(m-.*\)#\1#p' | sort)
	if [ $# -gt 0 ]; then
		bins=$(for n in "$@"; do grep -E "^m-$n(\.floor)?$" <<<"$bins" || { echo "no mutant $n" >&2; exit 1; }; done)
	fi
	# two at a time, each piece under five minutes, so that others waiting for the lock get in between
	rc=0
	for piece in $(xargs -n 2 <<<"$bins" | tr ' ' ,); do
		light "docker run --init --rm -i --privileged --network none $small -v /boot -v /data mos-log-keeper-test timeout -k 10 280 bash -c 'mkdir /m && tar -C /m -xf - && bash /m/run.sh ${piece//,/ }'" <dist.mutants.tar || rc=1
	done
	rm -f dist.mutants.tar
	exit $rc
fi

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
tar -c --exclude=./dist --exclude=./page --exclude=./.git . |
	on "docker run --init --rm -i $limits $go_image timeout -k 10 600 sh -euc 'mkdir /s /out; cd /s; tar x; sh test/build-test.sh /out; cp functions test.sh build.sh test/*.sh /out/; cp maintainer.json settings.json /out/; mkdir /out/plugins; cp plugins/*.json /out/plugins/; tar -C /out -c .'" >"$tmp/out.tar"
# /boot and /data are volumes, so they are real file systems; --privileged for the pool's mount.
light "docker run --init --rm -i --privileged --network none $small -v /boot -v /data mos-log-keeper-test timeout -k 10 280 bash -c 'mkdir /t && tar -C /t -xf - && cd /t &&
	shellcheck -S warning functions test.sh build.sh e2e.sh build-test.sh mutate.sh && jq -e . settings.json maintainer.json plugins/*.json >/dev/null &&
	BINARY=/t/bin FLOORBIN=/t/floorbin bash e2e.sh >e2e.log 2>&1; rc=\$?; cat e2e.log; echo \"PASS \$(grep -c ^PASS e2e.log) FAIL \$(grep -c ^FAIL e2e.log)\"; [ \$rc = 0 ] && ! grep -q ^FAIL e2e.log && grep -q \"^=== done\" e2e.log'" <"$tmp/out.tar"

if [ -f page/package.json ]; then
	tar -c --exclude=node_modules page |
		on "docker run --init --rm -i $limits $node timeout -k 10 280 bash -c 'mkdir /s && cd /s && tar xf - && cd page && node --test test/*.test.js'"
fi
