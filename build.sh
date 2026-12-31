#!/bin/sh
# Builds the plugin's .deb files in containers; the same commit gives the same bytes.
#   ./build.sh            (set DOCKER_CONTEXT to build on another machine)
# Writes dist/apprise-VERSION-1+mos-plugin_ARCH.deb and its .md5, for amd64 and arm64.
set -eu
cd "$(dirname "$0")"
node=node:22-bookworm-slim@sha256:c88745c2d38bc82ba20d2bdfdb18423b1d2b8968dbcfc6dbae140044ed14b31e
golang=golang:1.27-bookworm@sha256:d545147393d9f53226bb60624f0f53a6173493c9d3eb456ec800e15b9152036e
py=python:3.13-slim-trixie
limits="--memory=1500m --memory-swap=1500m"
# MOS reinstalls a plugin at boot only from a folder named by three numbers, and that
# name is the release tag: tag the release exactly as the version here.
version=$(sed -n "s/^ *version: '\([0-9]*\.[0-9]*\.[0-9]*\)',$/\1/p" page/plugin.config.js)
[ -n "$version" ] || { echo "page/plugin.config.js needs a version N.N.N" >&2; exit 1; }
epoch=${SOURCE_DATE_EPOCH:-$(git log -1 --format=%ct)}
mkdir -p dist
tmp=$(mktemp -d dist/build.XXXXXX)
trap 'rm -rf "$tmp"' EXIT

tar -c plugins/apprise.json page/package.json page/package-lock.json page/plugin.config.js page/vite.config.js page/index.html page/src --transform='s,^images/apprise\.png$,page/public/icon.png,' images/apprise.png |
	docker run --rm -i $limits "$node" sh -euc 'mkdir /w; cd /w; tar x; cd page; npm ci --no-audit --no-fund >&2; npm run build >&2; tar c dist' >"$tmp/page.tar"

# Apprise and what it needs, only the files whose checksums are in the lock file.
tar -c python/requirements.lock |
	docker run --rm -i $limits "$py" sh -euc 'mkdir /w; cd /w; tar x
		pip install -q --root-user-action=ignore --require-hashes --no-deps --only-binary=:all: --no-compile --target site -r python/requirements.lock >&2
		rm -rf site/bin site/apprise/i18n/*/LC_MESSAGES/*.po
		tar c site' >"$tmp/site.tar"

for arch in amd64 arm64; do
	deb=apprise-$version-1+mos-plugin_$arch.deb
	tar -c LICENSE go.mod ./*.go python/send.py -C "$tmp" page.tar site.tar |
		docker run --rm -i $limits -e V="$version" -e E="$epoch" -e D="$deb" -e A="$arch" "$golang" sh -euc '
		mkdir /w; cd /w; tar x
		mkdir -p root/DEBIAN root/usr/bin/plugins root/usr/lib/mos-apprise root/usr/share/doc/mos-apprise root/var/www/mos-plugins
		CGO_ENABLED=0 GOARCH=$A go build -p 2 -trimpath -buildvcs=false -ldflags="-s -w -buildid=" -o root/usr/bin/plugins/mos-apprise . >&2
		cp python/send.py root/usr/lib/mos-apprise/
		tar -xf site.tar -C root/usr/lib/mos-apprise
		tar -xf page.tar; cp -R dist/apprise root/var/www/mos-plugins/
		{ echo "mos-apprise is under the MIT licence:"; cat LICENSE
		  echo; echo "/usr/lib/mos-apprise/site holds these packages; each licence is in its *.dist-info folder there:"
		  for d in root/usr/lib/mos-apprise/site/*.dist-info; do basename "$d" .dist-info; done; } >root/usr/share/doc/mos-apprise/copyright
		printf "%s\n" "Package: mos-apprise-plugin" "Version: $V-1+mos-plugin" "Architecture: $A" \
			"Maintainer: luuvasara <dev@localhost>" "Depends: python3, python3-yaml" \
			"Description: Sends MOS notifications through Apprise" >root/DEBIAN/control
		find root -type d -exec chmod 755 {} +
		find root -type f -exec chmod 644 {} +
		chmod 755 root/usr/bin/plugins/mos-apprise
		find root -exec touch -h -d "@$E" {} +
		SOURCE_DATE_EPOCH=$E DPKG_DEB_THREADS_MAX=1 dpkg-deb --root-owner-group -Zxz --build root "$D" >&2
		cat "$D"' >"dist/$deb"
	(cd dist && md5sum "$deb" | awk '{print $1}' >"$deb.md5" && sha256sum "$deb" && ls -l "$deb")
done
