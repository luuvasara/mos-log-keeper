#!/bin/sh
# Inside the Go image: the checks, then the program as the tests need it, with a
# boot id that can be changed and messages at once. usage: build-test.sh OUT
set -eu
f=$(gofmt -l .)
[ -z "$f" ] || { echo "gofmt: $f" >&2; gofmt -d . >&2; exit 1; }
go vet ./... >&2
GOARCH=arm64 go vet ./... >&2
go test -count=1 ./... >&2
x="-X main.bootIDFile=/tmp/bootid -X main.notifyAfter=0s"
CGO_ENABLED=0 go build -trimpath -buildvcs=false -ldflags="$x" -o "$1/bin" .
CGO_ENABLED=0 go build -trimpath -buildvcs=false -ldflags="$x -X main.floorMB=999999999" -o "$1/floorbin" .
