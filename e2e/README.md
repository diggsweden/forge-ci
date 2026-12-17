<!-- SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government -->
<!-- SPDX-License-Identifier: CC0-1.0 -->

# End-to-end tests

Use this module when a real system must supply the evidence. Start with
[`TestArtifact_NativeHandoff`](tests/live/artifact_test.go): two jobs share
no workspace, so the second can only get the files through the forge.
Scenarios live in `tests/live/`, sample projects in `fixtures/` and shared
provider operations in `internal/live/`.

Browse `tests/live/` by behavior. For example, `packages_*` groups fresh
consumer tests by ecosystem, and `snapshot_files_test.go` puts both forges'
file scenarios beside the checks on downloaded binaries. For a flow across
several boundaries, start with
[`TestConsumer_ReviewedReleaseRequest`](tests/live/consumer_reviewed_request_test.go).
The tests share one Go package so a run can use one lab session and one
scratch layer per provider.

## Design Principles

Follow the [live test architecture rules](../docs/testing.md)
when writing or reviewing scenarios.

- **No `forge-ci/internal/*` imports.** Exercise the CLI, pinned workflows,
  templates, OCI images, Git pushes, tags and releases as a consumer would.
  Verify signatures and attestations independently.
- **Contract-bound targets.** `codefloe.com/itiquette/forge-lab-contract`
  handles target discovery, locking, CA trust, host allowlisting and
  isolation of the `fci-` scratch namespace.
- **Live boundaries.** Scenarios require a real forge, runner, signing
  service or registry. Offline tests here check the harness and fixtures.
  Product unit tests and guards live in the root module; offline CLI
  scenarios live in `blackbox/`.

## Start offline

From the repository root:

```bash
export FORGE_CI_TEST_BINARY="$(mktemp -d)/forge-ci"
bash scripts/ci/engine-binary.sh build-checked amd64 "$FORGE_CI_TEST_BINARY"
cd e2e
just test
just check-live-build
```

This example builds the checked Linux amd64 candidate. On other platforms
provide an absolute path to your native CLI. Without `FORGE_CI_TEST_BINARY`,
the offline fixture checks that invoke the CLI can skip.

## Run one live scenario

Choose a case in the [scenario map](../docs/testing-matrices.md) and follow
the [live run guide](../docs/live-runs.md) for a disposable account, clean
source and pinned images. From `e2e/`, with those prerequisites in place:

```bash
export LAB_ENDPOINTS=forgejo
export FORGE_CI_TEST_SOURCE="$(git rev-parse --show-toplevel)"
just live-preflight
evidence="${XDG_STATE_HOME:-$HOME/.local/state}/forge-ci/evidence"
mkdir -p -m 700 "$evidence" &&
FORGE_CI_E2E_EVIDENCE_DIR="$evidence" \
FORGE_CI_E2E_REQUIRED_TESTS=TestPR_QualityGate/forgejo just live '^TestPR_QualityGate$'
```

Preflight checks the authenticated account and credential lifetime for at
least the 45-minute lane, five minutes of cleanup and the contract margin.
The [extended plans](../docs/live-runs.md#running-it) allow 65 minutes of
work for consecutive GitLab base releases, 95 for `TestSelf_RuntimeImages`
on either forge and 125 for `TestGitLab_RuntimeRelease` on GitLab. Set the
same single endpoint and exact required leaf for preflight and execution
so admission checks the full credential lifetime. Use the guide's exact
`just live` selector for that leaf. The live command repeats
admission before writes. After cleanup the suite inventories its exact run
prefix; an unreadable or nonempty inventory fails the package. Check the
named case in `verdict.json`. After an interruption, see [Evidence and cleanup](../docs/live-runs.md)
before using `live-clean`: it removes the entire selected `fci-` namespace.

## Configuration

| Environment Variable | Purpose |
|---|---|
| `LAB_TARGETS_FILE` | Override default `forgeci.json` contract path (`$XDG_STATE_HOME/forge-lab/targets/forgeci.json`) |
| `LAB_ENDPOINTS` | Optional comma-separated lab endpoints to target (e.g. `forgejo`, `gitlab`) |
| `FORGE_CI_E2E_ENGINE_REF` | Published GitHub layer. Shared blobs require a full SHA; the SARIF PR defaults to the checkout's `HEAD` or `main`. Forge Lab publishes the checkout's `HEAD`. |
| `FORGE_CI_TEST_SOURCE` | Clean checkout for the scratch layer. The root `just test-e2e` supplies this path. |
| `FORGE_CI_TEST_BINARY` | Absolute local CLI path for offline runner, handoff and ledger probes |
| `FORGE_CI_E2E_EVIDENCE_DIR` | Existing writable absolute directory on private persistent storage outside the checkout. Each planned invocation automatically pairs human-readable test output (`run.log`) with `verdict.json` in a fresh private `lane-*` directory. A missing, empty or failed log prevents acceptance. |
| `FORGE_CI_E2E_REQUIRED_TESTS` | Space-separated exact terminal test names. Set both evidence variables for acceptance, or neither for exploration. |
| `FORGE_CI_E2E_GITHUB_CONTEXT` | Optional path to a `githubcontext` v4 JSON file for public GitHub E2E scenarios |

## What the checks prove

`just test` runs the race-tested harness and offline checks of the rendered
Forgejo workflow and GitLab policy against the selected checkout's `HEAD`.
`just check-live-build` only compiles. Neither command contacts the lab.
`just live` and the root `just test-e2e` run Forge Lab only. Hosted tests
require both `live` and `hosted` build tags, even when a GitHub context is set.
The live recipe fails if no scenario passes; preflight and cleanup have their
own recipes. A mixed result still requires checking the skipped endpoint names.
Preflight checks API access; it does not check release provisioning. Run one
provider and scenario at a time and inspect the named subtest, including skips.
The cleanup recipe resets the entire selected scratch namespace and is opt-in.

After failure or interruption, the harness waits for stable terminal runs
and jobs before removing registered packages and then the repository.
`terminal inventory unconfirmed` means both were retained for recovery.
Wait for the verdict, confirm the account, publishers and selected endpoints
are idle, and match the repository name and ID in the log against the forge.

**Check owner packages before resetting the repository.** The run-prefix
preview cannot find Maven coordinates, Gradle libraries in the Maven registry,
or scoped npm names such as `@OWNER/fci-module-ID`. The final read-only audit
checks the registered versions separately. A `package leftover` with
`confirmed=false` means the lookup failed, not that the version is absent.
Use the failed lane's `package scope` records even if the audit was interrupted.
Match the exact owner, type, name and version to the publication and repository
ID. Have the Forge Lab operator remove only confirmed trial versions and
verify each is absent. Never sweep a group, npm scope or name prefix. If
ownership or terminal state is unclear, retain the coordinates and stop.

For run-prefixed resources use the same contract, account and
endpoint and the **failed run's** full scratch prefix (including the trailing
hyphen, not the preflight prefix). For example:

```sh
LAB_TARGETS_FILE=/absolute/path/to/targets.json \
  forge-labctl targets reset-namespace --account ACCOUNT --endpoint forgejo \
  --namespace fci- --run fci-abcdefgh- --dry-run
```

Review the listed resources. If ownership or idle state is uncertain, stop
and ask the Forge Lab operator to reconcile it. Otherwise repeat without
`--dry-run`, keeping `--run`, then repeat the dry run to confirm it is empty.

All names below have the `FORGE_CI_E2E_` prefix. Use disposable lab resources.

- **PR and component checks:** `GO_IMAGE` can select a pinned local image
  with Go, Git, Bash, curl, coreutils and lab CA trust.
  Forgejo checks the dependent checkout job, open PR and unchanged branches.
  `TestForgejoLayer_PrepareReleaseStopsOnAMissingSecret` requires `GO_IMAGE`
  as a valid pin and supplies only inert values. Both scenarios compare the
  whole account's package inventory and require no tags, releases, keys,
  repository secrets or run artifacts. Run them with exclusive account use.
  `TestForgejoLayer_QualityPolicy` needs a Go image without Nanolinter.
  The build cases run the pinned release isolation action independently
  of the quality gate. Both PR suites pair public SHA-1 and private SHA-256
  consumers. Select a single case with a path such as
  `^TestForgejoLayer_QualityPolicy$/forgejo/private-sha256/clean$`.
  `TestForgejoLayer_LintFinding` needs `NANOLINTER_IMAGE` with those Go
  tools plus Nanolinter. It requires exactly one native lint report artifact
  in each mode, including when enforcement blocks the dependent job.

- **Native artifact and summary jobs:** `HANDOFF_IMAGE` overrides the
  default Go image with a digest-pinned image providing Bash, curl, grep,
  GNU coreutils and lab CA trust. No compiler is needed in these jobs.
  `TestForgejoArtifact_RerunAfterInterruption` needs Forgejo 17 or later.
  It cancels the run while a hold job blocks the consumer, then reruns
  only the hold and its dependant. The test compares the consumer's four
  file hashes with the original archive fetched before cancellation.
  Forgejo 17 marks run artifacts for deletion on rerun, so successful
  transfer does not imply continued availability through the listing API.

- **Local runner lending:** `TestRunnerLending_Registration` needs only a
  Forgejo account allowed to manage runners in its own scratch repositories.
  `TestRunnerLending_LocalLifecycle` also needs rootless local Podman with
  `data.forgejo.org/forgejo/runner:13.2.1@sha256:568cea8c15ddc01fc8f330124892f572af7db37fa28344a2c1914405793bf61d`
  cached for the host platform. It never pulls. The disposable container uses
  host networking and runs only the test's fixed workflow as UID/GID 1000.
  Run one case at a time; the idle case waits two minutes before interruption.

