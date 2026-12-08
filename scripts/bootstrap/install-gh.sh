#!/usr/bin/env bash
# SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
# SPDX-License-Identifier: CC0-1.0

# Install the pinned GitHub CLI (gh), unless that version is already on PATH.
#
# Usage: source this file, then call install_gh
#   source "$(dirname "$0")/../bootstrap/install-gh.sh"
#   install_gh

# shellcheck source=install-common.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/install-common.sh"

# renovate: datasource=github-releases depName=cli/cli
readonly GH_VERSION="v2.103.2"
# Columns as install-common.sh describes them above ci_pinned_asset.
readonly GH_PINS='
linux/amd64   gh_{version}_linux_amd64.tar.gz  62ccf747115ddc61237efffdde66a3c8f70ba249433dc64f70801089b59c59c8  gh_{version}_linux_amd64/bin/gh
linux/arm64   gh_{version}_linux_arm64.tar.gz  4c3e99a50bd8b181a3fe9d69b25dd978bac768148d88f01507c6b4d1ef61a443  gh_{version}_linux_arm64/bin/gh
darwin/amd64  gh_{version}_macOS_amd64.zip     2dc7f1fc4761f96732995f6e4f4c6b4d705f2635da4126620c8b30eaa67b9c98  gh_{version}_macOS_amd64/bin/gh
darwin/arm64  gh_{version}_macOS_arm64.zip     5416000f5d17580a187339e0c4068a01ca5c87f7d4fe6ca64933696f967bc418  gh_{version}_macOS_arm64/bin/gh
'

install_gh() {
  ci_use_installed_pin gh gh "$GH_VERSION" --version && return 0
  local base
  base="$(ci_release_base gh "https://github.com/cli/cli/releases/download")" || return 1
  ci_install_pinned gh "$GH_VERSION" "${base}/v{version}/{asset}" "$GH_PINS" || return 1
  ci_print_installed gh "$(gh --version 2>/dev/null | head -1 | tr -d '\r')"
}
