// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package live

import (
	"context"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"
	"testing"
)

const nanoComponent = "nanolinter"

type consumerReport struct {
	lint, comment string
}

// ReportsResults follows the Nanolinter component's default-on pr-comment.
func (c ExternalConsumer) ReportsResults() bool { return c.report.comment != "" }

func (c *ExternalConsumer) bindNanolinter(t *testing.T, inputs map[string]any, image string) {
	t.Helper()
	if c.report.lint != "" {
		t.Fatal("expected a single consumer Nanolinter component")
	}
	report, err := consumerReporting(inputs)
	if err != nil {
		t.Fatal(err)
	}
	c.report = report
	if c.ReportsResults() && !regexp.MustCompile(`^[a-zA-Z0-9._:/-]+@sha256:[0-9a-f]{64}$`).MatchString(image) {
		t.Fatal("the checkout-free Reporter requires an operator-pinned NANOLINTER_IMAGE")
	}
	if image != "" {
		inputs["nanolinter-image"] = image
	}
}

func consumerReporting(inputs map[string]any) (consumerReport, error) {
	report := consumerReport{lint: nanoComponent, comment: "PR check results"}
	if job, ok := inputs["job-name"]; ok {
		report.lint, _ = job.(string)
	}
	if job, ok := inputs["pr-comment-job-name"]; ok {
		report.comment, _ = job.(string)
	}
	if report.lint == "" || report.comment == "" {
		return consumerReport{}, ErrVerification
	}
	if value, set := inputs["pr-comment"]; set {
		const enabled = "true"
		switch value {
		case false, "false":
			report.comment = ""
		case true, enabled:
		default:
			return consumerReport{}, fmt.Errorf("expected literal pr-comment: %w", ErrVerification)
		}
	}

	return report, nil
}

// Independent hosting alone does not make arbitrary consumer YAML safe.
// Only the rebound component entries may define jobs. In particular no
// defaults, workflow variables, job overlays or nested includes may reach
// the checkout-free reporter or claim its environment.
func validateConsumerGate(body map[string]any, entries []any, report consumerReport) error {
	if err := validateGateKeys(body); err != nil {
		return err
	}
	names := map[string]bool{"Restricted job profile": true}
	if report.comment != "" {
		if !consumerJobName(report.comment) || names[report.comment] {
			return fmt.Errorf("invalid comment job name: %w", ErrVerification)
		}
		names[report.comment] = true
	}
	for _, raw := range entries {
		if err := reserveConsumerJob(raw, names); err != nil {
			return err
		}
	}

	return nil
}

func validateGateKeys(body map[string]any) error {
	for key := range body {
		switch key {
		case "include", "stages":
		case "workflow":
			if !plainConsumerRules(body[key]) {
				return fmt.Errorf("unsupported consumer workflow rules: %w", ErrVerification)
			}
		default:
			return fmt.Errorf("independent gate refuses consumer key %q: %w", key, ErrVerification)
		}
	}

	return nil
}

func plainConsumerRules(raw any) bool {
	workflow, _ := raw.(map[string]any)
	rules, _ := workflow["rules"].([]any)
	if len(workflow) != 1 || len(rules) == 0 {
		return false
	}
	for _, item := range rules {
		rule, _ := item.(map[string]any)
		for key, value := range rule {
			if _, ok := value.(string); !ok || key != "if" && key != "when" {
				return false
			}
		}
	}

	return true
}

func consumerJobName(name string) bool {
	return regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.: -]*$`).MatchString(name) &&
		!regexp.MustCompile(`^(workflow|include|variables|stages|default|image|services|cache|before_script|after_script)$`).MatchString(name)
}

func reserveConsumerJob(raw any, names map[string]bool) error {
	entry, _ := raw.(map[string]any)
	component, _ := entry["component"].(string)
	inputs, _ := entry["inputs"].(map[string]any)
	if len(entry) != 2 || component == "" || inputs == nil {
		return fmt.Errorf("expected only a pinned component and its inputs: %w", ErrVerification)
	}
	coordinate, _, _ := strings.Cut(component, "@")
	name := path.Base(coordinate)
	if job, set := inputs["job-name"]; set {
		name, _ = job.(string)
	}
	if !consumerJobName(name) || names[name] {
		return fmt.Errorf("unsafe or overlapping consumer job %q: %w", name, ErrVerification)
	}
	names[name] = true

	return nil
}

// ConsumerResults checks the actual consumer pipeline, which also runs
// check and possibly build jobs. The lint-only control keeps its two-job oracle.
func (d *GitLabDriver) ConsumerResults(ctx context.Context, consumer ExternalConsumer, run RunResult, iid, author int64) (int64, error) {
	if !consumer.ReportsResults() || !run.Succeeded() || iid <= 0 || author <= 0 || run.HeadSHA != consumer.Head {
		return 0, ErrVerification
	}
	project := d.projectURL(run.Repo)
	jobs, err := d.indexedPipelineJobs(ctx, project, run.ID, run.HeadSHA)
	if err != nil {
		return 0, err
	}
	tags := slices.Sorted(slices.Values(restrictedRunnerTags(d.endpoint)))
	if !consumer.report.succeeded(jobs, tags) {
		return 0, fmt.Errorf("expected successful lint and optional results jobs on the restricted pool: %w", ErrVerification)
	}

	return d.resultsNote(ctx, project, iid, author)
}

func (r consumerReport) succeeded(jobs map[string]handoffJob, tags []string) bool {
	report := jobs[r.comment]

	return jobs[r.lint].ranOn(tags) && report.Optional && report.assignedTo(tags) && report.Status == conclusionSuccess
}
