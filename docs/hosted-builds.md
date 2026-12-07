# Try GitHub-hosted builds from Forgejo

Use a GitHub-hosted Mac or Linux runner without opening Forgejo to the internet.
Forge CI starts a workflow in a GitHub repository you control, then fetches the
result over outbound HTTPS. The build is a **GitHub Actions job**, not a Forgejo
job running on a borrowed self-hosted runner.

**Start with the smoke test.** It builds a tiny program without uploading any
project source. The setup below needs **two Forgejo secrets and no Actions
variables**. It is not a general project build service or a release workflow.

**Forgejo dispatches and can fetch the result using the same receipt.**

```mermaid
flowchart LR
    F[Forgejo job] -->|Dispatch once over HTTPS| G[GitHub lender repo]
    G --> R[GitHub-hosted runner]
    R -->|Upload ZIP| A[GitHub Actions artifact]
    F -->|Wait and fetch over HTTPS| A
```

The operator can also dispatch directly from a terminal. No runner registration,
runner group, tunnel, or inbound connection to Forgejo is needed.
Git checkout and publication can use SSH or HTTPS. Dispatch, status checks,
and artifact retrieval use GitHub's HTTPS API, not SSH. The hosted runner
does not need your Forgejo SSH key or token.

## 1. Install the workflow in GitHub

Use a reviewed Forge CI build that has `platform hosted-init`, `hosted-dispatch`,
and `hosted-fetch`. If your release doesn't have them, build from the reviewed
Forge CI source checkout with
`go install ./cmd/forge-ci` and put it on `PATH`. Use that same version on the
Forgejo runner.

Create and clone an ordinary GitHub repository you administer, such as
`YOUR-ORG/build-lender`. A private, empty repo is enough. From the clone:

```sh
forge-ci platform hosted-init --repo-root .
```

Review `.github/workflows/forge-ci-hosted-smoke.yml` and publish it on the repo's
default branch. For an empty repo it can be the first commit; in an existing
repo, use a workflow PR. The installer writes only the local file and refuses
to overwrite a different workflow. Keep the default branch protected once set up.
Forge CI resolves the default-branch commit at dispatch. You don't need to
copy it into Forgejo.

## 2. Set up Forgejo

Use an existing Forgejo runner with the reviewed `forge-ci` binary and outbound
HTTPS to `api.github.com` and GitHub's artifact storage. Add these two Actions
secrets in a repo where only trusted users can edit or run workflows.
Don't put the dispatch token in a job that runs untrusted PR or fork code.

| Forgejo setting | Example or meaning |
| --- | --- |
| `HOSTED_BUILD_DISPATCH_TOKEN` (secret) | GitHub credential scoped to that lender repo: Contents read and Actions write |
| `HOSTED_BUILD_READ_TOKEN` (secret) | Separate GitHub credential scoped to that lender repo: Actions read |

Start with **one private lender per trust boundary**, not one per runner type.
Several trusted Forgejo projects can use the same lender. Use separate GitHub
repos and scoped credentials when teams shouldn't share access to job logs
and artifacts.

## 3. Dispatch and fetch a smoke build

Save this as `.forgejo/workflows/hosted-smoke.yml`. Replace `YOUR-ORG/build-lender`
and `123456789` with your GitHub repo and its numeric `id` from the authenticated
`GET /repos/OWNER/REPO` response. The ID is not a secret; Forge CI checks it
before dispatch. Replace `ci-builder` and `main` only if your Forgejo runner
label or protected branch differs.

