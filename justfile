#!/usr/bin/env just --justfile

# SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
#
# SPDX-License-Identifier: CC0-1.0

# Dev-loop automation for forge-ci.
#
# Lint/security orchestration is delegated to nanolinter (pinned in
# .mise.toml, plan in nanolinter.toml). `just lint` runs the verify plan;
# every per-check recipe (`lint-yaml`, `lint-go-vet`, …) is a thin
# `*args`-forwarding wrapper around `nanolinter lint <check>`.
#
# Quick start:
#   mise trust               # allow this checkout's pinned toolchain
#   just install-dev-tools   # install nanolinter + every check tool
#   just verify-fix          # apply safe fixes, then lint and test
#   just verify              # local lint + tagged compile/integration tests
# Builds/tests write caches and may fetch modules; integration may run containers
# and download images. For inspection only, use just --show RECIPE.

# Run every recipe line under bash with pipefail; just's default `sh -cu` has none.
set shell := ["bash", "-euo", "pipefail", "-c"]
set positional-arguments
set lazy

# golangci-lint caches absolute diagnostic paths. Sharing its result cache
# between linked worktrees can replay another checkout's findings.
export GOLANGCI_LINT_CACHE := env_var_or_default("GOLANGCI_LINT_CACHE", justfile_directory() / ".golangci-lint-cache")

# Build paths and binary identity
bin := "./bin"
dist := "./dist"
executable := "forge-ci"
tool_args_help := 'Extra arguments forwarded to nanolinter; use its --help for options'
# mise installs nanolinter's Linux release only; elsewhere it is built from source.
nanolinter_hint := 'Install: just install-dev-tools; on macOS/BSD build it from source as docs/DEVELOPMENT.md describes'

# Dynamic build metadata. Mirrors .goreleaser.yml's ldflags so local builds
# report the same `--version` shape as released binaries. Backtick failures
# fall through to the sentinel values cmd/forge-ci/main.go defaults to.
version := `git describe --tags --dirty --always --abbrev=12 2>/dev/null || echo dev`
commit := `git rev-parse HEAD 2>/dev/null || echo none`
build_date := `date -u +'%Y-%m-%dT%H:%M:%SZ'`

# Color codes used by default, _require-tool and clean-build messages.
CYAN := "\\033[1;36m"
GREEN := "\\033[0;32m"
RED := "\\033[1;31m"
NC := "\\033[0m"

# ==================================================================================== #
# DEFAULT - Show available recipes
# ==================================================================================== #

[private]
default:
    @printf ' {{ CYAN }}Forge CI recipes{{ NC }}\n\n Quick start: {{ GREEN }}mise trust · just install-dev-tools · just verify{{ NC }}\n Apply fixes: just verify-fix\n Argument help: just --usage <recipe>\n ▪ main job of its group\n\n'
    @"{{ just_executable() }}" --justfile "{{ justfile() }}" --list --unsorted --list-heading ''

[arg('recipe', help='Recipe name; omit to list recipes. Prints help without running the selected job.')]
[doc('Show recipe argument help')]
[group('help')]
help recipe="":
    #!/usr/bin/env bash
    if [[ -n "$1" ]]; then
        {{ quote(just_executable()) }} --justfile {{ quote(justfile()) }} --usage="$1"
    else
        {{ quote(just_executable()) }} --justfile {{ quote(justfile()) }} --list --unsorted
    fi

# ==================================================================================== #
# SETUP - Toolchain
# ==================================================================================== #

# ▪ Install the pinned development tools; network
[group('setup')]
install-dev-tools: (_job "install-dev-tools" "tools=.mise.toml; scope=user installation; network=allowed")
    @mise install go aqua:astral-sh/uv
    @mise exec --no-deps go aqua:astral-sh/uv -- mise install

# Lists the checks in nanolinter's verify plan, the tool each one needs,
# and whether that tool is installed.
[doc('Show the lint plan and its tools')]
[group('setup')]
doctor: (_require-tool "nanolinter" nanolinter_hint)
    @nanolinter doctor

# ==================================================================================== #
# DEVELOPMENT - Composite gates
# ==================================================================================== #

# Local nanolinter lint plus tagged compilation and integration (including unit
# tests). CI separately adds workflow-contract validation, smoke/fuzz jobs and
# companion strict compatibility; release CI also requires strict integration.
[doc('▪ Local gate; container, network')]
[group('development')]
verify: (_job "verify" "mode=non-fixing; checks=lint + tagged compile-checks + unit/integration; integration may use containers and network") lint test

# Fix files, then run local checks; container, network
[doc('Fix, then verify; container, network')]
[group('development')]
verify-fix: (_job "verify-fix" "mode=apply fixes, then check; checks=lint + tagged compile-checks + unit/integration; integration may use containers and network") lint-fix (lint "--allow-dirty") test

