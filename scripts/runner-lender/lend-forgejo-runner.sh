#!/usr/bin/env bash
# SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
# SPDX-License-Identifier: CC0-1.0

# Lend this machine to the orchestrating forge for exactly one job.
#
# Installs the pinned forgejo-runner, registers it as an ephemeral runner
# with the labels the waiting job requires, and runs it until that one job
# is done or nobody has claimed it within the TTL. Every lender (a GitHub
# Actions VM, a GitLab CI job, a cloud VM's cloud-init) runs this same script;
# only how the machine came to exist differs.
#
# The runner runs as a dedicated unprivileged user with a clean environment:
# the job it hosts must not see the credentials of whatever started this
# machine, and on Linux rootless Buildah and Podman need an ordinary user with
# subordinate ids, which useradd supplies. Root is needed once, to create that
# user. On macOS the user is created with dscl and needs no subordinate ids:
# a Mac job runs on the host, without containers. On both, the user that
# started the machine keeps its home closed to the lender's user.
#
# Environment:
#   FORGEJO_INSTANCE_URL              https URL of the forge the runner registers with
#   FORGEJO_RUNNER_REGISTRATION_TOKEN the forge's runner registration token
#   RUNNER_LABELS                     comma-separated labels, e.g. gh-vm,arch=amd64;
#                                     the waiting job's CI_RUNNER_LABEL_CONTAINER names the same
#   LEND_TTL_MINUTES                  how long to wait for the job, 2..180
#   RUNNER_NAME                       optional; default lender-<hostname>-<pid>
#
# Usage: sudo --preserve-env=FORGEJO_INSTANCE_URL,FORGEJO_RUNNER_REGISTRATION_TOKEN,RUNNER_LABELS,LEND_TTL_MINUTES \
#          bash scripts/runner-lender/lend-forgejo-runner.sh
# Trusted Linux pod pilot: bash scripts/runner-lender/lend-forgejo-runner.sh --container
# The digest-pinned pod image supplies /usr/local/bin/forgejo-runner. This
# path installs nothing and does not isolate a host job from its own pod.

set -euo pipefail

script_dir=$(CDPATH='' cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
readonly LENDER_USER=lender
case "$(uname -s)" in
Darwin)
  readonly LENDER_OS=darwin
  readonly LENDER_HOME=/Users/lender
  # Homebrew's prefix on Apple Silicon comes first, as in a login shell.
  readonly LENDER_PATH=/opt/homebrew/bin:/opt/homebrew/sbin:/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin
  ;;
*)
  readonly LENDER_OS=linux
  readonly LENDER_HOME=/home/lender
  readonly LENDER_PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin
  ;;
esac
readonly RUNNER_DIR="${LENDER_HOME}/runner"

fail() {
  printf 'lend-forgejo-runner: %s\n' "$1" >&2
  exit 1
}

# Runner 13.2.1 deletes an ephemeral registration after completing a job, not
# when its idle poller is interrupted. It has no unregister command or runner
# RPC. Do not report a successful retirement that needs forge-side authority.
idle_expired() {
  fail "No job claimed runner $1 within $2 minutes; worker stopped, but Forgejo registration retirement is unconfirmed. An authorized forge operator must verify and remove that exact registration."
}

# validate_lend_environment checks every input before anything touches the
# machine. Labels are restricted to the characters a Forgejo label may hold,
# so a caller cannot smuggle a schema (`:docker://…`) or shell syntax into
# the registration.
validate_lend_environment() {
  case "${FORGEJO_INSTANCE_URL:-}" in
  https://*) ;;
  *) fail 'FORGEJO_INSTANCE_URL must be an https:// URL' ;;
  esac
  [[ -n "${FORGEJO_RUNNER_REGISTRATION_TOKEN:-}" ]] || fail 'FORGEJO_RUNNER_REGISTRATION_TOKEN is empty'
  [[ "${RUNNER_LABELS:-}" =~ ^[A-Za-z0-9_.=-]+(,[A-Za-z0-9_.=-]+)*$ ]] || fail 'RUNNER_LABELS must be comma-separated labels of [A-Za-z0-9_.=-]'
  if ! [[ "${LEND_TTL_MINUTES:-}" =~ ^[1-9][0-9]{0,2}$ ]] || ((LEND_TTL_MINUTES < 2 || LEND_TTL_MINUTES > 180)); then
    fail 'LEND_TTL_MINUTES must be 2..180'
  fi
  [[ "${RUNNER_NAME:-x}" =~ ^[A-Za-z0-9_.-]+$ ]] || fail 'RUNNER_NAME must be [A-Za-z0-9_.-]'
}

