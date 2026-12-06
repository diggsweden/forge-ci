#!/usr/bin/env bash
# SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
#
# SPDX-License-Identifier: CC0-1.0
#
# Cross-build the pinned forgejo-runner for darwin/arm64 the way a lent Mac
# builds it (install-forgejo-runner.sh), and compare the result with the
# recorded checksum. Run after changing the version, the commit or the Go
# release there; on a mismatch, it prints the checksum the build gives, to
# record once the build is the one intended. Needs network, git and the Go
# release the script pins on PATH.
#
# Usage: bash scripts/bootstrap/check-forgejo-runner-darwin.sh

set -euo pipefail

script_dir=$(CDPATH='' cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
# shellcheck source=install-forgejo-runner.sh
source "${script_dir}/install-forgejo-runner.sh"

go_bin=$(command -v go) || {
  printf 'ERROR: go is not on PATH\n' >&2
  exit 1
}
if [[ "$("$go_bin" env GOVERSION)" != "go${FORGEJO_RUNNER_GO_VERSION}" ]]; then
  printf 'ERROR: the build needs Go %s, not %s: run it under mise exec go@%s -- …\n' \
    "$FORGEJO_RUNNER_GO_VERSION" "$("$go_bin" env GOVERSION)" "$FORGEJO_RUNNER_GO_VERSION" >&2
  exit 1
fi

work=$(mktemp -d)
trap 'chmod -R u+w "$work" 2>/dev/null || true; rm -rf "$work"' EXIT

build_forgejo_runner_darwin "$go_bin" "$work" "${work}/forgejo-runner"
if ci_verify_sha256 "${work}/forgejo-runner" "$FORGEJO_RUNNER_SHA256_DARWIN_ARM64"; then
  printf 'forgejo-runner %s for darwin/arm64 builds to the recorded %s\n' "$FORGEJO_RUNNER_VERSION" "$FORGEJO_RUNNER_SHA256_DARWIN_ARM64"
else
  exit 1
fi
