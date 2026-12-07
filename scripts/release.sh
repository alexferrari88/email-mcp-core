#!/usr/bin/env bash
set -euo pipefail

cd "$(dirname "$0")/.."
version=${1:?Usage: scripts/release.sh vMAJOR.MINOR.PATCH [output-directory]}
output=${2:-dist}
if [[ ! $version =~ ^v[0-9]+\.[0-9]+\.[0-9]+(-[a-zA-Z0-9.-]+)?$ ]]; then
    printf 'Invalid release version: %s\n' "$version" >&2
    exit 2
fi

mkdir -p "$output"
output=$(cd "$output" && pwd)
stage=$(mktemp -d)
trap 'rm -rf "$stage"' EXIT
mkdir "$stage/artifacts"

artifacts=()
for os in linux darwin windows; do
    for arch in amd64 arm64; do
        name="email-mcp-core_${version#v}_${os}_${arch}"
        binary=email-mcp-core
        if [[ $os == windows ]]; then
            binary+=.exe
        fi

        mkdir "$stage/$name"
        CGO_ENABLED=0 GOOS="$os" GOARCH="$arch" go build -mod=readonly -trimpath \
            -ldflags="-s -w -X main.version=$version" \
            -o "$stage/$name/$binary" ./cmd/email-mcp-core
        cp README.md LICENSE CHANGELOG.md SECURITY.md CONTRIBUTING.md "$stage/$name"
        cp -R docs examples deploy "$stage/$name"
        CGO_ENABLED=0 GOOS="$os" GOARCH="$arch" sh scripts/third-party-notices.sh \
            > "$stage/$name/THIRD_PARTY_NOTICES.txt"
        if [[ $os == windows ]]; then
            (cd "$stage" && zip -qr "artifacts/$name.zip" "$name")
            artifacts+=("$name.zip")
        else
            tar -C "$stage" -czf "$stage/artifacts/$name.tar.gz" "$name"
            artifacts+=("$name.tar.gz")
        fi
        if [[ ${EMAIL_MCP_SBOM:-0} == 1 ]]; then
            CGO_ENABLED=0 GOOS="$os" GOARCH="$arch" cyclonedx-gomod app \
                -json -std -main cmd/email-mcp-core -output "$stage/artifacts/$name.cdx.json" .
            artifacts+=("$name.cdx.json")
        fi
    done
done

(cd "$stage/artifacts" && sha256sum "${artifacts[@]}" > checksums.txt)
for artifact in "${artifacts[@]}" checksums.txt; do
    mv "$stage/artifacts/$artifact" "$output/$artifact"
done