# host_labels gives every label the host schema: the job's steps run directly
# on this machine, as the lender's user, where user namespaces are available.
host_labels() {
  local label out=""
  local -a labels
  IFS=, read -r -a labels <<<"$1"
  for label in "${labels[@]}"; do
    out+="${out:+,}${label}:host"
  done
  printf '%s' "$out"
}

# ensure_lender_user creates the unprivileged user the runner and its job run
# as. On Linux useradd assigns subordinate uid/gid ranges, which rootless
# containers need.
ensure_lender_user() {
  if id -u "$LENDER_USER" >/dev/null 2>&1 || [[ -e "$LENDER_HOME" || -L "$LENDER_HOME" ]]; then
    fail 'refusing existing lender account or home; start with a fresh disposable VM'
  fi
  case "$LENDER_OS" in
  darwin) create_darwin_user ;;
  *) useradd --create-home --home-dir "$LENDER_HOME" --shell /bin/bash "$LENDER_USER" ;;
  esac
  if [[ "$LENDER_OS" == linux ]]; then
    grep -q "^${LENDER_USER}:" /etc/subuid || fail "no subordinate uid range for ${LENDER_USER}; rootless containers need one"
  fi
  local group
  group=$(id -gn "$LENDER_USER")
  install -d -m 0700 -o "$LENDER_USER" -g "$group" "$LENDER_HOME" "$RUNNER_DIR" "${LENDER_HOME}/.runtime"
}

# create_darwin_user adds a hidden standard user in the staff group, with the
# first free uid from 600, which is above the ones macOS hands out to people.
# The password '*' matches no password, so the user cannot log in; root
# reaches it with sudo.
create_darwin_user() {
  local uid=600 used_uids
  used_uids=$(dscl . -list /Users UniqueID | awk '{print $2}')
  while grep -qx "$uid" <<<"$used_uids"; do
    uid=$((uid + 1))
  done
  dscl . -create "/Users/${LENDER_USER}"
  dscl . -create "/Users/${LENDER_USER}" UniqueID "$uid"
  dscl . -create "/Users/${LENDER_USER}" PrimaryGroupID 20
  dscl . -create "/Users/${LENDER_USER}" UserShell /bin/bash
  dscl . -create "/Users/${LENDER_USER}" NFSHomeDirectory "$LENDER_HOME"
  dscl . -create "/Users/${LENDER_USER}" Password '*'
  dscl . -create "/Users/${LENDER_USER}" IsHidden 1
}

# close_starter_home keeps the home of the user that started this machine,
# which holds the lender's own job and its credentials, out of the lent job's
# reach: macOS and some Linux images leave homes readable by others.
close_starter_home() {
  local starter=${SUDO_USER:-} home
  [[ -n "$starter" && "$starter" != root && "$starter" != "$LENDER_USER" ]] || return 0
  case "$LENDER_OS" in
  darwin) home=$(dscl . -read "/Users/${starter}" NFSHomeDirectory | awk '{print $2}') ;;
  *) home=$(getent passwd "$starter" | cut -d: -f6) ;;
  esac
  [[ -d "$home" ]] || return 0
  chmod go-rwx "$home"
  if as_lender test -r "$home"; then
    fail "the lender's user can still read ${home}"
  fi
}

