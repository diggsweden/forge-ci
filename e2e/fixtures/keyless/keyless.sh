#!/usr/bin/env bash
# SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
# SPDX-License-Identifier: CC0-1.0
set -euo pipefail

# Only the signing command needs the job's OIDC inputs.
export -n SIGSTORE_ID_TOKEN ACTIONS_ID_TOKEN_REQUEST_TOKEN ACTIONS_ID_TOKEN_REQUEST_URL
mkdir -p dist
head=$(git rev-parse HEAD)
printf 'forge-ci keyless probe %s\n' "$head" >dist/probe
issuer=$(<issuer)
(
  if [[ ${GITLAB_CI:-} == true ]]; then
    : "${SIGSTORE_ID_TOKEN:?}"
    export SIGSTORE_ID_TOKEN
  else
    : "${ACTIONS_ID_TOKEN_REQUEST_TOKEN:?}" "${ACTIONS_ID_TOKEN_REQUEST_URL:?}"
    export ACTIONS_ID_TOKEN_REQUEST_TOKEN ACTIONS_ID_TOKEN_REQUEST_URL
  fi
  FORGE_CI_COSIGN_TRANSPARENCY=none forge-ci release sign --method=sigstore --file dist/probe \
    --no-checksums-file --oidc-issuer "$issuer" --fulcio-url "$(<fulcio)" --trusted-root trusted-root.json
)
echo KEYLESS_SIGNED
cosign verify-blob --bundle dist/probe.sigstore.json --certificate-oidc-issuer "$issuer" \
  --certificate-identity "$(<identity)" --trusted-root trusted-root.json \
  --insecure-ignore-tlog --insecure-ignore-sct dist/probe
echo "KEYLESS_VERIFIED:$head"
