// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package live

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/diggsweden/forge-ci/e2e/internal/lanetime"
)

// Scenario declaratively describes one end-to-end live test case.
type Scenario struct {
	Label             string
	FixtureDir        string
	RepoOpts          RepoOpts
	Secrets           map[string]string
	Vars              map[string]string
	BeforePush        func(context.Context, *testing.T, ForgeDriver, *Repo)
	Trigger           Trigger
	RejectionReason   string // required failed-job diagnostic for an expected refusal
	RejectionEvidence func(context.Context, Repo, RunResult) (string, error)
	ReleaseTag        string
	RequiredAssets    []string
}

// NewScratchRepo registers bounded cleanup against the original repository
// handle before any scenario-specific setup can fail or modify the repo.
func NewScratchRepo(ctx context.Context, t *testing.T, driver ForgeDriver, label string, opts RepoOpts) Repo {
	t.Helper()
	repo, err := driver.CreateScratchRepo(ctx, label, opts)
	if err != nil {
		t.Fatalf("[%s] create scratch repo %q: %v", driver.Name(), label, err)
	}

	var lab *labScratch
	var scratch *githubScratch
	if hosted, ok := driver.(*GitHubDriver); ok {
		scratch = &githubScratch{repoID: repo.ID, actions: hosted.client.API().Actions}
		repo.Handle = scratch
	} else {
		if _, ok := driver.(*ForgejoDriver); ok {
			repo.openedPR = new(pull)
		}
		lab = &labScratch{repo: repo}
		repo.Handle = lab
	}
	t.Cleanup(func() {
		cleanCtx, cancel := lanetime.CleanupContext(ctx, 2*time.Minute)
		defer cancel()

		if lab != nil {
			if err := lab.cleanup(t, cleanCtx, driver, t.Failed() || lanetime.Interrupted(ctx)); err != nil {
				t.Errorf("[%s] cleanup of %s/%s id=%d: %v", driver.Name(), repo.Owner, repo.Name, repo.ID, err)
			}

			return
		}
		if scratch != nil {
			if err := scratch.beforeDelete(cleanCtx, t, repo); err != nil {
				t.Errorf("[github] skipping deletion of %s/%s id=%d: %v", repo.Owner, repo.Name, repo.ID, err)

				return
			}
		}
		if cleanErr := driver.Cleanup(cleanCtx, repo); cleanErr != nil {
			t.Errorf("[%s] cleanup failed for %s/%s: %v", driver.Name(), repo.Owner, repo.Name, cleanErr)
		}
	})

	return repo
}

// RunScenario checks the expected outcome. The caller can inspect result.Repo
// until test cleanup, including after an expected refusal.
func RunScenario(ctx context.Context, t *testing.T, driver ForgeDriver, spec Scenario) RunResult {
	t.Helper()
	repo := NewScratchRepo(ctx, t, driver, spec.Label, spec.RepoOpts)
	if spec.BeforePush != nil {
		spec.BeforePush(ctx, t, driver, &repo)
	}

	if len(spec.Secrets) > 0 || len(spec.Vars) > 0 {
		if authErr := driver.ConfigureAuth(ctx, repo, spec.Secrets, spec.Vars); authErr != nil {
			t.Fatalf("[%s] configure auth on %s/%s: %v", driver.Name(), repo.Owner, repo.Name, authErr)
		}
	}

	headSHA, err := driver.PushTree(ctx, repo, spec.FixtureDir, spec.Trigger)
	if err != nil {
		t.Fatalf("[%s] push fixture %s to %s/%s: %v", driver.Name(), spec.FixtureDir, repo.Owner, repo.Name, err)
	}

	trigger := spec.Trigger
	trigger.HeadSHA = headSHA

	result, err := driver.WaitForRun(ctx, repo, trigger)
	if err != nil {
		t.Fatalf("[%s] wait for run on %s/%s: %v", driver.Name(), repo.Owner, repo.Name, err)
	}

	result.Repo = repo
	result.HeadSHA = headSHA
	t.Logf("[%s] %s/%s commit=%s run=%s %s", driver.Name(), repo.Owner, repo.Name, headSHA, result.ID, result.WebURL)

	if spec.RejectionReason != "" {
		return checkRefusal(ctx, t, driver, spec, result)
	}
	assertRunSuccess(t, driver.Name(), result)
	if spec.ReleaseTag != "" {
		result.Release = VerifyReleaseAssets(ctx, t, driver, repo, spec.ReleaseTag, spec.RequiredAssets)
	}

	return result
}

