<!--
SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
SPDX-License-Identifier: CC0-1.0
-->

# Self-Build, Runtime Images & Self-Release Across Forges

The three forges share the Go CLI and runtime image roster. Their triggers
and release wiring differ. Files under `examples/` and `*.example.yml`
require explicit installation and configuration.

| Track | Purpose | GitHub | Forgejo | GitLab |
| --- | --- | --- | --- | --- |
| **1. Self-Build** (PR / MR gate) | Build `forge-ci`, prove `.engine/bin/*.sha256`, run unit/smoke/fuzz/`go vet`, plus optional `lint` and `blackbox` | `.github/workflows/self-pullrequest.yml` | `.forgejo/workflows/self-pullrequest.yml` | `.gitlab-ci.yml` (`self-build`, `self-lint`, `self-blackbox`) |
| **2. Runtime images** | Build and publish the selected platforms from `containers/runtime/images.json` | `.github/workflows/self-runtime-container.yml` | `.forgejo/workflows/runtime-images.yml` called from `examples/forgejo/self-runtime-images.yml` on the publication branch | `.gitlab/runtime-images.yml` called from `.gitlab/self-runtime-images.example.yml` |
| **3. Self-release** | Publish release files or catalog components | `.github/workflows/self-release.yml` | `examples/forgejo/self-release.yml` releases files only | `.gitlab-ci.yml` (`create-release`) publishes catalog components only |

## Build Once, Promote Many (`promote-release`)

GitHub's runtime workflow handles both the request and final tag. GitLab's
`.gitlab/self-release.example.yml` is a separate **promotion-only** caller
for protected final tags. It assumes signed images already exist for the
parent commit. Forgejo's branch publisher has no final-tag promotion job.

Use the same namespace and `--platforms` as the original build. For a final
tag on commit `B` with parent `A`, the signed promotion path in
`forge-ci container runtime-images promote-release`:

1. Checks both sides of renames and rejects any changed path other than `CHANGELOG.md`.
2. Resolves the exact digest of each runtime image's `:sha-*` tag.
3. Checks the selected platforms, verifies the Cosign signature and checks that signed SLSA provenance identifies the full source commit `A`.
4. Copies the verified digest to `:vX.Y.Z` and its semver aliases (`:vX.Y`, `:vX`) and verifies the served manifest bytes match.

## Shared Configuration Variables

| Variable | Meaning | GitHub | Forgejo | GitLab |
| --- | --- | --- | --- | --- |
| `FORGE_CI_SELF_BUILD_IMAGE` | Digest-pinned non-root Go image | Hosted runner | `vars.FORGE_CI_SELF_BUILD_IMAGE` | `$FORGE_CI_SELF_BUILD_IMAGE` |
| `FORGE_CI_LINT_IMAGE` | Digest-pinned non-root Nanolinter image | `mise` on hosted runner | `vars.FORGE_CI_LINT_IMAGE` | `$FORGE_CI_LINT_IMAGE` |
| `FORGE_CI_TESTSUITE_IMAGE` | Digest-pinned image with Buildah + mise (runs nested `blackbox/` module) | Hosted runner | `vars.FORGE_CI_TESTSUITE_IMAGE` | `$FORGE_CI_TESTSUITE_IMAGE` |
| `FORGE_CI_IMAGE_NAMESPACE` | Destination OCI namespace (`registry/owner`) | `vars.FORGE_CI_IMAGE_NAMESPACE` | `vars.FORGE_CI_IMAGE_NAMESPACE` | `$FORGE_CI_IMAGE_NAMESPACE` |
| `FORGE_CI_PUBLICATION_BRANCH` | Protected branch allowed to publish images | `vars.FORGE_CI_PUBLICATION_BRANCH` | `with.publication-branch` | `inputs.publication-branch` |
| `RELEASE_PLATFORMS` | Target OCI platforms (`linux/amd64,linux/arm64`) | `vars.RELEASE_PLATFORMS` | `vars.RELEASE_PLATFORMS` | `inputs.release-platforms` |

## Tag Conventions

- **GitHub & Forgejo:** release requests use `release-request/vX.Y.Z`, final release tags use `vX.Y.Z`.
- **GitLab:** runtime promotion uses `vX.Y.Z`. The independent CI/CD Catalog job in `.gitlab-ci.yml` (`create-release`) uses `X.Y.Z` without a `v` prefix.
