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

# release_version SUMS prints the version named by the signed "# agenttree-release vX.Y.Z"
# line, or nothing when there is no such line or more than one. The line binds the
# signature to one release, so an older, validly signed release cannot pass as the latest.
release_version() {
  awk '/^# agenttree-release/ { n++; if ($0 ~ /^# agenttree-release v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$/) v = $3; else bad = 1 }
    END { if (n == 1 && !bad) print v }' "$1"
}

# is_older A B succeeds when version A is older than version B. It fails when either is
# not a vX.Y.Z version (a "dev" build, say), as agenttree's own comparison does.
is_older() {
  awk -v a="$1" -v b="$2" '
    function parse(v, p) { sub(/^v/, "", v); sub(/-.*/, "", v); return v ~ /^[0-9]+\.[0-9]+\.[0-9]+$/ && split(v, p, ".") == 3 }
    BEGIN {
      if (!parse(a, x) || !parse(b, y)) exit 1
      for (i = 1; i <= 3; i++) if (x[i] + 0 != y[i] + 0) exit !(x[i] + 0 < y[i] + 0)
      exit 1
    }'
}

# refuse_downgrade REASON stops the install, unless AGENTTREE_ALLOW_DOWNGRADE=1 asks for
# the downgrade on purpose; then it only warns.
refuse_downgrade() {
  if [ "${AGENTTREE_ALLOW_DOWNGRADE:-}" = "1" ]; then
    echo "WARNING: $1 Installing it anyway because AGENTTREE_ALLOW_DOWNGRADE=1." >&2
    return 0
  fi
  echo "$1 Nothing was installed. To downgrade on purpose, run this again with AGENTTREE_ALLOW_DOWNGRADE=1." >&2
  exit 1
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

version="$(release_version "$dir/SHA256SUMS")"
installed_bin="$HOME/.local/bin/agenttree"
installed=""
if [ -x "$installed_bin" ]; then
  installed="$("$installed_bin" version 2>/dev/null || true)"
fi
if [ -z "$version" ]; then
  refuse_downgrade "SHA256SUMS names no release version, so it may be an old release."
elif is_older "$version" "$installed"; then
  refuse_downgrade "This release ($version) is older than the installed AgentTree ($installed)."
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
