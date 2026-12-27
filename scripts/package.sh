#!/bin/bash
# Builds the release archives into out/. Needs Go, curl and unzip.
set -euo pipefail
cd "$(dirname "$0")/.."
export CGO_ENABLED=0
mkdir -p out
notices() { # licenses of everything inside the binary
  echo "sshdrop includes the following software."
  GOOS=$1 go list -deps -f '{{with .Module}}{{if not .Main}}{{.Path}} {{.Version}}|{{.Dir}}{{end}}{{end}}' ./cmd/sshdrop | sort -u | while IFS='|' read -r name dir; do
    printf '\n==== %s ====\n' "$name"; cat "$dir"/LICENSE*
  done
  printf '\n==== Go ====\n'; cat "$(go env GOROOT)/LICENSE"
  if [ "$1" = windows ]; then
    printf '\n==== Microsoft.Windows.Console.ConPTY (conpty.dll, OpenConsole.exe) ====\n'
    curl -fsSL https://raw.githubusercontent.com/microsoft/terminal/main/LICENSE
  fi
}
for t in windows/amd64 linux/amd64 linux/arm64 darwin/amd64 darwin/arm64; do
  os=${t%/*} arch=${t#*/} name=sshdrop-$os-$arch
  mkdir -p "out/$name"
  exe=sshdrop; [ "$os" = windows ] && exe=sshdrop.exe
  GOOS=$os GOARCH=$arch go build -trimpath -ldflags='-s -w' -o "out/$name/$exe" ./cmd/sshdrop
  notices "$os" > "out/$name/THIRD-PARTY-NOTICES.txt"
  cp README.md README.ko.md LICENSE "out/$name/"
  if [ "$os" = windows ]; then
    sh scripts/conpty.sh "out/$name"
    cp scripts/install.ps1 "out/$name/"
    if command -v zip >/dev/null; then (cd out && zip -qr "$name.zip" "$name")
    else (cd out && "$SYSTEMROOT/System32/tar.exe" -a -cf "$name.zip" "$name"); fi
  else
    cp scripts/install.sh "out/$name/"; chmod +x "out/$name/install.sh"
    # fixed owner and mode: never record who built it
    tar -C out --owner=0 --group=0 --numeric-owner --mode=755 -czf "out/$name.tar.gz" "$name"
  fi
done
cd out && sha256sum ./*.zip ./*.tar.gz > SHA256SUMS && cat SHA256SUMS
