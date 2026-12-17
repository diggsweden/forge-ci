// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

//go:build live && hosted

package live_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/diggsweden/forge-ci/e2e/internal/live"
	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/google/go-containerregistry/pkg/name"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/remote"
)

// Only Forgejo gets a scratch repository. The GHCR image already exists.
func TestInRunner_PrivateGHCRJobImage(t *testing.T) {
	_, drivers := openLabDrivers(t)
	for _, driver := range drivers {
		t.Run(liveCase(t, string(endpointOf(t, driver).Name)), func(t *testing.T) {
			d, ok := driver.(*live.ForgejoDriver)
			if !ok {
				t.Skip("requires a Forgejo runner")
			}
			pool, ok := d.Endpoint().Runners.Ordinary("linux/amd64")
			if !ok || len(pool.Tags) == 0 {
				t.Fatal("requires ordinary linux/amd64 runner labels")
			}
			image := pinnedImage(t, "PRIVATE_JOB_IMAGE")
			user := requiredEnv(t, "GHCR_USERNAME")
			token := strings.TrimSpace(string(readFixtureBytes(t, requiredEnv(t, "GHCR_PULL_TOKEN_FILE"))))
			requirePrivateImage(t, image, user, token)
			workflow := strings.NewReplacer("PROBE_LABELS", labelsJSON(pool.Tags), "PROBE_REFERENCE", image).Replace(privateImageProbe)
			run := live.RunScenario(workContext(t), t, d, live.Scenario{
				Label: "private-image", RepoOpts: live.RepoOpts{Private: true, ObjectFormat: "sha1"}, FixtureDir: t.TempDir(),
				Vars: map[string]string{"PULL_USER": user}, Secrets: map[string]string{"PULL_TOKEN": token},
				Trigger: live.Trigger{Kind: live.TriggerPush, BaseBranch: "main", Workflow: "private-image.yml",
					Overlays: map[string]string{".forgejo/workflows/private-image.yml": workflow}},
			})
			trace, err := d.PlannedJobLog(workContext(t), run, pool.Tags)
			if err != nil {
				t.Fatal(err)
			}
			if exposesToken(trace, user, token) {
				t.Fatal("private image pull credential exposed in job log")
			}
			if !privateImageStarted(trace, image, user) {
				t.Fatalf("no authenticated cold pull and execution evidence for the selected digest (markers: %s)", privateImageMarkers(trace, image, user))
			}
		})
	}
}

func requirePrivateImage(t *testing.T, image, user, token string) {
	t.Helper()
	ref, err := name.NewDigest(image, name.StrictValidation)
	if err != nil || ref.RegistryStr() != "ghcr.io" || ref.Name() != image || token == "" {
		t.Fatal("expected a canonical GHCR digest and pull credential")
	}
	ctx, cancel := context.WithTimeout(workContext(t), time.Minute)
	defer cancel()
	img, err := remote.Image(ref, remote.WithContext(ctx), remote.WithPlatform(v1.Platform{OS: "linux", Architecture: "amd64"}),
		remote.WithAuth(&authn.Basic{Username: user, Password: token}))
	if err != nil {
		t.Fatal("authenticated GHCR image read failed")
	}
	cfg, err := img.ConfigFile()
	if err != nil || cfg.OS != "linux" || cfg.Architecture != "amd64" {
		t.Fatal("cannot verify linux/amd64 GHCR image config")
	}
	requireAnonymousGHCRDenial(t, ref)
}

func privateImageStarted(trace, image, user string) bool {
	const started = "Private digest-pinned job image started successfully"
	prefix := "docker pull image=" + image + " platform=linux/amd64 username=" + user + " forcePull="
	after, found := cutAfter(trace, prefix+"true")
	if !found {
		after, found = cutAfter(trace, prefix+"false")
		if !found || strings.Contains(after, "Image exists? true") {
			return false
		}
	}
	if strings.Contains(after, "failed with credentials") {
		return false
	}

	return strings.Contains(after, started)
}

func cutAfter(s, sep string) (string, bool) {
	_, after, ok := strings.Cut(s, sep)

	return after, ok
}

func privateImageMarkers(trace, image, user string) string {
	var found []string
	for _, check := range []struct {
		label, needle string
	}{
		{"docker-pull", "docker pull image=" + image},
		{"platform-amd64", "platform=linux/amd64"},
		{"username", "username=" + user},
		{"force-pull-true", "forcePull=true"},
		{"force-pull-false", "forcePull=false"},
		{"auth-retry", "failed with credentials"},
		{"started", "Private digest-pinned job image started successfully"},
	} {
		if strings.Contains(trace, check.needle) {
			found = append(found, check.label)
		}
	}
	if len(found) == 0 {
		return "none"
	}

	return strings.Join(found, ",")
}

func TestOfflinePrivateImageEvidence(t *testing.T) {
	const pull = "docker pull image=fixture platform=linux/amd64 username=reader forcePull=true\n"
	const uncachedPull = "docker pull image=fixture platform=linux/amd64 username=reader forcePull=false\n"
	const started = "Private digest-pinned job image started successfully"
	if !privateImageStarted(pull+started, "fixture", "reader") {
		t.Fatal("missing authenticated forced pull")
	}
	if !privateImageStarted(uncachedPull+started, "fixture", "reader") {
		t.Fatal("missing authenticated pull under force_pull=false")
	}
	for _, bad := range []string{pull, uncachedPull, started, started + pull, started + uncachedPull,
		uncachedPull + "pulling image 'fixture' (linux/amd64) failed with credentials\n" + started,
		strings.Replace(pull, "forcePull=true", "", 1) + started, strings.Replace(pull, "fixture", "other", 1) + started,
		strings.Replace(pull, "reader", "other", 1) + started, strings.Replace(pull, " platform", " \nplatform", 1) + started} {
		if privateImageStarted(bad, "fixture", "reader") {
			t.Fatal("accepted incomplete or unrelated image evidence")
		}
	}
}

const privateImageProbe = `on: [push]
jobs:
  plan:
    runs-on: PROBE_LABELS
    outputs:
      matrix: ${{ steps.plan.outputs.matrix }}
      refs: ${{ steps.plan.outputs.refs }}
    steps:
      - id: plan
        shell: sh
        env:
          IMAGE_REF: PROBE_REFERENCE
        run: printf 'matrix={"include":[{"arch":"amd64"}]}\nrefs={"amd64":"%s"}\n' "$IMAGE_REF" >> "$GITHUB_OUTPUT"
  smoke:
    name: "Check: private image"
    needs: plan
    runs-on: PROBE_LABELS
    timeout-minutes: 5
    strategy:
      matrix: ${{ fromJSON(needs.plan.outputs.matrix) }}
    container:
      image: ${{ fromJSON(needs.plan.outputs.refs)[matrix.arch] }}
      credentials:
        username: ${{ vars.PULL_USER }}
        password: ${{ secrets.PULL_TOKEN }}
    steps:
      - name: Execute inside the private image
        shell: sh
        run: |
          set -eu
          test "$(uname -m)" = x86_64
          printf 'Private digest-pinned job image started successfully\n'
`
