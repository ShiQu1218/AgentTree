#!/bin/sh
# Installs AgentTree for the current user. No root rights are needed.
#   curl -fsSL https://raw.githubusercontent.com/ShiQu1218/AgentTree/main/scripts/install.sh | sh
# Fetch this script from the protected main branch, not from the release: anyone who can
# replace release assets could replace a script served from there too.
set -eu

base="https://github.com/ShiQu1218/AgentTree/releases/latest/download"

# The release signing key (releasePublicKey in cmd/agenttree/update.go). SHA256SUMS is
# trusted only after its signature checks out against this key, so replacing the
# release's binary and checksums together is not enough to get code installed.
release_key="-----BEGIN PUBLIC KEY-----
MCowBQYDK2VwAyEAzk4puuQKozY5WTzPT6b+CgtX6FJt2zGzf06yNMfxWAw=
-----END PUBLIC KEY-----"

# verify_signature KEY_PEM DATA SIG succeeds only if SIG is the Ed25519 signature of DATA by KEY_PEM.
verify_signature() {
  openssl pkeyutl -verify -pubin -inkey "$1" -rawin -in "$2" -sigfile "$3" >/dev/null 2>&1
}

case "$(uname -m)" in
  x86_64 | amd64) arch="amd64" ;;
  aarch64 | arm64) arch="arm64" ;;
  *) echo "AgentTree does not support this processor: $(uname -m)" >&2; exit 1 ;;
esac
asset="agenttree-linux-$arch"

if ! command -v openssl >/dev/null 2>&1; then
  echo "AgentTree needs openssl (3.0 or newer) to check the download's signature. Install it and run this again." >&2
  exit 1
fi

dir="$(mktemp -d)"
trap 'rm -rf "$dir"' EXIT

echo "Downloading AgentTree..."
curl -fsSL "$base/$asset" -o "$dir/agenttree"
curl -fsSL "$base/SHA256SUMS" -o "$dir/SHA256SUMS"
curl -fsSL "$base/SHA256SUMS.sig" -o "$dir/SHA256SUMS.sig"

printf '%s\n' "$release_key" > "$dir/release.pem"
if ! verify_signature "$dir/release.pem" "$dir/SHA256SUMS" "$dir/SHA256SUMS.sig"; then
  echo "SHA256SUMS is not signed by the AgentTree release key (checking needs openssl 3.0 or newer). Nothing was installed." >&2
  exit 1
fi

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
