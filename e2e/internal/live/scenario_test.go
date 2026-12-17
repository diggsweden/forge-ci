// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package live_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/diggsweden/forge-ci/e2e/internal/live"
)

type fakeDriver struct {
	name          string
	conclusion    string
	details       string
	missingTag    string
	cleaned       bool
	configured    bool
	releaseAssets []live.ReleaseAsset
	lookups       int
}

func (f *fakeDriver) Name() string                    { return f.name }
func (f *fakeDriver) Preflight(context.Context) error { return nil }

func (f *fakeDriver) CreateScratchRepo(_ context.Context, label string, _ live.RepoOpts) (live.Repo, error) {
	return live.Repo{Owner: "forgeci", Name: "fci-" + label, ID: 42, CloneURL: "https://forge.invalid/forgeci/fci-" + label + ".git"}, nil
}

func (f *fakeDriver) ConfigureAuth(_ context.Context, _ live.Repo, _, _ map[string]string) error {
	f.configured = true

	return nil
}

func (f *fakeDriver) PushTree(_ context.Context, _ live.Repo, _ string, _ live.Trigger) (string, error) {
	return "0123456789abcdef0123456789abcdef01234567", nil
}

func (f *fakeDriver) WaitForRun(_ context.Context, _ live.Repo, _ live.Trigger) (live.RunResult, error) {
	return live.RunResult{ID: "1", Status: "completed", Conclusion: f.conclusion, Details: f.details, WebURL: "https://forge.invalid/run/1"}, nil
}

func (f *fakeDriver) FetchRelease(_ context.Context, _ live.Repo, tag string) (live.Release, error) {
	f.lookups++
	if f.conclusion == "failure" {
		f.missingTag = tag

		return live.Release{}, live.ErrReleaseNotFound
	}

	return live.Release{TagName: tag, Assets: f.releaseAssets}, nil
}

func (f *fakeDriver) Cleanup(_ context.Context, _ live.Repo) error {
	f.cleaned = true

	return nil
}

func TestFailureMarkersLimitForgejoReleaseDiagnostics(t *testing.T) {
	const version = "--- job Prepare: version (java, maven) (failure)"
	bump := live.RunResult{Details: version + " ---\n" + `list artifact "release-changelog" files: private-url: HTTP 404`}
	if got := bump.FailureMarkers(); got != "known trace markers: "+version+`, list artifact "release-changelog" files:, HTTP 404` {
		t.Fatalf("version diagnostics: %s", got)
	}
	run := live.RunResult{Details: "--- job Prepare: version plan (failure) ---\n" +
		"cannot fetch layer helpers private-url\n--- job private-name (failure) ---\nprivate-value"}
	if got := run.FailureMarkers(); got != "known trace markers: --- job Prepare: version plan (failure), cannot fetch layer helpers" {
		t.Fatal("expected only the fixed release job and diagnostic")
	}
	run.Details = "--- job Promote: images (failure) ---\nartifact \"build-dist\" entry \"private-path\": download artifact entry: private-url: unexpected EOF"
	if got := run.FailureMarkers(); got != "known trace markers: --- job Promote: images (failure), download artifact entry:, unexpected EOF" {
		t.Fatal("expected only the promotion job, download stage and transport diagnostic")
	}
	run.Details = "--- job build-cli (failure) ---\ngo: private-module@v1.0.0: module lookup disabled by GOPROXY=off"
	if got := run.FailureMarkers(); got != "known trace markers: --- job build-cli (failure), module lookup disabled by GOPROXY=off" {
		t.Fatal("expected the runtime job and module lookup failure without the module coordinate")
	}
}

func TestFailureMarkersOnlyIdentifyFinalOverlayOperation(t *testing.T) {
	const retry = "trying overlay without a forced mount_program"
	const final = "overlay without a forced mount_program failed: buildah "
	for _, operation := range []string{"bud", "rmi", "info"} {
		run := live.RunResult{Details: retry + ": buildah bud: exit status 1\n" +
			final + operation + ": exit status 125: private-path"}
		if got := run.FailureMarkers(); got != "known trace markers: "+retry+", "+final+operation+":" {
			t.Fatalf("unexpected overlay retry diagnostics: %s", got)
		}
	}
}

func TestChangelogFailureMarkers(t *testing.T) {
	run := live.RunResult{Details: "Installing git-cliff 2.14.2 (amd64)...\nrender-changelog: fetch origin private-branch: private-url"}
	if got := run.FailureMarkers(); got != "known trace markers: Installing git-cliff, render-changelog: fetch" {
		t.Fatal("expected only renderer and failing stage")
	}
}

func TestFailureMarkersLimitGitLabBaseDiagnostics(t *testing.T) {
	t.Parallel()

	run := live.RunResult{Details: "--- job Images: base sign and promote (tools+debug) (failed) ---\n" +
		"base images verify: final base tag exists but does not have the expected signature and attestation: private-ref\n" +
		"--- job Images: base publish (private-stage) (failed) ---\nprivate-value\n" +
		"--- job Build: release files (failed) ---\nERROR: /private/_release-bases/tools.json must be a regular file, not absent or a link."}
	const want = "known trace markers: --- job Build: release files (failed), --- job Images: base sign and promote (tools+debug) (failed), " +
		"final base tag exists but does not have the expected signature and attestation, must be a regular file, not absent or a link."
	if run.FailureMarkers() != want {
		t.Fatal("expected only fixed GitLab job, verification and handoff diagnostics")
	}
}

