# Workflow Architecture and Patterns

For workflow design rules, see [Workflow Design Policy](workflow-design-policy.md).
For the authoritative workflow inventory and direct-call contracts, see
[Components Reference](components.md).
For administrator-owned check enforcement and the consumer trust boundary, see
[Administrator check enforcement](admin-policy.md).

## Names

One set of names holds on GitHub, Forgejo and GitLab.

- **Words.** The three flows are the pull request, the snapshot and the
  release. A snapshot is what a build of a branch publishes; GitLab's own
  screens say merge request for the pull request.
- **A project's main workflows** are `pullrequest-workflow.yml`,
  `release-snapshot-workflow.yml` and `release-workflow.yml`, under
  `.github/workflows/` or `.forgejo/workflows/`. GitLab reads one
  `.gitlab-ci.yml`, which holds the pull request and snapshot includes; the
  release runs from a policy project.
- **A project's tests** are `test.yml`, or `test-<kind>.yml` where it has
  several.
- **Entry points** a project calls are `<flow>-orchestrator.yml`:
  `pullrequest-orchestrator.yml`, `release-snapshot-orchestrator.yml` and
  `release-orchestrator.yml`.
- **Building blocks** are `<verb>-<thing>`, such as `build-go`,
  `lint-nanolinter` and `generate-changelog`. GitLab's components
  `nanolinter`, `megalinter`, `build-gradle` and `check` keep their earlier
  names: a component's name is its default job name, which pipelines and
  policies refer to.
- **The jobs of a composed release** are `prepare`, `build` and
  `sign-and-publish`, in that order, with `preflight` before them where a
  project checks its request first.
- **Job display names** start with the stage: `Setup`, `Check`, `Prepare`,
  `Build`, `Images`, `Sign`, `Publish`, `Promote`, `Summary`, on every
  forge. The jobs of GitLab's snapshot child pipeline (`Snapshot: …`) are
  named for their group.

### Names that changed

A caller written for an earlier release renames these when it moves its pin.
GitHub and GitLab refuse an unknown input. A forge that does not would
leave an old name silently at its default: check a Forgejo caller by hand.

