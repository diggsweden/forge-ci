// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

//go:build live

package live_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/diggsweden/forge-ci/e2e/internal/lanetime"
	"github.com/diggsweden/forge-ci/e2e/internal/live"
)

const releaseTag = "v0.1.0"

type releaseCase struct {
	label, fixture, kind string
	options              releaseOptions
	forge                string
	freshModule          bool
	verify               func(context.Context, *testing.T, live.ForgeDriver, live.RunResult, string)
}

func runRelease(t *testing.T, test releaseCase) {
	t.Helper()
	_, drivers := openLabDrivers(t)
	for _, driver := range drivers {
		t.Run(liveCase(t, string(endpointOf(t, driver).Name)), func(t *testing.T) {
			if test.forge != "" && driver.Name() != test.forge {
				t.Skipf("requires %s", test.forge)
			}

			if test.kind == "cargo" && driver.Name() == "forgejo" {
				for _, pair := range consumerPairs() {
					t.Run(liveCase(t, pair.name), func(t *testing.T) { runConsumerRelease(t, driver, test, pair.opts) })
				}

				return
			}
			runConsumerRelease(t, driver, test, releaseRepoOpts(driver, live.RepoOpts{}))
		})
	}
}

// Forge Lab initializes default Forgejo repositories. Ask for the explicit
// format to get an empty repository before installing disposable signing keys.
func releaseRepoOpts(driver live.ForgeDriver, opts live.RepoOpts) live.RepoOpts {
	if driver.Name() == "forgejo" && opts.ObjectFormat == "" && os.Getenv("FORGE_CI_E2E_FORGEJO_EPHEMERAL_RELEASE") == "1" {
		opts.ObjectFormat = "sha1"
	}

	return opts
}

