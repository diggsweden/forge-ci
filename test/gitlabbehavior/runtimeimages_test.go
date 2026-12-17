// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package gitlabbehavior

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"github.com/diggsweden/forge-ci/internal/domain/pipeline"
	"github.com/diggsweden/forge-ci/internal/testutil/gitlabrender"
	"github.com/diggsweden/forge-ci/internal/testutil/reporoot"
)

const runtimeComponent = ".gitlab/runtime-images.yml"

func TestGitLabRuntimeCaller(t *testing.T) {
	t.Parallel()

	var caller struct {
		Include []struct {
			Inputs map[string]any `yaml:"inputs"`
		} `yaml:"include"`
	}
	require.NoError(t, yaml.Unmarshal(reporoot.ReadFile(t, ".gitlab/self-runtime-images.example.yml"), &caller))
	require.Len(t, caller.Include, 1)
	in := caller.Include[0].Inputs
	require.Equal(t, "auto", in["mode"])
	jobs := gitlabrender.Jobs(t, runtimeComponent, map[string]any{
		"mode": in["mode"], "publication-branch": in["publication-branch"],
		"image-namespace": "registry.gitlab.invalid/group/project",
	})

	// Check the protected branch gate and exercise the rendered tag patterns.
	tagRule := func(job, prefix, suffix string) *regexp.Regexp {
		t.Helper()

		rules := jobs[job]["rules"].([]any)
		require.Len(t, rules, 1)
		expression := rules[0].(map[string]any)["if"].(string)
		require.True(t, strings.HasPrefix(expression, prefix) && strings.HasSuffix(expression, suffix), expression)

		return regexp.MustCompile(strings.TrimSuffix(strings.TrimPrefix(expression, prefix), suffix))
	}
	publish := tagRule("Runtime plan", `"auto" != "promote-release" && $CI_COMMIT_REF_PROTECTED == "true" && ($CI_COMMIT_BRANCH == "main" || $CI_COMMIT_TAG =~ /`, "/)")
	promote := tagRule("Runtime promote release", `"auto" != "publish" && $CI_COMMIT_REF_PROTECTED == "true" && $CI_COMMIT_TAG =~ /`, "/")

	for _, version := range []string{"v1.2.3", "v1.2.3-rc.1"} {
		request := "release-request/" + version
		require.True(t, publish.MatchString(request))
		require.False(t, promote.MatchString(request))
		require.False(t, publish.MatchString(version))
		require.True(t, promote.MatchString(version))
	}

	require.False(t, promote.MatchString("v1.2.3/unrelated"))
}

// Run the rendered promotion job through the real Git adapter and CLI.
// A deliberately absent roster stops accepted histories before registry I/O.
func TestGitLabRuntimeReleaseHistory(t *testing.T) {
	t.Parallel()

	job := gitlabrender.Jobs(t, runtimeComponent, map[string]any{
		"mode": "auto", "image-namespace": "registry.gitlab.invalid/group/project",
		"cosign-public-key-sha256": fmt.Sprintf("%x", sha256.Sum256([]byte("fixture\n"))),
	})["Runtime promote release"]
	require.Equal(t, "0", job["variables"].(map[string]any)["GIT_DEPTH"])

	const (
		setup = `
set -euo pipefail
git init -q -b main
git config user.name Fixture
git config user.email fixture@example.invalid
git commit -qm request --allow-empty
git tag -a release-request/v1.2.3 -m request
forge-ci() {
  if [[ "$2" == login ]]; then
    printf '{"auths":{}}\n' >"$DOCKER_CONFIG/config.json"
    return 0
  fi
  rc_engine "$@"
}
`
		changelog = "echo notes >CHANGELOG.md; git add CHANGELOG.md; git commit -qm notes\n"
		merge     = "git switch -qc notes\n" + changelog + "git switch -q main; git merge -q --no-ff -m merge notes\n"
		roster    = "containers/runtime/images.json"
	)
	for _, tc := range []struct{ name, prepare, diagnostic string }{
		{"same commit", "", roster},
		{"metadata child", changelog, roster},
		{"missing request", "git tag -d release-request/v1.2.3\n", "Needed a single revision"},
		{"metadata merge", merge, "direct single-parent child"},
		{"grandchild", changelog + "git commit -qm unrelated --allow-empty\n", "direct single-parent child"},
		{"source change", "echo code >main.go; git add main.go; git commit -qm source\n", "non-metadata path"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			script := ownerCLI + setup + tc.prepare + "CI_COMMIT_SHA=$(git rev-parse HEAD)\n" + joinedScript(job["script"])
			cmd := exec.CommandContext(commandContext(t), componentBash(t), "-c", script)
			cmd.Dir = t.TempDir()
			cmd.Env = []string{
				"PATH=" + componentTools(t), "HOME=" + t.TempDir(), "GIT_CONFIG_NOSYSTEM=1", "OWNER_CLI_BINARY=" + os.Args[0],
				"CI_REGISTRY_USER=fixture", "CI_REGISTRY_PASSWORD=placeholder", "CI_COMMIT_TAG=v1.2.3",
				"RELEASE_PLATFORMS=linux/amd64", "RUNTIME_IMAGE_NAMESPACE=registry.gitlab.invalid/group/project", "COSIGN_PUBLIC_KEY=fixture",
			}
			out, err := cmd.CombinedOutput()
			require.Error(t, err)
			require.Contains(t, string(out), tc.diagnostic)
		})
	}
}

