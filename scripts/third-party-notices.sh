#!/bin/sh
set -eu

go_root=$(go env GOROOT)
modules=$(go list -mod=readonly -deps -f '{{with .Module}}{{if not .Main}}{{.Path}} {{.Version}} {{.Dir}}{{end}}{{end}}' ./cmd/email-mcp-core)

printf 'Go standard library\n'
for notice in "$go_root/LICENSE" "$go_root/PATENTS"; do
    printf '\n--- %s ---\n\n' "${notice##*/}"
    cat "$notice"
done

vendor_notices=$(find "$go_root/src/vendor" -type f \( -name LICENSE -o -name NOTICE -o -name PATENTS \))
printf '%s\n' "$vendor_notices" | LC_ALL=C sort | while IFS= read -r notice; do
    [ -n "$notice" ] || continue
    printf '\n--- Go bundled dependency %s ---\n\n' "${notice#"$go_root/src/vendor/"}"
    cat "$notice"
done

printf '%s\n' "$modules" | LC_ALL=C sort -u | while read -r module version directory; do
    [ -n "$module" ] || continue
    found=false
    for notice in "$directory"/LICENSE* "$directory"/LICENCE* "$directory"/COPYING* "$directory"/NOTICE* "$directory"/PATENTS*; do
        [ -f "$notice" ] || continue
        found=true
        printf '\n--- %s %s / %s ---\n\n' "$module" "$version" "${notice##*/}"
        cat "$notice"
    done
    if [ "$found" = false ]; then
        printf 'No license or notice file found for %s %s\n' "$module" "$version" >&2
        exit 1
    fi
done
