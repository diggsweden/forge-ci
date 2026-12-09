#!/bin/bash
# SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
# SPDX-License-Identifier: CC0-1.0

# Receiver glue only. Source must be a fresh administrator-pinned engine checkout.
# Verification/transport admission remain owned by canonical-cli-delivery.sh.
#
# prepare, admit, receive   the CLI built in this run, delivered as an artifact
# image-prepare, image-extract, image-receive
#                           the CLI the pinned runtime image carries: a runtime
#                           image holds the build its engine commit records, so
#                           nothing is compiled and nothing is downloaded but
#                           the image the administrator already pinned
# gate                      the one admission of the delivery context, before
#                           anything else of the action: the source, the
#                           engine identity, the runtime image and, for a
#                           build, the original producer of this run; it
#                           exports the admitted values to the job
#
# Either way the launcher runs only bytes that match the checksum the pinned
# engine commit records, checked again at every invocation.
set -euo pipefail
export PATH=/usr/bin:/bin
[[ $# == 1 ]]
if [[ "$1" == gate ]]; then
  fail() {
    printf 'ERROR: %s\n' "$1" >&2
    exit 1
  }
  admitted=(ENGINE_REPOSITORY ENGINE_COMMIT ENGINE_ORIGIN RUNTIME_IMAGE FORGE_CI_SOURCE PRODUCER_ARTIFACT_ID PRODUCER_ARTIFACT_NAME PRODUCER_RUN_ID PRODUCER_RUN_ATTEMPT PRODUCER_ENGINE_REPOSITORY PRODUCER_ENGINE_COMMIT CANONICAL_PRODUCER_RESULT)
  for variable in GITHUB_RUN_ID GITHUB_RUN_ATTEMPT GITHUB_SERVER_URL "${admitted[@]}"; do
    [[ -v "$variable" ]] || printf -v "$variable" '%s' ''
  done
  [[ "$GITHUB_RUN_ID" =~ ^[1-9][0-9]*$ && "$GITHUB_RUN_ATTEMPT" =~ ^[1-9][0-9]{0,8}$ ]] || fail "expected GITHUB_RUN_ID and GITHUB_RUN_ATTEMPT to be positive integers, got $GITHUB_RUN_ID and $GITHUB_RUN_ATTEMPT; run this job on GitHub Actions"
  # The CLI of the pinned runtime image has no producer in this run.
  [[ "$FORGE_CI_SOURCE" == image || "$FORGE_CI_SOURCE" == build ]] || fail "expected forge-ci-source image or build, got $FORGE_CI_SOURCE; pass the value the plan job reports"
  if [[ "$FORGE_CI_SOURCE" != image ]]; then
    [[ "$CANONICAL_PRODUCER_RESULT" == success && "$PRODUCER_RUN_ID" == "$GITHUB_RUN_ID" ]] || fail "expected a successful canonical CLI build from run $GITHUB_RUN_ID, got result $CANONICAL_PRODUCER_RESULT from run $PRODUCER_RUN_ID attempt $PRODUCER_RUN_ATTEMPT; fix the Setup: build Forge CI job, or see docs/failed-release-recovery.md before a re-run"
    [[ "$PRODUCER_RUN_ATTEMPT" =~ ^[1-9][0-9]{0,8}$ ]] || fail "expected a canonical CLI build from run $GITHUB_RUN_ID attempt <= $GITHUB_RUN_ATTEMPT, got attempt $PRODUCER_RUN_ATTEMPT; fix the Setup: build Forge CI job, or see docs/failed-release-recovery.md before a re-run"
    ((PRODUCER_RUN_ATTEMPT <= GITHUB_RUN_ATTEMPT)) || fail "expected a canonical CLI build from run $GITHUB_RUN_ID attempt <= $GITHUB_RUN_ATTEMPT, got attempt $PRODUCER_RUN_ATTEMPT; fix the Setup: build Forge CI job, or see docs/failed-release-recovery.md before a re-run"
  fi
  [[ "$ENGINE_REPOSITORY" =~ ^[A-Za-z0-9_-][A-Za-z0-9_.-]*/[A-Za-z0-9_-][A-Za-z0-9_.-]*$ && "$ENGINE_COMMIT" =~ ^[0-9a-f]{40}$ ]] || fail "expected the engine as owner/name at a 40-hex commit, got $ENGINE_REPOSITORY at $ENGINE_COMMIT; pass the resolver's outputs unchanged"
  [[ "$FORGE_CI_SOURCE" == image ]] || [[ "$PRODUCER_ENGINE_REPOSITORY" == "$ENGINE_REPOSITORY" && "$PRODUCER_ENGINE_COMMIT" == "$ENGINE_COMMIT" ]] || fail "expected the canonical CLI built from $ENGINE_REPOSITORY at $ENGINE_COMMIT, got $PRODUCER_ENGINE_REPOSITORY at $PRODUCER_ENGINE_COMMIT; build the CLI in this run from the commit the uses: line pins"
  [[ "$FORGE_CI_SOURCE" == image ]] || [[ "$PRODUCER_ARTIFACT_ID" =~ ^[1-9][0-9]*$ && "$PRODUCER_ARTIFACT_NAME" == "forge-ci-canonical-linux-$GITHUB_RUN_ID-$PRODUCER_RUN_ATTEMPT-$ENGINE_COMMIT" ]] || fail "expected canonical CLI artifact forge-ci-canonical-linux-$GITHUB_RUN_ID-$PRODUCER_RUN_ATTEMPT-$ENGINE_COMMIT with a positive id, got $PRODUCER_ARTIFACT_NAME with id $PRODUCER_ARTIFACT_ID; do not edit the delivery outputs, see docs/failed-release-recovery.md before a re-run"
  [[ "$RUNTIME_IMAGE" =~ ^[a-z0-9][a-z0-9./:_-]*@sha256:[0-9a-f]{64}$ ]] || fail "expected the runtime image pinned as image@sha256:<64 hex>, got $RUNTIME_IMAGE; pin it by digest in the calling workflow"
  [[ "$GITHUB_SERVER_URL" =~ ^https://[^/?#@[:space:]]+$ ]] || fail "expected the engine served from an https origin, got $GITHUB_SERVER_URL; run the GitHub layer on github.com"
  ENGINE_ORIGIN=$GITHUB_SERVER_URL/$ENGINE_REPOSITORY
  for variable in "${admitted[@]}"; do
    [[ "${!variable}" != *[$'\n\r']* ]] || fail "expected $variable on one line, got a line break; pass the delivery outputs unchanged"
  done
  for variable in "${admitted[@]}"; do
    printf '%s=%s\n' "$variable" "${!variable}" >>"${GITHUB_ENV:?}"
  done
  exit 0
fi
# One message for every way the image can fail to supply the recorded build:
# no file, a link in its place, or other bytes.
not_carried() {
  printf 'canonical-consumer: the runtime image does not carry the Forge CI build that commit %s records. Pin the runtime image of the same release, or set forge-ci-source: build.\n' "${ENGINE_COMMIT:-}" >&2
  exit 1
}
case "$1" in
prepare | admit | receive) [[ "${CANONICAL_PRODUCER_RESULT:-}" == success ]] ;;
image-prepare | image-extract | image-receive) ;;
*) exit 78 ;;
esac
# The admitted workflow states the tool profile as a literal; the helper owns
# the finite set and refuses an unknown name at the first verified probe.
[[ "${TOOL_PROFILE:-}" =~ ^[a-z][a-z-]*$ ]]
export ENGINE_CHECKOUT=${RUNNER_TEMP:?}/forge-ci-approved-engine
if [[ "$1" == prepare || "$1" == image-prepare ]]; then
  [[ ! -e "$ENGINE_CHECKOUT" && ! -L "$ENGINE_CHECKOUT" ]]
  # Retain the authenticated checkout outside the consumer workspace, while
  # leaving the composite action's source in place until that action completes.
  cp -a -- "${GITHUB_WORKSPACE:?}/_forge_ci_bootstrap" "$ENGINE_CHECKOUT"
fi
case "$(uname -m)" in
x86_64) arch=amd64 ;;
aarch64) arch=arm64 ;;
*) exit 78 ;;
esac
if [[ "$1" == image-* ]]; then
  # The image is the one the resolver admitted by digest. Its own CLI is
  # trusted for nothing here: only the checksum of the pinned commit decides.
  [[ "${RUNTIME_IMAGE:-}" =~ ^[a-z0-9][a-z0-9./:_-]*@sha256:[0-9a-f]{64}$ ]]
  [[ "${GITHUB_RUN_ID:-}" =~ ^[1-9][0-9]*$ && "${GITHUB_RUN_ATTEMPT:-}" =~ ^[1-9][0-9]*$ ]]
  delivery=$RUNNER_TEMP/forge-ci-image-$GITHUB_RUN_ID-$GITHUB_RUN_ATTEMPT
  binary=$delivery/forge-ci-linux-$arch
  case "$1" in
  image-prepare)
    [[ ! -e "$delivery" && ! -L "$delivery" ]]
    mkdir -m0700 -- "$delivery"
    exit 0
    ;;
  image-extract)
    [[ -d "$delivery" && ! -L "$delivery" && ! -e "$binary" && ! -L "$binary" ]]
    case "$TOOL_PROFILE" in
    # The job container is the admitted image.
    runtime) cp -P -- /usr/local/bin/forge-ci "$binary" || not_carried ;;
    # A hosted runner: read the file out of the image without running it.
    host | host-toolchain)
      container=$(docker create -- "$RUNTIME_IMAGE" /usr/local/bin/forge-ci)
      copied=0
      docker cp -- "$container:/usr/local/bin/forge-ci" "$binary" || copied=$?
      docker rm -- "$container" >/dev/null
      [[ "$copied" -eq 0 ]] || not_carried
      ;;
    *) exit 78 ;;
    esac
    exit 0
    ;;
  esac
  [[ -f "$binary" && ! -L "$binary" ]] || not_carried
  chmod 0700 -- "$binary"
  if ! /bin/bash -p "$ENGINE_CHECKOUT/scripts/ci/trusted-bootstrap.sh" "$ENGINE_CHECKOUT" \
    "${ENGINE_ORIGIN:?}" "${ENGINE_COMMIT:?}" "$binary" "$TOOL_PROFILE" -- --version >/dev/null; then
    not_carried
  fi
