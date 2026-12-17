// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
//
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

//go:build linux

package forgejobehavior

import (
	"slices"
	"testing"

	"github.com/diggsweden/forge-ci/internal/testutil/reporoot"
)

// The builder is the repository's choice, made by CI_IMAGE_BUILDER: Buildah is
// set up as setup-buildah does it, and the kaniko job image is admitted only by
// digest and by its labels.
func TestForgejoBehavior_SetupImageBuilder(t *testing.T) {
	t.Parallel()
	action := loadAction(t, "setup-image-builder")
	action.requireSteps(t, 1)
	script := action.Runs.Steps[0].Run

	t.Run("binds the package list to its input", func(t *testing.T) {
		t.Parallel()

		action.requireStepEnv(t, 0, map[string]string{
			"SETUP_BUILDAH_EXTRA_PACKAGES": "${{ inputs.extra-packages }}",
		})
	})

	const jobImage = "ghcr.io/acme/forge-ci-kaniko-job@sha256:4b6e012f34c3c416062a48779f6eee49c993157e6efcb7577e96aafdbe09f82e"

	for _, test := range []struct {
		name string
		env  []string
		argv []string
	}{
		{
			"buildah by default, as setup-buildah",
			[]string{"SETUP_BUILDAH_EXTRA_PACKAGES=jq skopeo"},
			[]string{
				"container", "setup-image-builder", "--image-builder", "buildah", "--job-image", "", "--engine-repository", "", "--install-packages=true", "--probe-build=true", "--print-store=false",
				"--summary=false", "--extra-packages", "jq skopeo",
			},
		},
		{
			"kaniko admits the job image by digest and labels, for an action fetched by URL",
			[]string{
				"CI_IMAGE_BUILDER=kaniko", "CI_IMAGE_BUILDER_JOB_IMAGE=" + jobImage,
				"GITHUB_SERVER_URL=https://forge.example/", "GITHUB_ACTION_REPOSITORY=acme/forge-ci",
			},
			[]string{
				"container", "setup-image-builder", "--image-builder", "kaniko", "--job-image", jobImage, "--engine-repository", "https://forge.example/acme/forge-ci",
				"--install-packages=true", "--probe-build=true", "--print-store=false", "--summary=false", "--extra-packages", "",
			},
		},
		{
			"kaniko names the engine by FORGE_CI_REPOSITORY_URL for a checked-out layer",
			[]string{
				"CI_IMAGE_BUILDER=kaniko", "CI_IMAGE_BUILDER_JOB_IMAGE=" + jobImage,
				"FORGE_CI_REPOSITORY_URL=https://forge.example/acme/forge-ci",
			},
			[]string{
				"container", "setup-image-builder", "--image-builder", "kaniko", "--job-image", jobImage, "--engine-repository", "https://forge.example/acme/forge-ci",
				"--install-packages=true", "--probe-build=true", "--print-store=false", "--summary=false", "--extra-packages", "",
			},
		},
		{
			"kaniko names the engine without the .git of a validated clone URL",
			[]string{
				"CI_IMAGE_BUILDER=kaniko", "CI_IMAGE_BUILDER_JOB_IMAGE=" + jobImage,
				"FORGE_CI_REPOSITORY_URL=https://forge.example/acme/forge-ci.git",
			},
			[]string{
				"container", "setup-image-builder", "--image-builder", "kaniko", "--job-image", jobImage, "--engine-repository", "https://forge.example/acme/forge-ci.git",
				"--install-packages=true", "--probe-build=true", "--print-store=false", "--summary=false", "--extra-packages", "",
			},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			s := newSandbox(t, "setup-image-builder")
			s.write(".forgejo/bin/setup-image-builder.sh", string(reporoot.ReadFile(t, ".forgejo/bin/setup-image-builder.sh")), 0o600)

			got := s.run(script, test.env...)
			if got.status != 0 || !slices.Equal(s.argv(), test.argv) {
				t.Fatalf("status %d argv %q; stderr %s", got.status, s.argv(), got.stderr)
			}
		})
	}

	t.Run("runtime builds require the layered probe to pass", func(t *testing.T) {
		t.Parallel()

		step := workflowStep(t, "runtime-images.yml", "build", "Prepare the selected native builder")
		s := newSandbox(t, "setup-image-builder")
		s.write(".forgejo/bin/setup-image-builder.sh", string(reporoot.ReadFile(t, ".forgejo/bin/setup-image-builder.sh")), 0o600)

		got := s.run(step.Run, "RUNTIME_LAYER_ROOT=.", "CI_IMAGE_BUILDER=buildah", "FAKE_ENGINE_STATUS=17")
		if got.status != 17 || !slices.Contains(s.argv(), "--require-layered-storage") {
			t.Fatalf("runtime setup status %d argv %q; stderr %s", got.status, s.argv(), got.stderr)
		}
	})

	t.Run("preserves the Go owner's refusal status", func(t *testing.T) {
		t.Parallel()

		s := newSandbox(t, "setup-image-builder")
		s.write(".forgejo/bin/setup-image-builder.sh", string(reporoot.ReadFile(t, ".forgejo/bin/setup-image-builder.sh")), 0o600)

		got := s.run(script, "CI_IMAGE_BUILDER=unknown", "FAKE_ENGINE_STATUS=17")
		if got.status != 17 {
			t.Fatalf("Go refusal status was lost: %d; %s", got.status, got.stderr)
		}
	})
}

