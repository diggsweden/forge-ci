# Restricted egress

Forge CI supports Forgejo, GitHub, and GitLab. The scanner and Cargo
lock-refresh settings are the same across those three forges. Choose them
in trusted CI code. Your site supplies the runner, mirrors, credentials,
and network restrictions. None of these settings isolates a runner or
reroutes all of its traffic. Forge Lab's provider coverage is separate
from Forge CI's release support.

## Start here

- **Connected runners:** set nothing. Public Trivy defaults and Cargo's
  offline-first, online-retry behavior are unchanged.
- **CI administrators:** in the trusted workflow call, pick one Trivy
  source from the table below. Set `cargo-lock-offline: true` only if you
  need offline Cargo lock refresh and have staged the Cargo cache. Keep
  these settings out of project files.
- **Project teams:** use the usual release or snapshot workflow. If a scan
  finds a vulnerability, read the scan log or report and fix the finding
  or use your review process. If the scanner cannot start or its database
  is missing, stale or unreachable, send the run link to the CI administrator.
  A vulnerability exception cannot make an unavailable scanner pass.

| What the scan job can reach | Trivy inputs in the trusted call |
| --- | --- |
| Public registries | None |
| Internal database mirrors | `trivy-db-repository` and `trivy-java-db-repository` |
| No registry | `trivy-cache-dir` and `trivy-db-max-age` |

| Entry point | Where to configure it |
| --- | --- |
| Forgejo reusable workflows | Use the same Trivy inputs on `base-images.yml`, `base-image-lifecycle.yml`, `release-images.yml`, or `snapshot-images.yml`. Set `cargo-lock-offline` on `prepare-release.yml`. |
| GitLab | Set the same Trivy inputs on the `snapshot-images` or `release` component. Set `cargo-lock-offline` on `release`. |
| GitHub | Set the same Trivy inputs on `release-orchestrator.yml`, `release-images-build.yml`, `base-image-lifecycle.yml`, or `snapshot-images.yml`. Set `cargo-lock-offline` on the orchestrator. Hosted GitHub is a connected lane, not an air-gap test. |
| Runner environment (all forges) | Set `FORGE_CI_TOOL_MIRROR_BASE_URL` to serve pinned bootstrap tool releases from one internal HTTPS mirror; unset keeps upstream defaults. |

### Settings and defaults at a glance

| Setting | Where to set | Default when unset | Purpose |
| --- | --- | --- | --- |
| `FORGE_CI_TOOL_MIRROR_BASE_URL` | Runner env (operator only) | Upstream GitHub / GitLab / Forgejo URLs | Site-wide HTTPS mirror for all 13 `scripts/bootstrap/` installers (`<mirror>/<tool>/<tag>/<asset>`); SHA-256 pin remains authoritative. |
| `MISE_RELEASE_BASE_URL` | Runner env or `toolchain install-mise --base-url` | `FORGE_CI_TOOL_MIRROR_BASE_URL/mise` (in shell) or GitHub | Per-tool HTTPS mirror for `mise` (`<base>/v<version>/<asset>`); takes precedence over `FORGE_CI_TOOL_MIRROR_BASE_URL`. |
| `changelog-renderer-base-url` / `CHANGELOG_RENDERER_BASE_URL` | Trusted workflow input or CLI `--base-url` | Upstream git-cliff / git-chglog release URL | Internal HTTPS mirror for the pinned changelog renderer archive (`<base>/v<version>/<asset>`); no public fallback. |
| `trivy-db-repository` + `trivy-java-db-repository` | Trusted workflow inputs or `--trivy-db-repository` / `--trivy-java-db-repository` | Public Trivy DBs (`ghcr.io` / `mirror.gcr.io`) | Internal OCI database mirrors (set both or neither); disables telemetry and public fallback. |
| `trivy-cache-dir` + `trivy-db-max-age` | Trusted workflow inputs or `--trivy-cache-dir` / `--trivy-db-max-age` | Online DB pull | Disconnected cache-only Trivy scan (do not combine with mirror inputs); missing or stale DB fails the gate. |
| `cargo-lock-offline` | Trusted workflow input or `--cargo-lock-offline` | `false` (offline-first, online-retry) | Fails Cargo lock refresh on cache miss instead of retrying online. |
| `publish-image` | Forgejo `release-images.yml` and `base-image-lifecycle.yml` | Runner's default image | Digest-pinned internal job image carrying preinstalled tools and the site's trusted CA. |
| `transparency-log` | Signing workflows | `none` (offline / no Rekor) | Set `public` only when opting into the Sigstore transparency log. |

