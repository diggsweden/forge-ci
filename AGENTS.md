<!-- SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government -->
<!-- SPDX-License-Identifier: CC0-1.0 -->

# Fix blockers at their source

Trace a failure to the component that owns the behavior and fix it there.
Forge CI owns engine behavior, workflow policy and acceptance assertions.
Forge Lab owns disposable infrastructure, runner configuration, credentials
and lifecycle. Shared contract semantics belong in `forge-lab-contract`.
Reuse the owner's public interface rather than copying its logic into a test.

Make fixes reproducible from a clean checkout. Cover the failure at the
cheapest faithful boundary and update the owning runbook when setup changes.
Keep durable instructions and decisions in version control, not just session
memory. If an owner or prerequisite is unavailable, record the exact blocker
and the check needed to clear it. Never weaken an assertion to unblock a run.

## Live acceptance runs

Before adding, migrating or reviewing live tests, follow the
[live test architecture rules](docs/testing.md#live-test-architecture-rules).
Identify what requires a real system and keep locally testable CLI behavior
in `blackbox/`.

Read [`docs/live-runs.md`](docs/live-runs.md) before you schedule live runs
on Forge Lab or hosted GitHub.

- Plan the lanes first and check the host's free memory, CPU and disk.
  Independent Forgejo, GitLab and GitHub lanes may run side by side.
- Never unlink a lock file, and never split HOME/XDG or copy a contract to
  get past a lock.
- Keep each lane's source frozen and its evidence separate.
- Store acceptance evidence and pinned inputs in persistent private storage
  outside the checkout, never in a temporary cleanup directory.
- Before rebuilding a prepared directory for a retry, check whether a
  completed preparation already matches. Reuse it in place only after
  verifying the exact clean source commit, selected lanes and platform,
  image pins, archive identities, and registry availability. Never rewrite an
  old manifest to fit a new commit or copy archives just to separate run logs.
  If verification fails or inputs change, prepare fresh inputs. Check the
  projected storage cost before materializing another archive set.
- Treat preparation and run authority separately. Each retry needs a fresh
  scoped target contract, new evidence, and fresh row admission, idle and
  capacity checks. Stage missing local registry images by immutable digest
  and verify the selected platform before changing runner or credential state.
- Read a lane's outcome from the `verdict.json` beside its log. A partial
  lane pass is not provider or repository coverage.
- When a change depends on real forge, runner or registry behavior, use the
  smallest applicable live scenario after focused local tests and preflight.
  Check that it exercises the changed path: a local lending lifecycle run
  does not validate the GitHub dispatch or the VM bootstrap script. When the
  matching lane is unavailable, name the untested boundary rather than
  treating preflight or a substitute as a live pass.
- When moving script logic, planning, validation, policy and result
  interpretation go to Go; see
  [`docs/workflow-design-policy.md`](docs/workflow-design-policy.md).