```yaml
name: GitHub-hosted smoke build
on: workflow_dispatch
jobs:
  smoke:
    if: ${{ forgejo.ref == 'refs/heads/main' }}
    runs-on: ci-builder
    strategy:
      fail-fast: false
      max-parallel: 2
      matrix:
        target: [darwin/arm64]
    steps:
      - name: Dispatch smoke build
        id: dispatch
        shell: bash
        env:
          LENDER_TOKEN: ${{ secrets.HOSTED_BUILD_DISPATCH_TOKEN }}
          TARGET: ${{ matrix.target }}
        run: |
          set -euo pipefail
          umask 077
          : "${LENDER_TOKEN:?Set the HOSTED_BUILD_DISPATCH_TOKEN secret}"
          out=$(mktemp -d "${RUNNER_TEMP:?}/hosted-smoke.XXXXXX")
          printf '%s' "$LENDER_TOKEN" | forge-ci platform hosted-dispatch \
            --lender-repository YOUR-ORG/build-lender --lender-repository-id 123456789 \
            --target "$TARGET" --token-file - | tee "$out/dispatch.json"
          printf 'directory=%s\n' "$out" >> "${FORGEJO_OUTPUT:?}"
      - name: Wait for and verify the hosted build
        shell: bash
        env:
          RESULT_DIR: ${{ steps.dispatch.outputs.directory }}
          READ_TOKEN: ${{ secrets.HOSTED_BUILD_READ_TOKEN }}
        run: |
          set -euo pipefail
          umask 077
          printf '%s' "${READ_TOKEN:?Set the HOSTED_BUILD_READ_TOKEN secret}" |
            forge-ci platform hosted-fetch \
              --receipt "$RESULT_DIR/dispatch.json" \
              --token-file - --wait 10m --out "$RESULT_DIR/smoke.zip" |
            tee "$RESULT_DIR/artifact-receipt.json"
```

Run the workflow manually on the protected branch. Add `darwin/amd64` (Intel
Mac) or `linux/amd64` (Ubuntu) to the target list when you want more runners.
Each matrix job keeps its own receipt and ZIP
and passes only after verifying its exact GitHub result. The ZIP is in the
job's temporary directory; add your usual Forgejo artifact-upload step if
you want to retain it there.

If the wait times out, copy that job's dispatch JSON from the first step log
into `dispatch.json`. Fetch the **same run** from a terminal with an Actions
read credential in an owner-only file:

```sh
forge-ci platform hosted-fetch --receipt dispatch.json \
  --token-file /private/github-read-token --out smoke.zip > artifact-receipt.json
```

The machine running fetch needs outbound HTTPS to GitHub's API and artifact
storage. Forge CI checks the exact first attempt, runner, ZIP digest, expected
stdout, and executable format and architecture. The receipt includes separate
ZIP and binary SHA-256 values. This does not verify signed provenance.

Save the ZIP before its one-day retention expires. If dispatch returns no
run ID, reconcile the request in GitHub before retrying.

## Test your setup

1. **Offline, in the Forge CI source checkout:** check the installer and the
   dispatch/fetch guards without tokens or a forge:

   ```sh
   go test ./internal/cli/commands/platform ./internal/adapters/github -run Hosted
   ```

2. **Read-only, against your lender:** add `--check-only` to the dispatch
   command with your actual repo, ID, and token file. This resolves the ref
   and checks the installed workflow without spending runner minutes.
3. **Live, when you're ready:** use the Forgejo example with one target.
   Verify its `run_id`, artifact ID, and ZIP and binary digests before adding
   more targets. The [maintainer live test][live-pilot] is optional and uses
   a lender supplied by the operator.

[live-pilot]: live-runs.md#github-hosted-native-build-pilot

## Where a real build gets its source

There are two different commits. The **lender commit** identifies the workflow
in the GitHub repo. Forge CI resolves it and records it in the dispatch receipt.
The **source commit** identifies your project. After checking out the authorized
Forgejo revision, take the repository root and full commit from that checkout:

```sh
source_root=$(git rev-parse --show-toplevel)
source_commit=$(git -C "$source_root" rev-parse --verify 'HEAD^{commit}')
forge-ci platform hosted-pack --repo-root "$source_root" \
  --commit "$source_commit" --out source.tar
```

Check that this commit matches the event or release candidate you intended
before packing. For a private project, the separate build workflow should
receive the bundle and its digest through approved storage, not a local path
or a Forgejo token. The smoke dispatch doesn't send any source.

### Prepare an exact checkout from a Forgejo workflow

This example belongs in the **project** repository, not the GitHub lender.
It prepares inputs locally and stops there. Use it as the first part of a
trusted build job; a bundle in this job's workspace doesn't automatically
appear in the GitHub run. Run it on a protected branch that only trusted
contributors can change.

