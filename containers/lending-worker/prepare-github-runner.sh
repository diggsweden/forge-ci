#!/bin/sh
# SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
# SPDX-License-Identifier: CC0-1.0

set -eu

fail() {
    printf 'prepare-github-runner: %s\n' "$1" >&2
    exit 1
}

[ "$#" -eq 0 ] || fail 'takes no arguments'
[ "$(id -u):$(id -g)" = '1001:1001' ] || fail 'must run as 1001:1001'
state=/run/forge-ci-worker
mountpoint -q "$state" && [ ! -L "$state" ] && [ -w "$state" ] ||
    fail 'requires a writable disposable mount at /run/forge-ci-worker'

# GitHub Runner resolves _diag and its configuration relative to its
# executable. Write those to the disposable mount, not the image.
umask 077
work=$state/runner
mkdir -- "$work" || fail 'refusing to reuse existing runner state'
cp -R -- /home/runner/. "$work/"
# The immutable source directories have no write bits. Restore owner write
# access to the staged directories only; keep the program files read-only.
find "$work" -type d -exec chmod u+w {} +
printf '%s\n' "$work"
