// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

//go:build live

package live_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/diggsweden/forge-ci/e2e/internal/live"
	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"gopkg.in/yaml.v3"
)

func TestGitLabRelease_ConsumerInterruptedRecovery(t *testing.T) {
	gitlabScenario(t, recoverCandidate)
}

func recoverCandidate(t *testing.T, d *live.GitLabDriver, tags string) {
	t.Helper()
	if os.Getenv("FORGE_CI_E2E_GITLAB_EPHEMERAL_RELEASE") != "1" {
		t.Fatal("candidate recovery requires disposable GitLab release keys")
	}
	ctx, cancel := context.WithTimeout(workContext(t), 40*time.Minute)
	defer cancel()
	binary := buildLabCLIContext(ctx, t)
	requester, err := live.GenerateSSHSigner("requester@example.invalid")
	if err != nil {
		t.Fatal(err)
	}
	test := releaseCase{fixture: "release-service", kind: "container", verify: verifyContainer}
	files := buildLabOverlays(t, suite.session, d, test.kind, "e2e-"+test.fixture, requester.AllowedSigners)
	publication := auxRepo(ctx, t, d, "publication")
	setup, bot := prepareRelease(t, d, test.kind, "e2e-"+test.fixture, files, releaseOptions{
		releaseComponent: candidateComponent(ctx, t, d, publishedLayerFor(t, suite.session, d), tags),
		publicationRepo:  &publication,
	})
	repo := auxRepo(ctx, t, d, "candidate")
	setup(ctx, t, d, &repo)

	host := registryHost(t, d) + "/"
	source := host + strings.ToLower(repo.Owner+"/"+repo.Name)
	dest := host + repo.PublicationProject + "/" + repo.Name
	previous := seedPriorRelease(ctx, t, d, publication, dest)
	user, reader := d.ProjectReader(ctx, t, repo)
	sourceOpts := projectRegistryOptions(ctx, t, d, user, reader)
	clear(reader)
	destOpts := registryOptions(ctx) // setup installed the publication reader.
	check := func(opts []remote.Option, ref, want string) {
		t.Helper()
		if got, readErr := live.ResolveOCIDigest(ctx, ref, opts...); readErr != nil || got != want {
			t.Fatalf("%s = %s want %s: %v", ref, got, want, readErr)
		}
	}
	check(destOpts, dest+":v0.0.0", previous)
	check(destOpts, dest+":latest", previous)
	trigger := live.Trigger{Kind: live.TriggerTag, BaseBranch: "main", Tag: "release-request/" + releaseTag,
		SigningKeyPEM: requester.PrivateKeyPEM, Overlays: files}
	trigger.HeadSHA, err = d.PushTree(ctx, repo, fixturePath(t, test.fixture), trigger)
	if err != nil {
		t.Fatal(err)
	}
	stop, err := d.WaitCandidate(ctx, repo, trigger)
	if err != nil {
		t.Fatal(err)
	}
	receipt, err := d.CandidateReceipt(ctx, stop)
	if err != nil {
		t.Fatal(err)
	}
	validateCandidateReceipt(ctx, t, binary, receipt)
	candidate, latest, err := recoveryDigests(receipt, source, previous)
	if err != nil {
		t.Fatal(err)
	}
	check(sourceOpts, source+":staging-"+releaseTag, candidate)
	requireAbsentWith(ctx, t, source+":"+releaseTag, sourceOpts)
	refs := captureInterruptedRefs(t, ctx, d, stop.Parent, requester, bot)
	t.Logf("request=%s parent=%s child=%d checkpoint=%d candidate=%s prepared=%s", trigger.HeadSHA, stop.Parent.ID, stop.Child, stop.Job, candidate, refs.prepared)
	stop, err = d.CancelCandidate(ctx, stop, trigger)
	if err != nil {
		t.Fatal(err)
	}
	check(sourceOpts, source+":staging-"+releaseTag, candidate)
	requireAbsentWith(ctx, t, source+":"+releaseTag, sourceOpts)
	requireAbsentWith(ctx, t, dest+":"+releaseTag, destOpts)
	check(destOpts, dest+":v0.0.0", previous)
	check(destOpts, dest+":latest", previous)

	if err = d.RetryCandidate(ctx, stop); err != nil {
		t.Fatal(err)
	}
	if again, err := d.CandidateReceipt(ctx, stop); err != nil || !bytes.Equal(again, receipt) {
		t.Fatalf("original publisher receipt changed or disappeared: %v", err)
	}
	check(destOpts, dest+":"+releaseTag, candidate)
	check(destOpts, dest+":v0.0.0", previous)
	check(destOpts, dest+":latest", latest)
	result := stop.Parent
	result.Release = live.VerifyReleaseAssets(ctx, t, d, repo, releaseTag, signedAssets())
	final := checkConsumerRelease(t, d, test, result, bot)
	refs.checkRetry(t, final)
	if err := d.VerifyReleaseRetryHistory(ctx, stop.InterruptedRelease, final, releaseTag); err != nil {
		t.Fatal(err)
	}
}

