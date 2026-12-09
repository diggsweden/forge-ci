// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

// Package gitlabrelease implements typed GitLab release orchestration helpers
// in Go so .gitlab/bin/release.sh can shed stateful bash loops and handoff glue.
package gitlabrelease

import (
	"bufio"
	"fmt"
	"os"
	"strings"
)

// FixedReleaseJobs lists the ordered canonical GitLab release pipeline job
// names whose completion is recorded in the release summary.
var FixedReleaseJobs = []string{
	"Check: signing access",
	"Check: publishing access",
	"Check: registry access",
	"Check: release request",
	"Check: consumer checks",
	"Prepare: changelog",
	"Prepare: version (java)",
	"Prepare: version (node)",
	"Prepare: version (rust)",
	"Prepare: release commit and tag",
	"Build: java",
	"Build: node",
	"Build: go",
	"Build: rust",
	"Build: android",
	"Build: release files",
	"Images: plan",
	"Images: build (amd64)",
	"Images: build (arm64)",
	"Images: publish",
	"Sign: files and images",
	"Promote: images",
	"Publish: release",
	"Publish: tidy up",
	"Publish: npm packages",
}

// SummaryJobsInput describes the runtime flags that select which GitLab
// release jobs actually executed in a successful pipeline.
type SummaryJobsInput struct {
	PlannedJobsFile string
	ImagesEnabled   bool
	Arm64TagsJSON   string
	BaseStages      string
}

// SelectSummaryJobs returns the ordered list of "<job>=success" entries for
// `forge-ci report release`, replacing the hardcoded bash loop in
// `.gitlab/bin/release.sh`.
func SelectSummaryJobs(in SummaryJobsInput) ([]string, error) {
	planned, orderedPlanned, err := readPlannedJobs(in.PlannedJobsFile)
	if err != nil {
		return nil, err
	}

	arm64Empty := strings.TrimSpace(in.Arm64TagsJSON) == "" || strings.TrimSpace(in.Arm64TagsJSON) == "[]"
	hasBases := strings.TrimSpace(in.BaseStages) != ""

	jobs := make([]string, 0, len(FixedReleaseJobs))
	for _, name := range FixedReleaseJobs {
		if isPlanScopedJob(name) && !planned[name] {
			continue
		}

		if isRegistryScopedJob(name) && !in.ImagesEnabled && !hasBases {
			continue
		}

		if strings.HasPrefix(name, "Images: ") && !in.ImagesEnabled {
			continue
		}

		if name == "Images: build (arm64)" && arm64Empty {
			continue
		}

		jobs = append(jobs, name+"=success")
	}

	for _, name := range orderedPlanned {
		if strings.HasPrefix(name, "Images: base") {
			jobs = append(jobs, name+"=success")
		}
	}

	return jobs, nil
}

func isRegistryScopedJob(name string) bool {
	return name == "Check: registry access" ||
		name == "Promote: images" ||
		name == "Publish: tidy up"
}

func isPlanScopedJob(name string) bool {
	if name == "Build: release files" {
		return false
	}

	return strings.HasPrefix(name, "Prepare: version (") ||
		strings.HasPrefix(name, "Build: ") ||
		name == "Publish: npm packages"
}

func readPlannedJobs(path string) (map[string]bool, []string, error) {
	f, err := os.Open(path) //nolint:gosec // caller-provided planned-jobs file path
	if err != nil {
		return nil, nil, fmt.Errorf("open planned jobs %s: %w", path, err)
	}
	defer func() { _ = f.Close() }()

	set := make(map[string]bool)

	var ordered []string

	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}

		if !set[line] {
			set[line] = true
			ordered = append(ordered, line)
		}
	}

	if err := scanner.Err(); err != nil {
		return nil, nil, fmt.Errorf("read planned jobs %s: %w", path, err)
	}

	return set, ordered, nil
}
