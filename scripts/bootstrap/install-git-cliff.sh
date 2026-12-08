#!/usr/bin/env bash
# SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
# SPDX-License-Identifier: CC0-1.0

# Install the pinned git-cliff, unless that version is already on PATH.
#
# Usage: source this file, then call install_git_cliff
#   source "$(dirname "$0")/../bootstrap/install-git-cliff.sh"
#   install_git_cliff

# shellcheck source=install-common.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/install-common.sh"

# renovate: datasource=github-releases depName=orhun/git-cliff
readonly GIT_CLIFF_VERSION="v2.14.2"
# Columns as install-common.sh describes them above ci_pinned_asset.
readonly GIT_CLIFF_PINS='
linux/amd64   git-cliff-{version}-x86_64-unknown-linux-gnu.tar.gz   24f397c733add5390fdceee3a2088588ab0d5f944ce00d34cb7029b888cf2db4  git-cliff-{version}/git-cliff
linux/arm64   git-cliff-{version}-aarch64-unknown-linux-gnu.tar.gz  69e208f6e4baef3a0f9b759d5f44223aa9336b86c691072a3d0c98d35a816e69  git-cliff-{version}/git-cliff
darwin/amd64  git-cliff-{version}-x86_64-apple-darwin.tar.gz        4e647d2deb152aca1e987f225cf42b080b991dd98f3bce4027ef95446d982ac3  git-cliff-{version}/git-cliff
darwin/arm64  git-cliff-{version}-aarch64-apple-darwin.tar.gz       a0be97e237d440d34c5e508ec21d070b2c85cbb8be48a46a56f9a4e8bd247f05  git-cliff-{version}/git-cliff
'

install_git_cliff() {
  ci_use_installed_pin git-cliff git-cliff "$GIT_CLIFF_VERSION" --version && return 0
  local base
  base="$(ci_release_base git-cliff "https://github.com/orhun/git-cliff/releases/download")" || return 1
  ci_install_pinned git-cliff "$GIT_CLIFF_VERSION" "${base}/v{version}/{asset}" "$GIT_CLIFF_PINS" || return 1
  ci_print_installed git-cliff "$(git-cliff --version 2>/dev/null | tr -d '\r')"
}