# ==================================================================================== #
# TEST - Go test suites
# ==================================================================================== #
#
# The tier map. docs/testing.md defines the layers themselves; this says which
# recipe covers which of them, and where they overlap.
#
#   test-unit          every untagged package; Bash, jq and Git for local fixtures
#                      (including git init), no real gpg or container required
#   test-integration   the same packages with -tags=integration, so it is
#                      test-unit PLUS the tagged files, never a disjoint set
#   test-smoke         -tags=smoke over ./cmd/... alone: the built CLI driven
#                      as a black box
#   test-fuzz          the committed fuzz seed corpora, replayed as ordinary
#                      tests
#   test-forgejo       the two packages of the Forgejo layer, which test-unit
#                      and test-integration already include: the narrow loop
#                      after an edit under .forgejo/
#   test-tags-compile  no tests at all -- it vets each tag, so a tier behind
#                      one cannot stop compiling unnoticed
#
# `test` runs test-tags-compile, then
# test-integration, which covers the unit tier on its way, which is why `test`
# does not also depend on test-unit. The pull-request workflow adds test-smoke
# and test-fuzz in a second job. The live tier has its own section below.
#
# The leaf tiers forward their arguments to `go test`, so -v, -run, -count and
# -failfast are arguments rather than recipes of their own:
#
#   just test-unit -v
#   just test-integration -run TestReleaseImages -failfast
#   just test-pkg ./internal/cliio -v
#
# Two recipes stay fixed. `test` takes none because just flattens a variadic
# handed to a dependency into a single string, so an umbrella that forwarded
# would pass `-run X` on as one argument; type the leaf instead.
# test-integration-strict takes none because its signature is already the
# longest here, and three more columns would cost every description on
# `just --list` three of its own.

# The integration-tag invocation also includes every untagged unit test, so
# running test-unit first would execute the unit tier twice. Optional evidence
# may skip in the local profile; test-integration reports the shortfall.
[doc('▪ Test integration; container, network')]
[group('test')]
test: (_job "test" "steps=tagged compile-checks + unit/integration; containers/network=when required") test-tags-compile test-integration

# The everyday tier and the first thing to run after an edit: no //go:build
# integration tag. Needs Bash, jq and Git for local fixtures, not real gpg or
# a container engine. Compilation may populate Go caches/download modules.
[arg('args', help='Arguments passed literally to go test, for example -v or -run TestName')]
[doc('Run unit tests')]
[group('test')]
test-unit *args: (_job "test-unit" "suite=untagged unit + local fixtures; execution=native; race=enabled")
    @go test -shuffle=on -count=1 -race -buildvcs=false "$@" ./...

# The tier to reach for once a change touches gpg, git, a container or an
# external tool. Requires real gpg and git on PATH.
#
# A tool this tier needs and cannot find (buildah, trivy, ssh-keygen) skips the
# tests that needed it. `go test` prints that skip inside output it then throws
# away for a passing package, so the tier's "ok" said nothing about how much it
# covered. The run therefore writes what it could not prove to a file and this
# recipe prints it afterwards; use test-integration-strict to refuse the skips
# outright.
[arg('args', help='Arguments passed literally to integration-tagged go test, for example -v or -run TestReleaseImages')]
[doc('Test (skips shown); container, network')]
[group('test')]
test-integration *args: (_job "test-integration" "suites=unit + integration; execution=native plus tool/container fixtures; network=allowed") (_require-tool "gpg" "Install GnuPG 2 with your package manager; on macOS: sudo port install gnupg2")
    @printf 'Integration profile: %s (default reports missing evidence; strict rejects it)\n' "${FORGE_CI_TEST_PROFILE:-default}" >&2
    @"{{ just_executable() }}" --justfile "{{ justfile() }}" _go-test-not-proven 'Run `just test-integration-strict` to make these an error.' \
        -shuffle=on -tags=integration -count=1 -race -buildvcs=false "$@" ./...

# The gate shape of the tier above: a missing tool is an error rather than a
# tallied skip, because a gate that may skip its evidence is not a gate. The
# release workflow currently waives it; run it locally when a tallied "not proven"
# line has to become a failure, or before cutting a release.
[doc('Test without skips; container, network')]
[group('test')]
test-integration-strict: (_job "test-integration-strict" "suites=unit + integration; execution=native plus tool/container fixtures; profile=strict; missing evidence=error; network=allowed") (_require-tool "gpg" "Install GnuPG 2 with your package manager; on macOS: sudo port install gnupg2")
    @FORGE_CI_TEST_PROFILE=strict go test -shuffle=on -tags=integration -count=1 -race -buildvcs=false ./...

# Builds the forge-ci binary and exercises it as a black box. Reach for it
# after changing a command, a flag, an exit code or the output a user reads.
[arg('args', help='Arguments passed literally to smoke-tagged go test, for example -v or -run TestName')]
[doc('Run the CLI smoke tier')]
[group('test')]
test-smoke *args: (_job "test-smoke" "suite=CLI black-box smoke; execution=native; scope=cmd packages")
    @go test -shuffle=on -tags=smoke -count=1 -buildvcs=false "$@" ./cmd/...

