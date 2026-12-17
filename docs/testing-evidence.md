# Test run ledger

These selected results apply only to the revisions, harnesses and cases
shown. See [Testing matrices](testing-matrices.md) for current assertions
and gaps. Separate passes cannot establish a linked consumer lifecycle.

**Retention gap (2026-12-15).** The last recount before the temporary
evidence files disappeared found 105 accepted invocations, 134 distinct
leaves and 66 of 96 scenario names. That count is historical. The ledger
retains selected observations, but the original verdicts are unavailable
for an independent recount. Require retained verdicts for fresh acceptance.

**Input records (2026-12-16).** The audit including `lane-2973000052` found
191 accepted invocations with paired logs and all required leaves present.
They covered 207 distinct leaves across 101 of the 103 live scenario names
listed at `09e6b445e` (after retiring `TestHosted_LendingPilot` in `2cffe9879`
and the four hardcoded `fci560bd0f` readback verifiers in `8f8dc9995`).
A name can cover multiple providers and variants; one passing leaf does not
establish parity for the whole scenario.
Of those invocations, 175 had a separate `inputs.txt` (201 leaves, 99 names);
16 had no such record (25 leaves, 18 names). The latter establish observed outcomes but cannot
alone establish the exact inputs for a replay. Check the original pins
before reusing prepared artifacts. A ledger entry without a retained
verdict is historical only.
The offline `live-verdict --recount` command at `09e6b445e` reproduced
these counts and excluded 77 rejected verdicts. No malformed or unpaired
verdicts were found. See [live runs](live-runs.md) for the procedure.

**GitHub fork private-dependency refusal (2026-12-16).** `lane-2973000052` at
`09e6b445e` with contract `442f357` and layer `a7ded29b2` accepted
`TestHosted_ForkPrivateDependencies/github` (3.22s): disposable base
`hanklankorg/fci-fork-4407d9ca` (`1499919379`), fork
`hanklank/fci-fork-4407d9ca` (`1499919436`), PR `#1` (`9ad795e8`), run
`49931445793` refused before checkout by job `153895800369` with the
`Refused trigger event` annotation. Both disposable repositories and the
preparation cache were deleted after verification.

**GitHub linked lifecycles and public source-image PR (2026-12-16).**
With contract `442f357`, layer `a7ded29b2`, and operator provisioner:
- `lane-2191028680` at `c58fa53b8` accepted
  `TestGitHub_ConsumerLifecycle/github/meta-draft` (612.87s, PR review
  `49910245539`, snapshot `49910661156` with `cli/` bundle verified, signed
  draft release `49911329485` with opt-in `ALLOW_SAME_RELEASE_ACTOR=1`).
- `lane-3300135903` at `c58fa53b8` accepted
  `TestGitHub_MavenLifecycle/github/private` (1392.41s, PR review
  `49912708016`, private GHCR snapshot `49913165243` package `18059395`,
  signed Maven release with opt-in `ALLOW_SAME_RELEASE_ACTOR=1`).
- `lane-1630496576` at `7707e0511` accepted
  `TestGitHub_PublicSourceImageConsumerPR/github` (84.50s, public source
  mirror `fci-forge-ci/nanolinter-ci-go-f24d064b8f7b` package `18059196`
  version `1783663886` linked to repo `1438104612`, consumer PR `49917731532`
  job `153847826849`).
- `lane-3635448062` at `7707e0511` ran `TestGitHub_SelfBuild/github` (run
  `49918257557`): root `just build`, all 159 unit packages, smoke, fuzz, and
  vet passed on GitHub Actions; step 13 (`e2e`) failed only because
  `e2e/go.mod` still pins published `forge-lab-contract v0.96.0`.
- Full offline E2E (`offline-c58fa53b8/offline.log`) passed all 4 race
  packages, offline fixtures (87.557s), both live builds, and all 3 lint
  profiles (`0 issues`).

**Private GHCR job image, parent pulls and post-write recovery (2026-12-16).**
With contract `442f357` and disposable private GHCR packages:
- `lane-2928861110` at `c70c841be` on Forgejo Compose accepted
  `TestInRunner_PrivateGHCRJobImage/forgejo` (run `1809`, 17.03s, uncached
  private digest `ghcr.io/hanklank/fci-private-probe-e2e@sha256:6a01f3b5...`,
  anonymous access denied, authenticated cold pull and non-root execution
  verified without credential leakage; `fci-plqj5s2k-` audited empty, Compose
  Forgejo idle, target revoked and probe deleted).
- `lane-4190336788` at `096202b29` on GitHub (`hanklankorg`, layer `a7ded29b2`)
  accepted `TestGitHubPromotion_PostWriteRecovery/github` (485.38s, private
  package `18057528`, seed `49905978621`, failed promote `49906170161` with
  retained journal `17048527115` and retry job `153808398268`, rollback
  `49907011718` and checkpoint mismatch refusal `49907253296`).
- `lane-1977420587` at `096202b29` on GitHub (`hanklankorg`, layer `a7ded29b2`)
  accepted both `TestGitHub_PrivateParentPull/github/pull` (run `49907657689`,
  private package `18057943`, 75.14s) and
  `TestGitHub_PrivateParentPull/github/restore` (run `49907911180`, private
  package `18058033`, 77.04s, ID-bound version delete and restore).
Temporary preparation caches were removed after each lane and zero `fci-`
scratch packages remain on `hanklankorg`.

**Forgejo external npm and distro releases (2026-12-16).** At `0c6e01a9e`
with contract `442f357`, scoped `write:package` publisher, matching
`fci-runtime-signer-0c6e01a9e` and standalone operator provisioner:
- `lane-2978409227` accepted `TestRelease_ExternalNPM/forgejo` (run `786`,
  264.31s, private consumer `22a60399`, `fci-lineends-npm@0.1.0`,
  `fci-mgf7b3aa-` audited empty).
- `lane-649931706` accepted `TestForgejoRelease_InterruptedNPMRecovery/forgejo`
  (run `788`, 475.90s, two-stage `external-npm-prepare` / `external-npm-recovery`
  approvals, sole `0.1.1` publication, `fci-tqxeepvw-` audited empty).
- `lane-130912109` accepted `TestRelease_ExternalDistro/forgejo` (run `789`,
  316.10s, private consumer `ea19616c`, `.deb`/`.rpm`/`.apk` + OpenPGP `.sig`
  verified with `gpgv`, `fci-b7x4xk5e-` audited empty).
