// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package snapshotimage_test

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	appsnapshot "github.com/diggsweden/forge-ci/internal/app/snapshotimage"
	"github.com/diggsweden/forge-ci/internal/domain/errs"
	"github.com/diggsweden/forge-ci/internal/domain/snapshotimage"
	"github.com/diggsweden/forge-ci/internal/domain/version"
)

func writeTestSnapshotPlan(t *testing.T, withImage bool) string {
	t.Helper()

	sha := strings.Repeat("a", 40)

	tag, err := version.ComposeSnapshotContainerTag("1.2.3", "manual", "aaaaaaa")
	if err != nil {
		t.Fatal(err)
	}

	plan := snapshotimage.Plan{
		Version:      snapshotimage.Version,
		Enabled:      withImage,
		SourceBranch: "manual",
		SourceSHA:    sha,
		BaseVersion:  "1.2.3",
	}
	if withImage {
		plan.Tag = tag
		plan.Images = []snapshotimage.Image{
			{
				Name:            "app",
				ImageRepository: "registry.example.com/org/app",
				Tag:             tag,
				Platforms:       []string{"linux/amd64"},
				Scan:            true,
				Severity:        "HIGH",
				Signing:         "NONE",
			},
		}
		plan.Builds = []snapshotimage.Build{
			{
				Name:            "app",
				Arch:            "amd64",
				ImageRepository: "registry.example.com/org/app",
				Tag:             tag,
				ContainerFile:   "Containerfile",
				Context:         ".",
			},
		}
	}

	raw, err := json.Marshal(plan)
	if err != nil {
		t.Fatal(err)
	}

	path := filepath.Join(t.TempDir(), "snapshot-plan.json")
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}

	return path
}

func TestValidatePublisher_AllowsNoImagesWithoutCredentials(t *testing.T) {
	t.Parallel()

	planPath := writeTestSnapshotPlan(t, false)
	if err := appsnapshot.ValidatePublisher(appsnapshot.ValidatePublisherInput{
		PlanPath: planPath,
	}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestValidatePublisher_RefusesMissingCredentialsWhenImagesPlanned(t *testing.T) {
	t.Parallel()

	planPath := writeTestSnapshotPlan(t, true)

	if err := appsnapshot.ValidatePublisher(appsnapshot.ValidatePublisherInput{
		PlanPath:        planPath,
		PasswordPresent: true,
	}); !errors.Is(err, errs.ErrValidation) {
		t.Fatalf("missing user err = %v, want ErrValidation", err)
	}

	if err := appsnapshot.ValidatePublisher(appsnapshot.ValidatePublisherInput{
		PlanPath:     planPath,
		RegistryUser: "bot",
	}); !errors.Is(err, errs.ErrValidation) {
		t.Fatalf("missing password err = %v, want ErrValidation", err)
	}

	if err := appsnapshot.ValidatePublisher(appsnapshot.ValidatePublisherInput{
		PlanPath:        planPath,
		RegistryUser:    "bot",
		PasswordPresent: true,
	}); err != nil {
		t.Fatalf("valid credentials err = %v", err)
	}
}

func TestValidatePublisher_RefusesOverlongNamespace(t *testing.T) {
	t.Parallel()

	planPath := writeTestSnapshotPlan(t, false)
	if err := appsnapshot.ValidatePublisher(appsnapshot.ValidatePublisherInput{
		PlanPath:        planPath,
		PublishFiles:    true,
		NamespaceLength: 49,
	}); !errors.Is(err, errs.ErrValidation) {
		t.Fatalf("overlong namespace err = %v, want ErrValidation", err)
	}
}
