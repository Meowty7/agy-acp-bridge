#!/bin/sh
# Build the release assets for one version: platform binaries, SHA256SUMS and the npm
# package tarball. Usage: scripts/release-assets.sh 0.1.0 dist
set -eu

version=${1:?usage: release-assets.sh VERSION OUTDIR}
out=${2:?usage: release-assets.sh VERSION OUTDIR}
root=$(cd "$(dirname "$0")/.." && pwd)

mkdir -p "$out"
out=$(cd "$out" && pwd)

for target in linux/amd64 linux/arm64 windows/amd64 windows/arm64 darwin/amd64 darwin/arm64; do
	os=${target%/*}
	arch=${target#*/}
	ext=""
	[ "$os" = "windows" ] && ext=".exe"
	CGO_ENABLED=0 GOOS=$os GOARCH=$arch go build -C "$root" -trimpath -ldflags "-s -w" \
		-o "$out/agy-acp-bridge-$os-$arch$ext" ./cmd/agy-acp-bridge
done
(cd "$out" && sha256sum agy-acp-bridge-linux-amd64 agy-acp-bridge-linux-arm64 agy-acp-bridge-windows-amd64.exe agy-acp-bridge-windows-arm64.exe agy-acp-bridge-darwin-amd64 agy-acp-bridge-darwin-arm64 > SHA256SUMS)

pkg=$(mktemp -d)
trap 'rm -rf "$pkg"' EXIT
cp -R "$root/opencode/bin" "$root/opencode/plugin" "$root/opencode/package.json" "$pkg/"
cp "$root/opencode/README.md" "$root/opencode/LICENSE" "$pkg/"
packed=$(cd "$pkg" && npm pkg set version="$version" >/dev/null && npm pack --silent --pack-destination "$out")

# Check the tarball that ships, not the checkout the tests ran against.
tarball="$out/meowty7-agy-acp-bridge-$version.tgz"
[ "$out/$packed" = "$tarball" ] || { echo "release-assets: npm pack wrote $packed, expected $(basename "$tarball")" >&2; exit 1; }
listing=$(tar tzf "$tarball")
for f in package/package.json package/bin/agy-acp-bridge.js package/plugin/index.mjs package/plugin/native/index.mjs \
	package/plugin/native/acp.mjs package/plugin/native/prompt.mjs package/plugin/native/mcp.mjs \
	package/plugin/native/reads.mjs package/plugin/native/relay.mjs package/README.md package/LICENSE; do
	printf '%s\n' "$listing" | grep -Fqx "$f" || { echo "release-assets: $f missing from $tarball" >&2; exit 1; }
done
[ "$(tar xOzf "$tarball" package/package.json | node -p 'JSON.parse(require("fs").readFileSync(0)).version')" = "$version" ] ||
	{ echo "release-assets: tarball version is not $version" >&2; exit 1; }
ls -1 "$out"