Forgejo settled idle, both the scoped package publisher grant and the target
contract were revoked, and temporary preparation caches were removed.
Five earlier external npm attempts (`lane-2491775420`, `lane-2932691515`,
`lane-2978409227`'s predecessors `lane-1294514383`, plus `r2` and `r4`) were
rejected while diagnosing rootless Node image UID, CycloneDX SBOM declaration,
arbitrary-UID `npm.Adapter` cache handling (`0c6e01a9e`, refined in `8b1040dc0`),
and signer CLI checksum parity; all intermediate scratch prefixes audited empty.

**Forgejo external Go releases (2026-12-16).** `lane-4102361355` at
`8ba4420be` with contract `442f357` and standalone operator provisioner
accepted all three external Go scenarios against reviewed consumer
`32c7c462` (`dual-linux-cdx`): `TestRelease_ExternalConsumer/forgejo`
(run `778`, 294.00s), `TestForgejoRelease_ExternalDraft/forgejo`
(run `779`, 259.30s, private draft) and
`TestForgejoRelease_ExternalPrerelease/forgejo` (run `780`, 320.66s,
`v0.1.0-rc.1`). The audit under `fci-6knb3q6r-` was empty, Forgejo
settled idle and the target was revoked.

**Forgejo and GitLab security and policy controls (2026-12-16).**
`lane-3541044747` at `8ba4420be` with contract `442f357` accepted
`TestSecurity_TokenExitClasses/forgejo` and
`TestSecurity_PrivateAccessAndJobTokenIsolation/forgejo` (run `777`,
233.72s). The audit under `fci-rim3qbr4-` was empty, Forgejo was idle
and the target was revoked.
`lane-86939408` at `8ba4420be` with contract `442f357` accepted
`TestGitLabPolicy_ConsumerCannotReplaceTheSigningPipeline/gitlab`
(pipeline `2060`),
`TestGitLabPolicy_JobTokenCannotWriteThePublicationRegistry/gitlab`
(pipeline `2061`), `TestSecurity_TokenExitClasses/gitlab` and
`TestSecurity_PrivateAccessAndJobTokenIsolation/gitlab` (pipeline `2062`,
189.80s). The audit under `fci-jgxq5xjc-` was empty, GitLab was idle and
the target was revoked.
Earlier setup attempts `lane-3759969951` (Forgejo) and `lane-3710298584`
(GitLab, pipelines `2058` and `2059`) were rejected because the initial
archive checkout omitted `.git` and the root module from `go.work`;
`fci-n4anq3ez-` audited empty before the clean rerun.

**GitLab native Maven publications (2026-12-16).** `lane-2440713606` at
`7d3d5f1d0` with contract `442f357` accepted both `gitlab-release`
(pipeline `2056`) and `gitlab-snapshot` (pipeline `2057`) with verified
Maven source bytes. The audit under `fci-upvj4yjo-` was empty, GitLab
was idle and the target was revoked.

**GitLab results comment (2026-12-16).** `lane-794384644` at `e01674234`
with contract `442f357` accepted the private template `709f93c` after
opening the MR through the source push. After the missing-token control,
pipelines `2054` and `2055` ran on the same head and Reporter `230`
updated note `209` on MR !1. The audit was empty, GitLab was idle and
the target was revoked.

**Forgejo package consumers (2026-12-16).** `lane-1178331541` at
`7d3d5f1d0` accepted the independent Gradle producer receipt comparison
and verified the Maven source bytes for both release and snapshot.
The audit was empty, Forgejo was idle and both grants were revoked.

**Offline E2E (2026-12-16).** Frozen `432c22ff8` with contract `442f357`
and a freshly built matching CLI passed race tests, offline fixtures
(`69.32s`), both live builds and all three lint profiles with zero issues
(`offline-432c22ff8/offline.log`). Earlier frozen `8ba4420be` and `e01674234`
also passed all four checks.

**Public Darwin smoke (2026-12-16).** `lane-1681488813` at
`f62f47506` with contract `442f357` accepted the isolated public ARM64
case. The workflow matched public revision `a7ded29b2`. GitHub run
`49859075690` verified job `153638670614` and artifact `17027439200`
on the first attempt. At the same pins, `lane-4149130011` accepted Intel
run `49859432845`, job `153639945633` and artifact `17027859574` on the
first attempt. Forge Lab reported no remaining hosted session.

**Rejected trials (2026-12-16).** `lane-3245191174` at `c97ae827d`
observed two GitLab MR pipelines (`2043`, `2044`) for one head on the
private template `709f93c`. Both Nanolinter jobs failed with Git exit
128. The trial stopped before Reporter provisioning. After confirming
terminal jobs, the exact run reset removed retained project `2636`;
the audit was empty and the target was revoked.

`lane-3893722081` at `7d3d5f1d0` verified the public Intel Darwin
artifact in run `49857073959`, but the ARM64 dispatch failed. The
combined verdict earns neither leaf.

**GitLab file snapshots (2026-12-16).** `lane-3617759618` at `453515a3f`
with contract `442f357` accepted private and public SHA-1 Go snapshots
(pipelines `2035` and `2037`) and both SHA-1 npm workspace variants.
All four verified the selected source, unsigned files and unchanged heads.
The scratch audit was empty, GitLab settled and the target was revoked.
This run predates the stricter ZIP and pagination checks in `f1d53f351`
and the Go archive filename assertion in `6f1c3382e`.
`lane-3976634209` at `6f1c3382e` then accepted all four cases with those
checks enabled. The Go pipelines were `2045` and `2047`. The audit was
empty, GitLab was idle and the target was revoked.

**Forgejo missing-secret replay (2026-12-16).** `lane-2267941840` at
`453515a3f` with contract `442f357` accepted both public and private
`TestForgejoLayer_PrepareReleaseStopsOnAMissingSecret` cases in Compose
runs `1804` and `1805`. The scratch audit was empty, the runner was idle
and the target was revoked. Neither case adds a new leaf.

**GitLab runtime branch retry (2026-12-16).** `lane-799745377` at
`c97ae827d` with contract `442f357` accepted `TestSelf_RuntimeImages/gitlab`
in 37m57s. Pipeline `2034` used registration `132` for all seven builds.
Base promotion retry `6908` preserved the original job history and all
seven signed commit digests verified independently. Project `2624` had a
verified 2048 MB artifact limit; the instance stayed at 512 MB. The audit
was empty, GitLab was idle and the target was revoked.

**Forgejo Go snapshot dispatch (2026-12-16).** `lane-1939776169` at
`453515a3f` with contract `442f357` accepted
`TestForgejoSnapshot_Files/forgejo/public-dispatch-sha1` in 122.93s.
The sole run dispatched the shipped caller directly on `development`.
Both branch heads stayed unchanged. The downloaded Linux amd64 and arm64
executables matched the unsigned receipt. The scratch audit was empty,
Compose was idle and the target was revoked.

**Forgejo npm workspace snapshots (2026-12-16).** `lane-3121231911` at
`5a4ac53fb` with contract `442f357` accepted
`TestSnapshot_NPMFiles/forgejo/private-sha1` on Compose in 58.80s.
Dispatch on `main` built `development` with Node 26 and build SBOMs enabled.
The downloaded tarball matched the unsigned receipt, development-only
export and bundled workspace member. Both heads were unchanged. The
remaining variants, `public-sha1` and `private-sha256`, passed together
in `lane-3579113901` at the same pins. Both scratch audits were empty,
Compose was idle after each invocation and both targets were revoked.

**Private SHA-1 file snapshot (2026-12-16).** `lane-3978676838` at
`4e6d1b3fb` with contract `442f357` accepted
`TestForgejoSnapshot_Files/forgejo/private-sha1`. Forgejo Compose run
`1799` verified both Linux executables and the unsigned receipt on a
`snapshot-check` push. The scratch audit was empty, the runner was idle
and the target was revoked.

**Reconciled builders (2026-12-16).** With Forge Lab `5e043fe9` and
contract `442f357`, Forgejo `lane-1876961076` at `c97ae827d` verified
native overlay without FUSE and a networkless CLI `RUN` on the rotated
nested pool (run `772`). GitLab `lane-3920630219` at `c937e3c58` accepted
`TestRelease_ContainerBuildah/gitlab` (pipeline `2030`). The four build
jobs used registration `132`; planning stayed on the ordinary route.
The signed amd64 executable matched the image context and published
`/service`. Both audits were empty, both pools settled and targets were
revoked. The GitLab trial does not qualify Forgejo's dual-platform release.

**Offline E2E (2026-12-16).** Frozen `453515a3f` with local contract
`442f357` and matching CLI `278d8477…` passed all four race-tested
packages and the offline fixtures (168.023s), including the npm workspace
snapshot checks. Both live profiles compiled and all three lint profiles
reported zero issues (`offline-453515a3f/offline.log`).

**Offline E2E (2026-12-16).** Frozen `1a21a7c85` with local contract
`442f357` and matching amd64 CLI `278d8477…` passed all four race-tested
packages and the offline fixtures (60.898s). Both live builds compiled and
all three lint profiles reported zero issues (`offline-1a21a7c85/offline.log`).

**Private external consumer PR (2026-12-16).** With `b9948fbb8` and
contract `442f357`, Forgejo Compose rejected `lane-2216941496` at template
commit `18bae36`. Run `1797` failed its Markdown job. The pinned image
independently reported nine broken references and two formatting findings.
After correcting the documentation, `lane-3161361705` accepted
`TestPR_ExternalConsumer/forgejo` at `709f93c9882fd2dc09cf0561e9449596fe7405ab`.
Run `1798`, job `25680`, passed the same gate. Both scratch audits were
empty, the runner was idle and both targets were revoked.

**GitHub draft continuity (2026-12-16).** At `42bfed95f`, `lane-4217441412`
accepted public and private signed draft recovery and public interrupted
recovery. The checks tracked the annotated tag from the initial push and
compared the original delivery archive with the surviving draft payload.

**GitLab npm installation (2026-12-16).** At `0bb02b460`, `lane-2763826916`
accepted pipeline `2029`. Authenticated, anonymous and post-conflict installs
checked package identity, version, registry and tarball integrity. The
`fci-exa2b4p3-` audit was empty, GitLab settled and the target was revoked.

**Public GitHub consumer PRs (2026-12-16).** Harness `efd751f19` with
contract `442f357` exercised published `hanklankorg/fci-forge-ci` at
`a7ded29b202bace1dc49a4125eca89cb158cd225`. The npm leaf passed in
`lane-2759425740`, run `49768508628`, quality artifact `16985091123`.
Cargo passed in `lane-1543570059`, run `49769017523`, quality artifact
`16984256979`. Both independent builds (Node 26 and Rust 1.99.1), Nanolinter
and results jobs passed, with no tags or releases. These runs validate the
published workflow and predate restoration of the explicit lint block list.
With that policy restored in `033c49a8d`, Maven passed on JDK 25 against
the same published engine in `lane-198102024`, run `49769942852`, quality
artifact `16984893962`. The Maven build required JUnit test execution.
The npm rerun with the restored policy passed in `lane-3237234473`,
run `49770469732`, quality artifact `16983794571`.
Cargo also passed with the restored policy in `lane-3662087542`,
run `49770958578`, quality artifact `16985416567`.
The Maven reactor at `7697f39c5` passed in `lane-671286357`, run
`49771502969`, quality artifact `16984029972`. Both `java -jar` invocations
resolved the sibling library without an explicit class path.
Gradle at `264b1cccb` passed in `lane-3864115100`, run `49772010333`,
quality artifact `16986585064`. The wrapper build on Temurin 25 reported
three tests and no skips.
Cargo workspace at `a07a457bc` passed in `lane-2437330824`, run
`49772597538`, quality artifact `16986111909`. The locked offline build
and executable version checks passed for both workspace members.
At `216773f5b`, `lane-609055387` accepted the native shell meta PR
(run `49773144536`, artifact `16986756079`) and the monorepo PR
(run `49773571856`, artifact `16985089158`). Both independent monorepo
builds passed. This predates the named Surefire report checks.

At `dc85b042e`, `lane-2597962057` required each Cargo member's CLI
test independently (run `49774056784`, artifact `16986561685`).
At `1e2a6766e`, `lane-2947530431` verified all three named greeting tests
in the Surefire reports for Maven (run `49774553882`, artifact `16986662039`)
and reactor (run `49774975534`, artifact `16987308001`).
The same checks passed for the monorepo backend in `lane-912792390`
(run `49775547542`, artifact `16986943033`) alongside the Node 26 frontend.
At `70b8556f6`, `lane-3117938020` accepted the Go CLI and service PR
(run `49776807468`, artifact `16987367550`), including vet and both named tests.
The same harness verified the built npm service's routes in `lane-740538405`
(run `49777324539`, artifact `16988403207`).
At `0a62e0d79`, `lane-482791117` accepted the Rust HTTP service PR
(run `49778003192`, artifact `16989170751`). The hosted container ran
all three named tests, including loopback HTTP, and built the release executable.
The Android library PR at the same revision failed in `lane-3048523376`
(run `49778609077`). The retained step diagnostics did not identify a
cause. This is not Android acceptance.
The public iOS quality-only PR at `37d5440c3` passed in `lane-821457860`
(run `49779765702`, artifact `16989258793`). Nanolinter and results
passed, Swift lint was skipped and no Xcode build ran.
At `7dcfe1801`, the Gradle 9.8.1 service PR passed in `lane-1919467284`
(run `49781207802`, artifact `16992255180`), with both three-test suites
and executable JAR checks. The Android library retry `lane-2209824605`
failed in build job `153361346142`, step 4, run `49780247906`. That step
combined Gradle and evidence validation; the failing command is unknown.
In `lane-2662293977` at `9a3dc6709`, run `49781826933` completed Gradle
successfully but failed the subsequent evidence check in job `153366750117`.
The rejection does not establish which check failed in the earlier runs.
At `c771d801b`, `lane-1794560334` (run `49783002811`) passed the debug
report check but lacked the release report. Offline Gradle 9.8.1 task
inventories confirmed the library registered only `testDebugUnitTest`.
At `bc8a22c14` both modules registered debug and release unit tests.
The hosted library PR then passed in `lane-3819627137` (run `49785191239`,
quality artifact `16993551029`). Both reports contained the two named
passing tests. Release lint passed and the AAR contained the expected
`Greeter.class` in `classes.jar`.
At the same revision, the app PR passed in `lane-1591058524` (run
`49785705361`, quality artifact `16992059548`). Both demo variants passed
the named tests. The build checked the debug and unsigned release APKs
and the release bundle for ZIP integrity, manifests and DEX headers.
The public SARIF PR at `bc8a22c14` also passed in `lane-1889197818`
(run `49786318437`, artifact `16992554585`). It verified ingestion,
the exact four executed quality jobs and the downloaded quality manifest.
The Go consumer at the same revision passed in `lane-3902321778` (run
`49786949516`, artifact `16994765768`) with one independent build, the
four quality jobs, vet and both named greeting and HTTP tests.
At `9f1ab805b`, `lane-1387395116` accepted native Gradle and the Gradle
service (runs `49787582056` and `49787944043`). The shared JUnit XML
checker verified the three named greeting tests and the service's three
additional route tests, including their owning classes.
At the same revision, `lane-403296099` accepted Maven and reactor PRs
(runs `49788411803` and `49788807206`). Both checked the module-specific
Surefire results and exact job inventory. The reactor also exercised the
packaged application with only its sibling library JAR present.
At `6db2c03da`, `lane-601204049` accepted the npm service PR (run
`49789404268`, artifact `16995137729`). Both `greetings` and `routes`
passed in TAP output before the independent built-server route checks.
The same harness accepted the Go PR in `lane-2406960805` (run
`49789913144`, artifact `16996150377`). Both named tests passed in the
root package; same-named tests in other packages no longer qualify.
At `aad811cdf`, `lane-2717867954` repeated the Go PR check with complete
run inventory validation. After reading quality artifact `16997181605`,
the harness confirmed run `49793284835` remained the sole original attempt.
At `6db2c03da`, `lane-3957230235` accepted iOS quality checks
(`49790514028`), meta (`49790864551`) and monorepo (`49791251670`).
The monorepo checked both the frontend TAP results and backend Surefire report.

**GitLab shared release layer (2026-12-16).** At `108757e76` with contract
`442f357`, `lane-1938953016` accepted asset retention including equal-count
filename substitution refusal, Go CLI (`2021`) and Maven library (`2025`).
Both releases used the same pinned git-cliff archive. Offline tests count
uploads and readbacks. The `fci-titjrrig-` audit was empty, GitLab was idle
and the target was revoked.

At `4d21fd3aa`, `lane-2789436578` accepted the Cargo CLI, workspace and
HTTP service PRs (runs `49783710276`, `49784165036` and `49784583309`).
All three checked exact executed job inventories and named passing tests,
including separate CLI output for each workspace member.

**Forgejo reviewed request and retention (2026-12-16).** At `24d72d934`,
`lane-1535920898` accepted review `760` and file snapshot `761`, including
the stored push event for `refs/heads/main` at merge `213278414ecf`.
This verifies the shared event check, not dual-platform image publication.
At `9a3dc6709`, `lane-2512296436` rejected an equal-count asset name
substitution and verified the original release after refusal. The audits
for `fci-iry7drdb-` and `fci-rokhf6kc-` were empty. Forgejo settled and
both targets were revoked.
The separate Darwin arm64 PR rerun at `1e2a6766e` passed in `lane-1981381571`
(run `49776525398`, head `08a184d121dcd18d3ec6a98ce082453212206622`).

**GitLab private parent (2026-12-16).** At `b31836459`, `lane-3450312457`
accepted pipeline `2012` and verified base, debug and tools digests.
The `fci-aborx44l-` audit was empty, GitLab was idle and the target was revoked.
At the same revision, `lane-3338587426` accepted the standalone base graph
in pipeline `2016` with independent base, debug and tools digest checks.
The `fci-6ngryq3m-` audit was empty, GitLab was idle and the target was revoked.

**Forgejo engine readback (2026-12-16).** At `39bc806a6`, `lane-2174770594`
verified anonymous amd64 engine readback and the public SHA-1 clean quality
case (run `759`). The `fci-iroq3ehp-` audit was empty, Forgejo settled and
the target was revoked. Native arm64 downloads remain unverified.

**Forgejo pre-build recovery (2026-12-16).** At `37cf26a53` with contract
`442f357`, `lane-4022054429` accepted public SHA-1 run `751` and private
SHA-256 run `752`. Both reruns preserved the prepared Git objects, changed
only the changelog during preparation and added the released version.
The exact asset inventory and individual file signatures passed independent
verification. The `fci-p5kjps3d-` audit was empty, the runner settled and
the target was revoked.

**Forgejo post-build recovery (2026-12-16).** At the same revision,
`lane-3626198777` accepted public SHA-1 run `753` and private SHA-256
run `754`. The original build artifacts `15696` and `15725` matched
signed handoffs `15710` and `15739` respectively and the published files.
The `fci-pn6se45r-` audit was empty, the runner settled and the target
was revoked.

**Forgejo next-patch recovery (2026-12-16).** At `37cf26a53`,
`lane-3809489603` accepted public SHA-1 runs `755`–`756` and private
SHA-256 runs `757`–`758`. Each recovery checked version progression and
compared the fresh build with the signed handoff and published bytes.
The `fci-wpbw3ef4-` audit was empty, the runner settled and the target
was revoked.

**GitLab Go and retention (2026-12-16).** At `b70000c06` with contract
`442f357`, `lane-443749609` accepted the signed Go CLI release (pipeline
`2008`) and `TestRelease_AssetRetentionPreservesEvidence/gitlab`. Both
now have retained inputs. The `fci-7h435yoc-` audit was empty, GitLab
was idle and the target was revoked.

**GitLab native Maven (2026-12-16).** At `448da7df6` with contract
`442f357`, `lane-1828887330` accepted both `TestInRunner_NativeMavenPublications`
leaves: release pipeline `2006` and snapshot pipeline `2007`. Both now have
retained input records. The `fci-syhngtce-` audit was empty, GitLab settled
and the target was revoked.

**GitLab protected runtime release (2026-12-16).** At `12e5f77cd` with
contract `442f357`, `lane-1316450604` accepted `TestGitLab_RuntimeRelease/gitlab`.
Project `2587` had a verified 2048 MB artifact limit. Request pipeline
`2004` built seven signed images at `74b6de308e9500a82fb5e2b95c55d7c0d06cac0d`.
Final tag `v1.2.3` triggered only the promotion job in `2005`. No child
pipelines ran. The version aliases were absent beforehand; afterwards
the exact, minor and major tags matched each original signed commit digest.
The `fci-5c5htbqq-` audit was empty, GitLab was idle and the target revoked.
This predates the mandatory layered storage policy.

**Forgejo runtime storage (2026-12-16).** At `bca1751e9` with contract
`442f357`, `lane-1125722557` rejected run `750`. Job `8390` failed both
overlay attempts and refused VFS on the existing nested runner. The
`fci-6hquasub-` audit was empty, Forgejo settled and the target was revoked.
Offline E2E race tests, fixtures and both live build profiles passed at `bca1751e9`.

Forge Lab `2a08a877` reconciled the ordinary and nested runners as `118`
and `119`. At `1f675d49c`, `lane-1341069018` rejected run `762`, job `8553`.
The observed job pod specified a disk-backed 16 GiB `emptyDir`, a 16 GiB
request, a 20 GiB limit and `CI_TEMP_DIR` on that mount. Both overlay
attempts failed and the engine refused VFS. The trace did not establish
which mount program the retry selected. The `fci-rtxe7jp6-` audit was empty,
Forgejo settled and the target was revoked. Require a passing storage probe
before another full matrix.

At `6da284226`, `lane-3934073140` rejected run `763`, job `8554`. The
job confirmed a writable ext4 mount, UID 1000 and no `/dev/fuse`. The
retry passed driver inspection and prepared the copy-up probe, but setup
failed. The mount-program marker was inconclusive. The `fci-5atdp5tc-`
audit was empty, Forgejo settled and the target was revoked.

At `f69f72064`, `lane-3829493226` rejected run `764`, job `8555`.
Both native overlay detection and mount-program selection remained unknown
after setup failed. The `fci-gtbuufps-` audit was empty, Forgejo settled
and the target was revoked. The same revision passed all offline E2E race
packages, fixtures, both live builds and three lint profiles with the pinned
CLI and contract `442f357` (`offline-f69f72064/offline.log`).

At `66cf1650f`, `lane-2009004674` rejected run `765`, job `8556`, before
the probe: the unforced overlay attempt reported a different graph root.
The `fci-doplgkir-` audit was empty, Forgejo settled and the target was
revoked. In the same image (`26eec54e4730`) at UID 1000, `buildah --help`
showed home and temporary storage defaults despite explicit `graphroot`
and `runroot`. Setting `rootless_storage_path` and a private
`XDG_RUNTIME_DIR` selected the requested graph and the runtime directory's
`containers` child. These defaults alone do not prove a working mount.

At `b9948fbb8`, `lane-4039704656` accepted `TestForgejo_RuntimeStorage/forgejo`.
Run `766` on `nested-container` passed the overlay copy-up probe without
`/dev/fuse`, verified the graph and run roots across steps and executed
the pinned CLI in a networkless scratch build at `17067c1135d6`.
The `fci-hhxlaqcn-` audit was empty, Forgejo settled and the target was
revoked. This qualifies storage for the pinned Buildah image, not the
full runtime matrix.

The same revision passed all four offline E2E race packages, the offline
fixtures, both live builds and all three lint profiles with the matching
CLI (`offline-b9948fbb8/offline.log`). The lab signer `fca6986a71f1` and
scanner `b2c5e7d239cc` passed strict toolchain verification at UID 10001.
Anonymous readback matched both published manifest digests and local
image IDs. `runtime-images-b9948fbb8/` retains the digest references,
manifests, configurations and Trivy database timestamps.

The full Forgejo matrix at `b9948fbb8` reached native smoke checks.
`lane-3081330303` rejected run `767`: all seven smoke jobs (`8584`–`8590`)
failed. The retained markers do not identify the failing step. Job `8558`
had no available trace. The `fci-haxzt2ub-` audit was empty, Forgejo
settled and both the package publisher and target were revoked.

`TestForgejo_RuntimeBaseSmoke/forgejo` isolated a runner permission failure
using the public `a7ded29b2` base image's amd64 manifest (`2e1f610e…`).
The same permission check passed locally in network-disabled Podman.
`lane-1208963223` detected a permission failure, `lane-1509396868` narrowed
it to a world-writable directory without the sticky bit, and `lane-2382366876`
at `c97ae827d` identified the runner's `/shared` mount root (run `770`,
job `8607`). All three verdicts rejected; audits were empty and targets
revoked after settlement.

After Forge Lab `5e043fe9` mounted a private job directory at `/shared`,
`lane-4293798589` accepted the same `c97ae827d` qualifier and image on
the reconciled `restricted-v2` pool. Run `771` passed the native smoke
checks and receipt verification. The scratch audit was empty, the pool
settled and the target was revoked.

The full matrix then passed at `c97ae827d` with contract `442f357`.
`lane-3251694996` accepted `TestSelf_RuntimeImages/forgejo` in 30m06s.
Run `773` built, smoke-tested and published all seven images for scratch
commit `79881bfec9f1fbb48813a46c14879b6aa17b5bf5`. Independent readback
verified all seven signed commit digests. The `fci-zajcuf5s-` audit was
empty, Forgejo settled and both the package publisher and target were
revoked. This adds a provider leaf to a scenario already covered on GitLab.

**Forgejo Compose Cargo cache (2026-12-16).** At `131dde98e`,
`lane-718572824` rejected run `1794`. Job `25661` reported a cache miss
and an upload. The trace did not identify the failed assertion. Review
found that the migrated fixture required one conflict even though runner
13.2.2 can reserve both entries and the historical probe allowed both
uploads. The `fci-jb3ouhfv-` audit was empty, the target was revoked and
the Compose runner was observed idle.

At `aaed144b4`, `lane-2033313206` accepted `TestForgejoLayer_CargoCache/forgejo`.
Run `1795` passed all ten jobs, including competing saves and a fresh
restore. A second push at `9434d8a27cf5` restored the cached crate and
verified its checksum before Cargo ran. The `fci-bosko4fb-` audit was
empty, the Compose runner was idle and the target was revoked.

