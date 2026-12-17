// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

//go:build live

package live_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"codefloe.com/itiquette/forge-lab-contract/labcontract"
	"github.com/diggsweden/forge-ci/e2e/internal/live"
	"github.com/google/go-containerregistry/pkg/v1/empty"
	"github.com/google/go-containerregistry/pkg/v1/layout"
	"github.com/google/go-containerregistry/pkg/v1/mutate"
	"github.com/google/go-containerregistry/pkg/v1/static"
	"github.com/google/go-containerregistry/pkg/v1/types"
	"gopkg.in/yaml.v3"
)

const (
	scanRaw    = "trivy-results-fixture-amd64.json"
	scanNative = "gl-container-scanning.json"
	scanCVE    = "CVE-2021-44228"
)

// The scanner input is fixed. Layout admission, conversion and enforcement
// all run in the candidate binary, without an engine package dependency.
func scanFixture(t *testing.T, binary, repository string, blocking bool) (map[string]string, string) {
	t.Helper()
	dir := t.TempDir()
	revision := strings.Repeat("b", 40)
	ref := repository + ":staging-v1.2.3-amd64"
	write := func(file, body string, mode os.FileMode) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, file), []byte(body), mode); err != nil {
			t.Fatal(err)
		}
	}
	write("Containerfile", "FROM scratch\n", 0o600)
	write("images.yml", "containers:\n  - name: fixture\n    container-file: Containerfile\n    context: .\n    platforms: linux/amd64\n", 0o600)
	const root = "layouts/fixture-arch-amd64"
	image, err := mutate.AppendLayers(empty.Image, static.NewLayer(make([]byte, 1024), types.OCIUncompressedLayer))
	if err != nil {
		t.Fatal(err)
	}
	config, err := image.ConfigFile()
	if err != nil {
		t.Fatal(err)
	}
	config.OS, config.Architecture = "linux", "amd64"
	config.Config.Labels = map[string]string{"org.opencontainers.image.revision": revision}
	image, err = mutate.ConfigFile(image, config)
	if err != nil {
		t.Fatal(err)
	}
	path, err := layout.Write(filepath.Join(dir, root, "layout"), empty.Index)
	if err != nil {
		t.Fatal(err)
	}
	if err = path.AppendImage(image); err != nil {
		t.Fatal(err)
	}
	digest, err := image.Digest()
	if err != nil {
		t.Fatal(err)
	}
	write(root+"/layout/forge-ci-image.json", fmt.Sprintf(`{"imageRef":%q,"platform":"linux/amd64","sourceSHA":%q,"digest":%q}`, ref, revision, digest.String()), 0o600)
	write(root+"/fixture-amd64.json", fmt.Sprintf(`{"arch":"amd64","tag":%q,"digest":%q,"ref":%q}`, ref, digest.String(), repository+"@"+digest.String()), 0o600)
	raw := fmt.Sprintf(`{"ArtifactName":%q,"Results":[{"Target":"fixture.jar","Class":"lang-pkgs","Type":"jar","Vulnerabilities":[{"VulnerabilityID":%q,"PkgName":"log4j-core","InstalledVersion":"2.14.1","FixedVersion":"2.17.1","Severity":"CRITICAL","Title":"Deterministic ingestion fixture"}]}]}`, ref, scanCVE)
	write("fixture.json", raw, 0o600)
	write("trivy", `#!/bin/sh
set -eu
if [ "$1" = version ]; then
  echo '{"VulnerabilityDB":{"Version":2,"UpdatedAt":"2026-11-26T01:07:25Z"}}'
  exit 0
fi
while [ "$#" -gt 1 ]; do
  if [ "$1" = --output ]; then cat "$(dirname "$0")/fixture.json" > "$2"; exit 0; fi
  shift
done
exit 99
`, 0o700)
	run := func(code int, verb string, args ...string) {
		t.Helper()
		argv := make([]string, 0, 13+len(args))
		argv = append(argv, "--provider", "local", "container", "release-images", verb, "--image-repository", repository, "--tag", "v1.2.3", "--server-url", "https://lab.invalid", "--repository", "owner/fixture")
		// #nosec G702 -- explicitly selected test binary; no shell expansion.
		cmd := exec.CommandContext(workContext(t), binary, append(argv, args...)...)
		cmd.Dir = dir
		cmd.Env = []string{"PATH=" + dir + ":" + os.Getenv("PATH"), "HOME=" + dir}
		out, runErr := cmd.CombinedOutput()
		if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != code || (code != 0 && !strings.Contains(string(out), scanCVE)) {
			t.Fatalf("%s: expected exit %d: %v: %s", verb, code, runErr, out)
		}
	}
	run(0, "plan", "--file", "images.yml", "--output", "plan.json", "--registry-username", "fixture")
	code := 0
	if blocking {
		code = 1
	}
	run(code, "publish", "--dry-run", "--image-plan", "plan.json", "--release-sha", revision, "--layout-source", "amd64=layouts", "--output-dir", "reports", "--enforce", "vulnerabilities="+strconv.FormatBool(blocking))
	reports := map[string]string{}
	for _, file := range []string{scanRaw, scanNative} {
		data, readErr := os.ReadFile(filepath.Join(dir, "reports", file))
		if readErr != nil {
			t.Fatal(readErr)
		}
		reports[file] = string(data)
	}
	if reports[scanRaw] != raw {
		t.Fatal("raw scan changed")
	}
	var report struct {
		Version         string `json:"version"`
		Vulnerabilities []struct {
			Location struct {
				Image string `json:"image"`
			} `json:"location"`
		} `json:"vulnerabilities"`
	}
	if err = json.Unmarshal([]byte(reports[scanNative]), &report); err != nil || report.Version != "15.2.1" || len(report.Vulnerabilities) != 1 || report.Vulnerabilities[0].Location.Image != ref || !strings.Contains(reports[scanNative], scanCVE) {
		t.Fatalf("unexpected native report: %s", reports[scanNative])
	}

	return reports, ref
}

