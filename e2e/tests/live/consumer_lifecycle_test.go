// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

//go:build live

package live_test

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/diggsweden/forge-ci/e2e/internal/lanetime"
	"github.com/diggsweden/forge-ci/e2e/internal/live"
	"github.com/google/go-containerregistry/pkg/v1/remote"
)

func TestConsumer_Lifecycle(t *testing.T) {
	_, drivers := openLabDrivers(t)
	for _, d := range drivers {
		t.Run(liveCase(t, string(endpointOf(t, d).Name)), func(t *testing.T) {
			for _, pair := range consumerPairs() {
				t.Run(liveCase(t, pair.name), func(t *testing.T) {
					consumerLifecycle(t, d, pair.opts)
				})
			}
		})
	}
}

type linkedPublisher struct {
	private  bool
	user     string
	password []byte
	registry []remote.Option
}

func lifecycleOptions(t *testing.T, d live.ForgeDriver, opts live.RepoOpts, review string) releaseOptions {
	t.Helper()
	options := releaseOptions{reviewPolicy: review, objectFormat: opts.ObjectFormat}
	if mode := os.Getenv("FORGE_CI_E2E_FORGEJO_EPHEMERAL_RELEASE"); mode != "" {
		if d.Name() != "forgejo" || mode != "1" || os.Getenv("FORGE_CI_E2E_GITLAB_EPHEMERAL_RELEASE") != "" ||
			os.Getenv("FORGE_CI_E2E_PROVISION_RELEASE") != "" {
			t.Fatal("disposable Forgejo lifecycle requires only Forgejo release provisioning")
		}
		requiredEnv(t, "PACKAGE_PUBLISHER")

		return options
	}
	if os.Getenv("FORGE_CI_E2E_GITLAB_EPHEMERAL_RELEASE") == "" {
		requiredEnv(t, "PROVISION_RELEASE")

		return options
	}
	if d.Name() != "gitlab" || os.Getenv("FORGE_CI_E2E_GITLAB_EPHEMERAL_RELEASE") != "1" ||
		os.Getenv("FORGE_CI_E2E_GITLAB_PROJECT_PUBLISHER") != "1" || review == "" {
		t.Fatal("disposable linked delivery requires GitLab, a pinned review policy and the project publisher")
	}
	options.linkedPublisher = &linkedPublisher{private: opts.Private}

	return options
}

func consumerLifecycle(t *testing.T, d live.ForgeDriver, opts live.RepoOpts) {
	t.Helper()
	ctx := workContext(t)
	requester, err := live.GenerateSSHSigner("requester@example.invalid")
	if err != nil {
		t.Fatal(err)
	}
	files := buildLabOverlays(t, suite.session, d, "go", "e2e-go-cli", requester.AllowedSigners)
	options := lifecycleOptions(t, d, opts, files[".gitlab-ci.yml"])
	setup, keys := prepareReleaseWithKeys(t, d, "go", "e2e-go-cli", files, options)
	bot := keys.bot
	if bot == nil {
		bot = provisionedReleaseSigner(t)
	}
	spec := consumerPR(t, files)
	spec.Label, spec.RepoOpts = "lifecycle", opts
	spec.Trigger.Branch = "snapshot-check"
	platforms := "linux/amd64"
	if fj, ok := d.(*live.ForgejoDriver); ok {
		platforms += ",linux/arm64"
		spec.BeforePush = lifecycleCaller(t, fj, spec.Trigger.HeadChanges)
	} else {
		spec.BeforePush = setup
	}
	change := spec.Trigger.HeadChanges
	change[".forge-ci/snapshot.yml"] = snapshotOverlays(platforms)[".forge-ci/artifacts.yml"]
	change["Containerfile"] = string(readFixtureBytes(t, fixturePath(t, "container-app/Containerfile")))
	change["greeting.txt"] = "reviewed service snapshot\n"
	var review live.RunResult
	var registry []remote.Option
	if fj, ok := d.(*live.ForgejoDriver); ok {
		review = forgejoLifecycleReview(t, fj, spec, setup, keys)
	} else if gl, ok := d.(*live.GitLabDriver); ok {
		review = live.RunScenario(ctx, t, d, spec)
		if err := gl.VerifyLifecycleReview(ctx, review); err != nil {
			t.Fatal(err)
		}
		if publisher := options.linkedPublisher; publisher != nil {
			gl.ConfigureLinkedSnapshot(ctx, t, review.Repo, publisher.private, publisher.user, publisher.password)
			registry = publisher.registry
		}
	}
	if keys.bot == nil {
		provisionRelease(ctx, t, d, review.Repo, "snapshot")
	}
	spec.Trigger.HeadSHA = review.HeadSHA
	dir, merge := mergeReviewed(t, d, review.Repo, spec.Trigger)
	snapshot := lifecycleRun(t, d, review.Repo, merge, live.Trigger{Kind: live.TriggerPush, BaseBranch: "main", Workflow: "snapshot.yml"})
	checkLifecycleSnapshot(t, d, snapshot, review.HeadSHA, registry)
	if _, err := d.FetchRelease(ctx, review.Repo, releaseTag); !errors.Is(err, live.ErrReleaseNotFound) {
		t.Fatalf("expected no publication before request: %v", err)
	}
	if fj, ok := d.(*live.ForgejoDriver); ok && keys.bot != nil {
		if err := fj.ProvisionLinkedReleaseKeys(ctx, review, snapshot, keys.bot, keys.encrypted, keys.password); err != nil {
			t.Fatal(err)
		}
	}
	request := pushReviewedRequest(t, d, dir, requester)
	release := lifecycleRun(t, d, review.Repo, merge, live.Trigger{Kind: live.TriggerTag, BaseBranch: "main", Tag: "release-request/" + releaseTag, Workflow: "release-workflow.yml"})
	release.Release = live.VerifyReleaseAssets(ctx, t, d, release.Repo, releaseTag, signedAssets())
	final := checkConsumerRelease(t, d, releaseCase{kind: "go", fixture: "go-cli"}, release, bot)
	checkLifecycleHistory(t, d, review, snapshot, release, request, final, requester)
}