// A deliberately different pin stops the real CLI after it opens and hashes
// the relative key, before either promotion can reach a provider.
func TestGitLabRuntimePromotionKey(t *testing.T) {
	t.Parallel()

	for _, name := range []string{"Runtime promote", "Runtime promote release"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			inputs := map[string]any{
				"image-namespace":          "registry.gitlab.invalid/group/project",
				"cosign-public-key-sha256": strings.Repeat("0", 64),
			}
			if name == "Runtime promote release" {
				inputs["mode"] = "promote-release"
			}

			job := gitlabrender.Jobs(t, runtimeComponent, inputs)[name]
			dir, tmp := t.TempDir(), t.TempDir()
			evidence := filepath.Join(dir, "runtime-evidence", "base")
			require.NoError(t, os.MkdirAll(evidence, 0o700))
			require.NoError(t, os.Mkdir(filepath.Join(dir, "runtime-plan"), 0o700))

			const plan = `{"publications":[{"target":"base","repository":"registry.gitlab.invalid/group/project/base","tag":"123-1-aaaaaaaaaaaa","plan":{"images":[{"archs":"amd64"}]}}]}`

			require.NoError(t, os.WriteFile(filepath.Join(dir, "runtime-plan", "runtime-plan.json"), []byte(plan), 0o600))

			script := ownerCLI + `
git() { echo "$PARENT_SHA"; }
forge-ci() {
  if [[ "$2" == login ]]; then return 0; fi
  rc_engine "$@"
}
` + joinedScript(job["before_script"]) + "\n" + joinedScript(job["script"])
			cmd := exec.CommandContext(commandContext(t), componentBash(t), "-c", script)
			cmd.Dir = dir
			cmd.Env = []string{
				"PATH=" + componentTools(t), "TMPDIR=" + tmp, "OWNER_CLI_BINARY=" + os.Args[0],
				"CI_SERVER_URL=https://gitlab.invalid", "CI_REGISTRY_USER=fixture", "CI_REGISTRY_PASSWORD=placeholder",
				"CI_COMMIT_SHA=" + strings.Repeat("a", 40), "PARENT_SHA=" + strings.Repeat("b", 40),
				"CI_COMMIT_TAG=v1.2.3", "RUNTIME_PUBLICATION_BRANCH=main", "RUNTIME_TARGET=base",
				"RELEASE_PLATFORMS=" + job["variables"].(map[string]any)["RELEASE_PLATFORMS"].(string),
				"RUNTIME_IMAGE_NAMESPACE=registry.gitlab.invalid/group/project", "COSIGN_PUBLIC_KEY=fixture",
			}
			out, err := cmd.CombinedOutput()
			require.Error(t, err)
			require.Contains(t, string(out), "Cosign public key digest does not match expected trust root")
			require.Contains(t, string(out), fmt.Sprintf("%x", sha256.Sum256([]byte("fixture\n"))))

			for path, count := range map[string]int{dir: 2, evidence: 0, tmp: 0} {
				entries, err := os.ReadDir(path)
				require.NoError(t, err)
				require.Len(t, entries, count, "cleanup in %s", path)
			}
		})
	}
}

