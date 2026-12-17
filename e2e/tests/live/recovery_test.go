// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

//go:build live

package live_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/diggsweden/forge-ci/e2e/internal/live"
	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/v1/random"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/google/go-containerregistry/pkg/v1/remote/transport"
	"gopkg.in/yaml.v3"
)

func TestGitLabRelease_PromotionRetryAfterRegistryWrite(t *testing.T) {
	gitlabScenario(t, func(t *testing.T, d *live.GitLabDriver, _ string) {
		t.Helper()
		for _, tc := range []struct {
			name  string
			roles []string
		}{
			{"single", []string{"distroless"}}, {"multi", []string{"go", "rust"}},
		} {
			t.Run(liveCase(t, tc.name), func(t *testing.T) { retryPromotion(t, d, tc.roles, "true") })
		}
		t.Run(liveCase(t, "cancel"), func(t *testing.T) { retryPromotion(t, d, []string{"distroless"}, "cancel") })
	})
}

func retryPromotion(t *testing.T, d *live.GitLabDriver, roles []string, fault string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(workContext(t), 15*time.Minute)
	defer cancel()
	layer := publishedLayerFor(t, suite.session, d)
	repo := auxRepo(ctx, t, d, "retry")
	image := registryHost(t, d) + "/" + repo.Owner + "/" + repo.Name
	opts := scratchRegistryOptions(ctx, t, d)
	images := seedPromotions(ctx, t, image, roles, opts)
	run := interruptPromotion(ctx, t, d, repo, fault, retryWorkflow(t, layer, images))
	verifyRetryTags(ctx, t, images, opts)
	if _, err := d.RetryPromotion(ctx, repo, run, images); err != nil {
		t.Fatal(err)
	}
	verifyRetryTags(ctx, t, images, opts)
}

func interruptPromotion(ctx context.Context, t *testing.T, d *live.GitLabDriver, repo live.Repo, fault, workflow string) live.RunResult {
	t.Helper()
	if err := d.ConfigureAuth(ctx, repo, nil, map[string]string{"FIXTURE_FAIL_AFTER_PROMOTION": fault}); err != nil {
		t.Fatal(err)
	}
	trigger := live.Trigger{Kind: live.TriggerPush, BaseBranch: "main", Overlays: map[string]string{".gitlab-ci.yml": workflow}}
	head, err := d.PushTree(ctx, repo, t.TempDir(), trigger)
	if err != nil {
		t.Fatal(err)
	}
	trigger.HeadSHA = head
	var run live.RunResult
	if fault == "cancel" {
		run, err = d.CancelPromotion(ctx, repo, head)
		if err != nil {
			t.Fatalf("interrupt promotion: %v", err)
		}
	} else {
		run, err = d.WaitForRun(ctx, repo, trigger)
		if err != nil || !run.RejectedFor("fixture: registry write completed; fail before publication") {
			t.Fatalf("missing post-write failure: %v %s", err, run.WebURL)
		}
	}
	run.HeadSHA = trigger.HeadSHA
	t.Logf("commit=%s pipeline=%s", run.HeadSHA, run.WebURL)

	return run
}

func seedPromotions(ctx context.Context, t *testing.T, image string, roles []string, opts []remote.Option) []live.Promotion {
	t.Helper()
	images := make([]live.Promotion, 0, len(roles))
	for _, role := range roles {
		tag := "v0.0.1"
		if len(roles) > 1 {
			tag += "-" + role
		}
		candidate := image + ":staging-" + tag
		ref, err := name.NewTag(candidate, name.StrictValidation)
		if err != nil {
			t.Fatal(err)
		}
		img, err := random.Image(1024, 1)
		if err != nil {
			t.Fatal(err)
		}
		hash, err := img.Digest()
		if err != nil {
			t.Fatal(err)
		}
		if err = remote.Write(ref, img, opts...); err != nil {
			t.Fatal(err)
		}
		digest, err := live.ResolveOCIDigest(ctx, candidate, opts...)
		if err != nil || digest != hash.String() {
			t.Fatalf("candidate %s: %s %v", candidate, digest, err)
		}
		final := image + ":" + tag
		requireAbsentWith(ctx, t, final, opts)
		t.Logf("candidate=%s@%s final=%s", candidate, digest, final)
		images = append(images, live.Promotion{Role: role, Ref: image + "@" + digest, Digest: digest, Candidate: candidate, Final: final})
	}

	return images
}

