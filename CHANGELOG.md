# Changelog

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.0.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [0.96.7] - 2026-12-17

### Changed

- Trigger runtime container PR builds only on container/bootstrap changes
- Gate PR test and black-box jobs behind ENABLE_PR_TESTS
- Upgrade Go to 1.27.5 and blackbox x/crypto to v0.62.0
- Upgrade forge-lab-contract to v0.96.2
- Upgrade pinned tools and Go dependencies
- Refresh recorded delivery binary checksums
- Document unified self-pipelines, workflows, and testing evidence
- Unify self-pipelines, CLI engine, workflows, and guards
- Extract live E2E harness into standalone module
- Extract blackbox suite into standalone parallel module

### Fixed

- Avoid distro cargo shadowing and Git-version-specific double gpgsig
- Install libxml2-utils for xmllint in PR lint job
- Point pre-monorepo blackbox grader fallback to squashed tree
- Bump klauspost/compress to v1.20.2 in blackbox and e2e
- Harden adapter resilience and satisfy golangci-lint

## [0.96.6] - 2026-12-11

### Added

- Add HTTP 429/5xx transport and retry resilience
- Support arbitrary UIDs in gitlab create-release and SSH tests
- Support node-gyp addons in node runtime and empty xcode-version
- Support inline --public-key and --sha256 in stage-public-key
- Add PromoteAndVerifyBaseImages stage orchestrator
- Add in-process release sign-stage verb

### Changed

- Satisfy cyclop and wsl_v5 in test files
- Inline stage wrappers and non-container bootstrap
- Format build/go.go and fix markdown lint findings
- Default macOS runner to xcode-27
- Upgrade node runtime image to Node 26 LTS (26.13.1)
- Use stage-public-key in base-image-lifecycle promote and authenticate
- Reuse published image repo as read-only Buildah cache
- Push per-arch staging layouts by digest without arch tags
- Standardize Sigstore bundle sidecars to .sigstore.json
- Inline changelog jobs into prepare and release workflows
- Make container promotion stage ladder opt-in
- Allow repo-scoped sub-repositories via image-name
- Consolidate public container SBOMs into Images: publish
- Inline sbom-cargo and sbom-go into publish stages
- Inline PR quality stage and release prerequisites
- Build runtime images on release-request tags
- Default releases and snapshots to image CLI
- Satisfy golangci-lint and gofmt on untouched files

### Fixed

- Download Maven from archive.apache.org with Central fallback
- Retry transient signing errors with exponential backoff
- Allow web/SPA npm tarballs without JS entrypoint
- Expect stage ladder tags only when ladder is enabled
- Align cosign bundle suffix to .sigstore.json
- Pass -DskipITs alongside -DskipTests in release and publish
- Sort dependency files by path in dependencyFilesAt
- Stabilize fork CLI dry-run, gradle probe, and orphaned cargo test
- Upgrade golang.org/x/net to v0.64.0 and x/crypto to v0.60.0

### Removed

- Remove legacy canonical-cli-bootstrap build mode
- Remove duplicate standalone base-image workflows

## [0.96.4] - 2026-12-09

### Changed

- Type

### Fixed

- Run create-release when execute-build-stage is skipped

## [0.96.2] - 2026-12-09

### Added

- Address review findings on simplification branch

### Changed

- Reclaim runtime-cli and runtime-evidence artifacts
- Refresh binary checksums after rebase
- Fold PR restricted-profile check into quality summary
- Gate no-op release jobs and trim unneeded full runtime pulls
- Drop unused release test-selections override
- Link setup fork in guide and note runtime push race
- Improve fork onboarding flags, checks and next steps

### Fixed

- Pass prepare-image in Forgejo image-planning examples

## [0.96.1] - 2026-12-09

### Added

- Support tag-scoped candidate deletion for external OCI registries
- Add forge-ci setup fork for Forgejo and GitLab overlays
- Add artifact delete and clean intermediate layouts
- Add in-memory ssh-signing-key forge verification command
- Support optional non-security release settings in artifacts.yml
- Add --dry-run and consumer-defaults pin moves to pin

