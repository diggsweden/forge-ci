#!/usr/bin/env bash
# SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
# SPDX-License-Identifier: CC0-1.0

# Install the repository-pinned cosign (Sigstore signing CLI).
#
# cosign is required by forge-ci's Sigstore-keyless and KMS-backed
# signing paths (`release sign --method=sigstore|kms`). The GPG path
# does not use cosign.
#
# Usage: source this file, then call install_cosign
#   source "$(dirname "$0")/../bootstrap/install-cosign.sh"
#   install_cosign

# shellcheck source=install-common.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/install-common.sh"

# renovate: datasource=github-releases depName=sigstore/cosign
# cosign 3.x is required: the v3 bundle format is the only output
# layout we support. Adapters pass --bundle / --new-bundle-format.
readonly COSIGN_VERSION="v3.1.4"
# Columns as install-common.sh describes them above ci_pinned_asset.
readonly COSIGN_PINS='
linux/amd64   cosign-linux-amd64   424e2c97d0b45fd7a6b608a87f090f35633f4c23ece5f092d48bba11aaf4bbfa  -
linux/arm64   cosign-linux-arm64   ade83b7aac62e131cacfe96d958948b2150cc9efec46a570a2649b8e27dedad2  -
darwin/amd64  cosign-darwin-amd64  9d1e4abe2b6be279ed0d2ff706fde1ccd738747c834e3e6d44039c238867334f  -
darwin/arm64  cosign-darwin-arm64  9f9b8cd557cf2e5b3df3373a00baa005a86b02391e3e06dd0ce37b3a1533d3a4  -
'

install_cosign() {
  local base
  base="$(ci_release_base cosign "https://github.com/sigstore/cosign/releases/download")" || return 1
  ci_install_pinned cosign "$COSIGN_VERSION" "${base}/v{version}/{asset}" "$COSIGN_PINS" || return 1
  if ! cosign version 2>/dev/null | grep -Eq "GitVersion:[[:space:]]*${COSIGN_VERSION}([[:space:]]|$)"; then
    printf 'ERROR: installed cosign does not report expected version %s\n' "$COSIGN_VERSION" >&2
    rm -f "$(ci_install_dir cosign)/cosign"
    return 1
  fi
  ci_print_installed cosign "$(cosign version 2>/dev/null | grep -o 'GitVersion:[^ ]*' | head -1)"
}
