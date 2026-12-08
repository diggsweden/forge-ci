#!/usr/bin/env bash
# SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
# SPDX-License-Identifier: CC0-1.0

# Install the pinned cyclonedx-gomod, the Go Build SBOM generator.
#
# forge-ci's runtime image installs it with this helper; a Forgejo build job
# runs on the consumer's runner instead, so build-go brings it the same way
# release-images brings Trivy. A cyclonedx-gomod already on PATH (from the consumer's mise
# config, say) is used only when it is the pinned version.
#
# Usage: source this file, then call install_cyclonedx_gomod
#   source "$(dirname "$0")/../bootstrap/install-cyclonedx-gomod.sh"
#   install_cyclonedx_gomod

# shellcheck source=install-common.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/install-common.sh"

# renovate: datasource=github-releases depName=CycloneDX/cyclonedx-gomod
readonly CYCLONEDX_GOMOD_VERSION="v1.12.0"
# Columns as install-common.sh describes them above ci_pinned_asset. The
# hashes are pinned here, from the release's checksums asset, rather than
# downloaded beside the archive.
readonly CYCLONEDX_GOMOD_PINS='
linux/amd64   cyclonedx-gomod_{version}_linux_amd64.tar.gz   004b9f5cc595b797fb5423e2ae4c97bcf0f18c712ed2faee1640b09e5efd6d15  cyclonedx-gomod
linux/arm64   cyclonedx-gomod_{version}_linux_arm64.tar.gz   b6dd6424755e61c0f7fcd36074fbb78798a33c52f1bd35dd177ba62eccadf404  cyclonedx-gomod
darwin/amd64  cyclonedx-gomod_{version}_darwin_amd64.tar.gz  94ab2d999341e4bc8d26767bffda2823ac4507c2f17c01af6d3738f5341b9e85  cyclonedx-gomod
darwin/arm64  cyclonedx-gomod_{version}_darwin_arm64.tar.gz  43dcd58b7a7ef9d84a2d21df9c6eeeb907d5b4ee2b1fe6c1330e5bc9b478281e  cyclonedx-gomod
'

install_cyclonedx_gomod() {
  ci_use_installed_pin cyclonedx-gomod cyclonedx-gomod "$CYCLONEDX_GOMOD_VERSION" version && return 0
  local base
  base="$(ci_release_base cyclonedx-gomod "https://github.com/CycloneDX/cyclonedx-gomod/releases/download")" || return 1
  ci_install_pinned cyclonedx-gomod "$CYCLONEDX_GOMOD_VERSION" "${base}/v{version}/{asset}" "$CYCLONEDX_GOMOD_PINS" || return 1
  ci_print_installed cyclonedx-gomod "$(cyclonedx-gomod version 2>/dev/null | head -1)"
}
