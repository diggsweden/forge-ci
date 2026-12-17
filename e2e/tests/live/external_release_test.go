// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

//go:build live

package live_test

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/diggsweden/forge-ci/e2e/internal/live"
)

func TestRelease_ExternalConsumer(t *testing.T) {
	runExternalRelease(t, live.StableFiles)
}

func TestForgejoRelease_ExternalDraft(t *testing.T) {
	runExternalRelease(t, live.DraftFiles)
}

func TestForgejoRelease_ExternalPrerelease(t *testing.T) {
	runExternalRelease(t, live.PrereleaseFiles)
}

func TestRelease_ExternalNPM(t *testing.T) {
	runExternalRelease(t, live.NPMPackages)
}

func TestRelease_ExternalDistro(t *testing.T) {
	runExternalRelease(t, live.DistroPackages)
}

func runExternalRelease(t *testing.T, mode live.FileReleaseMode) {
	t.Helper()
	if os.Getenv("FORGE_CI_E2E_EXTERNAL_RELEASE") != "1" {
		t.Skip("requires explicit external consumer release admission")
	}
	if os.Getenv("FORGE_CI_E2E_GITLAB_EPHEMERAL_RELEASE") != "" {
		t.Fatal("external consumers require independent provisioning")
	}
	packages := os.Getenv("FORGE_CI_E2E_EXTERNAL_PACKAGES")
	if mode == live.NPMPackages || mode == live.DistroPackages {
		if packages != string(mode) {
			t.Skipf("requires explicit EXTERNAL_PACKAGES=%s admission", mode)
		}
	} else if packages != "" {
		t.Skip("package admission selects only the matching package trial")
	}
	source, private := reviewedConsumer(t)
	if mode == live.DraftFiles && !private {
		t.Fatal("draft delivery requires a private consumer for authenticated asset readback")
	}
	var command string
	if profile := os.Getenv("FORGE_CI_E2E_EXTERNAL_GO_ASSETS"); profile != "" {
		if profile != "dual-linux-cdx" || packages != "" {
			t.Fatal("EXTERNAL_GO_ASSETS requires dual-linux-cdx and a Go file release")
		}
		command = source.DualLinuxGoName(t)
	}
	bot := provisionedReleaseSigner(t)
	requiredEnv(t, "PROVISION_RELEASE")
	_, drivers := openLabDrivers(t)
	for _, driver := range drivers {
		t.Run(liveCase(t, string(endpointOf(t, driver).Name)), func(t *testing.T) {
			if (mode == live.DraftFiles || mode == live.PrereleaseFiles) && driver.Name() != "forgejo" {
				t.Skip("requires Forgejo release options")
			}
			externalRelease(t, driver, source, private, bot, mode, command)
		})
	}
}

