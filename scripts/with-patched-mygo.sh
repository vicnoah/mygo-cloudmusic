#!/usr/bin/env bash
set -euo pipefail

mode=workspace
if [[ ${1:-} == --modfile ]]; then
    mode=modfile
    shift
fi
if (( $# == 0 )); then
    printf 'Usage: %s [--modfile] command [args...]\n' "$0" >&2
    exit 2
fi

root=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)
cd "$root"
module=github.com/egoist/mygo
version=$(GOWORK=off go list -m -f '{{.Version}}' "$module")
patch="$root/patches/mygo-$version-windows-idle-images.patch"
if [[ ! -f "$patch" ]]; then
    printf 'Review the Windows renderer patch for %s %s before building.\n' "$module" "$version" >&2
    exit 1
fi

tmp=$(mktemp -d)
work=
trap '[[ -z "$work" ]] || rm -f -- "$work" "$work.sum"; rm -rf -- "$tmp"' EXIT
src=$(GOWORK=off go mod download -json "$module@$version" | jq -er .Dir)
cp -R -- "$src/." "$tmp/mygo"
chmod -R u+w "$tmp/mygo"
(
    cd "$tmp/mygo"
    git apply --check "$patch"
    git apply "$patch"
)

if [[ "$mode" == modfile ]]; then
    # The plugin packager sets GOWORK=off for each child build.
    cp -- go.mod "$tmp/patched.mod"
    cp -- go.sum "$tmp/patched.sum"
    export GOWORK=off
    go mod edit -modfile "$tmp/patched.mod" -replace "$module=$tmp/mygo"
    export GOFLAGS="${GOFLAGS:+$GOFLAGS }'-modfile=$tmp/patched.mod'"
    "$@"
    exit
fi

active=$(go env GOWORK)
if [[ -n "$active" && "$active" != off ]]; then
    # Keep relative module paths and replacements valid in the copied workspace.
    work=$(mktemp "$(dirname -- "$active")/.mygo-patched.XXXXXX.work")
    cp -- "$active" "$work"
    if [[ -f "$active.sum" ]]; then
        cp -- "$active.sum" "$work.sum"
    fi
else
    work="$tmp/go.work"
    (cd "$tmp" && GOWORK=off go work init "$root")
fi

export GOWORK="$work"
go work edit -replace "$module=$tmp/mygo"
"$@"
