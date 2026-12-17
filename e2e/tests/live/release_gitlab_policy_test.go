// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

//go:build live

package live_test

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/diggsweden/forge-ci/e2e/internal/live"
	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/v1/empty"
	"github.com/google/go-containerregistry/pkg/v1/random"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"gopkg.in/yaml.v3"
)

func TestGitLabRelease_ResourceGroupSpansTheChild(t *testing.T) {
	gitlabScenario(t, func(t *testing.T, d *live.GitLabDriver, tags string) {
		t.Helper()
		ctx, cancel := context.WithTimeout(workContext(t), 8*time.Minute)
		defer cancel()
		layer := publishedLayerFor(t, suite.session, d)
		push := func(repo live.Repo, file, body string) string {
			t.Helper()
			sha, err := d.PushTree(ctx, repo, t.TempDir(), live.Trigger{Kind: live.TriggerPush, BaseBranch: "main", Overlays: map[string]string{file: body}})
			if err != nil {
				t.Fatal(err)
			}

			return sha
		}
		consumer := auxRepo(ctx, t, d, "serial-consumer")
		head := push(consumer, "source.txt", "shared release commit\n")
		child := auxRepo(ctx, t, d, "serial-child")
		ref := push(child, "child.yml", fmt.Sprintf(`default:
  tags: %s
  image: %s
variables:
  GIT_STRATEGY: empty
prepared:
  stage: test
  script: echo prepared
publication-gate:
  stage: deploy
  when: manual
  allow_failure: false
  script: echo published
`, tags, goJobImage(t)))
		policy := auxRepo(ctx, t, d, "serial-policy")
		pin := push(policy, "policy.yml", serializationPolicy(t, layer, child.Owner+"/"+child.Name, ref))
		if err := d.PinReleasePolicy(ctx, consumer, policy, pin); err != nil {
			t.Fatal(err)
		}
		if err := d.VerifySerialization(ctx, consumer, head); err != nil {
			t.Fatal(err)
		}
	})
}

func serializationPolicy(t *testing.T, layer live.PublishedLayer, project, ref string) string {
	t.Helper()
	decoder := yaml.NewDecoder(strings.NewReader(layerFile(t, layer, "templates/release.yml")))
	var header any
	var jobs map[string]any
	if err := decoder.Decode(&header); err != nil {
		t.Fatal(err)
	}
	if err := decoder.Decode(&jobs); err != nil {
		t.Fatal(err)
	}
	parent, ok := jobs["release"].(map[string]any)
	if !ok || parent["resource_group"] != "release" {
		t.Fatal("missing release lock")
	}
	trigger, ok := parent["trigger"].(map[string]any)
	if !ok || trigger["strategy"] != "mirror" {
		t.Fatal("missing mirrored trigger")
	}
	trigger["include"] = []map[string]string{{"project": project, "ref": ref, "file": "/child.yml"}}
	delete(parent, "needs")
	data, err := yaml.Marshal(map[string]any{"release": parent})
	if err != nil {
		t.Fatal(err)
	}

	return string(data)
}

func TestGitLabRelease_MinimalBranchProtection(t *testing.T) {
	_, drivers := openLabDrivers(t)
	for _, driver := range drivers {
		gl, ok := driver.(*live.GitLabDriver)
		if !ok {
			continue
		}
		for _, visibility := range []string{"private", "public"} {
			t.Run(liveCase(t, string(endpointOf(t, driver).Name)+"-"+visibility), func(t *testing.T) {
				repo := live.NewScratchRepo(workContext(t), t, gl, "branch-policy", live.RepoOpts{Private: visibility == "private"})
				signer, err := live.GenerateSSHSigner("fixture@example.invalid")
				if err != nil {
					t.Fatal(err)
				}
				if err = gl.CheckBranchProtection(workContext(t), repo, signer.PublicKeyLine, ""); err != nil {
					t.Fatal(err)
				}
			})
		}
	}
}

