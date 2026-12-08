#!/usr/bin/env bash
# SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
# SPDX-License-Identifier: CC0-1.0

# Reuse the repository-pinned Syft on PATH only if its executable hash
# matches; otherwise install it from a checksum-verified release archive.
#
# Usage: source this file, then call install_syft
#   source "$(dirname "$0")/../bootstrap/install-syft.sh"
#   install_syft

# shellcheck source=install-common.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/install-common.sh"

# renovate: datasource=github-releases depName=anchore/syft
readonly SYFT_VERSION="v1.57.0"
# Columns as install-common.sh describes them above ci_pinned_asset. The
# hashes are pinned here, from the release's checksums asset, rather than
# downloaded beside the archive.
readonly SYFT_PINS='
linux/amd64   syft_{version}_linux_amd64.tar.gz   9c077a7d43029b3b13e98a8db720661e700c4d58db6352153a06395ae4a2a704  syft
linux/arm64   syft_{version}_linux_arm64.tar.gz   410cbfa0ae0f63246bc0057843760b1de2833cd23919e025e368fd7681308cdb  syft
darwin/amd64  syft_{version}_darwin_amd64.tar.gz  f0e8568a9429ac1c8e4ae9e9c399fede5fcd09e4a7348b47b0532baf1c6500c1  syft
darwin/arm64  syft_{version}_darwin_arm64.tar.gz  17012a5a110323bb1069e513a8665f1ae445905c56b4e3f9a9df4f95c5bb6161  syft
'

# These hashes are for the executable extracted from the verified Linux
# archives of SYFT_VERSION; move them with it. An unknown platform or a
# different binary uses the verified installer instead.
syft_is_pinned_binary() {
  local binary expected actual
  case "$(uname -s)/$(ci_normalize_arch "$(uname -m)")" in
  Linux/amd64) expected=103469021520fc36c94fe5d2139bb45506f520a8043c61b8dcb161053933ba9e ;;
  Linux/arm64) expected=16681d296eb9d4c89ffb9556609a8e4b31e370b3b7b4027829338c4190b254e5 ;;
  *) return 1 ;;
  esac
  binary=$(command -v syft) || return 1
  [[ "$binary" = /* && -f "$binary" && -x "$binary" ]] || return 1
  actual=$(sha256sum <"$binary") || return 1
  [[ "${actual%% *}" = "$expected" ]]
}

install_syft() {
  if syft_is_pinned_binary; then
    printf 'Syft %s already installed (verified SHA-256)\n\n' "$SYFT_VERSION"
    return 0
  fi

  local base
  base="$(ci_release_base syft "https://github.com/anchore/syft/releases/download")" || return 1
  ci_install_pinned syft "$SYFT_VERSION" "${base}/v{version}/{asset}" "$SYFT_PINS" || return 1
  ci_print_installed Syft "$(syft version --output json 2>/dev/null | grep -o '"version":[[:space:]]*"[^"]*"' | cut -d'"' -f4)"
}