# Assert every root-module build-tagged tier still compiles.
#
# go build and go vet skip tagged files, so a tier behind //go:build can stop
# compiling while every default check stays green. Both did: the integration tier
# had not built for weeks after the credential type changed under it, and the smoke
# tier named a subcommand that had been removed. Nothing said so, because nothing
# compiled them.
#
# Vet rather than test: this answers "does it still build", in seconds, without a
# forge or a gpg keyring. The tiers themselves stay separate because they need
# those things. On a non-Linux host the Linux reference build is vetted too, so
# Linux-only test files still compile there; nothing cross-built is executed.
[doc('Compile the root module’s build-tagged tiers')]
[group('test')]
test-tags-compile: (_job "test-tags-compile" "operation=vet; tags=integration,smoke,swapfixture; targets=host + Linux reference; execution=compile-only")
    @for tag in integration smoke swapfixture; do \
        printf 'vet -tags %s\n' "$tag"; \
        go vet -tags "$tag" ./... || exit 1; \
    done
    @if [[ "$(go env GOOS)" != linux ]]; then \
        for tag in "" integration smoke; do \
            printf 'vet GOOS=linux -tags %s\n' "${tag:-(none)}"; \
            GOOS=linux go vet -tags "$tag" ./... || exit 1; \
        done; \
    fi

# CI-safe: replays the committed seed corpora only. This is the regression
# half of fuzzing, so by design it finds nothing new -- it keeps past
# crashers fixed.
[arg('args', help='Extra go test arguments for committed-seed replay, for example -v')]
[doc('Replay committed fuzz seed corpora')]
[group('test')]
test-fuzz *args: (_job "test-fuzz" "suite=committed fuzz seeds; execution=native")
    @go test -run=Fuzz "$@" ./...

# Actively fuzzes every discovered fuzz test for `time` each. The opposite of
# test-fuzz: a run is nondeterministic and a crasher is a find, so commit the
# input it leaves under testdata/fuzz -- that IS the regression test.
[arg('time', help='Go fuzz duration per target, for example 14s; use a bounded duration')]
[doc('Fuzz every target with new inputs')]
[group('test')]
test-fuzz-all time="14s": (_job "test-fuzz-all" ("suite=generated fuzz campaign; execution=native; time=" + time + " per target"))
    #!/usr/bin/env bash
    set -euo pipefail
    FUZZTIME="$1"
    # Assigned first so a package that does not list or compile fails the run.
    packages=$(go list ./...)
    while IFS= read -r pkg; do
        targets=$(go test -list '^Fuzz' "$pkg")
        while IFS= read -r testname; do
            [[ "$testname" == Fuzz* ]] || continue
            go test "$pkg" -run=^$ -fuzz="^${testname}$" -fuzztime="$FUZZTIME"
        done <<<"$targets"
    done <<<"$packages"

# The guards over .forgejo/ (test/forgejoguard) and the layer's own shell
# (test/forgejobehavior), run against fakes and, in its engine tier, against the
# CLI built from this tree by scripts/ci/engine-binary.sh. Needs Bash, Git and
# the Go toolchain; no forge, registry or container. Reach for it after editing
# a workflow or action under .forgejo/, or a verb one of them calls.
[arg('args', help='Arguments passed literally to go test, for example -v or -run TestName')]
[doc('Test the Forgejo layer')]
[group('test')]
test-forgejo *args: (_job "test-forgejo" "suite=Forgejo layer guards + fake-backed behavior; execution=native; race=enabled")
    @"{{ just_executable() }}" --justfile "{{ justfile() }}" _go-test-not-proven '' \
        -count=1 -race -buildvcs=false "$@" ./test/forgejoguard ./test/forgejobehavior

# One package, once the failure is located:
#
#   just test-pkg ./internal/cliio
[arg('pkg', help='Go package path, for example ./internal/cliio')]
[arg('args', help='Extra go test arguments, for example -v or -failfast')]
[doc('Run tests for one package')]
[group('test')]
test-pkg pkg *args:
    @"{{ just_executable() }}" --justfile "{{ justfile() }}" _job "test-pkg" "suite=untagged tests; execution=native; package=$1; race=enabled"
    @go test -count=1 -race -buildvcs=false "$1" "${@:2}"

# One test, or a family of them, by name across every package:
#
#   just test-run TestClassify
#
# test-pkg's flags with a name filter instead of a package, so the two
# selectors run the same tests the same way. No -v and no -shuffle=on: both
# shape a sweep, and neither belongs to a run the caller has already narrowed
# to what it wants to read. Pass -v when you do want the log.
[arg('args', help='Extra go test arguments, for example -v or -failfast')]
[arg('filter', help='Go test-name regular expression, for example ^TestClassify')]
[doc('Run tests matching a name filter')]
[group('test')]
test-run filter *args:
    @"{{ just_executable() }}" --justfile "{{ justfile() }}" _job "test-run" "suite=untagged tests; execution=native; filter=$1; race=enabled"
    @go test -count=1 -race -buildvcs=false -run "$1" "${@:2}" ./...