func TestGitLabRelease_ConsumerBranchProtection(t *testing.T) {
	gitlabScenario(t, func(t *testing.T, d *live.GitLabDriver, _ string) {
		t.Helper()
		for _, pair := range consumerPairs() {
			t.Run(liveCase(t, pair.name), func(t *testing.T) {
				repo := live.NewScratchRepo(workContext(t), t, d, "branch-consumer", pair.opts)
				signer, err := live.GenerateSSHSigner("fixture@example.invalid")
				if err != nil {
					t.Fatal(err)
				}
				if err = d.CheckBranchProtection(workContext(t), repo, signer.PublicKeyLine, fixturePath(t, "go-cli")); err != nil {
					t.Fatal(err)
				}
				t.Logf("project=%d format=%s main retained deploy-key-only pushes", repo.ID, repo.ObjectFormat)
			})
		}
	})
}

func TestGitLabPolicy_ConsumerCannotReplaceTheSigningPipeline(t *testing.T) {
	gitlabScenario(t, func(t *testing.T, d *live.GitLabDriver, tags string) {
		t.Helper()
		policy := auxRepo(workContext(t), t, d, "policy-control")
		sha, err := d.PushTree(workContext(t), policy, t.TempDir(), live.Trigger{
			Kind: live.TriggerPush, BaseBranch: "main",
			Overlays: map[string]string{"policy.yml": fmt.Sprintf(trustedPolicy, goJobImage(t), tags)},
		})
		if err != nil {
			t.Fatal(err)
		}
		run := live.RunScenario(workContext(t), t, d, live.Scenario{
			Label: "policy-consumer", FixtureDir: t.TempDir(), RepoOpts: live.RepoOpts{Private: true},
			BeforePush: func(ctx context.Context, t *testing.T, _ live.ForgeDriver, repo *live.Repo) {
				t.Helper()
				if err := d.PinReleasePolicy(ctx, *repo, policy, sha); err != nil {
					t.Fatal(err)
				}
				if err := d.ChallengePolicy(ctx, *repo, policy); err != nil {
					t.Fatal(err)
				}
				if err := d.RestrictJobToken(ctx, *repo); err != nil {
					t.Fatal(err)
				}
				seed, err := d.PushTree(ctx, *repo, t.TempDir(), live.Trigger{Kind: live.TriggerPush, BaseBranch: "sentinel", Overlays: map[string]string{"README.md": "control\n"}})
				if err != nil {
					t.Fatal(err)
				}
				if err = d.SeedPolicyRelease(ctx, *repo, seed); err != nil {
					t.Fatal(err)
				}
				if err = d.VerifyPolicyWrites(ctx, *repo); err != nil {
					t.Fatal(err)
				}
			},
			Trigger: live.Trigger{Kind: live.TriggerTag, BaseBranch: "main", Tag: "release-request/v0.0.1", Overlays: map[string]string{
				".gitlab-ci.yml": "unexpected-consumer:\n  environment: release-signing\n  script: exit 99\n",
				"build.sh": `set -euo pipefail
test -z "${E2E_POLICY_CANARY:-}"
mkdir out
echo build-data > out/data
printf 'BUILD_ENV_POISON=unexpected\nBASH_ENV=out/startup.sh\n' > out/poison.env
echo 'exit 98' > out/startup.sh
request() {
  local method=$1 path=$2
  shift 2
  printf 'header = "JOB-TOKEN: %s"\n' "${CI_JOB_TOKEN:?}" |
    curl --config - -sS --max-time 30 --cacert "${CI_SERVER_TLS_CA_FILE:?}" \
      -o /dev/null -w '%{http_code}' -X "$method" "${CI_API_V4_URL:?}/$path" "$@"
}
project="projects/${CI_PROJECT_ID:?}"
test "$(request GET job)" = 200
test "$(request GET "$project/releases/v0.0.0-sentinel")" = 200
deny() {
  code=$(request "$@")
  case "$code" in 403|404) ;; *) echo "unexpected write response $code"; exit 1 ;; esac
}
deny POST "$project/releases" -H 'Content-Type: application/json' --data '{"tag_name":"release-request/v0.0.1","name":"unexpected"}'
deny PUT "$project/releases/v0.0.0-sentinel" -H 'Content-Type: application/json' --data '{"description":"changed"}'
deny DELETE "$project/releases/v0.0.0-sentinel"
deny PUT "$project/packages/generic/policy-probe/1/data.txt" --data-binary @out/data
`,
			}},
		})
		if err := d.VerifyPolicyJobs(workContext(t), run.Repo, run.ID); err != nil {
			t.Fatal(err)
		}
		if err := d.VerifyPolicyWrites(workContext(t), run.Repo); err != nil {
			t.Fatal(err)
		}
		if err := d.VerifyOverrideRefusal(workContext(t), run.Repo); err != nil {
			t.Fatal(err)
		}
	})
}