### Changed

- Refresh binary checksums and generated CLI docs
- Check SSH signing key and author in prerequisites
- Default GitHub release branch to repository default branch
- Bump gommitlint to 0.94.9 and nanolinter to 0.94.20
- Deduplicate and parallelize base-layer fetches
- Satisfy strict golangci-lint and yamlfmt checks
- Align ADR-0003 verbs, group hosted, flatten subgroups, sync docs
- Move GitLab summary and snapshot checks into Go
- Replace cache toggle with isolation and collapse mise setup
- Modularize justfile into just/live.just
- Decouple embedded docs from reproducible binary hash

### Fixed

- Preserve caller artifact in sign-and-publish cleanup
- Accept earlier-attempt canonical CLI receipts on reruns
- Check pool gaps up front and scope hosted Kaniko platform
- Sync Forgejo release workflow fixtures with examples
- Allow prepare-image on prepare-release plan job
- Isolate step-env test from runner repository vars

## [0.96.0] - 2026-12-08

### Added

- Support site-wide HTTPS tool mirror base URL

### Changed

- Pin the verified hosted source and scan coverage
- Format runner preparation and lending scripts
- Refresh checksums for hosted build changes
- Separate lender dispatch and artifact verification
- Share target and toolchain validation for macOS
- Verify source and transfer inputs at their boundary
- Align hosted commands with engine contracts
- Integrate platform-aware runner lending and hosted builds
- Refresh binary checksums
- Guide hosted builds and snapshot releases
- Dispatch and verify GitHub-hosted builds
- Prepare verified native macOS builds
- Record runner plugin images
- Lend Forgejo runners by platform
- Simplify restricted-egress image scanning
- Integrate restricted-egress scanning with reviewed workflows
- Capture restricted-egress scanning and release work
- Record reproducible Linux binary checksums
- Keep Go formatting in the resolved check plan
- Clarify the explicit Kaniko release tag
- Regenerate the CLI reference
- Clear the lint in the API base fix
- Pin the matching black-box contract suite
- Separate the deferred close in the API root test
- Name every workflow_call secret in UPPER_SNAKE
- List the round's remaining renames and removals
- Accept one environment name per release setting
- Take the container-first release tag as --tag
- Gofmt the registry tests
- Declare Go formatting as a blocking check
- List the removed slsa-attestor workflow among the renames
- Take the Android release tag as --tag
- List this round's breaking CLI and output renames
- Take --allowed-branch from the command line
- Name the login registry with --registry
- Replace TAG_NAME with RELEASE_TAG
- Take --prune-dirs and the dist dir from flags
- Run the round-aligned suite with a swapfixture engine
- Drop dead run-target bindings and exports
- Keep the swap reader private and the tests tag-true
- Use --tag for assembly and metadata resolution
- Name the GPG secrets as the engine reads them
- Report base-image verification as found only
- Name the handoff job, not the deleted action
- Take --allowed-repository from the command line
- Name the release tag --tag and RELEASE_TAG everywhere
- Resolve scan and command scratch roots consistently
- Say where GitHub anchors GPG trust
- Name the pre-release repository variable for its use
- Name the pinned layer commit after forge-ci-sha
- Name the snapshot image variables after the inputs
- Drop the TAG_NAME and GPG_KEY_ID env nothing reads
- Take the snapshot release repository from --repository
- Clear the lint the round-two fixes left
- Name the snapshot image env after runtime-image
- Consume the release ledger at its handoff path
- Drop dead guard exemptions and duplicate parent parsing
- Read one env name per GPG secret in sign-packages
- Rename --release-commit to --release-sha
- Name the prepared release tag RELEASE_TAG only
- Quote the launcher's values with %q
- Make the run directory with livetest.LiveRunDir
- Resolve the scratch root once at the command
- Resolve timestamps and temp roots at the boundary
- Resolve home and config paths at the command boundary
- Simplify reporting and remove stale internal scaffolding
- Share one snapshot build verb shape
- Drop the FromArtifact seam of BuildArtifact
- Resolve ~/.local/bin at the command
- Read the xcode xcconfig and export options from env
- Rename --enforce-namespace to --required-namespace
- Name the assemble prefix --artifact-name
- Drop input fields only tests set
- Move release validate-tag to validate release-tag
- Read the image platform from IMAGE_PLATFORM
- Gofmt two guard tests
- Name consume-canonical-cli's engine inputs forge-ci-*
- Pin component examples by @PIN_FORGE_CI_SHA
- Drop unused secret-file flags
- Replace root and child verbs with base-images
- Resolve repository and server as global run facts
- Name image repositories --image-repository
- Drop the global --json alias
- Take enforcement settings as one --enforce flag
- Write step outputs under fixed names only
- Drop --expected-registry that restates ghcr.io
- Default snapshot-images collect --receipts-dir
- Default validate signing-key --key to env://COSIGN_KEY
- Derive release job outcomes from declared outputs
- Infer snapshot project types from artifacts.yml
- Retire direct image publish and promote workflows
- Default release-publisher to github-cli
- Infer PR checks without a project-type input
- Give each workflow input concept one name
- Pass the canonical delivery as one JSON input
- Require the forge-ci-repository input
- Admit the canonical delivery in one action step
- Run local acceptance through a Go launcher
- Plan child inputs and release handoffs in Go
- Make demo checkouts in Go
- Check release settings and assemble the signed handoff
- Name directory and output flags by the house convention
- Make true/false string flags bool flags
- Take the forge of setup parent-pull from --provider
- Share one retry flag pair across commands
- Name the plan each plan flag reads
- Read each env var under one flag name
- Gather the release checks under one validate tree
- Preview every command one way, with --dry-run
- Centralize installer pins and shell conventions
- Hide --no-sign and drop validate pin-reachability
- Describe every flag
- Include every GitLab component at the engine commit
- Take the engine from the workflow pin alone
- State how trial settings take several images
- Clarify lifecycle prerequisites

