#!/usr/bin/env bash
# SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
# SPDX-License-Identifier: CC0-1.0

# Install the pinned cargo-cyclonedx, the Cargo Build SBOM generator.
#
# forge-ci's runtime image installs it with this helper; a Forgejo build job
# runs on the consumer's runner instead, so build-cargo brings it the same way
# release-images brings Trivy. A cargo-cyclonedx already on PATH (from the
# consumer's mise config, say) is used only when it is the pinned version.
# Upstream ships it only as .tar.xz; the verified forge-ci engine unpacks
# it, so the runner needs no xz.
#
# Usage: source .engine/bin/lib-forge-ci.sh and fetch the engine first, so
# run_forge_ci is defined; then source this file and call
# install_cargo_cyclonedx
#   source "$(dirname "$0")/../bootstrap/install-cargo-cyclonedx.sh"
#   install_cargo_cyclonedx

# shellcheck source=install-common.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/install-common.sh"

# renovate: datasource=github-releases depName=CycloneDX/cyclonedx-rust-cargo extractVersion=^cargo-cyclonedx-(?<version>.+)$
readonly CARGO_CYCLONEDX_VERSION="0.5.9"
# Columns as install-common.sh describes them above ci_pinned_asset. The
# hashes are pinned here, from the release's sha256.sum asset, rather than
# downloaded beside the archive. The engine drops the archive's top
# directory, so the binary sits at its root.
readonly CARGO_CYCLONEDX_PINS='
linux/amd64   cargo-cyclonedx-x86_64-unknown-linux-gnu.tar.xz   fb8dbee9f182173e062a64a387b21a0badc6fab8b2abf9294973f012972bf6d8  cargo-cyclonedx
linux/arm64   cargo-cyclonedx-aarch64-unknown-linux-gnu.tar.xz  7bf131ca5389b07a4f10c182bcf8a5ad339d64408b6f0d8f6834a0bd6120a06a  cargo-cyclonedx
darwin/amd64  cargo-cyclonedx-x86_64-apple-darwin.tar.xz        59d2a583fa632f8759456c1b531340331255b277386d23c598a3dbbc916fde63  cargo-cyclonedx
darwin/arm64  cargo-cyclonedx-aarch64-apple-darwin.tar.xz       4c53dfa21e70b65bf7f8d2592aadde3bcb02c1a40b6ec63b877e5ca65a29e180  cargo-cyclonedx
'

install_cargo_cyclonedx() {
  ci_use_installed_pin cargo-cyclonedx cargo-cyclonedx "$CARGO_CYCLONEDX_VERSION" cyclonedx --version && return 0
  local base
  base="$(ci_release_base cargo-cyclonedx "https://github.com/CycloneDX/cyclonedx-rust-cargo/releases/download")" || return 1
  ci_install_pinned cargo-cyclonedx "$CARGO_CYCLONEDX_VERSION" "${base}/cargo-cyclonedx-{version}/{asset}" "$CARGO_CYCLONEDX_PINS" || return 1
  ci_print_installed cargo-cyclonedx "$(cargo-cyclonedx cyclonedx --version 2>/dev/null | head -1)"
}
