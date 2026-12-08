#!/usr/bin/env bash
# SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
# SPDX-License-Identifier: CC0-1.0

# Install the repository-pinned forgejo-runner.
#
# A lent machine runs it for one job: scripts/runner-lender/lend-forgejo-runner.sh
# registers the runner with the orchestrating forge and waits for that job.
#
# Linux takes Forgejo's release binary by its checksum. Forgejo publishes no
# macOS build, so a Mac builds the same release from its source: the pinned
# commit of the release tag, with a pinned Go, the flags of Forgejo's own
# release build and cgo off. That build is reproducible, so it must give the
# recorded checksum; `just check-forgejo-runner-darwin` cross-builds it on
# Linux and compares, the step to run when the version, the commit or the Go
# release below change.
#
# Usage: source this file, then call install_forgejo_runner
#   source "$(dirname "$0")/../bootstrap/install-forgejo-runner.sh"
#   install_forgejo_runner

# shellcheck source=install-common.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/install-common.sh"

# renovate: datasource=forgejo-releases depName=forgejo/runner registryUrl=https://code.forgejo.org
readonly FORGEJO_RUNNER_VERSION="v13.2.1"
readonly FORGEJO_RUNNER_SHA256_LINUX_AMD64="bb369fe1ecb50fdc983c0b1d993f19b0920df6e5864511892b3cdbf16d858b34"
readonly FORGEJO_RUNNER_SHA256_LINUX_ARM64="eeddb7902f79abe488972f4189fbe3ea02762ee827d1b406b469420bf0d62dd9"
# macOS: the release tag's commit, the Go that builds it, and the build's
# checksum.
readonly FORGEJO_RUNNER_COMMIT="c4a92ffa5e3a400ae7e9c40a2914e649eb338ad7"
readonly FORGEJO_RUNNER_GO_VERSION="1.27.4"
readonly FORGEJO_RUNNER_GO_SHA256_DARWIN_ARM64="91a44a2b8a716600ad94a4f143e156116620db8828086a6e3602291be9bd0bb4"
readonly FORGEJO_RUNNER_SHA256_DARWIN_ARM64="01292fb7b9bfd85185329c1b53bd3ef68d58eca44538041efba9495fcaaf4853"

resolve_forgejo_runner_asset() {
  local raw_os raw_arch os="" arch="" asset=""
  raw_os="${OS:-$(uname -s)}"
  raw_arch="${ARCH:-$(uname -m)}"
  os="$(ci_normalize_os "$raw_os")" || true
  arch="$(ci_normalize_arch "$raw_arch")" || true

  case "$os/$arch" in
  linux/amd64 | linux/arm64 | darwin/arm64) asset="forgejo-runner-${FORGEJO_RUNNER_VERSION#v}-${os}-${arch}" ;;
  esac

  if [[ -z "$asset" ]]; then
    printf 'ERROR: unsupported forgejo-runner platform: %s/%s\n' "$raw_os" "$raw_arch" >&2
    return 1
  fi

  printf '%s' "$asset"
}

resolve_forgejo_runner_sha256() {
  case "$1" in
  forgejo-runner-*-linux-amd64) printf '%s' "$FORGEJO_RUNNER_SHA256_LINUX_AMD64" ;;
  forgejo-runner-*-linux-arm64) printf '%s' "$FORGEJO_RUNNER_SHA256_LINUX_ARM64" ;;
  forgejo-runner-*-darwin-arm64) printf '%s' "$FORGEJO_RUNNER_SHA256_DARWIN_ARM64" ;;
  *)
    printf 'ERROR: no pinned SHA-256 for forgejo-runner asset %s\n' "$1" >&2
    return 1
    ;;
  esac
}

