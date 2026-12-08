#!/usr/bin/env bash
# SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
# SPDX-License-Identifier: CC0-1.0

# Install the pinned Mike Farah yq, unless that version is already on PATH.
#
# Usage: source this file, then call install_yq
#   source "$(dirname "$0")/../bootstrap/install-yq.sh"
#   install_yq

# shellcheck source=install-common.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/install-common.sh"

# renovate: datasource=github-releases depName=mikefarah/yq
readonly YQ_VERSION="v4.54.1"
# Columns as install-common.sh describes them above ci_pinned_asset.
readonly YQ_PINS='
linux/amd64   yq_linux_amd64   8e34fc298390875de416e6a4afcb8cabeceb25d9aa8506c1a2f9353cf702ea5f  -
linux/arm64   yq_linux_arm64   189088da0c6429ec5178dfaab1a114805f6cab0b61b165ab236efedf1d57a71b  -
linux/arm     yq_linux_arm     a5d45c07b75fab772193c4a79f4df9f5c8ed33836fa0f36dcc947f9495439b00  -
darwin/amd64  yq_darwin_amd64  3a812fce205a4d67014fb71b7fa297092210e580df3d8f52dddc2cf3a599c22b  -
darwin/arm64  yq_darwin_arm64  fee511a181bd8b3e6b7da98842b41973bfac8cd3bcd341ed29a584620b5b2844  -
'

install_yq() {
  ci_use_installed_pin yq yq "$YQ_VERSION" --version && return 0
  local base
  base="$(ci_release_base yq "https://github.com/mikefarah/yq/releases/download")" || return 1
  ci_install_pinned yq "$YQ_VERSION" "${base}/v{version}/{asset}" "$YQ_PINS" || return 1
  ci_print_installed yq "$(yq --version 2>/dev/null | tr -d '\r')"
}