# Merged unit + integration profile in bin/coverage.out plus bin/coverage.html.
# A report for reading, not a gate: nothing here fails on a number. Reuse the
# integration recipe so missing evidence is reported even when tests fail.
[doc('Coverage (skips shown); container, network')]
[group('test')]
test-coverage: (_job "test-coverage" ("suites=unit + integration; outputs=" + bin + "/coverage.out + " + bin + "/coverage.html; containers/network=when required"))
    #!/usr/bin/env bash
    set -euo pipefail
    rm -f {{ bin }}/coverage.out {{ bin }}/coverage.html
    mkdir -p {{ bin }}
    "{{ just_executable() }}" --justfile "{{ justfile() }}" test-integration -coverprofile={{ bin }}/coverage.out
    go tool cover -html={{ bin }}/coverage.out -o={{ bin }}/coverage.html
    printf 'Coverage written to %s and %s\n' "{{ bin }}/coverage.out" "{{ bin }}/coverage.html"

# ==================================================================================== #
# LINT - nanolinter verify plan
# ==================================================================================== #
#
# `just lint` checks the justfile format and runs the configured plan
# (nanolinter.toml). The per-check recipes forward *args so flags like
# `--disable-check`, `--lang go`, `--offline`, or `--fix` reach nanolinter
# directly:
#
#   just lint --offline                 # skip network-dependent checks
#   just lint --disable-check links     # one-off skip
#   just lint-markdown --fix            # fix markdown via nanolinter

# The justfile format check, then the full nanolinter verify plan.
[arg('args', help=tool_args_help)]
[doc('▪ Run the full lint suite; network')]
[group('lint')]
lint *args: (_require-tool "nanolinter" nanolinter_hint) _lint-release-platforms
    @"{{ just_executable() }}" --justfile "{{ justfile() }}" --fmt --check
    @go mod tidy -diff
    @nanolinter verify "$@"

# The Go umbrella: vet, staticcheck, vulncheck, golangci, wsl and format.
[arg('args', help=tool_args_help)]
[doc('Run the Go lint suite')]
[group('lint')]
lint-go *args: _lint-release-platforms
    @nanolinter lint go "$@"

# Individual Go checks (each is also part of the umbrella above).

# Run go vet
[arg('args', help=tool_args_help)]
[group('lint')]
lint-go-vet *args:
    @nanolinter lint go-vet "$@"

# Run staticcheck
[arg('args', help=tool_args_help)]
[group('lint')]
lint-go-staticcheck *args:
    @nanolinter lint go-staticcheck "$@"

# Run golangci-lint
[arg('args', help=tool_args_help)]
[group('lint')]
lint-go-golangci *args: _lint-release-platforms
    @nanolinter lint go-golangci "$@"

# Build-tagged files for either released OS must not disappear from depguard.
# Cross-lint the other OS; this is analysis, not guest execution.
[private]
_lint-release-platforms:
    #!/usr/bin/env bash
    set -euo pipefail
    "{{ just_executable() }}" --justfile "{{ justfile() }}" _require-tool golangci-lint "Install: just install-dev-tools"
    host=$(go env GOOS)
    for goos in linux darwin; do
        [[ "$goos" == "$host" ]] || GOOS="$goos" nanolinter lint go-golangci
    done

# Functions no released OS build of the tree reaches, with tests and every
# build tag included. Cross-analysis does not execute foreign binaries.
# Not a nanolinter check: the pinned deadcode, built with the pinned Go.
[doc('Find unreachable Go functions')]
[group('lint')]
lint-go-deadcode: (_require-tool "deadcode" "Install: just install-dev-tools")
    #!/usr/bin/env bash
    set -euo pipefail
    found=""
    for goos in linux darwin; do
        report=$(GOOS="$goos" deadcode -test -tags integration,smoke ./...)
        [[ -z "$report" ]] || found+="${goos}:"$'\n'"${report}"$'\n'
    done
    if [[ -n "${found}" ]]; then
        printf '%s\n' "${found}" >&2
        printf 'Unreachable functions: delete them, or reach them from a test that means it.\n' >&2
        exit 1
    fi

# Check Go whitespace
[arg('args', help=tool_args_help)]
[group('lint')]
lint-go-wsl *args:
    @nanolinter lint go-wsl "$@"

# Check Go formatting
[arg('args', help=tool_args_help)]
[group('lint')]
lint-go-format *args:
    @nanolinter lint go-format "$@"

# Repo-hygiene and cross-language checks.

# Check CI workflows
[arg('args', help=tool_args_help)]
[group('lint')]
lint-actions *args:
    @nanolinter lint actions "$@"

# Check commit messages
[arg('args', help=tool_args_help)]
[group('lint')]
lint-commits *args:
    @nanolinter lint commits "$@"

# Check container definitions
[arg('args', help=tool_args_help)]
[group('lint')]
lint-container *args:
    @nanolinter lint container "$@"

