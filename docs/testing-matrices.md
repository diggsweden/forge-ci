# Testing matrices

The [scenario sources](../e2e/tests/live/) define what each test checks.
Listing a target does **not** mean it passed. See the [run ledger](testing-evidence.md)
for results at specific revisions and [Live runs](live-runs.md) for commands,
prerequisites and evidence needed to claim a result.

## Current scenarios

- [Repository access and review](#repository-access-and-review)
- [Artifacts and runners](#artifacts-and-runners)
- [Security and release controls](#security-and-release-controls)
- [Packages and development builds](#packages-and-development-builds)
- [Releases, snapshots and promotion](#releases-snapshots-and-promotion)
- [Hosted GitHub](#hosted-github)

For the limits of each claim, start with [Migration gaps](#migration-gaps).
The [migration audit](#scope-of-the-migration-audit) maps retired checks
to current assertions and tracks outstanding work.
`TestCleanup` is a maintenance operation. Do not count it as scenario coverage.

### Repository access and review

| Scenario | Target | Evidence checked |
|---|---|---|
| `TestPreflight` | Forgejo, GitLab | Contract and authenticated API access |
| `TestWebURLs_ResolveOnEveryForge` | Forgejo, GitLab | Anonymous release and packages links from CLI output, negative controls and attachment bytes on an existing release |
| `TestRepository_ObjectFormatRoundTrip` | Forgejo, GitLab | Public and private SHA-1 and SHA-256 checkout, annotated tag object and bytes distinct from later main; GitLab metadata uses API authentication |
| `TestPR_QualityGate` | Forgejo, GitLab | PR or MR run for the fixture head |
| `TestPR_ExternalConsumer` | Forgejo, GitLab | Stage a clean reviewed consumer tree against a pinned scratch layer. Check the real gate and refs; GitLab additionally refuses an exposed canary and reruns the same SHA after scoping it. Comment-enabled GitLab gates require one results note by the scoped Reporter. |
| `TestGitLabPR_ResultsComment` | GitLab | Independent Nanolinter policy over reviewed source. Require a missing-token warning and no note, then two successful comment jobs and one stable results note by the scoped Reporter bot. |
| `TestRelease_ExternalConsumer` | Forgejo, GitLab | Reviewed Go file consumer, pinned privileged jobs and separate provisioner. Verify signed request identity, bot commit and tag, sole publication, source provenance and each delivered subject and signature. |
| `TestRelease_ExternalNPM`, `TestRelease_ExternalDistro` | Forgejo, GitLab | Bind the staged consumer and signed release to independent package registry reads. Verify distro signatures against an external OpenPGP keyring. |
| GitLab external Go, npm and distro releases with `.gitlab/merge-request.yml` | GitLab | Verify release variable scopes, then check a new MR against released `main` under a separately pinned review policy, including the authored results note when enabled. |
| `TestForgejoRelease_ExternalDraft` | Forgejo | Repeat external Go delivery on a private project with `release-draft` enabled. Require a sole draft, no prerelease flag and verified private asset bytes. |
| `TestForgejoRelease_ExternalPrerelease` | Forgejo | Signed `v0.1.0-rc.1` request and resulting release tag, prerelease flag without draft and verified files and provenance for that version. |
| `TestForgejoLayer_QualityPolicy` | Forgejo | Public SHA-1 and private SHA-256 PRs. Build checks binary stamps on continuation and runs release isolation independently. Assertions follow policy; compiler errors and missing lint tools block in either mode |
| `TestForgejoLayer_LintFinding` | Forgejo | Same PR pairs, real Go vet self-assignment, separate lint and vulnerability decisions, native results artifact and dependent job in report-only and enforcing modes |
| `TestConsumer_ReviewedReleaseRequest` | Forgejo, GitLab | Native merge with ordered parents and reviewed tree, merge-push file snapshot of the reviewed development commit, fresh clone verifying the exact signed request object against the committed signer, and unchanged remote refs after authorization. CLI checks reject a stale commit and an unrelated key and require warning-free scratch-owner bot checks |
| `TestGitLabCheck_ConsumerPipelineCommit` | GitLab | Public SHA-1 and private SHA-256 consumers check out their pipeline commit with a clean origin |
| `TestGitLabCheck_ExclusiveBuilder` | GitLab | Match the builder job to the project's sole online registration for the advertised tags before and after the pipeline. Require a different ordinary runner and verify both jobs against the commit. |
| `TestGitLabSnapshot_PublisherScope` | GitLab | Both control jobs ran on the requested protected main pipeline. Only the publisher received storage settings and inert registry credentials. |
| `TestPR_PrivateHeadFinding` | Forgejo, GitLab | Failed job reports the finding introduced only on the private head |

### Artifacts and runners

| Scenario | Target | Evidence checked |
|---|---|---|
| `TestArtifact_NativeHandoff` | Forgejo, GitLab | Runner detection, summary fallback or GitLab file, downstream outputs, native payload transfer, stale digest and changed payload/bundle refusals |
| `TestForgejoArtifact_RerunAfterInterruption` | Forgejo | Cancel a running hold, rerun it in the same run, verify the original producer task and compare all downloaded file hashes to the first attempt |
| `TestRunner_NativeStepSummary` | Forgejo | Report reaches the runner's summary file without a duplicate in the job log |
| `TestRunnerLending_Registration` | Forgejo | Ephemeral registration, worker credential refused self-deletion, owner deletion verified by ID |
| `TestRunnerLending_LocalLifecycle` | Forgejo | Rootless one-job runner, exact artifact, unrelated job stays unclaimed, idle and cancel retirement behavior |
| `TestInRunner_VersionCommitsTheChangelogRelease` | Forgejo | Preview leaves refs intact. A mirror verifies SSH commit and tag signatures, changelog-only change, author and sign-off. Fresh jobs reject changed content and accept an exact retry without changing branch or tag objects. |

### Security and release controls

| Scenario | Target | Evidence checked |
|---|---|---|
| `TestSecurity_TokenExitClasses` | Forgejo, GitLab | Owned, refused and absent repository exit classes; refusal identifies a credential or permission problem on stderr, with no token on either stream |
| `TestSecurity_PrivateAccessAndJobTokenIsolation` | Forgejo, GitLab | Anonymous read denied, runner token sees its private `main` and cannot read another private project. The job authenticates to `/v2/` using only the CLI's stored fallback credential after anonymous refusal |
| `TestGitLabPolicy_ConsumerCannotReplaceTheSigningPipeline` | GitLab | Pinned external policy, protected signing canary, variable override refusal, job-token read controls, denied release and generic package writes. Independently verify the release sentinel and an empty project-wide package inventory. |
| `TestGitLabPolicy_JobTokenCannotWriteThePublicationRegistry` | GitLab | Producer writes staging and reads a publication sentinel. Publication tag creation, replacement and manifest deletion must be denied. Verify registry state independently. |
| `TestGitLabRelease_MinimalBranchProtection` | GitLab | Only the deploy key can push to main before and after the first commit in public and private projects |
| `TestGitLabRelease_ConsumerBranchProtection` | GitLab | First Git push of the Go CLI fixture preserves deploy-key-only protection without force push. Check the default branch and exact head for public SHA-1 and private SHA-256. |
| `TestGitLabRelease_BuildImageCapability` | GitLab | Run the verified engine inside a scratch Buildah build on the advertised privileged pool. No package installation, base image pull or publication. |
| `TestGitLabReports_ContainerScanningIngestion` | GitLab | For advisory and blocking scans, `upload` checks the candidate's raw and native report bytes and downstream status. `ingestion` also requires a pipeline-filtered server finding UUID. |
| `TestGitLabRelease_ResourceGroupSpansTheChild` | GitLab | Second release bridge queues without a child while the first child waits at a manual gate; both parents then complete |
| `TestSecurity_RefuseTamperedRequest` | Forgejo | Preparation rejects the unsigned request, build and publication stay undispatched, main and the request tag stay put, no release or package changes |
| `TestForgejoLayer_PrepareReleaseRefusesAnUntrustedRequest` | Forgejo | Valid signed request with the wrong trusted key or missing trust file; require the specific preparation refusal, unchanged refs, no publication and only the changelog handoff in public and private repositories. |
| `TestSecurity_RejectPreseededProvenance` | Forgejo, GitLab | The prepared commit and tag exist. Forgejo rejects in the signing job; GitLab rejects in the child build before signing. Neither publishes a release or package. |

`TestOfflineContainerScanning` checks that the GitLab producer preserves both
reports from `release-images publish --dry-run` and exits 0 (advisory) or 42
(blocking). The black-box `TestContainerBuild_RestrictedScanControlsLayoutAdmission`
checks whether `container build` admits an OCI layout. Neither proves GitLab
upload or ingestion.

### Packages and development builds

| Scenario | Target | Evidence checked |
|---|---|---|
| `TestPackages_PublishAndConsumeRoundTrip` | Forgejo | Resolve the library, sources and Javadoc from an empty Maven cache, compare all three JARs with the signed release, and execute the library |
| `TestPackages_GoModuleFreshConsumer` | Forgejo | Match both the remote tag and the fresh module download receipt to the verified signed release commit. Check the exact tag ref, module version and executable output in a second repository. |
| `TestPackages_GradleFreshConsumer` | Forgejo | Compare registry bytes with producer checksums, verify POM and module coordinates, Gradle identity, API and runtime JAR names, sizes and digests, and class and source entries. Resolve and run the consumer with an isolated Gradle cache. |
| `TestPackages_NPMRegistry` | Forgejo, GitLab | Publish with `release.{version}` on Forgejo and `release-{version}` on GitLab. Check the expanded dist-tag and exact-version metadata, authenticated and anonymous installs, identical retry, changed-byte refusal and fresh reinstall. |
| `TestInRunner_ExportedMavenPublications` | Forgejo, GitLab | JAR and AAR release bytes and second snapshot resolved through Maven metadata |
| `TestInRunner_NativeMavenPublications` | Forgejo, GitLab | Compare the POM and three JARs with pre-deploy hashes from the single publish job. Resolve anonymously and require exactly one `se/digg/e2e/Greeting.java` in the sources JAR matching the fixture byte for byte. Verify Forgejo refuses a changed release POM. |
| `TestForgejoMavenReactorConsumer_Development/forgejo` | Forgejo | Resolve timestamped snapshots, parent POM and transitive dependencies from a fresh consumer |
| `TestForgejoLayer_NPMApplicationDevelopment/forgejo` | Forgejo | Public SHA-1 and private SHA-256 application installs, archive bytes, registry image and unchanged refs |
| `TestForgejoLayer_RustDevelopment/forgejo`, `TestGitLab_RustDevelopment/gitlab` | Forgejo, GitLab | Full development SHA in the producer's smoke log, development receipts, three tagless image digests, revision mismatch refusal and unchanged refs |
| `TestForgejoLayer_ResolvedImagePlan/forgejo` | Forgejo | Select `unsigned` or `signed`. Check the retained plan and default scan policy, candidate revision and labels, inventory, reports, SBOMs and no promotion |
| `TestInRunner_PrivateGHCRJobImage/forgejo` | Forgejo | Anonymous denial, forced authenticated pull and execution using a private digest |
| `TestForgejoLayer_CargoCache` | Forgejo | Require successful locked fetches. Verify restored crate hashes before warm fetches and on a second push, check workspace and dependency changes, confirm crate bytes after missing-service and outage fallbacks, and exercise corrupt archive rejection and recovery. Two competing saves must yield two uploads or one upload and one reservation conflict, followed by a verified warm restore. |

### Releases, snapshots and promotion

| Scenario | Target | Evidence checked |
|---|---|---|
| `TestRelease_GoCLI`, `TestRelease_MavenLibrary`, `TestRelease_CargoAndNode` | Forgejo, GitLab | Signed provenance names the repository, tag and commit read back from Git; signed checksums, subject sets and downloaded payload digests agree. GitLab file releases require exactly eight assets, individual signatures and build-to-publication byte equality including the CycloneDX bundle. Go checks the command identity, npm the committed version change, and Cargo the committed patch and embedded version. |
| `TestConsumer_Lifecycle` | Forgejo, GitLab | One history: native review, two-parent merge, service image from the reviewed head, signed CLI release at the merge, final refs, top-level run inventory and sole publication. Disposable Forgejo grants snapshot publication only after review and installs signing keys only after the verified dual-platform snapshot. |
| `TestGitLabRelease_Consecutive` | GitLab | Two signed requests with an intervening native merge. Check both release histories and unchanged tags. For Go, compare both build and signer archives to published bytes and reject changed checksums, changed signatures and unrelated keys. For base images, verify reuse. Default policy preserves all old files; `retention` removes only the older executable and requires HTTP 404 at its original upload. |
| `TestForgejoRelease_ConsecutiveRetention` | Forgejo | Two signed Go releases through the consumer workflow. Only the two old executables expire; verify retained evidence bytes, release metadata and Git history. |
| `TestRelease_Meta` | Forgejo | Changelog-only signed commit, meta bump diagnostic, exact job, artifact and ten-asset inventories, signed subject readback and unchanged packages. |
| `TestGitLabSnapshot_MultiImage` | GitLab | Two images in one repository; distinct tags, expected digests, frozen plan, producer receipts, scan and SBOM evidence. |
| `TestForgeCI_SelfBuild` | Forgejo, GitLab | Candidate commit runs the native Go gate in a private scratch repository without publication keys. |
| `TestRelease_AssetRetentionPreservesEvidence` | Forgejo, GitLab | Immutable retries, asset count changes, equal-count filename substitution and same-size byte refusals. Read back original metadata and bytes after refusal. Verify the 40 MiB asset, retention preview and bounded deletion. |
| `TestRelease_Policy_IsWhatTheForgeRecords` | Forgejo, GitLab | Stable refusal with no release, Forgejo draft and prerelease flags, GitLab prerelease marker and downloaded bytes after retry and refused replacement |
| `TestRelease_ContainerBuildah` | Forgejo, GitLab | Match each signed executable to the job's image-context file and `/service` in the corresponding signed index child; verify provenance. Forgejo requires both amd64 and arm64. GitLab requires amd64 and the same exclusive Buildah registration before and after the release. |
| `TestRelease_ContainerKaniko` | GitLab | Match the signed amd64 executable to the release files job's image context and published `/service`; verify image signature and provenance |
| `TestRelease_BaseGraph` | Forgejo, GitLab | Signed inventory from the prepared graph, independently computed input IDs, final tag readback and Cosign verification for every digest |
| `TestGitLabRelease_PrivateParent` | GitLab | Private base graph with protected pull-only variables. Verify every signed digest with the isolated reader, require anonymous denial and deny the reader access to another project's independently confirmed image. |
| `TestSnapshot_Release` | Forgejo, GitLab | Match the publisher receipt to the collector inventory and check the plan, source commit, registry digest, exact index platforms, config labels and permitted tags |
| `TestForgejoSnapshot_Files/forgejo/public-dispatch-sha1` | Forgejo | Sole `workflow_dispatch` of the shipped Go caller on `development`, where only that branch declares the CLI. Both `main` and `development` remain unchanged. Exact frozen plan, unsigned receipt, downloaded Linux amd64 and arm64 executables, empty image inventory and no publication. |
| `TestForgejoSnapshot_Files/forgejo/public-sha1`, `TestForgejoSnapshot_Files/forgejo/private-sha1`, `TestForgejoSnapshot_Files/forgejo/private-sha256` | Forgejo | Push to `snapshot-check` with the same Go CLI artifact and non-publication checks. |
| `TestSnapshot_NPMFiles` | Forgejo, GitLab | Dispatch or API request on `main` builds `development`. Check unchanged heads, unsigned receipt, exact tarball size and digest, development-only export, bundled workspace member and no publication. |
| `TestGitLabSnapshot_Files/gitlab` (private SHA-1), `TestGitLabSnapshot_FilesPublicSHA1/gitlab` (public SHA-1) | GitLab | Sole API-requested parent on protected `main` builds `snapshot-check` through a pinned private policy. Both heads remain unchanged. Same Go CLI plan, receipt, executable and non-publication checks, with no project variables. |
| `TestRecovery_InterruptedReleaseAndRollback` | Lab registry | Compare all tags and digests before and after release and named-stage promotion previews and explicit and default rollback and cleanup previews. Rollback restores previous stable and keeps the candidate; re-promotion and cleanup remove only the candidate. |
| `TestGitLabRelease_PromotionRetryAfterRegistryWrite` | GitLab | Post-write failure or cancellation blocks downstream jobs; native retry preserves candidate and final digests and the original attempt's journal |
| `TestGitLabRelease_ConsumerInterruptedRecovery` | GitLab | Cancel the consumer child pipeline after candidate publication but before signing. Retry that child and verify original job IDs, receipt bytes, Git objects, registry digests and signed delivery. |
| `TestGitLabRelease_InterruptedGoCLI`, `TestForgejoRelease_RerunAfterInterruption` | GitLab, Forgejo respectively | Interrupt after signed preparation, verify the blocked path, retry natively and compare original Git objects with independently verified delivery. |
| `TestForgejoRelease_RerunAfterBuild` | Forgejo | Capture the build by ID before cancellation. Rerun the checkpoint, preserve successful tasks, Git objects and owner packages, and compare the original build bytes with signed and published files. |
| `TestForgejoRelease_InterruptedRecovery` | Forgejo | Cancel the Go fixture after build upload. Require two runs, four tags, unchanged owner packages and only one release. Match the fresh patch build to the signed handoff and published bytes. |
| `TestForgejoRelease_InterruptedNPMRecovery` | Forgejo | Cancel a private npm build before signing and package publication. Require a separately approved patch, unchanged interrupted tags and artifacts, only the declared patch versions in the registry, and signed delivery. |
| `TestGitLabPromotion_NamedStageMultiImageRollback` | GitLab | Fail after moving both cross-project QA pointers, retry that job and restore both pointers from the original failed job's journal. Retain both signed generations. |
| `TestPromotion_CrossRegistry` | Forgejo to GitLab | Wrong release leaves QA unchanged. Rollback restores both QA pointers, preserves all four immutable digests on both registries and retains verifiable destination signatures and attestations. Inspect the copied signatures for absence of embedded transparency log entries. |
| `TestSign_BaseImages_AreAcceptedByTheBaseImageVerifier` | Forgejo, GitLab | Locally signed base digest, SBOM and provenance bound to a scratch commit. Wrong workflow leaves the final tag absent; promotion and retry preserve the candidate digest. GitLab emits the expected input IDs and digest only on success. |
| `TestForgejo_RuntimeStorage` | Forgejo | Require the nested-container pool. Verify the propagated Buildah configuration, effective overlay driver and graph and run roots on the writable `CI_TEMP_DIR` mount. Run the verified CLI in a networkless scratch build on the same commit. |
| `TestForgejo_RuntimeBaseSmoke` | Forgejo | Verify a public linux/amd64 child digest and build revision anonymously. On the ordinary pool check the bundled CLI against an independent checksum, run the frozen base smoke steps and read back the scratch commit and digest from the receipt. Diagnostic only; excludes private pulls and the publication matrix. |
| `TestSelf_RuntimeImages` | Forgejo, GitLab | Both trials select linux/amd64 only. Verify each roster entry's full commit tag and Cosign signature by digest. Forgejo checks first-attempt tasks against the roster, with Buildah builds separated from ordinary smoke and publication jobs. GitLab binds each build and its Podman smoke test to the unchanged privileged registration. Ordinary jobs plan, publish, validate smoke receipts, recheck the plan, sign and promote. Retrying only the successful GitLab base promotion must preserve every original job and signed digest. |
| `TestGitLab_RuntimeRelease` | GitLab | Protected request and final tags on the same commit, exactly two push pipelines and no children. The request builds for linux/amd64 only; the final tag promotes without rebuilding. Independent registry reads require absent version tags before promotion and identical signed commit, exact, minor and major digests afterwards. |
| `TestSigning_KeylessFulcioVerify` | Endpoints with Fulcio | CLI signing and verification against the configured issuer and identity |

### Hosted GitHub

Hosted tests require a separate build tag and are excluded from Forge Lab runs.

| Scenario | Target | Evidence checked |
|---|---|---|
| `TestGitHubArtifact_SharedBlobs` | GitHub | Sequential reuse and concurrent uploads, one-day retention, unchanged layout IDs after refused retries, exact restored binary, hidden file and nested path with spaces |
| `TestGitHub_SelfBuild` | GitHub | Native Go gate dispatched on the unchanged candidate; no additional executed job. |
| `TestGitHub_PublicSourceImageConsumerPR` | GitHub | Bind the public GHCR package, repository and version IDs to the approved digest. Compare archive identity and ordered layers with anonymous reads before the consumer lint PR. |
| `TestGitHub_PublicParentPull` | GitHub | Native anonymous parent fetch, OCI evidence and mismatched projection refusal. |
| `TestGitHub_PrivateParentPull` | GitHub | Separate write and read jobs on a fresh private GHCR package. Verify anonymous denial, OCI child selection, digest mismatch refusal and ID-bound cleanup. `restore` also checks the same private package ID, linked repository and index bytes after deletion and restoration. |
| `TestGitHubPromotion_PostWriteRecovery` | GitHub | Force a failure after two real QA writes, retry only the failed job and restore from the original journal. Bind both attempts to the checkpoint, signer and publication history. Reject a changed second attachment before signing and verify retained tags and Cosign referrers at every boundary. |
| `TestHosted_ForkPrivateDependencies` | GitHub | Bind a public fork to its parent, PR head and failed run. Require one pinned dependency build, one failed guard before checkout, the `pull_request` refusal annotation on that job's check run and skipped subsequent workflow steps. |
| `TestGitHub_MavenLifecycle` | GitHub | Merge a reviewed Maven change, verify its development image, release the merge and compare the signed provenance, image checkpoint, aliases, attestations and reviewed class. The public `scans` case requires Code Scanning ingestion for the release request. |
| `TestGitHub_ConsumerLifecycle` | GitHub | Public and private reviewed merge, development file snapshot, release plan admission, signed Git objects, published binaries, provenance and exact run history. Snapshot reads bind to the original repository ID and visibility. Read public assets anonymously; require anonymous 404 and authenticated bytes for each private asset. The pinned image replaces the former two-day CLI archive. Both public meta variants require a signed final tag on unchanged main, no assets and notes matching the changelog artifact. `meta-draft` must remain a draft; `meta-history` must publish a stable release after 600 empty seed commits. |
| `TestGitHub_PublicConsumerPR` | GitHub | All 14 leaves require one successful first attempt at the exact PR head, no tags or releases and exactly four successful review jobs: pinned input setup, check selection, Nanolinter and results. Verify the five-day quality archive reports Nanolinter success with MegaLinter and Swift skipped. Independent builds test the same head: one per leaf except iOS (none) and monorepo (two). |
| `TestGitHub_PublicConsumerPR` JVM cases | GitHub | Test default, trimmed and blank names on JDK 25. The reactor verifies the manifest entry point and sibling class path with two `java -jar` invocations. Gradle uses the pinned wrapper and requires three tests with zero skips. |
| `TestGitHub_PublicConsumerPR` Gradle service and Android | GitHub | Run six greeting and route tests against the Java service and its executable JAR. Android app and library jobs check both variants' Kotlin test reports, app APKs and bundle, and library lint and AAR. |
| `TestGitHub_PublicConsumerPR` iOS | GitHub | Review a Swift source change in a public XcodeGen fixture. Require the core Nanolinter quality gate, Swift skipped and no build job. This does not cover Xcode, a simulator or a device. |
| `TestGitHub_PublicConsumerPR` workspace and meta | GitHub | Run locked offline integration tests and verify both release binaries report the workspace version. The separate meta PR checks both shell scripts for syntax and runs the installer to verify its greeting. |
| `TestGitHub_PublicConsumerPR` monorepo | GitHub | Require independent backend (Maven, JDK 25) and frontend (Node 26) jobs to pass greeting and route tests on the same PR head, with one repository-wide quality workflow. |
| `TestGitHub_PublicConsumerPR` services | GitHub | `go` requires vet and separate passing greeting and HTTP route tests. `cargo-container` exercises HTTP over loopback in the Rust job and builds a release executable. `npm` checks root, health and missing routes on the built `.output/server.js`. |
| `TestGitHub_SARIFUpload` | GitHub | Original workflow attempt, unchanged PR head and base, processed analysis at the exact merge ref and SHA, and a digest-verified five-day quality archive with the expected per-tool results |
| `TestGitHubSecurity_SARIFUploadAPI`, `TestGitHubSecurity_PrivateSARIFUploadAPI` | GitHub | Locally built CLI, public and opt-in private scratch repositories, exact analysis and open finding; a denied upload must not disclose its credential or add another analysis |
| `TestGitHubRelease_PrereleaseAPI` | GitHub | Public and private beta publication, default stable-policy refusal, identical retry with unchanged IDs, same-size overwrite refusal and downloaded original bytes. Every attempt must preserve main and the annotated tag object. |
| `TestGitHubRelease_SignedDraftRecovery` | GitHub | Recover public and private one-asset drafts. Accept an identical retry and refuse a same-size payload change. Verify unchanged main, annotated tag, release and asset IDs, downloaded bytes and both Cosign signatures after refusal. |
| `TestGitHubRelease_InterruptedDraft` | GitHub | Cancel the draft job after upload and rerun it by ID. Verify both attempts, original archive ID and digest, surviving draft asset ID and byte comparison, then signed recovery and idempotent publication. |
| `TestHosted_MacOSPullRequest` | GitHub | Run Go tests on the exact public PR head on Darwin arm64. Require one `macos-15` job in the GitHub Actions runner group, ordered successful steps and no artifacts. |
| `TestHostedBuild_Smoke` | GitHub | Dispatch the reviewed workflow to a private scratch lender. Verify first-attempt receipts, runner group, target label and OS version. Require one unexpired ZIP of at most 256 KiB. Check archive and binary digests, payload, executable format and architecture without running the download. |

## Migration gaps

The map below is a code-level comparison. It cannot establish live parity.
Use the [run ledger](testing-evidence.md) to check which revision actually
passed each leaf. In particular, an earlier pass does not cover later
assertions. Published assets are now immutable: identical retries succeed
and changed content is refused, superseding the old replacement expectation.

| Area | Limit of current coverage |
|---|---|
| Forgejo npm recovery | Live acceptance needs an independent provisioner for both `external-npm-prepare` and `external-npm-recovery` in one reviewed private repository. Registry inventory and signed release tarballs do not establish a fresh package installation. |
| Consumer lifecycle | The linked lab and hosted trials control their workflow policy. External trials stage the reviewed consumer source and build logic, replacing privileged callers. Arbitrary external workflows are not granted signing authority. |
| Retired consumer demos | The old fixture table listed declared workflows. Current hosted PRs cover individual checks: `npm` tests service routes, not installation of a packed workspace; `cargo-container` builds an executable, not an image; `ios` checks quality without simulator tests or an archive. Release and package publication require separate scenarios. |
| GitLab snapshots | Require `TestSnapshot_Release/gitlab` and `TestGitLabSnapshot_MultiImage/gitlab` for image publication. File and publisher-scope passes alone cannot establish it. |
| Runner identity | Require one active project-visible builder with the expected description and match its ID to the assigned job. Contract v8 does not attest manager ownership or pod isolation. The historical hosted pilot checks only the GitHub half of lending; the Forgejo lifecycle is independent. |
| Permissions | The probes cover anonymous denial, same-project reads, cross-project isolation and denied publication writes. They do not enumerate all possible provider permissions. |
| Scan ingestion | Require findings queries on GitLab and Code Scanning analyses on GitHub independently of upload. A missing API or disabled feature leaves acceptance outstanding. |
| Frozen producers | Final runtime and variant trials verify existing publications. The linked Maven and QA scenarios create fresh workloads. Reading a frozen producer cannot validate an unpublished engine change. |

## Scope of the migration audit

The baseline is `1bef71ff4^`. The table below counts files with a top-level
`func Test…(` line and matching lines, including `TestMain` and any embedded
fixture source. These are review counts, not counts of live behaviors.

| Retired `test/live/` subtree | Files | Matching lines | Review scope |
|---|---:|---:|---|
| `conformance` | 83 | 167 | Grouped by observable guarantee below |
| `internal` | 206 | 876 | Harness controls, fixture assertions and independently triggered live scenarios |
| `cmd` | 4 | 37 | Operator commands and result handling |
| `fixtures` | 7 | 13 | Generic CLI adapter and two sample workloads |
| `githubconsumer` | 12 | 27 | Hosted trials and controls; a Forge Lab pass cannot establish these results |

Reproduce the inventory from a checkout containing the baseline:

```sh
git grep -cE '^func Test[A-Za-z0-9_]*\(' '1bef71ff4^' -- 'test/live/*_test.go' |
  awk -F'[:/]' '{f[$4]++; n[$4]+=$NF} END {for(k in f) print k,f[k],n[k]}' |
  sort
```

For each historical behavior, identify the provider, visibility, trigger,
positive control, expected refusal and side effects. Name the replacement
assertions or explain why the contract changed. Track live evidence separately:
record the source SHA, selected endpoint and exact passing leaf in an accepted
lane. A skip stays open. A linked lifecycle needs the same consumer history
through each phase; independent successes cannot be combined into that proof.

## Non-conformance audit

Outside `conformance`, 229 files contain 953 matching lines. Nine more
`_test.go` files supply helpers only (eight under `internal`, one under
`fixtures`). To inspect the cases and compare with the audited revision,
run from the repository root:

```sh
git grep -nE '^func Test' '1bef71ff4^' -- 'test/live/*_test.go' ':!test/live/conformance'
git grep -LE '^func Test' '1bef71ff4^' -- 'test/live/*_test.go' ':!test/live/conformance'
git grep -nE '^func Test' e811ef1f6 -- 'blackbox/*_test.go' 'e2e/*_test.go'
```

The groups below overlap by guarantee. `internal/livetest` includes real
trials as well as offline checks. Follow the assertions behind each name;
an offline rejection of bad evidence does not establish a provider result.

| Historical source | Current checks and remaining work |
|---|---|
| `cmd/liverun`, `internal` run sets, launcher, matrix and verdict | `e2e/cmd/live-verdict` checks required leaves, filtered consumers and lane evidence. Retire the row scheduler, automatic rerun bookkeeping and generated pass matrix. Keep skips and incomplete selections out of acceptance. |
| `internal` admin, trust, prepared inputs, warm reuse and job profiles | `TestPreflight` and live session admission check the contract, authenticated user and lane-length credential lifetime. `TestFrozenLayer` and `TestEnginePublicationReadback` check source and publication binding offline. Forge Lab owns managed resource identity and capacity; frozen inputs and platform availability still need operator admission. Retire the old archive layout and pool presets. |
| `internal` workflow, scratch, evidence and cleanup; `githubconsumer/main` | `TestOfflineInterruptedSuite` exercises suite cancellation. `TestActiveLaneInterruption` checks guard removal, final events, rejected evidence and exit 130. `TestRecipeInterruption` sends process-group SIGINT and recipe-only SIGTERM through `just live` with an offline test package. `TestInterruptedVerdict` rejects interrupted and truncated streams. In [GitLab lane `260740108`](testing-evidence.md), interrupting the launcher canceled running job `6507` and both pipelines, cleaned up and exited 130 with a rejected verdict. This negative control does not count as an accepted run. Hosted cleanup observes terminal attempts and job IDs before deletion and checks disappearance by repository ID. Failed lab scenarios require two matching terminal inventories before reporting quiescence; package cleanup audits the run prefix. Unacknowledged creations require reconciliation, never deletion by guessed name. |
| `fixtures/adapters`, `fixtures/consumers`, `internal` demo, layer and migration fixtures | Retire adapter shell formatting, renderer snapshots and sample routes with those fixtures. `TestHostedSource_VerifiesCommittedBytesBeforeExtraction` checks source integrity. External review and release stage original consumer files. Development trials exercise the shipped packages; linked Go and Maven consumers check the reviewed change in delivered bytes. |
| `internal` consumer, GitLab, snapshot, release and recovery checks | `TestConsumer_Lifecycle`, `TestGitHub_ConsumerLifecycle` and `TestGitHub_MavenLifecycle` join review to delivery. Interrupted releases and QA recovery check blocked dependants, original handoffs and publication after retry. File allowlists and checksum refusals live in black-box `TestReleaseFiles_*`. |
| `internal/livetest/selfbuild_live_test.go` | `TestForgeCI_SelfBuild` and `TestGitHub_SelfBuild` bind the native gate to the unchanged candidate on each forge. `TestSelf_RuntimeImages` checks published images separately. |
| `githubconsumer` SARIF, smoke and lending; `internal` hosted evidence | See [hosted GitHub](#hosted-github) for workflow and API checks. Private SARIF and Darwin require opt-in acceptance. The pilot binds the approved worker and ordered steps; the historical `githublending.go` also treated Forgejo retirement separately. |
| `githubconsumer` signing admission | Root `TestPrerequisites_HostedSSH*` and `TestSetup_GitHubSigning*` check the resolved method, identity, caller discovery and alias review. Retire the deleted launcher's fixture re-keying and workflow selector. |
| `githubconsumer` and `internal` GitHub trials | The historical npm `github-fork` fixture enabled private dependencies to test refusal before checkout. Successful private npm installation is a separate extension. `githubtrial.go` retried failed engine preparation as a convenience; it did not inject a consumer interruption. The draft and QA trials now force failures. Package restoration uses a package deleted by the same trial; the source-image consumer checks an operator-confirmed public package instead of reopening an old tombstone. See the Maven lifecycle and final sequence above. |

## Retired conformance inventory

The source column groups the 83 files containing `func Test` under
`1bef71ff4^:test/live/conformance` by filename without `_test.go`.
There are 167 declarations including `TestMain` and one repeated name.
The table maps 32 behavior groups and one retired harness group. “Retired”
applies to superseded harness details or product semantics.
None of these labels records live acceptance.

| Source | Disposition and destination |
|---|---|
| `main`, `genericcli_identity`, `checkout_env` | Retired harness entry point and environment helpers. Current suites select an explicit executable or build from source; `live-verdict` checks completion. |
| `jsonschema`, `shape`, `capability` | Black-box `TestDoctor_ProviderReportContract` checks provider identity, capabilities, failure totals and exit status. `TestDoctor_AutoDerive_ReadsOneRootManifestAndRefusesAPolyglotRoot` checks Go-only success and Go/Cargo conflict diagnostics in all four contexts. `TestDocs_CapabilityMatrix` compares the embedded provider table with those reports. `TestConfig_AutoDerive*` covers the separate config command. |
| `checkout`, `objectformat` | Mapped to black-box `TestPlatformCheckout_*` and real `TestRepository_ObjectFormatRoundTrip` for both formats and visibilities. |
| `weburl` | Mapped to `TestWebURLs_ResolveOnEveryForge` with missing-tag and missing-owner controls. |
| `degradation` | Mapped to black-box SARIF skip notice and provenance generation across providers. |
| `errorshape`, `token`, `token_negative_fixture` | CLI exits 77 for a refused credential and 66 for an absent repository, with actionable stderr and raw, URL and Base64 credential checks. The reviewed request checks user, repository and branch access through `validate prerequisites`; branch denial can produce a warning even when the bot check succeeds. This tests the scratch owner, not a separately provisioned publisher. |
| `artifact`, `artifactnative_fixture`, `layerartifact`, `inrunner`, `probe_fixture` | Mapped to black-box upload refusal, native handoff, runner detection, annotation, output and summary probes. Retired the old scheduling-slot renderer. |
| `gitlabbootstrap`, `gitlabcheck`, `privateaccess` | Scratch engine readback, independent component and consumer commits, private head finding and cross-project job-token isolation. |
| `gitlabpolicy`, `gitlabserialization`, `gitlabunsignedhandoff` | Mapped to policy and registry controls, queued child serialization and preseeded provenance refusal. |
| `gitlabrouting` | The routing probe verifies the project-visible builder ID. Successful releases and unsigned handoff refusals bind each job to the child pipeline and request commit. Successful releases require separate version and build plans, reject unplanned jobs and match exclusive assignments to the project runner list. `TestGitLabReleaseFixtureRoutes` checks six fixture plans offline. Contract v8 does not establish lab ownership of the registration. Disposable Reporter revocation replaces kept-demo cleanup. |
| `gitlabrelease`, `layerminimalrelease`, `layerminimalrelease_fixture` | Signed Go release, minimal and consumer branch protection, builder probe, failed-build gate and signed external Go trial. The [ledger](testing-evidence.md) records the builder probe in pipeline `1758`; external release acceptance is pending. |
| `gitlabpromotionretry`, `gitlabinterruption`, `gitlabtrace`, `forgejoreleasescenarios` | Native GitLab promotion retry, targeted Forgejo rerun with the original handoff and both provenance refusals. The two interrupted Go release scenarios follow signed preparation through retry and delivery. Launcher interruption remains distinct from canceling a job. |
| `consumerlifecycle`, `gitlabconsumerlifecycle`, `gitlabconsumertrial`, `layerconsumertrial` | `TestConsumer_ReviewedReleaseRequest` stops at authorization. `TestConsumer_Lifecycle` links the service image, signed release and final inventory for both consumer pairs. External trials cover PR gates, scoped GitLab comments, stable Go file releases, private Forgejo drafts, prereleases, npm and distro publication. `TestGitLabRelease_Consecutive` covers successive Go and base releases and release-time retention. |
| `forgejosnapshot`, `gitlabsnapshot` | `TestSnapshot_Release` and `TestGitLabSnapshot_MultiImage` check the plan, source, publisher receipt, index, Trivy and SBOM evidence and permitted tags. The file trials independently verify downloaded binaries and `TestSnapshot_NPMFiles` checks the unsigned npm workspace tarball. Standalone GitLab image snapshots restrict the project job token, admit only API requests on the `main` branch, bind parent and child to `main`, and verify unchanged refs and outputs from the selected source branch. |
| `gitlabreports` | Mapped to CLI conversion, native report upload and pipeline-scoped findings. Check both ingestion subtests separately from upload. |
| `layerconsumerpr`, `layerconsumerpr_fixture` | Public SHA-1 and private SHA-256 match the historical pairs. The driver checks pushed revisions before and after PR creation. Build cases require independent release isolation even on refusal. The suites check dependent jobs, unchanged refs, artifacts and non-publication. Both action settings are exercised explicitly; this does not establish administrator control over the calling workflow. |
| `layerrequesttrust`, `layermissingsecret` | The signed wrong-key and missing-file trials require the full release provisioner. `TestForgejoLayer_PrepareReleaseStopsOnAMissingSecret` separately checks missing credentials for public and private repositories. |
| `forgepackages`, `package_version_fixture`, `mavenpublications`, `mavenpublications_fixture` | Repository IDs replace the old bounded version allocator. Exported Maven and npm publication checks do not cover the separate reactor development workflow. |
| `gomoduleconsumer`, `gomoduleconsumer_fixture`, `gradlelibrary`, `gradlelibrary_fixture` | Mapped to fresh Go and Gradle consumers, module identity, checksums and isolated builds. Retired old fixture renderers. |
| `layercargocache` | Ten routed jobs check cache reuse across job containers and one reservation winner. A second push runs only the restore job. The runner proves download and locked recovery, but the restore warning does not identify the cause. Offline `TestCargoFetch_CacheChecksum` checks that changing one payload byte prevents publication. Live acceptance requires a runner with the Actions cache service. |
| `layercargorelease`, `layercargorelease_fixture`, `rustartifacts`, `rustreceipt` | `TestPlanRelease_CargoDefaultsToArtifactFirst` and `TestVersionBumpPlan_CargoPatchHandoff` check planning and patch admission. `TestOfflineCargoReleaseArchive` exercises the packer. `TestRelease_CargoAndNode/cargo-cli` checks the release commit and embedded version. Forgejo checks the Rust patch, unsigned and signed trees, archive, SBOM bundle and eight assets for both pairs. `TestOfflineRustDevelopmentReceipt` checks reduced tools, static binaries, archives and registry bytes for SHA-1 and SHA-256. |
| `rustdevelopment` | Mapped to the GitLab and Forgejo Rust push jobs in [development builds](#packages-and-development-builds). |
| `mavenlibrarydevelopment`, `npmapplicationdevelopment` | Mapped to the Forgejo reactor consumer and npm application in [development builds](#packages-and-development-builds). The npm workflow dispatches on main and checks the selected branch. |
| `version`, `version_fixture`, `releasecommitscope_fixture` | The signed changelog release checks Git history, not release asset publication. Retired command renderer checks. |
| `assetretention`, `release` | Immutable reconciliation, large asset, retention, standalone attachment and provider policy readback. `TestWebURLs_ResolveOnEveryForge` checks live attachment bytes. `TestUploadReleaseAsset_UploadsUnderTheBasenameOnly` exercises the product reader through the Forgejo adapter offline: it must name the missing planned asset before upload and accept the same plan afterwards. Replacement semantics retired. |
| `metarelease_fixture`, `releasesigner_fixture` | Mapped: black-box `TestMetaRelease_ChangelogOnly` checks an empty version matrix and changelog-only history. It refuses a manifest bump, moved request and second parent. `TestRelease_Meta` checks the native jobs, commit diagnostic, trusted signatures and published inventory on the same history. |
| `dryrun`, `ledger`, `rollback`, `stageacceptance` | Registry preview, promotion, cleanup, journal rollback, cross-registry stages and native GitLab retry with one or two independently verified digests. |
| `basesign`, `baseinventory`, `baseinventory_fixture` | Base signature, lineage and wrong-workflow control. `TestRelease_BaseGraph` checks both provider inventory formats against the prepared declaration. GitLab passed in pipeline `1823` and Forgejo in [run `746`](testing-evidence.md). |
| `sign`, `layerregistrysmoke`, `registry` | Signed base promotion, runner-injected registry login and rollback check both registries. `TestProvenance_GeneratesStatement` checks the source dependency across three runner contexts. Cross-registry and GitLab-only rollback independently verify the retained generations and signed evidence. |
| `layerimageplan`, `layerimageplan_artifact`, `imageplan_fixture`, `imageplan_final_fixture`, `imagereleasefiles_fixture` | `TestForgejoLayer_ResolvedImagePlan` has signed and unsigned cases. `TestOfflineResolvedPolicy` checks jq output against the real planner. `TestReleaseFilesDeclare_BindsPublicNameToNestedBinary` rejects stale path selection. `TestRelease_ContainerBuildah` and `TestRelease_ContainerKaniko` compare signed downloads, native handoffs and image bytes. |
| `keyless` | `TestSigning_KeylessFulcioVerify` signs a commit-bound blob inside the routed job with forge-issued OIDC and checks the lab Fulcio issuer and exact workflow identity. This covers the historical lab CA probe, not public Sigstore trust or signing a full consumer release. |
| `lending` | Mapped to Forgejo registration and local lifecycle tests. The former `TestHosted_LendingPilot` (GitHub runner reaching out to Forgejo) was retired; hosted builds run directly on GitHub instead. |
| `privateimage` | `TestInRunner_PrivateGHCRJobImage/forgejo` checks a private GHCR digest, anonymous denial, an authenticated forced pull request and subsequent job execution. This does not measure uncached layer transfer. Requires an existing private image and read-only credential; live acceptance pending. |

See the [run ledger](testing-evidence.md) for revision-specific results and older campaigns.
