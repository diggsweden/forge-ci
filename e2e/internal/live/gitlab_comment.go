// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package live

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
)

// ProvisionReporter returns only the bot's user ID. The MR is unprotected;
// its independent policy reserves pr/comment for the checkout-free job.
func (d *GitLabDriver) ProvisionReporter(ctx context.Context, t *testing.T, repo, policy Repo, sha string, private bool) int64 {
	t.Helper()
	project, _ := d.grantProject(ctx, t, repo, private)
	if err := d.ConfirmConsumerPolicy(ctx, repo, policy, sha); err != nil {
		t.Fatal(err)
	}
	grant := d.projectAccessToken(ctx, t, project, repo.Name+"-report", 20)
	if grant.UserID <= 0 {
		t.Fatal("missing Reporter identity")
	}
	want := projectVariable{Key: "PR_COMMENT_TOKEN", Value: grant.Token, Scope: "pr/comment", Masked: true, Raw: true}
	var got projectVariable
	if err := labExchangeJSON(ctx, d.client, http.MethodPost, project+"/variables", want, &got); err != nil || got != want {
		t.Fatal("failed to scope Reporter variable")
	}

	return grant.UserID
}

// ResultsComment checks the optional job independently of pipeline success.
// A zero author requests the missing-token control.
func (d *GitLabDriver) ResultsComment(ctx context.Context, run RunResult, layer PublishedLayer, iid, author int64) (int64, error) {
	project := d.projectURL(run.Repo)
	var jobs []checkJob
	if err := labGetJSON(ctx, d.client, project+"/pipelines/"+run.ID+"/jobs?per_page=100", &jobs); err != nil {
		return 0, err
	}
	tags := restrictedRunnerTags(d.endpoint)
	report, err := resultsJob(run, jobs, tags)
	if err != nil {
		if id := failedCommentLint(run, jobs, tags); id != 0 {
			trace, readErr := labGetText(ctx, d.client, fmt.Sprintf("%s/jobs/%d/trace", project, id), 8<<20)
			if readErr != nil {
				return 0, fmt.Errorf("nanolinter job %d: trace unavailable: %w", id, err)
			}

			return 0, fmt.Errorf("nanolinter job %d: %s: %w", id, commentLintMarkers(trace, layer, run.Repo), err)
		}

		return 0, err
	}
	if author == 0 {
		trace, traceErr := labGetText(ctx, d.client, fmt.Sprintf("%s/jobs/%d/trace", project, report.ID), 1<<20)
		if traceErr != nil || report.Status != gitlabFailed || !strings.Contains(trace, "PR check results were not posted as a comment: PR_COMMENT_TOKEN is not available to this job.") {
			return 0, ErrVerification
		}
	} else if report.Status != conclusionSuccess {
		return 0, ErrVerification
	}

	return d.resultsNote(ctx, project, iid, author)
}

// Never read the Reporter job's trace for lint diagnostics. Require a unique
// mandatory lint job in the selected pipeline, on its expected runner route.
func failedCommentLint(run RunResult, jobs []checkJob, tags []string) int64 {
	if len(jobs) >= 100 {
		return 0
	}
	var id int64
	seen := make(map[int64]bool)
	for _, job := range jobs {
		if seen[job.ID] {
			return 0
		}
		seen[job.ID] = true
		if job.Name != nanoComponent {
			continue
		}
		if id != 0 || job.Optional || job.Status != gitlabFailed || !job.belongsTo(run.ID, run.HeadSHA) ||
			!job.assignedTo(slices.Sorted(slices.Values(tags))) {
			return 0
		}
		id = job.ID
	}

	return id
}