// Exercise the public ledger admission contract on the exact bytes that
// signing will consume, before projecting just the registry identities.
func validateCandidateReceipt(ctx context.Context, t *testing.T, binary string, receipt []byte) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "release-images.json"), receipt, 0o600); err != nil {
		t.Fatal(err)
	}
	// #nosec G702 -- locally built CLI, fixed arguments.
	cmd := exec.CommandContext(ctx, binary, "--provider", "local", "container", "ledger", "validate", "--ledger", "release-images.json", "--tag", releaseTag)
	cmd.Dir, cmd.Env = dir, []string{"HOME=" + dir}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("admit candidate receipt: %v: %s", err, out)
	}
}

func seedPriorRelease(ctx context.Context, t *testing.T, d *live.GitLabDriver, publication live.Repo, dest string) string {
	t.Helper()
	user, writer := d.ProjectPublisher(ctx, t, publication)
	defer clear(writer)

	return seedPrevious(t, dest, "latest", projectRegistryOptions(ctx, t, d, user, writer))
}

// Only the policy receipt can authorize a change to the seeded latest tag.
func recoveryDigests(receipt []byte, source, previous string) (string, string, error) {
	var entries []struct {
		live.Promotion
		Kind   string   `json:"image_kind"`
		Moving []string `json:"moving_tags"`
	}
	if err := json.Unmarshal(receipt, &entries); err != nil || len(entries) != 1 {
		return "", "", fmt.Errorf("expected a single release image: %w", live.ErrVerification)
	}
	entry := entries[0]
	if _, err := name.NewDigest(entry.Ref, name.StrictValidation); err != nil || entry.Ref != source+"@"+entry.Digest ||
		entry.Kind != "release" || entry.Candidate != source+":staging-"+releaseTag || entry.Final != source+":"+releaseTag || entry.Digest == previous {
		return "", "", fmt.Errorf("unexpected candidate identity: %w", live.ErrVerification)
	}
	aliases := []string{source + ":v0.1", source + ":v0"}
	switch {
	case slices.Equal(entry.Moving, aliases):
		return entry.Digest, previous, nil
	case slices.Equal(entry.Moving, append(aliases, source+":latest")):
		return entry.Digest, entry.Digest, nil
	default:
		return "", "", fmt.Errorf("unexpected moving tags %v: %w", entry.Moving, live.ErrVerification)
	}
}

func candidateComponent(ctx context.Context, t *testing.T, d *live.GitLabDriver, layer live.PublishedLayer, tags string) string {
	t.Helper()
	component := auxRepo(ctx, t, d, "checkpoint")
	project := component.Owner + "/" + component.Name
	parent := candidateParent(ctx, t, layer, project)
	gate := candidateGate(tags, pinnedImage(t, "PROBE_IMAGE"))
	sha, err := d.PushTree(ctx, component, t.TempDir(), live.Trigger{Kind: live.TriggerPush, BaseBranch: "main",
		Overlays: map[string]string{"templates/release.yml": parent, "checkpoint.yml": gate}})
	if err != nil {
		t.Fatal(err)
	}
	original := layer.Host + "/" + layer.OwnerRepo + "/release@" + layer.SHA
	wrapper := layer.Host + "/" + project + "/release@" + sha
	t.Logf("checkpoint component=%s engine=%s", wrapper, original)

	return wrapper
}

// Keep both real child includes and their inputs verbatim. The wrapper's own
// SHA pins only the extra child policy, never the engine or release jobs.
func candidateParent(ctx context.Context, t *testing.T, layer live.PublishedLayer, project string) string {
	t.Helper()
	parent := readLayerFile(ctx, t, layer, "templates/release.yml")
	parent = strings.NewReplacer("$[[ component.sha ]]", layer.SHA, "$[[ component.reference ]]", layer.SHA).Replace(parent)
	const plan = "      - artifact: _release-plan/release-families.yml\n        job: \"Check: release plan\"\n"
	if strings.Count(parent, plan) != 1 {
		t.Fatal("review the release child includes before adding the candidate checkpoint")
	}
	extra := "      - project: " + project + "\n        ref: $[[ component.sha ]]\n        file: /checkpoint.yml\n"

	return strings.Replace(parent, plan, plan+extra, 1)
}