func verifyRetryTags(ctx context.Context, t *testing.T, images []live.Promotion, opts []remote.Option) {
	t.Helper()
	for _, image := range images {
		for _, tag := range []string{image.Candidate, image.Final} {
			if got, err := live.ResolveOCIDigest(ctx, tag, opts...); err != nil || got != image.Digest {
				t.Fatalf("%s = %s want %s: %v", tag, got, image.Digest, err)
			}
		}
	}
}

func retryWorkflow(t *testing.T, layer live.PublishedLayer, images []live.Promotion) string {
	t.Helper()
	ledger, err := json.Marshal(images)
	if err != nil {
		t.Fatal(err)
	}

	return promotionWorkflow(t, layer, ledger, "")
}

func promotionWorkflow(t *testing.T, layer live.PublishedLayer, ledger []byte, stageRepo string) string {
	t.Helper()
	decoder := yaml.NewDecoder(strings.NewReader(layerFile(t, layer, "templates/release-jobs.yml")))
	var header any
	var jobs map[string]yaml.Node
	if err := decoder.Decode(&header); err != nil {
		t.Fatal(err)
	}
	if err := decoder.Decode(&jobs); err != nil {
		t.Fatal(err)
	}
	var promotion struct {
		After     []string       `yaml:"after_script"`
		Artifacts map[string]any `yaml:"artifacts"`
	}
	node := jobs["Promote: images"]
	if err := node.Decode(&promotion); err != nil || len(promotion.After) == 0 || promotion.Artifacts["when"] != "always" {
		t.Fatalf("promotion handoff missing: %v", err)
	}
	job := map[string]any{"stage": "promote", "after_script": promotion.After, "artifacts": promotion.Artifacts}
	args := "set -- --tag v0.0.1"
	if stageRepo != "" {
		job["environment"] = map[string]string{"name": live.StagePromotionScope, "action": "prepare"}
		job["variables"] = map[string]string{"FIXTURE_STAGE_REPO": stageRepo}
		args = `password=$(mktemp)
trap 'rm -f "$password"' EXIT
printf '%s' "$FIXTURE_STAGE_TOKEN" > "$password"
set -- --tag v0.0.2 --stage qa --stage-repo "$FIXTURE_STAGE_REPO" \
  --stage-registry-username "$FIXTURE_STAGE_USER" --stage-registry-password-file "$password"`
	}
	job["script"] = fmt.Sprintf(`set -euo pipefail
umask 077
curl -fsS --cacert "${CI_SERVER_TLS_CA_FILE:?}" -o forge-ci '%s/api/v4/projects/%d/packages/generic/forge-ci/%s/forge-ci-linux-amd64'
echo '%s  forge-ci' | sha256sum --check --strict
chmod 0500 forge-ci
mkdir dist
echo '%s' > dist/release-images.json
%s
printf '%%s' "$CI_REGISTRY_PASSWORD" | ./forge-ci container release-images promote \
  "$@" --server-url "$CI_SERVER_URL" --repository "$CI_PROJECT_PATH" \
  --registry "$CI_REGISTRY" --image-repository "$CI_REGISTRY_IMAGE" \
  --registry-username "$CI_REGISTRY_USER" --registry-password-file - \
  --journal "$CI_PROJECT_DIR/_release-promote/image-promotions.jsonl"
if [ "${FIXTURE_FAIL_AFTER_PROMOTION:?}" = cancel ]; then
  echo "PROMOTION_WRITTEN:${CI_COMMIT_SHA}:${CI_JOB_ID}:END"
  sleep 180
  exit 43
elif [ "$FIXTURE_FAIL_AFTER_PROMOTION" = true ]; then
  echo 'fixture: registry write completed; fail before publication'
  exit 42
fi`, layer.WebBaseURL, layer.Repo.ID, layer.EngineDigest, layer.EngineDigest, ledger, args)
	body, err := yaml.Marshal(map[string]any{
		"stages":           []string{"promote", "publish", "cleanup"},
		"default":          map[string]any{"image": goJobImage(t), "tags": layer.RunnerTags},
		"variables":        map[string]string{"GIT_STRATEGY": "empty"},
		"Promote: images":  job,
		"Publish: release": map[string]any{"stage": "publish", "script": "test -s _release-promote/image-promotions.jsonl"},
		"Publish: tidy up": map[string]any{"stage": "cleanup", "script": "true"},
	})
	if err != nil {
		t.Fatal(err)
	}

	return string(body)
}

