#!/bin/sh
# Installs sshdrop into ~/.local/bin, or the given folder.
# Usage: ./install.sh [--alias rssh] [folder]
set -eu
alias=
if [ "${1:-}" = --alias ]; then alias=${2:?name missing}; shift 2; fi
dir=${1:-$HOME/.local/bin}
case $alias in ssh | sshdrop | -* | *[!A-Za-z0-9_-]*) echo "Cannot use '$alias' as an alias." >&2; exit 1 ;; esac
if [ -n "$alias" ] && { [ -e "$dir/$alias" ] || [ -L "$dir/$alias" ]; } && [ "$(readlink "$dir/$alias")" != sshdrop ]; then
  echo "$dir/$alias exists and is not ours." >&2; exit 1
fi
mkdir -p "$dir"
cp "$(dirname "$0")/sshdrop" "$dir/sshdrop.new"
chmod 755 "$dir/sshdrop.new"
if [ "$(uname)" = Darwin ]; then xattr -d com.apple.quarantine "$dir/sshdrop.new" 2>/dev/null || true; fi
mv "$dir/sshdrop.new" "$dir/sshdrop"
if [ -n "$alias" ]; then ln -sf sshdrop "$dir/$alias"; fi
echo "Installed to $dir/sshdrop${alias:+ (also as $alias)}"
case ":$PATH:" in *":$dir:"*) ;; *) echo "Add this to your shell profile: export PATH=\"$dir:\$PATH\"" ;; esac
