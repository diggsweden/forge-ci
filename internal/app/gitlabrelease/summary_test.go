// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package gitlabrelease_test

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/diggsweden/forge-ci/internal/app/gitlabrelease"
)

func TestSelectSummaryJobs_FiltersByPlanAndFlags(t *testing.T) {
	t.Parallel()

	plannedPath := filepath.Join(t.TempDir(), "planned-jobs")

	content := "Build: go\nImages: base (core)\n"
	if err := os.WriteFile(plannedPath, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	jobs, err := gitlabrelease.SelectSummaryJobs(gitlabrelease.SummaryJobsInput{
		PlannedJobsFile: plannedPath,
		ImagesEnabled:   false,
		Arm64TagsJSON:   "[]",
		BaseStages:      "core",
	})
	if err != nil {
		t.Fatalf("SelectSummaryJobs: %v", err)
	}

	if !slices.Contains(jobs, "Build: go=success") {
		t.Errorf("expected Build: go=success in %v", jobs)
	}

	if !slices.Contains(jobs, "Check: registry access=success") {
		t.Errorf("expected Check: registry access=success when BaseStages is set")
	}

	if !slices.Contains(jobs, "Promote: images=success") {
		t.Errorf("expected Promote: images=success when BaseStages is set")
	}

	if !slices.Contains(jobs, "Publish: tidy up=success") {
		t.Errorf("expected Publish: tidy up=success when BaseStages is set")
	}

	if !slices.Contains(jobs, "Images: base (core)=success") {
		t.Errorf("expected Images: base (core)=success in %v", jobs)
	}

	if slices.Contains(jobs, "Build: rust=success") {
		t.Errorf("unexpected unplanned job Build: rust in %v", jobs)
	}

	if slices.Contains(jobs, "Images: plan=success") {
		t.Errorf("unexpected Images: plan when ImagesEnabled=false")
	}
}

func TestSelectSummaryJobs_SkipsRegistryJobsWithoutImagesOrBases(t *testing.T) {
	t.Parallel()

	plannedPath := filepath.Join(t.TempDir(), "planned-jobs")
	if err := os.WriteFile(plannedPath, []byte("Build: go\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	jobs, err := gitlabrelease.SelectSummaryJobs(gitlabrelease.SummaryJobsInput{
		PlannedJobsFile: plannedPath,
		ImagesEnabled:   false,
		Arm64TagsJSON:   "[]",
		BaseStages:      "",
	})
	if err != nil {
		t.Fatalf("SelectSummaryJobs: %v", err)
	}

	for _, omitted := range []string{
		"Check: registry access=success",
		"Promote: images=success",
		"Publish: tidy up=success",
	} {
		if slices.Contains(jobs, omitted) {
			t.Errorf("unexpected registry-scoped job %q when ImagesEnabled=false and BaseStages is empty: %v", omitted, jobs)
		}
	}

	if !slices.Contains(jobs, "Publish: release=success") {
		t.Errorf("expected Publish: release=success in %v", jobs)
	}
}