func checkRefusal(ctx context.Context, t *testing.T, driver ForgeDriver, spec Scenario, result RunResult) RunResult {
	t.Helper()
	if spec.RejectionEvidence != nil {
		evidence, err := spec.RejectionEvidence(ctx, result.Repo, result)
		if err != nil {
			t.Fatalf("[%s] rejection evidence: %v", driver.Name(), err)
		}
		result.Details = evidence
	}
	if !result.RejectedFor(spec.RejectionReason) {
		t.Fatalf("[%s] expected rejection %q, got %s (%s)", driver.Name(), spec.RejectionReason, result.Conclusion, result.WebURL)
	}
	if spec.Trigger.Kind == TriggerTag {
		tag := strings.TrimPrefix(spec.Trigger.Tag, "release-request/")
		if _, err := driver.FetchRelease(ctx, result.Repo, tag); !errors.Is(err, ErrReleaseNotFound) {
			t.Fatalf("[%s] cannot confirm absence of release %s (lookup error: %v)", driver.Name(), tag, err)
		}
	}

	return result
}

// RejectedFor requires positive evidence of the intended refusal.
func (r RunResult) RejectedFor(reason string) bool {
	return r.Conclusion == conclusionFailure && strings.TrimSpace(reason) != "" && strings.Contains(r.Details, reason)
}

type failedJobLogs struct {
	details, markers strings.Builder
}

func (logs *failedJobLogs) add(id int64, name, status, body string) {
	entry := fmt.Sprintf("--- job %s (%s) ---\n%s\n", name, status, body)
	if body == "" {
		fmt.Fprintf(&logs.markers, "job %d trace unavailable; %s\n", id, traceMarkers(entry))

		return
	}
	logs.details.WriteString(entry)
	fmt.Fprintf(&logs.markers, "job %d %s\n", id, traceMarkers(entry))
}

func (logs *failedJobLogs) attach(run *RunResult) {
	run.Details += logs.details.String()
	run.jobMarkers += logs.markers.String()
}

// FailureMarkers reports only job IDs and known literals, never surrounding trace text.
func (r RunResult) FailureMarkers() string {
	if r.jobMarkers != "" {
		return strings.TrimSpace(r.jobMarkers)
	}

	return traceMarkers(r.Details)
}

func traceMarkers(details string) string {
	return "known trace markers: " + knownTraceMarkers(details)
}

const prCheckResults = "PR check results"

