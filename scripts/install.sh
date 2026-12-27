#!/bin/sh
# Installs rssh into ~/.local/bin (or the folder given as the first argument).
set -eu
dir=${1:-$HOME/.local/bin}
mkdir -p "$dir"
cp "$(dirname "$0")/rssh" "$dir/rssh.new"
chmod 755 "$dir/rssh.new"
if [ "$(uname)" = Darwin ]; then xattr -d com.apple.quarantine "$dir/rssh.new" 2>/dev/null || true; fi
mv "$dir/rssh.new" "$dir/rssh"
echo "Installed to $dir/rssh"
case ":$PATH:" in *":$dir:"*) ;; *) echo "Add this to your shell profile: export PATH=\"$dir:\$PATH\"" ;; esac