func externalRelease(t *testing.T, d live.ForgeDriver, source live.ExternalConsumer, private bool, bot *live.SSHSigner, mode live.FileReleaseMode, command string) {
	t.Helper()
	ctx := workContext(t)
	layer := publishedLayerFor(t, suite.session, d)
	requester, err := live.GenerateSSHSigner("requester@example.invalid")
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{".forge-ci/allowed_signers": requester.AllowedSigners}
	kind := "go"
	if mode == live.NPMPackages {
		kind = "npm"
	}
	setup, _ := prepareRelease(t, d, kind, "consumer", files, releaseOptions{external: true})
	if mode == live.DistroPackages {
		requireDistroKey(t)
	}
	c := source.StageFileRelease(t, d, layer, files, mode)
	var review externalReview
	if gl, ok := d.(*live.GitLabDriver); ok {
		review.consumer = c.ReleaseReview(t, layer, consumerImage(t), os.Getenv("FORGE_CI_E2E_NANOLINTER_IMAGE"))
		requireConsumerReporter(t, review.consumer)
		if mode == live.DistroPackages || review.consumer.Policy != "" {
			setup = review.setup(gl, layer, requester.AllowedSigners, kind, mode)
		}
	}
	repo := live.NewScratchRepo(ctx, t, d, "external-release", c.RepoOpts(private))
	dir := admitExternalRelease(t, d, &repo, c, layer, setup)
	tag := releaseTag
	if mode == live.PrereleaseFiles {
		tag += "-rc.1"
	}
	before := beforeExternalPackages(t, d, repo, c.Packages, mode)
	request := pushVersionRequest(t, d, dir, requester, tag)
	run := lifecycleRun(t, d, repo, c.Main, live.Trigger{Kind: live.TriggerTag, BaseBranch: "main", Tag: "release-request/" + tag, Workflow: c.Workflow})
	checkExternalPackages(t, d, repo, c.Packages, mode, before)
	run.Release = live.VerifyReleaseAssets(ctx, t, d, repo, tag, signedAssets())
	mirror := t.TempDir()
	final := checkDeliveryRefs(t, d, run, mirror, []string{tag})
	checkReleaseSigner(ctx, t, mirror, final, "refs/tags/"+tag, bot)
	checkExternalRequest(ctx, t, d, mirror, tag, request, c.Main, requester.AllowedSigners)
	switch provider := d.(type) {
	case *live.GitLabDriver:
		if mode == live.NPMPackages {
			err = provider.VerifyConsumerNPMJobs(ctx, run)
		} else {
			_, err = provider.VerifiedReleaseBuild(ctx, run, kind)
		}
		if err != nil {
			t.Fatal(err)
		}
		if err := provider.VerifySingleDelivery(ctx, run, final, tag); err != nil {
			t.Fatal(err)
		}
	case *live.ForgejoDriver:
		if err := provider.VerifyOnlyRun(ctx, run); err != nil {
			t.Fatal(err)
		}
		if err := provider.VerifyOnlyRelease(ctx, repo, tag); err != nil {
			t.Fatal(err)
		}
		jobs, err := provider.ReleaseJobs(ctx, run, layer.RunnerTags, "Build: release files")
		if err != nil || !slices.Contains(jobs.Tasks, "Publish: release") ||
			mode == live.NPMPackages && (!slices.Contains(jobs.Tasks, "Check: packages") || !slices.Contains(jobs.Tasks, "Publish: package")) ||
			mode == live.DistroPackages && !slices.Contains(jobs.Tasks, "Publish: packages") ||
			run.Release.Draft == nil || *run.Release.Draft != (mode == live.DraftFiles) ||
			run.Release.Prerelease == nil || *run.Release.Prerelease != (mode == live.PrereleaseFiles) {
			t.Fatalf("expected a successful build and %s delivery: %v", mode, err)
		}
	}
	verified := checkExternalFiles(t, d, run, final, mode, len(c.Packages))
	if command != "" {
		if err := checkDualLinuxGoAssets(os.DirFS(verified), command, goBuildBundle(run)); err != nil {
			t.Fatal(err)
		}
	}
	if gl, ok := d.(*live.GitLabDriver); ok && review.consumer.Policy != "" {
		review.check(t, gl, repo, layer, final, private)
	}
}

func admitExternalRelease(t *testing.T, d live.ForgeDriver, repo *live.Repo, c live.ExternalConsumer, layer live.PublishedLayer, setup releaseSetup) string {
	t.Helper()
	ctx := workContext(t)
	driver, ok := d.(externalReleaseDriver)
	if !ok {
		t.Fatal("missing external release driver")
	}
	if err := driver.PushFileRelease(ctx, *repo, c); err != nil {
		t.Fatal(err)
	}
	if err := driver.VerifyDevelopmentRefs(ctx, *repo, map[string]string{"main": c.Main}); err != nil {
		t.Fatal(err)
	}
	t.Logf("consumer=%s staged=%s layer=%s@%s", requiredEnv(t, "CONSUMER_SHA"), c.Main, layer.OwnerRepo, layer.SHA)
	setExternalReleaseInputs(t, c)
	setup(ctx, t, d, repo)
	dir := t.TempDir()
	git := fixtureGit(ctx, t, d, dir)
	git("clone", "--no-checkout", "--branch", "main", repo.CloneURL, ".")
	if git("rev-parse", "HEAD") != c.Main || git("show", "-s", "--format=%P", "HEAD") != "" ||
		git("tag", "--list") != "" {
		t.Fatal("consumer changed during admission")
	}

	return dir
}