func forgejoLifecycleReview(t *testing.T, fj *live.ForgejoDriver, spec live.Scenario, setup releaseSetup, keys releaseKeys) live.RunResult {
	t.Helper()
	ctx := workContext(t)
	layer := publishedLayerFor(t, suite.session, fj)
	review := runUnpublished(t, fj, spec)
	if err := fj.VerifyQualityGate(ctx, review, layer.RunnerTags, false); err != nil {
		t.Fatal(err)
	}
	if keys.bot == nil {
		setup(ctx, t, fj, &review.Repo)

		return review
	}
	if err := fj.ConfigureLinkedSnapshot(ctx, review, requiredEnv(t, "PACKAGE_PUBLISHER")); err != nil {
		t.Fatal(err)
	}
	vars := forgejoReleaseVars(layer, review.Repo, keys.public)
	vars["RELEASE_REGISTRY_USER"] = review.Repo.Owner
	if err := fj.ConfigureAuth(ctx, review.Repo, nil, vars); err != nil {
		t.Fatal(err)
	}

	return review
}

func lifecycleCaller(t *testing.T, fj *live.ForgejoDriver, changes map[string]string) releaseSetup {
	t.Helper()
	layer := publishedLayerFor(t, suite.session, fj)
	arm, ok := endpointOf(t, fj).Runners.Ordinary("linux/arm64")
	if !ok {
		t.Fatal("service snapshot requires arm64")
	}
	template := layerFile(t, layer, "examples/go-service/forgejo/release-snapshot-workflow.yml")

	return func(ctx context.Context, t *testing.T, _ live.ForgeDriver, repo *live.Repo) {
		t.Helper()
		guardImagePackages(ctx, t, fj, *repo)
		changes[".forgejo/workflows/snapshot.yml"] = strings.NewReplacer(
			"branches-ignore: [main]", "branches: [main]",
			"branch: ${{ forgejo.ref_name }}", "branch: snapshot-check\n      artifacts-config: .forge-ci/snapshot.yml",
			"OWNER/forge-ci", layer.OwnerRepo, "PIN_FORGE_CI_SHA", layer.SHA,
			"REGISTRY/OWNER/go-build@sha256:PIN_GO_BUILD_DIGEST", pinnedImage(t, "GO_IMAGE"),
			"REGISTRY/OWNER/APP", registryHost(t, fj)+"/"+repo.Owner+"/"+repo.Name,
		).Replace(template)
		vars := map[string]string{"CI_RUNNER_LABEL_ARM64": labelsJSON(arm.Tags)}
		if os.Getenv("FORGE_CI_E2E_FORGEJO_EPHEMERAL_RELEASE") == "" {
			vars["RELEASE_REGISTRY_USER"] = requiredEnv(t, "REGISTRY_USERNAME")
		}
		if err := fj.ConfigureAuth(ctx, *repo, nil, vars); err != nil {
			t.Fatal(err)
		}
	}
}