func runConsumerRelease(t *testing.T, driver live.ForgeDriver, test releaseCase, opts live.RepoOpts) {
	t.Helper()
	result, _, bot := startConsumerRelease(t, driver, test, opts)
	final := checkConsumerRelease(t, driver, test, result, bot)
	if gl, ok := driver.(*live.GitLabDriver); ok && (fileReleaseFixture(test.kind) || imageReleaseFixture(test.kind)) {
		ctx := workContext(t)
		var err error
		if b := test.options.buildah; b != nil {
			err = gl.VerifyBuildahDelivery(ctx, result, final, releaseTag, b.runner)
		} else {
			err = gl.VerifySingleDelivery(ctx, result, final, releaseTag)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
}

func startConsumerRelease(t *testing.T, driver live.ForgeDriver, test releaseCase, opts live.RepoOpts) (live.RunResult, *live.SSHSigner, *live.SSHSigner) {
	t.Helper()
	signer, err := live.GenerateSSHSigner("forge-ci-e2e@example.invalid")
	if err != nil {
		t.Fatal(err)
	}
	artifact := "e2e-" + test.fixture
	files := buildLabOverlays(t, suite.session, driver, test.kind, artifact, signer.AllowedSigners)
	test.options.objectFormat = opts.ObjectFormat
	setup, bot := prepareRelease(t, driver, test.kind, artifact, files, test.options)
	if driver.Name() == "gitlab" && bot != nil && imageReleaseFixture(test.kind) {
		opts.Private = true
	}
	var dir string
	if test.kind == "base" {
		dir = t.TempDir() // Entire tree comes from the deployed layer's example.
	} else {
		dir = fixturePath(t, test.fixture)
	}
	ctx := workContext(t)
	var message string
	if test.kind == "cargo" {
		if bot == nil {
			requiredEnv(t, "RELEASE_SSH_PUBLIC_KEY_FILE")
		}
		message = cargoCommit
	}
	fj, _ := driver.(*live.ForgejoDriver)
	disposableBases := fj != nil && test.kind == "base" && bot != nil
	if disposableBases && opts.Private {
		t.Fatal("disposable Forgejo bases require public parent and signature reads")
	}
	var before live.PackageInventory
	result := live.RunScenario(ctx, t, driver, live.Scenario{
		Label:      test.label,
		RepoOpts:   opts,
		FixtureDir: dir,
		BeforePush: func(ctx context.Context, t *testing.T, d live.ForgeDriver, repo *live.Repo) {
			t.Helper()
			if fj != nil && test.kind == "maven" {
				prepareMaven(ctx, t, fj, *repo, files)
			}
			if disposableBases {
				before = prepareBasePublisher(ctx, t, fj, *repo)
			}
			if test.freshModule {
				prepareGoModule(t, d, *repo, files)
			}
			setup(ctx, t, d, repo)
		},
		Trigger: live.Trigger{
			Kind:           live.TriggerTag,
			InitialMessage: message,
			Workflow:       "release-workflow.yml",
			BaseBranch:     "main",
			Tag:            "release-request/" + releaseTag,
			SigningKeyPEM:  signer.PrivateKeyPEM,
			Overlays:       files,
			Timeout:        lanetime.ReleaseWait,
		},
		ReleaseTag:     releaseTag,
		RequiredAssets: signedAssets(),
	})

	if disposableBases {
		after, err := fj.OwnerInventory(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if !isolatedImagePublication(before, after, basePackageName(result.Repo)) {
			t.Fatal("expected only the base repository to gain container versions")
		}
	}

	return result, signer, bot
}

func checkConsumerRelease(t *testing.T, driver live.ForgeDriver, test releaseCase, result live.RunResult, bot *live.SSHSigner) string {
	t.Helper()
	final, _ := checkDelivery(t, driver, test, result, bot, releaseTag)

	return final
}

// tags is the complete expected history, oldest first, for this fixture.
func checkDelivery(t *testing.T, driver live.ForgeDriver, test releaseCase, result live.RunResult, bot *live.SSHSigner, tags ...string) (string, string) {
	t.Helper()
	ctx := workContext(t)
	tag := tags[len(tags)-1]
	if result.Release.TagName != tag {
		t.Fatalf("expected release %s, got %s", tag, result.Release.TagName)
	}
	payloadDir := verifySignedRelease(ctx, t, result.Release, test.payload)
	if gl, ok := driver.(*live.GitLabDriver); ok {
		checkGitLabBuild(ctx, t, gl, test, result, payloadDir)
	}
	mirror := t.TempDir()
	result.Release.Commit = checkDeliveryRefs(t, driver, result, mirror, tags)
	if bot == nil && (test.kind == "go" || test.kind == "cargo") {
		bot = provisionedReleaseSigner(t)
	}
	if bot != nil {
		checkReleaseSigner(ctx, t, mirror, result.Release.Commit, "refs/tags/"+tag, bot)
	}
	statement := readFixtureBytes(t, filepath.Join(payloadDir, "slsa-provenance.intoto.json"))
	checkSource(t, statement, releaseSource(t, driver, result), tag, result.Release.Commit)
	if test.kind == "go" {
		verifyGoCommands(t, driver, result.Repo, payloadDir, test.freshModule)
	}
	if test.kind == "cargo" {
		verifyCargoRelease(ctx, t, driver, result, payloadDir, mirror)
	}
	if test.kind == "npm" {
		git := fixtureGit(ctx, t, driver, mirror)
		before := git("show", result.HeadSHA+":package.json")
		want := strings.Replace(before, `"version": "0.0.0"`, `"version": "`+strings.TrimPrefix(tag, "v")+`"`, 1)
		if before == want || git("show", result.Release.Commit+":package.json") != want {
			t.Fatal("expected only the canary version to change in package.json")
		}
	}
	if fj, ok := driver.(*live.ForgejoDriver); ok && test.kind == "maven" {
		if found, err := fj.MavenPackage(result.Repo).Present(ctx); err != nil || !found {
			t.Fatalf("missing Maven publication: %v", err)
		}
	}
	if test.verify != nil {
		test.verify(ctx, t, driver, result, payloadDir)
	}

	return result.Release.Commit, payloadDir
}

func checkGitLabBuild(ctx context.Context, t *testing.T, gl *live.GitLabDriver, test releaseCase, result live.RunResult, dir string) {
	t.Helper()
	var buildID int64
	var err error
	if b := test.options.buildah; b != nil {
		buildID, err = gl.VerifiedBuildahReleaseBuild(ctx, result, b.runner)
	} else {
		buildID, err = gl.VerifiedReleaseBuild(ctx, result, test.kind)
	}
	if err != nil {
		t.Fatal(err)
	}
	switch test.kind {
	case "go", "cargo", "npm", "maven":
		version := strings.TrimPrefix(result.Release.TagName, "v")
		asset := map[string]string{
			"go": "e2e-go-cli", "cargo": "e2e-cargo-cli",
			"npm": "digg-e2e-npm-app-" + version + ".tgz", "maven": "e2e-maven-lib-" + version + ".jar",
		}[test.kind]
		verifyGitLabFiles(ctx, t, gl, result, buildID, dir, asset)
	case "base":
		body, err := gl.ReleaseBuildFile(ctx, result.Repo, buildID, baseInventory)
		if err != nil {
			t.Fatal(err)
		}
		checkReleaseCopy(t, dir, baseInventory, body)
	case "container":
		asset := "e2e-" + test.fixture + "-linux-amd64"
		data, err := gl.ReleaseImageContext(ctx, result.Repo, buildID, asset)
		if err != nil {
			t.Fatal(err)
		}
		checkReleaseCopy(t, dir, asset, data)
	}
}

func releaseSource(t *testing.T, d live.ForgeDriver, run live.RunResult) string {
	t.Helper()

	return endpointOf(t, d).WebBaseURL + "/" + run.Repo.Owner + "/" + run.Repo.Name
}

func checkReleaseRefs(t *testing.T, d live.ForgeDriver, run live.RunResult, mirror string) string {
	t.Helper()

	return checkDeliveryRefs(t, d, run, mirror, []string{releaseTag})
}

func checkDeliveryRefs(t *testing.T, d live.ForgeDriver, run live.RunResult, mirror string, tags []string) string {
	t.Helper()

	return cloneDeliveryRefs(t, fixtureGit(workContext(t), t, d, mirror), run, tags)
}

func cloneDeliveryRefs(t *testing.T, git func(...string) string, run live.RunResult, tags []string) string {
	t.Helper()
	git("clone", "--mirror", run.Repo.CloneURL, ".")
	tag := tags[len(tags)-1]
	requests := make([]string, 0, 2*len(tags))
	for _, version := range tags {
		requests = append(requests, "release-request/"+version)
	}
	released := git("rev-parse", "refs/tags/"+tag+"^{commit}")
	if git("rev-parse", "refs/heads/main") != released ||
		git("rev-parse", "refs/tags/release-request/"+tag+"^{commit}") != run.HeadSHA ||
		git("show", "-s", "--format=%P", released) != run.HeadSHA ||
		git("tag", "--list", "--sort=refname") != strings.Join(append(requests, tags...), "\n") {
		t.Fatal("unexpected release ancestry or request and release tags")
	}

	return released
}

func (test releaseCase) payload(name string) bool {
	switch test.kind {
	case "base":
		return name == baseInventory
	case "maven":
		return strings.HasSuffix(name, ".jar")
	case "npm":
		return strings.HasSuffix(name, ".tgz")
	case "cargo":
		return name == "e2e-cargo-cli" || name == cargoArchive
	}
	base := "e2e-" + test.fixture

	return name == base || strings.HasPrefix(name, base+"-linux-") && !strings.HasSuffix(name, ".json")
}

func TestRelease_GoCLI(t *testing.T) {
	runRelease(t, releaseCase{label: "rel-go-cli", fixture: "go-cli", kind: "go"})
}

func TestRelease_MavenLibrary(t *testing.T) {
	runRelease(t, releaseCase{label: "rel-maven-lib", fixture: "maven-lib", kind: "maven"})
}

func TestRelease_CargoAndNode(t *testing.T) {
	for _, tc := range []releaseCase{
		{label: "rel-cargo-cli", fixture: "cargo-cli", kind: "cargo"},
		{label: "rel-npm-app", fixture: "npm-app", kind: "npm"},
	} {
		t.Run(liveCase(t, tc.fixture), func(t *testing.T) { runRelease(t, tc) })
	}
}
