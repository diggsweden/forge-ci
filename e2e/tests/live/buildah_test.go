// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

//go:build live

package live_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/diggsweden/forge-ci/e2e/internal/live"
	"github.com/google/go-containerregistry/pkg/name"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/empty"
	"github.com/google/go-containerregistry/pkg/v1/mutate"
	"github.com/google/go-containerregistry/pkg/v1/tarball"
	"gopkg.in/yaml.v3"
)

func buildahRunnerTags(t *testing.T, d *live.GitLabDriver) []string {
	t.Helper()
	tags := live.BuildahTags(d.Endpoint())
	if len(tags) == 0 {
		t.Fatal("requires an exclusive tagged linux/amd64 privileged pool")
	}

	return tags
}

func TestGitLabRelease_BuildImageCapability(t *testing.T) {
	gitlabScenario(t, func(t *testing.T, d *live.GitLabDriver, _ string) {
		t.Helper()
		tags := buildahRunnerTags(t, d)
		layer := publishedLayerFor(t, suite.session, d)
		repo := formatRepo(t, d, "sha1", true)
		ctx := workContext(t)
		builder, err := d.ProjectBuildahRunner(ctx, repo)
		if err != nil {
			t.Fatal(err)
		}
		image := buildahJobImage(ctx, t, d, repo)
		run, err := d.CheckPipeline(ctx, repo, buildahWorkflow(layer, image, tags))
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("pipeline=%s head=%s image=%s expected runner=%d", run.WebURL, run.HeadSHA, image, builder)
		if !run.Succeeded() {
			t.Fatalf("Buildah probe: %s", run.Status)
		}
		if err := d.VerifyBuildahProbe(ctx, run, builder, "BUILDAH_RUN_OK:"+run.HeadSHA); err != nil {
			t.Fatal(err)
		}
	})
}

func reviewedBuildahImage(t *testing.T, host string) string {
	t.Helper()
	image, err := name.NewDigest(pinnedImage(t, "BUILDAH_IMAGE"), name.StrictValidation)
	if err != nil || image.RegistryStr() != host {
		t.Fatal("requires a reviewed Buildah image pinned on the GitLab lab registry")
	}

	return image.Name()
}

func buildahJobImage(ctx context.Context, t *testing.T, d *live.GitLabDriver, repo live.Repo) string {
	t.Helper()
	host := registryHost(t, d)
	path := os.Getenv("FORGE_CI_E2E_BUILDAH_ARCHIVE")
	if path == "" {
		return reviewedBuildahImage(t, host)
	}
	if !filepath.IsAbs(path) || os.Getenv("FORGE_CI_E2E_BUILDAH_IMAGE") != "" || os.Getenv("FORGE_CI_E2E_GITLAB_PROJECT_PUBLISHER") != "1" {
		t.Fatal("use an absolute Buildah archive with the project publisher instead of BUILDAH_IMAGE")
	}
	// Parse and upload the exact bytes admitted for this privileged job.
	want := requiredEnv(t, "BUILDAH_ARCHIVE_SHA256")
	job, err := buildahArchive(readFixtureBytes(t, path), want)
	if err != nil {
		t.Fatal(err)
	}
	dest, err := name.NewTag(host+"/"+repo.Owner+"/"+repo.Name+"/buildah-job:probe", name.StrictValidation)
	if err != nil {
		t.Fatal(err)
	}
	_, password, opts := gitlabRegistryPublisher(ctx, t, d, repo)
	defer clear(password)

	return writeJobImage(t, dest, job, opts...)
}

func buildahArchive(data []byte, want string) (v1.Image, error) {
	if fmt.Sprintf("%x", sha256.Sum256(data)) != want {
		return nil, fmt.Errorf("Buildah archive digest mismatch: %w", live.ErrVerification)
	}
	job, err := tarball.Image(func() (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader(data)), nil
	}, nil)
	if err != nil {
		return nil, err
	}
	cfg, err := job.ConfigFile()
	if err != nil || cfg.OS != "linux" || cfg.Architecture != "amd64" || cfg.Config.Labels["org.opencontainers.image.title"] != "forge-ci buildah job image" {
		return nil, fmt.Errorf("expected a linux/amd64 Forge CI Buildah job archive: %w", live.ErrVerification)
	}

	return job, nil
}