# as_lender runs a command as the lender user with a clean environment. Only
# PATH, HOME, USER and the runtime directory survive; the credentials of the
# process that started this machine do not. exec_as_lender replaces the
# calling shell with it, so a signal to that shell's pid reaches the runner.
as_lender() {
  sudo -u "$LENDER_USER" env -i \
    PATH="$LENDER_PATH" \
    HOME="$LENDER_HOME" \
    USER="$LENDER_USER" \
    LOGNAME="$LENDER_USER" \
    XDG_RUNTIME_DIR="${LENDER_HOME}/.runtime" \
    "$@"
}

exec_as_lender() {
  exec sudo -u "$LENDER_USER" env -i \
    PATH="$LENDER_PATH" \
    HOME="$LENDER_HOME" \
    USER="$LENDER_USER" \
    LOGNAME="$LENDER_USER" \
    XDG_RUNTIME_DIR="${LENDER_HOME}/.runtime" \
    "$@"
}

runner_config() {
  local workroot=$1
  cat <<EOF
log:
  level: info
  job_level: info
runner:
  file: .runner
  capacity: 1
  envs: {}
  timeout: 2h
  fetch_timeout: 30s
  fetch_interval: 2s
  labels: []
host:
  workdir_parent: ${workroot}/work
EOF
}

write_vm_runner_config() {
  local workroot=$1
  # Open the destination only after dropping privileges.
  # shellcheck disable=SC2016 # $1 belongs to the unprivileged shell.
  runner_config "$workroot" | as_lender sh -c 'umask 077; cat > "$1"' sh "$workroot/config.yml"
}

main() {
  case "$#:${1:-}" in
  1:--container)
    main_container
    return
    ;;
  0:) ;;
  *) fail 'expected no arguments (VM) or --container' ;;
  esac
  validate_lend_environment
  [[ $(id -u) -eq 0 ]] || fail 'run as root: the lender user is created once, the runner then runs as that user'

  # shellcheck source=../bootstrap/install-forgejo-runner.sh
  source "${script_dir}/../bootstrap/install-forgejo-runner.sh"
  CI_TEMP_DIR=/usr/local install_forgejo_runner
  local runner_bin
  runner_bin=$(command -v forgejo-runner)

  ensure_lender_user
  close_starter_home

  local name labels
  name=${RUNNER_NAME:-lender-$(hostname -s)-$$}
  labels=$(host_labels "$RUNNER_LABELS")

  write_vm_runner_config "$RUNNER_DIR"

  # The registration token is a command-line argument of this one short
  # process, which ends before the job can run; the job sees only the
  # per-runner token in .runner, valid for that runner alone.
  (cd "$RUNNER_DIR" && as_lender "$runner_bin" register --no-interactive --ephemeral \
    --config "${RUNNER_DIR}/config.yml" \
    --instance "$FORGEJO_INSTANCE_URL" \
    --token "$FORGEJO_RUNNER_REGISTRATION_TOKEN" \
    --name "$name" \
    --labels "$labels") || fail 'registration refused'

  printf 'Lending %s to %s as runner %s with labels %s for up to %s minutes\n' \
    "$(hostname -s)" "$FORGEJO_INSTANCE_URL" "$name" "$RUNNER_LABELS" "$LEND_TTL_MINUTES"

  run_vm_one_job "$runner_bin" "$name" "$RUNNER_DIR"
}

# The root supervisor opens and reads the log. Only the output descriptor,
# not a path the lent user can replace, crosses the privilege boundary.
run_vm_one_job() (
  local runner_bin=$1 name=$2 workdir=$3 log_dir runner_log
  umask 077
  log_dir=$(mktemp -d /tmp/forgejo-lend-log.XXXXXXXX)
  runner_log=$log_dir/one-job.log
  trap 'rm -f -- "$runner_log"; rmdir -- "$log_dir"' EXIT
  (cd "$workdir" && exec_as_lender "$runner_bin" one-job --wait --config "${workdir}/config.yml") >"$runner_log" 2>&1 &
  await_one_job "$!" "$name" "$runner_log"
)

