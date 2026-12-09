# SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
# SPDX-License-Identifier: CC0-1.0

# ==================================================================================== #
# LIVE - Live-forge conformance tier
# ==================================================================================== #

# Run the live-forge conformance tier against real Forgejo and GitLab instances.
#
# Gated by the `live` build tag, so `just test` never reaches it. It needs one
# input: a neutral live-target contract for this suite's lab account, `forgeci`,
# which the lab writes to the contract module's default path,
# $XDG_STATE_HOME/forge-lab/targets/forgeci.json (~/.local/state when unset):
#
#   just lab --account forgeci --fixtures --runners gitlab forgejo  # in Forge Lab
#   just test-live                                  # here: the complete profile
#   just test-live '^TestRegistry_'                 # an explicitly partial profile
#
# First follow docs/live-runs.md, Running it: human host setup, durable fixtures,
# runners and Fulcio on the selected road, then fresh forgeci targets. Bare just lab
# neither selects forgeci nor prepares fixtures, runners or Fulcio. Full requires
# both GitLab and Forgejo with workflow-runs and Fulcio issuer mappings.
#
# LAB_TARGETS_FILE overrides the path. No confirmation is typed: on lab hosts
# the compiled host allowlist, the compiled `fci-` prefix and the per-account
# credential are the authorization. The preflight prints what the run will
# touch, run identity included (`forge-labctl targets explain` shows the same),
# and a missing or stale contract is refused with where it looked.
#
# Everything else -- owners, hosts, registries, runners, Fulcio -- is read from
# the contract. The product is built and checksummed by the script, outside the
# tests, and handed over by path. A credential-redacted log of each run is kept
# under the XDG state directory; the script prints its path at the end.
#
# Credentials are the producer's to retire, and the suite refuses a stale one:
# mint the contract again in Forge Lab with `just targets --account forgeci
# gitlab forgejo` (LAB_ROAD=k3s on that road) once no run holds its lock.
# Replace the recipe shell so Just forwards signals to the cleanup-aware launcher.
[arg('scenario', help='Optional Go test-name regular expression; omit for the full live profile. Mutates disposable lab resources.')]
[doc('Live; container, network, destructive')]
[group('live')]
test-live scenario="":
    @if [ -z "$1" ]; then exec bash scripts/ci/run-live-tests.sh full; else exec bash scripts/ci/run-live-tests.sh focused "$1"; fi

# Preflight the live run the same arguments start, and write nothing to the
# lab: the contract and its CA, the credentials of the endpoints the run uses,
# the host tools and the build, then each scenario up to its admission, the
# checks it makes before its first effect, where it stops (livetest.Admitted).
# A scenario without that boundary is skipped at its first lab effect, before
# it, and makes the preflight unadmitted. It takes no live lock. Run it before Forge Lab's full-release
# wrapper, which swaps the runner in before the run's own preflight can refuse;
# a refusal here costs no runner swap.
#
#   just test-live-preflight
#   just test-live-preflight '^TestGitLabLayer_ConsumerTrial$'
[arg('scenario', help='Optional Go test-name regular expression, as for test-live; omit for the full live profile')]
[doc('Live; preflight a run, no lab writes')]
[group('live')]
test-live-preflight scenario="":
    @if [ -z "$1" ]; then FORGE_CI_LIVE_PREFLIGHT=1 exec bash scripts/ci/run-live-tests.sh full; else FORGE_CI_LIVE_PREFLIGHT=1 exec bash scripts/ci/run-live-tests.sh focused "$1"; fi

# Metadata-only: run before minting a contract for a signed-base reuse trial.
[doc('Live; check restored signing inputs, no provider')]
[group('live')]
test-live-signing-inputs:
    @exec go run ./test/live/internal/livetest/preflight signing-inputs

# Build the signer or kaniko job image of this commit and publish it to the
# lab registry, under the contract's account (forgeci unless LAB_TARGETS_FILE
# names another), through Forge Lab's own image command. It needs podman, the
# contract `just test-live` needs, and a Forge Lab checkout to run
# `just publish-image` in. Standard output is the one digest-pinned reference;
# everything else goes to standard error. A second run at the same commit
# reuses the local build and publishes the same digest.
#
# signer: the release scenarios run their signer jobs in the image a
# consumer's organization would build, containers/signer/Containerfile. A test
# does not build it; this recipe does, once per commit:
#
#   export FORGE_CI_LIVE_SIGNER_IMAGE="$(just test-live-image signer ~/src/forge-lab)"
#   just test-live '^TestForgejoLayer_MinimalBinaryRelease$'
#
# kaniko-job: a consumer trial with CI_IMAGE_BUILDER=kaniko runs its image
# builds in containers/kaniko-job/Containerfile, the way it runs on a runner
# pool without user namespaces. A run admits the image only when its source
# label names the repository the layer runs from, so the image is labelled
# with the trial's scratch layer on the lab in the contract:
#
#   just test-live-consumer forgejo <consumer-checkout> release CI_IMAGE_BUILDER=kaniko \
#     CI_IMAGE_BUILDER_JOB_IMAGE="$(just test-live-image kaniko-job ~/src/forge-lab)"
#
# A demo trial uses other layer repositories, which this image does not name.
# A GitLab trial takes a saved archive of the local build and labels it
# itself: FORGE_CI_LIVE_GITLAB_IMAGE_BUILDER=kaniko in docs/live-runs.md.
#
# kaniko-job github: inside Forge Lab's hosted session, the image of the
# hosted GitHub cells, labelled with the session's engine repository and
# pushed to the organization's GHCR with the external registry's token
# (FORGE_CI_LIVE_EXTERNAL_REGISTRY_TOKEN_FILE and _USER). Pass what it prints
# to the cells as kaniko-job-image=<reference>:
#
#   just test-live-image kaniko-job github
[arg('kind', help='signer or kaniko-job')]
[arg('forge_lab', help='Absolute path to the Forge Lab checkout used to publish the image, or github for the kaniko job image of the hosted GitHub cells')]
[doc('Live; publish a lab signer or kaniko-job image, or the kaniko-job image of the GitHub cells')]
[group('live')]
test-live-image kind forge_lab budget="" cpus="" memory_mib="" compiler_jobs="":
    #!/usr/bin/env bash
    set -euo pipefail
    source scripts/ci/image-build-settings.sh
    image_build_settings '' image-build-settings "$3" "$4" "$5" "$6" || exit 2
    case "$1" in
    signer | kaniko-job) exec go run ./test/live/internal/livetest/preflight publish-image "$1" "$2" ;;
    *) printf 'kind must be signer or kaniko-job, got %q\n' "$1" >&2 && exit 2 ;;
    esac