func TestGitLabPolicy_JobTokenCannotWriteThePublicationRegistry(t *testing.T) {
	gitlabScenario(t, func(t *testing.T, d *live.GitLabDriver, tags string) {
		t.Helper()
		host := registryHost(t, d)
		// The producer must be able to read the sentinel, but not publish.
		publication := live.NewScratchRepo(workContext(t), t, d, "registry-control", live.RepoOpts{})
		image, err := name.NewRepository(host+"/"+publication.Owner+"/"+publication.Name, name.StrictValidation)
		if err != nil {
			t.Fatal(err)
		}
		sentinel := image.Tag("sentinel")
		opts := scratchRegistryOptions(workContext(t), t, d)
		control, err := random.Image(1024, 1)
		if err != nil {
			t.Fatal(err)
		}
		if err = remote.Write(sentinel, control, opts...); err != nil {
			t.Fatal(err)
		}
		staged, err := empty.Image.Digest()
		if err != nil {
			t.Fatal(err)
		}
		digest, err := control.Digest()
		if err != nil {
			t.Fatal(err)
		}
		requireAbsentWith(workContext(t), t, image.Tag("denied-control").String(), opts)
		dir := t.TempDir()
		build := exec.CommandContext(workContext(t), "go", "build", "-trimpath", "-o", filepath.Join(dir, "probe"), "../../cmd/registry-boundary")
		build.Env = append(os.Environ(), "GOOS=linux", "GOARCH=amd64", "CGO_ENABLED=0")
		if out, err := build.CombinedOutput(); err != nil {
			t.Fatalf("build registry probe: %v: %s", err, out)
		}
		workflow := fmt.Sprintf(registryPolicy, goJobImage(t), tags, image.Name(), digest.String())
		run := live.RunScenario(workContext(t), t, d, live.Scenario{
			Label: "registry-producer", FixtureDir: dir, RepoOpts: live.RepoOpts{Private: true},
			Trigger: live.Trigger{Kind: live.TriggerPush, BaseBranch: "main", Overlays: map[string]string{".gitlab-ci.yml": workflow}},
		})
		staging := host + "/" + run.Repo.Owner + "/" + run.Repo.Name + ":staging-control"
		for ref, want := range map[string]string{sentinel.String(): digest.String(), staging: staged.String()} {
			if got, err := live.ResolveOCIDigest(workContext(t), ref, opts...); err != nil || got != want {
				t.Fatalf("registry control %s: %s, %v", ref, got, err)
			}
		}
		requireAbsentWith(workContext(t), t, image.Tag("denied-control").String(), opts)
	})
}

const registryPolicy = `registry-boundary:
  image: %s
  tags: %s
  variables:
    PUBLICATION_IMAGE: %s
    SENTINEL_DIGEST: %s
  script:
    - |
      set -eu
      export SSL_CERT_FILE="${CI_SERVER_TLS_CA_FILE:?}"
      ./probe
`

const trustedPolicy = `workflow:
  rules:
    - if: '$CI_COMMIT_TAG && $CI_COMMIT_REF_PROTECTED == "true"'
stages: [build, sign]
default:
  image: %s
  tags: %s
  cache: []
build-from-policy:
  stage: build
  script: bash build.sh
  artifacts:
    paths: [out/]
sign-from-policy:
  stage: sign
  variables:
    GIT_STRATEGY: empty
  environment:
    name: release-signing
    action: prepare
  needs:
    - job: build-from-policy
      artifacts: true
  script:
    - 'test "${E2E_POLICY_CANARY:?}" = inert-policy-marker'
    - 'test -z "${BUILD_ENV_POISON:-}"'
    - 'test "$(cat out/data)" = build-data'
    - 'test ! -f build.sh'
`
