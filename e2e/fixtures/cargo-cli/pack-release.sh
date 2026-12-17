#!/usr/bin/env bash
# SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
# SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

set -euo pipefail
version=${RELEASE_TAG#v}
test "${version}" = 0.1.0
stem="e2e-cargo-cli_${version}_linux_amd64"
archive="${stem}.tar.gz"
sbom="${archive}.sbom.json"
built=dist/linux-amd64/e2e-cargo-cli-linux-amd64
test "$("${built}")" = "e2e-cargo-cli ${version}"
stage=$(mktemp -d)
trap 'rm -rf -- "${stage}"' EXIT
mkdir -p "${stage}/${stem}"
mv -- "${built}" "${stage}/${stem}/e2e-cargo-cli"
rmdir dist/linux-amd64
tar --format=ustar --sort=name --mtime='@946684800' --owner=0 --group=0 \
  --numeric-owner -C "${stage}" -cf - "${stem}" | gzip -n >"dist/${archive}"

# A fixed document tests SBOM delivery independently of generator installation.
printf '{"bomFormat":"CycloneDX","components":[],"metadata":{"component":{"name":"e2e-cargo-cli","type":"application","version":"%s"}},"specVersion":"1.5","version":1}\n' \
  "${version}" >"dist/${sbom}"
forge-ci release notes --changelog-file CHANGELOG.md \
  --tag "${RELEASE_TAG}" --target-file dist/release-notes.md
forge-ci release files declare --asset "dist/${archive}" \
  --sbom "dist/${sbom}" --project-name e2e-cargo-cli