# Try a consumer repository against this engine checkout, before the engine
# commit is published anywhere:
#
#   just test-live-consumer <forgejo|gitlab|github> <consumer-checkout> <event> [setting ...]
#
# The consumer is HEAD of a clean checkout, named by absolute path, and is
# only read. Wherever its files name the layer it pins, the copy under test
# names the layer of this checkout; docs/live-runs.md, Trying a consumer, lists
# what is rewritten and what is set. Public and private consumer cases both run
# by default; FORGE_CI_LIVE_CONSUMER_VISIBILITY=public|private selects one for
# a focused rerun. The harness checks provider visibility before pushing source
# and verifies anonymous reads are refused. On the lab, the lock, the preflight
# and the log are those of `just test-live`.
#
# forgejo, events pull-request, release, lifecycle and snapshot, on the lab.
# A setting is key=value:
#
#   <VARIABLE>=<value>   a repository variable, name in capitals. The values
#                        @layer-commit and @request-commit stand for the
#                        commit of the layer under test and for the commit a
#                        release requests, which no caller can know before.
#   token=<SECRET>       a repository secret that receives the lab account's
#                        token, for a token the consumer reads under a name of
#                        its own. No other secret value can be given.
#   workflow=<file>      the workflow to judge; pullrequest-workflow.yml or release-workflow.yml
#                        when left out. A pull-request trial dispatches one
#                        that starts on no pull request on the trial branch,
#                        as release-snapshot-workflow.yml.
#   version=<X.Y.Z>      the version a release requests; 0.0.1 when left out.
#   image=<reference>    release only: an image on an external registry that
#                        must verify against the trial's key afterwards.
#   interrupt-after=<job>  release only: cancel the run once a job whose name
#                        starts with this succeeds, and check nothing was
#                        released. Request the same version again to rerun.
#
#   just test-live-consumer forgejo /absolute/myapp pull-request CI_JOB_IMAGE=<digest reference>
#   just test-live-consumer forgejo /absolute/myapp release RELEASE_PLATFORMS=linux/amd64
#
# A Forgejo release also needs FORGE_CI_LIVE_SIGNER_IMAGE from
# `just test-live-image signer`, ssh-keygen and gpg.
#
# lifecycle is the linked flow in one repository, for a demo with a
# development route (a service snapshot of its one container): a pull request
# on branch development, its native merge, the service development snapshot
# dispatched on the merged main, and a signed release request from it. It
# takes the release's settings but workflow=, next-version= and
# interrupt-after=, needs what a release needs and the container/readiness
# runner, and selects its builder with CI_IMAGE_BUILDER as the other events
# do. CI_JOB_IMAGE, pinned by digest, is a nanolinter image of the demo's
# toolchain flavour (nanolinter, its check tools and the toolchain): the
# demo's lint and build jobs run in it, and the snapshot builds the demo's
# producers in it. A plain runtime image fails the lint job on the forge.
# docs/live-runs.md, Lifecycle, has the rest.
#
#   just test-live-consumer forgejo /absolute/hello-maven-service/consumer lifecycle CI_JOB_IMAGE=<nanolinter java image, digest reference> RELEASE_PLATFORMS=linux/amd64
#   just test-live-consumer forgejo /absolute/hello-cargo-container/consumer lifecycle CI_JOB_IMAGE=<nanolinter rust image, digest reference> RELEASE_PLATFORMS=linux/amd64
#
# snapshot is the lifecycle's development phase alone, over every image the
# planner plans from the demo's declaration (hello-cargo-workspace): the
# harness's service development workflow dispatched on main, judged by the
# frozen plan and each planned image's receipt; nothing is released. It takes
# CI_JOB_IMAGE and CI_IMAGE_BUILDER as the lifecycle does, and none of the
# release's settings. Snapshot-only trials probe no readiness, even for one image.
#
#   just test-live-consumer forgejo /absolute/hello-cargo-workspace/consumer snapshot CI_JOB_IMAGE=<nanolinter rust image, digest reference> CI_IMAGE_BUILDER=buildah
#
# gitlab, on the lab, with prepared Docker image archives as settings, as for
# `just demo gitlab`. pull-request runs the consumer's own MR gate and takes
# job-archive= (the MR job image) and lint-archive= (default
# FORGE_CI_LIVE_LINT_IMAGE_ARCHIVE) alone. release runs the consumer's
# .gitlab/build-release.sh under the pinned release policy; it signs distro
# packages and needs the guarded full-release profile. It takes job-archive=
# (the non-root check image), build-archive= (the release builder) and
# signer-archive=, plus lint-archive= when the gate lints, KEY=value build
# variables and scenario=<exact consumer release test name>; see
# docs/live-runs.md. lifecycle is the linked flow in one project under
# one policy, for a demo with a development route on GitLab, a service
# snapshot of its one container from the declaration its release builds its
# images from (hello-maven-service, hello-cargo-container): a merge request on
# branch development, its native merge, the snapshot-images component on the
# merged main, and a signed release request from it. It takes the release's
# archives and settings but scenario= and next-version=; the build image is
# also the image the snapshot builds the service's producer with.
#
#   just test-live-consumer gitlab /absolute/hello-maven-service/consumer lifecycle job-archive=<path> build-archive=<path> signer-archive=<path> lint-archive=<path> version=0.2.0
#   just test-live-consumer gitlab /absolute/hello-cargo-container/consumer lifecycle job-archive=<path> build-archive=<path> signer-archive=<path> lint-archive=<path> version=0.2.0
#
# snapshot is the snapshot-images component alone, in one project under one
# policy, on a pipeline the harness requests on main, judged by the frozen
# plan and each planned image's receipt (hello-cargo-workspace,
# hello-monorepo). It takes job-archive= and, for a variant of the
# consumer's declaration, snapshot-declaration=<relative declaration>; each
# producer builds in the runtime image of its toolchain family,
# FORGE_CI_LIVE_JOB_IMAGE_ARCHIVE_<FAMILY>, and the images with the lane's
# builder, FORGE_CI_LIVE_BUILDAH_JOB_IMAGE_ARCHIVE or the kaniko one.
#
#   just test-live-consumer gitlab /absolute/hello-monorepo/consumer snapshot job-archive=<path>
#
# github, events pull-request, dev-release, release and lifecycle, on hosted GitHub. Runs
# inside Forge Lab's hosted session (`just github run --org ... --prefix ...
# --fixtures none` there), which writes the private context
# FORGE_LAB_GITHUB_CONTEXT names. org=<id> (required) is the numeric
# organization ID authorized for this run. HEAD of this checkout is
# force-pushed to main of <prefix>forge-ci in the organization, which builds
# its runtime images and moves v0.90.0-pre by default.
# For parallel consumers, use FORGE_CI_LIVE_ENGINE_MODE=prepare once, then
# FORGE_CI_LIVE_ENGINE_MODE=reuse; see docs/live-runs.md, Invariants from
# native trials. Release and lifecycle also need
# FORGE_CI_LIVE_GITHUB_RELEASE_TOKEN_FILE, separate from the session credential.
# A lifecycle checks Code Scanning only with
# FORGE_CI_LIVE_GITHUB_CODE_SCANNING_TOKEN_FILE (Code scanning alerts: write).
# The consumer's GitHub fixture workflows, pinned to that engine, run in a disposable
# <prefix><name>-<visibility>-<session> repository, deleted afterwards; the
# two visibilities run side by side, unless the release publishes a package
# the organization names apart from the repository (npm, Maven or an
# image-name), when they run one after the other. Other
# settings: workflow=<file> (not lifecycle), fixtures=<dir>, version=X.Y.Z
# (release and lifecycle), history=<commits> (release), RELEASE_PLATFORMS=<linux/amd64 and/or
# linux/arm64> (default linux/amd64), nanolinter-image= and
# megalinter-image=<reference>, and CI_IMAGE_BUILDER=buildah|kaniko with,
# for kaniko, CI_IMAGE_BUILDER_JOB_IMAGE=<digest reference>. The lifecycle runs the consumer's
# pullrequest-workflow.yml, release-snapshot-workflow.yml and release-workflow.yml fixtures in one repository.
# docs/live-runs.md, Trying a consumer on GitHub, has the prerequisites.
[arg('repo', help='Absolute path to a clean consumer checkout, for example /absolute/myapp')]
[arg('forge', help='forgejo, gitlab or github')]
[arg('event', help='pull-request, release, lifecycle or snapshot; github pull-request, dev-release, release or lifecycle')]
[arg('settings', help='key=value settings; gitlab: job-archive=, build-archive=, signer-archive=, lint-archive=; github: org=<id>; see docs/live-runs.md')]
[doc('Live; run a consumer against this engine')]
[group('live')]
test-live-consumer forge repo event *settings:
    #!/usr/bin/env bash
    set -euo pipefail
    # A relative GitHub context is the caller's; the launcher (test/live/cmd/liverun) does the rest.
    if [[ $1 == github && -n "${FORGE_LAB_GITHUB_CONTEXT:-}" && "$FORGE_LAB_GITHUB_CONTEXT" != /* ]]; then
        export FORGE_LAB_GITHUB_CONTEXT="{{ invocation_directory() }}/$FORGE_LAB_GITHUB_CONTEXT"
    fi
    exec bash scripts/ci/run-live-tests.sh consumer "$@"

# Show a consumer and keep it: a demo. `just demo-list` finds demos and
# `just demo-delete` removes one.
#
# The consumer's release, then a pull or merge request on the released main,
# kept as demo-<name>: demo/demo-<name> on the lab (account `demo`), or
# <prefix>demo-<name> in the GitHub test organization. Nothing is deleted, an
# existing demo is refused, the consumer's history is pushed, and the
# repository secrets the run set are deleted when it ends. event=lifecycle
# shows the lifecycle instead: a pull or merge request, its merge, the
# development snapshot and the release, of a service demo such as
# hello-maven-service or hello-go-service. event=pull-request shows the
# request alone.
#
# The consumer is the built-in demo test/live/fixtures/consumers/<name>, committed as one
# commit, or any clean checkout named by checkout=/absolute/path. Settings
# are the release trial's, plus per forge:
#
#   forgejo  version=<X.Y.Z>, CI_JOB_IMAGE= and other repository variables
#   gitlab   job-archive=, build-archive=, signer-archive= (the image archives;
#            lint-archive= too when the merge-request gate lints,
#            job-archive-<name>= for each $CI_JOB_IMAGE_<NAME> it checks in,
#            buildah-archive= when the release builds images),
#            job-user=<uid[:gid]> for the release's job-image jobs,
#            version=<X.Y.Z>, version-bump=maven and KEY=value variables for
#            the release build; with event=pull-request the merge request
#            alone, which takes job-archive=, lint-archive= and
#            job-archive-<name>= only; event=lifecycle takes the release's
#            archives and settings
#   github   org=<numeric organization ID>, run inside Forge Lab's
#            `just github run ... -- just --justfile <this> demo github ...`
#
#   just lab --account demo --runners gitlab forgejo    # in Forge Lab, first
#   just demo forgejo hello-maven version=0.2.0 CI_JOB_IMAGE=<reference>
#   just demo gitlab hello-maven-service checkout=/abs/myapp \
#     job-archive=/abs/job.tar build-archive=/abs/build.tar signer-archive=/abs/signer.tar
#   just demo gitlab myapp checkout=/abs/myapp event=pull-request \
#     job-archive=/abs/job.tar lint-archive=/abs/lint.tar
#   just demo forgejo hello-go-service event=lifecycle version=0.2.0 \
#     CI_JOB_IMAGE=<reference> CI_IMAGE_BUILDER=buildah
#   just demo gitlab hello-maven-service event=lifecycle version=0.2.0 job-user=65532:65532 \
#     job-archive=/abs/java.tar build-archive=/abs/java.tar signer-archive=/abs/signer.tar \
#     lint-archive=/abs/lint.tar buildah-archive=/abs/buildah.tar
#   just targets-revoke ~/.local/state/forge-lab/targets/demo.json   # when over
#
# docs/live-runs.md, Showing a consumer, lists the images each forge needs.
[arg('name', help='Demo name: a directory of test/live/fixtures/consumers, or the name for checkout=')]
[arg('forge', help='forgejo, gitlab or github')]
[arg('settings', help='checkout=/abs for another consumer; event=pull-request or event=lifecycle (default the release); release-trial key=value settings; gitlab: job-archive=, build-archive=, signer-archive=, lint-archive=, job-archive-<name>=, buildah-archive=; github: org=<id>')]
[doc('Live; show a consumer and keep it')]
[group('demo')]
demo forge name *settings:
    #!/usr/bin/env bash
    set -euo pipefail
    # A relative GitHub context is the caller's; the launcher (test/live/cmd/liverun) does the rest.
    if [[ $1 == github && -n "${FORGE_LAB_GITHUB_CONTEXT:-}" && "$FORGE_LAB_GITHUB_CONTEXT" != /* ]]; then
        export FORGE_LAB_GITHUB_CONTEXT="{{ invocation_directory() }}/$FORGE_LAB_GITHUB_CONTEXT"
    fi
    exec bash scripts/ci/run-live-tests.sh demo "$@"

# Build one runtime image of this tree for this machine's architecture and
# save it as <directory>/forge-ci-runtime-<target>.tar, the archive a GitLab
# trial takes as job-archive=, job-archive-<name>= or build-archive=. Its engine is the build this
# tree records, checked against .engine/bin/forge-ci-linux-<arch>.sha256 as
# the published images are, so GitLab's build components run the candidate's
# engine, as Forgejo's do, and not whatever a published image carries.
# Prints the archive's path.
[arg('target', help='Runtime target of containers/runtime/images.json, e.g. go')]
[arg('directory', help='Absolute directory to write the archive to')]
[doc('Build a candidate runtime image archive; network')]
[group('build')]
runtime-image-archive target directory budget="" cpus="" memory_mib="" compiler_jobs="":
    #!/usr/bin/env bash
    set -euo pipefail
    target=$1 directory=$2
    source scripts/ci/image-build-settings.sh
    declare -a image_build_args
    image_build_settings image_build_args image-build-settings "$3" "$4" "$5" "$6" || exit 2
    arch=$("{{ just_executable() }}" --justfile "{{ justfile() }}" _host-goarch)
    if ! jq -e --arg target "$target" --arg arch "$arch" \
        'any(.[]; .target == $target and (.archs | index($arch)))' containers/runtime/images.json >/dev/null; then
        printf 'no %s runtime target %q in containers/runtime/images.json\n' "$arch" "$target" >&2
        exit 2
    fi
    if [[ "$directory" != /* ]]; then
        printf 'the archive directory must be an absolute path, got %q\n' "$directory" >&2
        exit 2
    fi
    # The image is keyed by the commit, as test-live-image's are: the lab's
    # GitLab runner shares this host's image store and starts a job image it
    # finds here by its local name, so a build for another commit must not
    # take that name. Its inputs must be that commit's; the engine is checked
    # against .engine/bin below.
    inputs=(containers/runtime scripts/bootstrap templates .engine/bin)
    if [[ -n "$(git status --porcelain --untracked-files=all -- "${inputs[@]}")" ]]; then
        printf 'the %s runtime image inputs have uncommitted changes; commit or stash them first:\n' "$target" >&2
        git status --short --untracked-files=all -- "${inputs[@]}" >&2
        exit 2
    fi
    commit=$(git rev-parse --verify HEAD)
    image="localhost/forge-ci-runtime-$target:$commit"
    # The image's whole build context, and nothing of the tree beyond it.
    context=$(mktemp -d "${TMPDIR:-/tmp}/forge-ci-runtime-image.XXXXXXXX")
    trap 'rm -rf -- "$context"' EXIT
    mkdir -p -- "$context/scripts" "$context/cli-prebuilt"
    bash scripts/ci/engine-binary.sh build-checked "$arch" "$context/cli-prebuilt/forge-ci" >&2
    cp -R -- scripts/bootstrap "$context/scripts/bootstrap"
    cp -R -- templates "$context/templates"
    # A group-writable file from the caller's umask fails the smoke's permission check.
    chmod -R go-w -- "$context"
    podman build "${image_build_args[@]}" --file containers/runtime/Containerfile --target "$target" --tag "$image" "$context" >&2
    mkdir -p -- "$directory"
    archive="$directory/forge-ci-runtime-$target.tar"
    rm -f -- "$archive"
    podman save --quiet --format docker-archive --output "$archive" "$image"
    printf '%s\n' "$archive"

# Build the Buildah job image of this tree, containers/buildah-job, for this
# machine's architecture and save it as <directory>/forge-ci-buildah-job.tar:
# the archive a GitLab trial takes as buildah-archive=, the release's
# builder-job-image, and as build-archive= for a build that runs only
# `forge-ci container build`. Before saving, it builds an image inside it
# rootless, as UID 1000 in group 0, and as root, which a pool may force;
# where this host's containers may not nest a user namespace, the smoke says
# so and is skipped. Prints the archive's path.
[arg('directory', help='Absolute directory to write the archive to')]
[doc('Build the Buildah job image archive; network')]
[group('build')]
buildah-job-image-archive directory budget="" cpus="" memory_mib="" compiler_jobs="":
    #!/usr/bin/env bash
    set -euo pipefail
    directory=$1
    source scripts/ci/image-build-settings.sh
    declare -a image_build_args
    image_build_settings image_build_args image-build-settings "$2" "$3" "$4" "$5" || exit 2
    if [[ "$directory" != /* ]]; then
        printf 'the archive directory must be an absolute path, got %q\n' "$directory" >&2
        exit 2
    fi
    # Keyed by the commit, as the runtime image archive is.
    if [[ -n "$(git status --porcelain --untracked-files=all -- containers/buildah-job)" ]]; then
        printf 'the Buildah job image inputs have uncommitted changes; commit or stash them first:\n' >&2
        git status --short --untracked-files=all -- containers/buildah-job >&2
        exit 2
    fi
    commit=$(git rev-parse --verify HEAD)
    image="localhost/forge-ci-buildah-job:$commit"
    podman build "${image_build_args[@]}" --file containers/buildah-job/Containerfile \
        --label "org.opencontainers.image.revision=$commit" \
        --tag "$image" containers/buildah-job >&2
    base=$(sed -n 's/^FROM //p' containers/buildah-job/Containerfile)
    for user in 1000:0 0:0; do
        podman run --rm -i --user "$user" "$image" bash -s -- "$base" <scripts/ci/buildah-job-smoke.sh >&2
    done
    mkdir -p -- "$directory"
    archive="$directory/forge-ci-buildah-job.tar"
    rm -f -- "$archive"
    podman save --quiet --format docker-archive --output "$archive" "$image"
    printf '%s\n' "$archive"

# Build the kaniko job image of this tree, containers/kaniko-job, for this
# machine's architecture and save it as <directory>/forge-ci-kaniko-job.tar:
# the archive a trial pushes and labels for the layer it runs from
# (FORGE_CI_LIVE_KANIKO_JOB_IMAGE_ARCHIVE). Prints the archive's path.
[arg('directory', help='Absolute directory to write the archive to')]
[doc('Build the kaniko job image archive; network')]
[group('build')]
kaniko-job-image-archive directory budget="" cpus="" memory_mib="" compiler_jobs="":
    #!/usr/bin/env bash
    set -euo pipefail
    directory=$1
    source scripts/ci/image-build-settings.sh
    declare -a image_build_args
    image_build_settings image_build_args image-build-settings "$2" "$3" "$4" "$5" || exit 2
    if [[ "$directory" != /* ]]; then
        printf 'the archive directory must be an absolute path, got %q\n' "$directory" >&2
        exit 2
    fi
    # Keyed by the commit, as the runtime image archive is.
    if [[ -n "$(git status --porcelain --untracked-files=all -- containers/kaniko-job)" ]]; then
        printf 'the kaniko job image inputs have uncommitted changes; commit or stash them first:\n' >&2
        git status --short --untracked-files=all -- containers/kaniko-job >&2
        exit 2
    fi
    commit=$(git rev-parse --verify HEAD)
    image="localhost/forge-ci-kaniko-job:$commit"
    podman build "${image_build_args[@]}" --file containers/kaniko-job/Containerfile \
        --label "org.opencontainers.image.revision=$commit" \
        --tag "$image" containers/kaniko-job >&2
    mkdir -p -- "$directory"
    archive="$directory/forge-ci-kaniko-job.tar"
    rm -f -- "$archive"
    podman save --quiet --format docker-archive --output "$archive" "$image"
    printf '%s\n' "$archive"

# List the demos `just demo` made: each demo with its repositories, IDs and
# links. On the lab it reads lab account demo's contract; on GitHub it runs
# inside Forge Lab's `just github run` and takes org=<id>.
[arg('forge', help='forgejo, gitlab or github')]
[arg('settings', help='github: org=<numeric organization ID>')]
[doc('Live; list the kept demos')]
[group('demo')]
demo-list forge *settings:
    #!/usr/bin/env bash
    set -euo pipefail
    # A relative context path is the caller's; just runs this in the justfile's directory.
    if [[ -n "${FORGE_LAB_GITHUB_CONTEXT:-}" && "$FORGE_LAB_GITHUB_CONTEXT" != /* ]]; then
        export FORGE_LAB_GITHUB_CONTEXT="{{ invocation_directory() }}/$FORGE_LAB_GITHUB_CONTEXT"
    fi
    GOTOOLCHAIN=local GOPROXY=off GOSUMDB=off exec go run -buildvcs=false ./test/live/internal/livetest/demoadmin list "$@"

# Delete one demo for good. It shows exactly what goes, then asks for the
# demo's name (or takes confirm=<name>); each repository is deleted by the ID
# it was listed with. When the lab has no demo left it says how to retire the
# account's token in Forge Lab.
[arg('name', help='The demo, as `just demo-list` names it, for example hello-maven-service')]
[arg('forge', help='forgejo, gitlab or github')]
[arg('settings', help='confirm=<name> instead of typing it; github: org=<numeric organization ID>')]
[doc('Live; delete a kept demo')]
[group('demo')]
demo-delete forge name *settings:
    #!/usr/bin/env bash
    set -euo pipefail
    # A relative context path is the caller's; just runs this in the justfile's directory.
    if [[ -n "${FORGE_LAB_GITHUB_CONTEXT:-}" && "$FORGE_LAB_GITHUB_CONTEXT" != /* ]]; then
        export FORGE_LAB_GITHUB_CONTEXT="{{ invocation_directory() }}/$FORGE_LAB_GITHUB_CONTEXT"
    fi
    GOTOOLCHAIN=local GOPROXY=off GOSUMDB=off exec go run -buildvcs=false ./test/live/internal/livetest/demoadmin delete "$@"

# Minimal preparation checks: public test snapshots and a temporary CLI asset,
# existing toolchain images, throwaway SSH keys and read-only package inspection.
[arg('org', help='Numeric GitHub organization ID authorized by Forge Lab')]
[arg('token_file', help='Absolute private Packages PAT path; read-only retention preview only')]
[doc('Live GitHub; minimal preparation and retention')]
[group('live')]
test-live-github-minimal org token_file:
    #!/usr/bin/env bash
    set -euo pipefail
    state=$(mktemp -d "${TMPDIR:-/tmp}/forge-ci-minimal.XXXXXXXX")
    trap 'rm -rf -- "$state"' EXIT
    GOTOOLCHAIN=local CGO_ENABLED=0 go build -trimpath -buildvcs=false -o "$state/forge-ci" ./cmd/forge-ci
    FORGE_CI_LIVE_GITHUB_ORG_ID="$1" FORGE_CI_LIVE_EXTERNAL_REGISTRY_TOKEN_FILE="$2" FORGE_CI_LIVE_BIN="$state/forge-ci" \
        GOTOOLCHAIN=local GOPROXY=off GOSUMDB=off go test -tags=live -count=1 -buildvcs=false -timeout=75m -v \
        -run='^TestGitHub_MinimalPreparation$' ./test/live/internal/livetest/

# API-only prerelease admission/retry checks; no engine image build or runner jobs.
[arg('org', help='Numeric GitHub organization ID explicitly authorized by the Forge Lab session')]
[doc('Live GitHub; prerelease API round trips')]
[group('live')]
test-live-github-release-api org:
    FORGE_CI_LIVE_GITHUB_ORG_ID="$1" GOTOOLCHAIN=local GOPROXY=off GOSUMDB=off go test -tags=live -count=1 -timeout=10m -v -run='^TestGitHubRelease_PrereleaseAPI$' ./test/live/githubconsumer/

# Public hosted action acceptance using a checksum-pinned locally built CLI.
[group('live')]
test-live-github-parent-pull org:
    #!/usr/bin/env bash
    set -euo pipefail
    state=$(mktemp -d "${TMPDIR:-/tmp}/forge-ci-parent-pull.XXXXXXXX")
    trap 'rm -rf -- "$state"' EXIT
    GOTOOLCHAIN=local CGO_ENABLED=0 go build -trimpath -buildvcs=false -o "$state/forge-ci" ./cmd/forge-ci
    FORGE_CI_LIVE_GITHUB_ORG_ID="$1" FORGE_CI_LIVE_BIN="$state/forge-ci" \
        GOTOOLCHAIN=local GOPROXY=off GOSUMDB=off go test -tags=live -count=1 -buildvcs=false -timeout=25m -v \
        -run='^TestGitHub_PublicParentPull$' ./test/live/internal/livetest/

# Real scheduling semantics plus the actual CLI binary-publication workflow.
# Uses separate disposable repositories; no engine image build is needed.
[arg('org', help='Numeric GitHub organization ID explicitly authorized by the Forge Lab session')]
[doc('Live GitHub; self-release scheduling and assets')]
[group('live')]
test-live-github-self-release org:
    FORGE_CI_LIVE_GITHUB_ORG_ID="$1" GOTOOLCHAIN=local GOPROXY=off GOSUMDB=off go test -tags=live -count=1 -parallel=2 -buildvcs=false -timeout=75m -v -run='^TestGitHubSelfRelease_Binary(Scheduling|Assets)$' ./test/live/internal/livetest/

# Exercise signed native GitLab release jobs with caller-prepared image archives.
[arg('job', help='Path to the prepared Docker archive for the release job image')]
[arg('signer', help='Path to the prepared Docker archive for the signer image')]
[doc('Live GitLab; minimal signed release')]
[group('live')]
test-live-gitlab-release job signer:
    @FORGE_CI_LIVE_JOB_IMAGE_ARCHIVE="$1" FORGE_CI_LIVE_SIGNER_IMAGE_ARCHIVE="$2" \
        exec bash scripts/ci/run-live-tests.sh focused '^TestGitLabRelease_MinimalSignedArtifacts$'

# Check first-push protection with a real clean consumer; no job images needed.
[arg('repo', help='Absolute path to a clean reviewed consumer checkout')]
[doc('Live GitLab; consumer branch protection')]
[group('live')]
test-live-gitlab-branch-protection repo:
    @FORGE_CI_LIVE_CONSUMER="$1" exec bash scripts/ci/run-live-tests.sh focused '^TestGitLabRelease_ConsumerBranchProtection$'

# This specifically probes Buildah RUN capability on the privileged runner.
[arg('build', help='Prepared Docker archive of the reviewed Buildah-capable build image; requires the privileged runner')]
[doc('Live GitLab; Buildah RUN capability')]
[group('live')]
test-live-gitlab-buildah build:
    @FORGE_CI_LIVE_BUILD_IMAGE_ARCHIVE="$1" exec bash scripts/ci/run-live-tests.sh focused '^TestGitLabRelease_BuildImageCapability$'

# Observe the ready marker in GitLab's job trace, then interrupt this launcher.
[doc('Live GitLab; interrupt an active job (exit 130)')]
[group('live')]
test-live-gitlab-interrupted-job:
    @FORGE_CI_LIVE_INTERRUPT_PROBE=gitlab-workflow exec bash scripts/ci/run-live-tests.sh focused '^TestGitLabWorkflow_InterruptedJob$'

# Prepare a directory for live runs: everything the named lanes take, built
# from HEAD once.
#
# Publishes the signer image and each named nanolinter job image (package
# nanolinter-<flavor>) with Forge Lab, saves those images, the Buildah and
# kaniko job images and each runtime image the named lanes' cases and the
# GitLab gates of their demos take as archives, exports every demo of
# test/live/fixtures/consumers as a one-commit checkout under <dir>/demos, and writes
# <dir>/prepared.env: image references, archive paths and PREPARED_COMMIT, no
# secrets. A dirty checkout or a stale engine checksum is refused. A lane is
# forgejo or gitlab, every lane of the forge, or one lane of
# livetest.PreparedLanes by name; gitlab includes the Android lane, whose
# gates lint in job-image=kotlin:<image> and build in the Android runtime image.
#
#   just test-live-prepare ~/src/forge-lab ~/prepared/k3s \
#     k3s-private-forgejo k3s-private-gitlab \
#     job-image=go:localhost/nanolinter-go:dev job-image=java:localhost/nanolinter-java:dev
#
# docs/live-runs.md, Prepare and run, has the whole run.
[arg('dir', help='Absolute prepared directory: new, empty, or an earlier one to replace')]
[arg('lanes', help='forgejo, gitlab or a lane name per lane to prepare for, and optional job-image=<flavor>:<local image>, published as nanolinter-<flavor>')]
[arg('forge_lab', help='Absolute path to the Forge Lab checkout used to publish the images')]
[doc('Live; prepare the images and demos of this commit')]
[group('live')]
test-live-prepare forge_lab dir +lanes:
    @exec go run ./test/live/internal/livetest/preflight prepare "$@"

# Verify an existing local preparation with the same lane and job-image
# arguments. This neither prepares on a mismatch nor admits a live run.
[doc('Live; verify preparation in place without building or dispatching')]
[group('live')]
test-live-verify-prepared dir +lanes:
    @exec go run ./test/live/internal/livetest/preflight verify-prepared "$@"

# Run cases of the Go tables (livetest.ForgejoPreparedCases,
# GitLabPreparedCases) on the demos and images of a prepared directory. A
# case is the subtest <test>/<lane>/<demo>/<event>/<builder>/<visibility>, so
# the `go test -run` pattern selects a whole lane or one cell;
# livetest.PreparedLanes lists the lanes and the scenarios each runs beside
# its cases. Visibility and administrator inputs are the caller's
# (FORGE_CI_LIVE_CONSUMER_VISIBILITY, FORGE_CI_LIVE_ADMIN_<CHECK>). Refused
# unless HEAD is the prepared commit with nothing on top. set=small or
# set=medium runs only the cases of that run set among those the pattern
# selects, each with the visibility it has in the set. after=small or
# after=medium, a set below set=, runs what the set runs and that set did
# not; small, medium after small and full after medium on one commit are
# one full run. docs/live-runs.md, Run sets. The preflight refuses a
# credential that would be stale within 12 hours: mint the contract right
# before the run.
#
#   FORGE_CI_LIVE_CONSUMER_VISIBILITY=private just test-live-prepared ~/prepared/k3s forgejo '^TestForgejoLayer_ConsumerTrial$/^private$'
#   just test-live-prepared ~/prepared/k3s forgejo '^TestForgejoLayer_ConsumerLifecycle$/^lifecycle$/^hello-maven-service$/^lifecycle$/^kaniko$/^public$'
#   just test-live-prepared ~/prepared/k3s forgejo '^TestForgejoLayer_' set=small
#   just test-live-prepared ~/prepared/k3s gitlab '^TestGitLab(Layer|Release)_' set=small
#   just test-live-prepared ~/prepared/k3s forgejo '^TestForgejoLayer_' set=medium after=small
#   just test-live-prepared ~/prepared/compose arbinel '^TestForgejoLayer_' set=small
#
# <endpoint> is the one endpoint the run drives (LAB_ENDPOINTS): gitlab, or
# a Forgejo endpoint such as forgejo or arbinel, whose run takes the
# Forgejo cases.
[arg('dir', help='Absolute prepared directory from just test-live-prepare')]
[arg('run', help='go test -run pattern: <test>/<lane>[/<demo>/<event>/<builder>/<visibility>]')]
[arg('set', help='set=small, set=medium or set=full: the run set whose cases run')]
[arg('after', help='after=small or after=medium, a set below set=: run only what that set did not')]
[arg('endpoint', help='the contract endpoint to drive: forgejo, arbinel or gitlab')]
[doc('Live; run prepared demo cases from the Go tables; network, destructive')]
[group('live')]
test-live-prepared dir endpoint run set="set=full" after="":
    @FORGE_CI_LIVE_PREPARED="$1" LAB_ENDPOINTS="$2" FORGE_CI_LIVE_SET="${4#set=}" FORGE_CI_LIVE_AFTER="${5#after=}" exec bash scripts/ci/run-live-tests.sh focused "$3"

# Print the live rows the commits after <base> can affect, and run nothing:
# for each path of `git diff <base>..HEAD`, the rows of the table
# livetest.liveEffects (test/live/internal/livetest/affectedrows.go). On
# forgejo and gitlab a line is a pattern for `just test-live-prepared`; on
# github it is `<demo> <event> [setting ...]`, a cell of livetest.GitHubCells
# that `just test-live-consumer github` runs. A path the table has no entry for can affect every row, and
# standard error names each path that does. The full matrix still runs before
# a release; docs/live-runs.md, Rows a change can affect.
#
# With set=small or set=medium the rows are those of that run set alone; give
# `just test-live-prepared` the same set.
#
#   just test-live-affected 1fcb2a12 forgejo
#   just test-live-affected 1fcb2a12 forgejo set=small
[arg('set', help='set=small, set=medium or set=full: the run set whose rows are printed')]
[arg('base', help='The commit whose rows are already run; the change is base..HEAD')]
[arg('forge', help='forgejo, gitlab or github')]
[doc('Print the live rows the commits since a base can affect; runs nothing')]
[group('live')]
test-live-affected base forge set="set=full":
    #!/usr/bin/env bash
    set -euo pipefail
    # A rename is a change of both paths. The diff's own failure ends the
    # recipe, so a mistyped commit never reads as a change of nothing.
    paths=$(git diff --name-only --no-renames "$1..HEAD" --)
    go run ./test/live/internal/livetest/preflight affected-rows "$2" "${3#set=}" <<<"$paths"

# Run the hosted GitHub cells of a run set (livetest.GitHubCells), one after
# another, on the demos of a prepared directory: the engine is prepared once
# (FORGE_CI_LIVE_ENGINE_MODE=prepare), then each cell is one `just
# test-live-consumer github` call that reuses it, with the cell's settings,
# the settings given here (one lint image a flavor the cells pin, as
# nanolinter-image=<flavor>:<digest reference>, and the kaniko cell's job
# image, kaniko-job-image=<digest reference>) and, in a
# set below the full one, the cell's one visibility. A cell with both runs
# them side by side, unless its release publishes an organization package
# (npm, Maven or an image-name), which the two would share. after=small or
# after=medium right after the set runs the cells and visibilities of the
# set that the set after did not. Run it inside Forge
# Lab's hosted session, as a single trial: it starts no session. Each lint
# flavor takes the public image the lab prepare recorded in the directory's
# prepared.env (PUBLIC_JOB_IMAGE_<FLAVOR>), or nanolinter-image=, which wins.
# Before anything runs it refuses a setting a cell does not take, a lint
# flavor with no image, a set with the kaniko cell and no kaniko-job-image=, and a
# set with a
# release or a lifecycle when FORGE_CI_LIVE_GITHUB_RELEASE_TOKEN_FILE is
# unset. The run directory, under the live runs' root, gets a log of the
# engine and of each cell, and cells.txt: the run set and, of a delta run,
# the set after, then a line a cell: passed, failed or not-covered. No cell
# is run again, and any that did not pass fails the recipe. docs/live-runs.md, Hosted GitHub cells.
#
#   just test-live-github-cells ~/prepared/k3s <org-id> set=medium kaniko-job-image=<digest reference>
#   just test-live-github-cells ~/prepared/k3s <org-id> set=full after=medium kaniko-job-image=<digest reference>
[arg('dir', help='Absolute prepared directory from just test-live-prepare')]
[arg('org', help='Numeric ID of the organization the hosted session authorizes')]
[arg('set', help='set=small, set=medium or set=full: the run set whose cells run')]
[arg('settings', help='after=small or after=medium first for a delta run, then nanolinter-image=<flavor>:<digest reference> for a lint flavor the prepared directory has no public image of, kaniko-job-image=<digest reference> for the kaniko cell (medium and full), and key=value settings for every cell: megalinter-image=, RELEASE_PLATFORMS=')]
[doc('Live; run the hosted GitHub cells of a run set in the hosted session')]
[group('live')]
test-live-github-cells dir org set="set=full" *settings:
    #!/usr/bin/env bash
    set -euo pipefail
    # Built, not go run, which reports every failure as 1: the run exits 130
    # once interrupted and 2 for a refusal.
    tool=$(mktemp -d)
    trap 'rm -rf -- "$tool"' EXIT
    go build -o "$tool/preflight" ./test/live/internal/livetest/preflight
    status=0
    JUST="{{ just_executable() }}" "$tool/preflight" run-github-cells "$@" || status=$?
    exit "$status"

