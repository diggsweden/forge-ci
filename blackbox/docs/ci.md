<!-- SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government -->
<!-- SPDX-License-Identifier: CC0-1.0 -->

# Black-box tests in CI

See [Testing conventions](../../docs/testing.md#in-this-repositorys-own-ci)
for the repository's CI gates, runner requirements and per-forge settings.
The workflows live at the repository root.

## Which tests grade a change?

All three jobs take `blackbox/`, including its `.mise.toml` and `mise.lock`,
from the **base revision** and test the candidate CLI. The pre-import base
uses the frozen suite and its original tool files pinned by Git object ID.
If a change updates both the CLI and its tests,
a green job shows that the CLI passed the existing tests. Run the new tests
from the candidate checkout as well.

- [GitHub](../../.github/workflows/self-pullrequest.yml) builds the candidate
  at `github.sha`, including its `swapfixture` variant.
- [Forgejo](../../.forgejo/workflows/self-pullrequest.yml) and
  [GitLab](../../.gitlab-ci.yml) let the suite build from the candidate
  checkout when configured. GitLab uses the target branch SHA for the
  grader when available, otherwise the merge request's diff base.

The [GitHub release workflow](../../.github/workflows/self-release.yml)
currently skips its black-box job on release tag pushes.

## Check the suite in your checkout

From the repository root, with the [required tools](running.md#requirements)
installed on Linux and no binary overrides set:

```bash
export FORGE_CI_TEST_SOURCE="$PWD"
cd blackbox
just test-strict
```

For a focused local run or a prebuilt candidate, see
[Running the suite](running.md#the-engine-under-test).