```yaml
name: Prepare hosted macOS build inputs
on: workflow_dispatch
jobs:
  prepare:
    if: ${{ forgejo.ref == 'refs/heads/main' }}
    runs-on: ci-builder
    steps:
      - name: Check out the selected Forgejo revision
        uses: https://code.forgejo.org/actions/checkout@de0fac2e4500dabe0009e67214ff5f5447ce83dd
        with:
          ref: ${{ forgejo.sha }}
          persist-credentials: false
      - name: Pack only that revision
        shell: bash
        env:
          SOURCE_COMMIT: ${{ forgejo.sha }}
        run: |
          set -euo pipefail
          umask 077
          root=$(git rev-parse --show-toplevel)
          test "$(git -C "$root" rev-parse HEAD)" = "$SOURCE_COMMIT"
          out=$(mktemp -d "${RUNNER_TEMP:?}/hosted-source.XXXXXX")
          forge-ci platform hosted-pack --repo-root "$root" \
            --commit "$SOURCE_COMMIT" --out "$out/source.tar" \
            > "$out/source-receipt.json"
          cat "$out/source-receipt.json"
```

Use the approved candidate commit instead of the event SHA if a release
preparation step has produced a new commit. This job needs source read access
and `forge-ci` on `PATH`, but no GitHub token. The receipt gives the local
bundle path and SHA-256. Keep a private bundle out of logs and public artifacts.

For next steps, see [planning Go and Rust macOS builds][native-plans]. If you
only need a pure-Go binary, consider cross-compiling instead of using a lender.

[native-plans]: live-runs.md#plan-go-and-rust-macos-builds

## Stage a project binary for GoReleaser

Start with a **snapshot**, not a publishing job. The
[project workflow example][project-workflow] belongs in a private lender at
`.github/workflows/forge-ci-hosted-project.yml`. It keeps the build separate
from packaging, signing and publication. Use a protected lightweight tag and
the exact reviewed lender commit. Keep the workflow on the default branch too
so GitHub registers it. The operator must protect the tag and reserve its name;
Forge CI does not verify the protection rules.

Provide a reviewed `ci/prepare-hosted-build` in the lender. It takes the
authorized plan digest, target and private working directory. It must admit
only approved requests, retrieve `plan.json`, `source.tar` and `toolchain.lock`
from operator-approved storage, and provision a pinned `forge-ci` and the
planned toolchain and dependencies. It writes `toolchain-paths.json` with
absolute `forge_ci`, `compiler`, `developer_dir` and `dependency_cache` paths.
The request supplies no URL, script, or command. Do not
give build source access to storage credentials; do not attach signing,
publishing or Forgejo credentials to the lender. Storage and toolchain
provisioning are operator setup, not provided by the example.

### Plan a Go or Rust CLI build

Run one of these examples from the trusted project checkout. Both produce
`plan.json` for an Apple Silicon binary named `my-cli`. Set `SOURCE_COMMIT`
and `BUNDLE_SHA256` from the exact authorized `hosted-pack` receipt. Set
`LOCK_SHA256` from the reviewed toolchain lock for the chosen recipe, and
match `XCODE_BUILD` and the exact language version to that lock.

**Go:** `./cmd/my-cli` is the main package. The default disables cgo; add
`--cgo` only if the project needs it and the lender is provisioned for it.

```sh
forge-ci platform hosted-plan --recipe go --target darwin/arm64 \
  --commit "$SOURCE_COMMIT" --bundle-sha256 "$BUNDLE_SHA256" \
  --toolchain-lock-sha256 "$LOCK_SHA256" --toolchain-version "$GO_VERSION" \
  --xcode-build "$XCODE_BUILD" --macos-minimum 13.0 \
  --binary my-cli --go-package ./cmd/my-cli > plan.json
```

**Rust:** `my-cli` is the Cargo binary target. Commit `Cargo.lock` and
prepare the lender's Cargo dependency cache for an offline, locked build.

```sh
forge-ci platform hosted-plan --recipe rust --target darwin/arm64 \
  --commit "$SOURCE_COMMIT" --bundle-sha256 "$BUNDLE_SHA256" \
  --toolchain-lock-sha256 "$LOCK_SHA256" --toolchain-version "$RUST_VERSION" \
  --xcode-build "$XCODE_BUILD" --macos-minimum 13.0 \
  --binary my-cli > plan.json
```

Choose your supported macOS minimum instead of `13.0` if it differs. Stage
the plan, bundle and lock in the approved storage your lender uses. Take
`PLAN_SHA` from the authorized plan receipt's `plan_sha256` field.

### Dispatch and fetch the binary

On the trusted Forgejo runner, use that `PLAN_SHA` and set `WORKFLOW_SHA`
to the SHA-256 of the exact reviewed lender workflow bytes. Set the
lender repo, numeric ID, protected tag and its commit. Use the same scoped
dispatch and read credentials as for smoke. Run each step from the project
checkout and ignore `.hosted-release.*/` in Git. Use a separate checkout for
parallel releases.

