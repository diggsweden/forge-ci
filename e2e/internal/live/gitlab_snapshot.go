// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package live

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// SnapshotSource creates a distinct source commit before installing any policy.
func (d *GitLabDriver) SnapshotSource(ctx context.Context, repo Repo, base string) (string, error) {
	project := fmt.Sprintf("%s/projects/%d", strings.TrimRight(d.endpoint.APIBaseURL, "/"), repo.ID)
	body := initialGitLabCommit("test: advance snapshot source", "snapshot-source.txt", "snapshot only\n")
	body["branch"] = "snapshot-check"
	body["start_sha"] = base
	var commit struct {
		ID      string   `json:"id"`
		Parents []string `json:"parent_ids"`
	}
	if err := labExchangeJSON(ctx, d.client, http.MethodPost, project+"/repository/commits", body, &commit); err != nil {
		return "", err
	}
	if commit.ID == base || len(commit.ID) != len(base) || !slices.Equal(commit.Parents, []string{base}) {
		return "", ErrVerification
	}

	return commit.ID, nil
}

// SnapshotArtifacts binds the parent plan and collected receipts to the
// requested source commit, which differs from the pipeline's protected main.
type SnapshotArtifacts struct {
	Plan, Receipts, Bundle []byte
	BundleFilename         string
	Publishers             map[string][]byte
	Epoch                  int64
}

// SnapshotFailureMarkers returns only known literals from the requested
// pipeline and its matching failed child. Never log publisher traces.
func (d *GitLabDriver) SnapshotFailureMarkers(ctx context.Context, repo Repo, run RunResult) string {
	run.Details, run.jobMarkers = "", ""
	d.addFailedJobLogs(ctx, repo.ID, run.ID, &run)
	if _, child, err := d.pipelineChild(ctx, repo, run, "Build: snapshot", gitlabFailed); err == nil {
		d.addFailedJobLogs(ctx, repo.ID, strconv.FormatInt(child, 10), &run)
	}

	return run.FailureMarkers()
}

// Snapshot reads only artifacts of successful jobs on the expected routes.
func (d *GitLabDriver) Snapshot(ctx context.Context, repo Repo, run RunResult, head, producer string, names ...string) (SnapshotArtifacts, error) {
	var out SnapshotArtifacts
	project, child, err := d.pipelineChild(ctx, repo, run, "Build: snapshot", conclusionSuccess)
	if err != nil {
		return out, err
	}
	out.Epoch, err = d.snapshotEpoch(ctx, project, head)
	if err != nil {
		return out, err
	}
	parent, err := d.snapshotJobs(ctx, project, run.ID, run.HeadSHA, "Check: snapshot plan")
	if err != nil {
		return out, err
	}
	jobs, err := d.snapshotJobs(ctx, project, strconv.FormatInt(child, 10), run.HeadSHA, append(names, producer, "Snapshot: collect")...)
	if err != nil {
		return out, err
	}
	out.Plan, out.Receipts, err = d.snapshotMetadata(ctx, parent["Check: snapshot plan"], jobs["Snapshot: collect"])
	if err != nil {
		return out, err
	}
	empty := []string{project + "/repository/tags", project + "/releases"}
	if strings.HasPrefix(producer, "Snapshot: files ") {
		empty = append(empty, project+"/registry/repositories", project+"/variables")
		out.BundleFilename = jobs[producer].filename
		out.Bundle, err = labGetBytes(ctx, d.client, jobs[producer].url, 32<<20)
		if err != nil {
			return out, err
		}
	} else {
		out.Publishers, err = d.snapshotPublishers(ctx, jobs)
		if err != nil {
			return out, err
		}
		out.Bundle = out.Publishers[strings.TrimPrefix(producer, "Snapshot: publish ")]
	}

	if err = d.verifyEmpty(ctx, empty...); err != nil {
		return out, err
	}

	return out, d.verifyEmptyProjectPackages(ctx, project)
}

type snapshotArchive struct {
	url, filename string
}

// Read the complete job archives: single-file downloads hide unplanned outputs.
func (d *GitLabDriver) snapshotMetadata(ctx context.Context, planner, collector snapshotArchive) ([]byte, []byte, error) {
	raw, err := labGetBytes(ctx, d.client, planner.url, 3<<20)
	if err != nil {
		return nil, nil, err
	}
	plan, err := ReadArtifactZip(raw, "", map[string]int64{"snapshot-plan.json": 1 << 20, "snapshot-child.yml": 1 << 20}, 2<<20)
	if err != nil {
		return nil, nil, fmt.Errorf("snapshot planner archive: %w", err)
	}
	raw, err = labGetBytes(ctx, d.client, collector.url, 2<<20)
	if err != nil {
		return nil, nil, err
	}
	collected, err := ReadArtifactZip(raw, "", map[string]int64{"container-images.json": 1 << 20}, 1<<20)
	if err != nil {
		return nil, nil, fmt.Errorf("snapshot collector archive: %w", err)
	}

	return plan["snapshot-plan.json"], collected["container-images.json"], nil
}