func TestGitLabRuntimeInputs(t *testing.T) {
	t.Parallel()

	spec := gitlabrender.InputSpec(t, runtimeComponent)
	for name, value := range map[string]string{
		"signing-method": "sigstore", "cosign-public-key-sha256": "", "release-platforms": "linux/arm64",
		"engine-package-project": "https://other.invalid/team/engine",
		"trivy-cache-dir":        "relative", "trivy-db-max-age": "48h'bad",
	} {
		require.NotEmpty(t, gitlabrender.InputProblem(spec[name], value), name)
	}

	require.NotContains(t, spec["cosign-public-key-sha256"], "default")

	for _, platforms := range []string{"linux/amd64", "linux/amd64,linux/arm64"} {
		inputs := map[string]any{"image-namespace": "registry.gitlab.invalid/group/project", "release-platforms": platforms}
		require.Empty(t, gitlabrender.Problems(t, runtimeComponent, inputs))
		jobs := gitlabrender.Jobs(t, runtimeComponent, inputs)
		checkRuntimeLayoutNeeds(t, jobs, platforms)

		for _, name := range []string{"Runtime plan", "Runtime promote release"} {
			job := jobs[name]
			require.Equal(t, platforms, job["variables"].(map[string]any)["RELEASE_PLATFORMS"], name)
			require.Contains(t, joinedScript(job["script"]), `--platforms "$RELEASE_PLATFORMS"`, name)
		}

		for _, arch := range []string{"amd64", "arm64"} {
			job := jobs["Runtime build "+arch]
			require.ElementsMatch(t, []string{"runtime-layouts/${RUNTIME_TARGET}-${RUNTIME_ARCH}/", "runtime-smoke/${RUNTIME_TARGET}-${RUNTIME_ARCH}.json"}, job["artifacts"].(map[string]any)["paths"])
			matrix := job["parallel"].(map[string]any)["matrix"].([]any)[0].(map[string]any)
			require.Equal(t, arch, matrix["RUNTIME_ARCH"])

			if arch == "arm64" {
				require.NotContains(t, matrix["RUNTIME_TARGET"], "android")
			} else {
				require.Contains(t, matrix["RUNTIME_TARGET"], "android")
			}
		}
	}
}

// Expand the target selector against the build matrix. Each layout must
// have exactly one reader, including Android in the dual-platform graph.
func checkRuntimeLayoutNeeds(t *testing.T, jobs map[string]map[string]any, platforms string) {
	t.Helper()

	matrix := func(job map[string]any) map[string]any {
		rows := job["parallel"].(map[string]any)["matrix"].([]any)
		require.Len(t, rows, 1)

		return rows[0].(map[string]any)
	}

	var builds, reads []string

	for platform := range strings.SplitSeq(platforms, ",") {
		arch := strings.TrimPrefix(platform, "linux/")
		for _, target := range matrix(jobs["Runtime build "+arch])["RUNTIME_TARGET"].([]any) {
			builds = append(builds, arch+"/"+target.(string))
		}
	}

	for _, name := range []string{"Runtime publish", "Runtime publish android"} {
		job := jobs[name]
		needs := job["needs"].([]any)
		require.Equal(t, "Runtime plan", needs[0].(map[string]any)["job"])

		for _, raw := range needs[1:] {
			need := raw.(map[string]any)
			row := matrix(need)
			arch := row["RUNTIME_ARCH"].(string)
			require.Equal(t, "Runtime build "+arch, need["job"])
			require.Equal(t, true, need["artifacts"])
			require.Equal(t, []any{"$[[ matrix.RUNTIME_TARGET ]]"}, row["RUNTIME_TARGET"])

			for _, target := range matrix(job)["RUNTIME_TARGET"].([]any) {
				reads = append(reads, arch+"/"+target.(string))
			}
		}
	}

	require.ElementsMatch(t, builds, reads)
}