**Lab registry previews (2026-12-16).** At `3e7d0786f` with contract
`442f357`, Forgejo `lane-3111526042` and GitLab `lane-698245794` accepted
the complete tag-to-digest comparisons for all six previews in
`TestRecovery_InterruptedReleaseAndRollback` on their respective registries.
The real promotion, rollback, re-promotion and cleanup controls passed.
The `fci-pihh3kra-` and `fci-qv2vkzsi-` audits were empty, both providers
were idle and both targets were revoked.

**Public GitHub SARIF API (2026-12-16).** At `ef4364d4e` with contract
`442f357`, `lane-3957323803` accepted analysis `2413463170` and alert `1`
on commit `4413f1e35f34108daa40d7d547aab790b3a1edff`. The complete
analysis and open-alert inventories showed only the accepted upload.
Offline HTTP fixtures separately verified rejection of paginated responses.

**GitHub Darwin PR (2026-12-16).** At `448da7df6` with contract `442f357`,
`lane-2921408595` accepted public run `49757545464`. Job `153284013346`
ran on GitHub Actions `macos-15`, verified Darwin arm64 and tested the exact
PR head `77b9c4e690dc328c48901c7cadcc23a04857f653`. No artifacts were
produced. This does not cover the private hosted artifact round trip.

**Forgejo runtime (2026-12-16).** At `a60fc662f` with contract `442f357`,
`lane-2433514232` rejected run `748`. Job `8310` had no trace and `8313`
matched no diagnostic. Kubernetes recorded the Go image starting. In a
local reproduction as UID 10001, that release fixture image disabled
module lookup with `GOPROXY=off`, so the fresh-cache `go mod download`
failed. The live trace did not establish the exact failure. The
`fci-tpm5qlem-` audit was empty, Forgejo settled and both grants were revoked.

At `dc422eca7`, `lane-1273405194` rejected run `749`. The replacement Go
image reproduced both CLI checksums locally and the live run reached the
build matrix. Jobs `8362` and `8363` reported VFS fallback. Each nested
builder used over 12 GiB of ephemeral storage. At 09:10:29 UTC k3s logged
a fatal Kine transaction commit failure. Both plugin streams ended with
unexpected EOF and both foreground deletes failed with connection refused.
The runner reported removal, but the Kubernetes Jobs remained active.
After matching the scratch prefix, plugin environments and Job identities,
UID-guarded foreground deletion settled both Jobs. The `fci-zgz3p2sh-`
audit was empty, Forgejo was idle and both grants were revoked. The retained
`orphan-jobs.json` and `plugin-markers.txt` accompany the rejected verdict.

**Forgejo Maven release (2026-12-16).** At `a60fc662f` with contract
`442f357`, `lane-3740432063` accepted `TestRelease_MavenLibrary/forgejo`
in run `747`. The standalone release used scratch package
`se.digg.e2e.r1404:e2e-maven-lib:0.1.0`. The `fci-fjn2ngb3-` audit was
empty, Forgejo settled and both publisher and target were revoked.

**GitHub PR quality and SARIF (2026-12-16).** `lane-2627529054` accepted
`TestGitHub_SARIFUpload/github` at harness `b153c17bc`, contract `442f357`
and published `hanklankorg/fci-forge-ci@a7ded29b202bace1dc49a4125eca89cb158cd225`.
Run `49738218718` passed merge-ref ingestion and the new five-day quality
archive check. Artifact `16970394685` had SHA-256
`0dd2bec96a35d7c17410f84707736883fee0225fe2db226230e96d71f4692691`.
Its stage manifest reported Nanolinter success, Megalinter and Swift skipped.
This tests the published workflow, not an unpublished engine.

**GitLab runtime capacity (2026-12-16).** At `f23d6b6aa` with contract
`442f357`, `lane-3425861676` rejected pipeline `2001`. All seven build
archives uploaded: jobs `6609`–`6615` reported 304117601, 359297913,
604569282, 486407056, 733368226, 472199637 and 1029376460 bytes in order.
Three exceeded 512 MiB. Publisher `6622` reported `runner_system_failure`;
the runner identified Pod `runner-xcovnczi-project-2581-concurrent-0-np8cf3r7`
and its Kubernetes eviction event confirmed usage above the 3 GiB local
storage limit. No signing or promotion pass is claimed. The temporary
2048 MB instance limit was restored to 512 MB and independently read back.
The `fci-5hwhtapn-` audit was empty, GitLab idle and the target revoked.

At `fed4ddda6` with contract `442f357`, `lane-1878641612` rejected
pipeline `2002`. Forge Lab verified 2048 MB on private project `2583`;
the instance remained at 512 MB. All seven layouts uploaded (largest
1,029,450,233 bytes), all publishers completed and the all-signatures
barrier opened. Promotion jobs `6660`–`6666` failed. GitLab access logs
confirmed seven HTTP 404 responses for this project's single-branch
`repository/branches/main` lookup. GitLab 19.5.8 permits the job token on
the commit endpoint but not that branch endpoint. The missing `CI_OUTPUT`
notice from registry login is nonfatal. The `fci-npmacp24-` audit was empty,
GitLab settled and the target was revoked.

At `12e5f77cd` with contract `442f357`, `lane-3948345363` accepted
`TestSelf_RuntimeImages/gitlab` on pipeline `2003`. Project `2585` had a
verified 2048 MB limit while the instance stayed at 512 MB. All seven
builds used registration `129`; the largest archive was 1,029,421,077 bytes.
Independent verification of all seven signed commit tags returned identical
digests before and after the base promotion retry (`6697`). The
`fci-hmhdkarm-` audit was empty, GitLab settled and the target was revoked.
This covers branch publication; final-tag promotion is a separate trial.

At `39bc806a6` with contract `442f357`, `lane-2148766048` repeated branch
publication with mandatory layered storage in pipeline `2020`. All seven
builds used registration `129`. Android produced the largest archive
(1,029,526,798 bytes). All seven signed commit digests matched after
base promotion retry `6827`. Project `2607` had a verified 2048 MB limit;
the instance read back 512 MB. The `fci-j6hdcrio-` audit was empty,
GitLab was idle and the target was revoked.

**Forgejo bases (2026-12-16).** At `acdf208a2` with contract `442f357`,
`lane-2594147531` accepted the standalone base verifier on Forgejo. It
checked signed evidence, refused a different workflow before promotion,
then promoted and repeated the same digest. This does not cover the graph:
`lane-4124066076` rejected `TestRelease_BaseGraph/forgejo` in run `742`.
The only reported marker was `syft`; the failing operation is unconfirmed.
Both scratch audits were empty and both publishers and targets revoked.
At `d91d91c63`, `lane-2175740368` rejected run `743` with the pinned
publication image and both database ages checked. The same `syft` marker
remained. Pinning the image alone did not resolve the failure. The
`fci-ywjrbod4-` audit was empty, the runner settled, and both grants were
revoked.

At `bdcaecbb0` with contract `442f357`, `lane-1030359391` rejected run
`744`. Job `8234` reported `Build: base`, `kaniko`, `unexpected EOF` and
`connection refused`; traces for `8216` and `8226` were unavailable. The
k3s journal recorded a fatal Kine transaction at `06:44:26Z`. The plugin
reported a failed Job deletion while the API was unavailable. The provider
reported terminal work, `fci-tyjkej4z-` audited empty and both grants were
revoked; the Kubernetes idle check remained busy. The provider inventory
alone does not attribute the remaining Job to a particular attempt.
Forge Lab subsequently confirmed the Forgejo pool idle after the Job deadline.

At `73810e972`, `lane-3099253995` rejected run `745`. Job `8236` reported
`command not found` and exit 127 without naming the command. The default
UBI Node image observed in Kubernetes events reproduced exit 127 for `jq`.
The pinned signer image ran the base planner and `jq` as UID 10001.
Both planning jobs now use that image without signing secrets. The
`fci-bf4dlqgw-` audit was empty, Forgejo was idle and both grants were revoked.

At `a60fc662f` with contract `442f357`, `lane-3924893272` accepted
`TestRelease_BaseGraph/forgejo` in run `746`. Independent readback verified
the base, debug and tools digests for prepared commit
`fec8db61df4f87f8cc8b8b105bf44d23c0bd61ae`. The `fci-leeni7jj-` audit
was empty. Forge Lab confirmed the pool idle before both grants were revoked.

Separately, `73810e972` fixes the Forgejo example's root and child
expectations. Both planning steps now supply `base_input_id` for promotion
and `content_id` for staging cleanup, retaining `parent_base.input_id`.
The offline check ran both steps and matched the decoded inputs against
the planned staging and final tags. This does not explain the earlier
`syft` markers or establish live graph acceptance.

**GitLab native self-build (2026-12-16).** `lane-1102557158` accepted
`TestForgeCI_SelfBuild/gitlab` at `509696a4f` with local contract `442f357`.
Pipeline `2000` ran only `self-build` (job `6607`, 21m59s for the test).
The `fci-vuube2gb-` audit was empty, the runner settled and the target
was revoked. The retained image recipe and registry digest accompany
the verdict and log.

**Forgejo native self-build (2026-12-16).** `lane-1231180342` accepted
`TestForgeCI_SelfBuild/forgejo` at `b4c6238b9` with local contract `442f357`.
Run `741` executed only `go` (job `8163`) on `restricted-v2`; the test took
21m43s. The exact prefix `fci-dwisgnpm-` was empty, the runner settled and
the target was revoked. With this paired log, verdict and input record, the
recount reached 103 accepted invocations, 150 distinct leaves and 73 of
102 scenario names.

**Offline E2E (2026-12-16).** At `6db2c03da` with local contract `442f357`
and checksum-verified AMD64 CLI `7e082d1fbe9c`, all four race-tested packages,
offline fixtures, both live builds and all three lint profiles passed.
This included the npm and Go negative controls for skipped or unrelated
test results. Log: `offline-6db2c03da/offline.log`.

At `648bd63fc` with local contract `442f357`
and checksum-verified AMD64 CLI `7e082d1fbe9c`, all race packages, offline
fixtures, both live builds and all three lint profiles passed. The loopback
registry exercised real Cosign signatures with CycloneDX and SLSA attestations.
Log: `cross-648bd63fc/offline.log`. This does not establish a cross-forge copy.

At `9a3dc6709` with local contract `442f357`
and the checksum-verified AMD64 CLI (`7e082d1fbe9c`), `just test check-live-build lint`
passed all four race-tested packages, offline fixtures, both live builds
and all three lint profiles. Log: `offline-9a3dc6709/run.log`.

At `5b0c28946` with local contract `442f357`,
`just test check-live-build lint` passed all four race-tested packages,
the offline fixtures, both live builds and all three lint profiles.
Log: `offline-5b0c28946/run.log`.

At `b31836459` with local contract `442f357`,
`just test check-live-build lint` passed, including all eight public PR
fixtures staged through local Git remotes. The suite compared both pushed
trees, including the binary Gradle wrapper. Log: `offline-b31836459/run.log`.

At `264b1cccb` with local contract `442f357`
and the matching recorded amd64 CLI, `just test check-live-build` passed
all four race-tested packages, offline scenarios and both live builds.
All three `just lint` profiles reported zero issues. Test log and inputs:
`offline-264b1cccb/`.

At `c0d086f87` with local contract
`442f357` and CLI `8ce47138b`, `just test check-live-build` passed all
four race-tested packages, the offline scenarios and both live builds
(`offline-c0d086f87.log`).

At `90c255878` with local contract
`442f357` and CLI `8ce47138b`, `just test check-live-build` passed
the race suite, offline scenarios and both live builds
(`offline-90c255878.log`). The dispatch tests used a local HTTP server;
see `lane-260740108` below for active-job cancellation on GitLab.

At `ea63fc822` with local contract
`442f357` and CLI `8ce47138b`, `just test check-live-build` passed,
including the dedicated base-pair watchdog (`offline-ea63fc822.log`).

At `6c84a17c9` with local contract
`442f357` and CLI `8ce47138b`, `just test check-live-build` passed
the race tests, offline scenarios and both live builds
(`offline-6c84a17c9.log`).

At `78d001dd2` with local contract
`442f357`, the root build used Go 1.27.4 and `just test check-live-build`
passed under Go 1.27.5 with `GOTOOLCHAIN=local` and the built CLI
(`offline-78d001dd2-native.log`). An initial attempt inherited a 1.27.4
`GOROOT` and failed before tests. This verifies the split toolchains in
a workspace; independent module builds still need a published contract.

At `3096b7dc6` with local contract
`ac6069f`, `just test check-live-build` passed the race suite, offline
fixtures and both live and live/hosted compilation checks
(`offline-3096b7dc6.log`). This includes the shared interruption deadline.

At `89ae460f6` with local contract
`c6f96d5`, `just test` in `e2e/` passed the race suite and all `TestOffline`
checks with `live,hosted` tags (`offline-89ae460f6.log`). This includes
the meta-draft fixture, not a hosted meta-draft run. The separate live
recount found 64 accepted invocations with all required leaves present,
123 distinct leaves and 62 of 102 scenario names.

## Root race suite

At `b70000c06`, `go test -race -count=1 ./...` passed with Go 1.27.4,
`GOWORK=off` and `GOTOOLCHAIN=local`: 159 packages passed, 17 had no
tests. Log: `race-b70000c06/run.log`.

At `8ce47138b`, `just test-unit -timeout 15m` passed with Go 1.27.4,
`GOWORK=off` and `GOTOOLCHAIN=local`: 159 packages passed, 17 had no
tests. Log: `race-8ce47138b/run.log`.

At `b2b72f2aa`, Go 1.27.4 with `GOWORK=off` passed
`go test -shuffle=on -count=1 -race -buildvcs=false ./...` in one
invocation: 159 packages passed, 17 had no tests. The checkout was
inside a Go 1.27.5 workspace. The earlier `55c8d770e` run failed the
signing condition assertion and compiled guard workspace isolation.
Logs: `race-b2b72f2aa/run.log` and `race-55c8d770e/run.log`.

## Local black-box compatibility

At `b70000c06`, all 283 top-level tests passed on Linux amd64 with no
skips or failures in 941.678 seconds (`just test-strict -parallel=1 -timeout=75m`).
The suite, CLI and `swapfixture` binary matched the same clean revision.
Both binaries used Go 1.27.4. Log and hashes: `strict-b70000c06/`.

At `8ce47138b` the Linux amd64 suite and both clean Go 1.27.4 binaries
matched the same revision. All 282 top-level tests passed with no skips
or failures in 2396.056 seconds (`just test-strict -parallel=1 -timeout=75m`).
Log and binary hashes: `strict-8ce47138b/`.

On Linux amd64, `77dd2d026` passed all 282 top-level tests in 1925.473
seconds with zero skips or failures, including the loopback container
signature checks. `mise exec -- just test-strict -parallel=1` used the
verified `3a5cbb852` CLI and swap fixture. This predates the runtime
promotion history change. Log and inputs: `strict-77dd2d026/`.

On Linux amd64, `39495659a` passed all 282 top-level tests, including
the strengthened Gradle checks, in 890.312 seconds with zero skips or
failures. `mise exec -- just test-strict -parallel=1` used the same two
verified `3a5cbb852` binaries listed below. The frozen suite's log and
inputs are in `strict-39495659a/`.

On Linux amd64, the suite at `0c5368b4a` passed all 282 top-level tests
with zero skips or failures in 1049 seconds using
`mise exec -- just test-strict -parallel=1`. Go 1.27.4 built both binaries
from clean `3a5cbb852`. The retained log is `strict-0c5368b4a/run.log`.

| Input | SHA-256 |
|---|---|
| `FORGE_CI_TEST_BINARY` | `2c559b0f6bbd5f6e955bd5a59b045943b19a72b6dbc2fb82efd19f790b3a214c` |
| `FORGE_CI_TEST_SWAP_BINARY` | `d02e990ed157240afff7e58fb65c1a8298142278f69fbc5e940282436fc89003` |

On Linux amd64, `mise exec -- just test-strict -parallel=1` in `blackbox/`
passed 280 top-level tests with zero skips or failures in 817 seconds.
The suite at `33d19ddfb` was identical to `97505fc5f`, the frozen engine
source. The suite used its locked tools; Go 1.27.4 built `./cmd/forge-ci`
with `-buildvcs=false` and
the additional `-tags=swapfixture` only for the second binary.