func (d *GitLabDriver) snapshotPublishers(ctx context.Context, jobs map[string]snapshotArchive) (map[string][]byte, error) {
	publishers := make(map[string][]byte)
	for job, address := range jobs {
		image, ok := strings.CutPrefix(job, "Snapshot: publish ")
		if !ok {
			continue
		}
		bundle, err := labGetBytes(ctx, d.client, address.url, 64<<20)
		publishers[image] = bundle
		if err != nil {
			return publishers, fmt.Errorf("%s: %w", job, err)
		}
	}

	return publishers, nil
}

func (d *GitLabDriver) snapshotEpoch(ctx context.Context, project, head string) (int64, error) {
	var commit struct {
		ID   string    `json:"id"`
		Date time.Time `json:"committed_date"`
	}
	if err := labGetJSON(ctx, d.client, project+"/repository/commits/"+head, &commit); err != nil {
		return 0, err
	}
	if commit.ID != head || commit.Date.IsZero() {
		return 0, fmt.Errorf("unexpected snapshot source commit: %w", ErrVerification)
	}

	return commit.Date.Unix(), nil
}

// VerifySnapshotControls requires both sides of the publisher scope check.
func (d *GitLabDriver) VerifySnapshotControls(ctx context.Context, repo Repo, run RunResult) error {
	project := fmt.Sprintf("%s/projects/%d", strings.TrimRight(d.endpoint.APIBaseURL, "/"), repo.ID)
	_, err := d.snapshotJobs(ctx, project, run.ID, run.HeadSHA, "build-control", "publisher-control")

	return err
}

func (d *GitLabDriver) snapshotJobs(ctx context.Context, project, pipeline, sha string, names ...string) (map[string]snapshotArchive, error) {
	jobs, err := d.pipelineJobs(ctx, project, pipeline, sha)
	if err != nil {
		return nil, err
	}
	routes := make(map[string][]string, len(names))
	for _, name := range names {
		tags := d.snapshotTags(name)
		if tags == nil {
			return nil, fmt.Errorf("missing snapshot route for %q: %w", name, ErrVerification)
		}
		routes[name] = tags
	}
	if len(jobs) != len(names) || len(routes) != len(names) {
		return nil, fmt.Errorf("unexpected snapshot inventory in pipeline %s: %w", pipeline, ErrVerification)
	}
	if err := checkJobRoutes(jobs, routes); err != nil {
		return nil, err
	}
	artifacts := make(map[string]snapshotArchive, len(names))
	for _, job := range jobs {
		artifacts[job.Name] = snapshotArchive{
			url: fmt.Sprintf("%s/jobs/%d/artifacts", project, job.ID), filename: job.ArtifactsFile.Filename,
		}
	}

	return artifacts, nil
}

func (d *GitLabDriver) snapshotTags(name string) []string {
	tags := restrictedRunnerTags(d.endpoint)
	if strings.HasPrefix(name, "Snapshot: build ") || strings.HasPrefix(name, "Snapshot: artifact ") {
		tags = BuildTags(d.endpoint, "container")
	}

	route := slices.Clone(tags)
	slices.Sort(route)

	return route
}

func (d *GitLabDriver) snapshotProtection(ctx context.Context, project string) error {
	var rule struct {
		Name  string `json:"name"`
		Force *bool  `json:"allow_force_push"`
	}
	endpoint := project + "/protected_branches"
	err := labGetJSON(ctx, d.client, endpoint+"/main", &rule)
	if errors.Is(err, errNotFound) {
		err = labExchangeJSON(ctx, d.client, http.MethodPost, endpoint, map[string]any{fieldName: defaultBranch, "allow_force_push": false}, &rule)
	}
	if err != nil {
		return err
	}
	if rule.Name != defaultBranch || rule.Force == nil || *rule.Force {
		return ErrVerification
	}

	return nil
}

type projectVariable struct {
	Key       string `json:"key"`
	Value     string `json:"value"`
	Scope     string `json:"environment_scope"`
	Protected bool   `json:"protected"`
	Masked    bool   `json:"masked"`
	Raw       bool   `json:"raw"`
}

