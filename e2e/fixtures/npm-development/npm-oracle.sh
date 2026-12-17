#!/usr/bin/env bash
# SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
# SPDX-License-Identifier: CC0-1.0
set -euo pipefail
consumer=$(mktemp -d)
trap 'rm -rf -- "$consumer"' EXIT
cd "$consumer"
export HOME="$consumer" npm_config_cache="$consumer/cache"
printf '{"private":true}\n' >package.json
npm install --offline --ignore-scripts --no-audit --no-fund "$1/fci-development-0.1.0.tgz"
actual=$(node_modules/.bin/fci-development)
if [[ "$actual" != snapshot-check ]]; then
  echo "unexpected installed source: $actual" >&2
  exit 1
fi