| Input | SHA-256 |
|---|---|
| `FORGE_CI_TEST_BINARY` | `84a17509a03bba83449a01db89634dd726c1df65c2ec32e3b67ced3b5ccd5552` |
| `FORGE_CI_TEST_SWAP_BINARY` | `d397dede7fe13039129ae219c823a262142130dc11beb551c22a7f7a98e0a914` |

This local result does not establish a native CI run or provider acceptance.

## Forge Lab

Forgejo `lane-3527078137` at `c0d086f87` with local contract `442f357`
accepted `TestRelease_CargoAndNode/npm-app/forgejo` in run `740` at
`8baa2470b68f` with the isolated cache. The `fci-oyrykp4v-` audit was
empty and the target revoked.

GitLab `lane-1163404613` at `c0d086f87` with local contract `442f357`
accepted `TestRelease_CargoAndNode/npm-app/gitlab` with the isolated npm
cache. Pipeline `1989` ran at `4acdc03ce79c` under policy `4d9f3116729d`.
The `fci-5kevals2-` audit was empty and the target revoked.

Forgejo `lane-2982620737` at `51b48118e` with local contract `442f357`
rejected npm release run `739` with `EACCES` during the release build.
The `fci-zgqjemre-` audit was empty and the target revoked. In the pinned
Node image, UID 10001 with `HOME=/root` reproduced `EACCES` at
`npm pack` creating `/root/.npm/_cacache/tmp`. With `c0d086f87` the same
offline probe packed only `package/package.json` and emitted a CycloneDX
SBOM. The original trace markers did not identify the failing path.

At `51b48118e` with local contract `442f357`, Forgejo `lane-1777398805`
accepted both signed Cargo CLI releases: public SHA-1 run `737` at
`e1d4482d0011` and private SHA-256 run `738` at `5c8b55305b09`.
The `fci-ygdxytrs-` audit was empty and the target revoked.

GitLab `lane-1534984263` at `421c16db7` with local contract `442f357`
accepted `TestConsumer_Lifecycle/gitlab/private-sha256`. Review `1993`,
snapshot `1994` of `a6f48a4f00a8` and signed release `1996` at merge
`158ef9652cfe` shared one project. The refreshed scanner image specified
UID 10001 and both databases met the 48-hour limit. Its manifest and database
checksums are in `scanner-refresh-20261216/`. The `fci-4ywc6ceq-` audit was
empty and the target revoked.

GitLab `lane-2380105038` at `421c16db7` with local contract `442f357`
accepted `TestConsumer_Lifecycle/gitlab/public-sha1`. Review `1982`
preceded snapshot `1983` of `2376b678799b` and signed release `1985`
at merge `4c6d9000f820`. This retry used the pinned scanner image and
its 48-hour database limit. The `fci-chii6nx7-` audit was empty and
the target revoked.

GitLab `lane-280067724` at `90c255878` with local contract `442f357`
rejected linked public SHA-1 delivery. Review `1979` passed, but merge
snapshot `1980` failed in child `1981`, job `6544` (`script_failure`).
The parent markers did not establish a cause. The `fci-3rbvr4hs-` audit
was empty and the target revoked. `421c16db7` includes sanitized child
diagnostics for merge snapshots.

**Active-job interruption (negative control).** At `90c255878` with local
contract `442f357`, `interrupt-gl-90c255878/active.json` recorded GitLab
job `6507` running in project `2557`. SIGINT went only to the snapshot
launcher. Cleanup observed parent `1969`, child `1970` and job `6507`
all canceled. `lane-260740108` recorded `interrupted: true`, rejected the
required leaf and exited 130. Forge Lab reported idle, the `fci-fp3jiikp-`
audit was empty and the target was revoked. This is separate from the
successful snapshot and does not count toward accepted runs.

At `51b48118e` with local contract `442f357`, Forgejo `lane-3117508817`
accepted both meta releases: public SHA-1 run `734` and private SHA-256
run `735`. Both preserved the complete owner package inventory. The
`fci-obqxjxvs-` audit was empty and the target revoked. This retry did
not reproduce or explain the earlier inventory change.

At `90c255878` with local contract `442f357`, Forgejo `lane-1750050236`
was rejected. Public SHA-1 run `732` failed the owner package comparison;
the log did not identify which package changed or why. Private SHA-256
run `733` passed within the rejected lane. The `fci-4ad55hdp-` audit was
empty and the target revoked. `51b48118e` reports added, removed and
changed package IDs on mismatch.

Forgejo `lane-1179074211` at `90c255878` with local contract `442f357`
accepted `TestConsumer_ReviewedReleaseRequest/forgejo`. Review run `730`
preceded merge `32d85d82afa6`; snapshot run `731` built the reviewed
head `3874eaaaa6e2`. A fresh clone verified signed request object
`72e5e98f0b2c7055d47f37c2c2f1a2a521013de9`. The `fci-4ciavwlr-`
audit was empty and the target revoked.

GitLab `lane-929987793` at `d8ae16dea` with local contract `442f357`
accepted `TestConsumer_ReviewedReleaseRequest/gitlab`. After review
pipeline `1953`, merge `8673c3f8a3c0` triggered pipeline `1954`, which
built the reviewed head `f75595243e95`. A fresh clone verified signed
request object `d13ccbd2bb402aef9fbacd81d2d4ecbda649607e`. The
`fci-twzlsycp-` audit was empty and the target revoked.

Forgejo `lane-2257053360` at `8ce47138b` with local contract `442f357`
accepted private SHA-256 next-patch recovery. Run `726` retained its
unsigned build and original request and prepared tags. Run `727` produced
a fresh build and signed delivery for the next patch. No names remained
under `fci-oehfwwmc-`; the target was revoked.

At `8ce47138b` with local contract `442f357`, Forgejo `lane-2229208727`
accepted npm run `725` at `9b3c2f143b96`, including the `release.{version}`
template and the final exact-version audit for `@fcijor3/fci-module-1352`
version `0.1.0`. The `fci-zvbiwssu-` audit was empty. Publisher and target
were revoked. The successful run exercises ordinary cleanup; interrupted
writer ordering is covered offline. `just test check-live-build` passed
on the same revision (`offline-8ce47138b.log`).

At `648bd63fc` with local contract `442f357`, `lane-1220951452` passed
Forgejo-to-GitLab promotion and rollback with the strengthened signature
checks and Cosign v3.1.6. Both `fci-ifcjp67s-` audits were empty and both
providers idle. The package publisher and both target grants were revoked.

At `157b798e8` with local contract `442f357`, `lane-1585937444` accepted
Forgejo-to-GitLab promotion and rollback. Both signed Go and Rust generations
were read back after rollback. Both `fci-p26s5wmw-` audits were empty;
the Forgejo package publisher and both targets were revoked. The retained
recount through this run found 84 accepted invocations, 137 distinct leaves
and 70 of 102 scenario names, with every required leaf present.

GitLab `lane-2495106340` at `157b798e8` with local contract `442f357`
accepted pipeline `1944` at `36d87c0154f4`. The ordinary job used runner
`127` and the Kaniko job used the expected registration `128`. This tests
the shared naming rule against the existing registration, not a new
runner deployment. The `fci-m5hra3xl-` audit was empty and the target revoked.

Forgejo `lane-3810151611` at `db3e15d95` with local contract `ac6069f`
and GitLab `lane-557178417` at `157b798e8` with contract `442f357`
verified preview, promotion, journal rollback, fresh promotion and cleanup
of a two-child index. This checks recovery between processes, not a crash
during a write. Audits `fci-dkxkjdk2-` and `fci-bzvawa5b-` were empty and
both targets were revoked.

With local contract `ac6069f` at `db3e15d95`, both scratch audits were
empty and both targets were revoked:

- GitLab `lane-815330606` accepted the Kaniko release in pipeline `1940`
  at `aa2cfbc3c383` under policy `9a148497a915` (`fci-t6mcdlxr-`).
- Forgejo `lane-2976081387` verified all three private SHA-256 Rust
  development images and rejected a different revision for each
  (`fci-gyfnt3da-`). The publisher was revoked separately.

Forgejo `lane-636755108` at `70ebe8669` with contract `c6f96d5` accepted
the unsigned and signed resolved image plans (runs `722` and `723`),
including separate release destinations, runner routing and downloaded
ledgers. The `fci-qdbplrm4-` audit was empty and publisher revocation
succeeded. The target file disappeared after the revoke command timed out;
its completion message was unavailable.

GitLab `lane-2220460537` and Forgejo `lane-3209259328` at `db3e15d95`
with local contract `ac6069f` each accepted all four public/private SHA-1
and SHA-256 checkout cases using the shared repository creation API.
Both audits (`fci-7cyfdsi6-`, `fci-3kmtgjkg-`) were empty and both
targets were revoked. The retained verdicts through these runs cover
78 accepted invocations, 132 distinct leaves and 67 of 102 scenario
names, with no required leaves missing.

At `9a4cb6400` with local contract `c6f96d5`, `lane-3448120736` accepted
the signed GitLab Cargo CLI release in pipeline `1936`, commit `6060d324af23`
under policy `7b6fca08835c`. The `fci-gmyzfzje-` audit was empty and the
target was revoked.

With local contract `c6f96d5`, the following runs had empty scratch audits
and revoked targets:

- GitLab Buildah `lane-4229700353` at `9a4cb6400`, pipeline `1935`,
  bound both jobs to privileged registration `129` for `2a3db8bd4c4d`.
- Forgejo Rust `lane-1615442943` at `17a604c2e`, public SHA-1, verified
  all three tagless image digests and rejected an alternate revision.
  The package publisher was revoked separately.

At `17a604c2e` with local contract `c6f96d5`, `lane-2031914054` accepted
Forgejo producer `719` and fresh Go module consumer `720`. Both the tag
and module receipt matched the verified signed release commit. The
`fci-pstjgeze-` audit was empty and the target was revoked.

At `17a604c2e` with local contract `c6f96d5`, `lane-1688545225` verified
GitLab base-image signing and promotion for source `1d61dcc89507` and
digest `sha256:732112270d7e59418a8c080b134b24cabd67d250d0d0147a97ed95ba5c280aa4`.
The wrong workflow was refused before writing the final tag. Promotion
and retry preserved the digest. The `fci-qlfyjs6v-` audit was empty and
the target was revoked.

At `17a604c2e` with local contract `c6f96d5`, `lane-2933251110` accepted
the signed GitLab npm application release in pipeline `1931` under policy
`c70bf2ed5d50`. This run used separate Node and release job images.
The `fci-n764h7yi-` audit was empty and the target was revoked. This pass
does not establish the cause of the earlier changelog failure in `1901`.

With local contract `c6f96d5`, both scratch audits were empty and both
targets were revoked:

- Forgejo `lane-136387659` at `39606791a`, run `718`, verified the exact
  workflow identity and issuer for `9fb1fc7de78a` against the lab Fulcio CA.
- GitLab `lane-354633342` at `17a604c2e`, pipeline `1930`, published with
  `release-{version}` and verified `release-0.1.0`, fresh installs, identical
  retry and changed-byte refusal.

At `e53b53288` with local contract `c6f96d5`, `lane-3794367894` accepted
GitLab retention pipelines `1922` and `1926` under policy `dadb8f78f70a`.
Both release bodies matched the signer notes. Only the older executable
expired, with HTTP 404 at its original upload. The `fci-lcjfh6kd-` audit
was empty and the target was revoked.

At `90c255878` with local contract `442f357`, `lane-1407209568` accepted
`TestGitLabSnapshot_Files/gitlab`. The shared dispatcher created the sole
parent pipeline `1964` on `main` at `75a8566b1b79`. Both Linux binaries
and their receipt matched source `ad650618408d`. The `fci-hzebcjhf-` audit
was empty and the target revoked. This run exercised successful dispatch,
not interruption.

At `e53b53288` with local contract `c6f96d5`, `lane-1671733759` accepted
GitLab single-image snapshot `1918` and multi-image snapshot `1920`.
Both exercised API-only requests on the `main` branch, restricted job
tokens, exact parent inventories and unchanged branches. The `fci-oqrwq7cz-`
audit was empty and the target was revoked.

With local contract `442f357`, Forgejo `lane-3741009975` at `51b48118e`
accepted `TestRelease_GoCLI/forgejo` in run `736` at `7aa509ce2029`.
GitLab `lane-1447586321` at `90c255878` accepted consecutive Go releases
in pipelines `1971` and `1975`, including both release body comparisons
under policy `5878d47b5255`. The `fci-abzihw4c-` and `fci-qp27jlwj-`
audits were empty and both targets revoked.

At `7c72825e4` with local contract `c6f96d5`, GitLab `lane-1185079786`
accepted consecutive Go releases in pipelines `1910` and `1914` under
policy `7f0469d9b1d7`. Both build and signer archives matched publication,
and checksum verification refused modified content, changed signatures and
an unrelated key. This predates the release body comparison in `b13f285c2`.
The `fci-ehvpjiq2-` audit was empty and the target was revoked.

At `7c72825e4` with local contract `c6f96d5`, GitLab `lane-2971540322`
accepted keyless signing in pipeline `1907`. The job signed a blob bound
to `310cf8ffccd1` and verified the exact workflow identity and issuer
against the lab Fulcio root. The `fci-qt5ojowe-` audit was empty and
the target was revoked. `just test` also passed on this frozen checkout,
including offline OIDC scope checks for both providers.

During the seventh k3s restart (Kine transaction commit failure at
21:18:27 UTC on 2026-12-15), two runs at `5d29d2cee` with local contract
`c6f96d5` lost connectivity. Both verdicts were rejected:

- GitLab `lane-519868583`, Fulcio pipeline `1906`: job `6245` reported
  `runner_system_failure` and connection refusal. The runner manager
  reported success for `6244` despite a cleanup connection refusal.
- Forgejo `lane-191967590`, private SHA-256 next-patch recovery:
  interrupted run `716` was cancelled, but `717` failed with publication
  and summary failures and connection refusal/reset markers.

The `fci-w6mh6p2h-` and `fci-y4rdlnxl-` repository audits were empty and
both targets were revoked. Repository cleanup did not establish runner
quiescence. The pod for terminal GitLab job `6244` was evicted using
its UID and resource version; deletion was confirmed.

At `5d29d2cee` with local contract `c6f96d5`, GitLab `lane-566091621`
accepted multi-image snapshot pipeline `1904`. Policy `146dab033c10`
published the application and worker from `df896dbc0b53` at distinct
digests (`0b7de5991097` and `bb651f3ea054`). The `fci-r2yhpydc-` audit
was empty and the target was revoked.

At `5d29d2cee` with local contract `c6f96d5`, GitLab `lane-1532464124`
accepted the single-image snapshot. Pipeline `1902` used policy
`e50e0c31b3a2` and source `834c2c9b4de5` and published
`sha256:5fbc56540e9b9bafb96a6a60af39d1a2c469ee5a6521a61e06d92ad6986a44a9`.
The `fci-5a26r2v5-` audit was empty and the target was revoked.

At `0cf775b39` with local contract `61bf7dc`, Forgejo `lane-3917452975`
accepted private SHA-256 post-build recovery. Run `715` preserved the
original build (`15014`), matching signed handoff `15028` and published
files at `v0.1.0`. The `fci-khafqee4-` audit was empty and the target
was revoked. This does not establish why run `714` failed.

At `339a8534a` with local contract `c6f96d5`, GitLab `lane-893674834`
rejected the signed npm release. Parent `1900` and child `1901` failed
at `Prepare: changelog` (job `6219`, `script_failure`). The trace markers
did not establish a cause. The `fci-ge35yn3p-` audit was empty and the
target was revoked.

At `339a8534a` with local contract `c6f96d5`, GitLab `lane-2779441893`
accepted the signed Maven library release. Pipeline `1896` ran at
`74e421d0f533` with policy `96c606205e0e`. The `fci-cytpfxsy-` audit was
empty and the target was revoked.

At `339a8534a` with local contract `c6f96d5`, GitLab `lane-3958753648`
accepted npm registry publication and consumption in pipeline `1895`.
The `fci-4chjmgno-` audit was empty and the target was revoked.