func TestGitLabRuntimeEvidenceRouting(t *testing.T) {
	t.Parallel()
	jobs := gitlabrender.Jobs(t, runtimeComponent, map[string]any{"image-namespace": "registry.gitlab.invalid/group/project"})
	need := func(job string, download bool) map[string]any {
		return map[string]any{"job": job, "artifacts": download}
	}
	gate := jobs["Runtime verify plan"]
	require.NotContains(t, gate, "environment")
	require.ElementsMatch(t, []any{need("Runtime plan", true), need("Runtime publish", false), need("Runtime publish android", false)}, gate["needs"])

	for _, suffix := range []string{"", " android"} {
		publisher := "Runtime publish" + suffix

		evidence := need(publisher, true)
		if suffix == "" {
			evidence["parallel"] = map[string]any{"matrix": []any{map[string]any{"RUNTIME_TARGET": []any{"$[[ matrix.RUNTIME_TARGET ]]"}}}}
		}

		want := []any{need("Runtime verify plan", true), evidence}

		for _, stage := range []string{"Runtime sign", "Runtime promote"} {
			if stage == "Runtime promote" {
				want = append(want, need("Runtime sign", false), need("Runtime sign android", false))
			}

			job := jobs[stage+suffix]
			require.Equal(t, jobs[publisher]["parallel"], job["parallel"])
			require.ElementsMatch(t, want, job["needs"], stage+suffix)
		}
	}
}

func TestGitLabRuntimeRechecksPlanBeforeSigning(t *testing.T) {
	t.Parallel()
	jobs := gitlabrender.Jobs(t, runtimeComponent, map[string]any{"image-namespace": "registry.gitlab.invalid/group/project"})

	const (
		setup = `
set -euo pipefail
git init -q -b main
git -c user.name=Fixture -c user.email=fixture@example.invalid commit -qm source --allow-empty
CI_COMMIT_SHA=$(git rev-parse HEAD)
forge-ci() { rc_engine "$@"; }
`
		roster = "containers/runtime/images.json"
	)

	for _, change := range []string{"", "echo changed >>runtime-plan/runtime-plan.json\n"} {
		dir := t.TempDir()
		require.NoError(t, os.MkdirAll(filepath.Join(dir, "containers/runtime"), 0o700))
		require.NoError(t, os.WriteFile(filepath.Join(dir, roster), reporoot.ReadFile(t, roster), 0o600))

		script := ownerCLI + setup + joinedScript(jobs["Runtime plan"]["script"]) + "\n" + change + joinedScript(jobs["Runtime verify plan"]["script"])
		cmd := exec.CommandContext(commandContext(t), componentBash(t), "-c", script)
		cmd.Dir = dir
		cmd.Env = []string{"PATH=" + componentTools(t), "LC_ALL=C", "HOME=" + dir, "GIT_CONFIG_NOSYSTEM=1", "OWNER_CLI_BINARY=" + os.Args[0],
			"CI_COMMIT_BRANCH=main", "CI_PIPELINE_ID=123", "RUNTIME_PUBLICATION_BRANCH=main",
			"RELEASE_PLATFORMS=linux/amd64", "RUNTIME_IMAGE_NAMESPACE=registry.gitlab.invalid/group/project"}

		out, err := cmd.CombinedOutput()
		if change == "" {
			require.NoError(t, err, "%s", out)
		} else {
			require.Error(t, err)
			require.Contains(t, string(out), "runtime-plan/runtime-plan.json: FAILED")
		}
	}
}

func TestGitLabRuntimeBuildRequiresPodman(t *testing.T) {
	t.Parallel()

	for _, builder := range []string{"buildah", "kaniko"} {
		inputs := map[string]any{"image-builder": builder, "image-namespace": "registry.gitlab.invalid/group/project"}
		job := gitlabrender.Jobs(t, runtimeComponent, inputs)["Runtime build amd64"]
		cmd := exec.CommandContext(commandContext(t), componentBash(t), "-c", joinedScript(job["script"]))
		cmd.Dir = t.TempDir()
		cmd.Env = []string{"PATH=" + cmd.Dir, "CI_IMAGE_BUILDER=" + builder}
		out, err := cmd.CombinedOutput()
		require.Error(t, err, builder)
		require.Contains(t, string(out), "require Podman", builder)
	}
}