func knownTraceMarkers(details string) string {
	var found []string
	for _, marker := range []string{
		"Test and build the reviewed source", "Nanolinter", prCheckResults,
		"- RELEASE_TOKEN", "- RELEASE_SSH_SIGNING_KEY", "- RELEASE_COSIGN_PRIVATE_KEY",
		"- RELEASE_COSIGN_PASSPHRASE", "- RELEASE_REGISTRY_TOKEN",
		"--- job Check: release settings (failure)", "--- job Check: release API token (failure)",
		"--- job Prepare: version plan (failure)", "--- job Prepare: changelog (failure)",
		"--- job Prepare: version (failure)", "--- job Prepare: release commit and tag (failure)",
		"--- job Prepare: version (java, maven) (failure)", "--- job Prepare: version (node, npm) (failure)",
		"--- job Prepare: version (rust, cargo) (failure)", "--- job Publish: package (failure)",
		`no artifact named "release-changelog"`, `list artifact "release-changelog" files:`,
		"--- job Build: release files (failure)", "--- job Check: signing settings (failure)",
		"--- job Build: release hand-off (failure)", "--- job Sign: files and images (failure)",
		"--- job Promote: images (failure)", "--- job Publish: release (failure)",
		"Images: plan bases", "Images: plan flavors", "Images: inventory", "jq: command not found",
		"Check: base plan", "Build: base", "Publish: unsigned base candidate", "Sign: base images",
		"Promote: base images", "Check: base images", "syft oci-dir:", "syft output ", "syft source ",
		"native base publication", "root base publication", "verify base image signature and lineage",
		"Scan and publish the unsigned candidate", "Upload the payload and its SBOMs", "Sign and attest images",
		"Verify signatures and promote base tags", "Install Syft for platform inventories", "Download the staged layouts",
		`no artifact named "build-dist"`, `list artifact "build-dist" files:`, "download artifact entry:",
		"sign-publish-context:", "validate dist:", "digest mismatch across job boundary",
		"connection refused", "connection reset by peer", "context deadline exceeded", "unexpected EOF",
		"--- job Publish: tidy up (failure)", "--- job Summary: release (failure)",
		"missing required secrets:", "cannot fetch layer helpers", "helper checkout resolved to unexpected commit",
		"cannot download the forge-ci binary", "cannot write the forge-ci binary", "the directory for the forge-ci binary",
		"release isolation", "validate isolation", "cannot tell which repository", "SSH host key", "release request tag",
		"Signer image manifest is available anonymously.", "verify-release-request:", "failed to clone", "fatal: unable to access",
		"HTTP 401", "HTTP 403", "HTTP 404", "401 Unauthorized", "403 Forbidden", "404 Not Found",
		"just check-engine-binary", "just test-unit", "just test-smoke", "just test-fuzz", "go vet ./...",
		"--- FAIL: Test", "WARNING: DATA RACE", "panic: test timed out", "signal: killed", "checksum mismatch",
		"FAIL\tgithub.com/diggsweden/forge-ci/internal/", "FAIL\tgithub.com/diggsweden/forge-ci/test/",
		"Checkout approved engine", "Verify runtime CLI", "Checkout blob fixture", "Store layout",
		"--- job build-cli (failure)", "Independently rebuild the recorded CLI bytes", "module lookup disabled by GOPROXY=off",
		"Build: runtime candidate", "Publish: scanned runtime candidates", "Check: runtime smoke", "Sign: runtime image", "Promote: runtime image",
		"--- job Runtime plan", "--- job Runtime build", "--- job Runtime publish", "--- job Runtime sign", "--- job Runtime promote",
		"Runtime smoke tests require Podman", "Runtime build: fetch engine", "Runtime build: stage engine",
		"Container storage driver: overlay", "Container storage driver: vfs",
		"FUSE:present", "FUSE:absent", "STORAGE_UID:expected", "STORAGE_UID:unexpected",
		"STORAGE_FS:ext4", "STORAGE_FS:xfs", "STORAGE_FS:btrfs", "STORAGE_FS:overlay",
		"STORAGE_FS:tmpfs", "STORAGE_FS:zfs", "STORAGE_FS:other", "STORAGE_FS:unknown",
		"STORAGE_MOUNT_PROGRAM:true", "STORAGE_MOUNT_PROGRAM:false", "STORAGE_MOUNT_PROGRAM:unknown",
		"STORAGE_PROBE:prepared", "STORAGE_PROBE:unknown",
		"STORAGE_NATIVE:supported", "STORAGE_NATIVE:whiteout", "STORAGE_NATIVE:delete", "STORAGE_NATIVE:lowers",
		"STORAGE_NATIVE:mount", "STORAGE_NATIVE:rejected", "STORAGE_NATIVE:unknown",
		"trying overlay without a forced mount_program", "layered storage required; refusing vfs fallback",
		"overlay without a forced mount_program failed: buildah bud:",
		"overlay without a forced mount_program failed: buildah rmi:",
		"overlay without a forced mount_program failed: buildah info:",
		"Buildah overlay graph and run roots verified",
		"overlay without a forced mount_program failed: invalid buildah info store",
		"overlay without a forced mount_program failed: buildah graph root does not match job storage",
		"overlay without a forced mount_program failed: buildah run root does not match job storage",
		"gitlaboutput: CI_OUTPUT is required", "gitlab branch head:", "refusing stale runtime publication:", "overlay/fuse-overlayfs unavailable",
		"this pool's profile cannot run a nested container engine",
		"Runtime build: build layout", "Runtime build: import layout", "Runtime build: smoke users", "Runtime build: write receipt",
		"413 Request Entity Too Large", "413 Payload Too Large", "too large archive", "Uploading artifacts as",
		"curl: (22)", "curl: (28)", "curl: (56)", "failed to solve", "error building at STEP",
		"GitLab helpers must name a project", "recorded forge-ci checksum is missing or malformed",
		"curl and sha256sum are needed", "the downloaded forge-ci binary is not the one the pinned commit records",
		"Verify hosted Darwin", "Checkout macOS fixture", "Install macOS Go", "Test macOS fixture",
		"Record layout before retry", "Require retry refusal", "Record layout after retry", "Restore shared blobs", "Retain restored files",
		"RUST_SOURCE_OK", "RUST_BUILD_OK", "RUST_PLAN_OK", "RUST_LAYOUT_OK", "RUST_LOGIN_OK", "RUST_PUBLISH_OK",
		"Rust development smoke passed at", "KEYLESS_SIGNED", "KEYLESS_VERIFIED",
		"--- job cold (failure) ---", "--- job warm (failure) ---", "--- job workspace-version (failure) ---",
		"--- job changed (failure) ---", "--- job changed-warm (failure) ---", "--- job unavailable (failure) ---",
		"--- job outage (failure) ---", "--- job competing (failure) ---", "--- job competing-warm (failure) ---",
		"--- job corrupt (failure) ---",
		"MAVEN_FIRST_SNAPSHOT_OK", "snapshot deployment stopped", "Could not transfer artifact", "Could not find artifact",
		"--- job build (failure) ---", "--- job publish (failure) ---", "--- job consume (failure) ---",
		"Could not resolve dependencies", "Failed to execute goal", "Could not resolve plugin", "Non-resolvable parent POM",
		"Too Many Requests", "Connection timed out", "Unknown host", "Read timed out", "release version 21 not supported",
		"Could not create local repository", "PKIX path building failed", "BUILD FAILURE", "BUILD SUCCESS",
		"NPM_PACK_OK", "NPM_PUBLISH_OK", "NPM_TAG_OK", "NPM_INSTALL_OK", "NPM_ANONYMOUS_OK", "NPM_CONFLICT_OK",
		"NPM_RETRY_OK", "NPM_OVERWRITE_ACCEPTED", "NPM_BUILD_OK", "ENOTCACHED", "npm Build SBOM generation failed",
		"Check: layer and builder coordinates", "Check: plan", "Prepare: image inputs", "Build: image", "Publish: image", "checked-package",
		"trivy", "kaniko", "unauthorized", "MANIFEST_UNKNOWN", "DENIED", "could not resolve",
		"--- job Check: snapshot plan", "--- job Snapshot: artifact ", "--- job Snapshot: context",
		"--- job Snapshot: build ", "--- job Snapshot: publish ", "--- job Snapshot: collect", "--- job Snapshot: files ",
		"cyclonedx-gomod", "syft", "executable file not found", "read-only file system", "operation not permitted",
		"failed to download vulnerability DB", "failed to download Java DB", "failed to open cache",
		"mkdir /.cache", "mkdir /root", "failed to initialize a scanner", "failed to download artifact",
		"EACCES", "ENEEDAUTH", "E401", "E403", "E404", "E409", "EINTEGRITY", "EINVALIDTAGNAME",
		"command not found", "No such file or directory", "permission denied", "certificate signed by unknown authority",
		"failed to download", "failed to initialize", "exit code 127", "no space left on device",
		"BuilderID is required", "InvocationID is required", "read secret from stdin", "failed to verify base image signature and lineage",
		"ledger signing:", "imageledger:", "release images:", "promotion journal", "UNAUTHORIZED",
		"--- job Check: release plan (failed)", "--- job Check: signing access (failed)", "--- job Check: publishing access (failed)",
		"--- job Check: release request (failed)", "--- job Check: consumer checks (failed)", "--- job Prepare: changelog (failed)",
		"--- job Prepare: release commit and tag (failed)", "--- job Build: go (failed)", "--- job Build: release files (failed)",
		"--- job Images: base plan (base) (failed)", "--- job Images: base plan (tools+debug) (failed)",
		"--- job Images: base parent (tools+debug) (failed)",
		"--- job Images: base build (base, amd64) (failed)", "--- job Images: base build (tools+debug, amd64) (failed)",
		"--- job Images: base publish (base) (failed)", "--- job Images: base publish (tools+debug) (failed)",
		"--- job Images: base sign and promote (base) (failed)", "--- job Images: base sign and promote (tools+debug) (failed)",
		"--- job Images: bases promoted (failed)",
		"copy the verified parent into the kaniko base-image cache", "child base lineage must match the explicit parent projection exactly",
		"failed to push signer image manifest", "merged signer index does not match the registry manifest",
		"canonical payload digest mismatch", "resolve base image", "final base tag exists but does not have the expected signature and attestation",
		"immutable final base tag already exists with a different digest", "already promoted and verified; reused.",
		"is no verified parent projection of", "verified as another projection than its promotion handed on",
		"must be a regular file, not absent or a link.", "must not exist yet; it is reserved for this job.",
		"--- job Prepare: version (node) (failed)", "--- job Prepare: version (java) (failed)", "--- job Prepare: version (rust) (failed)",
		"--- job Build: node (failed)", "--- job Build: java (failed)", "--- job Build: rust (failed)",
		"bump-plan:", "apply-bump:", "npm error", "npm ERR!", "No plugin found for prefix", "Could not resolve host",
		"--- job Sign: files and images (failed)", "--- job Publish: release (failed)", "--- job Summary: release (failed)",
		"install-changelog-renderer:", "is available to the wrong release job", "unbound variable", "Permission denied",
		"Installing git-cliff", "Installing git-chglog", "render-changelog: fetch", "render-changelog: checkout",
		"render-changelog: config", "render-changelog: render CHANGELOG.md", "render-changelog: render commit body",
		"render-changelog: git-cliff cannot read a SHA-256 repository", "render-changelog: write",
		"verify-signer-toolchain:", "failed to verify", "invalid signature", "not a git repository",
	} {
		if strings.Contains(details, marker) {
			found = append(found, marker)
		}
	}

	// Cargo fixtures assemble the prefix and value at runtime. Matching bare
	// strings here would count the runner's echo of the script as evidence.
	for _, value := range []string{
		"cache unavailable;", "cache restore unavailable or rejected;", "cache miss;", "cache restored;",
		"cache save unavailable;", "cache uploaded:", "cache downloaded (pending verification):", "save skipped (key already reserved)",
		"first-failed", "second-failed", "missing-miss", "missing-outcome", "duplicate-outcome", "mixed-outcome",
		"uploads=0", "uploads=1", "uploads=2", "uploads=many", "conflicts=0", "conflicts=1", "conflicts=2", "conflicts=many",
		"failed=endpoint", "failed=wrapper", "failed=fetch", "failed=unlocked", "failed=locked-witness",
		"failed=miss", "failed=upload", "failed=pre-fetch-checksum", "failed=restore", "failed=download",
		"failed=unavailable-warning", "failed=restore-warning", "failed=save-warning", "failed=checksum",
		"failed=barrier", "failed=competing-outcomes", "failed=reservation-counts", "failed=archive", "failed=reserve",
		"failed=cache-id", "failed=patch", "failed=commit", "failed=unexpected-restore",
	} {
		if marker := "[CARGO_CACHE:" + value + "]"; strings.Contains(details, marker) {
			found = append(found, marker)
		}
	}

	return strings.Join(found, ", ")
}