At `969b426c4` with local contract `61bf7dc`, Forgejo `lane-3238183214`
was rejected. Private SHA-256 run `714` failed before the post-build
checkpoint (jobs `7805` and `7807`). The terminal inventory did not
identify the cause. The `fci-ogukjtzq-` audit was empty and the target
was revoked.

At `90c255878` with local contract `442f357`, GitLab `lane-3127660326`
accepted all three post-write promotion retries through the shared retry
helper: single (`1966`), multi (`1967`) and cancellation (`1968`). The
`fci-ro4oucyy-` audit was empty and the target revoked. This exercises
job recovery, not launcher interruption.

At `339a8534a` with local contract `c6f96d5`, GitLab `lane-4110423181`
accepted promotion recovery after registry writes. Pipelines `1892` and
`1893` failed after single- and multi-image writes; `1894` was canceled
at the post-write checkpoint. Native retries preserved the original journal
and candidate and final digests. The `fci-ushu2ezu-` audit was empty, the
target was revoked and GitLab returned to idle.

At `969b426c4` with local contract `61bf7dc`, Forgejo `lane-1183751515`
accepted exported Maven JAR and AAR release and snapshot publications in
runs `712` and `713`. The `fci-psgo3hek-` audit was empty. Both credentials
were revoked and the publisher files removed.

At `969b426c4` with local contract `61bf7dc`, Forgejo local lending
accepted the two-minute idle case (`lane-430354052`, runner `116`) and
immediate cancellation (`lane-1896493252`, runner `117`). Neither unused
runner received work. Both audits (`fci-7spcgle4-`, `fci-wx7z2rdw-`) were
empty and both targets were revoked. All five local cases now have verdicts.

At `339a8534a` with local contract `c6f96d5`, GitLab `lane-110073807`
accepted exported Maven JAR and AAR release and snapshot publications in
pipelines `1890` and `1891`. The `fci-262idsep-` audit was empty and the
target was revoked.

At `339a8534a` with local contract `c6f96d5`, GitLab `lane-4009154767`
verified advisory and blocking native and raw scanning uploads (pipelines
`1887`/`1888`, jobs `6177`/`6179`). Findings ingestion was not selected.
Snapshot pipeline `1889` verified that only the publisher received the
inert registry variables and storage overrides. The `fci-4f3w7iy5-`
audit was empty and the target was revoked.

At `339a8534a` with local contract `c6f96d5`, GitLab `lane-4088574152`
accepted all eight remaining checks from rejected `lane-830065575`:
native artifact handoff (`1886`), prerelease policy, web links and
attachment, and public/private SHA-1 and SHA-256 object-format round trips.
The `fci-yakau2ce-` audit was empty and the target was revoked.

At `969b426c4` with local contract `61bf7dc`, Forgejo local lending
accepted artifact readback (`lane-3743837447`, job `7799`, runner `114`)
and repository isolation (`lane-1907523261`, job `7801`, runner `115`).
The unrelated job stayed unclaimed. Both audits (`fci-4gahev6z-`,
`fci-htxqa5bu-`) were empty and both targets were revoked.

At `339a8534a` with local contract `c6f96d5`, GitLab `lane-3043429108`
accepted file snapshots. Neither seed push created a pipeline. The only
parent was API request `1884` on `e4777da67f24`, building `a8184fc23549`.
This verifies the project creation and snapshot checks. The new Forge Lab
runner retry configuration was not deployed for this run.

At `969b426c4` with local contract `61bf7dc`, Forgejo `lane-1230155414`
accepted local lending `job`: runner `113` executed job `7798`. This
does not cover the other lifecycle cases or hosted dispatch. Both scratch
audits (`fci-kkbp7scz-`, `fci-o6q66avk-`) were empty, both targets were
revoked and both job scopes returned to idle.

At `969b426c4` with local contract `61bf7dc`, Forgejo `lane-3767628993`
accepted the strengthened Maven reactor check at development `a6a901bd421e`.
After the app-only smoke test, Maven resolved sources and Javadoc for the
app and transitive library. All nine cached files and independent registry
downloads matched the build. The `fci-2fedybtp-` audit was empty. Both
credentials were revoked and the publisher files removed.

At `7c2abf396` with local contract `61bf7dc`, GitLab `lane-830065575`
was rejected despite eight passing leaves. Seed pushes launched Auto DevOps
pipelines `1881` and `1882` before the snapshot policy was pinned. The
requested pipeline `1883` failed during runner preparation (`6169`).
At 20:11:32 UTC k3s exited on a fatal SQL transaction commit error; the
runner reported Kubernetes API connection refusals during preparation and
cleanup. The target was revoked after an empty `fci-bvj53ibu-` audit.
Eight orphan pods matched terminal jobs on project `2453`; eviction with
UID and resource-version preconditions restored idle status.

At `27141cb04` with local contract `61bf7dc`, Forgejo `lane-2813369904`
accepted runner registration, prerelease policy for `v0.0.6-rc.1` and
file snapshots on public SHA-1 (`705`) and private SHA-256 (`706`).
Both snapshots verified the Linux amd64 and arm64 executable architectures
and receipt hashes. No names remained under `fci-hm7qjvan-`; the target
was revoked.

At `7c2abf396` with local contract `61bf7dc`, `lane-293117194` accepted
`TestGitLabRelease_InterruptedGoCLI/gitlab`. Request `cee52839f99d`
started parent `1876` and child `1877`. The harness cancelled collection
job `6146` and retried it as `6152`. Signed delivery and preservation of
the prepared refs passed. No names remained under `fci-4vorduhu-`; the
target was revoked.

At `27141cb04` with local contract `61bf7dc`, Forgejo `lane-2824458598`
accepted the clean PR (`701`), controlled private-head finding (`702`)
and missing-secret refusals on public and private repositories (`703`,
`704`). The owner package inventory stayed unchanged. No names remained
under `fci-wa77wmc5-`; the target was revoked.

At `7c2abf396` with local contract `61bf7dc`, GitLab `lane-2626442882`
accepted the clean MR gate (`1870`), controlled private-head finding
(`1871`) and release serialization across mirrored child pipelines.
No names remained under `fci-efwedyqz-`; the target was revoked.

At `27141cb04` with local contract `61bf7dc`, Forgejo `lane-2027880463`
accepted `TestForgejoMavenReactorConsumer_Development/forgejo`.
The fresh consumer resolved the application and its transitive library
from development `32078a30c3a1`, distinct from main `28771e09f498`.
Registry downloads matched the reactor build handoff for all nine files.
The `fci-i6iyvrze-` audit was empty. Both credentials were revoked and
the private publisher files removed.

At `7c2abf396` with local contract `61bf7dc`, GitLab `lane-355493236`
accepted seven cases. Pipeline `1867` confirmed ordinary runner `127`
and exclusive `kaniko-userns` builder `128`. Pipelines `1868` and `1869`
checked out the public SHA-1 and private SHA-256 consumer commits rather
than the component revision. Minimal public and private branch protection
passed, as did deploy-key-only pushes to `main` for both consumer formats
(projects `2434` and `2435`). The `fci-jcvlywnp-` audit was empty and
the target was revoked.

At `7c2abf396` with local contract `61bf7dc`, `lane-1666466346`
accepted `TestGitLabRelease_ConsumerInterruptedRecovery/gitlab`.
Parent `1863` dispatched child `1864` for request `971ed7d535dd`.
Cancellation at checkpoint `6109` left the staged candidate intact,
the new release tag absent from both registries and the previous
publication unchanged. Retrying the same child preserved the publisher
receipt byte-for-byte and promoted the original candidate
`sha256:94a8140991a2e6b6bbcdb9a09830df85ec52b52cbeefaf5814ffa3dccd57b276`.
Signed delivery, prepared refs and retry history passed verification.
The `fci-cyoiygma-` audit was empty and the target was revoked.

At `27141cb04` with local contract `61bf7dc`, `lane-4221650417`
accepted both Forgejo `TestForgejoLayer_NPMApplicationDevelopment` cases.
The public SHA-1 source `4c26dd6eb5f4` and private SHA-256 source
`ca62e5ba51e4` each had one workflow run. Both passed the source-bound
package check, retained artifact and registry image checks, and ref
readback. The `fci-s3zw7vxn-` audit was empty. Both credentials were
revoked and the private publisher files removed.

At `27141cb04` with local contract `61bf7dc`, `lane-1903192447`
accepted `TestSecurity_RejectPreseededProvenance/forgejo`. Run `697`
on request `20b4352e5a8e` refused the preseeded provenance before
publication. The prepared release refs and bot signatures were verified.
No names remained under `fci-zjnaktrq-`; the target was revoked.

At `27141cb04` with local contract `61bf7dc`, `lane-1562507431`
accepted `TestInRunner_VersionCommitsTheChangelogRelease/forgejo`.
Preview `693` left the remote unchanged. Run `694` signed the release
at `10e9002dabe7`; conflict `695` and retry `696` preserved the remote
branch and tag objects. The `fci-tlmeenjj-` audit was empty and the
target credential was revoked.

Forge Lab `ea74784c` with local contract `442f357` reported a 512 MB
k3s GitLab instance limit. The read-only `gitlab-artifact-limit
--check-at-least` passed at 512 and refused 2048. The runtime retry
assertions at `6c84a17c9` have offline coverage only. Recheck capacity
before running the complete matrix and retrying the base promotion.

At `7c2abf396` with local contract `61bf7dc`, `lane-3725514409`
rejected GitLab runtime pipeline `1862`. Failed job traces included
overlay selection, native import, user smoke and receipt writing.
GitLab returned HTTP 413 on artifact uploads for jobs `6070` and `6072`
at the 512 MiB boundary (`uploads.jsonl`). Job `6068` also failed;
the combined markers cannot establish its cause. No names remained
under `fci-akrki6tr-` and the target was revoked.

At `27141cb04` with local contract `61bf7dc`, `lane-802285241` accepted
the seven private SHA-256 Forgejo `TestForgejoLayer_QualityPolicy` cases.
Runs `686`–`692` covered both missing-linter refusals, clean code,
reporting and enforcement of a controlled assertion, and both compilation
failures. No names remained under `fci-5xr7ru2i-`; the target was revoked.

At `27141cb04` with local contract `61bf7dc`, `lane-2952544693`
accepted all seven public SHA-1 Forgejo `TestForgejoLayer_QualityPolicy`
cases. Runs `679`–`685` refused a missing linter in both modes, passed
clean code, reported or blocked a controlled assertion according to
policy and blocked compilation errors in both modes. The `fci-ssy5rutc-`
audit was empty and the target credential was revoked.

At `b3e6a3c55` with local contract `61bf7dc`, `lane-1311145098`
rejected GitLab runtime pipeline `1861`. Jobs `6037`–`6043` failed
after CLI staging, before reporting a storage driver. Running the same
CLI in the builder with `GITLAB_CI=true` reproduced a missing `CI_OUTPUT`
error. The scoped audit found no names under `fci-knonzyf6-` and the
target credential was revoked.

At `213f8d80d` with local contract `61bf7dc`, `lane-1376251404`
accepted `TestGitLabPromotion_NamedStageMultiImageRollback/gitlab`.
Pipeline `1860` at `70241925ecd7` failed after both QA writes, then
retried the failed job. Rollback from the original journal restored
both QA pointers. Both signed generations of the Go and Rust images
retained their digests and provenance. The `fci-r4rhgedd-` audit was
empty and the target credential was revoked.

At `27141cb04` with local contract `61bf7dc`, `lane-1307857747`
accepted `TestPackages_PublishAndConsumeRoundTrip/forgejo`. Run `678`
at `7d11875f4f06` waited for changelog rendering before the Maven version
bump. A fresh Maven consumer resolved `0.1.0` from the scratch registry;
the main, sources and Javadoc JARs matched the signed release byte for
byte. No names remained under `fci-wxzmtvew-`. Both the package publisher
and target credentials were revoked.

At `2d73f2a2f` with local contract `61bf7dc`, `lane-3801167383`
rejected GitLab runtime pipeline `1859` at the 40-minute deadline.
Cleanup preserved active project `2415`. Two matching terminal inventories
later confirmed all seven builds (`6004`–`6010`) failed with
`runner_system_failure`. Kubernetes reported six 20 GiB build-container
evictions and one 21 GiB pod eviction (`evictions.tsv`). Publication,
signing and promotion were skipped. After idle verification the scoped
reset removed the one remaining project under `fci-osdmcfn7-`; a second
audit found none and the contract was revoked. `b6855c3bb` uses the
engine's layered storage probe. Pipeline `2003` later verified smoke and
branch promotion.

At `213f8d80d`, local contract `61bf7dc`, `lane-213146694` rejected
`TestPackages_PublishAndConsumeRoundTrip/forgejo` (run `677`) before
fresh consumption. The trace identified HTTP 404 but not the request.
The version job downloaded the changelog without waiting for its producer.
No names remained under `fci-4zv77lm4-`; both credentials were revoked.

At `213f8d80d`, local contract `61bf7dc`, `lane-2749364625` accepted
both Forgejo `TestInRunner_NativeMavenPublications` cases. Release `675`
and snapshot `676` matched the pre-deploy hashes of the POM and three
JARs. Anonymous Maven resolution returned the same main, sources and
Javadoc archives. The changed release POM was refused with HTTP 409.
No names remained under `fci-vqdrrqfc-`; the publisher and target
credentials were revoked.

At `213f8d80d`, local contract `61bf7dc`, `lane-225000375` accepted
`TestPackages_NPMRegistry/forgejo` (run `674`). The runner verified
the dist-tag and exact version, installed and exercised the package
with and without authentication, and rejected changed content at the
same version. No names remained under `fci-cgmabbof-`; the publisher
and target credentials were revoked.

At `213f8d80d`, local contract `61bf7dc`, `lane-1782682507` accepted
`TestPackages_GradleFreshConsumer/forgejo` (run `673`). The fresh consumer
resolved and ran the library. Independent registry readback verified POM
and module coordinates, the Gradle metadata marker and producer version,
both API and runtime variants against the published JAR, and the class
and source entries. No names remained under `fci-qfzdl6ae-`; the publisher
and target credentials were revoked.

At `8e004daa4`, local contract `61bf7dc`, `lane-931074053` accepted all
four `TestForgejoLayer_LintFinding` cases. Runs `669`–`672` checked the
same single Go self-assignment finding in report and enforce modes on
public SHA-1 and private SHA-256 repositories. No names remained under
`fci-bnxlqrni-`; the contract was revoked.

At `8e004daa4`, local contract `61bf7dc`, `lane-2784121426` accepted
`TestPackages_GoModuleFreshConsumer/forgejo`. After release run `667`,
consumer `668` started with an empty module cache, verified the downloaded
module's origin ref and commit against the release, and ran the consumer.
No names remained under `fci-w7zzrw23-`; the contract was revoked.

At `9e309b834`, local contract `61bf7dc`, `lane-227580304` rejected
`TestSelf_RuntimeImages/gitlab` (pipeline `1858`). The build reached OCI
import and user smoke. Job `5975` reported script failure; jobs `5976`–`5981`
reported runner system failures. The trace included exit 127 but did not
identify the missing executable. Locally, nested Podman in builder
`26eec54e4730` failed with exit 127 looking for `pasta`; the same imported
probe passed with `--network=none` on a privileged rootless builder.
No names remained under `fci-5sxxvwzv-`; the contract was revoked.

At `8e004daa4`, local contract `61bf7dc`, `lane-2219452214` accepted
four Forgejo cases. Run `663` transferred binary files between jobs
without checkout (`TestArtifact_NativeHandoff`). Runs `664` and `665`
verified interrupted handoff recovery on public SHA-1 and private SHA-256
repositories (`TestForgejoArtifact_RerunAfterInterruption`). Run `666`
verified that the summary reached the runner's summary file rather than
the command log (`TestRunner_NativeStepSummary`). No names remained under
`fci-zpbzve4p-`; the contract was revoked.

At `d8ae16dea`, local contract `442f357`, `lane-2462461286` accepted
`TestForgejoRelease_ConsecutiveRetention/forgejo/private-sha256`.
Run `728` deleted no files. Run `729` removed only the two older Linux
executables. Both detached signatures, all other asset bytes and the
original release metadata survived. The `fci-r7nuxbfh-` audit was empty
and the target revoked.