func TestForgejoBehavior_RuntimeStorageHandoff(t *testing.T) {
	t.Parallel()

	setup := workflowStep(t, "runtime-images.yml", "build", "Prepare the selected native builder")

	build := workflowStep(t, "runtime-images.yml", "build", "Build the unsigned native layout")
	if setup.ID == "" || build.Env["EXPECTED_CONF"] != "${{ steps."+setup.ID+".outputs.storage-conf }}" ||
		build.Env["EXPECTED_STORAGE_ROOT"] != "${{ steps."+setup.ID+".outputs.storage-root }}" {
		t.Fatal("build must consume setup's config and storage root independently")
	}

	for _, tc := range []struct {
		name, builder, expected, actual, driver, status string
		wantBuild                                       bool
	}{
		{"overlay", "buildah", "conf", "conf", "overlay", "0", true},
		{"lost environment", "buildah", "conf", "", "overlay", "0", false},
		{"lost output", "buildah", "", "conf", "overlay", "0", false},
		{"changed config", "buildah", "conf", "other", "overlay", "0", false},
		{"changed runtime", "buildah", "conf", "conf", "overlay", "0", false},
		{"different graph root", "buildah", "conf", "conf", "overlay", "0", false},
		{"different run root", "buildah", "conf", "conf", "overlay", "0", false},
		{"missing file", "buildah", "missing", "missing", "overlay", "0", false},
		{"image default", "buildah", "conf", "conf", "vfs", "0", false},
		{"info failed", "buildah", "conf", "conf", "overlay", "1", false},
		{"kaniko", "kaniko", "", "", "", "1", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			sandbox := newSandbox(t, "setup-image-builder")
			conf := sandbox.write("config/storage.conf", "", 0o600)
			other := sandbox.write("other.conf", "", 0o600)
			sandbox.write(".engine/bin/git", "#!/bin/sh\necho head\n", 0o700)
			sandbox.write(".engine/bin/buildah", `#!/bin/sh
[ "$*" = "info --format {{.store.GraphDriverName}}:{{.store.GraphRoot}}:{{.store.RunRoot}}" ] || exit 1
echo "$DRIVER:$GRAPH_ROOT:$RUN_ROOT"
exit "$INFO_STATUS"
`, 0o700)

			resolvePath := func(kind string) string {
				switch kind {
				case "conf":
					return conf
				case "other":
					return other
				default:
					return kind
				}
			}

			root := sandbox.root + "/containers-storage"
			runtimeDir, graph, run := root+"/run", root+"/graph", root+"/run/containers"

			switch tc.name {
			case "changed runtime":
				runtimeDir = "/tmp"
			case "different graph root":
				graph = "/home/build/.local/share/containers/storage"
			case "different run root":
				run = "/tmp/storage-run-1000/containers"
			}

			got := sandbox.run(build.Run, "PATH="+sandbox.root+"/.engine/bin:/usr/bin:/bin",
				"XDG_RUNTIME_DIR="+runtimeDir, "EXPECTED_STORAGE_ROOT="+root, "GRAPH_ROOT="+graph, "RUN_ROOT="+run,
				"CI_IMAGE_BUILDER="+tc.builder, "EXPECTED_CONF="+resolvePath(tc.expected), "CONTAINERS_STORAGE_CONF="+resolvePath(tc.actual),
				"DRIVER="+tc.driver, "INFO_STATUS="+tc.status, "PLATFORM_MATRIX=[]", "RUNTIME_IMAGE_NAMESPACE=example.org/test",
				"SOURCE_SHA=head", "RUNTIME_RUN_ID=1", "PUBLICATION_REF=refs/heads/main", "TARGET=go", "ARCH=amd64")
			if (got.status == 0) != tc.wantBuild || slices.Contains(sandbox.argv(), "build") != tc.wantBuild {
				t.Fatalf("status %d argv %q; stderr %s", got.status, sandbox.argv(), got.stderr)
			}
		})
	}
}
