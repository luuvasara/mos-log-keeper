#!/bin/sh
# Builds the plugin's .deb files in containers; the same commit gives the same bytes.
#   ./build.sh
# BUILD_HOST=user@host builds there over SSH; BUILD_WRAP goes before each command there, ex. a lock.
# Writes dist/log-keeper-VERSION-1+mos-plugin_ARCH.deb and its .md5, for amd64 and arm64.
set -eu
cd "$(dirname "$0")"
go_image=golang:1.27-bookworm@sha256:d545147393d9f53226bb60624f0f53a6173493c9d3eb456ec800e15b9152036e
node=node:22-bookworm-slim@sha256:c88745c2d38bc82ba20d2bdfdb18423b1d2b8968dbcfc6dbae140044ed14b31e
limits="--memory=1500m --memory-swap=1500m"
# MOS drops a plugin at the next start unless its version is three numbers.
version=$(sed -n "s/^ *version: '\([0-9]*\.[0-9]*\.[0-9]*\)',$/\1/p" page/plugin.config.js)
[ -n "$version" ] || { echo "page/plugin.config.js needs a version N.N.N" >&2; exit 1; }
# The shown name is in page/plugin.config.js only; the program gets it from here.
title=$(sed -n "s/^ *displayName: '\([A-Za-z0-9 ]*\)',$/\1/p" page/plugin.config.js)
[ -n "$title" ] || { echo "page/plugin.config.js needs a displayName of letters, digits and spaces" >&2; exit 1; }
epoch=${SOURCE_DATE_EPOCH:-$(git log -1 --format=%ct)}
mkdir -p dist
tmp=$(mktemp -d "$PWD/dist/build.XXXXXX")
trap 'rm -rf "$tmp"' EXIT

on() { # a command, here or on the build host
	if [ -n "${BUILD_HOST:-}" ]; then ssh -o BatchMode=yes "$BUILD_HOST" "${BUILD_WRAP:-} $1"; else sh -c "$1"; fi
}

# Each archive is made first: in a pipe a failed tar would go unnoticed.
tar -cf "$tmp/page-src.tar" page/package.json page/package-lock.json page/plugin.config.js page/vite.config.js page/index.html page/src --transform='s,^images/log-keeper\.png$,page/public/icon.png,' images/log-keeper.png
on "docker run --init --rm -i $limits $node sh -euc 'mkdir /w; cd /w; tar x; cd page; npm ci --no-audit --no-fund >&2; npm run build >&2; tar c dist'" <"$tmp/page-src.tar" >"$tmp/page.tar"

for arch in amd64 arm64; do
	deb=log-keeper-$version-1+mos-plugin_$arch.deb
	tar -cf "$tmp/src.tar" --exclude='*_test.go' LICENSE go.mod ./*.go -C "$tmp" page.tar
	on "docker run --init --rm -i $limits -e V=$version -e E=$epoch -e D=$deb -e A=$arch -e \"T=$title\" $go_image sh -euc 'mkdir /w; cd /w; tar x
			mkdir -p root/DEBIAN root/usr/bin/plugins root/usr/share/doc/mos-log-keeper root/var/www/mos-plugins
			CGO_ENABLED=0 GOARCH=\$A go build -p 2 -trimpath -buildvcs=false -ldflags=\"-s -w -buildid= -X \\\"main.title=\$T\\\"\" -o root/usr/bin/plugins/mos-log-keeper . >&2
			tar -xf page.tar; cp -R dist/log-keeper root/var/www/mos-plugins/
			cp LICENSE root/usr/share/doc/mos-log-keeper/copyright
			printf \"%s\\n\" \"Package: mos-log-keeper\" \"Version: \$V-1+mos-plugin\" \"Architecture: \$A\" \"Maintainer: luuvasara <dev@localhost>\" \"Description: \$T for a MOS server: the logs kept after a restart, or sent on\" >root/DEBIAN/control
			find root -type d -exec chmod 755 {} +
			find root -type f -exec chmod 644 {} +
			chmod 755 root/usr/bin/plugins/mos-log-keeper
			find root -exec touch -h -d @\$E {} +
			SOURCE_DATE_EPOCH=\$E DPKG_DEB_THREADS_MAX=1 dpkg-deb --root-owner-group -Zxz --build root \$D >&2
			cat \$D'" <"$tmp/src.tar" >"$tmp/$deb"
	mv "$tmp/$deb" "dist/$deb"
	(cd dist && md5sum "$deb" | awk '{print $1}' >"$deb.md5" && sha256sum "$deb")
done
