#!/usr/bin/env bash
# SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
# SPDX-License-Identifier: CC0-1.0

# Install the pinned jq, unless that version is already on PATH. The version
# and Linux digests are the signer image's (containers/signer/Containerfile);
# move them together.
#
# Usage: source this file, then call install_jq
#   source "$(dirname "$0")/../bootstrap/install-jq.sh"
#   install_jq

# shellcheck source=install-common.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/install-common.sh"

# renovate: datasource=github-releases depName=jqlang/jq extractVersion=^jq-(?<version>.+)$
readonly JQ_VERSION="1.8.2"
# Columns as install-common.sh describes them above ci_pinned_asset.
readonly JQ_PINS='
linux/amd64   jq-linux-amd64  b1c22172dd303f3be49e935aa56aa48a8b7a46e0bc838b4997d3bb451495870f  -
linux/arm64   jq-linux-arm64  8b85c817833814ddca00a144c33705546355afccf0cf39b188f3cdb48b852309  -
darwin/amd64  jq-macos-amd64  e94b266e3c26690550006abe63152b782280f4e14374accdf04cbde844f00bc0  -
darwin/arm64  jq-macos-arm64  2d75340ba57a4b4b4c8708a21c2dc8e958a48aaa8bba13b27f77f6e4c0eca07e  -
'

install_jq() {
  ci_use_installed_pin jq jq "$JQ_VERSION" --version && return 0
  local base
  base="$(ci_release_base jq "https://github.com/jqlang/jq/releases/download")" || return 1
  ci_install_pinned jq "$JQ_VERSION" "${base}/jq-{version}/{asset}" "$JQ_PINS" || return 1
  ci_print_installed jq "$(jq --version 2>/dev/null | tr -d '\r')"
}