func registryOptions(ctx context.Context) []remote.Option {
	return []remote.Option{remote.WithContext(ctx), remote.WithTransport(suite.session.HTTP().Transport), remote.WithAuthFromKeychain(authn.DefaultKeychain)}
}

func TestOfflineGitLabStageRetryWorkflow(t *testing.T) {
	root, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("FORGE_CI_TEST_SOURCE", root)
	const dest = "registry.invalid/lab/destination"
	body := promotionWorkflow(t, live.PublishedLayer{SHA: "HEAD"}, []byte("[]"), dest)
	var jobs map[string]yaml.Node
	if err := yaml.Unmarshal([]byte(body), &jobs); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"Promote: images", "Publish: release", "Publish: tidy up"} {
		var job struct {
			Environment map[string]string `yaml:"environment"`
			Variables   map[string]string `yaml:"variables"`
			Script      string            `yaml:"script"`
		}
		node := jobs[name]
		if err := node.Decode(&job); err != nil {
			t.Fatal(err)
		}
		if name != "Promote: images" {
			if job.Environment != nil || strings.Contains(job.Script, "FIXTURE_STAGE_") {
				t.Fatalf("destination grant exposed to %s", name)
			}

			continue
		}
		if job.Environment["name"] != live.StagePromotionScope || job.Environment["action"] != "prepare" ||
			job.Variables["FIXTURE_STAGE_REPO"] != dest || !strings.Contains(job.Script, `--stage qa --stage-repo "$FIXTURE_STAGE_REPO"`) {
			t.Fatal("missing scoped QA destination")
		}
		cmd := exec.CommandContext(t.Context(), "bash", "-n")
		cmd.Stdin = strings.NewReader(job.Script)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
	}
}

// Only scratch probes use the selected endpoint credential. Release jobs
// and cross-registry trials have their own publication identities.
func scratchRegistryOptions(ctx context.Context, t *testing.T, d live.ForgeDriver) []remote.Option {
	t.Helper()
	ep := endpointOf(t, d)
	if ep.OCIRegistry == nil || ep.OCIRegistry.Credential != "endpoint" {
		t.Fatal("requires endpoint-authenticated lab registry")
	}
	keychain := scratchKeychain{host: registryHost(t, d), auth: &authn.Basic{Username: ep.Credential.Username, Password: ep.Credential.Token}}

	return []remote.Option{remote.WithContext(ctx), remote.WithTransport(suite.session.HTTP().Transport), remote.WithAuthFromKeychain(keychain)}
}

type scratchKeychain struct {
	host string
	auth authn.Authenticator
}

func (k scratchKeychain) Resolve(resource authn.Resource) (authn.Authenticator, error) {
	if resource.RegistryStr() != k.host {
		return nil, live.ErrVerification
	}

	return k.auth, nil
}

func registryHost(t *testing.T, d live.ForgeDriver) string {
	t.Helper()
	ep := endpointOf(t, d)
	if ep.OCIRegistry == nil {
		t.Fatalf("no registry for %s", ep.Name)
	}

	return strings.TrimSuffix(strings.TrimPrefix(ep.OCIRegistry.BaseURL, "https://"), "/")
}

func requireAbsent(ctx context.Context, t *testing.T, image string) {
	t.Helper()
	requireAbsentWith(ctx, t, image, registryOptions(ctx))
}

func requireAbsentWith(ctx context.Context, t *testing.T, image string, opts []remote.Option) {
	t.Helper()
	_, err := live.ResolveOCIDigest(ctx, image, opts...)
	var status *transport.Error
	if !errors.As(err, &status) || status.StatusCode != http.StatusNotFound {
		t.Fatalf("expected registry 404 for %s, got %v", image, err)
	}
}

