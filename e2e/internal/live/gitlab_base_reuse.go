// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package live

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// VerifyBaseReuse checks the base-images fixture's two promotion stages.
// Equal digests alone cannot distinguish reuse from a fresh promotion.
func (d *GitLabDriver) VerifyBaseReuse(ctx context.Context, first, second RunResult, inventory []byte) error {
	if first.Repo.ID <= 0 || first.Repo.ID != second.Repo.ID || first.ID == second.ID ||
		first.Repo.PublicationProject == "" || first.Repo.PublicationProject != second.Repo.PublicationProject ||
		d.endpoint.OCIRegistry == nil {
		return fmt.Errorf("expected two GitLab releases sharing a base repository: %w", ErrVerification)
	}

	host := strings.TrimPrefix(strings.TrimRight(d.endpoint.OCIRegistry.BaseURL, "/"), "https://")
	repository := host + "/" + strings.ToLower(first.Repo.PublicationProject+"/"+first.Repo.Name) + "/bases"
	before, err := d.baseProjections(ctx, first, repository, false)
	if err != nil {
		return fmt.Errorf("first release %s: %w", first.ID, err)
	}
	after, err := d.baseProjections(ctx, second, repository, true)
	if err != nil {
		return fmt.Errorf("second release %s: %w", second.ID, err)
	}

	return checkBaseInventory(before, after, inventory)
}

func checkBaseInventory(before, after map[string]string, inventory []byte) error {
	var signed map[string]json.RawMessage
	if err := json.Unmarshal(inventory, &signed); err != nil || len(signed) != len(before) {
		return fmt.Errorf("invalid signed base inventory: %w", ErrVerification)
	}
	for flavor, projection := range before {
		if after[flavor] != projection || projection != "base "+flavor+": "+string(signed[flavor]) {
			return fmt.Errorf("base %s changed digest or input ID across releases: %w", flavor, ErrVerification)
		}
	}

	return nil
}

func (d *GitLabDriver) baseProjections(ctx context.Context, run RunResult, repository string, reuse bool) (map[string]string, error) {
	project, child, err := d.releaseChild(ctx, run.Repo, run, conclusionSuccess)
	if err != nil {
		return nil, err
	}
	index, err := d.indexedPipelineJobs(ctx, project, strconv.FormatInt(child, 10), run.HeadSHA)
	if err != nil {
		return nil, err
	}

	projections := make(map[string]string)
	for _, stage := range []string{"base", "tools+debug"} {
		name := "Images: base sign and promote (" + stage + ")"
		job := index[name]
		if job.Status != conclusionSuccess || job.Optional || job.Runner.ID <= 0 {
			return nil, fmt.Errorf("missing successful required job %s: %w", name, ErrVerification)
		}
		trace, err := labGetText(ctx, d.client, fmt.Sprintf("%s/jobs/%d/trace", project, job.ID), 8<<20)
		if err != nil {
			return nil, err
		}
		if gitlabCheckpoint(trace, "base stage "+stage+": already promoted and verified; reused.") != reuse {
			return nil, fmt.Errorf("%s expected verified reuse=%t: %w", name, reuse, ErrVerification)
		}
		if err := readBaseProjections(trace, stage, repository, projections); err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
	}

	return projections, nil
}

// rc_base_promote prints the exact handoff JSON after each flavor label.
var baseProjectionLine = regexp.MustCompile(`^base ([a-z][a-z0-9-]*): \{"ref":"([^"@]+)@sha256:[0-9a-f]{64}","input_id":"[0-9a-f]{64}"\}$`)

func readBaseProjections(trace, stage, repository string, projections map[string]string) error {
	want := make(map[string]bool)
	for flavor := range strings.SplitSeq(stage, "+") {
		want[flavor] = true
	}
	for line := range strings.Lines(trace) {
		if !strings.HasSuffix(line, "\n") {
			continue
		}
		output := gitlabTraceFrame.ReplaceAllString(strings.TrimRight(line, "\r\n"), "")
		match := baseProjectionLine.FindStringSubmatch(output)
		if match == nil {
			continue
		}
		if !want[match[1]] || match[2] != repository {
			return fmt.Errorf("unexpected or duplicate projection for %s: %w", match[1], ErrVerification)
		}
		projections[match[1]] = output
		delete(want, match[1])
	}
	for flavor := range want {
		return fmt.Errorf("missing verified projection for %s: %w", flavor, ErrVerification)
	}

	return nil
}
