// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

//go:build linux

package forgejobehavior

import (
	"strings"
	"testing"

	"github.com/diggsweden/forge-ci/internal/testutil/repositorycases"
)

func TestBootstrapRepositoryNames_MatchAdapterAddressing(t *testing.T) {
	t.Parallel()

	for _, workflow := range []string{"prepare-release.yml", "sign-and-publish-release.yml", "base-image-lifecycle.yml", "verify-base-container-images.yml", "release-images.yml"} {
		stepName := "Validate trust coordinates"
		if workflow == "prepare-release.yml" {
			stepName = "Validate trust coordinate"
		}

		selected := workflowStep(t, workflow, "coordinates", stepName)

		for _, tc := range repositorycases.OwnerName() {
			for _, fullURL := range []bool{false, true} {
				raw := tc.Path
				if fullURL {
					raw = "https://forge.example/" + raw + ".git"
				}

				t.Run(workflow+"/"+raw, func(t *testing.T) {
					t.Parallel()
					box := newSandbox(t, "coordinates")

					got := box.run(selected.Run, "STAGE_REQUIRED=true", "FLAVORS_INPUT=core", "HELPERS_REPOSITORY_INPUT="+raw,
						"SERVER_URL=https://forge.example", "TRANSPARENCY_LOG_INPUT=none",
						"SIGNER_IMAGE_INPUT=forge.example/org/app__tools--signer@sha256:"+strings.Repeat("a", 64))
					if (got.status == 0) != tc.Valid {
						t.Fatalf("status=%d, want valid=%v: %s", got.status, tc.Valid, got.stderr)
					}

					if tc.Valid && !strings.Contains(box.output(), "helpers_repository=https://forge.example/"+tc.Path+".git\n") {
						t.Fatalf("source spelling changed: %q", box.output())
					}
				})
			}
		}
	}
}