| Forge | Old name | New name |
| --- | --- | --- |
| GitHub | `forge-ci-binary-ref`, then `forge-ci-sha` | none: delete it, the `uses:` line pins the engine |
| GitHub | `container-image-repository` | `image-repository` |
| GitHub | `container-registry-user` | `registry-username` |
| GitHub | `promote-release-registry-username` | `registry-username` |
| GitHub | `changelog.config` | `changelog-config` |
| GitHub | `changelog.skipversionbump` | `changelog-skip-version-bump` |
| GitHub | `release.draft` | `release-draft` |
| GitHub | `release.attachartifacts` | `release-attach-artifacts` |
| GitHub | `release.requireallowlistedsigner` | `release-require-allowlisted-signer` |
| GitHub | `release.sboms` | `release-sboms` |
| GitHub | `release.signartifacts` | `release-sign-artifacts` |
| GitHub | `linters.swiftformat` | `linters-swiftformat` |
| GitHub | `linters.swiftlint` | `linters-swiftlint` |
| Forgejo | `publish-container-images` | `publish-containers` |
| GitHub, Forgejo | `registry-user` | `registry-username` |
| GitHub, Forgejo | `parent-registry-user` (also the `--parent-registry-user` CLI flag) | `parent-registry-username` |
| Forgejo, GitLab | `artifact-job-image-<family>` | `runtime-image-<family>` |
| Forgejo | variable `SNAPSHOT_ARTIFACT_JOB_IMAGE_<FAMILY>` | `SNAPSHOT_RUNTIME_IMAGE_<FAMILY>` |
| GitHub | `canonical-artifact-id`, `canonical-artifact-name`, `canonical-producer-run-id`, `canonical-producer-run-attempt`, `canonical-producer-engine-repository`, `canonical-producer-engine-commit`, `canonical-producer-result` | `canonical-delivery-json`, one JSON object |
| GitHub | `engine-repository`, `engine-commit` of `canonical-cli-bootstrap.yml` | none: delete them, the `uses:` line pins the engine |
| GitHub | secret `registry-password` of `release-snapshot-orchestrator.yml` and `publish-snapshot-npm.yml`, the npm token | `NPM_TOKEN` |
| GitHub | secret `container-registry-password` of `release-snapshot-orchestrator.yml`, and the OCI secret `registry-password` of `snapshot-images.yml` and the `release-images-*.yml` helpers | `IMAGE_REGISTRY_PASSWORD`; an old caller's `registry-password` is refused as an unknown secret, so an npm token never reaches the image registry |
| Forgejo | variable `FORGE_CI_REPOSITORY` | the `forge-ci-repository` input, now required |
| Forgejo | `forgejo-repo` of the `prepare-release` action | none: delete it; the engine reads the run's own repository |
| Forgejo | `version` of the `sbom-go` and `sbom-cargo` actions | `release-tag` |
| Forgejo | `assemble-release-dist` action | none: `sign-and-publish-release.yml` joins the release files and images in its `handoff` job |
| Forgejo | `registry` of the `registry-login` action, empty meant the server's host | the same input, now required |
| Forgejo | output `all-found` (`true`) of `verify-base-container-images.yml` | `found`: `all`, `none` or `some` |
| GitHub | `project-type` of `pullrequest-orchestrator.yml` | none: delete it; `nanolinter-image` names the flavour |
| GitHub | `project-type` of `release-snapshot-orchestrator.yml` (also the `--project-type` flag of `plan snapshot-release`) | none: delete it; the plan reads it from `artifacts.yml` |
| GitHub | secrets `npm-token`, `image-registry-password`, `registry-read-password`, `stage-registry-password`, `production-registry-password` | `NPM_TOKEN`, `IMAGE_REGISTRY_PASSWORD`, `REGISTRY_READ_PASSWORD`, `STAGE_REGISTRY_PASSWORD`, `PRODUCTION_REGISTRY_PASSWORD`: every workflow_call secret is UPPER_SNAKE, a name a repository secret can carry |
| GitHub | secret `CODE_SCANNING_TOKEN` of `validate-release-prerequisites.yml` | none: delete it; nothing there reads it |
| GitHub | `slsa-attestor.yml`, the experimental KMS provenance attestor | none: removed; it had no caller |
| GitHub | `publish-container.yml`, `promote-stage.yml` (and `container release-images direct-plan`) | none: call `release-orchestrator.yml`, which builds, signs and promotes the images |
| GitHub | variable `FORGE_CI_REPOSITORY` (GitHub Enterprise Server) | none: the bootstrap reads `job.workflow_repository`; GitHub Enterprise Server stops with exit 78 |
| GitHub | `forge-ci-repository` of `lint-megalinter.yml`, `lint-nanolinter.yml` and `pullrequest-quality-stage.yml` | none: delete it, the `uses:` line pins the engine |
| GitHub | output `serving-repository` of `resolve-forge-ci-bootstrap.yml` | `forge-ci-repository`, now the serving repository itself |
| GitHub | `image-plan-json`, `context-artifact`, `context-digest` of `release-images-build.yml`; `image-only`, `source-ref` of `release-images-sign.yml` | none: removed with the direct-call path; call `release-orchestrator.yml` |
| Forgejo | `release-images-path` of `sign-and-publish-release.yml` | none: the ledger is always `<artifact-path>/release-images.json` |
| GitLab | `engine-sha` (`release-jobs.yml`, `snapshot-image-jobs.yml`) | `forge-ci-sha` |
| GitLab | `request-allowed-signers` | `release-request-allowed-signers` |
| GitLab | `request-tag` (`publish-maven-central`) | `release-request-tag` |
| CLI | `--forge-ci-binary-ref`, `FORGE_CI_BINARY_REF` | `--forge-ci-sha`, `FORGE_CI_SHA` |
| CLI | `--release-version` (`release notes`, `report release`), `--release-tag` (`container release-images`), `--version` (`release sbom-bundle`, `release assemble`, `release resolve-metadata`, `release files {declare,import-goreleaser,manifest}`, `publish forge-packages android-release`, `sbom assemble --artifacts-config`); `RELEASE_VERSION`, `TAG_NAME`, and `VERSION` of those commands | `--tag`, `RELEASE_TAG` |
| CLI | `--release-tag` (`container prepare-kaniko-action --release-images`) | pass `--tag` explicitly; this command does not read `RELEASE_TAG` |
| CLI | `--release-commit`, `RELEASE_COMMIT` | `--release-sha`, `RELEASE_SHA` |
| CLI | `--release-repository`, `RELEASE_REPOSITORY` (`plan snapshot-release`, `report snapshot-release`) | the global `--repository` |
| CLI | `--plan` (container, snapshot-images and `plan gitlab-snapshot-pipeline` verbs) | `--image-plan` |
| CLI | `--enforce-lint` and the other `--enforce-<check>` flags | `--enforce <check>=true\|false`, repeatable |
| CLI | `--enforce-namespace`, `ENFORCE_NAMESPACE` | `--required-namespace`, `REQUIRED_NAMESPACE` |
| CLI | `--attempts` (`build go download`, `build cargo fetch`) | `--retry-attempts` |
| CLI | `--retry-delay-seconds` (`container manifest digest`, `toolchain install-mise-tools`), `MANIFEST_DIGEST_RETRY_DELAY_SECONDS`, `MISE_INSTALL_RETRY_DELAY_SECONDS` | `--retry-delay` (a duration: `15s`), `MANIFEST_DIGEST_RETRY_DELAY`, `MISE_INSTALL_RETRY_DELAY` |
| CLI | `release validate-tag`, `release validate-{assembly,dist,published,request}`, `release assembly` | `validate release-tag`, `validate {assembly,dist,published,release-request}`, `validate assembly` |
| CLI | `release validate-changelog`; `validate changelog --path` | `validate changelog --required`; `--changelog-file` |
| CLI | `validate tag format`, `validate pin-reachability` | none: removed |
| CLI | output `all_found` of `container base-images validate` | `found`: `all`, `none` or `some` |
| CLI | `--debug-allow-swap`, `FORGE_CI_PROC_SWAPS` | none: removed |
| CLI | `DIST_DIGEST` (`validate dist`) | `EXPECTED_DIGEST` |
| CLI | `DRAFT` (`release publish`, `validate published`) | `RELEASE_DRAFT` |
| CLI | `GIT_USER_NAME`, `GIT_USER_EMAIL` (`version commit-changelog-release`) | `COMMIT_AUTHOR_NAME`, `COMMIT_AUTHOR_EMAIL` |
| CLI | `MANIFEST_REF` (`container manifest digest`) | `IMAGE_REF` |
| CLI | `BASE_IMAGES_EXPECTED_SOURCE`, `BASE_IMAGES_EXPECTED_REPOSITORY` | `EXPECTED_SOURCE`, `EXPECTED_REPOSITORY` |
| CLI | `PACKAGE_SCOPE` | `SCOPE` |
| CLI | `SETTINGS_PATH` (`publish maven-central deploy`, `build maven metadata`) | `MAVEN_SETTINGS_PATH` |
| CLI | `ALLOWED_SIGNERS_PATH`, `ALLOWED_GPG_KEYS_PATH` (`validate allowed-signers`, `validate gpg-keys`) | none: pass `--path` |
| CLI | `PRUNE_DIRS`, `UPLOAD_DIST_PRUNE`, `UPLOAD_DIST_PATH` | none: pass `--prune-dirs` and `--dist-dir` |
| CLI | `--json`, `FORGE_CI_JSON` (global) | `--format json`, `FORGE_CI_FORMAT=json` |
| CLI | `REPOSITORY`, `CI_REPO`, `FORGEJO_REPO`, `FORGEJO_SERVER` on a runner | none: the runner's own names win; pass `--repository`, `--server-url` (another forge than the runner's needs `--server-url`) |
| CLI | `container base-images {child-base,root-base} <verb>` | `container base-images <verb>`; `--parent-base-json` selects a child stage |
| CLI | `--release-tag`, `--recipe-sha`, `--runtime-target` (`container base-images plan`, `fetch-inputs`, `build`, `publish`), `--retry-attempts` (`plan`, `fetch-inputs`, `build`) | none: removed |
| CLI | `--repository` (`container package-retention`, `setup parent-pull`) | `--image-repository` |
| CLI | `--forge` (`setup parent-pull`) | the global `--provider` |
| CLI | `container login` with no registry (meant `ghcr.io`), or a registry taken from `--server-url` | none: pass `--registry` or `CONTAINER_REGISTRY` |
| CLI | `--ref` (`container manifest digest`) | `--image-ref` |
| CLI | `--output-ledger` (`container release-images import`) | `--output` |
| CLI | `--output-key`, `OUTPUT_KEY` (`platform checkout`, `resolve-ref`, `stage-public-key`) | none: the outputs keep their fixed names |
| CLI | `--json-output-key`, `--json-field` (`report stage-result`) | `--artifact-field`, into the `artifacts-json` output |
| CLI | step output `registry-user` of `container release-images plan` | `registry-username` |
| CLI | `--engine-sha` (`plan gitlab-snapshot-pipeline`) | `--forge-ci-sha` |
| CLI | `--plan` (`sbom assemble`) | `--config-plan-json` |
| CLI | `--plan-json` (`version bump-plan`) | `--prepare-stage-plan-json` |
| CLI | `--name` (`sbom assemble`, `sbom build`), `--name-override` (`build gradle-android run`); `BINARY_NAME` | `--artifact-name`, `ARTIFACT_NAME` |
| CLI | `--sign-method`, `--sign-key` (`sbom assemble`) | `--method`, `--key` |
| CLI | `PLATFORM` (`sbom assemble --platform`) | `IMAGE_PLATFORM` |
| CLI | `--build-types`, `BUILD_TYPES` (`report status prerequisites`) | `--artifact-build-types`, `ARTIFACT_BUILD_TYPES` |
| CLI | `--workspace` (`validate restricted-profile`, `container runtime-images validate-cli`) | `--root` |
| CLI | `--destination` (`platform extract-archive`; `platform stage-public-key`) | `--output-dir`; `--output` |
| CLI | `--validate-only` (`build gradle export-publications`, `container release-images publish`, `publish maven-central deploy`, `publish maven-central snapshot`) | `--dry-run` |
| CLI | `container release-images cleanup`, `rollback`, `container base-images cleanup` deleting by default | they preview; pass `--dry-run=false` to delete |
| CLI | `--prune-dirs false`, `--enabled false` (`release gather-exports`, `plan release-exports`), `--cache false` (`toolchain setup-mise-env`), `--offline true` (`policy nanolinter`) | bool flags: `--flag` or `--flag=false`; a separate value is no longer read |
| CLI | `SETUP_CACHE` (`toolchain setup-mise-env`) | none: pass `--cache` |
| CLI | `--path` (`release prepare-dist`, `release assemble-dist`), `--release-images-path` (`release assemble-dist`) | `--dist-dir`, `--ledger` |
| CLI | `--output` (`release assemble`) | `--assembly` |
| CLI | `--sign` (`release sbom-bundle`) | `--sign-artifacts` |
| CLI | `--git-commit-gpgsign` (`release gpg import`) | `--git-commit-sign` |
| CLI | `--registry` (`publish npm deploy`, `validate-version`, `write-npmrc`); `REGISTRY` (`write-npmrc`) | `--npm-registry`, `NPM_REGISTRY` |
| CLI | `--value` (`config expand-sboms`), `--artifacts-file` (`config validate`) | `--sboms`, `--file` |
| CLI | `--release-draft` (`plan release`) | `--draft` |
| CLI | `--changelog` (`version commit-changelog-release`), `--changelog-path` (`version render-changelog`) | `--changelog-file` |
| CLI | `--target-branch`, `TARGET_BRANCH`, `--has-maven-central-signing-key` (`validate prerequisites`) | `--branch`, `BRANCH`, `--has-release-gpg-private-key` |
| CLI | `RELEASE_REQUEST_SHA` (`validate release-request --expected-commit`) | none: pass `--expected-commit` |
| CLI | `GPG_SIGNING_KEY`, `GPG_SIGNING_PASSWORD`, `GPG_SIGNING_FINGERPRINT` (`release gpg sign-packages`) | `GPG_PRIVATE_KEY`, `GPG_PASSPHRASE`, `GPG_FINGERPRINT` |
| CLI | `--signing-certificate-base64`, `--provisioning-profile-base64`, `--xcconfig-base64`, `--export-options-base64`, `--cert-passphrase-file` (`build xcode-ios run`) | none: set `IOS_SIGNING_CERTIFICATE_BASE64`, `PROVISIONING_PROFILE_BASE64`, `XCCONFIG_BASE64`, `EXPORT_OPTIONS_BASE64`, `IOS_SIGNING_CERTIFICATE_PASSPHRASE` |
| CLI | `--export-options-var`, `EXPORT_OPTIONS_VAR` (`build xcode-ios run`) | none: removed |
| CLI | `--keystore-base64-file`, `--secrets-base64-file` (`build gradle-android run`); `--private-key-file` (`publish appstore prepare-credentials`); `--credentials-file` (`publish google-play validate-credentials`); `--username-file`, `--password-file` (`publish maven-central bundle`, `snapshot`, `wait`); `--passphrase-file` (`publish maven-central sign-publication`); `--private-key-file`, `--passphrase-file` (`release gpg import`, `gpg sign-packages`, `sbom-bundle`, `sign`) | none: set the env var each named as its default (`ANDROID_KEYSTORE_BASE64`, `SECRETS_PROPERTIES_BASE64`, `APP_STORE_CONNECT_API_PRIVATE_KEY_BASE64`, `GOOGLE_PLAY_SERVICE_ACCOUNT_JSON`, `MAVEN_CENTRAL_USERNAME`, `MAVEN_CENTRAL_PASSWORD`, `GPG_PRIVATE_KEY`, `GPG_PASSPHRASE`) |
| CLI | `report release` per-job result flags read from env (`SETUP_RESULT`, `PLAN_RESULT`, `REQUEST_RESULT`, `RELEASE_TAG_RESULT`, `CREATE_RELEASE_RESULT`, `SIGN_IMAGES_RESULT`, `PROMOTE_*_RESULT`, `PROMOTE_LADDER`, `*_STAGE_RESULT`, `*_STAGE_RESULT_JSON`, `BUILD_STAGE_PLAN_JSON`, `PUBLISH_STAGE_PLAN_JSON`) | none: pass the flags |
| CLI | `FORGE_CI_REPOSITORY` (`release publish-self-runtime-cli --allowed-repository`) | none: pass `--allowed-repository` |
| CLI | `build gradle\|maven\|npm run --validate-dependencies-only` | none: removed |
| CLI | `container attest --base-ref/--base-digest`; `base-images cleanup --shared-core-images-json`; `build --scan-severity/--build-args/--secrets/--cache-push`; `ledger validate --allow-empty`; `package-retention --repository-prefix/--recent-tags`; `runtime-images plan --metadata-root`; `runtime-images promote\|sign --tag-prefix`; `setup-image-builder --storage-root/--container-tmpdir`; `snapshot-images build-artifact --from-artifact` | none: removed |
| CLI | `platform dependency --allow-missing-output`; `request-runner --ttl-minutes`; `resolve-ref --remote-url`, `REMOTE_URL` | none: removed |
| CLI | `publish appstore prepare-credentials --private-keys-dir`, `PRIVATE_KEYS_DIR`; `publish maven-central bundle\|wait --wait-timeout` | none: removed |
| CLI | `release assemble --release-files-dir/--release-artifacts-dir`; `release checksums --release-artifacts-dir`; `release files manifest --project-name`; `release provenance --external-parameters-json` | none: removed |
| CLI | `report publish forge-packages --registry-name`; `report status prerequisites --project-types/--publish-to` | none: removed |
| CLI | `toolchain expose-mise-tools\|install-changelog-renderer\|setup-mise-env --bin-home`, `TOOLCHAIN_BIN_HOME`; `toolchain install-mise --dest-dir`, `MISE_INSTALL_DEST_DIR` | none: removed; tools go to `$HOME/.local/bin` |
| CLI | `validate artifact-signature --public-key`, `PUBLIC_KEY`; `validate published --asset` | `--public-key-file`; none |
| CLI | `version commit-changelog-release --commit-message-file/--commit-body-path/--signed`; `tag-release --signed`; `render-changelog --commit-body-path/--commit-message-file`; `derive-release --resolve-release-request/--revision`; `generate-snapshot --container-tag`; `TAG_RELEASE_SIGNED`, `COMMIT_MESSAGE_FILE`, `COMMIT_BODY_PATH` | none: removed |
| A fork's own pipeline | variable `RUNTIME_IMAGE_NAMESPACE` | `FORGE_CI_IMAGE_NAMESPACE` |
| A fork's own pipeline | variable `FORGE_CI_REPOSITORY` (Self Runtime Container) | `FORGE_CI_PRERELEASE_REPOSITORY` |