else
  /bin/bash -p "$ENGINE_CHECKOUT/scripts/ci/canonical-cli-delivery.sh" "$1"
  [[ "$1" == receive ]] || exit 0
  # Delivery admitted the file of this host's architecture; the launcher names it.
  binary=$RUNNER_TEMP/forge-ci-canonical-${GITHUB_RUN_ID:?}-${GITHUB_RUN_ATTEMPT:?}/forge-ci-linux-$arch
fi

# The binary has passed its admission, raw hash and bootstrap.
# Each subsequent invocation repeats the existing strict absolute-file verifier.
# Keep the engine/launcher outside consumer checkout, which may replace workspace.
directory=$RUNNER_TEMP/forge-ci-canonical-bin
[[ ! -e "$directory" && ! -L "$directory" ]]
mkdir -m0700 -- "$directory"
printf '#!/bin/bash -p\nexec /bin/bash -p %q %q %q %q %q %q -- "$@"\n' \
  "$ENGINE_CHECKOUT/scripts/ci/trusted-bootstrap.sh" "$ENGINE_CHECKOUT" \
  "${ENGINE_ORIGIN:?}" "${ENGINE_COMMIT:?}" \
  "$binary" \
  "$TOOL_PROFILE" >"$directory/forge-ci"
chmod 0700 -- "$directory/forge-ci"
printf '%s\n' "$directory" >>"${GITHUB_PATH:?}"
printf 'verified=true\n' >>"${GITHUB_OUTPUT:?}"
