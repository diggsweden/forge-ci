#!/bin/bash
# SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
# SPDX-License-Identifier: CC0-1.0

# Receiver glue only. Source must be a fresh administrator-pinned engine checkout.
#
# gate                      the one admission of the context, before anything
#                           else of the action: the engine identity and the
#                           runtime image digest; it exports the admitted
#                           values to the job
# image-prepare, image-extract, image-receive
#                           the CLI the pinned runtime image carries: a runtime
#                           image holds the build its engine commit records, so
#                           nothing is compiled and nothing is downloaded but
#                           the image the administrator already pinned
#
# The launcher runs only bytes that match the checksum the pinned engine commit
# records, checked again at every invocation.
set -euo pipefail
export PATH=/usr/bin:/bin
[[ $# == 1 ]]
if [[ "$1" == gate ]]; then
  fail() {
    printf 'ERROR: %s\n' "$1" >&2
    exit 1
  }
  admitted=(ENGINE_REPOSITORY ENGINE_COMMIT ENGINE_ORIGIN RUNTIME_IMAGE)
  for variable in GITHUB_RUN_ID GITHUB_RUN_ATTEMPT GITHUB_SERVER_URL "${admitted[@]}"; do
    [[ -v "$variable" ]] || printf -v "$variable" '%s' ''
  done
  [[ "$GITHUB_RUN_ID" =~ ^[1-9][0-9]*$ && "$GITHUB_RUN_ATTEMPT" =~ ^[1-9][0-9]{0,8}$ ]] || fail "expected GITHUB_RUN_ID and GITHUB_RUN_ATTEMPT to be positive integers, got $GITHUB_RUN_ID and $GITHUB_RUN_ATTEMPT; run this job on GitHub Actions"
  [[ "$ENGINE_REPOSITORY" =~ ^[A-Za-z0-9_-][A-Za-z0-9_.-]*/[A-Za-z0-9_-][A-Za-z0-9_.-]*$ && "$ENGINE_COMMIT" =~ ^[0-9a-f]{40}$ ]] || fail "expected the engine as owner/name at a 40-hex commit, got $ENGINE_REPOSITORY at $ENGINE_COMMIT; pass the resolver's outputs unchanged"
  [[ "$RUNTIME_IMAGE" =~ ^[a-z0-9][a-z0-9./:_-]*@sha256:[0-9a-f]{64}$ ]] || fail "expected the runtime image pinned as image@sha256:<64 hex>, got $RUNTIME_IMAGE; pin it by digest in the calling workflow"
  [[ "$GITHUB_SERVER_URL" =~ ^https://[^/?#@[:space:]]+$ ]] || fail "expected the engine served from an https origin, got $GITHUB_SERVER_URL; run the GitHub layer on github.com"
  ENGINE_ORIGIN=$GITHUB_SERVER_URL/$ENGINE_REPOSITORY
  for variable in "${admitted[@]}"; do
    [[ "${!variable}" != *[$'\n\r']* ]] || fail "expected $variable on one line, got a line break; pass the resolver outputs unchanged"
  done
  for variable in "${admitted[@]}"; do
    printf '%s=%s\n' "$variable" "${!variable}" >>"${GITHUB_ENV:?}"
  done
  exit 0
fi
# One message for every way the image can fail to supply the recorded build:
# no file, a link in its place, or other bytes.
not_carried() {
  printf 'canonical-consumer: the runtime image does not carry the Forge CI build that commit %s records. Pin the runtime image of the same release.\n' "${ENGINE_COMMIT:-}" >&2
  exit 1
}
case "$1" in
image-prepare | image-extract | image-receive) ;;
*) exit 78 ;;
esac
# The admitted workflow states the tool profile as a literal; the helper owns
# the finite set and refuses an unknown name at the first verified probe.
[[ "${TOOL_PROFILE:-}" =~ ^[a-z][a-z-]*$ ]]
export ENGINE_CHECKOUT=${RUNNER_TEMP:?}/forge-ci-approved-engine
if [[ "$1" == image-prepare ]]; then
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