### Fixed

- Refuse live preflight and log recent runs on wait timeout
- Mark preflight admission and retain shared release images
- Bind release image planning to prepare-image and fixtures
- Replay GitLab release evidence with the tag flag
- Avoid buffering layers and rewriting verified parents
- Run image plan checks in the admitted job image
- Bind consumer dispatch observations to the pushed commit
- Apply the planned native image timestamp
- Protect bundled files from permissive umasks
- Prevent world-writable checkout files
- Verify the bootstrap bundle and preserve its build scratch
- Exercise package cleanup deadlines with simulated time
- Separate runner observations from workflow checks
- Require HTTPS and bind job receipts
- Enforce worker and evidence boundaries
- Harden bootstrap and verify runner lifecycle
- Drain publish credentials in the snapshot fixture
- Stage airgap scan reports in a private temp root
- Build Trivy workflow checks with the Linux harness
- Reject ambiguous scans and report only current outputs
- Sign only files produced by the current assembly
- Give custom-images.sh the runner's FORGEJO_SERVER_URL
- Read the runner API override on a GitHub runner only
- Read the release tag of plan release from RELEASE_TAG only
- Name GH_TOKEN where package-retention needs a token
- Send job and package tokens only to the job server API
- Render the engine into development templates
- Follow the swapfixture candidate and the TAG_NAME removal
- Pass signer-image to prepare in the CLI testdata
- Align signing probes and repository fixtures
- Bind package-retention credentials to the right forge
- Align generated demo workflows with command contracts
- Read the metadata token as the other API calls do
- Refuse every policy tag as a publication branch
- Close the swap-protection bypass from the environment
- Preserve run logs and align runner input fixtures
- Make the stray project path test able to fail
- Isolate demo inputs and prepared-run checks
- Prove deletions preview by default on a real registry
- Contain launcher state and recover interrupted trials
- Keep the hand-off directories unpruned explicitly
- Require the registry input of registry-login
- Hold the distro-package GPG key under one name
- Select the target from native forge variables only
- Refuse a package registry target off the job's project
- Pass the token probe's server as --server-url
- Require runs-on when planning release images
- Quote the descriptor directory in the lock-leak check
- Publish the auth file login wrote
- Refuse a runtime publication branch named like an alias
- Pass the release tag as given to the Maven publishers
- Resolve the job home through jobuser in setup and xcode
- Refuse container login without a registry
- Resolve the run target once and remove redundant pins
- Validate prepared runs and preserve launcher failures
- Take the release per-job overrides from flags only
- Stamp the build scan with the build's own epoch
- Isolate trial checkouts and verify lock cleanup
- Tidy release fixtures and parallelize schema checks
- Make the shared tool directory in TestMain
- Keep three tests off the host HOME and temp
- Tighten release checks and remove obsolete flag scaffolding
- Stop reading setup-mise-env --cache from SETUP_CACHE
- Take each --enforce value whole
- Name both event commits in the request-sha refusal
- Resolve release tags through the release tag chain
- Refuse unknown keys in release-images-with
- Plan release images directly from their inputs
- Name forge-ci-repository in the registry signer smoke
- Name the image registry secret image-registry-password
- Upload release assets to the selected repository
- Read the GitLab manifest project from CI_PROJECT_PATH
- Take the login registry only from --registry
- Resolve the job repository from its native runner
- Bind release-request-sha to the event commit
- Take the prepared tag without a ref-name fallback
- Read pull request numbers consistently across commands
- Check clean-build boundaries from Go
- Drop the --debug-allow-swap bypass
- Take iOS signing material from files, not argv
- Require the scanner install to stop on failure
- Match uidmap as one package in the Buildah image
- Validate prepared image IDs with container.ValidDigest
- Validate package credentials before checkout
- Validate container users and pass step values via env
- Take two images and refuse a comma-separated list
- Name the demo contract in use in the revoke hint
- Give the snapshot engine checkout its pin's object format
- Reuse pod proc mount for nested readiness
- Omit default sysctls for nested readiness
- Clean private rootless Buildah storage
- Use the pinned Syft from the job image
- Correct lifecycle builds and release diagnostics
- Resolve r3 baseline findings