func (d *GitLabDriver) setProtectedVariable(ctx context.Context, project string, want projectVariable) error {
	want.Protected, want.Raw = true, true
	var got projectVariable
	if err := labExchangeJSON(ctx, d.client, http.MethodPost, project+"/variables", want, &got); err != nil {
		return fmt.Errorf("configure %s: %w", want.Key, err)
	}
	if got != want {
		return fmt.Errorf("protected variable %s: %w", want.Key, ErrVerification)
	}

	return nil
}

// RequestSnapshot installs only publisher-scoped variables and waits on the
// returned API request ID, never a push pipeline for the same commit.
func (d *GitLabDriver) RequestSnapshot(ctx context.Context, repo Repo, base, user, password string) (RunResult, error) {
	if repo.ID <= 0 || base == "" || (user == "") != (password == "") {
		return RunResult{}, ErrMissingInput
	}
	project := fmt.Sprintf("%s/projects/%d", strings.TrimRight(d.endpoint.APIBaseURL, "/"), repo.ID)
	// A fresh snapshot project must not have run CI on either seed push.
	// Check before provisioning the publisher, then recheck after dispatch
	// to catch pipelines that appeared late.
	if err := d.checkSnapshotParents(ctx, project, RunResult{}); err != nil {
		return RunResult{}, err
	}
	if err := d.snapshotProtection(ctx, project); err != nil {
		return RunResult{}, err
	}
	if err := d.setSnapshotPublisher(ctx, project, user, password); err != nil {
		return RunResult{}, err
	}

	run, err := d.requestMain(ctx, repo, base, nil)
	if err != nil || !run.Succeeded() {
		return run, err
	}

	return run, d.checkSnapshotParents(ctx, project, run)
}

func (d *GitLabDriver) checkSnapshotParents(ctx context.Context, project string, run RunResult) error {
	// GitLab omits child pipelines by default. Two parents prove ambiguity.
	var parents []gitlabPipeline
	if err := labGetJSON(ctx, d.client, project+"/pipelines?per_page=2", &parents); err != nil {
		return err
	}
	if run.ID == "" && parents != nil && len(parents) == 0 {
		return nil
	}
	id, err := strconv.ParseInt(run.ID, 10, 64)
	if err == nil && len(parents) == 1 && parents[0].requested(id, run.HeadSHA) {
		return nil
	}

	return fmt.Errorf("unexpected GitLab snapshot parent inventory (count=%d, requested=%q): %w", len(parents), run.ID, ErrVerification)
}

// LinkedPublisher is limited to the two explicit lifecycle fixtures. Other
// project publishers and parent readers remain private-only.
func (d *GitLabDriver) LinkedPublisher(ctx context.Context, t *testing.T, repo Repo, private bool) (string, []byte) {
	t.Helper()
	if private && repo.ObjectFormat != formatSHA256 || !private && repo.ObjectFormat != formatSHA1 {
		t.Fatal("expected a private SHA-256 or public SHA-1 lifecycle fixture")
	}
	project := d.registryProject(ctx, t, repo, private)
	grant := d.registryToken(ctx, t, project, repo.Name, true)

	return grant.Username, []byte(grant.Token)
}

// ConfigureLinkedSnapshot installs the publisher only after the
// consumer's review succeeds, before its merge triggers publication.
func (d *GitLabDriver) ConfigureLinkedSnapshot(ctx context.Context, t *testing.T, repo Repo, private bool, user string, password []byte) {
	t.Helper()
	project := d.registryProject(ctx, t, repo, private)
	if user == "" || len(password) == 0 {
		t.Fatal("missing snapshot project publisher")
	}
	if err := d.setSnapshotPublisher(ctx, project, user, string(password)); err != nil {
		t.Fatal(err)
	}
}

func (d *GitLabDriver) setSnapshotPublisher(ctx context.Context, project, user, password string) error {
	// File-only snapshots must start without any project variables.
	if user == "" && password == "" {
		return d.verifyEmpty(ctx, project+"/variables")
	}
	for key, value := range map[string]string{
		"KUBERNETES_EPHEMERAL_STORAGE_REQUEST": "2Gi", "KUBERNETES_EPHEMERAL_STORAGE_LIMIT": "8Gi",
		"SNAPSHOT_REGISTRY_USER": user, "SNAPSHOT_REGISTRY_PASSWORD": password,
	} {
		want := projectVariable{Key: key, Value: value, Scope: "snapshot/registry", Masked: key == "SNAPSHOT_REGISTRY_PASSWORD"}
		if err := d.setProtectedVariable(ctx, project, want); err != nil {
			return err
		}
	}

	return nil
}