func seedPrevious(t *testing.T, image, channel string, opts []remote.Option) string {
	t.Helper()
	previous, err := random.Image(1024, 1)
	if err != nil {
		t.Fatal(err)
	}
	for _, alias := range []string{"v0.0.0", channel} {
		ref, parseErr := name.NewTag(image+":"+alias, name.StrictValidation)
		if parseErr != nil {
			t.Fatal(parseErr)
		}
		if err = remote.Write(ref, previous, opts...); err != nil {
			t.Fatal(err)
		}
	}
	digest, err := previous.Digest()
	if err != nil {
		t.Fatal(err)
	}

	return digest.String()
}

type rollbackTrial struct {
	image, previous, candidate string
	opts                       []remote.Option
}

type registryState int

const (
	staged registryState = iota
	promoted
	cleaned
)

// Read every tag, including aliases the command was never supposed to touch.
func (r rollbackTrial) snapshot(t *testing.T) map[string]string {
	t.Helper()
	repo, err := name.NewRepository(r.image, name.StrictValidation)
	if err != nil {
		t.Fatal(err)
	}
	tags, err := remote.List(repo, r.opts...)
	if err != nil {
		t.Fatalf("list %s: %v", r.image, err)
	}
	digests := make(map[string]string, len(tags))
	for _, tag := range tags {
		digest, err := live.ResolveOCIDigest(workContext(t), repo.Tag(tag).Name(), r.opts...)
		if err != nil {
			t.Fatal(err)
		}
		digests[tag] = digest
	}

	return digests
}

func (r rollbackTrial) check(t *testing.T, state registryState) map[string]string {
	t.Helper()
	tags := map[string]string{"v0.0.0": r.previous, "stable": r.previous}
	if state == cleaned {
		requireAbsentWith(workContext(t), t, r.image+":staging-v0.0.1", r.opts)
	} else {
		tags["staging-v0.0.1"] = r.candidate
	}
	if state == promoted || state == cleaned {
		tags["stable"] = r.candidate
		tags["v0.0.1"] = r.candidate
	} else {
		requireAbsentWith(workContext(t), t, r.image+":v0.0.1", r.opts)
	}
	actual := r.snapshot(t)
	for tag, want := range tags {
		if got := actual[tag]; got != want {
			t.Fatalf("%s:%s = %s, expected %s", r.image, tag, got, want)
		}
	}

	return actual
}