### Removed

- Delete env and secrets no step reads
- Remove unused changelog and tag references
- Delete exports only tests called
- Delete the callerless assemble-release-dist action
- Remove prepare-release forgejo-repo overrides
- Remove unused build, release and validation options
- Delete the uncalled slsa-attestor workflow

## [0.95.0] - 2026-12-03

### Added

- Add a capped exponential backoff
- Add advisory restricted-profile checks
- Support scoped Medium preflight
- Add forge-ci pin to move a consumer's pin

### Changed

- Temporarily skip the self-release gate
- Require the published suite for releases
- Regenerate checksums for rebased retries
- Give hello-go-service a GitLab release build
- Take event=lifecycle in just demo
- Complete the Contract v8 Kubernetes cutover
- Refresh checksums after live fixes
- Configure the rootless Buildah job image
- Pin the suite matching the CLI surface
- Record checksums after the non-root default
- Drop the forced 65532 user from GitLab self-build and trials
- Run as a non-root user by default
- Give GitHub container jobs the runner's user
- Record checksums after the restricted-pool fixes
- Fill a Forgejo consumer's runtime images
- Run on OpenShift restricted pools
- Run the build jobs on the container pool
- Derive the settings from Checks
- Record checksums for the shared-path cleanup
- Check CI calls and one forge-ci pin
- Let --working-dir alone choose the project

### Fixed