**1. Dispatch once.** The command creates a fresh private directory for this
attempt. Keep the printed `HOSTED_STAGE` path so you can resume fetching later.

```sh
set -eu
umask 077
HOSTED_STAGE=$(mktemp -d .hosted-release.XXXXXX)
export HOSTED_STAGE
printf 'HOSTED_STAGE=%s\n' "$HOSTED_STAGE"
cp plan.json "$HOSTED_STAGE/plan.json"
printf '%s\n' "$PLAN_SHA" > "$HOSTED_STAGE/plan.sha256"
forge-ci platform hosted-dispatch \
  --lender-repository "$LENDER_REPO" --lender-repository-id "$LENDER_ID" \
  --tag "$LENDER_TAG" --commit "$LENDER_COMMIT" --target darwin/arm64 \
  --workflow-sha256 "$WORKFLOW_SHA" --project-plan-sha256 "$PLAN_SHA" \
  --token-file /private/github-dispatch-token > "$HOSTED_STAGE/dispatch.json"
```

**2. Fetch the same run.** If the wait times out, rerun only this block with
the same `HOSTED_STAGE` in the retained project workspace. In a new shell or
CI step in that workspace, export the printed path first. A fresh runner
cannot resume from the path alone: it needs the original dispatch receipt,
plan and authorized plan digest. Do not retry an uncertain dispatch without
reconciling it in GitHub.

```sh
set -eu
umask 077
stage=${HOSTED_STAGE:?Use the staging directory printed at dispatch}
receipt=$(forge-ci platform hosted-fetch --receipt "$stage/dispatch.json" \
  --project-plan "$stage/plan.json" --project-plan-sha256 "$(cat "$stage/plan.sha256")" \
  --wait 25m \
  --token-file /private/github-read-token \
  --out "$stage/my-cli")
printf '%s\n' "$receipt" > "$stage/artifact-receipt.json"
```

Fetch checks the authorized plan, exact workflow run and attempt, hosted job,
artifact digest, Mach-O architecture and deployment floor, and the expected
binary digest if the plan includes one. It writes only the unsigned binary,
without overwriting an existing file. Keep the staging directory private and
outside `dist/`; the artifact receipt is not a signed build attestation.

### Package and checksum with GoReleaser OSS

No Pro license is needed. GoReleaser OSS takes the finished macOS archive as
an extra file; it does not import the bare binary into its build matrix.

Keep your existing `.goreleaser.yaml` and remove only the hosted
`darwin/arm64` target from its local build matrix. For example, these build
entries leave GoReleaser building a Linux target:

**Go:** exclude Apple Silicon with `ignore`.

```yaml
builds:
  - id: cli
    main: ./cmd/my-cli
    binary: my-cli
    goos: [linux, darwin]
    goarch: [arm64]
    ignore:
      - goos: darwin
        goarch: arm64
```

**Rust:** omit `aarch64-apple-darwin` from the explicit target list. This
example uses `cargo build` on a Linux AMD64 release runner with the Rust
target installed. Keep your existing cross-build setup on other hosts.

```yaml
builds:
  - id: cli
    builder: rust
    command: build
    binary: my-cli
    targets: [x86_64-unknown-linux-gnu]
    flags: [--release, --locked]
```

**Both:** merge the same archive path into `release.extra_files` and
`checksum.extra_files` so it is published **and** checksummed:

```yaml
release:
  extra_files:
    - glob: '{{ .Env.HOSTED_STAGE }}/my-cli_darwin_arm64.tar.gz'

checksum:
  extra_files:
    - glob: '{{ .Env.HOSTED_STAGE }}/my-cli_darwin_arm64.tar.gz'
```

**3. Package and test a snapshot.** Run this only after fetch succeeds, in a
clean checkout with no leftover untracked build inputs. The example checks
the checkout's commit, rejects changes to tracked files, and checks the binary
against the fetch receipt. It uses `jq` and `sha256sum`. Keep your existing
archive name and layout, and run GoReleaser without release credentials.

