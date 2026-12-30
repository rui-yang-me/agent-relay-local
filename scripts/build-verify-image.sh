#!/bin/sh
# Local only. Supply a trusted, already installed Linux toolchain by image ID.
set -eu
cd "$(dirname "$0")/.."
base=${1:?expected local image ID}
test "$(docker image inspect --format '{{.Id}}' "$base")" = "$base"
arch=$(docker image inspect --format '{{.Os}}/{{.Architecture}}' "$base")
case "$arch" in linux/amd64|linux/arm64) ;; *) exit 1;; esac
temp=$(mktemp -d)
trap 'rm -rf "$temp"' EXIT
CGO_ENABLED=0 GOOS=linux GOARCH=${arch#linux/} go build -trimpath -o "$temp/check" ./cmd/relay-go-check
# Local immutable image IDs are resolved by the classic builder, without registry access.
printf '%s\n' "FROM $base" 'COPY check /check' 'ENTRYPOINT ["/check"]' > "$temp/Dockerfile"
DOCKER_BUILDKIT=0 docker build --platform "$arch" --network=none --pull=false -q "$temp"