Names that stay apart, on purpose: `runs-on` on GitHub and Forgejo and
`runner-tags` on GitLab are each forge's own word for its own mechanism.
GitHub's `release-sboms` and `release-sign-artifacts` belong to that
workflow's `release-` group; a build's `enable-build-sbom` and Android's
`enable-signing` switch other things. Forgejo's `dist-digest` is the unsigned
hand-off digest, `release-dist-digest` the signed one.

A fork's `self-release.yml` now reads the release branch from the
`RELEASE_BRANCH` variable; unset, it is the default branch.

## Pull Request Workflow Architecture

Primary high-level entry point: `pullrequest-orchestrator.yml`

The pull request flow follows the same control-plane pattern as release and snapshot:

1. `compose-pr-plan`
2. `execute-quality-stage`

The PR plan carries project and base-branch context, policy flags, and the
quality-stage target plan.
The quality stage owns lint/security fanout. Its **PR check results** job
normalizes job outcomes, uploads `ci-results-pr-quality`, and writes the
GitHub overview from the same local result. Blocking findings still fail the
job that found them. Unselected checks are omitted from the overview.

```mermaid
graph TD
    A[Pull Request Created/Updated] --> B[pullrequest-orchestrator.yml]
    B --> C[compose-pr-plan]
    C --> D[pullrequest-quality-stage.yml]

    D --> N[nanolinter]
    D --> G[megalinter]
    D --> L[swift-lint]
    N --> S[PR check results]
    G --> S
    L --> S

    style A fill:#a7c080,stroke:#5c6a4a,color:#2b3339
    style B fill:#e69875,stroke:#9d5c41,color:#2b3339
    style C fill:#e67e80,stroke:#9d4f50,color:#2b3339
    style D fill:#83c092,stroke:#5c856a,color:#2b3339
    style G fill:#83c092,stroke:#5c856a,color:#2b3339
    style N fill:#83c092,stroke:#5c856a,color:#2b3339
    style S fill:#7fbbb3,stroke:#5a8a82,color:#2b3339
```

