#!/usr/bin/env bash
# SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
# SPDX-License-Identifier: CC0-1.0
# Shared helpers (install directory, OS and architecture normalization,
# verified download, pinned release install), sourced by the other bootstrap
# installers; not run on its own.

# ci_install_dir creates and prints tool's install directory under the job's
# temporary directory: a real directory the job's user owns, with mode 0700
# unless a second argument names another. A symlink, another file or a
# directory another user owns is refused, so a fixed path under a shared /tmp
# cannot be planted.
ci_install_dir() {
  local tool="$1" mode="${2:-0700}" dir
  dir="${CI_TEMP_DIR:-${RUNNER_TEMP:-${TMPDIR:-/tmp}}}/${tool}-bin"
  mkdir -p "$dir" 2>/dev/null || true
  if [[ -L "$dir" || ! -d "$dir" || ! -O "$dir" ]]; then
    printf 'ERROR: %s install directory is not a real directory of this user: %s\n' "$tool" "$dir" >&2
    return 1
  fi
  chmod "$mode" "$dir" || return 1
  printf '%s' "$dir"
}

# Normalize the uname and Go spellings accepted by the bootstrap installers.
# Asset-specific names (macOS, x64, triples, and so on) stay in each installer.
ci_normalize_os() {
  case "$1" in
  Linux | linux) printf 'linux' ;;
  Darwin | darwin) printf 'darwin' ;;
  *) return 1 ;;
  esac
}

ci_normalize_arch() {
  case "$1" in
  x86_64 | amd64) printf 'amd64' ;;
  aarch64 | arm64) printf 'arm64' ;;
  armv6l | armv7l | arm) printf 'arm' ;;
  *) return 1 ;;
  esac
}

ci_verify_sha256() {
  local file="$1"
  local expected="$2"
  local actual

  if command -v sha256sum &>/dev/null; then
    actual="$(sha256sum "$file" | cut -d' ' -f1)"
  elif command -v shasum &>/dev/null; then
    actual="$(shasum -a 256 "$file" | cut -d' ' -f1)"
  else
    printf 'ERROR: neither sha256sum nor shasum is available\n' >&2
    rm -f "$file"
    return 1
  fi

  if [[ "$actual" != "$expected" ]]; then
    printf 'ERROR: SHA-256 mismatch for %s (expected %s, got %s)\n' "$file" "$expected" "$actual" >&2
    rm -f "$file"
    return 1
  fi
}

# curl owns Retry-After and exponential backoff. Every failed attempt is
# retried, not only the statuses curl calls transient: release CDNs answer
# with nonstandard codes (GitHub has sent 618), and each download is pinned
# and checksum-verified, so a retry cannot fetch anything different. The
# retry window bounds starting new attempts; each attempt is also bounded.
ci_download() {
  local url="$1" destination="$2"
  printf 'Downloading %s\n' "$url" >&2
  if ! curl --retry 5 --retry-all-errors --retry-max-time 600 --connect-timeout 30 --max-time 180 \
    --retry-connrefused --proto '=https' --proto-redir '=https' --tlsv1.2 \
    -sSfL "$url" -o "$destination"; then
    rm -f "$destination"
    printf 'ERROR: download failed: %s\n' "$url" >&2
    return 1
  fi
}

ci_download_verified() {
  local url="$1"
  local destination="$2"
  local sha256="$3"
  if [[ ! "$sha256" =~ ^[0-9a-f]{64}$ ]]; then
    printf 'ERROR: a pinned SHA-256 is required before downloading %s\n' "$url" >&2
    return 1
  fi

  ci_download "$url" "$destination" || return 1
  ci_verify_sha256 "$destination" "$sha256"
}

# ci_prepend_path puts dir first on PATH for this shell and, on GitHub and
# Forgejo ($GITHUB_PATH, $FORGEJO_PATH), for the job's later steps: a step's
# exported PATH ends with the step, so a tool installed in one step and run in
# the next (trivy before the image scan) was otherwise "not found". An install
# into a directory that goes away clears both variables for the call.
ci_prepend_path() {
  local dir="$1"
  export PATH="${dir}:$PATH"
  # Forgejo's own name first, as setup-forge-ci.sh reads it.
  local path_file=${FORGEJO_PATH:-${GITHUB_PATH:-}}
  if [[ -n "$path_file" ]]; then
    printf '%s\n' "$dir" >>"$path_file"
  fi
}