// Recover in a new process using only the persisted journal.
func TestRecovery_InterruptedReleaseAndRollback(t *testing.T) {
	_, drivers := openLabDrivers(t)
	for _, d := range drivers {
		ep := endpointOf(t, d)
		t.Run(liveCase(t, string(ep.Name)), func(t *testing.T) {
			ctx := workContext(t)
			host := registryHost(t, d)
			opts := scratchRegistryOptions(ctx, t, d)
			repo := auxRepo(ctx, t, d, "rollback")
			if fj, ok := d.(*live.ForgejoDriver); ok {
				guardImagePackages(ctx, t, fj, repo)
			}
			project := repo.Owner + "/" + repo.Name
			image := host + "/" + project
			candidate := image + ":staging-v0.0.1"
			final := image + ":v0.0.1"
			ref, err := name.NewTag(candidate, name.StrictValidation)
			if err != nil {
				t.Fatal(err)
			}
			// A promotion must preserve the index itself, not just one child.
			// Compare both shapes with local digests before running the CLI.
			index, err := random.Index(1024, 1, 2)
			if err != nil {
				t.Fatal(err)
			}
			want, err := index.Digest()
			if err != nil {
				t.Fatal(err)
			}
			if err = remote.WriteIndex(ref, index, opts...); err != nil {
				t.Fatal(err)
			}
			digest := want.String()
			previous := seedPrevious(t, image, "stable", opts)
			if previous == digest {
				t.Fatal("previous release and candidate must differ")
			}
			t.Logf("image=%s previous=%s candidate=%s", image, previous, digest)
			trial := rollbackTrial{image: image, previous: previous, candidate: digest, opts: opts}
			trial.check(t, staged)
			dir := t.TempDir()
			if err = os.Mkdir(filepath.Join(dir, "dist"), 0o700); err != nil {
				t.Fatal(err)
			}
			const sbom = "image-sbom-rollback.cyclonedx.json"
			if err = os.WriteFile(filepath.Join(dir, sbom), []byte(`{"bomFormat":"CycloneDX","specVersion":"1.5","version":1,"components":[]}`), 0o600); err != nil {
				t.Fatal(err)
			}
			ledger, err := json.Marshal([]map[string]any{{"role": "distroless", "ref": image + "@" + digest, "digest": digest, "candidate_tag": candidate, "final_tag": final, "moving_tags": []string{image + ":stable"}, "sbom": sbom}})
			if err != nil {
				t.Fatal(err)
			}
			if err = os.WriteFile(filepath.Join(dir, "dist", "release-images.json"), ledger, 0o600); err != nil {
				t.Fatal(err)
			}
			binary := buildLabCLI(t)
			tokenFile := filepath.Join(t.TempDir(), "registry-token")
			if err = os.WriteFile(tokenFile, []byte(ep.Credential.Token), 0o600); err != nil {
				t.Fatal(err)
			}
			journal := "promotion.jsonl"
			run := func(verb string, extra ...string) {
				t.Helper()
				args := []string{"container", "release-images", verb, "--tag", "v0.0.1",
					"--server-url", ep.WebBaseURL, "--repository", project, "--registry", host,
					"--image-repository", image, "--registry-username", ep.Credential.Username,
					"--registry-password-file", tokenFile}
				if verb != "cleanup" {
					args = append(args, "--journal", journal)
				}
				if verb != "promote" {
					args = append(args, "--provider-token-file", "-")
				}
				cmd := exec.CommandContext(ctx, binary, append(args, extra...)...)
				if verb != "promote" {
					cmd.Stdin = strings.NewReader(ep.Credential.Token)
				}
				cmd.Dir = dir
				cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + dir, "FORGE_CI_PROVIDER=" + d.Name(), "SSL_CERT_FILE=" + suite.session.CAFile()}
				if out, err := cmd.CombinedOutput(); err != nil {
					t.Fatalf("release-images %s: %v: %s", verb, err, strings.ReplaceAll(string(out), ep.Credential.Token, "[redacted]"))
				}
			}
			preview := func(state registryState, verb string, extra ...string) {
				t.Helper()
				before := trial.check(t, state)
				run(verb, extra...)
				if after := trial.check(t, state); !maps.Equal(before, after) {
					t.Fatalf("%s %v preview changed %s: before=%v after=%v", verb, extra, image, before, after)
				}
				if verb == "promote" {
					if _, err := os.Stat(filepath.Join(dir, journal)); !errors.Is(err, os.ErrNotExist) {
						t.Fatalf("expected no %s after preview: %v", journal, err)
					}
				}
			}
			preview(staged, "promote", "--stage", "release", "--dry-run")
			run("promote", "--stage", "release")
			preview(promoted, "rollback", "--dry-run")
			preview(promoted, "rollback")
			run("rollback", "--dry-run=false")
			trial.check(t, staged)

			// A second release attempt must not reuse the rolled-back journal.
			journal = "repromotion.jsonl"
			run("promote", "--stage", "release")

			// With the final tag already present, only the dev pointer should change.
			journal = "dev.jsonl"
			requireAbsentWith(ctx, t, image+":stage-dev", opts)
			preview(promoted, "promote", "--stage", "dev", "--dry-run")
			run("promote", "--stage", "dev")
			if got := trial.check(t, promoted)["stage-dev"]; got != digest {
				t.Fatalf("stage-dev = %s, expected %s", got, digest)
			}

			// Deleting by manifest instead of tag would also lose the aliases.
			preview(promoted, "cleanup", "--dry-run")
			preview(promoted, "cleanup")
			run("cleanup", "--dry-run=false")
			if got := trial.check(t, cleaned)["stage-dev"]; got != digest {
				t.Fatalf("stage-dev after cleanup = %s, expected %s", got, digest)
			}
		})
	}
}