### What contributors see

For the Go examples, a blocking quality finding turns the job that finds it
red, even if the project tests pass:

| Forge | Open the failing job | Where to see the outcome |
| --- | --- | --- |
| GitHub | **Quality checks** → **Nanolinter** | The scan log and findings. **PR check results** is an overview, not a gate. |
| Forgejo | **Quality checks** | The lint log. **PR check results** also lists **Verify release isolation** and **Build and test**, and is posted as the pull request's one comment. |
| GitLab | **Quality checks** | The job log and SAST report. **Build and test** and **Build Go artifacts** are separate jobs; pipeline status is the gate. |

On GitHub, look at the setup jobs first if checks never start. Invalid
pins and canonical artifact verification errors fail in setup, not in the
linter. Unselected engines can appear as skipped jobs in Actions but do not
clutter the overview. If an expected check was skipped, result normalization
fails and the reporting job tells you where to find the error.

### PR stage responsibilities

- `pullrequest-orchestrator.yml` owns PR order and plan handoff
- `pullrequest-quality-stage.yml` owns check fanout, result normalization, and reporting
- leaf `lint-*` and `security-*` workflows stay focused on one check each

Across forges, **Quality checks** means the configured lint and security
plan and **Build and test** the project's own build and tests; a project
without a build names its jobs for what they check, such as **Check
scripts**. Forgejo keeps **Verify release isolation** as a separate blocker
and writes **PR check results** as an overview and one comment. GitLab uses
its native pipeline status and finding reports, and its Nanolinter component
posts the overview as one comment unless `pr-comment: false`.