```sh
set -eu
umask 077
stage=${HOSTED_STAGE:?Use the staging directory printed at dispatch}
source_commit=$(jq -er .plan.request.source_commit "$stage/plan.json")
head_commit=$(git rev-parse --verify HEAD)
if [ "$head_commit" != "$source_commit" ]; then
  printf '%s\n' 'Checkout does not match the hosted build source commit' >&2
  exit 1
fi
if ! git diff --quiet HEAD --; then
  printf '%s\n' 'Use a checkout without changes to tracked files' >&2
  exit 1
fi
expected=$(jq -er .binary_sha256 "$stage/artifact-receipt.json")
actual=$(sha256sum "$stage/my-cli")
if [ "${actual%% *}" != "$expected" ]; then
  printf '%s\n' 'Staged binary does not match the fetch receipt' >&2
  exit 1
fi
chmod 0755 "$stage/my-cli"
tar -czf "$stage/my-cli_darwin_arm64.tar.gz" \
  -C "$PWD/$stage" my-cli -C "$PWD" README.md LICENSE
HOSTED_STAGE="$stage" goreleaser release --snapshot --clean
```

Check that the checksum file lists the macOS tarball exactly once. Compare
its filename and layout with your existing release, then test installation
and `my-cli --version` on a supported Mac. The fixed hosted build recipes
do not run GoReleaser build hooks or inject its Go `ldflags`. If your release
uses those for version or commit metadata, verify the hosted binary reports
the expected values before replacing the current build. Apply any required
archive hooks in the macOS packaging step.

A local GoReleaser snapshot checks packaging, not the hosted run or upload.
For Forge CI changes, the [offline tests above](#test-your-setup) cover
dispatch and fetch. To check a particular lender without spending runner
minutes, add `--check-only` to step 1; that receipt cannot be fetched. For
live acceptance, run step 1 without `--check-only`, then fetch and test one
snapshot before adding targets. Do not enable publication until the
trusted runner verifies signed provenance for the expected source, workflow,
builder and binary.

[project-workflow]: ../examples/hosted-build/github-actions/forge-ci-hosted-project.yml

## Next steps before using this for releases

### Make Forgejo report the build outcome

The [smoke fetch step](#3-dispatch-and-fetch-a-smoke-build) waits for the
**same run receipt** and saves the
verified ZIP. A failed build, verification failure, or timeout fails that
step without dispatching again. Attaching the ZIP remains a separate Forgejo
artifact-upload step; the example does not configure one:

```mermaid
flowchart LR
    D[Forgejo dispatches once] --> G[GitHub runs the build]
    D -->|Keep the run receipt| W[Forgejo waits for that run]
    W -->|Read-only HTTPS checks| G
    G -->|Upload ZIP| A[GitHub Actions artifact]
    W -->|Run succeeded| V[Forgejo fetches and verifies ZIP]
    V -->|GET over HTTPS| A
    V -->|Verified| S[Attach ZIP and pass Forgejo job]
    W -->|Failure or timeout| X[Fail without redispatch]
    V -->|Fetch or verification failed| X
```

### Protect the workflow that actually runs

Today, dispatch resolves the default-branch tip and checks the workflow there
against the bundled template. `--commit <full GitHub SHA>` requires a specific
tip, but it does not change the dispatch ref from a branch to an immutable
ref. The branch can move between check and dispatch: the bundled workflow
checks the expected SHA at startup, and fetch rejects a different SHA, but
those checks cannot prevent a replacement workflow from starting.

Protect the lender branch for smoke tests. To use a reviewed tag, have the
GitHub admin protect the tag against updates and deletion, and reserve its
name so nobody creates a branch with the same name. The tag must be lightweight
and point directly to the reviewed workflow commit. Then check it without
starting a job:

```sh
forge-ci platform hosted-dispatch --lender-repository YOUR-ORG/build-lender \
  --lender-repository-id "$LENDER_ID" --tag forge-ci-smoke-v1 \
  --commit "$REVIEWED_SHA" --token-file /private/github-token --check-only
```

Forge CI checks the tag and commit and refuses a same-named branch, but
does not verify GitHub's tag protection settings. The workflow must still
exist on the default branch for GitHub workflow dispatch. Removing
`--check-only` targets the tag; the receipt records the tag and exact commit
for read-back. This is a smoke workflow, not release authorization.

### Qualify one real release artifact first

Test one complete package with the intended installation method on the oldest
supported macOS version. Require reviewed recipes and verified signed
provenance for release inputs. Keep signing and publishing off the hosted
runner, and qualify additional targets separately.