// Use the real serialized plan, package verifier, user smoke script and receipt
// validator. Podman, package transport and registry operations stay local fakes.
func TestGitLabRuntimeHandoffs(t *testing.T) {
	t.Parallel()

	const (
		namespace = "registry.gitlab.invalid/group/project"
		repo      = namespace + "/forge-ci-runtime-base"
	)

	amd, arm := "sha256:"+strings.Repeat("b", 64), "sha256:"+strings.Repeat("c", 64)
	sha := strings.Repeat("a", 40)
	in := pipeline.RuntimeImagesInput{
		AliasPolicy: "gitlab", Namespace: namespace, SourceSHA: sha, CheckedOutSHA: sha,
		RunID: "123-1", Ref: "refs/heads/main", Architectures: []string{"amd64", "arm64"},
	}
	require.NoError(t, json.Unmarshal(reporoot.ReadFile(t, "containers/runtime/images.json"), &in.Images))
	plan, err := pipeline.PlanRuntimeImages(in)
	require.NoError(t, err)
	body, err := json.Marshal(plan)
	require.NoError(t, err)

	for _, tc := range []struct {
		job, arch, failure string
	}{
		{"Runtime build amd64", "amd64", ""},
		{"Runtime build arm64", "arm64", ""},
		{"Runtime build arm64", "arm64", "corrupt"},
		{"Runtime build arm64", "arm64", "smoke"},
		{"Runtime publish", "", ""},
		{"Runtime publish", "", "stale"},
		{"Runtime publish", "", "missing"},
		{"Runtime sign", "", ""},
	} {
		t.Run(tc.job+"/"+tc.failure, func(t *testing.T) {
			t.Parallel()

			inputs := map[string]any{"image-namespace": namespace, "release-platforms": "linux/amd64,linux/arm64"}
			inputs["trivy-cache-dir"], inputs["trivy-db-max-age"] = "/opt/trivy", "48h"
			project := "group%2Fproject"
			digest := amd

			if tc.arch == "arm64" {
				digest = arm
				inputs["image-builder"] = "kaniko"
				inputs["engine-package-project"] = "group/public/engine"
				project = "group%2Fpublic%2Fengine"
			}

			jobs := gitlabrender.Jobs(t, runtimeComponent, inputs)
			dir := t.TempDir()
			write := func(name, content string) {
				path := filepath.Join(dir, name)
				require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
				require.NoError(t, os.WriteFile(path, []byte(content), 0o700))
			}
			jq, err := exec.LookPath("jq")
			require.NoError(t, err)
			require.NoError(t, os.Symlink(jq, filepath.Join(dir, "jq")))
			write("runtime-plan/runtime-plan.json", string(body))
			write("runtime-evidence/base/release-images.json", "base")

			receipt := func(arch, digest string) string {
				return fmt.Sprintf(`{"source":%q,"target":"base","arch":%q,"ref":%q}`, sha, arch, repo+"@"+digest)
			}
			if tc.job == "Runtime publish" {
				write("runtime-smoke/base-amd64.json", receipt("amd64", amd))

				switch tc.failure {
				case "stale":
					write("runtime-smoke/base-arm64.json", receipt("arm64", amd))
				case "":
					write("runtime-smoke/base-arm64.json", receipt("arm64", arm))
				}
			}

			write("scripts/ci/runtime-smoke-users.sh", string(reporoot.ReadFile(t, "scripts/ci/runtime-smoke-users.sh")))
			write("scripts/ci/runtime-smoke.sh", "")
			write("containers/runtime/Containerfile", "")
			write("podman", `#!/bin/bash
set -eu
if [[ "$CI_IMAGE_BUILDER" == buildah ]]; then
  [[ "$CONTAINERS_STORAGE_CONF" == "$TMPDIR/storage.conf" ]]
  [[ "$XDG_RUNTIME_DIR" == "$TMPDIR/run" ]]
  test -f "$CONTAINERS_STORAGE_CONF"
fi
case "$1" in
  pull) [[ "$3" == "oci:$PWD/runtime-layouts/base-$RUNTIME_ARCH/runtime-base-arch-$RUNTIME_ARCH/layout" ]]; echo local-image ;;
  image) echo 65532:0 ;;
  run)
    [[ " $* " == *" --network=none "* ]]
    [[ "$*" == *"local-image bash -s -- base "* ]]
    echo "$*" >>smoked
    [[ "$FAILURE" != smoke ]] || exit 42 ;;
  rmi) [[ "$3" == local-image ]]; touch removed ;;
  *) exit 2 ;;
esac
`)
			write(".engine/bin/lib-forge-ci.sh", string(reporoot.ReadFile(t, ".engine/bin/lib-forge-ci.sh")))
			write(".forgejo/bin/trivy-db.sh", string(reporoot.ReadFile(t, ".forgejo/bin/trivy-db.sh")))
			write("uname", "#!/bin/sh\necho "+tc.arch+"\n")
			write("git", "#!/bin/sh\necho 2026-01-02T03:04:05Z\n")
			write("curl", `#!/bin/bash
set -eu
while [[ "$1" != --output ]]; do shift; done
[[ "$4" == "https://gitlab.invalid/api/v4/projects/$EXPECTED_PROJECT/packages/generic/forge-ci/$PIN/forge-ci-linux-$RUNTIME_ARCH" ]]
cp package "$2"
`)

			const cli = "#!/bin/bash\n" + ownerCLI + `
set -eu
case "$*" in
  "container runtime-images stage-cli --arch $RUNTIME_ARCH --file $0")
    [[ "$0" == "$TMPDIR"/*/forge-ci ]]
    [[ -O "${0%/*}" ]]
    touch staged ;;
  "container setup-image-builder --image-builder buildah --require-layered-storage --install-packages=false --env-file ${0%/*}/builder.env")
    [[ "$CI_IMAGE_BUILDER" == buildah ]]
    [[ "$CI_OUTPUT" == "${0%/*}/setup.env" ]]
    echo DRIVER=overlay >"$CI_OUTPUT"
    mkdir -p "$TMPDIR/store/run"
    touch "$TMPDIR/store/storage.conf"
    printf 'CONTAINERS_STORAGE_CONF=%s/store/storage.conf\nTMPDIR=%s/store\nXDG_RUNTIME_DIR=%s/store/run\n' "$TMPDIR" "$TMPDIR" "$TMPDIR" >"${0%/*}/builder.env" ;;
  "container release-images build "*)
    test -f staged
    if [[ "$CI_IMAGE_BUILDER" == buildah ]]; then
      [[ "$CONTAINERS_STORAGE_CONF" == "$TMPDIR/storage.conf" ]]
      [[ "$XDG_RUNTIME_DIR" == "$TMPDIR/run" ]]
      test -f "$CONTAINERS_STORAGE_CONF"
    fi
    [[ "$*" == *" --arch $RUNTIME_ARCH "* ]]
    native="runtime-layouts/base-$RUNTIME_ARCH/runtime-base-arch-$RUNTIME_ARCH"
    mkdir -p "$native/layout"
    printf '{"ref":"%s"}\n' "$BUILD_REF" >"$native/runtime-base-$RUNTIME_ARCH.json" ;;
  "container login "*) [[ "$REGISTRY_USER:$REGISTRY_TOKEN" == fixture:placeholder ]] ;;
  "container release-images publish "*)
    [[ "$CI_OUTPUT" == "$TMPDIR"/*/publish.env ]]
    echo IMAGE_DIGESTS=test >"$CI_OUTPUT"
    [[ "$*" == *" --trivy-cache-dir /opt/trivy --trivy-db-max-age 48h" ]]
    printf '{"manifests":[{"platform":{"os":"linux","architecture":"amd64"},"digest":"%s"},{"platform":{"os":"linux","architecture":"arm64"},"digest":"%s"}]}\n' "$AMD" "$ARM" >runtime-evidence/base/index-runtime-base.json ;;
  "container runtime-images validate-cli "*) ;;
  "container runtime-images validate-smoke "*) rc_engine "$@" ;;
  "release provenance "*) test -f dist/release-images.json; exit 0 ;;
  "container release-images sign "*)
    [[ "$REGISTRY_USER:$REGISTRY_TOKEN" == fixture:placeholder ]]
    [[ "$*" == *" --method kms --key env://COSIGN_KEY" ]] ;;
  *) exit 2 ;;
esac
echo "$*" >>calls
`

			pin := fmt.Sprintf("%x", sha256.Sum256([]byte(cli)))
			write(".engine/bin/forge-ci-linux-"+tc.arch+".sha256", pin+"  bin/forge-ci\n")
			write("forge-ci", cli)
			write("package", cli)

			if tc.failure == "corrupt" {
				write("package", cli+"\n")
			}

			job := jobs[tc.job]
			script := joinedScript(job["before_script"]) + "\n" + joinedScript(job["script"])
			cmd := exec.CommandContext(commandContext(t), componentBash(t), "-c", script)
			cmd.Dir = dir
			cmd.Env = []string{
				"PATH=" + dir + ":" + componentTools(t), "CI_SERVER_URL=https://gitlab.invalid",
				"CI_PROJECT_PATH=group/project", "CI_COMMIT_SHA=" + sha, "TMPDIR=" + t.TempDir(),
				"CI_IMAGE_BUILDER=" + job["variables"].(map[string]any)["CI_IMAGE_BUILDER"].(string),
				"OWNER_CLI_BINARY=" + os.Args[0], "FAILURE=" + tc.failure,
				"BUILD_REF=" + repo + "@" + digest, "AMD=" + amd, "ARM=" + arm,
				"RUNTIME_TARGET=base", "RUNTIME_ARCH=" + tc.arch, "PIN=" + pin,
				"EXPECTED_PROJECT=" + project,
				"CI_REGISTRY_USER=fixture", "CI_REGISTRY_PASSWORD=placeholder",
			}
			out, err := cmd.CombinedOutput()

			require.NoFileExists(t, filepath.Join(dir, ".engine", "bin", "forge-ci"))

			switch tc.failure {
			case "corrupt":
				require.Error(t, err)
				require.Contains(t, string(out), "not the one the pinned commit records")
				require.NoFileExists(t, filepath.Join(dir, "calls"))

				return
			case "smoke":
				require.Error(t, err)
				require.Equal(t, 42, cmd.ProcessState.ExitCode(), "%s", out)
				require.NoFileExists(t, filepath.Join(dir, "runtime-smoke", "base-arm64.json"))
				require.FileExists(t, filepath.Join(dir, "removed"))

				return
			case "stale":
				require.Error(t, err)
				require.Contains(t, string(out), "base/arm64 does not match its successful smoke receipt")

				return
			case "missing":
				require.Error(t, err)
				require.Contains(t, string(out), "base-arm64.json")

				return
			}

			require.NoError(t, err, "%s", out)
			calls, err := os.ReadFile(filepath.Join(dir, "calls"))
			require.NoError(t, err)
			require.Contains(t, string(calls), "--image-repository "+namespace+"/forge-ci-runtime-base ")
			require.Contains(t, string(calls), "--tag 123-1-aaaaaaaaaaaa ")

			switch tc.job {
			case "Runtime publish":
				require.Contains(t, string(calls), "container release-images publish ")
				require.Contains(t, string(calls), "validate-cli --arch amd64 --image-ref "+repo+"@"+amd)
				require.Contains(t, string(calls), "validate-cli --arch arm64 --image-ref "+repo+"@"+arm)
				require.Equal(t, 2, strings.Count(string(calls), "container runtime-images validate-smoke "))
			case "Runtime sign":
				require.Contains(t, string(calls), "container release-images sign ")
			default:
				require.Contains(t, string(calls), "container release-images build ")
				require.FileExists(t, filepath.Join(dir, "smoked"))
				require.FileExists(t, filepath.Join(dir, "removed"))
				got, err := os.ReadFile(filepath.Join(dir, "runtime-smoke", "base-"+tc.arch+".json"))
				require.NoError(t, err)
				require.JSONEq(t, receipt(tc.arch, digest), string(got))
			}
		})
	}
}