// All three paths are pinned together before the first push. The seed of
// main has an all-zero previous SHA and must never publish a snapshot.
func (in releaseInputs) lifecyclePolicy(ctx context.Context, t *testing.T, gl *live.GitLabDriver, repo live.Repo, release string) string {
	t.Helper()
	builder := pinnedImage(t, "KANIKO_IMAGE")
	if publisher := in.linkedPublisher; publisher != nil {
		publisher.user, publisher.password = gl.LinkedPublisher(ctx, t, repo, publisher.private)
		publisher.registry = projectRegistryOptions(ctx, t, gl, publisher.user, publisher.password)
		t.Cleanup(func() { clear(publisher.password) })
		builder = gitlabSnapshotBuilder(ctx, t, in.layer, in.registry+"/"+repo.Owner+"/"+repo.Name, builder, publisher.registry...)
	}
	snapshot := snapshotPolicy(t, in.layer, in.registry, repo, in.image, builder, live.BuildTags(gl.Endpoint(), "container"))
	include := func(body, rule string) string {
		t.Helper()
		_, component, ok := strings.Cut(body, "include:\n")
		if !ok || strings.Count(component, "  - component: ") != 1 {
			t.Fatal("expected one pinned component")
		}

		return component + "    rules:\n      - if: '" + rule + "'\n"
	}

	return release + include(in.reviewPolicy, `$CI_PIPELINE_SOURCE == "merge_request_event"`) +
		include(snapshot+"      artifacts-config: .forge-ci/snapshot.yml\n", `$CI_PIPELINE_SOURCE == "push" && $CI_COMMIT_BRANCH == "main" && $CI_COMMIT_BEFORE_SHA !~ /^0+$/`)
}

func lifecycleRun(t *testing.T, d live.ForgeDriver, repo live.Repo, merge string, trigger live.Trigger) live.RunResult {
	t.Helper()
	trigger.HeadSHA, trigger.Timeout = merge, lanetime.ReleaseWait
	run, err := d.WaitForRun(workContext(t), repo, trigger)
	if err != nil {
		t.Fatal(err)
	}
	run.HeadSHA, run.Repo = merge, repo
	t.Logf("%s run=%s %s", trigger.Workflow, run.ID, run.WebURL)
	if !run.Succeeded() {
		t.Fatalf("failed %s: %s", trigger.Workflow, run.FailureMarkers())
	}

	return run
}

func checkLifecycleSnapshot(t *testing.T, d live.ForgeDriver, run live.RunResult, head string, registry []remote.Option) {
	t.Helper()
	switch driver := d.(type) {
	case *live.ForgejoDriver:
		checkForgejoImageSnapshot(t, driver, run, head)
	case *live.GitLabDriver:
		out, err := driver.Snapshot(workContext(t), run.Repo, run, head, "Snapshot: publish "+snapshotApp,
			"Snapshot: context", "Snapshot: artifact "+snapshotApp, "Snapshot: build "+snapshotApp+" amd64")
		if err != nil {
			t.Fatal(err)
		}
		if registry == nil {
			registry = registryOptions(workContext(t))
		}
		verifySnapshotImages(t, driver, run.Repo, head, out, []string{"linux/amd64"}, nil, registry...)
	default:
		t.Fatal("missing snapshot reader")
	}
}

func checkLifecycleHistory(t *testing.T, d live.ForgeDriver, review, snapshot, release live.RunResult, request, final string, signer *live.SSHSigner) {
	t.Helper()
	dir := t.TempDir()
	git := fixtureGit(workContext(t), t, d, dir)
	git("clone", "--mirror", release.Repo.CloneURL, ".")
	tag := "refs/tags/release-request/" + releaseTag
	if git("for-each-ref", "--format=%(refname)", "refs/heads") != "refs/heads/main\nrefs/heads/snapshot-check" ||
		git("rev-parse", "refs/heads/main") != final || git("rev-parse", "refs/heads/snapshot-check") != review.HeadSHA ||
		git("rev-parse", tag) != request || git("rev-parse", tag+"^{commit}") != snapshot.HeadSHA {
		t.Fatal("delivery changed the reviewed branch or request")
	}
	allowed := dir + "/request-signers"
	if err := os.WriteFile(allowed, []byte(signer.AllowedSigners), 0o600); err != nil {
		t.Fatal(err)
	}
	git("-c", "gpg.ssh.allowedSignersFile="+allowed, "verify-tag", tag)
	if err := live.VerifyLifecycle(workContext(t), d, review, snapshot, release, final); err != nil {
		t.Fatal(err)
	}
}