At `8e004daa4`, local contract `61bf7dc`, `lane-3037381434` accepted
`TestForgejoRelease_ConsecutiveRetention/forgejo/public-sha1`. Signed Go
release `661` deleted no files. Release `662` removed only the two older
executables. Both detached signatures, the remaining asset bytes and
the older release metadata were preserved. No names remained under
`fci-2xtlpzn3-`; the contract was revoked.

At `8e004daa4`, local contract `61bf7dc`, `lane-1392622779` accepted
all four Forgejo `TestRepository_ObjectFormatRoundTrip` combinations
(public/private, SHA-1/SHA-256) and both `TestWebURLs_ResolveOnEveryForge`
cases (`links`, `attachment`). No names remained under `fci-52trskbt-`;
the contract was revoked.

At `8e004daa4`, local contract `61bf7dc`, `lane-1261669037` accepted
`TestRelease_AssetRetentionPreservesEvidence/forgejo`. The CLI preview
preserved both releases. Applying the policy deleted only the older
`app.tar.gz` and retained the evidence and release metadata. No names
remained under `fci-nkoomrq7-`; the contract was revoked. This direct
API check does not exercise retention in a signed workflow.

At `92ad1d10c`, `lane-288716484` rejected GitLab runtime pipeline `1857`.
The trace reached CLI staging and layout build, then included `failed to
download`. Job `5946` separately reported `runner_system_failure`. The
pinned Debian slim image uses HTTP for both APT sources; the lab job
namespace permits DNS and TLS but not HTTP. The trace alone does not
identify the download. No names remained under `fci-jiq5edz4-`; the
contract was revoked.

At `ffb2c118e`, `lane-2245726935` rejected
`TestForgejoRelease_ConsecutiveRetention/forgejo/public-sha1`. The first
run `660` failed in `Promote: images` and `Summary: release` before the
retention assertions. The trace markers did not identify the failing
command. No names remained under `fci-n4hitzic-`; the contract was revoked.

At `ffb2c118e`, local contract `61bf7dc`, `lane-3687128502` accepted
`TestForgejoRelease_InterruptedRecovery/forgejo/public-sha1`. Go release
run `658` remained cancelled after build upload. Run `659` built the next
patch afresh. Both requests and prepared tags survived, with only the new
release published and owner packages unchanged. No names remained under
`fci-jjfxu7ty-`; the contract was revoked.

At `f09bc86f9`, `lane-415364689` rejected GitLab runtime pipeline `1856`.
The build jobs reached engine fetch and reported the binary directory
ownership guard before staging. No names remained under `fci-n6kpexig-`;
the contract was revoked.

At `be2873224`, `TestSelf_RuntimeImages/gitlab` was rejected in
`lane-17220467`. Pipeline `1855` reported `script_failure` for jobs
`5888`–`5894`. The original diagnostics did not identify a failing command.
No names remained under `fci-3p6tr4x6-`; the contract was revoked.

At `efff97e65`, local contract `61bf7dc`, `lane-1003071568` accepted both
GitLab leaves of `TestInRunner_NativeMavenPublications`: release pipeline
`1853` and snapshot pipeline `1854`. Each standalone `publish` job's
pre-deploy hashes matched the registry POM, main, sources and Javadoc JARs.
Anonymous Maven resolution returned the same three JARs. No names remained
under `fci-k4uhdqa6-`; the contract was revoked. Pipelines `1851` and `1852`
remain rejected because the harness expected a two-job check component.

At `ffb2c118e`, local contract `61bf7dc`, `lane-2450472133` accepted
`TestForgejoRelease_RerunAfterBuild/forgejo/public-sha1`. Run `657`
reused the original build task and prepared commit
`b792ac5d366a2215f17b6915d331f25d1632f5ec`. The test captured `build-dist`
`14680` before cancellation and compared its payloads with `signed-dist`
`14694` and the published `v0.1.0` release. Owner packages were unchanged.
No names remained under `fci-hrwhbwls-`; the contract was revoked.
Run `656` remains rejected: it expected the old artifact IDs to remain
visible after the rerun.

The GitLab consecutive base retry at `41e047444`, `lane-695701566`, was
rejected during the first release. Child pipeline `1848` of `1847` reported
`runner_system_failure` for jobs `5878` and `5882`. No names remained under
`fci-gf6eeqnh-`; the contract was revoked.

At `41e047444`, local contract `61bf7dc`, `lane-3753911712` accepted
`TestRelease_AssetRetentionPreservesEvidence/gitlab`. The direct CLI trial
verified retained evidence hashes and release metadata across both passes,
including the restored checksum and SBOM variants. No names remained under
`fci-unzx7shw-`; the contract was revoked.

At `3a5cbb852`, local contract `61bf7dc`, `lane-2114049647` accepted
`TestSecurity_RejectPreseededProvenance/gitlab`. Pipeline `1843` at
`a287ec758cf169b43b76e5b30f442c283a71a7b0` refused the preseeded provenance.
No names remained under `fci-st67c6uq-`; the contract was revoked.

At `3a5cbb852`, local contract `61bf7dc`, `lane-4057625331` accepted
`TestRelease_Meta/forgejo/private-sha256`. Run `655` verified the metadata-only
release requested at `396fba5f2f88620dc7cbcd15c7fc94239fed9c33fc2069765dc66f261ddc3808`
and unchanged owner packages. No names remained under `fci-xxhrujjg-`;
the contract was revoked.

At `3a5cbb852`, local contract `61bf7dc`, two further lanes passed:

- `TestForgejoRelease_RerunAfterInterruption/forgejo/private-sha256`
  (`lane-2931297436`): run `654` recovered `v0.1.0` at prepared commit
  `21eb0666a2e2e63850f14b7b68fef1f758e8eb9021167d86f20e6568540360c4`.
  This and run `653` interrupted before build, not after artifact upload.
- `TestRelease_GoCLI/gitlab` (`lane-989880959`): pipeline `1839` passed
  at request `a75f004dead59938055c55e81c084b2caff1a5bd`.

The scoped audits found no names under `fci-v66awdfu-` or `fci-shbbfpw2-`.
Both contracts were revoked.

Forgejo accepted `TestForgejoRelease_RerunAfterInterruption/forgejo/public-sha1`
at `3a5cbb852`, local contract `61bf7dc`, `lane-825294651`. Run `653`
recovered request `28bab10698ab88137f555d239edab73c9d3df55f` without
repeating preparation. The native retry kept prepared commit
`3009d0bad4a5b5fc340c49f9173c7a88584550ed` and published `v0.1.0`.
The original publication placeholder expanded into a runnerless caller
and verified signing and delivery jobs. No names remained under
`fci-qvnbo45j-`; the contract was revoked. Run `652` remains rejected.

GitLab `lane-1083026650` at `ea63fc822` with local contract `442f357`
accepted `TestGitLabRelease_Consecutive/gitlab/base`. Pipelines `1956`
and `1960` produced byte-identical signed inventories. The second release
reported reuse for base, debug and tools; all three input IDs and verified
registry digests matched the first release. The `fci-r6notumb-` audit was
empty and the target revoked.

GitLab `lane-691116660` at `8ce47138b` with local contract `442f357`
was interrupted during independent Cosign readback after pipelines `1945`
and `1949`. The 45-minute launcher exited 130 and rejected the lane.
The `fci-ga6w546x-` audit was empty and the target revoked. `ea63fc822`
budgets both sequential releases for this exact plan.

GitLab **rejected** `TestGitLabRelease_Consecutive/gitlab/base` at
`9f7433f29`, `lane-1860091052`. Pipeline `1831` passed the first delivery
checks. Pipeline `1835` failed in child `1836`; the runner recorded
`runner_system_failure` for job `5812` after Kubernetes refused connections
during environment preparation and cleanup. The failed job's orphaned pod
was evicted by UID after confirming the project was gone. No names remained
under `fci-uc7ozjix-`; the contract was revoked. The fresh two-release
pass above established reuse.

GitLab accepted `TestGitLabRelease_PrivateParent/gitlab` at `9f7433f29`,
local contract `8b1d947`, `lane-350570911`. Pipeline `1827` ran at
`4f4da25577492f5fe6f92b9522a9031fcfcd7069`. The issued pull-only reader
resolved all three signed image digests. Anonymous reads failed, and the
reader could not access a separate private image that its publisher had
successfully read back. No names remained under `fci-rdrxc75c-`; the
contract was revoked.

Forgejo accepted all five request refusals at `e5e4439c5`, local contract
`8b1d947`, `lane-3774133381`. Runs `647`–`651` covered an unsigned request
and both wrong-signer and missing-trust-file cases in public and private
repositories. Preparation rejected each request for the expected reason.
The build had no task; the publication caller was runnerless and unexpanded.
No signing or publishing jobs appeared. Refs, release and package checks
passed, with only the changelog handoff retained. No names remained under
`fci-qu2cyagg-`; the contract was revoked.

GitLab accepted `TestRelease_BaseGraph/gitlab` at `d92c6a05c`, local
contract `8b1d947`, `lane-1090346970`. Pipeline `1823` prepared
`b20b0472824311269a1e4eb8f99beea9817680c7` from request
`c2e02084a28de1c39df1d548912653e893b175f7`. The release included the
ordinary promotion job. Independently computed input tags for `base`,
`debug` and `tools` resolved to the signed inventory digests and each
Cosign verification passed. No names remained under `fci-wdhoancu-`;
the contract was revoked. The log and verdict are in persistent storage.

Forgejo `lane-808944913` at `083aded6f` was rejected. The unsigned request
(run `645`) and public wrong-signer case (run `646`) passed, including
the runnerless caller checks. Three remaining cases could not open the
git-cliff archive in temporary storage. No names remained under
`fci-ei7nxte2-`; the contract was revoked.

Forgejo accepted `TestRelease_Meta/forgejo/public-sha1` (run `643`) and
`TestRelease_GoCLI/forgejo` (run `644`) at `db2aa84b5`, local contract
`8b1d947`, `lane-3500139617`. Both exercised the explicit preparation and
build success gate. The private SHA-256 meta-release was not selected.
No names remained under `fci-uatyk5ex-`; the contract was revoked.

GitLab `lane-111431702` at `db2aa84b5` rejected `TestRelease_BaseGraph/gitlab`:
pipeline `1819` included `Promote: images`, which the harness expected only
for container releases. The static template also requires it for base stages.
`d92c6a05c` requires that job on the ordinary runner for both release types.
No names remained under `fci-gpiltloz-`; the contract was revoked.

GitLab accepted `TestRelease_ContainerKaniko/gitlab` at `0388294ff` with
local contract `8b1d947`, `lane-4053811668`. Pipeline `1815` at request
`c6cf55e6589111db319d8f5e3bcd8afbaf716bc8` imported the private staging
image using the job token and published to a different private project
on the same registry. The signed amd64 executable matched both the build
context and `/service` in the published image. Signature and provenance
checks passed. No names remained under `fci-mpvvzavl-`; the contract was revoked.

