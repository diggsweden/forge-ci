#!/usr/bin/env bash
# SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
# SPDX-License-Identifier: CC0-1.0

# Install the pinned publiccode-parser-go CLI, unless that version is already on PATH.
#
# Usage: source this file, then call install_publiccode_parser
#   source "$(dirname "$0")/../bootstrap/install-publiccode-parser.sh"
#   install_publiccode_parser

# shellcheck source=install-common.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/install-common.sh"

# renovate: datasource=github-releases depName=italia/publiccode-parser-go
readonly PUBLICCODE_PARSER_VERSION="v5.4.3"
# Columns as install-common.sh describes them above ci_pinned_asset.
readonly PUBLICCODE_PARSER_PINS='
linux/amd64   publiccode-parser-go_Linux_x86_64.tar.gz   211847305611417ac0b76af5169086232ea6c75ff6ae686227b6972a41599dd7  publiccode-parser
linux/arm64   publiccode-parser-go_Linux_arm64.tar.gz    33363da55ddf38457f6f9081cc8f3b833e833eb3a401d6c9c3feb8e5f2dc3fd7  publiccode-parser
darwin/amd64  publiccode-parser-go_Darwin_x86_64.tar.gz  38d6bb4be977a1b0ea723e1c4decece852d3c143d15ba98620956e8617354d1f  publiccode-parser
darwin/arm64  publiccode-parser-go_Darwin_arm64.tar.gz   61b3754455bfa5c04fe766d549e8b1d01fe804f7d914c93ee19e3ea28e6a46ae  publiccode-parser
'

install_publiccode_parser() {
  ci_use_installed_pin publiccode-parser publiccode-parser "$PUBLICCODE_PARSER_VERSION" --version && return 0
  local base
  base="$(ci_release_base publiccode-parser "https://github.com/italia/publiccode-parser-go/releases/download")" || return 1
  ci_install_pinned publiccode-parser "$PUBLICCODE_PARSER_VERSION" "${base}/v{version}/{asset}" "$PUBLICCODE_PARSER_PINS" || return 1
  ci_print_installed publiccode-parser "$(publiccode-parser --version 2>/dev/null | head -1 | tr -d '\r')"
}