func candidateGate(tags, image string) string {
	return fmt.Sprintf(`%q:
  stage: sign
  image: {name: %q, entrypoint: [""]}
  tags: %s
  variables: {GIT_STRATEGY: empty}
  needs:
    - {job: "Images: publish", artifacts: false}
  script:
    - |
      set -eu
      if [ -z "${FIXTURE_RETRY_OF:-}" ]; then
        echo "CANDIDATE_READY:${CI_COMMIT_SHA}:${CI_JOB_ID}:END"
        sleep 1200
        exit 1
      fi
      echo "CANDIDATE_RETRIED:${CI_COMMIT_SHA}:${FIXTURE_RETRY_OF}:${CI_JOB_ID}:END"
"Sign: files and images":
  needs:
    - {job: "Images: publish", artifacts: true}
    - {job: %q, artifacts: false}
`, live.CandidateCheckpoint, image, tags, live.CandidateCheckpoint)
}

func TestOfflineGitLabCandidate_Policy(t *testing.T) {
	root, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("FORGE_CI_TEST_SOURCE", root)
	parent := candidateParent(t.Context(), t, live.PublishedLayer{SHA: "HEAD"}, "lab/gate")
	decoder := yaml.NewDecoder(strings.NewReader(parent))
	var header any
	var jobs struct {
		Release struct {
			Trigger struct {
				Strategy string `yaml:"strategy"`
				Include  []struct {
					Project  string         `yaml:"project"`
					Ref      string         `yaml:"ref"`
					File     string         `yaml:"file"`
					Artifact string         `yaml:"artifact"`
					Job      string         `yaml:"job"`
					Inputs   map[string]any `yaml:"inputs"`
				} `yaml:"include"`
			} `yaml:"trigger"`
		} `yaml:"release"`
	}
	if err := decoder.Decode(&header); err != nil {
		t.Fatal(err)
	}
	if err := decoder.Decode(&jobs); err != nil {
		t.Fatal(err)
	}
	trigger := jobs.Release.Trigger
	includes := trigger.Include
	if trigger.Strategy != "mirror" || len(includes) != 3 ||
		includes[0].File != "/templates/release-jobs.yml" || includes[0].Ref != "HEAD" ||
		includes[0].Inputs["forge-ci-sha"] != "HEAD" || includes[0].Inputs["engine-reference"] != "HEAD" ||
		includes[1].Artifact != "_release-plan/release-families.yml" || includes[1].Job != "Check: release plan" ||
		includes[2].Project != "lab/gate" || includes[2].Ref != "$[[ component.sha ]]" || includes[2].File != "/checkpoint.yml" {
		t.Fatal("checkpoint changed the pinned release or generated child jobs")
	}
	type need struct {
		Job       string `yaml:"job"`
		Artifacts bool   `yaml:"artifacts"`
	}
	var extension map[string]struct {
		Needs  []need   `yaml:"needs"`
		Script []string `yaml:"script"`
	}
	if err := yaml.Unmarshal([]byte(candidateGate(`["ordinary"]`, "registry.invalid/probe")), &extension); err != nil {
		t.Fatal(err)
	}
	signer := extension["Sign: files and images"]
	gate := extension[live.CandidateCheckpoint]
	if len(extension) != 2 || len(signer.Script) != 0 || len(gate.Script) != 1 ||
		!slices.Equal(gate.Needs, []need{{"Images: publish", false}}) ||
		!slices.Equal(signer.Needs, []need{{"Images: publish", true}, {live.CandidateCheckpoint, false}}) {
		t.Fatal("checkpoint must gate the real signer without replacing its handoff")
	}
}

func TestOfflineGitLabCandidate_Receipt(t *testing.T) {
	t.Parallel()
	const source = "registry.invalid/lab/service"
	digest := "sha256:" + strings.Repeat("a", 64)
	previous := "sha256:" + strings.Repeat("b", 64)
	entry := fmt.Sprintf(`{"image_kind":"release","digest":%q,"ref":%q,"candidate_tag":%q,"final_tag":%q,"moving_tags":[%q,%q]}`,
		digest, source+"@"+digest, source+":staging-v0.1.0", source+":v0.1.0", source+":v0.1", source+":v0")
	for _, tc := range []struct {
		name, body, latest string
	}{
		{"retain_latest", entry, previous},
		{"promote_latest", strings.Replace(entry, "]", `,"`+source+`:latest"]`, 1), digest},
		{"two_images", entry + "," + entry, ""},
		{"wrong_repository", strings.Replace(entry, source, source+"-other", 1), ""},
		{"wrong_digest", strings.Replace(entry, digest, previous, 1), ""},
		{"wrong_candidate", strings.Replace(entry, "staging-", "other-", 1), ""},
		{"wrong_kind", strings.Replace(entry, `"release"`, `"snapshot"`, 1), ""},
		{"wrong_alias", strings.Replace(entry, `:v0"`, `:latest"`, 1), ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, latest, err := recoveryDigests([]byte("["+tc.body+"]"), source, previous)
			if tc.latest == "" {
				if err == nil {
					t.Fatal("accepted foreign receipt")
				}

				return
			}
			if err != nil || got != digest || latest != tc.latest {
				t.Fatalf("digest=%s latest=%s: %v", got, latest, err)
			}
		})
	}
}