Forgejo `lane-1731657066` at `97505fc5f` rejected all five request cases.
Runs `638`–`642` still reported nonzero tasks for failed publication callers
with explicit dependency gates. Forgejo 17.0.2 [creates a placeholder task
without dispatching the caller](https://codeberg.org/forgejo/forgejo/src/tag/v17.0.2/services/actions/job_emitter.go#L646).
The adapter now checks the caller's dependencies, routing and full job
inventory. These earlier runs lack that evidence. No names remained under
`fci-5i7bkfsy-`; the contract was revoked.

GitLab accepted both **upload** leaves of `TestGitLabReports_ContainerScanningIngestion`
in `lane-3424178887` at `6287bc045` with local contract `8b1d947`.
The advisory pipeline `1813` (producer `5675`) and blocking pipeline `1814`
(producer `5677`) each retained the verified raw Trivy and native GitLab
reports. The package passed, no names remained under `fci-vm74a5om-` and
the contract was revoked. Neither ingestion leaf was selected.

The k3s GitLab instance ran `gitlab/gitlab-ce:19.5.8-ce.0` on 2026-12-15.
The [findings endpoint](https://docs.gitlab.com/api/vulnerability_findings/)
returned HTTP 404 in the earlier report trials and requires Ultimate.
To close ingestion, run both `blocking-false/ingestion` and
`blocking-true/ingestion` on a disposable instance with that API enabled
and check the finding UUIDs against their respective pipelines. Report
artifact uploads alone do not close this gap.

GitLab accepted `TestGitLabPromotion_NamedStageMultiImageRollback/gitlab`
in `lane-2355752372` at `f4f87ab3f` with local contract `8b1d947`.
Separate project grants covered two private projects on the same registry.
The CLI refused `v9.9.9` without moving QA or publishing the next tags.
After promoting `v0.0.2`, rollback restored both QA pointers to `v0.0.1`.
All four Go and Rust digests matched in both projects, with verified Cosign
signatures, CycloneDX and SLSA evidence at the destination. The package
passed, no names remained under `fci-5zwcpmy7-` and the contract was revoked.

GitLab accepted `TestForgeCI_SelfBuild/gitlab` in `lane-2337049700` at
`c683763157f55d1734c7598b21686ca2b7248980` with local contract `8b1d947`.
Pipeline `1812` ran exactly one `self-build` job (`5674`) on the unchanged
candidate. The lane took 35 minutes 20 seconds and the package passed.
No names remained under `fci-uuwop7zr-`; the contract was revoked.

Forgejo accepted `TestForgeCI_SelfBuild/forgejo` in `lane-3289326059` at
`eca4516d1108fd2caa16ad98ea3a7675deaa5cd8` with local contract `8b1d947`.
Run `637` executed one `go` job (`7205`) on Kubernetes `restricted-v2`.
The package passed in 28 minutes 39 seconds. No names remained under
`fci-czzjdnbb-`; the contract was revoked.

Forgejo self-build `lane-1229067322` at `c68376315` was rejected. Run
`631`, job `7147`, failed after about 30 minutes at the former job limit.
The retained markers identified no failing test and did not establish
the cause. The retry above used the 40-minute budget in `eca4516d1`.
No names remained under `fci-q6vrg57x-`; the contract was revoked.

Forgejo self-build `lane-4283072903` at `34b4f64a6` was rejected. Run
`630`, job `7144`, reached five failing CLI smoke tests. All five reproduced
locally with obsolete command paths for workflow defaults, release metadata
and SARIF upload. No names remained under `fci-4ksvkp4v-`; the contract
was revoked.

GitLab self-build `lane-2998264443` at `4ca207222` was rejected. Pipeline
`1811`, job `5673`, reached `script_failure` in 27 minutes. Both
`TestRustDevelopmentUsesSharedNativePlan` and
`TestCustomSignerHelperResolvesDefaultAndExplicitDestination` reproduced
locally under GitLab variables: the subprocesses selected GitLab dotenv
output. No names remained under `fci-o2tuwpmm-`; the contract was revoked.

Forgejo `lane-1102209446` at `0388294ff` rejected all five request-refusal
cases. Runs `632`–`636` reported failed `Publish: signed release` callers
with nonzero tasks `5199`, `5208`, `5217`, `5226` and `5235`. These records
do not establish that the signing job ran. The caller failed the no-task
check before diagnostic and inventory verification. No names remained under
`fci-vmkk2g2o-`; the contract was revoked. Recheck all five cases and a
successful Go release with the explicit dependency gate in `97505fc5f`.

Forgejo `lane-328527607` at `bdbd163e2` rejected all five request-refusal
cases. Run `625` missed the expected unsigned-tag diagnostic; runs `626`–`629`
did not establish that the publication caller was withheld. GitLab Kaniko
`lane-2151035987` at `77f9ab4fc`, pipeline `1807`, failed in `Sign: files
and images` with `UNAUTHORIZED`. Neither lane establishes acceptance.
The `fci-xvm6lzul-` and `fci-jy7g6fgp-` audits found no remaining names;
both contracts were revoked.

GitLab self-build `lane-3813526604` at `a5dccaf2c` was rejected. Pipeline
`1806`, job `5652`, reported `job_execution_timeout` during `just test-unit`
with a test failure marker but no identified test. No names remained under
`fci-7zstulq3-`; the contract was revoked. Separately, the full local
`just test-unit -parallel=1 -timeout 15m` race run at `77f9ab4fc` passed
159 packages with a disk-backed temporary directory and build cache.

Forgejo `TestPackages_GoModuleFreshConsumer/forgejo` passed at `76fd32dcb`
with local contract `8b1d947` (`lane-2680867386`). Run `623` published the
signed release. In a separate repository, run `624` used an empty module
cache and direct discovery, checked the downloaded origin against the tag
commit, resolved `v0.1.0` and executed the fixture's greeting. The package
passed, no names remained under `fci-cpgmkguj-`, and the contract was revoked.

Forgejo `TestRelease_GoCLI/forgejo` passed at `77f9ab4fc` with local
contract `8b1d947` (`lane-1614424621`, run `622`, request commit
`351b8a9afe9be40c394385d878d9aca858a5cf02`). Both reusable workflows
selected the native job token. The trial used the commit-pinned git-cliff
mirror and disposable SSH and Cosign keys. It verified the release commit
and tag signatures, signed downloads and provenance against Git. The
package passed, no names remained under `fci-jrepn5om-`, and the contract
was revoked.

Scanner preparation, not release acceptance: Forge Lab `5701e644` with
local contract `8b1d947` published the same image after two earlier uploads
of its 1,283,843,311-byte layer stopped at 60 seconds. Anonymous readback
of `fcijor3/fci-release-scanner-3bc52aee16d1` confirmed manifest
`sha256:f8397c3e9f4049d9c7af49bb6e22d15f52079e37973af960a052e4855b83369d`,
the original image configuration, Linux amd64, UID 10001 and matching
layer identities. The staging contract was revoked.

Forgejo self-build `lane-2291835312` at `1f9ef67f6` failed in run `621`,
job `7047`. The only identified test was
`TestSnapshotMavenProfile_AppliesToEveryPhaseAsOneArgument`. Both cases
failed locally in the same image as UID 10000 without a passwd entry:
the runner's `SSL_CERT_FILE` triggered JVM trust setup without Java.
Both passed with the isolated argument recorder in that environment.
No names remained under `fci-5l7qfpeg-`; the contract was revoked.

GitLab self-build `lane-1529159199` at `5b00afd48` failed in pipeline
`1805`, job `5651`. The trace reached `just test-unit` and contained a
test failure marker without a recognized test name. Kubernetes recorded
container stops, not a confirmed deadline or eviction. The frozen checkout
also failed `TestForgejoBlackbox_GradesCandidateWithBaseModule` locally;
`1f9ef67f6` corrected that assertion. No names remained under
`fci-cvjixou5-`; the contract was revoked.

Forgejo signed Go trial `lane-2974461132` at `10d6e4b8f` was rejected.
Run `620` reported `RELEASE_TOKEN` missing in `Check: release settings`
when the caller bound it to `secrets.GITHUB_TOKEN`. This establishes a
failure before API verification, not a denial of release write access.
No names remained under `fci-unh6zwtf-`; the contract was revoked.

Forgejo signed Go trial `lane-4057720144` at `dca657ba2` failed the
required-secret check in run `619` with `forgejo.token` in the caller.
The diagnostic did not establish which binding was absent. No names
remained under `fci-iykrhtxf-`; the contract was revoked.

Forgejo signed Go trial `lane-2739236155` at `a3ceb1955` reached run
`618` on the empty consumer. Jobs `7017`, `7019` and `7021` reported
failure; only `7021` returned a trace, with no recognized failure marker.
No names remained under `fci-2zll7h4i-`; the contract was revoked.

At `582a15966` with local contract `8b1d947`, GitLab `lane-3222363175`
passed both required releases and package cleanup. Maven pipeline `1797`
and npm pipeline `1801` verified the signed downloads against the build
outputs and reconciled the full single-delivery pipeline history. No names
remained under `fci-apqdgm3k-`; the contract was revoked.

Forgejo `lane-3983981087` at `5b00afd48` was rejected before dispatch.
The default scratch repository was initialized, but disposable signing
requires an empty target. No jobs ran, no names remained under
`fci-v6rcwgcr-` and the contract was revoked.

GitLab self-build `1796` at `4e391b15f` was rejected
(`lane-3377156054`). Job `5620` reached `just test-unit` but Kubernetes
reported `DeadlineExceeded` for project `2346` at `2026-12-15T10:44:12Z`.
No names remained under `fci-pmayslnq-`; the contract was revoked.

Forgejo `lane-609392863` at `539c8576f` with local contract `8b1d947`
passed all five required cases and package cleanup. Runs `614`–`617`
covered clean and adverse PRs and public and private missing-secret
refusals. The release API case reconciled `v0.0.6-rc.1`. No names remained
under `fci-zrickawu-`; the contract was revoked.

Forgejo `lane-2535097552` at `582a15966` was rejected. Runs `610`–`613`
passed the clean and adverse PR checks and both missing-secret checks,
but the controller lost Go cache files during the CLI build for
`TestRelease_Policy_IsWhatTheForgeRecords`. The required release case
did not run. No names remained under `fci-vq6do7xj-`; the contract was
revoked.

At `582a15966` with local contract `8b1d947`, GitLab `lane-2540431112`
passed all four required cases. Pipelines `1793` and `1794` recovered
single- and multi-image promotions after registry writes. Pipeline `1795`
enforced the independent signing policy. The release API case checked
prerelease policy and reconciliation for `v0.0.6-rc.1`. No names remained
under `fci-fkmgfpn7-` and the contract was revoked.

Forgejo self-build `609` at `32c7ac4ee` failed in job `6978` on
`restricted-v2` (`lane-1514699814`). The race suite reported nine failing
tests, including provider selection, publication, Maven and SSH fixtures.
No names remained under `fci-325vmhqr-` and the contract was revoked.

GitLab self-build `1792` at `32c7ac4ee` failed in job `5609`
(`lane-2938270312`). The race suite reported six CLI test failures,
all reproduced locally with synthetic GitLab job variables. No names
remained under `fci-5s7mr5s7-` and the contract was revoked.

GitLab self-build `1791` at `fa27c34d8` reached `just test-unit` on
the ordinary route but failed in job `5608` (`lane-2556433918`).
Kubernetes recorded an eviction for project `2338` at `2026-12-15T09:19:36Z`:
the build container exceeded its 2 GiB ephemeral storage limit. No names
remained under `fci-ffuadqjh-` and the contract was revoked.

At `58fa9a719` with local contract `8b1d947`, GitLab pipeline `1787`
passed `TestRelease_CargoAndNode/cargo-cli/gitlab` in `lane-3914434147`.
The check verified the manifest and lockfile patch, embedded executable
version, signed build and CycloneDX bytes, and exact release and pipeline
history. No names remained under `fci-ucx76he4-`; the contract was revoked.

At `58fa9a719` with local contract `8b1d947`, Forgejo run `608` passed
`TestPackages_GradleFreshConsumer/forgejo` in `lane-1967348733`. The
JDK 21 job checked the published POM, module metadata, JAR and sources
against the producer's checksums. A fresh Gradle home reused only the
wrapper distribution, resolved matching JAR and module bytes, and ran
the consumer. Both publisher and target credentials were revoked; no
names remained under `fci-fzrvsmdd-`.

At `eaf5090e9` with local contract `8b1d947`, GitLab pipeline `1783`
passed `TestRelease_MavenLibrary/gitlab` in `lane-3495250022`. The Maven
image `sha256:60c1389f942e09240feb4077f28ce09bdf73ea2c8b488cdd02a2ec4dee7198ae`
provided a writable Java home directory. The test verified the signed
JAR and CycloneDX bundle against the build output. No names remained
under `fci-7nak2dbd-` and the contract was revoked. This run predates
the additional pipeline-history check in `58fa9a719`.

GitLab Maven retry `1781` at `41ec6e0f1` failed in `Prepare: version (java)`
(child `1782`, job `5571`, `lane-4042756997`). Maven could not create
its local repository. No names remained under `fci-sowtcftq-` and the
contract was revoked.

At `41ec6e0f1` with local contract `8b1d947`, GitLab pipeline `1777`
passed `TestRelease_CargoAndNode/npm-app/gitlab` in `lane-2002678758`.
The Node image `sha256:70de0fc2b52c74134563e414fb7764db5144509faf5668bdb8e9ee98786790fe`
included Bookworm's `libnss_wrapper`. The release changed the fixture
version from `0.0.0` to `0.1.0`, and the downloaded npm tarball and
CycloneDX bundle matched the build. No names remained under
`fci-5gckqlhd-`; the contract was revoked.

Forgejo self-build `607` at `cf7f80e7e` failed in job `6974` on
`restricted-v2` (`lane-180346848`). The trace markers showed an internal
Go test failure but did not identify the test. The namespace check for
`fci-m6ajt4q2-` was empty and the contract was revoked.

GitLab npm retry `1775` at `ee48e4424` failed in `Prepare: version (node)`
(child `1776`, job `5541`, `lane-2280305753`), before packaging. The
namespace check for `fci-mips6qpd-` was empty and the contract was revoked.

At `6a505d1cd` with local contract `8b1d947`, GitLab rejected both file
release trials: npm pipeline `1771` (child `1772`, job `5511`,
`lane-378404464`) and Maven pipeline `1773` (child `1774`, job `5526`,
`lane-3595188147`). Neither trace identified the cause through the available
markers. Both contracts were revoked after empty namespace checks for
`fci-mnbidqe2-` and `fci-xq54zbmr-`, respectively.

At `f3367d99a` with local contract `8b1d947`, Forgejo run `606` passed
the signed resolved-image plan in `lane-3119745967`. The test verified
the staged index `sha256:a66bcdf8753cf5ec669e0e341bd4dee56d9220431f8ba1c3881191d27a297da0`,
its Cosign signature, child filesystem and retained inventory without
promoting the candidate. The package publisher was revoked and no names
remained under `fci-caxylewd-`.

At `b3c22d875` with local contract `8b1d947`, GitLab accepted release
serialization across the child pipeline and asset retention with evidence
readback in `lane-531293188`. No names remained under `fci-dalcj622-`.

GitLab self-build `1766` at `859b66090` failed in job `5496`.
`lane-3185923076` was rejected. The original check combined job success
and routing; it did not establish the failure cause. No names remained
under `fci-4or3dc4d-`.

At `859b66090` with local contract `8b1d947`, Forgejo accepted
`TestRelease_AssetRetentionPreservesEvidence/forgejo` in `lane-3667564243`.
Preview preserved both releases. Applying the plan removed only the older
`app.tar.gz`; the evidence and newest release matched on readback.
No names remained under `fci-3btovlqd-`.

At `473a4370d` with local contract `8b1d947`, the public SHA-1 GitLab
consumer lifecycle passed in `lane-3257131897`. Review `1759` and snapshot
`1760` covered `52537e14e788` and image
`sha256:e8878f9556eefca503170d9f107133b72eb751e19d419400b703c7f0f7a0d3a4`.
Release `1762` delivered the signed CLI from merge `9e0808047553`.
No names remained under `fci-lps4ry4m-`.

At `281b348b2` with local contract `8b1d947`, GitLab pipeline `1758`
passed `TestGitLabRelease_BuildImageCapability/gitlab` (`lane-1349318266`).
The exclusive privileged job executed the verified engine in a scratch
Buildah build. Source archive SHA-256 `891b8b30671e97285e06c0935300f22dd4184545efbafd5316044698c8b911e5`,
staged image `sha256:abc98c17de6d83e88ec235b140ce20d24d315be095168f0bb0fe97cdedfe3959`.
No names remained under `fci-dqlty47u-`.

At `769555bdf`, GitLab accepted all seven required leaves in
`lane-2906932069`. Pipeline `1746` verified native handoff, `1747` and
`1748` verified consumer checkout at public SHA-1 and private SHA-256,
and `1749` and `1750` exercised the clean and deliberately failing PRs.
Release links and supplemental attachment readback also passed. No names
remained under `fci-2coad3dg-`.

At the same revision, Forgejo accepted all four required leaves in
`lane-156401928`. Runs `604` and `605` verified artifact handoff and
native step summaries. Release links and supplemental attachment readback
passed. No names remained under `fci-c45kgqgy-`.

The private SHA-256 GitLab lifecycle at `a4b7fa2db` passed review `1741`
and snapshot `1742`. Release `1744` failed in changelog job `5430`;
the policy had selected git-cliff for a SHA-256 repository. Verdict
`lane-800333186` was rejected. No names remained under `fci-td22br7r-`.

With git-chglog at `df0f2b205` and local contract `4dd723d`,
`TestConsumer_Lifecycle/gitlab/private-sha256` passed in `lane-414751008`.
Review `1751` and snapshot `1752` verified the reviewed head `85169bf2db10`
and its image `sha256:171ab20e1b991a4dc0feb51656e33b3164556314dff3c1a344fc10dfaed98a87`.
Release `1754` delivered the signed CLI from merge `9aa48f21efe7`. Final
refs, release inventory and pipeline history matched. No names remained
under `fci-6ss23zgu-`.

Forgejo self-build `603` at `5db866b02` failed in job `6956` after about
30 minutes. The trace markers do not identify the cause. Verdict
`lane-1710331848` was rejected; no names remained under `fci-t6xxpfz3-`.

GitLab image snapshots at `5db866b02` with local contract `4dd723d`
passed both required cases on linux/amd64. Each checked the frozen plan,
producer receipts, registry digests and tags, scan results and SBOMs.

| Case | Pipeline | Source | Accepted verdict | Cleanup: zero names under |
|---|---|---|---|---|
| `TestSnapshot_Release/gitlab` | `1737` | `f85436508e14c31c281d391748708d9533509824` | `lane-287671831` | `fci-hjfcmgp4-` |
| `TestGitLabSnapshot_MultiImage/gitlab` | `1739` | `931f52313e5171aff5cd85619882da3f613cffee` | `lane-1662891639` | `fci-omtfyhb5-` |

Pipelines `1725` and `1727` lacked the Go SBOM tool. After separating the
producer and scanner, `1733` failed at the Kaniko build. With a layer-bound
builder, `1735` reached publication but failed verification. The accepted
runs used the same source as `1735` with Trivy `0.76.1` and Syft `1.57.0`
in scanner image `sha256:154b7d0a6d050233e3805c480e30ac19df43914506a0f956522f69f38d3553d6`.

GitLab release recovery at `78b451812` with local contract `4dd723d`
passed all four required cases in `lane-142143434`. The cleanup audit
found no resources under `fci-yjmynj5a-`.

- `TestGitLabRelease_Consecutive/gitlab/go`: pipelines `1699` and `1703`
  verified two signed releases across a native merge and preserved the first delivery.
- `TestGitLabRelease_Consecutive/gitlab/retention`: pipelines `1707` and
  `1711` verified release-time removal of the earlier upload.
- `TestGitLabRelease_InterruptedGoCLI/gitlab`: parent `1715`, child `1716`,
  canceled job `5315` and successful retry `5321`. Publication was absent
  at interruption and signed delivery verified after retry.
- `TestSecurity_RejectPreseededProvenance/gitlab`: pipeline `1719` rejected
  the preseeded statement at the signing boundary without publishing a release.

| Case | Revision | Observed result |
|---|---|---|
| `TestRelease_GoCLI/gitlab` | `78b451812`, local contract `4dd723d` | Pipeline `1695` passed at request `5062945df959c62a46dd0e4f8d7d5d96ba62d08d`, policy `5c2d2488cc821e2fed073ed32247989cc9ebc637`. Verified all eight assets, signed subjects, build-to-download bytes, executable metadata and CycloneDX contents. Verdict `lane-3358603221` accepted; no resources remained under `fci-uebzhyvs-`. |
| `TestRelease_GoCLI/gitlab` | `3b010f7d4` → `cf25b09ea` | Pipeline `1689` stopped at changelog TLS verification. With the checksum-pinned git-cliff mirror, `1691` passed at request `f7073d90e7fd9890775047b5ef253dd88466b91a`, policy `b8331eaea446dad5d3b0cfb8f15f5dbcc78211f9`. Verified SSH commit and tag, signed checksums, provenance and subject bytes. Zero leftovers. Predates exact Go inventory and build comparisons. |
| Keyless lab signing | Forgejo `e08ba5e4a`, GitLab `11d1b337a` | Forgejo run `569` and GitLab pipeline `1670` passed the Fulcio probe. |
| File snapshot routing | `a22ed0e9b` | GitLab pipeline `1673` exercised only the untagged route. |
| `TestPromotion_CrossRegistry/forgejo-to-gitlab` | `889847746` | Run prefix `fci-b3hxbilm-`, local contract `da416c8`. A wrong release left both QA tags unchanged and the next finals absent. Promotion moved both tags; rollback restored `v0.0.1`. Both registries retained the Go and Rust fixture digests for `v0.0.1` and `v0.0.2`. Destination signatures, CycloneDX and SLSA verified with a temporary local key and synthetic source identity. Zero leftovers across both endpoints. |
| GitLab base signature and promotion | `f793f4a18` → `75b2be2ca` | Approved promotion exited 2 with no `CI_OUTPUT` configured. With a fresh dotenv file per attempt, the locally signed fixture for `58f9ac059ccf2aeee57c1813f147b49d72a8f3f2` passed using a registry-only project deploy token. Wrong workflow produced neither tag nor outputs. Promotion and retry reported the expected input ID and `sha256:732112270d7e59418a8c080b134b24cabd67d250d0d0147a97ed95ba5c280aa4`, verified against the registry. Cleanup found zero leftovers. |
| Forgejo base signature and promotion | `1f44015be` → `76c8f9741` | The first local signing attempt lacked builder identity. After supplying the forge and repository coordinates, the CLI signed a staged fixture for commit `62a993df112df73a25402410b222fe631e033c3f`. Independent Cosign checks passed. Wrong workflow left the final tag absent; promotion and retry resolved to `sha256:732112270d7e59418a8c080b134b24cabd67d250d0d0147a97ed95ba5c280aa4`. No scratch resources remained. This checks registry behavior with local signing, not a runner-built base graph. |
| GitLab snapshot identity and scope | `d80fae56d` | Pipeline `1685` passed parent and child job identity checks at main `1cca26e7` and verified both Linux binaries for source `d41cc2be`. Pipeline `1688` ran both controls and exposed the inert settings only to the publisher. Local contract `da416c8`; no scratch resources remained. |
| Exclusive builder | `1590f31af`, `d331675db` | GitLab pipelines `1682` and `1683` matched ordinary registration `127` and builder `128`. The first project needed a targeted purge. After the cleanup fix, the second run left no project. |
| GitLab branch protection | `f8f6fe87d` | Both minimal API commits passed. The first Git pushes to projects `2231` (public SHA-1) and `2232` (private SHA-256) preserved the deploy-key-only rule, default branch and exact head. No scratch projects remained. |
| Tagged checkout | `c2299e42f` | Forgejo and GitLab passed all eight public/private SHA-1 and SHA-256 cases. Verified the tag object and commit in the destination and found no remaining scratch projects. GitLab public Git used authenticated API metadata. |
| Promotion retry | `b04994b2b` | GitLab pipeline `1676` canceled after a complete commit- and job-bound checkpoint line. Publication and cleanup were blocked. Verified the canceled attempt, exactly one successful retry and the unchanged original journal. |
| Targeted rerun | `cbafb9ce1` | Forgejo runs `585` and `586` passed with the original handoff for public SHA-1 and private SHA-256. |
| Reviewed Go CLI request | `501cb4d95` | Forgejo runs `587`–`588` and GitLab pipelines `1677`–`1678` passed review, native merge, development file snapshot and fresh-clone request authorization using local contract `a30121d`. |
| Changelog release | `26bc2b1d1` | Forgejo runs `597`–`600` passed preview, signed changelog release, immutable-tag conflict and identical retry with the runner's SSH helper. |
| Resolved image plan, unsigned | `44275c1e5` → `863357a12` | Forgejo run `601` failed during scanner download. With the default cache under runner temp, run `602` passed the public SHA-256 case using local contract `da416c8`. Verified the retained plan, scan, SBOMs, registry index `sha256:2d273255fcd11d8a0dfaf062fa92d4c739900f0060849e4f64b23c84991b04c9`, child revision, label and marker, and absence of promotion. Both runs left no scratch resources. |
| Package publication | `f9da62e15` | Forgejo runs `575`–`577` accepted exported Maven release, second snapshot and immutable npm publication with fresh reinstall using a disposable package publisher. |
| `TestForgejoMavenReactorConsumer_Development` | `e0fd89fb7` | Passed with the parent POM, timestamped module files and fresh transitive resolution. |
| `TestForgejoLayer_NPMApplicationDevelopment` | `0d428d83f` | Public SHA-1 and private SHA-256 passed separately. |

### Rust development

At `901fdd0c9` with local contract `c6f96d5`, `lane-1576453632` accepted
GitLab public pipeline `1908` and private pipeline `1909`. Each smoke
marker included the full development SHA and came from the same job as
the archive. All six tagless images passed exact digest checks and rejected
a different revision. The `fci-pnmyi7ze-` audit was empty and the target
was revoked.

In each case the CLI confirmed every digest and rejected a different revision.

| Case | Revision | Endpoint and scope |
|---|---|---|
| `TestGitLab_RustDevelopment` | `93993f724` | Private pipeline `1680` |
| `TestForgejoLayer_RustDevelopment` | `56155d568` | Private SHA-256, scoped publisher via local contract `521e346` |
| `TestGitLab_RustDevelopment` | `f6ef30d77` | Public pipeline `1681` also verified the pipeline ID and commit on both the profile and producer jobs. |

## Hosted GitHub

At `d8ae16dea` with local contract `442f357`, `lane-2387117644` accepted
the public and private prereleases (`484037335` and `484037778`).
Main and the annotated tag object stayed fixed through stable-policy
refusal, beta publication, identical retry and same-size overwrite refusal.
Forge Lab reported no saved hosted session after cleanup.

At `8ce47138b` with local contract `442f357`, `lane-2862623497` accepted
both direct API signed draft recoveries. Public draft `484016262` became
release `484016345`; private draft `484016750` became release `484016837`.
Retries preserved release and asset IDs, and changed payloads were refused.
Forge Lab reported no saved hosted session after cleanup.

At `8e4d48eab` with local contract `c6f96d5`, `lane-2422605931` accepted
the Linux amd64 smoke on attempt 1 of run `49655953373`, job `152941321413`,
artifact `16933413438`. The retained ZIP matched SHA-256
`4e93a6ce0c758c273fbce1922d9e94fa42d9aaa6a27c0dbfb20c75584da7dd26`.
Forge Lab reported no saved session.

At `e53b53288` with local contract `c6f96d5`, `lane-261707992` accepted
run `49653556761` on attempt 2. The asset and annotated tag recorded
before cancellation survived recovery of draft `483921530`. Publication
created release `483922445` without moving the tag. Forge Lab reported
no saved session.

At `901fdd0c9` with local contract `c6f96d5`, `lane-2670103394` accepted
interrupted draft recovery on run `49652540253`, attempt 2, draft
`483915945` and release `483916697`. Forge Lab reported no saved session.
This predates the pre-cancellation asset and tag identity checks in `e53b53288`.

At `901fdd0c9` with local contract `c6f96d5`, `lane-1693752137` accepted
all five direct API cases with retained inputs. Public/private signed draft
recovery produced `483897581`/`483898734`, prereleases produced
`483899342`/`483899723`, and public SARIF analysis `2409012970` yielded
alert `1`. Forge Lab reported no saved session.

At harness `3d3efe85a` with local contract `61bf7dc`, `lane-2134686865`
rejected `TestGitHub_SelfBuild/github` on public candidate `a7ded29b202b`.
Run `49618967505` reached step 6 (`Run unit tests`) in job `152808660455`.
The step result does not identify a failing test. Forge Lab reported no
saved session.

Local control at the same public candidate (`repro-gh-a7ded29b2`,
local contract `61bf7dc`): six focused race tests passed without runner
variables and failed with simulated GitHub dispatch variables. They cover
image SBOM bundling, environment precedence, image repository defaults,
checkout preflight, distro publication and fork isolation. All six passed
with the simulated environment on `8f7d64764`, which includes fixture
isolation fixes `4e391b15f` and `596f5043e`. This identifies a local
failure mode, not the exact hosted failures. Hosted acceptance still
requires a successful dispatch on an approved public revision.

At harness `7c38d09cb` with local contract `61bf7dc`, `lane-3677805296`
rejected `TestGitHub_SelfBuild/github`. Bounded history seeding reached
dispatch at public candidate `a7ded29b202b`. Run `49615174384`, attempt
one, executed only `Go (build, test, lint)`; job `152795049715` failed
without a recognized trace marker. Forge Lab reported no saved session.

At `563b99d79` with local contract `61bf7dc`, `lane-2918447883`
rejected `TestGitHub_SelfBuild/github` before dispatch. The Contents API
confirmed a nonempty `.github/workflows/self-pullrequest.yml` at public
commit `a7ded29b202b`, but Actions listed zero workflows after five
minutes. Forge Lab reported no saved session. Acceptance requires an
active gate in the scratch repository and a matching native run receipt.

Harness `55c8d770e` with local contract `61bf7dc` rejected the same public
candidate `a7ded29b202b` in `lane-3590649384`. The workflow lookup still
returned HTTP 404 after five minutes. No dispatch occurred and Forge Lab
reported no saved session.

Harness `39495659a` with local contract `61bf7dc` rejected
`TestGitHub_SelfBuild/github` in `lane-1943107479`. The candidate came
directly from public `hanklankorg/fci-forge-ci` at `a7ded29b202b`.
Actions returned HTTP 404 for `self-pullrequest.yml` through the one-minute
discovery window. No dispatch occurred; Forge Lab reported no saved session.

At harness `774e4fe7d`, local contract `61bf7dc`, `lane-3339929891`
accepted `TestGitHub_SARIFUpload/github`. Public PR run `49595811843`
at head `2a86893ae54524a7c22b43ea4299ce3c3cd8741a` had a processed
code-scanning analysis for the PR merge ref and merge commit. The workflow
used the published `hanklankorg/fci-forge-ci` layer at `a7ded29b202b`.
Forge Lab reported no remaining hosted session.

At harness `774e4fe7d`, local contract `61bf7dc`, `lane-4049575335`
accepted `TestGitHubArtifact_SharedBlobs/github` (run `49595126857`)
and `TestGitHub_PublicParentPull/github` (run `49595454548`). Both
used `hanklankorg/fci-forge-ci@a7ded29b202bace1dc49a4125eca89cb158cd225`
and its published `forge-ci-runtime-base` at
`sha256:66759dae04d44ec31be40d21cd9a9ef4e8a237aaee885be323a12d2242132d99`.
This verifies the harness against that published revision. Forge Lab
reported no remaining hosted session.

At `774e4fe7d`, local contract `61bf7dc`, `lane-2935107746` accepted
`TestGitHubRelease_InterruptedDraft/github`. Run `49586369769` was cancelled
after staging draft `483515564` and recovered on attempt 2. Publication
produced release `483516783` and verified identical retry and changed
payload refusal. Forge Lab reported no remaining session.

At `774e4fe7d`, local contract `61bf7dc`, `lane-4225310204` accepted
`TestHosted_MacOSPullRequest/github` on public `hanklankorg` run `49585783419`
at `d1d769f4a4f9b800ce1a29ee4380f4051949bb10`. The sole hosted Darwin job
passed on attempt 1. Forge Lab reported no remaining session. This PR
check does not cover private Darwin artifact builds.

At `774e4fe7d`, local contract `61bf7dc`, `lane-1518509067` accepted
`TestHostedBuild_Smoke/github/linux-amd64` in `hanklankorg`. Run `49584772256`
at `0475cc7b3e24a24283df51c7f9faf736e87c9ee0` matched attempt 1, job
`152685659327` and artifact `16902352279`. Both receipts and the ZIP
(`sha256:c180f3c7fb8de5855c2b7b8f2844c81b8a08d34ec7a4163ddbb20e9a4d7200cd`)
are retained beside the verdict. Forge Lab reported no remaining session.
Earlier run `49583157049` remains rejected; the fetch failure was not diagnosed.

At `9f7433f29`, local contract `8b1d947`, `lane-2596044202` accepted
five direct API cases in `hanklankorg`. Public and private signed draft
recovery produced releases `483428605` and `483429463`; prereleases were
`483430410` and `483430913`. Public SARIF ingestion returned analysis
`2405514056` and alert `1`. Forge Lab reported no remaining session.
These cases ran the local CLI, not an unpublished GitHub Actions workflow.

At `4c32b13de` with local contract `8b1d947`, `TestHosted_MacOSPullRequest/github`
passed on `hanklankorg` run `49512780323` (`lane-1530988432`). The sole
`macos-15` job `152431564535` verified GitHub-hosted Darwin, checked out
the public fixture, installed Go 1.27.4 and ran its tests. The run produced
no artifacts. Forge Lab reported no remaining GitHub session.

At `582a15966`, public macOS PR run `49511784051` failed in job
`152428142663` (`lane-3363264475`). The recorded markers did not identify
the failing step. Forge Lab reported no remaining GitHub session.

At `281b348b2` with local contract `8b1d947`, `hanklankorg` run
`49482098291` recovered draft `482787422` on attempt two and published
release `482788116`. Private Linux amd64 smoke run `49482334853` verified
artifact `16851789566`. Both passed in `lane-3178680037` and Forge Lab
reported no remaining session. Neither case publishes a GHCR package.

At `df0f2b205`, Forge Lab's `hanklankorg` session accepted all four
required cases in `lane-632519667`. Run `49480786899` recovered the
interrupted draft on attempt two, producing release `482779809`.
Public and private prereleases `482780316` and `482780573` passed.
Public SARIF analysis `2401593672` produced alert `1`. No session remained.
This predates the stricter repository/ref checks and cleanup ordering.

| Scenario | Revision | Observed result |
|---|---|---|
| `TestGitHub_PublicParentPull` | `78b451812`, local contract `4dd723d` | Run `49414435494` at `3d216087a1888dac7a3bee8f2e9c44abc12cd71e` used published layer `a7ded29b202bace1dc49a4125eca89cb158cd225`. Verified anonymous BusyBox parent selection (`sha256:66a6306db78bf2dbf3487f293aa8d6990d8e506fdffab9cc43fe422becf886e4`) and mismatch refusal. |
| `TestGitHubRelease_SignedDraftRecovery` | `78b451812`, local contract `4dd723d` | Public release `482418196` and private release `482418632` passed signed recovery, identical retry and changed-payload refusal with visibility-specific download checks. Signing stayed local. Both cases and the parent pull passed in `lane-3234464557`; hosted cleanup completed. |
| `TestGitHub_SARIFUpload` | Harness `e2830de53` | Run `49238088175` passed with published `hanklankorg/fci-forge-ci@a7ded29b202bace1dc49a4125eca89cb158cd225`. |
| `TestGitHubArtifact_SharedBlobs` | `2eaaedda6` → `dece67988` → `e9a089473` | First lookup returned 404. Run `49371552796` failed for an undetermined reason. Run `49372436366` passed all four jobs using the checkout's upload action, published `hanklankorg/fci-forge-ci@a7ded29b202bace1dc49a4125eca89cb158cd225` and local contract `da416c8`. Verified reuse, allowed concurrent copies, retention, layout IDs before and after refused retries, and restored bytes. |
| `TestGitHubSecurity_SARIFUploadAPI` | `45983ed7e` | Verified public analysis `2391396748`, alert `1` and denial without a second analysis. |
| `TestHostedBuild_Smoke` | `8ce4866e6` | Private Linux amd64 dispatch and fetch passed on run `49319054265`, job `151756966575`, artifact `16766439566`. |
| `TestGitHubRelease_PrereleaseAPI` | `491f578be` | Passed for public release `481483009` and private release `481483425`. |
| `TestGitHubRelease_SignedDraftRecovery` | `71a4055d8` | Passed for public release `481805435` and private release `481806040`. |
| `TestGitHubRelease_SignedDraftRecovery` | `1ec22eb50` | Public release `482149976` and private release `482150512` accepted an identical retry and refused a one-byte change of the same size. Release and asset IDs, main and the annotated tag stayed fixed. Downloaded bytes and both signatures verified after refusal. Signing was local. |
| `TestGitHubRelease_InterruptedDraft` | `b40e09d63` | Run `49338054162` retried canceled job `151825322522` as `151825795535` using artifact `16782383937`. GitHub also reported a new job ID for the retained prerequisite. The producer rejects execution outside attempt one. The local CLI recovered draft `481968829` to release `481970157` and retried without replacing assets. Signing was local. |

## Older campaigns

The [historical matrix](https://github.com/diggsweden/forge-ci/blob/2e8d94e287335b5cb6c506fd1cdb504dc21ea4f0/docs/testing-matrices.md)
records earlier results against the source revisions and harness named there.