### Checks of your own

Forge CI owns only the jobs inside its own call. It places no limits on what
else your workflow runs, on any forge. A check it cannot run goes in a job of
your own beside the call, with your project's own commands: tests, a formatter
that needs your installed dependencies, an API compatibility check, a link or
spelling check of a built site. The same holds for a release: a step Forge CI
does not take, such as moving a shared npm dist-tag, is a job of your own that
`needs` the release call. Require your own jobs as status checks beside the
Forge CI ones.

### Stage Result Contract

Each stage workflow ends with `forge-ci report stage-result`, which turns the
stage plan and its jobs' results into one result JSON:

```json
{
  "version": 1,
  "stage": "build|dev-build|prepare|publish|dev-publish|pr-quality",
  "result": "success|failure|cancelled|skipped",
  "ran": true,
  "targets": {
    "target_name": "success|failure|cancelled|skipped"
  }
}
```

A target the plan does not run is `skipped`. A planned job with no record, or
with a status the CLI does not know, counts as a failure. The stage is
`failure` if any target failed, `cancelled` if one was cancelled and none
failed, `skipped` (with `ran: false`) if nothing ran, and `success` otherwise.
The reporter's exit code is not the verdict: a gate must read the result JSON.

`report stage-result` takes the job results from `--job-results` (the
workflow's `toJson(needs)`) or from explicit `--result` pairs, and refuses to
run with neither. It writes `<stage>-result.json` under `CI_RESULTS_DIR`
(default `.ci-results`).

### Release Workflow Architecture

Primary high-level entry point: `release-orchestrator.yml`

The workflows below are helpers the orchestrator calls; you can also call
them directly. [Components Reference](components.md) lists them.

The release runs in stages:

1. `resolve-bootstrap` admits the pinned engine commit and images, and
   `canonical-cli` builds the run's `forge-ci` from that commit
2. `parse-config` validates the signed `release-request/vX.Y.Z` ref and reads
   the configuration
3. `validate-prerequisites`
4. `execute-prepare-stage` creates the final `vX.Y.Z` tag
5. `validate-release-tag` checks the final tag the prepare stage pushed
6. `execute-build-stage` checks out that final tag
7. `execute-publish-stage` checks out that final tag
8. `sign-images`, then `promote-images`, one call that promotes to
   `release` and, for a stable release, climbs dev → staging → production;
   `create-release` runs from the published build evidence
9. `release-summary` joins release creation and all promotion outcomes

The orchestrator controls the order. Preparation, build and publish fan out
one layer lower, in `release-prepare-stage.yml`, `release-build-stage.yml`
and `release-publish-stage.yml`.

```mermaid
graph TD
    A[Signed Tag Push: release-request/vX.Y.Z] --> B[release-orchestrator.yml]
    B --> C[parse-config]
    C --> D[validate-release-prerequisites.yml]
    D --> E[release-prepare-stage.yml: create vX.Y.Z]
    E --> F[release-build-stage.yml]
    F --> G[release-publish-stage.yml]
    G --> H[release-create-github.yml]
    G --> J[sign-images]
    J --> L[promote-images: release, dev, staging, production]
    H --> I[release-summary]
    L --> I

    style A fill:#a7c080,stroke:#5c6a4a,color:#2b3339
    style B fill:#e69875,stroke:#9d5c41,color:#2b3339
    style C fill:#e67e80,stroke:#9d4f50,color:#2b3339
    style D fill:#e67e80,stroke:#9d4f50,color:#2b3339
    style E fill:#d699b6,stroke:#93647c,color:#2b3339
    style F fill:#a7c080,stroke:#5c6a4a,color:#2b3339
    style G fill:#83c092,stroke:#5c856a,color:#2b3339
    style H fill:#83c092,stroke:#5c856a,color:#2b3339
    style I fill:#7fbbb3,stroke:#5a8a82,color:#2b3339
    style J fill:#a7c080,stroke:#5c6a4a,color:#2b3339
    style K fill:#d699b6,stroke:#93647c,color:#2b3339
    style L fill:#e69875,stroke:#9d5c41,color:#2b3339
```

### Release Stage Responsibilities

- `release-orchestrator.yml` owns release order, policy handoff, and top-level stage readability
- `release-prepare-stage.yml` owns version-bump fanout and prepare-stage result normalization
- `release-build-stage.yml` owns build fanout and build-stage result normalization
- `release-publish-stage.yml` owns publish fanout and publish-stage result normalization
- `release-create-github.yml` owns release-file assembly, SBOM bundle creation, checksums, signing, and platform release upload
- leaf `build-*` and `publish-*` workflows stay focused on one ecosystem or destination each

Release assets are named by their basename alone: two final assets with the
same name fail the release rather than overwrite each other.

### Stable and prerelease policy

All three forge release layers use `release-policy`:

| Value | Accepted signed requests |
| --- | --- |
| `stable` (default) | `release-request/v1.0.0` |
| `stable-prerelease` | Stable requests and versions such as `release-request/v1.0.0-beta.2` or `release-request/v1.0.0-rc.1` |
| `fork:WORD` | Only a fork's own builds, `release-request/vX.Y.Z-WORD.N`, released as stable; see [Keeping a fork small](forgejo.md#keeping-a-fork-small) |

The signed version decides whether a release is a prerelease; the policy
only admits it, except that `fork:WORD` makes the fork's `-WORD.N` builds
stable releases, marked latest. Their images get only the version tag: image
steps read the version as SemVer does, so no `latest` image tag moves.
Invalid policies, malformed versions and build metadata are refused. Keep
the policy in trusted workflow configuration: GitLab takes it from the
external release policy, and Forgejo must pass the same value to the prepare
and sign/publish workflows.

Prereleases use the same declared builds, signing backend, checksums, SBOMs
and provenance as stable releases. They are immutable numbered releases, not
rolling snapshots: matching published content is a retry success; conflicting
content is refused. Draft publication remains an independent setting.

Notes are cumulative from the preceding stable release, so beta tags do not
truncate the eventual stable notes. Prerelease images use version-specific
tags; stable aliases and the GitHub stage-promotion ladder are not advanced.

GitHub and Forgejo set their native prerelease flag. GitLab has no equivalent
flag: the release notes identify the prerelease, and version-specific download
links must be used. Its native latest-release permalink is date-based and can
point at a beta. Forge CI does not alter timestamps to hide this difference.

Destination compatibility is checked before release preparation. Prereleases
cannot target Google Play's production track; testing tracks remain available.
iOS prereleases are refused. Mutable Maven `-SNAPSHOT` versions cannot enter immutable package
publication; ordinary beta/RC Maven versions are supported.

### Image Promotion Ladder

The shared native lifecycle produces a verified image checkpoint and independently
retained digest. Final promotion precedes sequential named stages:

1. `release` publishes final and moving tags in the build repository.
2. `dev` moves `:stage-dev` after final promotion.
3. `staging` waits on the configured staging environment.
4. `production` waits on the production environment and may set
   `stage-repo` for a sovereignty/cross-registry destination. Named stages retain
   immutable destination tags; `release` forbids destination overrides.

Every rung verifies the candidate digest before and destination digest after the
copy. Same-repository copies use the in-process OCI client. Cross-repository or
cross-registry copies use the same client, carry the signatures and attestations
attached to the digest (OCI referrers and cosign tags), preserve the source
repository path under the destination prefix, and require destination registry
credentials. Each rung retains a journal and attempts journal-bound rollback on
failure. See [shared image promotion and recovery](github-release-images.md).

### Snapshot Release Workflow Architecture

Primary high-level entry point: `release-snapshot-orchestrator.yml`

The snapshot release flow follows the same lighter control-plane pattern:

1. `setup-snapshot`
2. `execute-snapshot-build-stage`
3. `execute-snapshot-publish-stage`
4. `snapshot-images.yml` after artifact builds, alongside package publication
5. `snapshot-release-summary`

The snapshot path skips release creation and signing. Declared containers publish
by default; `publish-containers: false` is the explicit opt-out. Source-only and
container-only configurations are accepted. There is no implicit root
Containerfile discovery for snapshots. Package SBOM generation defaults to `none`
and is selected with `sboms`; image SBOMs follow container policy independently.

**Idempotent NPM publishing:** Snapshot versions are content-addressed (`{base}-snapshot-{branch}-{sha}`), so the same commit always produces the same version string. The `publish-snapshot-npm.yml` workflow checks the registry before publishing and skips with a warning if the version already exists. This makes re-runs safe: the pipeline succeeds without attempting to overwrite an immutable package.

```mermaid
graph TD
    A[Caller run by hand] --> B[release-snapshot-orchestrator.yml]
    B --> C[setup-snapshot]
    C --> D[release-snapshot-build-stage.yml]
    D --> E[release-snapshot-publish-stage.yml]
    D --> G[snapshot-images.yml]
    G --> F[snapshot-release-summary]
    E --> F[snapshot-release-summary]

    style A fill:#a7c080,stroke:#5c6a4a,color:#2b3339
    style B fill:#e69875,stroke:#9d5c41,color:#2b3339
    style C fill:#e67e80,stroke:#9d4f50,color:#2b3339
    style D fill:#a7c080,stroke:#5c6a4a,color:#2b3339
    style E fill:#83c092,stroke:#5c856a,color:#2b3339
    style F fill:#7fbbb3,stroke:#5a8a82,color:#2b3339
```

#### Snapshot container contract (all three forges)

`forge-ci container snapshot-images` owns planning, artifact production, context
validation/restoration, image builds, publication and collection. The logical
branch is explicit, including manual
developer-branch selection; resolve it once and build from the frozen source SHA.
Container tags always include a hash of the original branch, even when its
normalized name is unique, and end in lower-case `-snapshot`:
`1.2.3-feature-login-<branchhash>-a1b2c3d-snapshot`.
This avoids normalized-branch collisions; package version conventions are unchanged.
Architecture staging tags may append `-amd64` or `-arm64` to that final image tag.

Native `linux/amd64` and `linux/arm64` builds stage OCI layouts without registry
publication credentials. Each exported layout is scanned in the full runtime
image, with `scan-severity`, before publication, which waits for **all**
planned builds and scans and verifies the complete platform set. There is no
consumer switch to skip this scan;
administrator policy controls whether recognized findings block, while
operational and identity errors remain blocking.
`enable-analyzed-container-sbom` independently selects image
SBOM generation. Snapshots never update stable aliases or enter promotion.

#### What a snapshot takes from the declaration

A snapshot reads the declaration the release reads, `.forge-ci/artifacts.yml`
unless the caller names another file. A project keeps one declaration: the
snapshot takes what the declaration builds and leaves out what only a release
does.

| In the declaration | In a snapshot |
| --- | --- |
| `artifacts`, with their ecosystem settings | Built as declared, with the snapshot version: where an image takes them (`from`), and as [snapshot files](#snapshot-files) when the caller sets `publish-files` |
| `containers`: `container-file`, `context`, `target`, `platforms`, `build-args`, `from`, `image-name`, `tag-suffix`, `scan-severity`, `enable-analyzed-container-sbom` | Taken as declared |
| `sign`, `git-signing` | Left out: a snapshot image is unsigned, signing `NONE` in the plan, whatever method signs the release |
| `containers[].enable-slsa` | Left out: a snapshot image has no provenance attestation |
| `containers[].extract` | Left out: binaries taken from an image are a release's files |
| `artifacts[].publish-to`, `artifacts[].require-authorization` | Left out: a snapshot creates no release, tag or release notes and publishes no release package; package snapshots are the caller's `publish-*` inputs |
| `containers[].build-secrets` | Refused when the snapshot is planned, with the container named: a snapshot builds branch code and receives no secret. Such a declaration gives no image snapshot. A declaration with one such container and one without gives no image snapshot at all; set `publish-containers: false` to keep its [snapshot files](#snapshot-files) |

Leaving the signing out changes nothing for the release, which plans and
checks its signing from the same file. A snapshot image
cannot stand in for a release image either: its tag ends in `-snapshot`, it
has no signature or attestation for a release-time verification to accept,
and it moves no stable alias. A caller that wants no snapshot images from a
declaration with containers sets `publish-containers: false`.

#### Snapshot files

A project that releases files and no image has nothing in a registry after a
snapshot. With `publish-files: true` the snapshot route keeps the built files
of its declared artifacts where a user can fetch them: as an artifact of the
run that built them. The input is `false` by default on all three forges.

| | |
| --- | --- |
| What is kept | Every declared artifact that Go, Cargo, Maven, Gradle or npm builds outside an image, built once with every declared platform. Of a Maven or Gradle build the jars of every module's build directory (`target/`, `build/libs/`), found as the release finds them, each under its module's path |
| What is left out | A `container` or `meta` artifact, which builds no file |
| What is refused | A declaration with another artifact that builds files (`gradle-android`, `xcode-ios` and the like): the plan fails and names the artifact before anything is built, images included, as a plan does for an image that takes an artifact no snapshot can build. Set `publish-files: false` for such a declaration |
| Name | `<artifact>-<version>-snapshot-<branch>-<short commit>`, for example `my-cli-1.4.0-snapshot-feat-login-0a1b2c3`. Every character of the branch other than a letter, digit or `-` becomes `-`, and one at either end is dropped, so `fix_x.01.y` is `fix-x-01-y` and the version is valid semver; on Forgejo and GitHub after the caller's `artifact-name` and `-files-`, by default `snapshot-images-files-my-cli-1.4.0-snapshot-feat-login-0a1b2c3` |
| Content | The built files and `snapshot-files.json`, a receipt with the source commit and branch, the snapshot version, `"signing": "NONE"` and the size and SHA-256 of each file |
| Kept for | 7 days, then the forge deletes it |
| Fetched by | Readers of the run, for 7 days: whoever may read the repository's runs on the forge. It is no public download unless the runs are public |

Per forge:

| Forge | Where | Job |
| --- | --- | --- |
| Forgejo | Run artifact of the `snapshot-images.yml` run | `files` |
| GitLab | Job artifact in the snapshot child pipeline, below `snapshot-files/<artifact>/` | `Snapshot: files <artifact>` |
| GitHub | Workflow artifact of the run, the files below `<artifact>/` | `build-files` |

How a reader of the run fetches the files. Each recipe finds the run of a
commit or branch, downloads the bundle and checks every file against the
receipt. The artifact is named `<artifact-name>-files-<name>`, where
`<artifact-name>` is the caller's input (`snapshot-images` by default) and
`<name>` the name in the table above; on GitLab the job carries the
artifact's name instead. The recipes need `curl`, `jq`, `unzip` and
`sha256sum`.

**Forgejo**, version 16 or later, which serves the two artifact endpoints
below; on older versions, download from the run's page. The token is
an access token with the `read:repository` scope of a user who may read the
repository's Actions; a public repository on an instance that serves its API
to anonymous readers needs none, so leave the header out there.

```bash
FORGE=https://forgejo.example.com REPO=owner/project WORKFLOW=test-snapshot-files.yml
SHA=$(git rev-parse origin/feat/login) # the commit the caller ran on
auth="Authorization: token $FORGEJO_TOKEN"
# The newest run of the caller's workflow file on that commit. A caller that
# snapshots another branch than the one it runs on is found by the commit it
# ran on; the receipt names the commit that was built.
run=$(curl -fsS -H "$auth" "$FORGE/api/v1/repos/$REPO/actions/runs?workflow_id=$WORKFLOW&head_sha=$SHA&limit=1" | jq -er '.workflow_runs[0].id')
curl -fsS -H "$auth" "$FORGE/api/v1/repos/$REPO/actions/runs/$run/artifacts" |
  jq -r '.[] | select(.name | startswith("snapshot-images-files-")) | "\(.id) \(.name)"' |
  while read -r id name; do
    curl -fsS -H "$auth" -o "$name.zip" "$FORGE/api/v1/repos/$REPO/actions/artifacts/$id/zip"
    unzip -q "$name.zip" -d "$name"
    (cd "$name" && jq -r '.files[] | "\(.sha256)  \(.path)"' snapshot-files.json | sha256sum -c -)
  done
```

**GitLab.** The token is a personal, project or group access token with the
`read_api` scope of a member who may read the project's pipelines, in the
`PRIVATE-TOKEN` header. `REF` is the ref the snapshot pipeline ran on, which
is the policy's and need not be the branch it snapshots; `NAME` is the
declared artifact's name. For a commit, find its pipeline with
`GET /api/v4/projects/<id>/pipelines?sha=<sha>` and follow the note below
the recipe.

```bash
GITLAB=https://gitlab.example.com PROJECT=group%2Fproject REF=main NAME=my-cli
auth="PRIVATE-TOKEN: $GITLAB_TOKEN"
# The files job of the newest successful pipeline on the ref; GitLab looks in
# the child pipeline after its parent.
curl -fsS -H "$auth" -o "$NAME.zip" "$GITLAB/api/v4/projects/$PROJECT/jobs/artifacts/$REF/download?job=Snapshot:%20files%20$NAME"
unzip -q "$NAME.zip"
(cd "snapshot-files/$NAME" && jq -r '.files[] | "\(.sha256)  \(.path)"' snapshot-files.json | sha256sum -c -)
```

For one pipeline rather than the newest, list the child pipeline's jobs with
`GET /api/v4/projects/<id>/pipelines/<child id>/jobs`, take the id of
`Snapshot: files <name>` and download
`GET /api/v4/projects/<id>/jobs/<job id>/artifacts`; the child's id is the
`downstream_pipeline.id` of `GET /api/v4/projects/<id>/pipelines/<id>/bridges`.

**GitHub.** `gh` signed in as a user who may read the repository, or a token
with read access to its Actions in `GH_TOKEN`; GitHub serves no artifact
anonymously, a public repository's included.

```bash
REPO=owner/project BRANCH=feat/login WORKFLOW=release-snapshot-workflow.yml
# The newest successful run of the caller's workflow file on the branch; for
# a commit, replace --branch "$BRANCH" with --commit <sha>.
run=$(gh run list --repo "$REPO" --branch "$BRANCH" --workflow "$WORKFLOW" --status success --limit 1 --json databaseId --jq '.[0].databaseId')
gh run download "$run" --repo "$REPO" --pattern 'snapshot-images-files-*' --dir snapshot-files
for bundle in snapshot-files/*/*/; do
  (cd "$bundle" && jq -r '.files[] | "\(.sha256)  \(.path)"' snapshot-files.json | sha256sum -c -)
done
```

`WORKFLOW` is the caller's own workflow file, and the branch or commit the
one that workflow ran on. On every forge the receipt's `source_sha` is the
commit the files were built from; compare it with the commit you expect
before using them: `jq -r .source_sha snapshot-files.json`.

Snapshot files and snapshot images are independent: a declaration with both
gives both, and one with artifacts alone needs no `image-repository` and no
registry credential.

The files are unsigned, like snapshot images, and cannot stand in for a
release: they are not a release, a tag or a package, their name and version
carry `snapshot`, they have no signature, checksum file or provenance for a
verification to accept, and they expire. The receipt is integrity
information from the job that built the files, not a signature.

The job that builds the files runs the project's build, so it holds no
registry, release or signing secret: the engine starts the build with an
allowlisted environment, as it does for an image's artifacts, and the forge's
own run token only fetches the source and stores the artifact in the same
run. Nothing is written outside the run, so a snapshot file cannot overwrite
a release file. Opted-in private dependencies get the read-only dependency
credential, as in any snapshot build.

The build is the declared one, so an artifact whose `sboms` include the
`build` layer has its Build SBOM generated, on every forge; the bundle keeps
the built files and the receipt, not the SBOM. On GitHub and GitLab the
runtime image carries the generators. On Forgejo the job installs the pinned
Go or Cargo generator itself, see
[forgejo.md](forgejo.md#snapshots).

#### Snapshots on GitHub

The root orchestrator calls `snapshot-images.yml` after the artifact builds,
with their frozen commit and `use-build-artifacts: true`, so the images reuse
the same run's uploads. Its snapshot inputs:

| Interface | Purpose |
| --- | --- |
| `publish-containers` | Boolean, default `true`; `false` opts out |
| `publish-files` | Boolean, default `false`; `true` keeps [snapshot files](#snapshot-files), built by their own job |
| `image-repository` | Optional base OCI repository; defaults to `<registry>/<owner>/<repository>` |
| `registry-username` | Optional registry username; defaults to the GitHub actor |
| secret `IMAGE_REGISTRY_PASSWORD` | Optional OCI credential; GHCR uses the GitHub token when omitted |
| output `container-images-json` | The collected image inventory, with source, platforms and digest refs |

Called on its own, `snapshot-images.yml` takes a required `branch` and
optional `source-sha`, `image-repository`, `registry` (default `ghcr.io`),
`registry-username`, secret `IMAGE_REGISTRY_PASSWORD`, and the `runtime-image-go`,
`-java`, `-node` and `-rust` toolchain images. Without `source-sha` it
resolves the branch once; with it, it builds that commit and keeps the branch
for naming. Its `use-build-artifacts` defaults to `false`, so it builds the
artifacts the images need itself. A declaration with no container, or
`publish-containers: false`, gives an empty inventory.

#### Automatic artifact-first inputs

When an image takes a built artifact (`from`), the snapshot builds that
artifact first with the same Go, Cargo, Maven, Gradle JVM or npm builder and
settings a release uses, at the snapshot version and the frozen commit.
[Forgejo](forgejo.md#snapshots) and [GitLab](gitlab.md#snapshots) schedule
these builds on their own; reusing a same-run build is an override. The
engine checks every built file against its recorded size, SHA-256 and mode
before it places it in the build context, and refuses a file outside the
planned paths. Container-first compilation stays in the Containerfile.

An npm producer yields exactly one packed tarball, whose `name` and `version`
must match the committed `package.json`. The engine unpacks it (the tarball's
`package/` root dropped) and verifies the files under the isolated
`<context>/.forge-ci/snapshot-inputs/<name>`, where the inventory owns them.
Right before each image build, `build` lays the verified files over the
context root with their recorded bytes and modes, where the release image jobs
lay the unpacked package, so the same Containerfile serves release and snapshot
and copies the package's files by their package paths: `COPY dist/ /app/`, and
`COPY package.json /app/` when the runtime needs it. Package files replace
checkout files of the same path, `package.json` among them, as in a release;
an image takes one npm package, since two would both carry `package.json`.

See the [container snapshot example](../examples/container-snapshot/).

## Release Branch and Maintenance Releases

Every production release is anchored to a protected release branch so `forge-ci`
can verify that the `release-request/v*` tag sits at that branch's HEAD
(`--require-head`) and push the signed release commit (`CHANGELOG.md` and
planned version bumps) onto it.

- **Default branch:** `branch` (GitHub `release-orchestrator.yml`) and
  `release-branch` (Forgejo `prepare-release.yml` and GitLab `release`) are
  optional. Left empty, preflight resolves the repository's default branch
  (`github.event.repository.default_branch`,
  `forgejo.event.repository.default_branch`, or `$CI_DEFAULT_BRANCH`), validates
  that it is non-empty and a valid Git branch name, and fails fast if none is
  present.
- **Maintenance branches (e.g. `release/1.x`):** Create and protect
  `release/1.x` from the `v1.x` tag, commit `branch: release/1.x` (GitHub) or
  `release-branch: release/1.x` (Forgejo/GitLab) once in that branch's release
  workflow, and push signed `release-request/v1.x.y` tags at `release/1.x`'s
  HEAD.
- **Maintenance release notes and `CHANGELOG.md`:** `git-cliff` (and
  `git-chglog`) walks only commits reachable from the maintenance branch's HEAD,
  so patch release notes include only changes merged or cherry-picked onto
  `release/1.x` with no leakage from `main`. The signed release commit updates
  `CHANGELOG.md` on `release/1.x` (each release line owns its own changelog
  history; `main` is not modified).

