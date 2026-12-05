#!/bin/sh
# Build the release assets for one version: Linux binaries, SHA256SUMS and the npm
# package tarball. Usage: scripts/release-assets.sh 0.1.0 dist
set -eu

version=${1:?usage: release-assets.sh VERSION OUTDIR}
out=${2:?usage: release-assets.sh VERSION OUTDIR}
root=$(cd "$(dirname "$0")/.." && pwd)

mkdir -p "$out"
out=$(cd "$out" && pwd)

for arch in amd64 arm64; do
	CGO_ENABLED=0 GOOS=linux GOARCH=$arch go build -C "$root" -trimpath -ldflags "-s -w" \
		-o "$out/agy-acp-bridge-linux-$arch" ./cmd/agy-acp-bridge
done
(cd "$out" && sha256sum agy-acp-bridge-linux-amd64 agy-acp-bridge-linux-arm64 > SHA256SUMS)

pkg=$(mktemp -d)
trap 'rm -rf "$pkg"' EXIT
cp -R "$root/npm/bin" "$root/npm/package.json" "$pkg/"
cp "$root/npm/README.md" "$pkg/"
(cd "$pkg" && npm pkg set version="$version" >/dev/null && npm pack --silent --pack-destination "$out" >/dev/null)
ls -1 "$out"