# Check REUSE compliance
[arg('args', help=tool_args_help)]
[group('lint')]
lint-license *args:
    @nanolinter lint license "$@"

# Check links; network
[arg('args', help=tool_args_help)]
[group('lint')]
lint-links *args:
    @nanolinter lint links "$@"

# Check Markdown files
[arg('args', help=tool_args_help)]
[group('lint')]
lint-markdown *args:
    @nanolinter lint markdown "$@"

# Check shell scripts
[arg('args', help=tool_args_help)]
[group('lint')]
lint-shell *args:
    @nanolinter lint shell "$@"

# Check shell formatting
[arg('args', help=tool_args_help)]
[group('lint')]
lint-shell-format *args:
    @nanolinter lint shell-format "$@"

# Check TOML files
[arg('args', help=tool_args_help)]
[group('lint')]
lint-toml *args:
    @nanolinter lint toml "$@"

# Check spelling
[arg('args', help=tool_args_help)]
[group('lint')]
lint-typos *args:
    @nanolinter lint typos "$@"

# Check the working tree is committed
[arg('args', help=tool_args_help)]
[group('lint')]
lint-version-control *args:
    @nanolinter lint version-control "$@"

# Reusable-workflow contract check — guards against expression-shaped
# workflow_call defaults that GHA rejects at dispatch time. Not a
# nanolinter check; lives in the binary itself.
[doc('Check workflow_call input defaults')]
[group('lint')]
lint-workflow-contracts:
    @go run ./cmd/forge-ci validate workflow-defaults

# Check XML files
[arg('args', help=tool_args_help)]
[group('lint')]
lint-xml *args:
    @nanolinter lint xml "$@"

# Check YAML files
[arg('args', help=tool_args_help)]
[group('lint')]
lint-yaml *args:
    @nanolinter lint yaml "$@"

# ==================================================================================== #
# LINT-FIX - Auto-fix linting violations
# ==================================================================================== #

# Justfile formatting plus every fix-capable check in the nanolinter plan.
[arg('args', help=tool_args_help)]
[doc('▪ Format Just; apply nanolinter fixes')]
[group('lint-fix')]
lint-fix *args: (_require-tool "nanolinter" nanolinter_hint)
    @"{{ just_executable() }}" --justfile "{{ justfile() }}" --fmt
    @nanolinter fix "$@"

# ==================================================================================== #
# SECURITY - Scans
# ==================================================================================== #

# ▪ Run all security scans; credentials
[group('security')]
security: security-secrets security-sast security-govulncheck security-osv security-trivy-fs security-scorecard

# Scan for committed secrets
[arg('args', help=tool_args_help)]
[group('security')]
security-secrets *args:
    @nanolinter lint secrets "$@"

# Opengrep with the registry's default rules.
[arg('args', help=tool_args_help)]
[doc('Scan source code (SAST); network')]
[group('security')]
security-sast *args:
    @nanolinter lint sast "$@"

# Scan Go vulnerabilities; network
[arg('args', help=tool_args_help)]
[group('security')]
security-govulncheck *args:
    @nanolinter lint go-vulncheck "$@"

# Scan dependencies (OSV); network
[arg('args', help=tool_args_help)]
[group('security')]
security-osv *args:
    @nanolinter lint osv "$@"

# Scan files with Trivy; network
[arg('args', help=tool_args_help)]
[group('security')]
security-trivy-fs *args:
    @nanolinter lint trivy-fs "$@"

# Run OpenSSF Scorecard; credentials
[arg('args', help=tool_args_help)]
[group('security')]
security-scorecard *args:
    @nanolinter security scorecard "$@"

# ==================================================================================== #
# BUILD - Local compilation
# ==================================================================================== #
#
# These recipes are for fast iteration outside the release path. The
# release binary is produced by .goreleaser.yml (see `just release-snapshot`
# to validate that config locally). LDFLAGS here mirror goreleaser's
# so `forge-ci --version` reports the same shape either way.

# Builds the host OS/arch binary into bin/ for fast dev iteration.
[doc('▪ Build the host binary')]
[group('build')]
build: (_job "build" ("target=host architecture + configured Go OS; output=" + bin + "/" + executable))
    #!/usr/bin/env bash
    set -euo pipefail
    GOARCH=$("{{ just_executable() }}" --justfile "{{ justfile() }}" _host-goarch)
    GOOS=$(go env GOOS)
    printf 'Build target: %s/%s\n' "$GOOS" "$GOARCH" >&2
    mkdir -p {{ bin }}
    CGO_ENABLED=0 GOOS="$GOOS" GOARCH="$GOARCH" go build \
        -trimpath \
        -ldflags="-s -w -X main.version={{ version }} -X main.commit={{ commit }} -X main.date={{ build_date }}" \
        -o {{ bin }}/{{ executable }} ./cmd/{{ executable }}
    printf "Built %s/%s (%s/%s)\n" "{{ bin }}" "{{ executable }}" "$GOOS" "$GOARCH"

