// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

//go:build live

package live_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/diggsweden/forge-ci/e2e/internal/lanetime"
	"github.com/diggsweden/forge-ci/e2e/internal/live"
	"github.com/google/go-containerregistry/pkg/name"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/mutate"
	"github.com/google/go-containerregistry/pkg/v1/remote"
)

func kanikoRoute(t *testing.T, d live.ForgeDriver) []string {
	t.Helper()
	tags := live.BuildTags(endpointOf(t, d), "container")
	if len(tags) == 0 {
		t.Fatal("requires exclusive restricted kaniko-userns pool")
	}

	return tags
}

// The action admits a Kaniko image from its own layer repository. Build a
// configuration for that revision over the operator-pinned toolchain, retaining
// the base identity and pinning the expected engine.
func publishKanikoJob(t *testing.T, d *live.ForgejoDriver, layer live.PublishedLayer, image string) string {
	t.Helper()
	base, err := name.NewDigest(image, name.StrictValidation)
	if err != nil || base.RegistryStr() != registryHost(t, d) {
		t.Fatal("expected a digest from the selected lab registry")
	}
	opts := scratchRegistryOptions(workContext(t), t, d)
	job := kanikoJobImage(t, layer, base, opts...)
	dest, err := name.NewTag(base.RegistryStr()+"/"+layer.OwnerRepo+":kaniko-job", name.StrictValidation)
	if err != nil {
		t.Fatal(err)
	}
	// This synchronous write belongs to the suite layer, not a workflow.
	// Remove only its known tag, without polling any consumer's inventory.
	ctx := workContext(t)
	unusedImageNames(ctx, t, d, imagePackageNames{strings.ToLower(layer.Repo.Name)})
	pkg := d.SnapshotPackage(layer.Repo, dest.TagStr())
	t.Cleanup(func() {
		clean, cancel := lanetime.CleanupContext(ctx, time.Minute)
		defer cancel()
		if err := pkg.Remove(clean); err != nil {
			t.Errorf("unresolved layer package %q", pkg.Coordinate())
		}
	})

	return writeJobImage(t, dest, job, opts...)
}

func releaseBuilder(ctx context.Context, t *testing.T, gl *live.GitLabDriver, repo live.Repo, in releaseInputs) string {
	t.Helper()
	user, password := gl.ProjectPublisher(ctx, t, repo)
	defer clear(password)
	opts := projectRegistryOptions(ctx, t, gl, user, password)

	return gitlabSnapshotBuilder(ctx, t, in.layer, in.registry+"/"+repo.Owner+"/"+repo.Name, in.builder, opts...)
}

// Keep the builder outside the snapshot tag inventory. Read the base
// anonymously; only the private scratch project receives the deploy grant.
func gitlabSnapshotBuilder(ctx context.Context, t *testing.T, layer live.PublishedLayer, project, image string, opts ...remote.Option) string {
	t.Helper()
	base, err := name.NewDigest(image, name.StrictValidation)
	if err != nil {
		t.Fatal(err)
	}
	job := kanikoJobImage(t, layer, base, remote.WithContext(ctx), remote.WithTransport(suite.session.HTTP().Transport))
	dest, err := name.NewTag(project+"/kaniko-job:builder", name.StrictValidation)
	if err != nil {
		t.Fatal(err)
	}

	return writeJobImage(t, dest, job, opts...)
}

func kanikoJobImage(t *testing.T, layer live.PublishedLayer, base name.Digest, opts ...remote.Option) v1.Image {
	t.Helper()
	parent, err := remote.Image(base, opts...)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := parent.ConfigFile()
	if err != nil {
		t.Fatal(err)
	}
	labels := cfg.Config.Labels
	if cfg.OS != "linux" || cfg.Architecture != "amd64" || labels["org.opencontainers.image.title"] != "forge-ci kaniko job image" {
		t.Fatal("expected a linux/amd64 Forge CI Kaniko base")
	}
	labels["org.opencontainers.image.base.name"] = base.Context().Name()
	labels["org.opencontainers.image.base.digest"] = base.DigestStr()
	labels["org.opencontainers.image.source"] = layer.WebBaseURL + "/" + layer.OwnerRepo
	labels["org.opencontainers.image.revision"] = layer.SHA
	cfg.Config.Env = append(cfg.Config.Env, "JOB_ENGINE_SHA256="+layer.EngineDigest)
	job, err := mutate.ConfigFile(parent, cfg)
	if err != nil {
		t.Fatal(err)
	}

	return job
}

func writeJobImage(t *testing.T, dest name.Tag, job v1.Image, opts ...remote.Option) string {
	t.Helper()
	if err := remote.Write(dest, job, opts...); err != nil {
		t.Fatal(err)
	}
	digest, err := job.Digest()
	if err != nil {
		t.Fatal(err)
	}
	pin := dest.Context().Digest(digest.String())
	if desc, readErr := remote.Head(pin, opts...); readErr != nil || desc.Digest != digest {
		t.Fatalf("cannot verify staged job image digest: %v", readErr)
	}
	t.Logf("staged job image: %s", pin.Name())

	return pin.Name()
}