func TestOfflineBuildahArchive(t *testing.T) {
	tag, err := name.NewTag("lab.invalid/buildah:probe")
	if err != nil {
		t.Fatal(err)
	}
	for _, arch := range []string{"amd64", "arm64"} {
		cfg := &v1.ConfigFile{OS: "linux", Architecture: arch}
		cfg.Config.Labels = map[string]string{"org.opencontainers.image.title": "forge-ci buildah job image"}
		image, err := mutate.ConfigFile(empty.Image, cfg)
		if err != nil {
			t.Fatal(err)
		}
		var buf bytes.Buffer
		if err := tarball.Write(tag, image, &buf); err != nil {
			t.Fatal(err)
		}
		digest := fmt.Sprintf("%x", sha256.Sum256(buf.Bytes()))
		if _, err := buildahArchive(buf.Bytes(), digest); (err == nil) != (arch == "amd64") {
			t.Fatalf("unexpected admission for %s: %v", arch, err)
		}
		buf.WriteByte(0)
		if _, err := buildahArchive(buf.Bytes(), digest); err == nil {
			t.Fatal("accepted changed archive bytes")
		}
	}
}

func buildahWorkflow(layer live.PublishedLayer, image string, tags []string) string {
	return fmt.Sprintf(`include:
  - component: %s/%s/check@%s
    inputs:
      forge-ci-repository: %s
      server-url: %s
      job-image: %s
      runner-tags: %s
      job-name: buildah-probe
      commands:
        - |
          set -euo pipefail
          work=$(mktemp -d /tmp/buildah-probe.XXXXXXXX)
          trap 'rm -rf -- "$work"' EXIT
          export CONTAINERS_STORAGE_CONF="$work/storage.conf" TMPDIR="$work/container-tmp"
          forge-ci container setup-image-builder --image-builder buildah --install-packages=false \
            --temp-dir "$work" --storage-conf "$CONTAINERS_STORAGE_CONF" --env-file "$work/runtime.env"
          mkdir "$work/context"
          cp "$HELPERS_ENGINE_VERIFIED" "$work/context/probe"
          printf 'FROM scratch\nCOPY probe /probe\nRUN ["/probe", "--version"]\n' > "$work/context/Containerfile"
          # Buildah chroot requires the job's network namespace.
          buildah build --isolation chroot --network host --pull=never --no-cache \
            --tag localhost/fci-build-probe "$work/context"
          echo "BUILDAH_RUN_OK:$CI_COMMIT_SHA"
`, layer.Host, layer.OwnerRepo, layer.SHA, layer.OwnerRepo, layer.WebBaseURL, image, labelsJSON(tags))
}

func TestOfflineBuildahWorkflow(t *testing.T) {
	layer := live.PublishedLayer{Host: "lab.invalid", OwnerRepo: "lab/layer", SHA: strings.Repeat("a", 40), WebBaseURL: "https://lab.invalid"}
	body := buildahWorkflow(layer, "lab.invalid/demo/build@sha256:"+strings.Repeat("b", 64), []string{"builder"})
	var workflow struct {
		Include []struct {
			Inputs struct {
				Commands []string `yaml:"commands"`
			} `yaml:"inputs"`
		} `yaml:"include"`
	}
	if err := yaml.Unmarshal([]byte(body), &workflow); err != nil {
		t.Fatal(err)
	}
	if len(workflow.Include) != 1 || len(workflow.Include[0].Inputs.Commands) != 1 {
		t.Fatal("expected one check component with a single script")
	}
	cmd := exec.CommandContext(workContext(t), "bash", "-n")
	cmd.Stdin = strings.NewReader(workflow.Include[0].Inputs.Commands[0])
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("invalid Buildah script: %v: %s", err, out)
	}
}
