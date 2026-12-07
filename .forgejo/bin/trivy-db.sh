#!/usr/bin/env bash
# SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
# SPDX-License-Identifier: CC0-1.0

# Translate trusted workflow inputs to CLI flags. Forward incomplete pairs
# too, so the engine reports an error instead of using public defaults.
trivy_db_args() {
  local -n result=$1
  result=()
  if [[ -n ${TRIVY_VULN_MIRROR:-} || -n ${TRIVY_JAVA_MIRROR:-} ]]; then
    result+=(--trivy-db-repository "${TRIVY_VULN_MIRROR:-}" --trivy-java-db-repository "${TRIVY_JAVA_MIRROR:-}")
  fi
  if [[ -n ${TRIVY_STAGED_CACHE:-} || -n ${TRIVY_STAGED_MAX_AGE:-} ]]; then
    result+=(--trivy-cache-dir "${TRIVY_STAGED_CACHE:-}" --trivy-db-max-age "${TRIVY_STAGED_MAX_AGE:-}")
  fi
}
