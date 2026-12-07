#!/usr/bin/env bash

# SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
# SPDX-License-Identifier: CC0-1.0

# Runs the live-forge conformance tier through its Go launcher,
# test/live/cmd/liverun: preflight the lab contract and host tools, build
# the product, run the suite, keep a credential-redacted log. The launcher
# takes this process's place, so signals reach it, and removes the private
# directory it is built into when it ends. --help says the rest.
#
#   run-live-tests.sh full
#   run-live-tests.sh focused <go-test-run-filter>
#   run-live-tests.sh demo <forge> <name> [setting...]
#   run-live-tests.sh consumer <forge> <checkout> <event> [setting...]
set -euo pipefail
umask 077

repo_root=$(CDPATH='' cd -- "$(dirname -- "${BASH_SOURCE[0]}")/../.." && pwd -P)
state=$(mktemp -d "${TMPDIR:-/tmp}/forge-ci-live.XXXXXXXX")
# Until the launcher takes over the state, a failed or interrupted build
# leaves nothing behind.
trap 'rm -rf -- "$state"' EXIT
trap 'exit 130' INT
trap 'exit 143' TERM
(cd -- "$repo_root" && "${GO:-go}" build -buildvcs=false -o "$state/liverun" ./test/live/cmd/liverun)
trap - EXIT INT TERM
exec "$state/liverun" --repo="$repo_root" --state="$state" "$@"