# build_forgejo_runner_darwin GO WORKDIR OUTPUT builds the pinned release for
# darwin/arm64 with the go binary GO, in WORKDIR, which it owns, and writes
# OUTPUT. It checks nothing: the caller compares the checksum.
build_forgejo_runner_darwin() {
  local go=$1 work=$2 output=$3 src
  src="${work}/src"
  git init --quiet "$src" || return 1
  GIT_TERMINAL_PROMPT=0 git -C "$src" -c protocol.version=2 fetch --quiet --no-tags --depth=1 \
    https://code.forgejo.org/forgejo/runner.git "refs/tags/${FORGEJO_RUNNER_VERSION}" || return 1
  git -C "$src" checkout --quiet --detach FETCH_HEAD || return 1
  if [[ "$(git -C "$src" rev-parse HEAD)" != "$FORGEJO_RUNNER_COMMIT" ]]; then
    printf 'ERROR: forgejo-runner tag %s is not the pinned commit %s\n' "$FORGEJO_RUNNER_VERSION" "$FORGEJO_RUNNER_COMMIT" >&2
    return 1
  fi
  # The flags of Forgejo's release build (its Makefile), with cgo off. The
  # module checksums in go.sum bind every dependency.
  (cd "$src" && env -i PATH=/usr/bin:/bin HOME="$work" \
    GOPATH="${work}/gopath" GOCACHE="${work}/gocache" GOMODCACHE="${work}/gomodcache" \
    GOTOOLCHAIN=local GOFLAGS=-mod=readonly GOPROXY=https://proxy.golang.org GOSUMDB=sum.golang.org \
    CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 \
    "$go" build -trimpath -buildvcs=false -tags 'netgo osusergo' \
    -ldflags "-s -w -X \"code.forgejo.org/forgejo/runner/v13/internal/pkg/ver.version=${FORGEJO_RUNNER_VERSION}\"" \
    -o "$output" .)
}

# install_forgejo_runner_from_source builds the pinned release on this Mac
# with the pinned Go, and installs it only with the recorded checksum.
install_forgejo_runner_from_source() {
  local install_dir=$1 sha256=$2 work go_archive status=0
  work="$(mktemp -d)"
  go_archive="go${FORGEJO_RUNNER_GO_VERSION}.darwin-arm64.tar.gz"
  printf 'Building forgejo-runner %s from source with Go %s...\n' "$FORGEJO_RUNNER_VERSION" "$FORGEJO_RUNNER_GO_VERSION"
  ci_download_verified "https://go.dev/dl/${go_archive}" "${work}/${go_archive}" "$FORGEJO_RUNNER_GO_SHA256_DARWIN_ARM64" &&
    tar -xzf "${work}/${go_archive}" -C "$work" &&
    build_forgejo_runner_darwin "${work}/go/bin/go" "$work" "${work}/forgejo-runner" &&
    ci_verify_sha256 "${work}/forgejo-runner" "$sha256" &&
    install -m 0755 "${work}/forgejo-runner" "${install_dir}/forgejo-runner" || status=1
  chmod -R u+w "$work" 2>/dev/null || true
  rm -rf "$work"
  ((status == 0)) || printf 'ERROR: could not build forgejo-runner %s with the recorded checksum\n' "$FORGEJO_RUNNER_VERSION" >&2
  return "$status"
}

install_forgejo_runner() {
  local install_dir asset sha256 url download

  install_dir="$(ci_install_dir forgejo-runner 0755)" || return 1

  asset="$(resolve_forgejo_runner_asset)" || return 1
  sha256="$(resolve_forgejo_runner_sha256 "$asset")" || return 1

  if [[ "$asset" == *-darwin-* ]]; then
    install_forgejo_runner_from_source "$install_dir" "$sha256" || return 1
    ci_prepend_path "$install_dir"
    ci_require_command forgejo-runner forgejo-runner || return 1
    ci_print_installed forgejo-runner "$FORGEJO_RUNNER_VERSION"
    return 0
  fi
  local base
  base="$(ci_release_base forgejo-runner "https://code.forgejo.org/forgejo/runner/releases/download")" || return 1
  url="${base}/${FORGEJO_RUNNER_VERSION}/${asset}"
  download="$(mktemp "$install_dir/.forgejo-runner-download.XXXXXXXX")"

  printf "Installing forgejo-runner (version: %s)...\n" "${FORGEJO_RUNNER_VERSION}"
  if ! ci_download_verified "$url" "$download" "$sha256"; then
    printf 'ERROR: Failed to download forgejo-runner from %s\n' "$url" >&2
    rm -f "$download"
    return 1
  fi

  # The lender runs the binary as another, unprivileged user: world-readable
  # and executable, like a packaged binary, and owned by whoever installs.
  install -m 0755 "$download" "$install_dir/forgejo-runner"
  rm -f "$download"

  # The checksum pins the exact release; no version probe is needed.
  ci_prepend_path "$install_dir"
  ci_require_command forgejo-runner forgejo-runner || return 1
  ci_print_installed forgejo-runner "$FORGEJO_RUNNER_VERSION"
}
