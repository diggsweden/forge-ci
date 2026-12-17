#!/usr/bin/env bash
# SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
# SPDX-License-Identifier: CC0-1.0

# These jobs build in the setup shell, before a runner can apply step env.
# Read only the two literal assignments emitted by default Buildah setup.
forge_ci_setup_buildah() {
  local settings file line conf='' tmp=''
  settings=$(
    file=$(mktemp) || exit
    trap 'rm -f -- "$file"' EXIT
    trap 'exit 130' INT
    trap 'exit 143' TERM HUP
    "$@" --env-file "$file" >&2 || exit
    [[ -f "$file" && ! -L "$file" ]] || exit 1
    cat -- "$file"
  ) || return

  while IFS= read -r line; do
    case "$line" in
    CONTAINERS_STORAGE_CONF=/*)
      [[ -z "$conf" ]] || return 1
      conf=${line#*=}
      ;;
    TMPDIR=/*)
      [[ -z "$tmp" ]] || return 1
      tmp=${line#*=}
      ;;
    *)
      echo 'Unexpected Buildah setup assignment' >&2
      return 1
      ;;
    esac
  done <<<"$settings"
  if [[ ! -f "$conf" || -L "$conf" || ! -d "$tmp" || -L "$tmp" ]]; then
    echo 'Buildah setup did not provide a storage config and temp directory' >&2
    return 1
  fi
  export CONTAINERS_STORAGE_CONF="$conf" TMPDIR="$tmp"
}