For organization-wide gate enforcement (`enforce-lint`, `enforce-vulnerabilities`,
`enforce-application-tests`, `enforce-reproducible-builds`,
`enforce-swap-protection`, `enforce-restricted-profile`, all `false` by default),
see [Admin policy](admin-policy.md).

## Choose a Trivy database source

**Administrators:** Choose the DB source once in the trusted Forge CI
workflow or CLI invocation. Omit the settings for public defaults, set the
two mirror inputs for internal registries, or use the staged cache inputs
below. Do not combine mirror and cache settings. The site operator owns
database refresh, credentials, CA trust and network restrictions. Forge Lab
or another runner platform supplies the environment, not scanner policy.

Nanolinter's project scans have their own settings and are not changed by
this gate. Forgejo and GitLab snapshot jobs retain scan evidence when the
gate produces it, even if a finding blocks publication. A failed publish
produces no receipt.

Put both mirror settings under `with:` on a trusted Forgejo or GitHub
workflow call, or under `inputs:` on a trusted GitLab component include:

```yaml
trivy-db-repository: registry.example/security/trivy-db:2
trivy-java-db-repository: java-registry.example/security/trivy-java-db:1
```

For other CI entry points, pass `--trivy-db-repository` and
`--trivy-java-db-repository` to the Forge CI build or image publication
command that runs the scan. The settings are not specific to Forgejo.
GitLab component inputs use shell-safe literals: use DNS registry names and
simple cache paths without spaces, such as `/runner-data/trivy`.
Each value is one fully qualified OCI tag or digest. Set both or neither.
They replace the public lists without fallback, and disable Trivy telemetry
and dependency-identification API calls. Each mirror pair has its own cache
under the job's user cache directory, separate from the public default cache.
Keep that directory writable by the scan job and isolated from untrusted jobs.
Do not let untrusted checkout code choose the endpoints. Forge CI ignores
checkout `trivy.yaml` and
ambient `TRIVY_*` settings. Use HTTPS-only mirrors, the runner's trusted CA,
and, where needed, registry-scoped pull credentials in its job-local auth
config. Block cleartext registry traffic at the runner network boundary.

This changes database routing, not runner egress. Trivy must still reach
the selected registries and their required auth and blob endpoints, unless
the scan can use its existing cache. Preinstall the pinned Trivy version on
restricted runners to avoid a GitHub Releases download. For jobs that produce
SBOMs, also stage the exact pinned Syft release executable on the Linux job's
`PATH`; the shared installer checks its SHA-256 before reusing it. A binary
that only reports the right version is not enough.

On Forgejo `release-images.yml`, set `publish-image` to the digest-pinned
internal job image that carries those tools, Bash, Git, curl and the site's
trusted CA. This applies only to the publisher. Omit it to keep using the
selected runner's default image. The job still performs the scan and SBOM
generation; configuring the image does not enforce a network boundary.

**Local regression test:** use the pinned Trivy binary and run:

```sh
FORGE_CI_TEST_TRIVY_BIN="$(command -v trivy)" \
  go test ./internal/adapters/trivy -run '^TestColdMirrorFailure$' -count=1
```

The test uses fresh caches and two local HTTPS mirrors that return HTTP 503.
It checks that each DB uses only its assigned mirror, an untrusted
certificate prevents access to the manifest, and neither case attempts
public fallback through the deny proxy. Trivy also tried plain HTTP against
the loopback test registry after the TLS failure; the HTTPS-only listener
rejected it. The test does not enforce network isolation or scan with a DB.

