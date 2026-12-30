#!/bin/sh
# All tarballs supplied locally by operator, Linux/native Docker architecture.
set -eu
cd "$(dirname "$0")/.."
check(){ test "$(shasum -a 256 "$1"|cut -d' ' -f1)" = "$2"; }
check "$1" "$2"
check "$3" "$4"
check "$5" "$6"
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
cp "$1" "$tmp/go.tgz"
cp "$3" "$tmp/base.tgz"
tar -xOzf "$5" package/bin/node > "$tmp/node"
chmod 755 "$tmp/node"
cp -R "$(npm root -g)/npm" "$tmp/npm"
CGO_ENABLED=0 GOOS=linux GOARCH="$(go env GOARCH)" go build -trimpath -o "$tmp/check" ./cmd/relay-go-check
cat > "$tmp/Dockerfile" <<'BUILD'
FROM scratch
ADD base.tgz /
ADD go.tgz /
COPY node /usr/local/bin/node
COPY npm /usr/local/lib/node_modules/npm
COPY check /check
RUN ln -s /usr/local/lib/node_modules/npm/bin/npm-cli.js /usr/local/bin/npm && /usr/local/bin/node --version
USER 65534:65534
ENTRYPOINT ["/check"]
BUILD
docker build --network=none --pull=false -q "$tmp"
