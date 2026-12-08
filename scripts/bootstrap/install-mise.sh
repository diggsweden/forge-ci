#!/usr/bin/env bash
# SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
# SPDX-License-Identifier: CC0-1.0

# Install the pinned mise (dev tool version manager), unless that version is already on PATH.
#
# Usage: source this file, then call install_mise
#   source "$(dirname "$0")/../bootstrap/install-mise.sh"
#   install_mise

# shellcheck source=install-common.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/install-common.sh"

# renovate: datasource=github-releases depName=jdx/mise
readonly MISE_VERSION="v2026.11.14"
# Columns as install-common.sh describes them above ci_pinned_asset.
readonly MISE_PINS='
linux/amd64   mise-v{version}-linux-x64    6fa596291e9758106f761fea4f8e7fac6c3e7ff4714d5c0b9a76e16068db14f6  -
linux/arm64   mise-v{version}-linux-arm64  7bd3b2d5ffff077a7662ba186c09600e5b40c1eee9df0c264ed67642ce0a8698  -
darwin/amd64  mise-v{version}-macos-x64    7f38115f28c6cef9d344bc528670d1033d24a9385455013768e78ad6203d9791  -
darwin/arm64  mise-v{version}-macos-arm64  ad39dddb61236cc546ecbd0294aa3fc72a5ae7f1f8c7e6dc6fd4211f99eb3b79  -
'

install_mise() {
  ci_use_installed_pin mise mise "$MISE_VERSION" --version && return 0
  local base
  if [[ -n "${MISE_RELEASE_BASE_URL:-}" ]]; then
    base="$(ci_validate_https_base MISE_RELEASE_BASE_URL "$MISE_RELEASE_BASE_URL")" || return 1
  else
    base="$(ci_release_base mise "https://github.com/jdx/mise/releases/download")" || return 1
  fi
  ci_install_pinned mise "$MISE_VERSION" "${base}/v{version}/{asset}" "$MISE_PINS" || return 1
  ci_print_installed mise "$(mise --version 2>/dev/null | tr -d '\r')"
}
