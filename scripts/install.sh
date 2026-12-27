#!/bin/sh
# Installs sshdrop into ~/.local/bin (or the folder given as the first argument).
set -eu
dir=${1:-$HOME/.local/bin}
mkdir -p "$dir"
cp "$(dirname "$0")/sshdrop" "$dir/sshdrop.new"
chmod 755 "$dir/sshdrop.new"
if [ "$(uname)" = Darwin ]; then xattr -d com.apple.quarantine "$dir/sshdrop.new" 2>/dev/null || true; fi
mv "$dir/sshdrop.new" "$dir/sshdrop"
echo "Installed to $dir/sshdrop"
case ":$PATH:" in *":$dir:"*) ;; *) echo "Add this to your shell profile: export PATH=\"$dir:\$PATH\"" ;; esac