func TestOfflineContainerScanning(t *testing.T) {
	binary := os.Getenv("FORGE_CI_TEST_BINARY")
	if binary == "" {
		t.Skip("requires FORGE_CI_TEST_BINARY")
	}
	for _, blocking := range []bool{false, true} {
		t.Run(strconv.FormatBool(blocking), func(t *testing.T) {
			reports, _ := scanFixture(t, binary, "registry.invalid/owner/fixture", blocking)
			script := scanProducer(reports, blocking)
			cmd := exec.CommandContext(workContext(t), "sh", "-c", script)
			cmd.Dir = t.TempDir()
			err := cmd.Run()
			want := 0
			if blocking {
				want = 42
			}
			if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != want {
				t.Fatalf("producer exit: %v", err)
			}
			for file, body := range reports {
				got, readErr := os.ReadFile(filepath.Join(cmd.Dir, "_release-image-scans", file))
				if readErr != nil || string(got) != body {
					t.Fatalf("producer changed %s: %v", file, readErr)
				}
			}
		})
	}
}

func scanProducer(reports map[string]string, blocking bool) string {
	var script strings.Builder
	script.WriteString("set -eu\nmkdir -p _release-image-scans\n")
	for _, file := range []string{scanRaw, scanNative} {
		fmt.Fprintf(&script, "printf '%%s' '%s' | base64 -d > _release-image-scans/%s\n", base64.StdEncoding.EncodeToString([]byte(reports[file])), file)
	}
	if blocking {
		script.WriteString("echo 'blocking scan after conversion'\nexit 42\n")
	}

	return script.String()
}

