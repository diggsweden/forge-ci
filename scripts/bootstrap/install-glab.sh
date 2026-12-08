#!/usr/bin/env bash
# SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
# SPDX-License-Identifier: CC0-1.0

# Install the pinned GitLab CLI (glab), unless that version is already on PATH.
#
# Usage: source this file, then call install_glab
#   source "$(dirname "$0")/../bootstrap/install-glab.sh"
#   install_glab

# shellcheck source=install-common.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/install-common.sh"

# renovate: datasource=gitlab-releases depName=gitlab-org/cli
readonly GLAB_VERSION="v1.124.0"
# Columns as install-common.sh describes them above ci_pinned_asset.
readonly GLAB_PINS='
linux/amd64   glab_{version}_linux_amd64.tar.gz   63df684842b0697e418649dd64374d37ac1da0fbcdcb422d6a5557222f8bb40f  bin/glab
linux/arm64   glab_{version}_linux_arm64.tar.gz   0716395a0efeb991fc844b33fe55310645afcbd9b9746e50c725e9d1cd1b8d16  bin/glab
darwin/amd64  glab_{version}_darwin_amd64.tar.gz  6adb7155566bedd6272d8f286e6c75b080d0050a349de4bed79661226d10d954  bin/glab
darwin/arm64  glab_{version}_darwin_arm64.tar.gz  04aad4d989d98cb030318e09359f02e0ba2637ede682ec0dee1f5974dedd44c1  bin/glab
'

install_glab() {
  ci_use_installed_pin glab glab "$GLAB_VERSION" --version && return 0
  local url="https://gitlab.com/gitlab-org/cli/-/releases/v{version}/downloads/{asset}" base=""
  if [[ -n "${FORGE_CI_TOOL_MIRROR_BASE_URL:-}" ]]; then
    base="$(ci_release_base glab "")" || return 1
    url="${base}/v{version}/{asset}"
  fi
  ci_install_pinned glab "$GLAB_VERSION" "$url" "$GLAB_PINS" || return 1
  ci_print_installed glab "$(glab --version 2>/dev/null | head -1 | tr -d '\r')"
}
