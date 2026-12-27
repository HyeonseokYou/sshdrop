#!/bin/sh
# Downloads Microsoft's redistributable ConPTY into the given folder.
set -eu
dir=$1
v=1.25.261218001
sha=86e2d70f26646b6d717471d31d3c66651de9c2d96fd3e893a798e1682c9054ed
tmp=$(mktemp -d)
curl -fsSLo "$tmp/c.zip" "https://api.nuget.org/v3-flatcontainer/microsoft.windows.console.conpty/$v/microsoft.windows.console.conpty.$v.nupkg"
if command -v sha256sum >/dev/null; then sum=sha256sum; else sum="shasum -a 256"; fi # macOS
echo "$sha  $tmp/c.zip" | $sum -c -
mkdir -p "$dir"
unzip -qoj "$tmp/c.zip" runtimes/win-x64/native/conpty.dll build/native/runtimes/x64/OpenConsole.exe -d "$dir"