func assertRunSuccess(t *testing.T, driverName string, result RunResult) {
	t.Helper()
	if !result.Succeeded() {
		// Native traces can contain credentials. Keep them out of test evidence.
		t.Fatalf("[%s] expected run success, got status=%s conclusion=%s (%s); %s", driverName, result.Status, result.Conclusion, result.WebURL, result.FailureMarkers())
	}
}

// VerifyReleaseAssets fetches the tagged release and requires every listed asset.
func VerifyReleaseAssets(ctx context.Context, t *testing.T, driver ForgeDriver, repo Repo, tag string, required []string) Release {
	t.Helper()

	rel, err := driver.FetchRelease(ctx, repo, tag)
	if err != nil {
		t.Fatalf("[%s] fetch release %s: %v", driver.Name(), tag, err)
	}

	if rel.TagName != tag {
		t.Fatalf("[%s] requested release %q, received %q", driver.Name(), tag, rel.TagName)
	}

	present := make(map[string]bool, len(rel.Assets))
	for _, a := range rel.Assets {
		if present[a.Name] {
			t.Fatalf("[%s] duplicate release asset %q", driver.Name(), a.Name)
		}
		present[a.Name] = true
	}

	for _, want := range required {
		if !present[want] {
			t.Fatalf("[%s] release %s missing required asset %q", driver.Name(), tag, want)
		}
	}

	return rel
}