- **Signed changelog:** `SIGNER_IMAGE` can override the default version
  job image. It needs Git, OpenSSH client tools, Bash, curl, `cmp`, `tee`
  and lab CA trust. Include `libnss_wrapper` for pools assigning a UID
  without a passwd entry. The host checks the remote refs after preview,
  then triggers release, checks both Git signatures with the expected key and
  repeats verification with an unrelated key for the same principal.
  Two fresh checkouts then attempt the same version: changed content must
  be refused and identical content must be a no-op. The host compares
  every remote branch and tag object after each attempt.

- **Candidate self-build:** `TestForgeCI_SelfBuild/forgejo` and
  `TestForgeCI_SelfBuild/gitlab` require a clean `FORGE_CI_TEST_SOURCE` and
  a non-root, digest-pinned `SELF_BUILD_IMAGE` with the
  [native Go gate's tools](../docs/testing.md). Forgejo bootstraps Go and
  mise; GitLab needs both in the image. Include `libnss_wrapper` for unlisted
  job UIDs. Check GitLab's image as its default user and as the pool's UID
  and group. For example, on a pool assigning an unlisted UID in group 0:

  ```sh
  podman run --rm --network=none --passwd=false --user 12345:0 \
    "$FORGE_CI_E2E_SELF_BUILD_IMAGE" bash -ec '
      mktemp -d "$HOME/check.XXXXXXXX"
      go version
      mise --version
      printf "package main\nfunc main(){}\n" >/tmp/hello.go
      go run -race /tmp/hello.go'
  ```

  `--passwd=false` prevents Podman from adding a passwd entry. If the UID
  cannot write its home, follow the group ownership and permissions in
  [the runtime image](../containers/runtime/Containerfile).
  Allow 40 minutes for either native Go job and 43 minutes for observation.
  The GitLab Kubernetes trial requests and limits CPU to two cores to
  match the gate's Go parallelism. It requests 2 GiB of ephemeral storage
  with an 8 GiB limit for the cold build and race caches. The runner must
  permit these pipeline overrides.
  `TestGitHub_SelfBuild/github` uses `just hosted` and the candidate's
  own GitHub job. All three send the unchanged commit without release keys.
  GitHub needs a full checkout with a parent and authorization to publish
  the entire reachable history in a public scratch repository. The account
  needs read and write access to that repository's Actions settings.
  To avoid a large initial push hiding the gate from Actions, the harness
  disables Actions on the verified empty scratch repository, pushes up to
  100 first-parent revisions at a time, verifies the parent and restores
  the original Actions policy before pushing the candidate. A failed
  partial seed goes to ID-bound cleanup with Actions disabled.

- **External consumer review:** `TestPR_ExternalConsumer/forgejo` or
  `TestPR_ExternalConsumer/gitlab` stages the tracked tree of `CONSUMER`
  (absolute clean checkout) at `CONSUMER_SHA` (full reviewed commit). Set
  `CONSUMER_VISIBILITY` explicitly to `private` or `public`. The scratch
  repository receives the tree with the pinned gate and a marker PR, without
  the checkout's history. Check the committed tree before reserving a lane:
  Forgejo needs `.forgejo/workflows/pullrequest-workflow.yml` with a
  `pull_request` trigger and a pinned Forge CI action or reusable workflow.
  `CONSUMER_WORKFLOW` changes only the filename in that directory. GitLab
  reads `.gitlab/merge-request.yml`, falling back to `.gitlab-ci.yml`, and
  requires a Forge CI `check` component. Supply a pinned `CONSUMER_IMAGE`
  for GitLab if needed. Neither endpoint converts `.github/workflows/`.
  For a GitLab gate with comments enabled, set `GITLAB_REPORTER=1` and
  pin `NANOLINTER_IMAGE`. The trial checks the Reporter job and the
  single results note on the consumer MR.

- **GitLab results comment:** `TestGitLabPR_ResultsComment/gitlab` needs the
  reviewed checkout, visibility, `NANOLINTER_IMAGE` and `GITLAB_REPORTER=1`.
  An independent lint-only policy first runs without a token. Two reruns of
  the same MR use an expiring Reporter project token (`api`, masked, scoped
  to `pr/comment`). Both must leave one note with the same author and ID.

- **External Go file release:** `TestRelease_ExternalConsumer/forgejo` or
  `TestRelease_ExternalConsumer/gitlab` requires `EXTERNAL_RELEASE=1`, the
  same reviewed checkout and visibility, a committed `.forge-ci/artifacts.yml`,
  Go and signer image pins and external release keys. Forgejo keeps the
  `build` steps and environment from `.forgejo/workflows/release-workflow.yml`;
  use pinned Forge CI actions, no release secrets and exactly one unconditional
  `upload-dist` step with a unique literal ID (for example `dist` or `handoff`).
  The trusted caller takes `dist-digest` directly from that step, ignoring
  consumer-defined job outputs. GitLab runs `.gitlab/check-release.sh` and
  `.gitlab/build-release.sh`.
  Forge Lab supplies the scratch account and runners. The harness stages
  the trusted jobs and generates a separate request signer. The `external-go`
  provisioner must independently validate the scratch ID, `STAGED_COMMIT`,
  reviewed source, release mode, policy and permitted writers before granting
  authority.
  Neither Forge CI nor Forge Lab supplies this `PROVISION_RELEASE` executable.
  Confirm the operator-approved path and matching public verification keys
  before reserving a lane. The package publisher cannot fill this role.
  The trial signs `release-request/v0.1.0` and expects a stable file release.
  For GitLab Go, npm and distro consumers, a committed
  `.gitlab/merge-request.yml` selects a post-release MR against released
  `main`. GitLab must expose project variable scope metadata via GraphQL.
  The trial verifies protected release scopes before pushing the review
  branch. Comment-enabled gates require the Reporter inputs above.
  For `TestForgejoRelease_ExternalDraft/forgejo` use the same inputs with
  `CONSUMER_VISIBILITY=private`. The pinned caller requests a draft; the
  suite verifies its state and signed files through the private read path.
  `TestForgejoRelease_ExternalPrerelease/forgejo` requests `v0.1.0-rc.1`
  with `stable-prerelease` enabled for both preparation and publication.
  The published release must be marked prerelease and must not be a draft.

- **External packages:** select `TestRelease_ExternalNPM/{forgejo,gitlab}`
  or `TestRelease_ExternalDistro/{forgejo,gitlab}` with `EXTERNAL_RELEASE=1`
  and the reviewed source and signing inputs above. For npm set
  `EXTERNAL_PACKAGES=npm`, pin `NPM_IMAGE`, target `forge-packages` and
  authorize `external-npm` provisioning. For distro set `EXTERNAL_PACKAGES=distro`,
  use the Go release prerequisites, install `gpgv` and supply `GPG_PUBLIC_KEYRING`.
  Forgejo also needs `.goreleaser.yml`, `distro-packages` and unused Debian,
  RPM and Alpine package names.

- **Reviewed request:** `TestConsumer_ReviewedReleaseRequest` needs the
  `GO_IMAGE` described under file snapshots. The push created by the native
  merge builds `development`. The host verifies the files before signing a
  request for the merge. No publication credentials are needed.

- **Linked delivery:** select one leaf, for example
  `just live '^TestConsumer_Lifecycle$/^gitlab$/^public-sha1$'` and require
  `TestConsumer_Lifecycle/gitlab/public-sha1`. Both lab forges also support
  `private-sha256`. Use the external Go release inputs and registry readback
  credentials. The provisioner handles `go` and then `snapshot` on the same
  project; the latter adds only snapshot publication access. GitLab needs
  a merge-capable protected main and `KANIKO_IMAGE`. Forgejo needs both
  architectures and receives release access only after review. The merge
  builds an image from the reviewed `snapshot-check` branch. Only then does
  the host request a signed CLI release at the merge.

  For disposable Forgejo, select `just live '^TestConsumer_Lifecycle$/^forgejo$/^public-sha1$'`
  or `private-sha256` and require the matching full leaf. Use the disposable
  Go release inputs with `FORGEJO_EPHEMERAL_RELEASE=1`, the Forgejo snapshot
  image pins and a scoped `PACKAGE_PUBLISHER`. Leave `PROVISION_RELEASE`
  unset. Both ordinary linux/amd64 and linux/arm64 runners are required.
  The controller installs the snapshot publisher after review and uses
  endpoint credentials for independent registry readback. It installs SSH
  and Cosign keys only after verifying the dual-platform snapshot.

  For GitLab `public-sha1` or `private-sha256` you can instead combine
  the disposable GitLab Go release below with `GITLAB_PROJECT_PUBLISHER=1`
  and the GitLab image snapshot pins. If the Go producer lacks the scan
  tools, set `IMAGE_PUBLISH_IMAGE` to the scanner digest. For an offline
  cache, check both database timestamps as described below. The controller
  stages the builder before pinning the policy. Only after review does it
  install the protected
  `snapshot/registry` variables. Leave `PROVISION_RELEASE` unset.

- **Disposable GitLab file releases:** Use `LAB_ENDPOINTS=gitlab` and
  `FORGE_CI_E2E_GITLAB_EPHEMERAL_RELEASE=1` with local Cosign, `GO_IMAGE`
  and `SIGNER_IMAGE`. The Go image needs Git, SSH tools, `libnss_wrapper`
  for unlisted runner UIDs, and `cyclonedx-gomod`. Build the separate
  [strict signer](../containers/signer/Containerfile) from the frozen source.
  Run `just live '^TestRelease_GoCLI$/^gitlab$'` and require
  `TestRelease_GoCLI/gitlab`. For the adverse handoff, run
  `just live '^TestSecurity_RejectPreseededProvenance$/^gitlab$'` separately
  and require `TestSecurity_RejectPreseededProvenance/gitlab`.
  The harness pins a separate policy, generates fresh SSH and Cosign keys
  and creates an expiring Maintainer API token in the disposable consumer
  project. Only `release/publish` gets the token. Cleanup revokes it before
  deleting the project. Leave `PROVISION_RELEASE` unset in this mode.
  The same setup supports the Maven, npm and Cargo fixtures: replace
  `GO_IMAGE` with `MAVEN_IMAGE`, `NPM_IMAGE` or `CARGO_IMAGE` for the
  family jobs. Set `RELEASE_JOB_IMAGE` to run common preparation and
  collection in a separate image. The family version job still verifies
  the signed request: its image needs `ssh-keygen` and, on runners whose
  UID has no passwd entry, `libnss_wrapper`. Test this with Podman’s
  `--passwd=false` so Podman does not add the missing entry.
  For Maven, check that the runner UID can write the local repository
  in both the version and build jobs. If Java resolves `user.home` to
  `/`, set `MAVEN_OPTS=-Duser.home=/tmp` in the disposable job image.

- **Native Maven publication:** `TestInRunner_NativeMavenPublications` uses
  `gitlab-release`, `gitlab-snapshot`, `forgejo-release` and `forgejo-snapshot`
  leaves. Use `MAVEN_IMAGE` with JDK 21, Maven, Bash, curl, sha256sum,
  plugin access and lab CA trust. The host needs Maven and a JDK with
  keytool for anonymous resolution. Use a public scratch repository and
  the scoped Forgejo package publisher or GitLab's native job token.

- **Interrupted signed releases:** `TestGitLabRelease_InterruptedGoCLI/gitlab`
  uses the disposable Go setup above. It cancels the child collection job
  and retries that job by ID. `TestForgejoRelease_RerunAfterInterruption/forgejo`
  uses the disposable Forgejo Go setup below, with `public-sha1` and `private-sha256`
  leaves. It stops after signed preparation and reruns the blocked path.
  `TestForgejoRelease_RerunAfterBuild/forgejo` uses the same leaves and
  stops after `build-dist` upload. Forgejo 17 retires earlier artifacts on
  retry. The check downloads the original build by ID before cancellation,
  requires its task to remain unchanged, and compares its contents with
  `signed-dist` and the published release. `TestForgejoRelease_InterruptedRecovery/forgejo`
  instead leaves the original run cancelled and requests the next patch
  from a new commit. Only the patch may publish, using a fresh build.
  Use the same `public-sha1` or `private-sha256` leaf for each case.
  All three Forgejo cases check unchanged owner packages at cancellation
  and after recovery, and preserve the original Git objects. Each prepared
  Go release commit must change only `CHANGELOG.md` and add a mention of
  its version. Verify the exact release inventory and file signatures,
  including after a pre-build interruption. For the patch, compare its own
  fresh build with the signed handoff and published bytes.

- **Disposable Forgejo file releases:** For internal Go, Cargo, npm or Maven fixtures,
  set `LAB_ENDPOINTS=forgejo`, `FORGE_CI_E2E_FORGEJO_EPHEMERAL_RELEASE=1`,
  `SIGNER_IMAGE` and the matching `GO_IMAGE`, `CARGO_IMAGE`, `NPM_IMAGE`
  or `MAVEN_IMAGE`. Maven also needs a scoped `PACKAGE_PUBLISHER` for
  the post-release package step. Its build image must include a full JDK
  with Javadoc and Maven. Leave `PROVISION_RELEASE`
  unset. The harness installs a disposable SSH deploy key and encrypted
  Cosign material, and selects `release-token-source: job` in both calls.
  The called jobs need repository read and release write access respectively.
  Use `PROVISION_RELEASE` instead on runners without that support.

- **Release renderer mirror:** If runners cannot download git-cliff directly,
  set `FORGE_CI_E2E_GIT_CLIFF_ARCHIVE` to the absolute path of the original
  x86_64 Linux musl tarball. The harness verifies the [layer pin](../.forgejo/actions/generate-changelog/versions.env)
  before uploading to the public GitLab scratch layer or a separate public
  Forgejo scratch repository pinned by commit. The runner verifies the
  archive again. SHA-256 repositories and Cargo use git-chglog instead.
  Set `FORGE_CI_E2E_GIT_CHGLOG_ARCHIVE` to its pinned Linux amd64 tarball
  for those cases.

- **Externally provisioned releases:** provide `SIGNER_IMAGE`, the appropriate `GO_IMAGE`,
  `MAVEN_IMAGE`, `CARGO_IMAGE`, `NPM_IMAGE` or `CONTAINER_IMAGE`, and
  `COSIGN_PUBLIC_KEY_FILE`. Go, Cargo and meta releases also need
  `RELEASE_SSH_PUBLIC_KEY_FILE` for independent Git verification.
  `TestRelease_Meta/forgejo` uses the Go inputs and the `public-sha1` and
  `private-sha256` leaves. Images must include `@sha256:` and a full digest.
  The lab uses key-based signing without a public transparency log. The
  Maven round trip also needs `mvn` and a JDK with `java` and `keytool`.
  The local CLI's `build maven exec` adds the contract CA to a temporary
  copy of the JDK trust store for this invocation. The consumer
  starts with an empty Maven repository and checks the exact scratch
  download and signed bytes for the main, source and Javadoc JARs.
  Forgejo publishes the Maven package during release. GitLab attaches the
  JAR to the release; `TestInRunner_ExportedMavenPublications` exercises
  its separate package publisher. GitLab releases using the exclusive
  builder require access to the project's runner list.
  For file releases on GitLab, include `cyclonedx-gomod` for Go,
  `cargo-cyclonedx` for Rust or the CycloneDX Maven plugin 2.9.1 for Java.
  Both forges need `npm sbom` for Node. `TestOfflineReleaseFileCollection`
  checks each GitLab declaration after the family job hands off its files.
  The container release fixture needs Go and `cyclonedx-gomod` in GitLab's
  `CONTAINER_IMAGE`. For disposable GitLab container releases, use
  `GITLAB_EPHEMERAL_RELEASE=1`
  with `SIGNER_IMAGE` and a `RELEASE_JOB_IMAGE` carrying SSH, Trivy and
  Syft. Select the same Trivy cache or mirrors as for snapshots. Leave
  `PROVISION_RELEASE` unset. For `TestRelease_ContainerKaniko/gitlab`,
  pin `KANIKO_IMAGE`; the private consumer hosts the layer-bound builder.
  Only protected `release/registry/*` jobs receive the separate
  private publication project's expiring Developer API token for registry
  access and candidate cleanup. Verification uses a read-only deploy token.
  `TestRelease_ContainerBuildah/gitlab` requires exactly `LAB_ENDPOINTS=gitlab`
  and the disposable private `release-service` fixture. Use the reviewed
  `BUILDAH_IMAGE` or archive and project publisher described under GitLab
  Buildah capability below. The component routes **four jobs** to the same
  exclusive privileged linux/amd64 registration: `Check: consumer checks`,
  `Build: go`, `Build: release files` and `Images: build (amd64)`. The harness
  checks its ID before and after the pipeline. Planning, signing, publication
  and promotion use the ordinary route. The signed executable must match
  the release files job's image context and `/service` in the signed index.
  `TestRelease_ContainerBuildah/forgejo` needs both amd64 and arm64 builders.
  `TestOfflineReleaseImageHandoff` checks the
  GitLab fixture locally with `FORGE_CI_TEST_BINARY`, Go and `cyclonedx-gomod`.
  `TestForgejoLayer_PrepareReleaseRefusesAnUntrustedRequest` uses the same
  Go release provisioning for public and private repositories. It signs
  the request with an ephemeral key and commits either another key for the
  same principal or no trust file. The mirror verifies the signature
  independently. Only the rendered changelog handoff may remain.
  Forgejo 17 [records a placeholder task for a workflow caller](https://codeberg.org/forgejo/forgejo/src/tag/v17.0.2/services/actions/job_emitter.go#L646).
  For a refused request, the publication caller must have no runner labels
  and still depend on `prepare` and `build`. The build must have no task
  and the complete job list must contain no inner signing or publication jobs.
  For `TestRelease_CargoAndNode/cargo-cli`, provide Cargo and Rust 1.85
  or newer, GNU tar and gzip in `CARGO_IMAGE`. Forgejo uses the same pin
  for the key-free version job and the build. Select `forgejo/public-sha1` or
  `forgejo/private-sha256` beneath `cargo-cli` for one run.
  The offline archive check uses Cargo and git-chglog for both Git formats.

- **Base signature and promotion:** Run
  `just live '^TestSign_BaseImages_AreAcceptedByTheBaseImageVerifier$'`
  with `FORGE_CI_TEST_SOURCE` and local Cosign. For same-host Forgejo,
  set `PACKAGE_PUBLISHER` to the scoped publisher settings. For GitLab,
  set `FORGE_CI_E2E_GITLAB_PROJECT_PUBLISHER=1` to create an expiring
  deploy token with only `read_registry` and `write_registry` on the private
  scratch project. Cleanup revokes it before deleting the project.
  Without a scoped publisher, set `REGISTRY_USERNAME` and
  `REGISTRY_PASSWORD_FILE` and configure the local Docker keychain.
  The CLI signs a staged fixture locally with a temporary key and checks
  workflow identity before writing the final tag. GitLab also checks the
  promotion report on refusal, success and retry.

- **GitLab candidate recovery:** `TestGitLabRelease_ConsumerInterruptedRecovery/gitlab`
  uses the disposable Kaniko consumer setup with `PROBE_IMAGE` for the
  checkpoint. It cancels the child after candidate publication and retries
  the same child before checking the final signed delivery.

- **Consecutive Forgejo releases:** run `TestForgejoRelease_ConsecutiveRetention`
  with the disposable Forgejo Go setup. Select one `forgejo/public-sha1`
  or `forgejo/private-sha256` leaf per invocation to allow time for two
  signed workflows. Use the matching renderer archive for that object format.
  The second publication must remove only the first release's executables.

- **Consecutive GitLab releases:** select `TestGitLabRelease_Consecutive/gitlab/go`
  or its `retention` or `base` sibling separately. Use the matching
  Go or base release inputs, with Maintainer merge access on
  protected `main`. Both support disposable GitLab release keys. With an
  external provisioner, set `RELEASE_SSH_PUBLIC_KEY_FILE`.
  Each leaf makes two releases under one pinned policy, with a marker-only
  merge between them. `retention` uses Go with `release-asset-retention: '1'`;
  only the old executable should disappear, including its original upload.

- **Base graph:** `TestRelease_BaseGraph` needs `SIGNER_IMAGE`, `KANIKO_IMAGE`
  and, on GitLab, `BASE_IMAGE` with the release tools, SSH, Trivy and Syft.
  For `TestRelease_BaseGraph/forgejo` use `FORGEJO_EPHEMERAL_RELEASE=1`,
  local Cosign, a same-host scoped `PACKAGE_PUBLISHER` and no `PROVISION_RELEASE`.
  Pin `IMAGE_PUBLISH_IMAGE` on the lab registry with Git, jq, Trivy and Syft.
  Supply the snapshot scanner settings for both stages, checking both
  database ages when using a staged cache.
  The public fixture uses an exclusive `kaniko-userns` pool. Only the base
  and flavors lifecycle calls receive the registry publisher. The controller
  checks the exact `<scratch>-base` package is unused, reads the signed
  images back anonymously and cleans up its versions after jobs settle.
  For disposable GitLab runs use `GITLAB_EPHEMERAL_RELEASE=1`, local Cosign
  and the same scanner settings as the Kaniko release. Leave `PROVISION_RELEASE`
  unset. The private consumer gets a separate pull-only parent grant;
  the controller verifies publication with another read-only token.
  Otherwise use the `base` provisioner, `COSIGN_PUBLIC_KEY_FILE`, publication
  access, private parent access and local registry and Cosign reads.
  The test checks the signed
  inventory against the prepared commit, then reads each final tag and
  verifies the signature on its digest.

- **Private GitLab parent:** `TestGitLabRelease_PrivateParent/gitlab` uses
  the GitLab base graph inputs and `GITLAB_PROJECT_PUBLISHER=1`. With external
  provisioning, set `RELEASE_SSH_PUBLIC_KEY_FILE` and supply only release
  and publication access. This leaf reads back with the parent grant itself.
  The suite sets the three
  `PARENT_REGISTRY_*` variables in `release/parent-pull` with an expiring
  `read_registry` grant on the private publication project. A different
  private project supplies the access control image. Both deploy tokens
  are revoked before their projects are deleted.

- **Resolved image plan:** `TestForgejoLayer_ResolvedImagePlan/forgejo`
  uses a public SHA-256 consumer. Both `unsigned` and `signed` need
  `KANIKO_IMAGE` and `IMAGE_PUBLISH_IMAGE` pinned on the lab registry.
  For `unsigned`, use `FORGE_CI_E2E_PACKAGE_PUBLISHER` on a same-host
  Forgejo registry. The scratch owner supplies the username. If that setting
  is absent, use `REGISTRY_USERNAME` and provisioner kind `image-plan`.
  For `signed`, pin `SIGNER_IMAGE`. With the scoped package publisher, set
  `FORGE_CI_E2E_FORGEJO_EPHEMERAL_SIGNING=1` to generate a disposable
  encrypted Cosign key locally. Leave `PROVISION_RELEASE` and
  `COSIGN_PUBLIC_KEY_FILE` unset. Only the signing job references the key.
  Otherwise use `REGISTRY_USERNAME` and `image-plan-signed`.
  The provisioner sets `RELEASE_REGISTRY_TOKEN` and, for signed plans, the
  Cosign private key and passphrase. Set `COSIGN_PUBLIC_KEY_FILE` for
  externally provisioned signing.
  The publisher image needs Trivy and Syft. The default scanner cache uses
  runner temp when `XDG_CACHE_HOME` is unset. The connected default needs
  access to the public databases.
  For internal Trivy data, pair `TRIVY_VULN_DB` with `TRIVY_JAVA_DB` or
  `TRIVY_CACHE_DIR` with `TRIVY_MAX_AGE` (for example `48h`).

- **Interrupted npm release:** `TestForgejoRelease_InterruptedNPMRecovery/forgejo`
  uses the external npm inputs with `EXTERNAL_PACKAGES=npm-recovery` and
  `CONSUMER_VISIBILITY=private`. Choose unused package names. The build
  must upload `dist` without release keys. Set `COSIGN_PUBLIC_KEY_FILE`
  and `RELEASE_SSH_PUBLIC_KEY_FILE`. The independent provisioner described
  below must approve the checkpoint and each `STAGED_COMMIT` separately:
  `external-npm-prepare` permits preparation only; `external-npm-recovery`
  grants publication for the fresh patch after cancellation. For each
  approval, stdout must contain exactly `approved <kind> <repository-ID> <staged-SHA>`
  followed by a newline. A single-release grant cannot authorize this trial.

- **Provisioning:** `PROVISION_RELEASE` is the absolute path of a trusted,
  operator-provided executable. It runs after scratch repository creation,
  normally before the first consumer push, with five arguments: forge, `owner/repo`,
  numeric ID, publication project (empty outside GitLab releases), and
  fixture kind (including `runtime` or `snapshot`). `LAB_ENDPOINTS` is narrowed
  to the current endpoint for this command. It must validate the ID
  and scratch namespace, configure the bot's SSH push access, scoped release
  secrets and registry permissions, and exit nonzero on failure. See the
  [GitLab scopes](../docs/gitlab.md#inputs-and-variables) and
  [Forgejo contract](../docs/forgejo.md). GitLab also needs `COSIGN_PUBLIC_KEY`
  configured by the provisioner; the harness sets it on Forgejo. Never make
  the request signing key the publishing credential. The provisioner is not
  included in this repository.

  For external file releases the harness calls the hook **after** verifying
  scratch `main` and **before** pushing the signed request. The hook receives
  `FORGE_CI_E2E_CONSUMER_SHA` (reviewed source), `FORGE_CI_E2E_STAGED_COMMIT`
  (scratch commit) and `FORGE_CI_E2E_RELEASE_MODE` (staged workflow mode).
  `external-go` covers `stable`, `draft`, `prerelease` and `distro`;
  `external-npm` and both interrupted npm stages use `npm`. Treat these
  values as requests, not grants. Reject unsupported combinations and
  mismatches with the actual staged policy. Stable approval does not cover
  distro publication. The two npm recovery approvals remain separate.

- **Package consumers:** use `NPM_IMAGE` with Node and npm, or `GRADLE_IMAGE`
  with JDK 21, Bash, curl, Git and JVM trust for the lab CA. Gradle also
  needs the checksum-pinned wrapper distribution. GitLab npm uses its job
  token. Forgejo cleanup targets the exact owner-scoped package version.

- **Forgejo package publisher:** for npm, Gradle, Maven, Rust development
  image snapshots and unsigned resolved-image plans, set
  `FORGE_CI_E2E_PACKAGE_PUBLISHER` to the absolute `package-publish.json`
  path printed by `forge-labctl targets package-publish --account NAME
  --contract ABSOLUTE_JSON --output-dir NEW_PRIVATE_DIRECTORY`. Use the
  same disposable account and host as the lane. Keep the directory outside
  Git and evidence. The harness verifies the owner, host, `write:package`
  scope, revocation intent and scratch repository ID before setting the
  workflow secret (`RC_PACKAGE_TOKEN` for package consumers).
  Pass the `intent_file` path as a single argument to `forge-labctl targets
  revoke` even after a failed run, then remove
  the private files. This token covers the owner's packages. Only when
  the setting is absent does the harness call `PROVISION_RELEASE` with
  `npm-package`, `gradle-package` or `maven-package`.

- **Forgejo npm development:** `TestForgejoLayer_NPMApplicationDevelopment`
  dispatches `development.yml` on main and builds `snapshot-check`. Provide
  `NPM_IMAGE` with Node 24.17.0, npm and an offline npx cache for
  `@cyclonedx/cyclonedx-npm@6.0.1` at `npm config get cache`. The job
  copies that seed into a private writable home. Set `KANIKO_IMAGE` and
  `FORGE_CI_E2E_PACKAGE_PUBLISHER` for the scratch registry publisher
  (`DEVELOPMENT_REGISTRY_TOKEN`), or supply `REGISTRY_USERNAME` and
  `REGISTRY_PASSWORD_FILE` when the publisher setting is absent.

- **Maven reactor development:** `TestForgejoMavenReactorConsumer_Development`
  uses the package publisher and `MAVEN_IMAGE` with Maven, JDK 21,
  lab CA trust and access to Maven plugins. The fresh consumer depends only
  on `app`. After running the application, Maven resolves sources and
  Javadoc transitively. The job compares all nine cached files against the
  build handoff. The host independently checks the registry downloads.

- **Exported Maven publications:** `MAVEN_IMAGE` needs Bash, `jar`, curl,
  sha256sum and lab CA trust. Forgejo uses the package publisher;
  GitLab uses the job token. Both jobs deploy JAR and AAR
  files. Snapshot runs verify build number two and read back its archive.

- **Rust development:** `TestGitLab_RustDevelopment` and
  `TestForgejoLayer_RustDevelopment` need an exclusive
  restricted `kaniko-userns` linux/amd64 pool, a writable project registry
  and a pinned `RUST_DEVELOPMENT_IMAGE` with Cargo, the static Rust GNU
  toolchain, Git, Bash, curl, coreutils, Kaniko, Trivy and lab CA trust.
  GitLab uses project credentials. Select `gitlab/public` and `gitlab/private`
  to check both visibility cases. Each run seeds `main` and pushes a distinct
  `development` commit. Forgejo uses the package publisher for
  `DEVELOPMENT_REGISTRY_TOKEN`, or `REGISTRY_USERNAME` and
  `REGISTRY_PASSWORD_FILE` when absent. Supply the job image
  on the lab registry. Use a Forge CI Kaniko base with its original title.
  The harness publishes a disposable configuration pinned to the scratch
  layer's engine checksum and records the derived digest.
  Run one Forgejo pair at a time (`public-sha1` or
  `private-sha256`). The host checks the job archive
  against three digest-only images. For each, `container usable-digest`
  must return the exact digest for the expected revision and version and
  reject a wrong revision without printing a digest. `TestOfflineRustDevelopmentReceipt`
  uses a loopback registry and needs Linux/amd64, Cargo and BusyBox.

- **Forgejo Cargo cache:** `CARGO_IMAGE` needs Cargo 1.85 or newer, Bash, Git,
  curl, grep, tar and sha256sum. The runner needs its Actions v1 cache service and
  access to the crates.io sparse index and archives. Allow ten sequential
  jobs, followed by a restore-only job on a second push. Use a disposable
  cache namespace for the corrupt-entry control. On Forge Lab use the
  Compose runner. The k3s runner disables the Actions cache; a local copy
  of an action does not provide the cache service. Starting a previously
  stopped runner can resume queued jobs. Check available slots and disk
  again before issuing the Compose contract. Set `LAB_ENDPOINTS=forgejo`,
  require `TestForgejoLayer_CargoCache/forgejo` and run
  `just live '^TestForgejoLayer_CargoCache$/^forgejo$'` from `e2e/`.
  Both competing clients must miss and complete a locked fetch. Each must
  report exactly one save outcome, with at least one upload. Forgejo runner
  13.2.2 can reserve both entries; other v1 services may return a reservation
  conflict to one client. The next job must restore the expected crate bytes
  before Cargo can repair them.

- **GitLab branch protection:** the minimal case seeds `main` through the
  API. `TestGitLabRelease_ConsumerBranchProtection` pushes the Go CLI
  fixture with Git. Both use a fresh deploy key without release credentials.

- **GitLab Buildah capability:** `TestGitLabRelease_BuildImageCapability`
  runs on the exclusive privileged linux/amd64 pool. The scratch account
  must be able to list project runners. The route must have one online,
  unpaused `lab-gitlab-runner-privileged` registration. Both component jobs
  must use its ID, unchanged across the run. Set `BUILDAH_IMAGE`
  to a reviewed digest on the GitLab lab registry with the check component's
  tools, Buildah and its networking helpers installed. The probe builds
  from scratch, runs the verified engine and leaves the image in job-local
  storage. The job needs no signing or publication authority. Instead of
  `BUILDAH_IMAGE`, set `BUILDAH_ARCHIVE` to an absolute, single-image Docker
  archive of `containers/buildah-job`, `BUILDAH_ARCHIVE_SHA256` to its
  reviewed SHA-256 and `GITLAB_PROJECT_PUBLISHER=1`. The controller stages
  the image in the private probe project and verifies its registry digest.

- **GitLab exclusive builder:** `TestGitLabCheck_ExclusiveBuilder` needs a
  pinned linux/amd64 `PROBE_IMAGE` with a shell, an ordinary runner and one
  online registration for the exclusive `kaniko-userns` pool. The scratch
  account must be able to list the project's runners.

- **GitLab container scanning:** `PROBE_IMAGE` must be pinned for linux/amd64
  and provide `sh`, `mkdir` and `base64`. The local candidate processes a fixed
  Trivy finding through `release-images publish --dry-run`. The runner uploads
  both reports under the release template's artifact policy. GitLab's
  [Vulnerability Findings API](https://docs.gitlab.com/api/vulnerability_findings/)
  requires Ultimate and permission to read the project security dashboard.
  On Community Edition select `^TestGitLabReports_ContainerScanningIngestion$/^gitlab$/^blocking-(true|false)$/^upload$`
  and require both upload leaves. A findings API refusal skips the ingestion
  assertion; require both `ingestion` subtests to
  pass for ingestion coverage. The evidence directory retains verified report
  bytes under `scan-<project>-<pipeline>-<job>-*`.

- **GitLab policy controls:** the signing-policy challenge uses an inert canary,
  never a signing key. It requires the inbound job-token allowlist and
  support for fine-grained self-scope policies. The branch check needs
  deploy-key push rules. The registry challenge needs a disposable lab project
  with public sentinel reads, private producer writes and an amd64 runner.
  It requires denial of tag creation, replacement and manifest deletion.
  This probe and the single- and multi-image native retry tests use the lab
  contract's endpoint credential for host-side registry checks and the
  runner's job token in CI. Set `GO_IMAGE` for a pinned local runner image.
  `TestGitLabRelease_PromotionRetryAfterRegistryWrite/gitlab/cancel` cancels
  the running scratch job through GitLab only after a complete trace line
  identifies the promoted commit and job ID. It requires skipped downstream
  jobs and a retained pre-write journal. The full job history must show the
  canceled attempt and exactly one successful promotion retry.

- **File snapshots:** `TestForgejoSnapshot_Files` and `TestGitLabSnapshot_Files`
  need a pinned `GO_IMAGE` with Go, Bash, Git, curl, jq, writable Go caches
  and lab CA trust. No publisher credentials are needed. The tests download
  both Linux executables and check their architectures and receipt hashes.
  GitLab snapshot projects require Auto DevOps disabled at creation.
  Neither seed push may start a pipeline. Before configuring a publisher,
  the harness checks for an empty pipeline history; after success it requires
  the API dispatch to be the only parent pipeline.

- **npm workspace file snapshots:** `TestSnapshot_NPMFiles` dispatches
  `development.yml` on Forgejo `main` or requests a GitLab API pipeline on
  protected `main` through a separately pinned policy. Both build `development`.
  The downloaded unsigned tarball must contain the development-only export
  and bundled workspace member, with its exact size and SHA-256 in the receipt.
  Leave signing and publication inputs unset. Disable GitLab Auto DevOps
  before either seed push.

  Use the ordinary Linux amd64 pool and set `FORGE_CI_E2E_NPM_IMAGE` to a
  digest-pinned Node 26 image with npm, npx, Bash, Git, curl and lab CA
  trust. On GitLab, also set `FORGE_CI_E2E_GO_IMAGE` to the same pinned
  image with `jq` used for Go snapshot planning and collection. The fixture
  tests an offline install, but the build also runs
  `npx --yes --ignore-scripts @cyclonedx/cyclonedx-npm@6.0.1`. Verify that
  the image can resolve that tool with a fresh writable `HOME`; the snapshot
  builder does not forward `npm_config_cache` or the runner's home cache.

  Select `^TestSnapshot_NPMFiles$/^forgejo$/^public-sha1$` or
  `^TestSnapshot_NPMFiles$/^gitlab$/^public-sha1$`. Both also support
  `private-sha1`, and Forgejo supports `private-sha256`. Set the exact
  required leaf, for example `TestSnapshot_NPMFiles/gitlab/private-sha1`.
  `TestOfflineSnapshot_NPMFiles` checks the fixture and archive reader with
  local npm and `FORGE_CI_TEST_BINARY`.

- **Other registry checks:** configure the local Docker credential helper
  and CA trust for registry and Cosign reads. GitLab image snapshots need a
  tagged amd64 build pool, `GO_IMAGE` and `KANIKO_IMAGE`.
  Use `GO_IMAGE` with `cyclonedx-gomod` for the producer. Set
  `IMAGE_PUBLISH_IMAGE` to a separate planning and publication image
  or use `GO_IMAGE` for both. For offline scans include Trivy,
  Syft and both staged databases and set `TRIVY_CACHE_DIR` and `TRIVY_MAX_AGE`
  (for example `/opt/trivy` and `48h`). In the pinned publication image,
  run `trivy version --cache-dir /opt/trivy --format json` using the selected
  cache path. Both `VulnerabilityDB.UpdatedAt` and `JavaDB.UpdatedAt` must
  remain within the age limit through the scan. Download time does not
  establish freshness. Alternatively set `TRIVY_VULN_DB`
  and `TRIVY_JAVA_DB` to paired mirror references.
  For `TestSnapshot_Release/gitlab` and `TestGitLabSnapshot_MultiImage/gitlab`
  use `FORGE_CI_E2E_GITLAB_PROJECT_PUBLISHER=1` or supply
  `REGISTRY_USERNAME` and `REGISTRY_PASSWORD_FILE`. With the project publisher,
  `KANIKO_IMAGE` is an anonymously readable linux/amd64 Forge CI Kaniko base.
  The harness binds its configuration to the scratch layer and verifies the
  new digest under the private project's `kaniko-job` path before dispatch.
  GitLab Kaniko snapshots and container releases require the exclusive restricted
  `kaniko-userns` pool. File-only GitLab releases also use it when the
  ordinary pool is untagged. Signing stays on the ordinary route.
  The API request runs on protected main and publishes the separate
  `snapshot-check` commit. `TestGitLabSnapshot_PublisherScope` uses only
  `PROBE_IMAGE` and inert values to check job isolation without publication.
  Forgejo image snapshots need an ordinary arm64 runner and use the package
  publisher for `SNAPSHOT_REGISTRY_PASSWORD`, or `REGISTRY_USERNAME` and
  the `snapshot` provisioner when absent. The rollback probe uses
  the scratch account's endpoint-authenticated lab registry. Rollback
  stops after promotion and uses a fresh process to undo the journal. It does
  not simulate a crash mid-write.

- **Refresh the offline scanner:** On a trusted, network-enabled staging host,
  use the pinned Trivy 0.76.1 with no ambient `TRIVY_*` overrides. Set
  `STAGING` to an absolute, private, persistent directory outside the checkout.
  Allow space for both expanded databases and the new image, plus the full
  Docker archive and concurrent compressed uploads in `XDG_RUNTIME_DIR`
  for Forge Lab publication. Start with an empty cache on every refresh:

  ```sh
  set -eu
  umask 077
  cache=$(mktemp -d "${STAGING:?}/trivy.XXXXXXXX")
  trivy image --config= --cache-dir "$cache" --disable-telemetry \
    --download-db-only \
    --db-repository ghcr.io/aquasecurity/trivy-db:2,mirror.gcr.io/aquasec/trivy-db:2
  trivy image --config= --cache-dir "$cache" --disable-telemetry \
    --download-java-db-only \
    --java-db-repository ghcr.io/aquasecurity/trivy-java-db:1,mirror.gcr.io/aquasec/trivy-java-db:1
  trivy version --config= --cache-dir "$cache" --format json
  ```

  Build offline from the reviewed, digest-pinned non-root scanner base
  **before** any DB layer. Copy `db/trivy.db` and `java-db/trivy-java.db`
  with each directory's `metadata.json` under `/opt/trivy`, preserving the
  layout. As the job UID, verify both files are nonempty and readable and run
  `trivy version --config= --cache-dir /opt/trivy --format json` again.
  Reject missing or future `VulnerabilityDB.UpdatedAt` or `JavaDB.UpdatedAt`.
  The earlier timestamp plus `48h` is the deadline. Allow for publication,
  queueing, builds and the last scan to finish before it. Recheck on retries;
  downloading the same data does not extend the deadline.

  For Forgejo, use the matching scoped target and run
  `just publish-image --account forgeci <package> <local-image-id>` in Forge Lab.
  Verify the selected platform and use the returned `registry/owner/package@sha256:…`
  as `RUNTIME_IMAGE` or `IMAGE_PUBLISH_IMAGE` for the scenario. Set
  `TRIVY_CACHE_DIR=/opt/trivy` and `TRIVY_MAX_AGE=48h`; leave both mirror
  inputs unset. For mirror mode instead, set both mirror references and
  neither cache input. These harness variables use the `FORGE_CI_E2E_` prefix.

- **Forgejo base smoke diagnostic:** With a clean `FORGE_CI_TEST_SOURCE` and
  an ordinary linux/amd64 runner, require `TestForgejo_RuntimeBaseSmoke/forgejo`.
  Supply a public native manifest (not an index), its OCI revision and the
  independent checksum from that revision's `.engine/bin/forge-ci-linux-amd64.sha256`.
  For example:

  ```sh
  export FORGE_CI_E2E_RUNTIME_BASE_IMAGE=ghcr.io/hanklankorg/fci-forge-ci/forge-ci-runtime-base@sha256:2e1f610e9516f748c833a46f3123aa6e3a55ca19b5805c667bbf52cda5f8a9a7
  export FORGE_CI_E2E_RUNTIME_BASE_REVISION=a7ded29b202bace1dc49a4125eca89cb158cd225
  export FORGE_CI_E2E_RUNTIME_BASE_CLI_SHA256=75686b9b563423c2dcb6cde627879c544ab4531fa5ae656b171eb2b61a191a17
  just live '^TestForgejo_RuntimeBaseSmoke$/^forgejo$'
  ```

  The frozen checkout supplies the smoke steps, script and Containerfile.
  The receipt identifies the scratch push. No builder, publisher or signing
  inputs are needed. This probe cannot replace `TestSelf_RuntimeImages/forgejo`.

- **Forgejo runtime images:** `TestSelf_RuntimeImages/forgejo` needs `GO_IMAGE`
  and an exclusive linux/amd64 Buildah pool. The `build-cli` job starts with
  an empty module cache. Choose a Go image matching the root `go.mod` with
  access to a trusted module source. Check `go mod download` with a fresh
  `GOMODCACHE` and `GOTOOLCHAIN=local` as the runner UID. A release fixture
  image with `GOPROXY=off` cannot populate this cache. The subsequent
  checksum-bound engine builds run offline.

  If the selected Buildah pool uses `nested-container`, qualify it first with
  `just live '^TestForgejo_RuntimeStorage$/^forgejo$'` and require
  `TestForgejo_RuntimeStorage/forgejo`. Use the frozen `FORGE_CI_TEST_SOURCE`
  with matching engine checksums and the same pinned `BUILDAH_IMAGE`.
  This probe applies only to that profile and needs no signing
  inputs or package publisher. It checks the active overlay graph and run
  roots on the dedicated `CI_TEMP_DIR` mount. Rootless Buildah needs
  `rootless_storage_path` and a private `XDG_RUNTIME_DIR` carried across
  steps; `graphroot` and `runroot` alone can leave it on the image defaults.
  The probe then executes the verified static CLI
  in a `FROM scratch` build with networking disabled. If it fails,
  check the runner's job-local scratch mount and overlay support before
  scheduling the matrix. Passing it does not establish full build capacity.

  To scan in a separate image,
  digest-pin `RUNTIME_IMAGE` on the selected lab registry. The fixture
  passes it as `publish-image` for candidate assembly only, defaulting to
  `SIGNER_IMAGE`. Both must pass the same strict signer toolchain check.
  For staged databases include Trivy in the assembly image. Set
  `TRIVY_CACHE_DIR` and `TRIVY_MAX_AGE` for staged databases in that job,
  or `TRIVY_VULN_DB` and `TRIVY_JAVA_DB` for mirrors. Omit both pairs
  for connected scans. The caller sets
  `CI_RUNNER_LABEL_CONTAINER` from that pool, preferring `nested-container`
  when available. That profile also requires a digest-pinned `BUILDAH_IMAGE`
  the runner can pull before the job starts. For disposable Forgejo runtime
  signing set `FORGEJO_EPHEMERAL_SIGNING=1` and `PACKAGE_PUBLISHER` for
  the scratch owner on the same host. Omit `PROVISION_RELEASE`,
  `COSIGN_PUBLIC_KEY_FILE` and `REGISTRY_USERNAME`. The public SHA-1 scratch
  repository uses an encrypted disposable key and independent readback.
  With the external `runtime` provisioner, set `REGISTRY_USERNAME` and
  `COSIGN_PUBLIC_KEY_FILE` instead.

- **GitLab runtime images:** `TestSelf_RuntimeImages/gitlab` and
  `TestGitLab_RuntimeRelease/gitlab` use Buildah on linux/amd64. Pin
  `RUNTIME_IMAGE` and a reviewed `BUILDAH_IMAGE` on the lab GitLab registry.
  The builder needs Bash, Git, jq, curl, sha256sum, Buildah and Podman.
  Buildah must pass the layered storage probe without installing packages.
  Podman uses the same storage configuration to load and run each local
  OCI layout for native user smoke tests. On Kubernetes, allow publisher
  jobs to request 2 GiB of ephemeral storage with an 8 GiB limit.
  The externally provisioned trial publishes the verified amd64 CLI to
  the runtime project. Both GitLab modes need
  project runner listing as for the Buildah probe. Each build must use the
  same privileged registration before and after the pipeline; plan, publish,
  verify plan, sign and promote must run on the ordinary route.
  On `main`, after verifying the signed commit tags, the harness retries
  only `Runtime promote: [base]`. It checks
  the original jobs still exist and verifies every signature and digest again.
  The `runtime` provisioner
  must protect main and scope
  the GitLab signing key and password to `runtime-sign`. For GitLab
  `GITLAB_EPHEMERAL_RUNTIME=1` replaces that
  provisioner. Leave `PROVISION_RELEASE` unset. The harness protects `main`
  in an empty private project, installs an encrypted disposable Cosign key
  for `runtime-sign`, and verifies with a separate read-only registry grant.
  Jobs publish with GitLab's native token. Builders download the recorded
  CLI anonymously from the public scratch layer on the same instance and
  verify the private checkout's digest. In this mode you can replace
  `BUILDAH_IMAGE` with `BUILDAH_ARCHIVE`, `BUILDAH_ARCHIVE_SHA256` and
  `GITLAB_PROJECT_PUBLISHER=1` as for the capability probe.
  `TestGitLab_RuntimeRelease/gitlab` requires this disposable mode. It
  protects the signed request and annotated final tag, checks that the
  request published no version aliases and verifies the final job promoted
  the original signed digests to `v1.2.3`, `v1.2` and `v1` without rebuilding.
  To override the archive limit for the disposable runtime project only,
  set `GITLAB_PROJECT_CAPACITY` to an absolute, trusted local executable.
  It receives the numeric project ID and `owner/name` before the first
  push. A nonzero exit stops the trial. Use the
  [Forge Lab project recipe](../docs/live-runs.md) to verify the setting.
  Both `RUNTIME_IMAGE` and `SIGNER_IMAGE` need the CLI, Git and jq.
  The non-root `RUNTIME_IMAGE` also needs sha256sum, Trivy and Syft;
  `SIGNER_IMAGE` needs Cosign. To add the CLI to reviewed non-root bases, run
  `bash scripts/ci/engine-binary.sh build-checked amd64 /empty/context/forge-ci`
  from the frozen source root. Build `e2e/fixtures/runtime-job/Containerfile`
  twice with `/empty/context` as the context, `--network=none`, `--build-arg
  BASE=<pinned-base>` and `--build-arg ENGINE_SHA256=<recorded-amd64-sha256>`.
  Keep the resulting images separate and use their published digest pins.
  The scanner accepts the same Trivy cache and maximum age or mirror pair
  as the snapshot scenarios.

- **Cross-registry rollback:** Preflight `LAB_ENDPOINTS=forgejo,gitlab`.
  Set `FORGE_CI_E2E_PACKAGE_PUBLISHER` for Forgejo and
  `FORGE_CI_E2E_GITLAB_PROJECT_PUBLISHER=1` for the GitLab destination.
  Run `just live '^TestPromotion_CrossRegistry$'` and require
  `TestPromotion_CrossRegistry/forgejo-to-gitlab`. The test uses local Cosign
  and temporary registry logins. To use existing logins instead, omit both
  scoped settings, configure the local Docker keychain for both hosts and
  supply `REGISTRY_USERNAME` and `REGISTRY_PASSWORD_FILE` for Forgejo plus
  `STAGE_REGISTRY_USERNAME` and `STAGE_REGISTRY_PASSWORD_FILE` for GitLab.

- **GitLab cross-project rollback:** `TestGitLabPromotion_NamedStageMultiImageRollback`
  uses local Cosign and a native promotion job on the ordinary amd64 runner.
  Pin `GO_IMAGE` with Bash, curl and sha256sum. The harness protects `main`
  and provisions a separate destination registry grant for the
  `acceptance/stage-promotion` environment. It retries the failed job and
  rolls back with that first attempt's journal. For local operations,
  set `GITLAB_PROJECT_PUBLISHER=1` for separate expiring
  registry-only grants on the private source and destination projects.
  The harness signs in the source and checks both retained generations
  after rollback using each project's own login. Without this setting,
  provide a Docker keychain and one `REGISTRY_USERNAME` and
  `REGISTRY_PASSWORD_FILE` pair with registry access to both projects.

- **Fulcio:** `SIGNER_IMAGE` must include Cosign. `FULCIO_TRUSTED_ROOT` points
  to the lab's public Sigstore trusted-root JSON. To create it with Cosign 3,
  use the Fulcio URL from `forge-labctl targets explain` and the lab's
  public signing certificate (`pki/fulcio-ca.crt`), not the HTTPS CA bundle.
  The test commits this JSON to the scratch repository. Record its SHA-256
  with the lane inputs.

  ```sh
  cosign trusted-root create \
    --fulcio="url=$fulcio_url,certificate-chain=$fulcio_cert" \
    --out "$FORGE_CI_E2E_FULCIO_TRUSTED_ROOT"
  ```

  `FULCIO_IDENTITY` is the
  exact expected certificate identity (`{project}` expands to `owner/repo`).
  Append `/{project}/.forgejo/workflows/keyless.yml@refs/heads/main` to
  Forgejo's web URL or `/{project}//.gitlab-ci.yml@refs/heads/main` to
  GitLab's. Keep the double slash in the GitLab identity.
  The standalone CLI probe checks a job-signed blob, not a keyless release.

- **Private GHCR job image:** `LAB_ENDPOINTS=forgejo just ghcr`
  uses a private Forgejo scratch repo and the existing `PRIVATE_JOB_IMAGE`
  on GHCR. Set `GHCR_USERNAME` and `GHCR_PULL_TOKEN_FILE` to a dedicated
  read-only package credential. Choose an uncached linux/amd64 digest.
  The host checks anonymous denial before configuring the runner secret.

- **GitHub:** set `GITHUB_ORG_ID`. Inside `forge-labctl github run` the
  session provides `FORGE_LAB_GITHUB_CONTEXT`; an explicit `GITHUB_CONTEXT`
  takes precedence.

- **Shared GitHub blobs:** `just hosted '^TestGitHubArtifact_SharedBlobs$'`
  uses four Ubuntu jobs in one public scratch repository. Set `LAYER_REPO`,
  its full `ENGINE_REF` commit and matching digest-pinned `RUNTIME_IMAGE`.
  The upload action comes from `FORGE_CI_TEST_SOURCE`; the CLI comes from
  that published runtime. Require `TestGitHubArtifact_SharedBlobs/github`.

- **Hosted image transfer:** `TestGitHub_PublicParentPull/github` and
  `TestGitHub_PublicSourceImageConsumerPR/github` require `LAYER_REPO`,
  `ENGINE_REF` and `RUNTIME_IMAGE`. For the PR also supply the public
  single-platform GHCR `NANOLINTER_IMAGE` digest, absolute Docker
  `IMAGE_ARCHIVE`, and `IMAGE_SOURCE` and `IMAGE_CONFIG` hashes (64 lowercase
  hex digits each). The archive must contain the linux/amd64 Go flavor.
  Supply the producer's `IMAGE_REPO_ID`, `IMAGE_PACKAGE_ID`, `IMAGE_VERSION_ID`
  and a private `GHCR_PULL_TOKEN_FILE` for the session actor with only
  `read:packages`. Confirm public visibility on the retained `hanklankorg`
  package `<LAYER_REPO>/nanolinter-ci-go-<first 12 source digits>` before
  running. The controller checks metadata; image reads remain anonymous.

- **Private parent and package lifecycle:** select
  `TestGitHub_PrivateParentPull/github/pull` or `/restore`. Supply the same
  hosted layer and runtime pins, `GHCR_SCRATCH=1`, and `GHCR_CONTROLLER_FILE`
  (absolute private file, admitted actor, only `read:packages` and
  `delete:packages`, optionally `write:packages`). Restoration additionally
  requires `GHCR_RESTORE=1` and `write:packages`. The controller stays local.
  Separate Actions jobs publish a private two-platform fixture and pull it
  by digest with read-only package access. Restoration operates only on the
  package deleted in this trial. Cleanup confirms deletion before repository
  teardown. Use `hanklankorg` with private-by-default GHCR publication.

- **Hosted QA retry:** `TestGitHubPromotion_PostWriteRecovery/github` uses
  the private parent `pull` inputs and a pinned runtime with Cosign and jq.
  The seed job creates two generations of two synthetic images. An ephemeral
  Cosign key signs only in the signer step. After an injected post-write
  failure the controller checks both QA pointers, retries just the promotion
  job, restores both pointers using the original journal, then submits a
  changed attachment for refusal. This exercises the promotion commands
  directly; the downstream witness publishes no release.

- **Public fork refusal:** `TestHosted_ForkPrivateDependencies/github` reads
  an existing `hanklankorg` scratch PR while its fork still exists. Supply
  `FORK_REPO` (base repository name), `FORK_REPO_ID` (base ID), `FORK_PR`,
  `FORK_HEAD` (full commit), `FORK_RUN_ID`, `LAYER_REPO` and `ENGINE_REF`.
  The run must call one pinned Maven, npm or Gradle app build.

- **Public GitHub consumer PRs:** Run `just hosted '^TestGitHub_PublicConsumerPR$/^github$/^npm$'`
  and require `TestGitHub_PublicConsumerPR/github/npm`. Run `cargo`, `maven`
  and `maven-reactor` separately
  with the corresponding selector and required leaf. Set `FORGE_CI_TEST_SOURCE`
  to the clean, independently fetched public checkout matching `ENGINE_REF`,
  and `LAYER_REPO` to its published owner/repository. Record the harness
  commit separately. Pin the matching base `RUNTIME_IMAGE` and public
  Linux amd64 images: `NPM_IMAGE` (Node 26) with the JavaScript-TypeScript
  `NANOLINTER_IMAGE`, `CARGO_IMAGE` (Rust 1.99.1) with the Rust flavor, or
  `MAVEN_IMAGE` (Maven, JDK 25 and grep) with the Java flavor. Each build
  tests the PR head. Containerized builds run as `1001:0`. Check cache
  permissions as that user: Maven writes to `$HOME/.m2`, and `gradle-service`
  and both Android jobs write to `$HOME/.gradle`. Include grep in the Rust
  image for test results and in the Android image for failure diagnostics.
  npm and Cargo run offline. Both Maven leaves need Maven Central access
  and use the same pins. The reactor runs the packaged app with only its sibling
  library JAR present. No release provisioning is required.

  For `TestGitHub_PublicConsumerPR/github/gradle`, use the Kotlin
  `NANOLINTER_IMAGE` and the same public layer and runtime inputs. The build
  uses hosted Temurin 25 and the checksum-pinned Gradle wrapper from the
  harness. It needs access to Gradle distributions and Maven Central.
  For `gradle-service`, keep the Kotlin lint image and supply `MAVEN_IMAGE`
  for the JDK 25 container. This job uses the Gradle 9.8.1 wrapper.
  For `android` and `android-library`, use the Kotlin lint flavor and
  `ANDROID_IMAGE` pinned to the published linux/amd64 Android 35 runtime.
  Run each leaf separately. Allow 30 minutes per Android job and access
  to Google Maven, Maven Central and the Gradle 9.8.1 distribution.
  AGP 9.4.1 enables unit tests only for the tested build type (debug by
  default). Both modules enable release host tests explicitly. A successful
  aggregate `test` task alone does not prove that both variants ran:
  check the debug and release JUnit reports for both named greeting tests.

  Use the `cargo` pins for `cargo-workspace` (both CLI targets) and
  `cargo-container` (HTTP over loopback inside the Rust job). The latter
  builds a service executable, not an OCI image. The `npm` job checks
  routes on the built `.output/server.js`. For `go`, use the Go
  `NANOLINTER_IMAGE`. The hosted runner installs Go from the fixture's
  `go.mod` and runs vet, greeting tests and service route tests.

  Use `ios` with the core `NANOLINTER_IMAGE` for a quality-only Swift
  source change. Require `TestGitHub_PublicConsumerPR/github/ios`.
  This runs the review workflow with Swift lint skipped and no Xcode job.

  Use `meta` with the core `NANOLINTER_IMAGE` for the native shell
  consumer. It needs no build image. The `monorepo` leaf uses the same
  core lint image plus `MAVEN_IMAGE` and `NPM_IMAGE`. Select both with
  `just hosted '^TestGitHub_PublicConsumerPR$/^github$/^(meta|monorepo)$'`
  and require both full leaf names.

- **GitHub linked delivery:** select `TestGitHub_ConsumerLifecycle/github/public`
  or `TestGitHub_ConsumerLifecycle/github/private`. Set `LAYER_REPO` and
  `ENGINE_REF` to the approved published layer at the clean
  `FORGE_CI_TEST_SOURCE` HEAD. Pin `RUNTIME_IMAGE`, `RUNTIME_IMAGE_FULL`,
  `GO_IMAGE` and `NANOLINTER_IMAGE`. Supply `RELEASE_SSH_PUBLIC_KEY_FILE`,
  `COSIGN_PUBLIC_KEY_FILE` and an absolute `PROVISION_RELEASE`. After review
  and file snapshot verification the harness calls it with
  `github OWNER/REPO ID "" lifecycle`, passing only `PATH` and
  `FORGE_CI_E2E_REVIEWED_MERGE`. The provisioner independently checks the
  project, writers, reviewed tree and pins before granting a separate
  repository-only release writer and signing keys. See
  [the provisioning contract](internal/live/github_lifecycle.go). The private
  lane uses the local contract's `ReadPrivateArtifacts` for the newly created
  repository. Each private release asset must return 404 anonymously before
  its authenticated download. Public releases must download anonymously.
  For the public tag-only variant, select and require
  `TestGitHub_ConsumerLifecycle/github/meta-draft` with the same inputs.
  The provisioner must approve a Go snapshot using `.forge-ci/snapshot.yml`
  and a meta release using `.forge-ci/artifacts.yml`. The signed final tag
  must point to the reviewed merge. The draft must have no assets and its
  body must match `ReleasenotesTmp` from that run's `release-changelog` artifact.
  Select `TestGitHub_ConsumerLifecycle/github/meta-history` separately for a
  public, stable fileless release with the same tag and notes checks. The
  scratch repository must allow the controller to disable Actions while it
  pushes 600 empty commits in batches, then restore and verify the original
  Actions policy before pushing the reviewed workflow files.

- **Maven linked delivery:** `TestGitHub_MavenLifecycle/github/{public,private,scans}`
  uses the linked delivery inputs with `RUNTIME_IMAGE_JAVA` (Java 25) instead
  of `GO_IMAGE` and the Java Nanolinter image. Supply `GHCR_SCRATCH=1`,
  `GHCR_CONTROLLER_FILE` and a separate `GHCR_PULL_TOKEN_FILE` with only
  `read:packages`. All three use a private GHCR package. `scans` uses a
  public repository, requires `GITHUB_SCANS=1` and adds a repository-scoped
  `CODE_SCANNING_TOKEN` to the provisioner's responsibilities. It requires
  a processed analysis for the request tag and commit, even for zero findings.

- **GitHub SARIF:** Use `just hosted '^TestGitHub_SARIFUpload$'` with
  `LAYER_REPO` and `ENGINE_REF` set to the published repository and SHA.
  Require `TestGitHub_SARIFUpload/github` in the verdict. SARIF also needs
  `RUNTIME_IMAGE` and `NANOLINTER_IMAGE`. For direct API ingestion, run
  `just hosted '^TestGitHubSecurity_SARIFUploadAPI$'` with `FORGE_CI_TEST_SOURCE`
  pointing at the frozen checkout and require `TestGitHubSecurity_SARIFUploadAPI/github`.
  For private Code Scanning use `TestGitHubSecurity_PrivateSARIFUploadAPI/github`
  with `GITHUB_PRIVATE_SCANS=1` only where new private repositories have
  the feature enabled. An unavailable feature cannot pass this case.
  Both API cases build the local CLI and check a single alert and rejected
  upload without a published layer or runner.

- **GitHub prereleases:** `just hosted '^TestGitHubRelease_PrereleaseAPI$'`
  builds from `FORGE_CI_TEST_SOURCE`. Require both
  `TestGitHubRelease_PrereleaseAPI/github/public`
  and `TestGitHubRelease_PrereleaseAPI/github/private`. Both check that main
  and the annotated tag stay fixed even on refusal. Each publishes a beta
  in its own scratch repository and verifies retry behavior and asset bytes.

- **Signed drafts:** `just hosted '^TestGitHubRelease_SignedDraftRecovery$'`
  requires `FORGE_CI_TEST_SOURCE` and a local Cosign installation. Require both
  `TestGitHubRelease_SignedDraftRecovery/github/public` and
  `TestGitHubRelease_SignedDraftRecovery/github/private`. The CLI signs a
  commit-bound payload and its checksums locally with an ephemeral key and
  transparency disabled. The test starts recovery from an incomplete draft.
  For a real interruption, run `just hosted '^TestGitHubRelease_InterruptedDraft$'`
  and require `TestGitHubRelease_InterruptedDraft/github`. This needs a public
  scratch repository, an Ubuntu Actions runner and permission to cancel and
  rerun jobs. The producer uploads a commit-bound artifact on attempt one.
  The draft job stages one asset with its `contents: write` job token.
  The harness cancels that job after upload and reruns it by ID. The retry
  downloads the original artifact and compares it with the surviving draft
  asset. The harness checks both attempts and the unchanged artifact ID,
  digest and draft asset ID. In both tests the local CLI
  publishes the signed delivery twice. The tag object and main must stay
  fixed; the second publication must preserve release and asset IDs. A
  same-size payload change must be refused and the original downloads
  must still verify. Signing keys stay local.

- **Hosted builds:** Run
  `just hosted '^TestHostedBuild_Smoke$/^github$/^linux-amd64$'`. This requires
  `TestHostedBuild_Smoke/github/linux-amd64`, a frozen `FORGE_CI_TEST_SOURCE`,
  private scratch repository access and hosted Actions minutes. The test
  compares `hosted init` with the reviewed workflow, dispatches once and
  fetches that run. It saves both receipts and the ZIP under the evidence
  directory. Set `FORGE_CI_E2E_HOSTED_MACOS=1` and replace `linux-amd64`
  in both selector and required leaf with `darwin-arm64` or `darwin-amd64`
  for a Mac build. The same setting enables the separate Darwin PR smoke
  test `TestHosted_MacOSPullRequest` (formerly `TestHosted_MacOSLending`).

- **Public Darwin smoke only:** Leave `FORGE_CI_E2E_HOSTED_MACOS` unset. Set
  `FORGE_CI_E2E_PUBLIC_DARWIN_SMOKE=a7ded29b202bace1dc49a4125eca89cb158cd225`
  and use `just hosted '^TestHostedBuild_Smoke$/^github$/^public-darwin-amd64$'`.
  Require `TestHostedBuild_Smoke/github/public-darwin-amd64` for Intel, or
  substitute `public-darwin-arm64` in both places for Apple Silicon. This
  opt-in selects only public leaves; mixed opt-ins and unknown revisions
  fail. The frozen CLI's `hosted init` and example must match the pinned
  workflow digest from that public `hanklankorg/fci-forge-ci` revision.
  Only that workflow enters a fresh public scratch history. The test
  verifies visibility before push, at dispatch and on readback, then checks
  the same receipts, native executable and artifact as the private smoke.

## License

Code is licensed `EUPL-1.2 OR GPL-3.0-or-later`; documentation,
configuration and fixtures are `CC0-1.0`.