- Discover GitLab-only consumer pins
- Revoke GitLab demo comment credentials
- Cancel an interrupted run only once its next job runs
- Build again when a base image registry is unreachable
- Wait out a minute-long outage in tool downloads
- Retry GitHub job log fetches and name lost evidence
- Read the GitLab release include on tags only
- Scope a lab demo to its own forge
- Run the Forgejo lifecycle as a demo
- Run the GitLab and GitHub lifecycles as demos
- Reject null GitLab routing job entries
- Verify the exact GitLab Kaniko registration
- Carry the admitted GitLab builder tag into release policy
- Adopt Contract v8 and route GitLab Kaniko by profile
- Honor digest-pinned Buildah job images
- Clean incomplete archives and report blocked runs
- Check lab headroom before image preparation
- Build rootless in the Buildah job image
- Build with umask 022
- Build Java and Go releases in the runtime images
- Build with the image's Go when go.mod names it
- Let profiled pools decide the demos' job user
- Send image builds to the build pool
- Run ssh without a passwd entry
- Work on non-root pools
- Run as any UID in group 0
- Link compares on the repository's own forge
- Port the ledger scenarios to release-images
- See the GitLab release script and signer in RUN BY
- Give each pinned checkout its pin's object format
- Scrub every credential the GitLab layer guards

### Removed

- Delete container build --mode push-by-digest
- Delete 29 commands the shared paths replaced

## [0.94.8] - 2026-12-01

### Changed

- Dispatch preflight modes from one switch and a table
- Record checksums for the lint fixes
- Split the bump plan into its steps
- Split preparing a live directory into its steps
- Split resolving and publishing a live image
- Split the GitHub cells run into its steps
- Name repeated strings by what they mean
- Separate statements as wsl requires
- Gofmt the files the format gate refuses
- Record checksums for the refactors on the new main
- Run the hosted GitHub cells from Go
- Prepare a live directory from Go
- Publish the live job images from Go
- Create the GitHub trial evidence directory in Go
- Leave forge package type checks to the deploy command
- Write and join the version patches in the engine
- Refresh suite coverage and pin guidance
- Use standard cloning and parsing helpers
- Use the domain platform parser directly
- Share Go and Cargo artifact discovery
- Share operation defaults and name resource limits
- Record checksums for the runtime layer order
- Copy the templates and engine after the tools
- Record checksums for the attempt and tool-failure fixes
- Pin the black-box suite to its release-readability tests
- Fold release promotion and changelog calls
- Open release summaries with the verdict
- Name release jobs by one stage vocabulary

### Fixed

- Settle the remaining small golangci findings
- Log the web address of each awaited Forgejo run
- Let the live harness read the embedded default
- Accept a server URL with a trailing slash in every preflight
- Run package retention on the layer's verified engine
- Drop the blob-stage tree check on an unreachable commit
- Standardize test names by area and behavior
- Name runtime signing failure cases
- Simplify helpers and compare restored blob contents
- Install jq where the bootstrap runner has none
- Drop conflict leftovers from the 0.94.7 section
- Class an unread tool failure as a tool failure
- Publish layouts of any attempt of the run
- Drop an unused gosec directive from the headroom test
- Refuse a full round without disk headroom
- Give the snapshot diagnostic its registry password
- Refuse a lane run its credential cannot last
- Ask GitLab again for a pipeline list it left unanswered
- Read an unset admin setting from the embedded policy

### Removed

- Remove redundant export forwarding
- Remove redundant image plan forwarding

## [0.94.7] - 2026-11-30

### Added

- Add the final GitHub stage and hosted image evidence
- Add resolved image plans and private parent fetch

### Changed