**Mirror acceptance:** pre-stage the two databases, block public egress at
the runner, and scan a local OCI layout from an empty cache. Verify a known
finding. Use a Java fixture to exercise the Java DB separately. Repeat with
a missing or unavailable internal DB and verify that no success report is
produced. Keep node pulls and action bootstrap outside this first test.

**Cache-only mode:** to skip DB lookups, use these inputs instead of mirrors:

```yaml
trivy-cache-dir: /runner-data/trivy
trivy-db-max-age: 48h
```

The matching CLI flags are `--trivy-cache-dir` and `--trivy-db-max-age`.
The absolute directory is inside the scan job. Stage both databases and
their metadata there from a trusted source; the checkout must not be able
to replace those inputs. Forge CI compares their upstream update times with
the age limit, then scans the local OCI layout without updating either DB.
Missing or stale data fails the gate; it never skips the scan. Use one
cache copy per job or keep the staged DB files stable during the scan.

For disconnected acceptance, run with all registry access blocked, verify
a known finding, and repeat with stale data or a missing DB. The cache-only
option controls Trivy, not action bootstrap, image pulls, or runner egress.

**Run the scan acceptance test** in the restricted environment with the
pinned Trivy binary, a local OCI layout containing a known blocking finding,
and the approved DB inputs already staged. For cache-only mode:

```sh
FORGE_CI_TEST_TRIVY_BIN=/opt/ci/bin/trivy \
FORGE_CI_TEST_TRIVY_LAYOUT=/runner-data/fixture-oci \
FORGE_CI_TEST_TRIVY_FINDING="$EXPECTED_ADVISORY" \
FORGE_CI_TEST_TRIVY_CACHE=/runner-data/trivy \
FORGE_CI_TEST_TRIVY_DB_MAX_AGE=48h \
  go test ./internal/app/security -run '^TestTrivyAirgapFinding$' -count=1 -v
```

For a mirror test, replace the cache and age variables with
`FORGE_CI_TEST_TRIVY_VULN_DB` and `FORGE_CI_TEST_TRIVY_JAVA_DB`. Run once
with an OS-package fixture and once with a fixture that requires the Java DB
to identify its JAR. To also check the successful gate and fresh reports on
a fixture with no findings, set `FORGE_CI_TEST_TRIVY_CLEAN_LAYOUT` to a second
local OCI layout. The test does not provision the mirrors or enforce egress.

## Refresh Cargo.lock without a network retry

For Cargo release preparation, set `cargo-lock-offline: true` on the trusted
call: Forgejo `prepare-release.yml`, GitLab `release` component, or GitHub
`release-orchestrator.yml`. Custom jobs on any forge can pass
`--cargo-lock-offline` to `forge-ci version bump` or `version bump-plan`.
Supply the Cargo registry index and dependency cache before the bump.
A cache miss fails the preparation instead of retrying online. The default
still tries offline first, then online. This setting covers lock refresh,
not other Cargo commands or the whole runner's network.

## Serve the pinned changelog renderer internally

For Forgejo `prepare-release.yml` or the GitLab `release` component, set
`changelog-renderer-base-url` to the internal HTTPS prefix for the selected
renderer. Serve the original archive at `<prefix>/v<version>/<asset>`, using
the version and platform named by the pinned layer. The same SHA-256 checks
apply; an unavailable mirror fails preparation without public fallback.
Omit the input for the public release source. GitHub's changelog workflow
instead uses the renderer already in its runtime image.

## Serve pinned bootstrap tool releases internally

Every bootstrap installer in `scripts/bootstrap/` verifies its download against
a pinned SHA-256 before unpacking or installing anything, so the download host
is untrusted transport only. Administrators running stock runners behind an
allowlisting proxy can serve the exact release files from one internal HTTPS
mirror (such as a Forgejo or GitLab generic package registry) without building
custom job images.