// These are observations, not proof of which command failed. In particular,
// Git often drops the path from a credential prompt shared by both projects.
func commentLintMarkers(trace string, layer PublishedLayer, repo Repo) string {
	var markers []string
	for line := range strings.Lines(trace) {
		output := gitlabTraceFrame.ReplaceAllString(strings.TrimRight(line, "\r\n"), "")
		marker := commentLintLine(output, layer, repo)
		if marker != "" && !slices.Contains(markers, marker) {
			markers = append(markers, marker)
		}
	}
	if len(markers) == 0 {
		return "no known markers"
	}

	return strings.Join(markers, ", ")
}

func commentLintLine(line string, layer PublishedLayer, repo Repo) string {
	switch {
	case strings.Contains(line, "Getting source from Git repository"):
		return "runner-checkout"
	case strings.Contains(line, `Executing "step_script" stage of the job script`):
		return "runner-script"
	case strings.HasPrefix(line, "cannot fetch the merge request's target branch "):
		return "target-fetch-failed"
	case strings.HasPrefix(line, "nanolinter gate failed — "):
		return "lint-gate-failed"
	case strings.HasSuffix(line, "Job failed: exit code 128"), strings.HasSuffix(line, "Job failed: command terminated with exit code 128"):
		return "exit-128"
	case strings.HasPrefix(line, "fatal: could not read Username for "):
		return commentUsernameMarker(line, layer, repo)
	default:
		return consumerFailureLine(line)
	}
}

func commentUsernameMarker(line string, layer PublishedLayer, repo Repo) string {
	value, opened := strings.CutPrefix(line, "fatal: could not read Username for '")
	target, _, quoted := strings.Cut(value, "': ")
	base := strings.TrimSuffix(layer.WebBaseURL, "/")
	if opened && quoted && strings.HasPrefix(base, "https://") {
		switch strings.TrimSuffix(target, "/") {
		case base:
			return "username-host-only"
		case base + "/" + layer.OwnerRepo + ".git":
			return "username-engine"
		case base + "/" + repo.Owner + "/" + repo.Name + ".git":
			return "username-consumer"
		}
	}

	return "username-unknown"
}

func (d *GitLabDriver) resultsNote(ctx context.Context, project string, iid, author int64) (int64, error) {
	var notes []resultNote
	if err := labGetJSON(ctx, d.client, fmt.Sprintf("%s/merge_requests/%d/notes?per_page=100", project, iid), &notes); err != nil {
		return 0, err
	}
	if len(notes) >= 100 {
		return 0, ErrVerification
	}

	return resultsNoteID(notes, author)
}

func resultsJob(run RunResult, jobs []checkJob, restricted []string) (checkJob, error) {
	if !run.Succeeded() || len(jobs) != 2 || jobs[0].ID == jobs[1].ID {
		return checkJob{}, ErrVerification
	}
	lint, report := jobs[0], jobs[1]
	if report.Name == nanoComponent {
		lint, report = report, lint
	}
	tags := slices.Sorted(slices.Values(restricted))
	if !lint.matches(run, nanoComponent, tags) || report.Name != "PR check results" || !report.Optional ||
		!report.belongsTo(run.ID, run.HeadSHA) || !report.assignedTo(tags) {
		return checkJob{}, ErrVerification
	}

	return report, nil
}

type resultNote struct {
	ID     int64  `json:"id"`
	System bool   `json:"system"`
	Body   string `json:"body"`
	Author struct {
		ID int64 `json:"id"`
	} `json:"author"`
}

func (note resultNote) valid(author int64, body string) bool {
	return note.ID > 0 && author != 0 && note.Author.ID == author && strings.TrimSpace(body) != ""
}

func resultsNoteID(notes []resultNote, author int64) (int64, error) {
	const marker = "<!-- forge-ci:pr-check-results -->"
	var id int64
	for _, note := range notes {
		body, marked := strings.CutPrefix(note.Body, marker)
		if note.System || !marked {
			continue
		}
		if id != 0 || !note.valid(author, body) {
			return 0, ErrVerification
		}
		id = note.ID
	}
	if author != 0 && id == 0 {
		return 0, ErrVerification
	}

	return id, nil
}