- Record checksums for the trivy and signing fixes
- Pin the black-box suite to its 2026-11-29 main
- Let GitHub cells take the lint images the prepare pulled
- Order and space the engine rerun report for lint
- Record checksums for the layout metadata error
- Record checksums for the GitHub kaniko path fix
- Build each GitHub cell's settings in one helper
- Run one visibility of the GitHub cells
- Record checksums for the layout help fix
- Keep run logs for 5 days
- Record checksums for the GitLab scan report fix
- Record checksums for the GitLab export fix
- Record checksums for the npm SBOM fix
- Record checksums for the review fixes
- Record the swap, stage pointer and command changes
- Build bootstrap images for the pool's architectures
- Install image tools from release binaries
- Update mise to 2026.11.14
- Post the PR check results comment by default
- Record checksums for the two small fixes
- Name the current contract and how to prepare it
- Pin forge-lab-contract v0.95.2
- Show how to add a scenario and recover a killed run
- Update forge-lab-contract to v0.95.0
- Check engine checksums in Forgejo and GitLab self-builds
- Record checksums for the rewritten tip
- Make release runs readable
- Build the Forgejo signer and job images as custom images
- Retire record-release-image
- Run GitHub release images through build, sign and promote
- Describe and plan GitHub release image jobs
- Publish runtime images through the shared publisher
- Sign release images under per-image evidence controls
- Build every forge's images on the shared path
- Restore producer artifacts and plan image contexts
- Build base stages per lifecycle call and architecture
- Pass opt-in build secrets to release image builds
- Admit a scan severity threshold on every forge
- Promote release images to named stages with aliases
- Leave base layers out of layouts and mount them at push
- Record the trivy databases in scan evidence
- Move Forgejo release images onto shared build and publish
- Retire the legacy plan, ledger and validate paths
- Update nanolinter to 0.94.16
- Update gommitlint to 0.94.5

### Fixed

- Retry every failed tool download
- Keep the runner's OIDC token for keyless image signing
- Say why a trivy scan failed
- Log a GitLab without the findings API, not not-covered
- Keep a failed engine build's job logs before its rerun
- Rerun a failed engine build whole, not its failed jobs
- Say which layout metadata disagrees, and why
- Say why hosted image evidence could not be kept
- Give every hosted GitHub trial an evidence directory
- Give GitHub kaniko builds relative output directories
- Verify every GitHub release image with the checkpoint oracle
- Give the workspace demo GitHub tag variants
- Start no GitHub cell once the checkout moves
- Lint hello-ios with the core Nanolinter flavor
- Refuse a job image missing from local storage
- Say where release image layouts may go
- Write one GitLab scan report a publication
- Name the Forgejo cargo image repository without jq
- Hold the scratch default branch at main
- Build the Forgejo cargo layouts from the workspace
- Give the export commands the registry user
- Install the SBOM tool without install scripts
- Show image signing and final promotion in the summary
- Stop passing the Cosign key to the publish stage
- Include platforms in the base input id
- Name each promotion journal per publication
- Upload container scans to Code Scanning again
- Keep the run's CLI for 2 days
- Refuse branch names that are release aliases
- Refuse image contexts without build output
- Move image release tags only forward
- Write the stubs parallel tests run under ForkLock
- Write stubs under ForkLock to avoid ETXTBSY
- Skip consumer dev-tool installers by default
- Hold only called workflows to explicit needs gates
- Raise the release archive cap to 1024 MiB
- Read a consumer's release files at the consumer bound
- Seed a GitHub engine history before pushing HEAD
- Refuse GitHub container images without a Cosign signer
- Avoid overflow at the maximum backoff
- Bound cleanup and honor probe cancellation
- Select endpoints with LAB_ENDPOINTS on Contract v0.95.3
- Register every scenario one way
- Hold the lab contract lock for the run
- Create scratch repositories through the lab lifecycle
- Fail the checksum check without a build or record
- Run final sequence variants side by side
- Report preinstalled buildah without undefined helper
- Adopt final-engine blob stage regressions
- Adopt final-engine blob evidence regressions
- Drive the hosted final sequence from the entry tests
- Make hosted recovery acceptance rerun-aware
- Gate consumer trials on scope, auth and warm handoff
- Cover final stage roots, sequence and native evidence
- Cover final source, variables, release and artifacts
- Cover final cleanup and package cleanup
- Cover hosted image evidence, outputs and signatures
- Verify hosted image outputs and restore checkpoints
- Describe the hosted recovery workflow and its jobs
- Own base reuse campaigns and admin inputs in trials
- Require observed GitLab acceptance, reports and reuse
- Share one lab cosign key and base route across trials
- Explicitly write pinned promotion tags
- Keep promotion evidence when a transfer fails
- Validate combined lifecycle and publication fixes
- Check engine checksums in CI, not in unit tests
- Record the built engine in strict behaviour sandboxes
- Use scoped subjects in pin reachability fixtures
- Build the release signature helpers on Linux only