Set **`FORGE_CI_TOOL_MIRROR_BASE_URL`** on the **runner** (not in untrusted
project or PR files) to your HTTPS mirror prefix, for example:

```sh
FORGE_CI_TOOL_MIRROR_BASE_URL=https://forgejo.internal/api/packages/ops/generic
```

Each installer then fetches `<mirror>/<tool>/<tag>/<asset>` for `trivy`,
`syft`, `cosign`, `mise`, `git-cliff`, `yq`, `jq`, `gh`, `glab`,
`cyclonedx-gomod`, `cargo-cyclonedx`, `publiccode-parser`, and
`forgejo-runner` (for example `.../generic/syft/v1.57.0/syft_1.57.0_linux_amd64.tar.gz`).
The existing `MISE_RELEASE_BASE_URL` continues to take precedence for `mise`
when set. Overrides must be plain HTTPS without credentials, query strings,
fragments, or whitespace; invalid values are refused by variable name without
printing their value.

## Qualify a restricted release runner

Keep public defaults in the component that performs the lookup. Forge CI
owns the action references in its workflows; Forge Lab maintainers own the
reviewed vendored actions and refresh them through `just vendor-actions`.
The site operator publishes those copies internally. An absolute public
`uses:` URL must change at the workflow call site; the forge's local action
default won't rewrite it.

For a cold-runner test, check node image pulls, action and tool bootstrap,
and job traffic separately. Use the runner's native image configuration,
the package manager's own mirrors, and the signing client's own endpoints.
Nanolinter owns its scanner settings and outage probes; changing a probe
endpoint does not change where its scanner downloads data. Expand coverage
one lane at a time rather than rewriting all URLs at runtime.

| Owner | Responsible for |
| --- | --- |
| Forge CI | Trusted workflow inputs and references, scanner routing and release gates, signing and registry read-back evidence. |
| Forge Lab | Runner routing and isolation, vendored action inventory, readiness, and disposable provider contracts. |
| Site operator | Publishing reviewed artifacts internally, CA trust and credentials, and enforcing the site network boundary for jobs, runners, and node image pulls. |
| Nanolinter | Its own scanner configuration and network probes. |

Stock Forge Lab Compose uses a shared bridge with outbound access. Stock k3s
readiness checks a port policy that **allows** public TCP 443. Neither result
establishes public-egress denial. Hosted GitHub covers connected compatibility
only; it is not an isolated runner lane.

For live acceptance, select one existing endpoint and runner pool using the
[live-run setup](live-runs.md#running-it). Start with a Forgejo Compose lane,
then reuse the same checks on k3s and GitLab. Before changing the lab, check
the scoped contract with `forge-labctl targets explain --account forgeci` and
check API access before running the [publication scenario](live-runs.md#release-and-registry-checks):

```sh
LAB_ENDPOINTS=forgejo just test-e2e-preflight
LAB_ENDPOINTS=forgejo just test-e2e '^TestRelease_ContainerBuildah$'
```

That scenario is a live build, scan and publication baseline, not an air-gap
qualification. It needs a fresh Compose contract and the admitted job image.
For a separate signing check, run the following in a network-disabled
environment with the pinned Cosign binary installed:

```sh
FORGE_CI_TEST_COSIGN="$(command -v cosign)" \
  go test ./internal/adapters/cosign \
  -run '^TestOffline(Blob|Image)Signing$' -count=1 -v
```

This verifies local-key signing in no-transparency-log mode: modified files
are rejected, and an image digest verifies only after its signature is
published to a loopback TLS registry and read back. It does not exercise
a live forge, registry credentials, or keyless signing.

An air-gap pass requires each of these, not just a successful scan:

1. A cold runner starts using only approved inputs. Check node image pulls
   separately from action and tool downloads and traffic inside the job.
2. A known blocking finding fails the gate and produces a report. A missing
   or stale DB fails for a different reason; neither counts as a clean scan.
3. A clean fixture builds, signs, publishes, and verifies on read-back from
   the internal forge. Retain the lane verdict and network-denial evidence.

The focused Trivy tests above don't qualify this full release lane.