ci_require_command() {
  local cmd="$1"
  local label="$2"
  if ! command -v "$cmd" &>/dev/null; then
    printf 'ERROR: %s binary not found after install\n' "$label" >&2
    return 1
  fi
}

# ci_use_installed_pin succeeds when cmd on PATH already is the pinned
# version: its version output names the pin as a whole version, with or
# without a leading v. Anything else, an unreadable version or a mise shim
# with nothing behind it included, is left for the pinned, checksum-verified
# download to replace, because the jobs' results depend on the exact version.
#   ci_use_installed_pin trivy Trivy "$TRIVY_VERSION" --version && return 0
ci_use_installed_pin() {
  local cmd="$1" label="$2" pin="$3" version reported
  shift 3
  command -v "$cmd" &>/dev/null || return 1

  version="${pin#v}"
  reported="$("$cmd" "$@" 2>/dev/null | tr -d '\r')" || true
  if grep -Eq "(^|[^0-9A-Za-z.])v?${version//./\\.}([^0-9A-Za-z.+-]|\$)" <<<"$reported"; then
    printf '%s already installed: %s\n\n' "$label" "$(head -1 <<<"$reported")"
    return 0
  fi
  printf '%s on PATH is not the pinned %s (it reports: %s); installing the pinned one\n' \
    "$label" "$pin" "$(head -1 <<<"${reported:-nothing}")"
  return 1
}

ci_print_installed() {
  local label="$1"
  local version="$2"
  printf '%s installed successfully: %s\n\n' "$label" "$version"
}

# Pinned release tables. Each install-<tool>.sh holds <TOOL>_VERSION, the pin
# Renovate bumps, and <TOOL>_PINS, one row per supported platform:
#
#   <os>/<arch>  <release asset>  <SHA-256 of the asset>  <binary in it>
#
# os/arch are ci_normalize_os/ci_normalize_arch spellings. The binary column
# is the path of the executable inside the archive, or - when the asset is
# the bare executable. {version} in the asset and binary columns, and in the
# download URL, stands for the version without its leading v, so a version
# bump edits the version and the checksum column and nothing else. A .tar.gz
# or .zip is unpacked whole; a .tar.xz is unpacked by the verified engine
# (run_forge_ci, from .engine/bin/lib-forge-ci.sh), which drops the archive's
# top directory.

# ci_pinned_asset prints this machine's row of a pins table as
# "<asset> <sha256> <binary>", {version} filled in; OS and ARCH override
# uname. A platform without a row, or a row without a well-formed SHA-256
# and binary, is refused.
#   ci_pinned_asset tool "$TOOL_VERSION" "$TOOL_PINS"
ci_pinned_asset() {
  local tool="$1" version="${2#v}" pins="$3" raw_os raw_arch platform key asset sha256 binary
  raw_os="${OS:-$(uname -s)}"
  raw_arch="${ARCH:-$(uname -m)}"
  platform="$(ci_normalize_os "$raw_os")/$(ci_normalize_arch "$raw_arch")" || true

  while read -r key asset sha256 binary; do
    [[ "$key" == "$platform" ]] || continue
    asset="${asset//'{version}'/"$version"}"
    binary="${binary//'{version}'/"$version"}"
    if [[ ! "$sha256" =~ ^[0-9a-f]{64}$ || -z "$binary" ]]; then
      printf 'ERROR: no pinned SHA-256 and binary for %s asset %s\n' "$tool" "$asset" >&2
      return 1
    fi
    printf '%s %s %s' "$asset" "$sha256" "$binary"
    return 0
  done <<<"$pins"

  printf 'ERROR: unsupported %s platform: %s/%s\n' "$tool" "$raw_os" "$raw_arch" >&2
  return 1
}

