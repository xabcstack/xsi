#!/bin/sh
# Run with the same GOOS, GOARCH and CGO_ENABLED as the API build.
set -eu
export LC_ALL=C
cd "$(dirname "$0")/.."

# Only the main program's imports, excluding XSI itself and test dependencies.
# Keep the package directory so that licenses below a module root are included.
go_version=$(go env GOVERSION)
go_root=$(go env GOROOT)
packages=$(go list -deps -f '{{if .Standard}}Go||{{.Dir}}{{else if not .Module.Main}}{{.Module.Path}}@{{.Module.Version}}|{{.Module.Dir}}|{{.Dir}}{{end}}' .)
package_dirs() {
    while IFS='|' read -r name root dir; do
        [ -n "$name" ] || continue
        # For vendored standard library packages .Root can refer to the module cache.
        if [ "$name" = Go ]; then name=$go_version; root=$go_root; fi
        [ -n "$root" ] || { echo "Missing module root for $name" >&2; exit 1; }
        while :; do
            case "$dir" in
                "$root"|"$root"/*) printf '%s|%s|%s\n' "$name" "$root" "$dir" ;;
                *) echo "Invalid dependency path for $name" >&2; exit 1 ;;
            esac
            [ "$dir" != "$root" ] || break
            dir=${dir%/*}
        done
    done <<EOF
$packages
EOF
}

# Deduplicate shared ancestors. Use exact file names, never e.g. notice_response.go.
dirs=$(package_dirs)
sorted=$(printf '%s\n' "$dirs" | sort -u)
while IFS='|' read -r name root dir; do
    found=false
    for file in "$dir"/*; do
        case "${file##*/}" in
            LICENSE|License|license|LICENSE.txt|LICENSE.md|COPYING|COPYING.txt) kind=license ;;
            NOTICE|NOTICE.txt|NOTICE.md|PATENTS) kind=notice ;;
            *) continue ;;
        esac
        [ -f "$file" ] && [ ! -L "$file" ] && [ -s "$file" ] || continue
        if [ "$kind" = license ]; then found=true; fi
        printf '\n===== %s / %s =====\n\n' "$name" "${file#"$root"/}"
        cat "$file"
        printf '\n'
    done
    if [ "$dir" = "$root" ] && [ "$found" = false ]; then
        echo "Missing license for $name" >&2
        exit 1
    fi
done <<EOF
$sorted
EOF