# Linux amd64/arm64 and darwin arm64 into bin/ (release-shape sanity check).
[doc('Build every released binary')]
[group('build')]
build-all: (_job "build-all" ("targets=linux/amd64,linux/arm64,darwin/arm64; output=" + bin))
    #!/usr/bin/env bash
    set -euo pipefail
    mkdir -p {{ bin }}
    for goos in linux darwin; do
        for goarch in amd64 arm64; do
            [[ "$goos/$goarch" == darwin/amd64 ]] && continue
            out="{{ bin }}/{{ executable }}-${goos}-${goarch}"
            printf 'Build target: %s/%s | output=%s\n' "$goos" "$goarch" "$out" >&2
            CGO_ENABLED=0 GOOS="$goos" GOARCH="$goarch" go build \
                -trimpath \
                -ldflags="-s -w -X main.version={{ version }} -X main.commit={{ commit }} -X main.date={{ build_date }}" \
                -o "$out" ./cmd/{{ executable }}
            printf "Built %s\n" "$out"
        done
    done

# The engine layer tracks the checksum of its binary, not the binary:
# .engine/bin/forge-ci-linux-<amd64|arm64>.sha256, by which every job
# downloads and verifies the binary of its runner's architecture. This is the
# only way to write those lines: it builds the CLI of this tree reproducibly
# for both architectures, with the Go release go.mod names, and records the
# sha256s. Commit the files with the change they follow, or after it.
#
# check-engine-binary fails until this is done after a change to a build
# input, and names the stale digests.
# docs/DEVELOPMENT.md says how the binary reaches a forge.
[doc('Record the engine binary checksum')]
[group('build')]
refresh-engine-binary:
    @bash scripts/ci/engine-binary.sh refresh

# ▪ Fail if the recorded checksums are stale (no writes; CI gate before tests)
[doc('Check the engine binary checksums are fresh')]
[group('build')]
check-engine-binary:
    @bash scripts/ci/engine-binary.sh check

# Forgejo publishes forgejo-runner for Linux only; a lent Mac builds it from
# the pinned source with the pinned Go and must get the checksum
# scripts/bootstrap/install-forgejo-runner.sh records. Run after changing the
# version, commit or Go release there; it prints the checksum on a mismatch.
[doc('Check the recorded macOS forgejo-runner build; network')]
[group('build')]
check-forgejo-runner-darwin:
    @mise exec go@"$(sed -n 's/^readonly FORGEJO_RUNNER_GO_VERSION="\(.*\)"$/\1/p' scripts/bootstrap/install-forgejo-runner.sh)" -- bash scripts/bootstrap/check-forgejo-runner-darwin.sh

# ==================================================================================== #
# DOCUMENTATION - Generated files
# ==================================================================================== #

# ▪ Generate the CLI reference and schemas
[group('documentation')]
generate: gen-cli-reference gen-artifacts-schema gen-release-images-schema gen-runby

# Renders the urfave/cli command tree.
[doc('Generate docs/cli-reference.md')]
[group('documentation')]
gen-cli-reference:
    @go run ./cmd/gen-cli-reference > docs/cli-reference.md
    @printf "Regenerated docs/cli-reference.md\n"

# Scans the reusable workflows for the RUN BY section of --help.
[doc('Generate internal/cli/runby.json')]
[group('documentation')]
gen-runby:
    @go run ./cmd/gen-runby > internal/cli/runby.json.tmp && mv internal/cli/runby.json.tmp internal/cli/runby.json
    @printf "Regenerated internal/cli/runby.json\n"

# Writes .forge-ci/artifacts.schema.json from the Go schema declarations.
[doc('Generate the artifacts.yml JSON schema')]
[group('documentation')]
gen-artifacts-schema:
    @go run ./cmd/gen-artifacts-schema > .forge-ci/artifacts.schema.json

# Writes docs/schemas/release-images.schema.json from the Go validator.
[doc('Generate the release-image ledger schema')]
[group('documentation')]
gen-release-images-schema:
    @go run ./cmd/gen-release-images-schema > docs/schemas/release-images.schema.json
    @printf "Regenerated docs/schemas/release-images.schema.json\n"

# Verify docs/cli-reference.md is in sync with the CLI surface.
# Thin wrapper around the TestDocsCLI_ReferenceInSync go-test that
# already gates PR merges via the standard test infrastructure.
[doc('Check docs/cli-reference.md is in sync')]
[group('documentation')]
check-cli-reference:
    @go test ./test/syncguard -run '^TestDocsCLI_ReferenceInSync$' -count=1

# Verify .forge-ci/artifacts.schema.json is in sync with the Go schema.
# Thin wrapper around the TestSyncGuard_ArtifactsSchemaInSync go-test.
[doc('Check the artifacts schema is in sync')]
[group('documentation')]
check-artifacts-schema:
    @go test ./test/syncguard -run '^TestSyncGuard_ArtifactsSchemaInSync$' -count=1

# ==================================================================================== #
# RELEASE - Pre-tag validation
# ==================================================================================== #

