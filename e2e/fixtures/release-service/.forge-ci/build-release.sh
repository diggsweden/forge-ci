#!/usr/bin/env bash
# SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
# SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

set -euo pipefail

# GitLab gathers both trees before invoking the release files job.
if [[ "${FORGE_CI_BUILD_FAMILY:-}" == go ]]; then
  forge-ci build go run --artifact-name e2e-release-service --platforms linux/amd64 \
    --version "$RELEASE_TAG" --commit "$RELEASE_SHA"
  cp .forge-ci/go-build-sbom/e2e-release-service/bom.json dist/e2e-release-service.cdx.json
  mkdir -p image-context/dist
  cp -R dist/linux-amd64 image-context/dist/
else
  forge-ci release notes --source-file release-notes.md --target-file dist/release-notes.md --tag "$RELEASE_TAG" --release-sha "$RELEASE_SHA"
  forge-ci release files declare --tag "$RELEASE_TAG" --project-name "$CI_PROJECT_NAME" \
    --asset 'dist/linux-amd64/*' --sbom dist/e2e-release-service.cdx.json
fi
