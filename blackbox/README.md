<!-- SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government -->
<!-- SPDX-License-Identifier: CC0-1.0 -->

# Black-box CLI tests

The black-box test suite for [Forge CI](https://github.com/diggsweden/forge-ci).
It runs the real `forge-ci` binary against small per-ecosystem fixtures and
real toolchains, and checks what comes out: files, exit codes, JSON, and
signatures you can verify with `sha256sum --check` or `gpg --verify`.

- Catches what unit tests cannot: real toolchain failures, non-reproducible
  output, and a developer's own settings leaking into a result.
- Leaves your home directory, Git config, keys and credentials alone.

This is a separate Go module in the Forge CI repository. Use it when the
public CLI and local fixtures are enough. If you need a real forge, runner
or registry, see [E2E tests](../e2e/README.md).

## Quick Start

With the [development tools](../docs/DEVELOPMENT.md) installed, run one
test from the repository root:

```bash
just test-blackbox '^TestGoBuild_Reproducible$'
```

Read [the test](tests/blackbox/build_go_test.go) alongside its
[Go fixture](fixtures/go-hello/). It copies a clean project, runs the CLI
and compares binary hashes. Add similar tests in `tests/blackbox/`.

The root recipe supplies the engine source. To use the module recipes below
directly, start at the repository root:

```bash
export FORGE_CI_TEST_SOURCE="$PWD"
cd blackbox
```

To test a binary someone else built, such as a release artifact, set
`FORGE_CI_TEST_BINARY=/absolute/path/to/forge-ci` instead; no engine checkout
is needed then. An explicit binary takes precedence when both variables are set.
Use the full CLI for strict compatibility. The workflow engine built by
`scripts/ci/engine-binary.sh` uses `-tags=noembeddocs` and cannot serve
the embedded pages checked by the documentation tests.

The swap-policy tests inject swap state, which only a build of the same source
with `-tags=swapfixture` reads: name it with `FORGE_CI_TEST_SWAP_BINARY`, or
those tests skip (and fail under the strict profile). From a source checkout
the suite builds that variant itself.

Then run the suite:

```bash
# Local run: tests whose tools are missing skip, and are listed as NOT PROVEN
just test

# The strict CI profile: every skip fails instead
just test-strict

# One test, or a pattern
just test-run TestGoBuild_Reproducible

# Select a different engine binary for one run
just test-binary /path/to/forge-ci
```

A run may download dependencies and base images, and may start containers.
Caches go under `$TMPDIR` (`~/Library/Caches/forge-ci-blackbox-tests` on
macOS) and persist between runs; `just clean` removes them.

A passing local run can still contain **NOT PROVEN** scenarios. Use
`test-strict` on Linux when you need complete compatibility evidence.
After an interruption, run the printed lock-recovery command; see
[Stopping a run](docs/isolation.md#stopping-a-run).

Linux is the reference platform and the only one the strict profile accepts.
The local profile also runs natively on macOS, matching forge-ci's Linux and
macOS release targets; WSL is best effort.

## Using the suite

- **[Scope](docs/scope.md)** • Why the suite exists, which tier it is, what it
  leaves out, and what is tested where
- **[Running](docs/running.md)** • Requirements, choosing the engine, profiles,
  `just` recipes, and common problems
- **[Host isolation and footprint](docs/isolation.md)** • What a run changes on
  your machine, the cache lock, and stopping a run
- **[Release shapes](docs/release-shapes.md)** • Artifact-first,
  container-first and container-packaging, and which tests cover each
- **[CI](docs/ci.md)** • Which revision grades a pull request and how to
  run the candidate's tests

## Working on the suite

- **[Development](docs/development.md)** • Adding a test, the helpers, and lint
- **[Layout](docs/layout.md)** • The repository layout and where a test goes
- **[Issues](https://github.com/diggsweden/forge-ci/issues)** •
  Report bugs or request coverage

## License

Code is licensed `EUPL-1.2 OR GPL-3.0-or-later`; documentation, configuration
and fixtures are CC0-1.0. The vendored Gradle wrapper keeps its Apache-2.0
licence. Full license texts are in [`../LICENSES/`](../LICENSES/).
