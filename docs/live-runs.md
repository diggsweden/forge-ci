# Live runs

The [E2E module](../e2e/README.md) runs against disposable Forge Lab endpoints.
The standard recipes exclude hosted GitHub tests. The suite creates
repositories, runs jobs and
can publish packages, images and releases. An operator starts live scenarios.
PR CI runs only the offline harness tests.

## Plan before launch

1. Pick a [scenario and endpoint](testing-matrices.md) for the behavior you
   changed. Read the [scenario prerequisites](../e2e/README.md#what-the-checks-prove)
   before allocating resources. Use a disposable account, never production
   credentials or a production publication namespace.
2. Freeze a clean source commit. Record its full SHA, platform, contract
   generation, endpoint, runner pools and image digests. The lab layer pushes
   that checkout's commit and checks the linux/amd64 engine against the
   recorded digest. If Forgejo advertises an ordinary linux/arm64 pool,
   the harness also builds and verifies the arm64 engine before creating
   the scratch layer. Record both pins in that case. Each engine package
   is read back by digest. An uncommitted workflow edit is not part of that push.
3. Check free memory, CPU, disk, runner availability and registry capacity.
   Check both free bytes (`df -h`) and free inodes (`df -i`) on the source,
   temporary and evidence filesystems. Repeated frozen checkouts can exhaust
   a temporary filesystem's file count while gigabytes remain. Prefer
   disk-backed checkouts and build directories for long campaigns. Keep
   evidence and pinned inputs in persistent storage outside the checkout.
   Temporary cleanup can remove a renderer archive between subtests and
   discard earlier verdicts even when there is plenty of free space.
   Before a full release run, check `forge-labctl host verify --full-release k3s`
   (or `compose` for that road). On k3s the free space above the kubelet
   eviction threshold matters. Before overlapping two full releases on the
   same host, run `forge-labctl host verify --full-release --concurrent-releases 2 k3s`
   (or `compose`). Count all releases that will overlap, including active
   lanes on other providers. Repeat the check on retry. If aggregate
   admission fails or the installed CLI lacks this option, serialize the
   releases and check single-release admission before each one. The check
   observes available capacity; it does not reserve it. A passing API
   preflight does not check disk headroom.
   Ensure the digest-pinned images are available for the selected platforms.
   If reusing prepared inputs, verify the clean source SHA, selected lanes,
   platform, pins, archive identities and registry availability. Do not copy
   archives to separate logs or rewrite a manifest to fit a new commit.
4. Obtain a fresh scoped target contract. Treat preparation and authorization
   separately: refresh admission, idle and capacity checks for each retry.
   Keep independent lanes' contracts, source and evidence separate. Never
   unlink locks, copy a contract or change HOME/XDG to bypass a lock.

The harness uses the Go version in `e2e/go.mod`. For the engine, set `GO`
to the absolute path of the Go executable pinned by the root `go.mod`.
The harness can use `GOTOOLCHAIN=auto`; the engine script builds outside
the workspace and still requires the recorded checksum.

When testing a local `forge-lab-contract`, include the clean contract,
frozen root and `e2e` modules in that lane's Go workspace. Record the
contract commit alongside the frozen Forge CI commit.

## Running it

Start at the repository root. The offline checks do not require lab access:

```sh
just --justfile e2e/justfile --working-directory e2e test
just --justfile e2e/justfile --working-directory e2e check-live-build
```

Select one endpoint for a focused run. `LAB_TARGETS_FILE` overrides the
default `forgeci` contract. `LAB_ENDPOINTS` names the endpoints in that
contract. The preflight opens the session and checks API access; it does not
run a workflow, publish an image or validate the operator's release setup.

```sh
LAB_ENDPOINTS=forgejo just test-e2e-preflight
LAB_ENDPOINTS=forgejo just test-e2e '^TestPR_QualityGate$'
LAB_ENDPOINTS=gitlab just test-e2e-preflight
LAB_ENDPOINTS=gitlab just test-e2e '^TestPR_QualityGate$'
```

The selector is a Go test regular expression. Empty selections and skipped-only
runs fail. Check the named endpoint subtest actually ran: one passing endpoint
does not cover a skipped one. Both recipes require a selector. Use `.` only
when intentionally running the selected suite in one process with a shared timeout.
`just live .` in `e2e/` excludes offline checks, preflight and cleanup.
`just hosted .` selects only `TestGitHub*` and `TestHosted*`. The private
GHCR pull uses a Forgejo runner and has its own `LAB_ENDPOINTS=forgejo just ghcr`
recipe.

For acceptance, name the exact leaves that must pass before starting. Use
whitespace-separated Go test names, including the endpoint and case. The
selector controls execution; `FORGE_CI_E2E_REQUIRED_TESTS` checks the result.
For example, with a pinned `FORGE_CI_E2E_NANOLINTER_IMAGE`:

```sh
evidence="${XDG_STATE_HOME:-$HOME/.local/state}/forge-ci/evidence"
mkdir -p -m 700 "$evidence" &&
FORGE_CI_E2E_EVIDENCE_DIR="$evidence" \
LAB_ENDPOINTS=forgejo FORGE_CI_E2E_REQUIRED_TESTS='
TestForgejoLayer_LintFinding/forgejo/public-sha1/report
TestForgejoLayer_LintFinding/forgejo/public-sha1/enforce
TestForgejoLayer_LintFinding/forgejo/private-sha256/report
TestForgejoLayer_LintFinding/forgejo/private-sha256/enforce
' just test-e2e '^TestForgejoLayer_LintFinding$'
```

Leave both evidence variables unset for exploration. Setting just one,
selecting no tests with an empty string or naming an unwritable directory
stops the recipe before it starts jobs.
The verdict records `required` and any `unmet` names. A skipped or missing
case fails that plan even if its sibling passes. `package_passed` records
the package outcome separately. `other_failures` names failures outside
the terminal leaves, including a parent whose cleanup failed. `other_skips`
lists tests skipped outside those leaves, including before endpoint selection.

The default 45-minute timeout covers the whole invocation. Run Forgejo lint separately
from application quality. On a busy lab, select one quality pair at a time
with `^TestForgejoLayer_QualityPolicy$/^forgejo$/^public-sha1$` or
`^TestForgejoLayer_QualityPolicy$/^forgejo$/^private-sha256$`. Require the
seven leaves for that pair: `clean`, `report`, `enforce`, `compile`,
`compile-enforce`, `missing-linter-report` and `missing-linter-enforce`.

The GitLab consecutive base trial runs two release pipelines in sequence.
Set `LAB_ENDPOINTS=gitlab` and
`FORGE_CI_E2E_REQUIRED_TESTS=TestGitLabRelease_Consecutive/gitlab/base`
for preflight and execution. Use
`just live '^TestGitLabRelease_Consecutive$/^gitlab$/^base$'`. This reserves
30 minutes per release, five minutes for setup and five for cleanup.

The runtime matrix can serialize seven builds on one native builder.
For this dedicated run set `LAB_ENDPOINTS=gitlab` and
`FORGE_CI_E2E_REQUIRED_TESTS=TestSelf_RuntimeImages/gitlab` for both
preflight and execution. Set the evidence directory and run
`just live '^TestSelf_RuntimeImages$/^gitlab$'` in `e2e/`. This exact plan
allows 90 minutes for the pipeline, 95 minutes for the invocation and
100 minutes plus the contract margin for credential admission. For Forgejo,
replace `gitlab` with `forgejo` in the endpoint, required leaf and selector.

For the separate protected-tag trial use `LAB_ENDPOINTS=gitlab`,
`FORGE_CI_E2E_REQUIRED_TESTS=TestGitLab_RuntimeRelease/gitlab` and
`just live '^TestGitLab_RuntimeRelease$/^gitlab$'`. Use disposable runtime
signing and the same image pins as the branch trial. The caller admits only
tag pipelines so the initial `main` push is inert. Reserve 90 minutes for
the release request and 30 for final promotion, plus setup and cleanup.

Check GitLab's job artifact limit before reserving the builder. For
disposable GitLab runtime signing, prefer an override on the newly created
private project. Set `FORGE_CI_E2E_GITLAB_PROJECT_CAPACITY` to a trusted
absolute executable outside the candidate. For example, with Forge Lab's
project-scoped recipe and a 2048 MB trial ceiling:

```sh
#!/bin/sh
set -eu
unset GOWORK
exec just --working-directory /absolute/forge-lab --justfile /absolute/forge-lab/justfile \
  k3s-gitlab-project-artifact-limit 2048 "$1" "$2"
```

For a local contract, replace `unset GOWORK` with
`export GOWORK=/absolute/forge-lab-review.work` selecting Forge Lab and
the reviewed contract. For Compose use `compose-gitlab-project-artifact-limit`.
Forge Lab checks the numeric ID, exact path and empty private repository,
sets and verifies the project override with local administrator authority.
The override disappears on scratch deletion. Never put administrator
credentials in the job or the target contract.

If relying on the instance default instead, run
`forge-labctl k3s gitlab-artifact-limit --check-at-least 2048` for a
2 GiB instance budget. Confirm any lower project or group limit too. Each build
uploads its complete `runtime-layouts/` archive, including the OCI layout
and smoke receipt. A 512 MiB limit rejected two uploads in pipeline `1862`.
HTTP 413 during artifact upload is a capacity failure, even if the native
smoke checks passed. Size the limit for the largest complete archive.
Use `archive_bytes` from the runtime job inventory to measure completed
uploads. A 413 reports the cutoff, not the size of the finished archive.
If temporarily changing the instance limit, record it first and restore
and verify it on exit, including when the trial fails.
The lab operator can use `forge-labctl k3s gitlab-artifact-limit --megabytes N`
for a bounded instance-wide change. Record the previous value and restore
it after a temporary increase. Project and group limits can still apply.

### Release and registry checks

Set the pinned images, public trust material, and operator provisioner from
the [configuration guide](../e2e/README.md). The request signer is ephemeral
and distinct from the release bot. Forgejo uses the consumer example at the
deployed layer SHA. GitLab selects a separate scratch policy project by
commit and uses a separate publication project. Never inject signing
credentials into consumer build jobs.

```sh
LAB_ENDPOINTS=forgejo just test-e2e '^TestRelease_GoCLI$'
LAB_ENDPOINTS=gitlab just test-e2e '^TestRelease_ContainerKaniko$'
LAB_ENDPOINTS=gitlab just test-e2e '^TestInRunner_ExportedMavenPublications$'
```

For the GitLab Buildah release, use the private disposable `release-service`
fixture. The component sends consumer checks, the Go build, release files
and the amd64 image build to the same exclusive privileged registration.
Signing and publication stay on ordinary runners. After configuring the
reviewed builder image and disposable release inputs, run from `e2e/`:

```sh
export LAB_ENDPOINTS=gitlab
export FORGE_CI_E2E_REQUIRED_TESTS=TestRelease_ContainerBuildah/gitlab
just live-preflight
just live '^TestRelease_ContainerBuildah$/^gitlab$'
```

This tests the release script and published image bytes. The scratch
image can build on several storage drivers, so a pass does not qualify
overlay storage or replace the dual-platform Forgejo trial.

For `TestForgejoLayer_CargoCache/forgejo`, select a Forge Lab Compose
target with the Actions v1 cache enabled on its ordinary linux/amd64
runner. The k3s runner disables this service. A runner registration alone
does not establish cache availability. Require the restore-only second
push as well as the initial ten jobs.

```sh
LAB_ENDPOINTS=forgejo just test-e2e '^TestForgejoLayer_CargoCache$/^forgejo$'
```

These are fixture trials. Before deploying a consumer, test its own workflow
and runner configuration in a separate disposable project.

### Hosted GitHub

These tests require the separate `hosted` build tag in addition to `live`.
Set the GitHub context and expected organization ID. Use a public disposable
repository for SARIF. `TestHostedBuild_Smoke` uses a private scratch lender
and verifies dispatch and artifact receipts. It consumes hosted minutes.
Linux amd64 is the default. Set `FORGE_CI_E2E_HOSTED_MACOS=1` to enable
Darwin targets. The separate `TestHosted_MacOSPullRequest` runs a Darwin PR job.
For project source transfer, see [Hosted builds](hosted-builds.md).

## Evidence and cleanup

Record the exact command, commit, configuration identifiers, forge run URLs
and relevant artifact digests outside the checkout.
Keep credentials and private bundles out of logs. Check each selected
subtest for `PASS`, `FAIL` or `SKIP`; a package-level pass alone is not
coverage. Set `FORGE_CI_E2E_EVIDENCE_DIR` to an existing directory outside
the checkout. With a required plan, `live-verdict` creates a fresh private
`lane-*` directory (0700) and streams human-readable Go test output into
`run.log` alongside `verdict.json` (both 0600). It prints the verdict path.
No manual log copy is needed. The log includes cleanup output, but excludes
raw JSON events, build diagnostics and launcher stderr. Treat test output as
private. An empty, missing or failed log prevents acceptance. A partial log
can remain after interruption or failure. Check `accepted` and the individual
`passed`, `failed` and `skipped` names. A passing lane says nothing about
another provider. An absent verdict is not a pass.

From `e2e/`, run `go run ./cmd/live-verdict --recount "$evidence"` offline
against a fixed evidence tree. The command walks regular `verdict.json`
files without following symlinks. It counts an invocation only when
`accepted` and `package_passed` are true, there was no interruption,
failure or unmet requirement, every member of a nonempty `required` list
appears in `passed`, and a nonempty regular `run.log` is beside the verdict.
Verdicts with duplicate JSON keys are malformed. The command reports
malformed verdicts, qualifying verdicts without a paired log and rejected
verdicts separately.

Coverage counts all distinct **passed** terminal leaves, including those
outside the plan, and distinct scenario names before the first `/`.
Each count is also computed separately with and without a regular
`inputs.txt` beside the verdict or one directory above it within the tree.
The groups can overlap in leaves and names. Only file metadata is checked
for logs and input records; presence does not verify replay inputs.

To plan remaining scenarios offline, run this from `e2e/` in Bash:

```bash
set -o pipefail
go test -tags=live,hosted -list '^Test' ./tests/live |
  go run ./cmd/live-verdict --uncovered "$evidence"
```

This lists compiled names without running scenarios. Use `-tags=live` for
Forge Lab alone. The command excludes offline tests, preflight and cleanup,
then prints each top-level name with **no accepted leaf** once, in sorted
order. It uses the same evidence checks as `--recount`. One passing leaf
in an accepted lane removes the name even if other cases skipped. Empty
output on success means every listed scenario has at least one such leaf;
it does not establish coverage of every case or provider.

The live recipes allow 45 minutes for work (65 for the dedicated GitLab
base pair, 95 for the runtime matrix, 125 for GitLab runtime release) and reserve another five minutes
before the Go test timeout. On Ctrl-C or SIGTERM, `live-verdict` cancels
work and keeps reading events while the suite runs its cleanup callbacks.
Resource cleanup shares the first 2 minutes 50 seconds after interruption.
The next minute is reserved for the final inventory, followed by 10 seconds
to drain events. The last minute is reserved for the verdict.
If the build or cleanup is still stuck four minutes after cancellation,
the launcher stops the test process group and records a rejected verdict.
Wait for the verdict before reusing the account. An interrupted launcher
records `interrupted: true` and rejects the lane even if all required
leaves had already passed. A truncated event stream also fails acceptance.

For an active-job interruption check, use a fresh, dedicated
`TestGitLabSnapshot_Files/gitlab` lane with the file snapshot prerequisites.
Record the running `Snapshot: files cli` job ID and confirm its project URL
contains the test's scratch prefix, not the preflight prefix. Send SIGINT
only to that lane's `live.bin --run` process. Require exit 130, a rejected
interrupted verdict, and terminal inventory logs showing cancellation of
the observed job and its pipelines. Confirm idle and audit the exact prefix
before revoking the target. Keep the evidence separate from a successful
snapshot; this negative control does not count as an accepted lane.

Normal completion cleans the ID-bound scratch repositories. After an
interrupted run, first verify that the account and selected endpoints are
idle. If the harness could not confirm terminal jobs, it retains the
repository and registered packages. Before resetting, reconcile the exact
`package scope` coordinates in the lane log as described in
[owner package recovery](../e2e/README.md#what-the-checks-prove). A clean
prefix preview does not cover Maven, Gradle or scoped npm versions.

With Forge Lab's `--run` support, use the full scratch prefix from
the interrupted test log, including the trailing hyphen. Preflight has
its own prefix. Select the same account, contract and endpoint:

```sh
LAB_TARGETS_FILE=/absolute/path/to/targets.json \
  forge-labctl targets reset-namespace --account ACCOUNT --endpoint forgejo \
  --namespace fci- --run fci-abcdefgh- --dry-run
```

Review the listed resources, then repeat without `--dry-run` to remove
that run's leftovers. Keep `--run`: omitting it selects every run.
The following recipe also resets **the entire `fci-` namespace** on the
selected endpoint:

```sh
LAB_ENDPOINTS=forgejo just test-e2e-clean
```

Retain failed evidence separately. Recheck the contract and capacity before
retrying. The [retired runbook](https://github.com/diggsweden/forge-ci/blob/2e8d94e287335b5cb6c506fd1cdb504dc21ea4f0/docs/live-runs.md)
is for interpreting older evidence only.