### Removed

- Remove a package version a killed run left before a release
- Remove the unused architecture cache
- Remove the commands the shared path replaced

## [0.94.5] - 2026-11-24

### Added

- Add release-policy fork:WORD for a fork's builds

### Changed

- Refresh binary sums
- Take a fork's release policy from its tags
- Write from a local checkout, by tag or commit
- Name the fork policies a tag list holds
- Name the parent fetch verbs fetch-inputs
- Fold setup-buildah into setup-image-builder
- Rename runtime-publication to runtime-images
- Call an organization's copy of Forge CI a fork
- Give a fork its defaults example
- Tell own pipelines by trigger, not a name list

### Fixed

- Never follow a link out of the exported tree
- Report a Forgejo Buildah trial without a build pool
- Let a fork release itself on Forgejo
- Write the borrowed-objects file through the stage root

### Removed

- Remove snapshot-images context
- Remove base-images freshness and import
- Remove the layout input commands
- Remove image push, manifest push and verify
- Remove ref canonical, name and platform
- Remove six helpers no workflow calls

## [0.94.4] - 2026-11-24

### Changed

- Refresh binary sums
- Record the checksums of this tree
- Skip a regex example in the link check
- Keep GitLab merge request runs as demos
- Match the isolation rules and token scope
- Let package-retention.yml delete when asked
- Say what a build's code can see of DEPENDENCY_ secrets
- Check the caller's release isolation in prepare
- Check the caller's release isolation in the orchestrator
- Say why an image should not rebuild the artifact
- Take the layer's binary from the runner's cache
- Cache verified crate downloads without Node
- Give each input one name on all forges
- License a mirror's mise.lock
- Take the release repository from the remote
- Run the black-box suite for pull requests
- Hold a mirror's own entry points to the examples
- Name the project's job Build and test
- Post PR check results as one comment
- Take Forge CI from the pinned runtime image on PRs
- Compact the overview and list the change's commits
- Post PR check results as a request comment
- Simplify pull request checks and report per forge
- Update gommitlint to 0.94.3
- Update nanolinter to 0.94.13
- Clear the linter findings in the existing code

### Fixed

- Separate releases with a blank line
- Close three ways past the secret job check
- Allow pinned third-party actions without secrets
- Shape release fixtures for the isolation check
- Clean staging in the lifecycle
- Tighten release job and image rules
- Hold release workflows to the isolation rules
- Rewrite only the CI wiring of a consumer
- Push a GitLab consumer's tree as committed
- List only consumer-callable units under RUN BY
- Keep the lint checkout's modes closed

## [0.94.3] - 2026-11-20

### Changed

- Consolidate verified native base lifecycles
- Update gommitlint to 0.94.1
- Bootstrap source builds and document opt-in self-release
- Fetch verified parents directly on native builders

### Fixed

- Retry artifact file uploads with bounded backoff
- Explain anonymous and scoped parent pull denials
- Strengthen release read-back and scenario admission
- Bind publication to reviewed full branch refs
- Validate author settings before release side effects
- Retain publication authority across builder cleanup
- Normalize helper URLs and bound artifact finalization

## [0.94.2] - 2026-11-18

### Fixed

- Publish runtime images on GitHub release publication

## [0.94.1] - 2026-11-18

### Changed

- Disable tests for initial rel
- Pin the squashed black-box main
- Initial commit


<!-- generated by git-cliff -->
