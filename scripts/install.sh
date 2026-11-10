#!/bin/sh
# Installs AgentTree for the current user. No root rights are needed.
#   curl -fsSL https://github.com/ShiQu1218/AgentTree/releases/latest/download/install.sh | sh
set -eu

base="https://github.com/ShiQu1218/AgentTree/releases/latest/download"

case "$(uname -m)" in
  x86_64 | amd64) arch="amd64" ;;
  aarch64 | arm64) arch="arm64" ;;
  *) echo "AgentTree does not support this processor: $(uname -m)" >&2; exit 1 ;;
esac
asset="agenttree-linux-$arch"

dir="$(mktemp -d)"
trap 'rm -rf "$dir"' EXIT

echo "Downloading AgentTree..."
curl -fsSL "$base/$asset" -o "$dir/agenttree"
curl -fsSL "$base/SHA256SUMS" -o "$dir/SHA256SUMS"

expected="$(awk -v name="$asset" '{ file = $2; sub(/^\*/, "", file); if (file == name) print $1 }' "$dir/SHA256SUMS")"
if [ -z "$expected" ]; then
  echo "SHA256SUMS has no entry for $asset." >&2
  exit 1
fi
actual="$(sha256sum "$dir/agenttree" | awk '{ print $1 }')"
if [ "$expected" != "$actual" ]; then
  echo "The download does not match its checksum. Nothing was installed." >&2
  exit 1
fi

chmod +x "$dir/agenttree"
"$dir/agenttree" install