// These describe the staged request to the operator, not an approval.
// In particular, the external-go hook also handles distro publication.
func setExternalReleaseInputs(t *testing.T, c live.ExternalConsumer) {
	t.Helper()
	switch c.ReleaseMode {
	case live.StableFiles, live.DraftFiles, live.PrereleaseFiles, live.DistroPackages, live.NPMPackages:
		t.Setenv("FORGE_CI_E2E_RELEASE_MODE", string(c.ReleaseMode))
		t.Setenv("FORGE_CI_E2E_STAGED_COMMIT", c.Main)
	default:
		t.Fatal("missing or unsupported staged release mode")
	}
}

func TestOfflineExternalReleaseInputs(t *testing.T) {
	t.Setenv("FORGE_CI_E2E_RELEASE_MODE", "stable")
	t.Setenv("FORGE_CI_E2E_STAGED_COMMIT", strings.Repeat("a", 40))
	staged := live.ExternalConsumer{Main: strings.Repeat("b", 64), ReleaseMode: live.DistroPackages}
	setExternalReleaseInputs(t, staged)
	if os.Getenv("FORGE_CI_E2E_RELEASE_MODE") != "distro" || os.Getenv("FORGE_CI_E2E_STAGED_COMMIT") != staged.Main {
		t.Fatal("ambient stable request overrode the staged distro request")
	}
}

func checkExternalRequest(ctx context.Context, t *testing.T, d live.ForgeDriver, mirror, tag, request, main, signers string) {
	t.Helper()
	read := fixtureGit(ctx, t, d, mirror)
	if read("rev-parse", "refs/tags/release-request/"+tag) != request ||
		read("show", main+":.forge-ci/allowed_signers") != strings.TrimSpace(signers) ||
		read("for-each-ref", "--format=%(refname)", "refs/heads") != "refs/heads/main" {
		t.Fatal("release changed the signed request or added branches")
	}
	allowed := filepath.Join(mirror, "request-signers")
	if err := os.WriteFile(allowed, []byte(signers), 0o600); err != nil {
		t.Fatal(err)
	}
	read("-c", "gpg.ssh.allowedSignersFile="+allowed, "verify-tag", "refs/tags/release-request/"+tag)
}

type externalReleaseDriver interface {
	PushFileRelease(ctx context.Context, repo live.Repo, consumer live.ExternalConsumer) error
	VerifyDevelopmentRefs(ctx context.Context, repo live.Repo, refs map[string]string) error
}

func checkExternalFiles(t *testing.T, d live.ForgeDriver, run live.RunResult, final string, mode live.FileReleaseMode, packages int) string {
	t.Helper()
	ctx := workContext(t)
	payload := func(name string) bool {
		return !slices.Contains(signedAssets(), name) && !strings.HasSuffix(name, ".sigstore.json") &&
			(mode != live.DistroPackages || !strings.HasSuffix(name, ".sig"))
	}
	dir := verifySignedRelease(ctx, t, run.Release, payload)
	checkSource(t, readFixtureBytes(t, filepath.Join(dir, "slsa-provenance.intoto.json")), releaseSource(t, d, run), run.Release.TagName, final)
	if mode == live.DistroPackages {
		run.Release = verifyDistroFiles(t, run.Release, dir, d.Name() == "forgejo")
	}
	var subjects []string
	hasProduct := mode == live.DistroPackages
	tarballs := 0
	for _, asset := range run.Release.Assets {
		if !payload(asset.Name) {
			continue
		}
		subjects = append(subjects, asset.Name)
		if strings.HasSuffix(asset.Name, ".tgz") {
			tarballs++
		}
		hasProduct = hasProduct || !strings.HasSuffix(asset.Name, "-sboms.tar.gz")
	}
	if mode == live.NPMPackages && tarballs != packages {
		t.Fatalf("release delivered %d tarballs for %d npm packages", tarballs, packages)
	}
	if !hasProduct {
		t.Fatal("consumer delivered no product")
	}
	verifyFileSignatures(ctx, t, run.Release, dir, subjects)

	return dir
}