# ci_validate_https_base checks that a mirror base URL is plain HTTPS without
# credentials, query, fragment, whitespace, or control characters, strips a
# trailing slash, and prints it. On refusal it names only the variable.
ci_validate_https_base() {
  local var_name="$1" raw="$2" base=""
  base="${raw%/}"
  if [[ ! "$base" =~ ^https://[A-Za-z0-9._:-]+(/.*)?$ ]] || [[ "$base" == *@* || "$base" == *\?* || "$base" == *#* || "$base" =~ [[:space:][:cntrl:]] ]]; then
    printf 'ERROR: %s must be an HTTPS base URL without credentials, query, fragment, or whitespace\n' "$var_name" >&2
    return 1
  fi
  printf '%s' "$base"
}

# ci_release_base prints "<FORGE_CI_TOOL_MIRROR_BASE_URL>/<tool>" when the
# site-wide tool mirror is set, or DEFAULT when unset.
#   ci_release_base syft "https://github.com/anchore/syft/releases/download"
ci_release_base() {
  local tool="$1" default_base="$2" mirror=""
  if [[ -z "${FORGE_CI_TOOL_MIRROR_BASE_URL:-}" ]]; then
    printf '%s' "${default_base%/}"
    return 0
  fi
  mirror="$(ci_validate_https_base FORGE_CI_TOOL_MIRROR_BASE_URL "$FORGE_CI_TOOL_MIRROR_BASE_URL")" || return 1
  printf '%s/%s' "$mirror" "$tool"
}

# ci_install_pinned downloads this machine's pinned asset of tool, verifies it
# against its pin before anything else, and installs its binary as
# <install dir>/<tool>, first on PATH. url is the download URL with {version}
# and {asset} to fill in. A failure at any step leaves nothing behind.
#   ci_install_pinned tool "$TOOL_VERSION" "https://.../v{version}/{asset}" "$TOOL_PINS"
ci_install_pinned() {
  local tool="$1" version="$2" url="$3" pins="$4" row asset sha256 binary install_dir download unpacked
  row="$(ci_pinned_asset "$tool" "$version" "$pins")" || return 1
  read -r asset sha256 binary <<<"$row"
  install_dir="$(ci_install_dir "$tool")" || return 1
  url="${url//'{version}'/"${version#v}"}"
  url="${url//'{asset}'/"$asset"}"
  download="$install_dir/.download.$asset"
  unpacked="$install_dir/.unpacked"

  printf 'Installing %s (version: %s)...\n' "$tool" "$version"
  rm -rf "$unpacked"
  if ! ci_download_verified "$url" "$download" "$sha256" ||
    ! ci_unpack_binary "$download" "$asset" "$binary" "$unpacked" "$install_dir/$tool"; then
    rm -rf "$download" "$unpacked" "${install_dir:?}/$tool"
    printf 'ERROR: Failed to install %s %s from %s\n' "$tool" "$version" "$url" >&2
    return 1
  fi
  rm -rf "$download" "$unpacked"

  ci_prepend_path "$install_dir"
  ci_require_command "$tool" "$tool"
}

# ci_unpack_binary installs the verified download's binary (see the pins
# table above) as target, mode 0755.
ci_unpack_binary() {
  local download="$1" asset="$2" binary="$3" unpacked="$4" target="$5"
  if [[ "$binary" == - ]]; then
    install -m 0755 "$download" "$target"
    return
  fi

  case "$asset" in
  *.tar.gz) mkdir "$unpacked" && tar -xzf "$download" -C "$unpacked" ;;
  *.zip) mkdir "$unpacked" && unzip -q "$download" -d "$unpacked" ;;
  *.tar.xz) run_forge_ci platform extract-archive --archive "$download" --output-dir "$unpacked" ;;
  *)
    printf 'ERROR: %s is neither a .tar.gz, .zip nor .tar.xz\n' "$asset" >&2
    false
    ;;
  esac || return 1

  if [[ -L "$unpacked/$binary" || ! -f "$unpacked/$binary" ]]; then
    printf 'ERROR: %s holds no file %s\n' "$asset" "$binary" >&2
    return 1
  fi
  mv "$unpacked/$binary" "$target" && chmod 0755 "$target"
}