func TestRunScenario_SuccessAndCleanup(t *testing.T) {
	t.Parallel()

	driver := &fakeDriver{
		name:       "forgejo",
		conclusion: "success",
		releaseAssets: []live.ReleaseAsset{
			{Name: "checksums.txt"},
			{Name: "checksums.txt.bundle"},
		},
	}

	t.Run("run", func(t *testing.T) {
		res := live.RunScenario(t.Context(), t, driver, live.Scenario{
			Label:          "go-cli",
			FixtureDir:     t.TempDir(),
			Vars:           map[string]string{"EXAMPLE": "1"},
			Trigger:        live.Trigger{Kind: live.TriggerTag, Tag: "release-request/v1.0.0"},
			ReleaseTag:     "v1.0.0",
			RequiredAssets: []string{"checksums.txt", "checksums.txt.bundle"},
		})
		if driver.lookups != 1 || res.Release.TagName != "v1.0.0" || len(res.Release.Assets) != 2 {
			t.Fatal("expected a single validated release snapshot")
		}
		if !res.Succeeded() {
			t.Fatalf("expected success, got %+v", res)
		}
	})

	if !driver.configured {
		t.Fatal("expected ConfigureAuth to be called")
	}

	if !driver.cleaned {
		t.Fatal("expected Cleanup to run via t.Cleanup")
	}
}

func TestRunScenario_ExpectFailure(t *testing.T) {
	t.Parallel()

	driver := &fakeDriver{name: "forgejo", conclusion: "failure", details: "error: request denied"}

	res := live.RunScenario(t.Context(), t, driver, live.Scenario{
		Label:           "tampered-request",
		FixtureDir:      t.TempDir(),
		Trigger:         live.Trigger{Kind: live.TriggerTag, Tag: "release-request/v1.0.0"},
		RejectionReason: "request denied",
	})
	if res.Succeeded() || driver.missingTag != "v1.0.0" {
		t.Fatal("expected rejection and lookup of final release tag")
	}
}

func TestRefusedPushChecksSideEffectsBeforeCleanup(t *testing.T) {
	driver := &fakeDriver{name: "forgejo", conclusion: "failure", details: "missing credential"}
	checked := false
	t.Run("refused", func(t *testing.T) {
		run := live.RunScenario(t.Context(), t, driver, live.Scenario{
			Trigger:         live.Trigger{Kind: live.TriggerPush},
			RejectionReason: "missing credential",
		})
		checked = run.Repo.ID == 42 && run.HeadSHA != "" && !driver.cleaned
	})
	if !checked || !driver.cleaned || driver.lookups != 0 {
		t.Fatal("expected side-effect checks and cleanup without an empty-tag lookup")
	}
}

func TestRejectionRequiresFailureAndEvidence(t *testing.T) {
	t.Parallel()

	for _, result := range []live.RunResult{
		{Conclusion: "failure", Details: "runner unavailable"},
		{Conclusion: "failure"},
		{Conclusion: "cancelled", Details: "request denied"},
		{Conclusion: "success", Details: "request denied"},
	} {
		if result.RejectedFor("request denied") || result.RejectedFor("") {
			t.Errorf("accepted unrelated result: %+v", result)
		}
	}
}

func TestVerifyFileSHA256(t *testing.T) {
	t.Parallel()

	p := filepath.Join(t.TempDir(), "artifact.txt")
	if err := os.WriteFile(p, []byte("hello\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	const want = "5891b5b522d5df086d0ff0b110fbd9d21bb4fc7163af34d08286a2e846f6be03"
	if err := live.VerifyFileSHA256(p, want); err != nil {
		t.Fatalf("unexpected mismatch: %v", err)
	}

	if err := live.VerifyFileSHA256(p, "0000000000000000000000000000000000000000000000000000000000000000"); err == nil {
		t.Fatal("expected mismatch error")
	}
}

func TestConfigFromEnv_Defaults(t *testing.T) {
	t.Setenv("LAB_TARGETS_FILE", "")
	t.Setenv("LAB_ENDPOINTS", "")

	cfg, err := live.ConfigFromEnv()
	if err != nil {
		t.Fatalf("ConfigFromEnv: %v", err)
	}

	if cfg.Account != live.DefaultAccount || cfg.Namespace != live.DefaultNamespace {
		t.Fatalf("unexpected defaults: %+v", cfg)
	}
}

func TestGenerateSSHSignerAndWorkflowOverlays(t *testing.T) {
	t.Parallel()

	signer, err := live.GenerateSSHSigner("e2e-bot@example.invalid")
	if err != nil {
		t.Fatalf("GenerateSSHSigner: %v", err)
	}

	if signer.PrivateKeyPEM == "" || signer.AllowedSigners == "" {
		t.Fatal("expected non-empty private key and allowed_signers")
	}

	for _, forge := range []string{"forgejo", "github", "gitlab"} {
		overlays, ovErr := live.RenderWorkflowOverlays(live.WorkflowSpec{
			Forge:          forge,
			LayerRepo:      "diggsweden/forge-ci",
			EngineRef:      "0123456789abcdef0123456789abcdef01234567",
			ProjectType:    "go",
			ArtifactName:   "e2e-go-cli",
			AllowedSigners: signer.AllowedSigners,
		})
		if ovErr != nil {
			t.Fatalf("RenderWorkflowOverlays(%s): %v", forge, ovErr)
		}

		if _, ok := overlays[".forge-ci/artifacts.yml"]; !ok {
			t.Errorf("%s: missing .forge-ci/artifacts.yml", forge)
		}

		if _, ok := overlays[".forge-ci/allowed_signers"]; !ok {
			t.Errorf("%s: missing .forge-ci/allowed_signers", forge)
		}
	}
}
