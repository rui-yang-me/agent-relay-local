#!/bin/sh
# Supply a verified Linux Go distribution for the local Docker architecture.
set -eu
cd "$(dirname "$0")/.."
archive=$1
digest=$2
test -n "$digest" && test "$(shasum -a 256 "$archive" | cut -d' ' -f1)" = "$digest" || exit 1
temp=$(mktemp -d)
trap 'rm -rf "$temp"' EXIT
cp "$archive" "$temp/go.tgz"
CGO_ENABLED=0 GOOS=linux GOARCH="$(go env GOARCH)" go build -trimpath -o "$temp/check" ./cmd/relay-go-check
printf '%s\n' 'FROM scratch' 'ADD go.tgz /' 'COPY check /check' 'USER 65534:65534' 'ENTRYPOINT ["/check"]' > "$temp/Dockerfile"
docker build --network=none --pull=false -q "$temp"
