#!/usr/bin/env bash
# CI (.chainguard/ci.yaml; Chainguard allows only its config files under .chainguard/):
# install mise from its release, verified against the release's
# SHASUMS256.txt, then the given tools at the versions mise.toml pins.
# Usage: ci/mise-install.sh <tool>...
set -euo pipefail
: "${MISE_VERSION:?set in .chainguard/ci.yaml}"

f="mise-${MISE_VERSION}-linux-x64"
dir=$(mktemp -d)
(
  cd "$dir"
  curl -fsSLO "https://github.com/jdx/mise/releases/download/${MISE_VERSION}/$f"
  curl -fsSLO "https://github.com/jdx/mise/releases/download/${MISE_VERSION}/SHASUMS256.txt"
  grep " \./$f\$" SHASUMS256.txt | sha256sum -c -
)
mkdir -p /usr/local/bin
install -m 0755 "$dir/$f" /usr/local/bin/mise
rm -rf "$dir"

mise --version
mise install "$@"
