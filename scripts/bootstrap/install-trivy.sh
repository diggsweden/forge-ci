#!/usr/bin/env bash
# SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
# SPDX-License-Identifier: CC0-1.0

# Install the pinned Trivy vulnerability scanner, unless that version is already on PATH.
#
# Usage: source this file, then call install_trivy
#   source "$(dirname "$0")/../bootstrap/install-trivy.sh"
#   install_trivy

# shellcheck source=install-common.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/install-common.sh"

# renovate: datasource=github-releases depName=aquasecurity/trivy
readonly TRIVY_VERSION="v0.76.1"
# Columns as install-common.sh describes them above ci_pinned_asset. The
# hashes are pinned here, from the release's checksums asset, rather than
# downloaded beside the archive.
readonly TRIVY_PINS='
linux/amd64   trivy_{version}_Linux-64bit.tar.gz  c7cbe3137fb8a48a17574bede3dd6beb16742d1e9772929940fc90082c39d9c0  trivy
linux/arm64   trivy_{version}_Linux-ARM64.tar.gz  e174dff2a6dba5e3ae41f8d0537a6324405bd08132497340304c6b20e0f16a1f  trivy
darwin/amd64  trivy_{version}_macOS-64bit.tar.gz  7aa762eacd582052d053b62dcf972a1ab058abe39a57ccae234ed8894945b6b7  trivy
darwin/arm64  trivy_{version}_macOS-ARM64.tar.gz  11a9b6cd2752011b54f01ea4bd0dbfa9f0c41dc6538d5a3f9d23955f471bf4e5  trivy
'

install_trivy() {
  ci_use_installed_pin trivy Trivy "$TRIVY_VERSION" --version && return 0
  local base
  base="$(ci_release_base trivy "https://github.com/aquasecurity/trivy/releases/download")" || return 1
  ci_install_pinned trivy "$TRIVY_VERSION" "${base}/v{version}/{asset}" "$TRIVY_PINS" || return 1
  ci_print_installed Trivy "$(trivy --version 2>/dev/null | head -1)"
}
