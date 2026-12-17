#!/usr/bin/env bash
# SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
# SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

set -euo pipefail

# GitLab runs the family build and the declaration in separate jobs. The
# Forgejo npm caller runs both here; its other families use native actions.
family=${1:-${FORGE_CI_BUILD_FAMILY:-}}
mkdir -p dist/bin
case "$family" in
go)
  go test ./...
  go build -o dist/bin/e2e-go-cli .
  forge-ci sbom build --project-type go --artifact-name e2e-go-cli
  cp .forge-ci/go-build-sbom/e2e-go-cli/bom.json dist/build.cdx.json
  ;;
java)
  mvn -B package org.cyclonedx:cyclonedx-maven-plugin:2.9.1:makeBom
  cp target/*.jar dist/bin/
  cp target/bom.json dist/build.cdx.json
  ;;
rust)
  cargo test --locked --offline
  cargo build --locked --offline --release
  cp target/release/e2e-cargo-cli dist/bin/
  forge-ci sbom build --project-type cargo --artifact-name e2e-cargo-cli
  cp bom.json dist/build.cdx.json
  ;;
node)
  # Restricted runners can inherit an unwritable home. Keep npm's cache
  # outside the package tree so it cannot enter the release tarball.
  npm_config_cache=$(mktemp -d)
  export npm_config_cache
  trap 'rm -rf -- "$npm_config_cache"' EXIT
  npm test
  npm pack --pack-destination dist/bin
  npm sbom --sbom-format=cyclonedx >dist/build.cdx.json
  ;;
'') ;;
*)
  echo "Unexpected release family: $family" >&2
  exit 1
  ;;
esac
if [[ -n "${FORGE_CI_BUILD_FAMILY:-}" ]]; then
  exit 0
fi

notes=(--source-file release-notes.md)
if [[ -f Cargo.toml ]]; then
  notes=(--changelog-file CHANGELOG.md)
fi
forge-ci release notes "${notes[@]}" --target-file dist/release-notes.md \
  --tag "$RELEASE_TAG" --release-sha "$RELEASE_SHA"
forge-ci release files declare --tag "$RELEASE_TAG" \
  --repository "${CI_PROJECT_PATH:-${FORGEJO_REPOSITORY:?}}" \
  --asset 'dist/bin/*' --sbom dist/build.cdx.json
