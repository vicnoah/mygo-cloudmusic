#!/usr/bin/env bash
set -euo pipefail

root=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)
export CGO_ENABLED=0

if [[ ${1:-} != --patched ]]; then
    out=$(realpath -m -- "${1:-$root/build/mygo-1-native/windows-cover-fix}")
    exec bash "$root/scripts/with-patched-mygo.sh" bash "$root/scripts/build-mygo-beta-windows.sh" --patched "$out"
fi
shift
out="${1:-$root/build/mygo-1-native/windows-cover-fix}"
mkdir -p "$out/plugins"
out=$(cd -- "$out" && pwd)

plugins=(netease qqmusic songloft subsonic)
for plugin in "${plugins[@]}"; do
    (cd "$root" && GOOS=windows GOARCH=amd64 go build -trimpath -ldflags='-s -w -H=windowsgui' \
        -o "$out/plugins/$plugin-plugin.exe" "github.com/waygu-music-plugin/$plugin/cmd/$plugin-plugin")
done
hashes=$(cd "$out/plugins" && sha256sum "${plugins[@]/%/-plugin.exe}" |
    awk '{printf "%s%s=%s", (NR>1?",":""), $1, $2}')
stage=$(mktemp -d)
trap 'rm -r -- "$stage"' EXIT
# Use the production packager to embed the app icon in the test executable.
(cd "$root" && MYGO_LDFLAGS="-X waygu-music/internal/app.previewPluginHashes=$hashes" \
    go tool mygo build -platform windows/amd64 -skip-installer -o "$stage")
cp "$stage/windows-amd64/Wagyu Music.exe" "$out/Wagyu Music MyGo Native Beta 8.exe"
cp "$stage/windows-amd64/MyGo-LICENSE.txt" "$out/"
