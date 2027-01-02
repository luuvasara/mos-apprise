#!/bin/sh
# Runs the tests in containers:  ./test.sh   (set DOCKER_CONTEXT to use another machine)
#   MOS_NOTIFY=/path/to/mos-notify ./test.sh   also runs MOS's own sender, taken from a MOS image
set -eu
cd "$(dirname "$0")"
golang=golang:1.27-bookworm@sha256:d545147393d9f53226bb60624f0f53a6173493c9d3eb456ec800e15b9152036e
limits="--memory=1500m --memory-swap=1500m"

tar -c go.mod README.md page/src/Plugin.vue page/plugin.config.js page/vite.config.js ./*.go functions build.sh test.sh maintainer.json plugins python test |
	docker run --rm -i $limits "$golang" sh -euc 'mkdir /w; cd /w; tar x
		apt-get update -qq >&2; apt-get install -qq -y --no-install-recommends jq shellcheck python3 >&2
		gofmt -d .; test -z "$(gofmt -l .)"
		go vet ./...; GOARCH=arm64 go vet ./...
		shellcheck -S warning functions build.sh test.sh
		for f in maintainer.json plugins/*.json; do jq -e . "$f" >/dev/null; done
		for f in python/send.py test/e2e.py; do python3 -c "import ast,sys; ast.parse(open(sys.argv[1]).read())" "$f"; done
		go test -p 2 -count=1 ./...'

./build.sh
image=mos-apprise-test:$$
docker build -q $limits -t "$image" - <test/Dockerfile >/dev/null
tmp=$(mktemp -d dist/test.XXXXXX)
trap 'rm -rf "$tmp"; docker image rm "$image" >/dev/null' EXIT
# exactly the package just built: dist/ may hold older ones
v=$(sed -n "s/^ *version: '\([0-9]*\.[0-9]*\.[0-9]*\)',$/\1/p" page/plugin.config.js)
cp "dist/apprise-$v-1+mos-plugin_amd64.deb" functions test/e2e.py "$tmp/"
[ -z "${MOS_NOTIFY:-}" ] || cp "$MOS_NOTIFY" "$tmp/mos-notify"
tar -c -C "$tmp" . |
	timeout 400 docker run --rm -i --network none $limits "$image" sh -euc 'mkdir /in; cd /in; tar x; python3 -I e2e.py'