main_container() {
  [[ $(uname -s) == Linux && $(id -u) -ne 0 ]] || fail '--container requires non-root Linux'
  validate_lend_environment
  local runner_bin=/usr/local/bin/forgejo-runner
  [[ -f "$runner_bin" && -x "$runner_bin" && ! -w "$runner_bin" && ! -L "$runner_bin" ]] ||
    fail '--container requires an immutable preinstalled /usr/local/bin/forgejo-runner'
  run_container_loan "$runner_bin"
}

run_container_loan() (
  local runner_bin=$1 name labels token
  # Fixed parent and fresh, private state. Never reuse a previous loan's HOME.
  umask 077
  local workroot
  workroot=$(mktemp -d /tmp/forgejo-loan.XXXXXXXX)
  name=${RUNNER_NAME:-lender-$(hostname -s)-$$}
  labels=$(host_labels "$RUNNER_LABELS")
  token=$FORGEJO_RUNNER_REGISTRATION_TOKEN
  unset FORGEJO_RUNNER_REGISTRATION_TOKEN
  cd -- "$workroot"
  runner_config "$workroot" >"$workroot/config.yml"
  env -i PATH=/usr/local/bin:/usr/bin:/bin HOME="$workroot" "$runner_bin" register --no-interactive --ephemeral \
    --config config.yml --instance "$FORGEJO_INSTANCE_URL" --token "$token" --name "$name" --labels "$labels" ||
    fail 'registration refused'
  unset token
  printf 'Lending container as runner %s with labels %s for up to %s minutes\n' "$name" "$RUNNER_LABELS" "$LEND_TTL_MINUTES"
  local runner_log
  runner_log=$(mktemp "${workroot}/one-job.XXXXXXXX")
  env -i PATH=/usr/local/bin:/usr/bin:/bin HOME="$workroot" "$runner_bin" one-job --wait --config config.yml >"$runner_log" 2>&1 &
  local runner_pid=$!
  trap 'kill -TERM "$runner_pid" 2>/dev/null || true; exit 130' INT TERM
  await_one_job "$runner_pid" "$name" "$runner_log"
)

# The pinned runner logs this when its single-task poller receives a task,
# before executing it. Work directories can disappear before a poll sees them.
runner_claimed_task() {
  grep -Fq 'single task poller successfully fetched one task from ' "$1"
}

# The TTL bounds the wait for a job, not the job itself. The pod or VM owner
# independently bounds teardown; an idle timeout does not imply deregistration.
await_one_job() {
  local runner_pid=$1 name=$2 runner_log=$3 status=0
  local waited=0
  while kill -0 "$runner_pid" 2>/dev/null && ((waited < LEND_TTL_MINUTES * 60)); do
    if runner_claimed_task "$runner_log"; then
      break
    fi
    sleep 5
    waited=$((waited + 5))
  done
  if kill -0 "$runner_pid" 2>/dev/null && ((waited >= LEND_TTL_MINUTES * 60)) && ! runner_claimed_task "$runner_log"; then
    # INT stops polling; it does not deregister an unused ephemeral runner.
    # The second signal bounds a worker that will not stop.
    kill -INT "$runner_pid" 2>/dev/null || true
    sleep 30
    kill -KILL "$runner_pid" 2>/dev/null || true
    wait "$runner_pid" 2>/dev/null || true
    cat -- "$runner_log"
    rm -f -- "$runner_log"
    idle_expired "$name" "$LEND_TTL_MINUTES"
  fi
  wait "$runner_pid" || status=$?
  local claimed=false
  if runner_claimed_task "$runner_log"; then claimed=true; fi
  cat -- "$runner_log"
  rm -f -- "$runner_log"
  ((status == 0)) || fail "runner exited with status ${status}"
  [[ "$claimed" == true ]] || fail "Runner $name exited without evidence it claimed a job; Forgejo registration retirement is unconfirmed. Verify the exact registration on the forge."
  printf 'Runner %s claimed a job and exited; verify its result and registration retirement on Forgejo.\n' "$name"
}

if [[ "${BASH_SOURCE[0]}" == "$0" ]]; then
  main "$@"
fi
