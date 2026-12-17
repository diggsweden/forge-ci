// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package live

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"
)

type releaseGate struct {
	parent, child, job int64
}

type releaseBridge struct {
	Name   string `json:"name"`
	Status string `json:"status"`
	Child  *struct {
		ID      int64  `json:"id"`
		Project int64  `json:"project_id"`
		SHA     string `json:"sha"`
		Status  string `json:"status"`
	} `json:"downstream_pipeline"`
}

func stopped(status string) bool {
	return status == gitlabFailed || status == gitlabCanceled || status == jobSkipped
}

func (b releaseBridge) observe(repo Repo, sha string, queued bool) (bool, error) {
	if b.Name != "release" || stopped(b.Status) {
		return false, fmt.Errorf("unexpected release bridge %q status=%s: %w", b.Name, b.Status, ErrVerification)
	}
	if b.Child == nil {
		return queued && b.Status == "waiting_for_resource", nil
	}
	if queued || b.Child.Project != repo.ID || b.Child.ID <= 0 || b.Child.SHA != sha {
		return false, fmt.Errorf("unexpected child %d (queued=%t): %w", b.Child.ID, queued, ErrVerification)
	}

	return true, nil
}

func (d *GitLabDriver) requestParent(ctx context.Context, project string, trigger Trigger) (int64, error) {
	var runs []gitlabPipeline
	if err := labGetJSON(ctx, d.client, project+"/pipelines?"+pipelineQuery(trigger), &runs); err != nil {
		return 0, err
	}
	if len(runs) == 0 {
		return 0, nil
	}
	if len(runs) != 1 || !runs[0].matches(trigger) || stopped(runs[0].Status) {
		return 0, fmt.Errorf("expected one active release request, found %d (parent=%d status=%s): %w",
			len(runs), runs[0].ID, runs[0].Status, ErrVerification)
	}

	return runs[0].ID, nil
}

func (d *GitLabDriver) gate(ctx context.Context, repo Repo, project string, trigger Trigger, queued bool) (releaseGate, error) {
	var gate releaseGate
	err := observeLab(ctx, func() (bool, error) {
		parent, err := d.requestParent(ctx, project, trigger)
		if err != nil || parent == 0 {
			return false, err
		}
		gate.parent = parent
		var bridges []releaseBridge
		if err := labGetJSON(ctx, d.client, fmt.Sprintf("%s/pipelines/%d/bridges", project, gate.parent), &bridges); err != nil {
			return false, err
		}
		if len(bridges) == 0 {
			return false, nil
		}
		if len(bridges) != 1 {
			return false, ErrVerification
		}
		if child := bridges[0].Child; child != nil {
			gate.child = child.ID
		}

		return bridges[0].observe(repo, trigger.HeadSHA, queued)
	})
	if err != nil || queued {
		return gate, err
	}
	gate.job, err = d.manualGate(ctx, project, gate.child)

	return gate, err
}

func (d *GitLabDriver) manualGate(ctx context.Context, project string, child int64) (int64, error) {
	var id int64
	err := observeLab(ctx, func() (bool, error) {
		var jobs []handoffJob
		if err := labGetJSON(ctx, d.client, fmt.Sprintf("%s/pipelines/%d/jobs", project, child), &jobs); err != nil {
			return false, err
		}
		var err error
		id, err = gateID(jobs)

		return id > 0, err
	})

	return id, err
}

func gateID(jobs []handoffJob) (int64, error) {
	if len(jobs) == 0 {
		return 0, nil
	}
	if len(jobs) != 2 {
		return 0, ErrVerification
	}
	ready := false
	var id int64
	for _, job := range jobs {
		if job.Optional || stopped(job.Status) {
			return 0, ErrVerification
		}
		if job.Name == "prepared" {
			ready = job.Status == conclusionSuccess
		}
		if job.Name == "publication-gate" && job.Status == gitlabManual {
			id = job.ID
		}
	}
	if !ready {
		return 0, nil
	}

	return id, nil
}

func (d *GitLabDriver) playGate(ctx context.Context, project string, trigger Trigger, gate releaseGate) error {
	if err := labSendJSON(ctx, d.client, http.MethodPost, fmt.Sprintf("%s/jobs/%d/play", project, gate.job), struct{}{}); err != nil {
		return err
	}

	return observeLab(ctx, func() (bool, error) {
		run, done, err := d.pollLatestPipeline(ctx, project+"/pipelines?"+pipelineQuery(trigger), trigger)
		if err != nil || !done || run.Status == gitlabManual {
			return false, err
		}
		if !run.Succeeded() || run.ID != strconv.FormatInt(gate.parent, 10) {
			return false, ErrVerification
		}

		return true, nil
	})
}

// VerifySerialization admits a second request only after the first child
// reaches a blocking manual job. Its parent must queue without a child.
func (d *GitLabDriver) VerifySerialization(ctx context.Context, repo Repo, sha string) error {
	project := fmt.Sprintf("%s/projects/%d", strings.TrimRight(d.endpoint.APIBaseURL, "/"), repo.ID)
	request := func(tag string, queued bool) (releaseGate, Trigger, error) {
		trigger := Trigger{Kind: TriggerTag, Tag: tag, HeadSHA: sha}
		if err := labSendJSON(ctx, d.client, http.MethodPost, project+"/repository/tags", map[string]string{"tag_name": tag, gitlabFieldRef: sha}); err != nil {
			return releaseGate{}, trigger, err
		}
		gate, err := d.gate(ctx, repo, project, trigger, queued)

		return gate, trigger, err
	}
	first, firstTrigger, err := request("release-request/v0.0.1", false)
	if err != nil {
		return err
	}
	waiting, nextTrigger, err := request("release-request/v0.0.2", true)
	if err != nil {
		return err
	}
	if waiting.parent == first.parent {
		return ErrVerification
	}
	if err = d.playGate(ctx, project, firstTrigger, first); err != nil {
		return err
	}
	second, err := d.gate(ctx, repo, project, nextTrigger, false)
	if err != nil {
		return err
	}
	if second.parent != waiting.parent || second.child == first.child || second.job == first.job {
		return ErrVerification
	}

	return d.playGate(ctx, project, nextTrigger, second)
}
