# Engine delivery on GitHub

How the GitHub workflows verify the `forge-ci` binary from the pinned runtime
image, hand it to the jobs that need it, and choose the tools those jobs may
call. This page is for maintainers. Jobs that run in a runtime-image container
and do not call `consume-canonical-cli`, such as the `build-*.yml` product
builds, use the binary baked into that image directly; see
[CLI binary channels](runtime-images.md#cli-binary-channels).

## Runtime image verification

Every Linux job of a route that runs on the plain runner, as well as the
orchestrators' planning and summary jobs that run inside the runtime image
(`compose-pr-plan`, `parse-config`, `summarize-prepare-stage`,
`setup-snapshot`, `release-summary`, `snapshot-release-summary`), verifies
`forge-ci` through the `consume-canonical-cli` composite action before it
checks out consumer code:

- Its first step, `canonical-consumer.sh gate`, admits the context in shell
  before any CLI is trusted: the engine is `owner/name` at a 40-hex commit
  (from `resolve-forge-ci-bootstrap.yml`), the runtime image is pinned by
  `@sha256:` digest, and the GitHub run context is valid.
- The next step takes `/usr/local/bin/forge-ci` out of the admitted
  `runtime-image`: a job inside that container copies the file, while a job on
  the plain runner creates a container from the image without starting it and
  copies the file out.
- The extracted file goes through the bootstrap below, so it runs only when it
  matches the `.sha256` record of the pinned engine commit. An image of another
  release is refused with a message that names the commit.

## Bootstrap

`scripts/ci/trusted-bootstrap.sh` runs the delivered binary. It takes the
engine checkout, its HTTPS origin, the full commit, the absolute path of the
binary and a tool profile, then `--` and the CLI arguments. Before it runs
anything from the checkout it:

- checks that the checkout's `HEAD` and origin match the commit and origin
  it was given;
- compares `.engine/bin/lib-forge-ci.sh`, the two `.sha256` records and
  `scripts/ci/trusted-runtime-tools.sh` byte for byte with the commit;
- clears `FORGE_CI_BIN`, `FORGE_CI_PATH`, `FORGE_CI_SHA` and
  `FORGE_CI_PLAN`, and verifies the binary's SHA-256 strictly against the
  record.

Only then does it run the binary, through `trusted-runtime-tools.sh`. It
never looks for `forge-ci` on `PATH`, so an older CLI in an image is never
picked.

The helper relies on its caller for the rest: a fresh engine checkout made
by the trusted checkout action, a bash started without a startup
environment the consumer controls (such as `BASH_ENV`), and no other
process writing to the checkout or the binary while it runs. It does not
check that the whole checkout is clean, only the files listed above.

## Tool profiles

`scripts/ci/trusted-runtime-tools.sh` sets `PATH` for the CLI from one of
three fixed profiles. The workflow states the profile as a literal
(`tool-profile` on the action), and an unknown name is refused.

| Profile | Used by | Environment |
|---|---|---|
| `runtime` | jobs that run in the approved runtime image | `PATH=/usr/local/go/bin:/usr/local/cargo/bin:/usr/local/bin:/usr/bin:/bin`, `RUSTUP_HOME=/usr/local/rustup`, `CARGO_HOME=$HOME/.cargo` |
| `host` | hosted-runner jobs that hold signing keys, a registry or release token, or the consumer checkout next to Docker or Buildah | `PATH=/usr/bin:/bin` |
| `host-toolchain` | only `prepare-version-files`, which runs `mvn`, `npm` or `cargo` and holds no key | `PATH=/usr/bin:/bin:/usr/local/bin:$HOME/.cargo/bin`; `HOME` must be one absolute directory |

A profile sets only these variables; the rest of the job environment, such
as `JAVA_HOME`, reaches the CLI unchanged. No profile reads a caller's
`PATH`, the workspace or an install directory.

The `host-toolchain` tools are not verified: on the hosted image some of
their directories are writable by the runner user. The job that uses them
holds no key, and the privileged `version-bump` job checks the patch it
produces by digest and against the bump plan before any private step.
The profile expects `cargo` in `$HOME/.cargo/bin`; without it, the version
bump of a Cargo project with a `Cargo.lock` fails.