func scanPipeline(t *testing.T, reports map[string]string, blocking bool, tags []string) string {
	t.Helper()
	source := os.Getenv("FORGE_CI_TEST_SOURCE")
	if !filepath.IsAbs(source) {
		t.Fatal("requires absolute FORGE_CI_TEST_SOURCE")
	}
	file, err := os.Open(filepath.Join(source, "templates", "release-jobs.yml"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = file.Close() }()
	decoder := yaml.NewDecoder(file)
	var spec yaml.Node
	if err = decoder.Decode(&spec); err != nil {
		t.Fatal(err)
	}
	var jobs map[string]yaml.Node
	if err = decoder.Decode(&jobs); err != nil {
		t.Fatal(err)
	}
	var publish struct {
		Artifacts map[string]any `yaml:"artifacts"`
	}
	node := jobs["Images: publish"]
	if err = node.Decode(&publish); err != nil || publish.Artifacts == nil {
		t.Fatalf("read release job artifacts: %v", err)
	}
	body, err := yaml.Marshal(map[string]any{
		"stages":          []string{"scan", "publish"},
		"default":         map[string]any{"image": pinnedImage(t, "PROBE_IMAGE"), "tags": tags},
		"variables":       map[string]string{"GIT_STRATEGY": "empty"},
		"Images: publish": map[string]any{"stage": "scan", "script": []string{scanProducer(reports, blocking)}, "artifacts": publish.Artifacts},
		"downstream":      map[string]any{"stage": "publish", "needs": []string{"Images: publish"}, "script": []string{"true"}},
	})
	if err != nil {
		t.Fatal(err)
	}

	return string(body)
}

func TestGitLabReports_ContainerScanningIngestion(t *testing.T) {
	_, drivers := openLabDrivers(t)
	for _, driver := range drivers {
		t.Run(liveCase(t, string(endpointOf(t, driver).Name)), func(t *testing.T) {
			d, ok := driver.(*live.GitLabDriver)
			if !ok {
				t.Skip("requires GitLab scanning reports")
			}
			binary := buildLabCLI(t)
			for _, blocking := range []bool{false, true} {
				t.Run(liveCase(t, "blocking-"+strconv.FormatBool(blocking)), func(t *testing.T) {
					runScanCell(t, d, binary, blocking)
				})
			}
		})
	}
}

func runScanCell(t *testing.T, d *live.GitLabDriver, binary string, blocking bool) {
	t.Helper()
	ctx := workContext(t)
	repo := live.NewScratchRepo(ctx, t, d, "scan", live.RepoOpts{})
	reports, ref := scanFixture(t, binary, registryHost(t, d)+"/"+repo.Owner+"/"+repo.Name, blocking)
	pool, ok := d.Endpoint().Runners.Ordinary(labcontract.LinuxAMD64)
	if !ok {
		t.Fatal("no linux/amd64 runner pool")
	}
	trigger := live.Trigger{Kind: live.TriggerPush, BaseBranch: "main", Timeout: 5 * time.Minute, Overlays: map[string]string{".gitlab-ci.yml": scanPipeline(t, reports, blocking, pool.Tags)}}
	sha, err := d.PushTree(ctx, repo, t.TempDir(), trigger)
	if err != nil {
		t.Fatal(err)
	}
	trigger.HeadSHA = sha
	result, err := d.WaitForRun(ctx, repo, trigger)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("project=%d pipeline=%s commit=%s url=%s", repo.ID, result.ID, sha, result.WebURL)
	if blocking && !result.RejectedFor("blocking scan after conversion") || !blocking && !result.Succeeded() {
		t.Fatalf("unexpected report outcome %s", result.Status)
	}
	// Ingestion-only selectors still require a verified upload. A filtered
	// t.Run returns true without running its body.
	job, verifyErr := d.VerifyScanUpload(ctx, repo, result.ID, reports, blocking)
	if verifyErr != nil {
		t.Fatal(verifyErr)
	}
	if !t.Run(liveCase(t, "upload"), func(t *testing.T) {
		t.Logf("producer=%d native and raw reports verified", job)
		if root := os.Getenv("FORGE_CI_E2E_EVIDENCE_DIR"); root != "" {
			dir, mkdirErr := os.MkdirTemp(root, fmt.Sprintf("scan-%d-%s-%d-", repo.ID, result.ID, job)) //nolint:usetesting // Evidence must survive test cleanup.
			if mkdirErr != nil {
				t.Fatal(mkdirErr)
			}
			for file, body := range reports {
				if writeErr := os.WriteFile(filepath.Join(dir, file), []byte(body), 0o600); writeErr != nil {
					t.Fatal(writeErr)
				}
			}
			t.Logf("reports=%s", dir)
		}
	}) {
		return
	}
	t.Run(liveCase(t, "ingestion"), func(t *testing.T) {
		wait, cancel := context.WithTimeout(workContext(t), 2*time.Minute)
		defer cancel()
		uuid, findErr := d.ScanFinding(wait, repo.ID, result.ID, ref)
		if errors.Is(findErr, live.ErrUnsupported) {
			t.Skipf("uploaded; findings API unavailable: %v", findErr)
		}
		if findErr != nil {
			t.Fatal(findErr)
		}
		t.Logf("ingested UUID=%s", uuid)
	})
}