# Compares unsigned snapshot archives from two clean copies of committed HEAD.
[doc('Compare two clean release builds; offline')]
[group('release')]
verify-reproducible:
    @bash scripts/ci/verify-reproducible.sh

# Unsigned snapshot via goreleaser; validates .goreleaser.yml without tagging.
[doc('▪ Build a local release snapshot')]
[group('release')]
release-snapshot: (_job "release-snapshot" "steps=validate + unsigned GoReleaser snapshot; config=.goreleaser.yml; output=dist/") (_require-tool "goreleaser" "Install: mise install goreleaser  (see https://goreleaser.com/install/)")
    @goreleaser check
    @goreleaser release --clean --snapshot --skip=sign

# ==================================================================================== #
# DEPENDENCIES - Routine dependency hygiene
# ==================================================================================== #
#
# Two axes of "update":
#   1. Go modules: `upgrade-deps` (minor/patch) + `upgrade-major` (semver-major TUI)
#   2. mise tools: `upgrade-mise` (rewrites .mise.toml pins to latest, Go excepted)
#                  vs. `install-dev-tools` (reinstalls per current pin)
#
# Use `upgrade-list` first to see what's available before bumping anything.

# Run go mod tidy
[group('dependencies')]
tidy:
    @go mod tidy

# Go dependencies plus mise tool pins.
[confirm("Upgrade Go dependencies and mise tool pins?")]
[doc('▪ Upgrade dependencies and tools; network')]
[group('dependencies')]
upgrade: upgrade-deps upgrade-mise

# Direct and transitive dependencies, minor/patch only, then tidy.
[doc('Upgrade Go dependencies; network')]
[group('dependencies')]
upgrade-deps:
    @go get -u -t ./...
    @go mod tidy

# Interactive TUI for major-version Go module bumps. `upgrade-deps` will
# never cross a semver-major boundary; this is the deliberate escape hatch.
[doc('Upgrade major versions; network')]
[group('dependencies')]
upgrade-major: (_require-tool "go-mod-upgrade" "Install: go install github.com/oligot/go-mod-upgrade@latest")
    @go-mod-upgrade

# Rewrite every .mise.toml pin to the latest available version, then
# install. Review the resulting diff before committing — this is a
# different operation from `install-dev-tools`, which keeps pins and
# only installs whatever the current pin spec already allows. Only this
# repository's tools move, never the global mise config, and Go stays at
# go.mod's version: the recorded engine checksums rebuild only with it.
[doc('Upgrade mise tools; network')]
[group('dependencies')]
upgrade-mise:
    @TOOLS=$(awk '/^\[tools\]/{t=1; next} /^\[/{t=0} t && /^[^#[:space:]]/ && /=/ { sub(/[[:space:]]*=.*/, ""); gsub(/"/, ""); if ($0 != "go") print }' .mise.toml | tr '\n' ' '); \
     if [[ -n "$TOOLS" ]]; then mise upgrade --bump $TOOLS; else printf "No mise tools to upgrade\n"; fi
    @mise install

# Show available updates without modifying anything. Combines the two
# bump surfaces: pinned dev tools (mise) and Go modules.
[doc('List available updates; network')]
[group('dependencies')]
upgrade-list:
    @printf "=== mise (pinned tools) ===\n"
    @mise outdated || true
    @printf "\n=== Go modules (entries with [...] have updates available) ===\n"
    @modules=$(go list -u -m all) && { grep -E '\[' <<<"$modules" || printf "No Go module updates available.\n"; }

# ==================================================================================== #
# MAINTENANCE - Clean build outputs and caches
# ==================================================================================== #

# clean-build finishes before clean-caches asks for confirmation. Declining that
# prompt retains caches but cannot restore the already removed bin/ and dist/.
[doc('▪ Clean outputs; confirm cache deletion')]
[group('maintenance')]
clean: clean-build clean-caches

# Removes bin/ and dist/; refuses to follow symlinks or non-directories.
[doc('Remove build outputs')]
[group('maintenance')]
clean-build:
    #!/usr/bin/env bash
    set -euo pipefail
    if [[ {{ quote(bin) }} != ./bin || {{ quote(dist) }} != ./dist ]]; then
        printf 'Cleanup accepts only the default bin/dist paths; remove custom outputs explicitly.\n' >&2
        exit 2
    fi
    root=$(CDPATH='' cd -- {{ quote(justfile_directory()) }} && pwd -P)
    for dir in "$root/bin" "$root/dist"; do
        if [[ -L "$dir" || (-e "$dir" && ! -d "$dir") ]]; then
            printf "{{ RED }}✗ %s is not a regular directory; refusing to remove{{ NC }}\n" "$dir" >&2
            exit 1
        fi
    done
    rm -rf -- "$root/bin" "$root/dist"
    printf 'Removed %s and %s\n' "$root/bin" "$root/dist"

# Go's caches are shared; golangci-lint's cache is local to this checkout
# unless GOLANGCI_LINT_CACHE was explicitly supplied.
[confirm("Remove shared Go module/build/test/fuzz caches and this checkout's configured golangci-lint cache? With `just clean`, bin/ and dist/ were already removed.")]
[doc('Remove Go/lint caches; shared by default')]
[group('maintenance')]
clean-caches:
    @go clean -cache -modcache -testcache -fuzzcache
    @command -v golangci-lint >/dev/null 2>&1 && golangci-lint cache clean || true

# ==================================================================================== #
# GIT HOOK - Local pre-commit gating
# ==================================================================================== #

# The hook runs `nanolinter verify --staged-with-stash`.
[doc('▪ Install the nanolinter pre-commit hook')]
[group('hook')]
hook-install: (_require-tool "nanolinter" nanolinter_hint)
    @nanolinter hook install

# Covers both the local and the global hook.
[doc('Show whether the pre-commit hook is installed')]
[group('hook')]
hook-status: (_require-tool "nanolinter" nanolinter_hint)
    @nanolinter hook status

# Refuses when the installed hook is not nanolinter's.
[doc('Remove the nanolinter pre-commit hook')]
[group('hook')]
hook-uninstall: (_require-tool "nanolinter" nanolinter_hint)
    @nanolinter hook remove

# ==================================================================================== #
# BLACKBOX & E2E - Nested Go test modules (blackbox/ and e2e/)
# ==================================================================================== #

[doc('Black-box; test the CLI with real tools; may download dependencies and run containers')]
[group('test')]
test-blackbox scenario="":
    @if [ -z {{ quote(scenario) }} ]; then \
      FORGE_CI_TEST_SOURCE="{{ justfile_directory() }}" just --justfile blackbox/justfile --working-directory blackbox test; \
    else \
      FORGE_CI_TEST_SOURCE="{{ justfile_directory() }}" just --justfile blackbox/justfile --working-directory blackbox test-run {{ quote(scenario) }}; \
    fi

[doc('Black-box; strict Linux profile, no skips; may download dependencies and run containers')]
[group('test')]
test-blackbox-strict:
    @FORGE_CI_TEST_SOURCE="{{ justfile_directory() }}" just --justfile blackbox/justfile --working-directory blackbox test-strict

[doc('Live; check Forge Lab contract, credential lifetime and API identity (read-only)')]
[group('live')]
test-e2e-preflight:
    @just --justfile e2e/justfile --working-directory e2e live-preflight

[doc('Live; run matching Forge Lab scenarios (use . for all)')]
[group('live')]
test-e2e scenario:
    @FORGE_CI_TEST_SOURCE="{{ justfile_directory() }}" just --justfile e2e/justfile --working-directory e2e live {{ quote(scenario) }}

[doc('Live; reset the entire fci- namespace on selected Forge Lab endpoints, across all runs')]
[group('live')]
test-e2e-clean:
    @just --justfile e2e/justfile --working-directory e2e live-clean

# ==================================================================================== #
# INTERNAL
# ==================================================================================== #

_job name details:
    #!/usr/bin/env bash
    printf '== Job: %s | host=%s/%s\n   %s\n' "$1" "$(uname -s)" "$(uname -m)" "$2" >&2

# Runs `go test ARGS`, then lists the tests that reported missing evidence
# ("not proven"), followed by HINT when it is not empty. Keeps go test's status.
[private]
_go-test-not-proven hint *args:
    #!/usr/bin/env bash
    set -uo pipefail
    hint=$1
    shift
    mkdir -p {{ bin }}
    rm -f {{ bin }}/not-proven.txt
    FORGE_CI_TEST_NOT_PROVEN_FILE={{ quote(absolute_path(bin / "not-proven.txt")) }} go test "$@"
    status=$?
    if [[ -s {{ bin }}/not-proven.txt ]]; then
        printf '\n'
        cat {{ bin }}/not-proven.txt
        [[ -z "$hint" ]] || printf '%s\n' "$hint"
    fi
    exit "$status"

# Fail fast with an actionable hint when a required external tool is missing.
# Use as a recipe prerequisite: `release-snapshot: (_require-tool "goreleaser" "Install: …")`.
_require-tool tool hint="":
    #!/usr/bin/env bash
    if command -v "$1" >/dev/null 2>&1; then
        exit 0
    fi
    printf "{{ RED }}✗ %s not found{{ NC }}\n" "$1" >&2
    if [[ -n "${2:-}" ]]; then
        printf "  %s\n" "$2" >&2
    fi
    exit 1

# Print the host's Go GOARCH (amd64 / arm64); exit non-zero on unsupported arches.
# Use as `GOARCH=$("{{ just_executable() }}" --justfile "{{ justfile() }}" _host-goarch)`.
_host-goarch:
    #!/usr/bin/env bash
    case "$(uname -m)" in
        x86_64|amd64) printf "amd64" ;;
        aarch64|arm64) printf "arm64" ;;
        *) printf "{{ RED }}✗ Unsupported host architecture: %s{{ NC }}\n" "$(uname -m)" >&2; exit 1 ;;
    esac
