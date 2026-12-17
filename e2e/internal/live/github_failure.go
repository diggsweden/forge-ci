// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package live

import (
	"context"
	"fmt"
	"strings"

	"github.com/google/go-github/v91/github"
)

// Keep failed step names for RejectedFor. Only the separate marker stream is
// suitable for test output, and annotations never enter rejection evidence.
func failedGitHubSteps(ctx context.Context, actions *github.ActionsService, checks *github.ChecksService, repo Repo, id int64) (string, string) {
	var details, markers strings.Builder
	opts := &github.ListWorkflowJobsOptions{PerPage: 100}
	for {
		jobs, resp, err := actions.ListWorkflowJobs(ctx, repo.Owner, repo.Name, id, opts)
		if err != nil {
			break
		}
		for _, job := range jobs.Jobs {
			for _, step := range job.GetSteps() {
				if step.GetConclusion() == conclusionFailure {
					details.WriteString(step.GetName())
					details.WriteByte('\n')
				}
			}
			if job.GetConclusion() == conclusionFailure && job.GetID() > 0 {
				markers.WriteString(githubJobFailure(ctx, checks, repo, job))
				markers.WriteByte('\n')
			}
		}
		if resp.NextPage <= opts.Page {
			break
		}
		opts.Page = resp.NextPage
	}

	return details.String(), markers.String()
}

func githubJobFailure(ctx context.Context, checks *github.ChecksService, repo Repo, job *github.WorkflowJob) string {
	var out strings.Builder
	fmt.Fprintf(&out, "job %d", job.GetID())
	for _, label := range []string{"Build android-library", "Build android", "Build gradle-service", "Build gradle", "Nanolinter", prCheckResults} {
		if job.GetName() == label || strings.HasSuffix(job.GetName(), " / "+label) {
			out.WriteString(" " + label)
		}
	}
	for _, step := range job.GetSteps() {
		if step.GetConclusion() != conclusionFailure {
			continue
		}
		if step.GetNumber() > 0 {
			fmt.Fprintf(&out, "; step %d", step.GetNumber())
		}
		if labels := knownTraceMarkers(step.GetName()); labels != "" {
			out.WriteString(" " + labels)
		}
	}
	if checks != nil {
		rows, _ := githubJobAnnotations(ctx, checks, repo, job)
		writeAnnotationMarkers(&out, rows)
	}

	return out.String()
}

// GradleFailureMarkers are fixed literals shared by the hosted fixture and
// annotation reader. Never interpolate a matching log line into an annotation.
func GradleFailureMarkers() []string {
	return []string{"Execution failed for task", "Gradle build daemon disappeared", "SDK location not found",
		"Android resource linking failed", "Lint found errors", "Failed to install", "SDK directory is not writable",
		"Could not resolve", "Could not download", "Could not create", "Permission denied", "Read timed out",
		"Verification of Gradle distribution failed", "Could not determine the dependencies", "requires Java",
		"was not found in any of the following sources", "There were failing tests", "Compilation error"}
}

func writeAnnotationMarkers(out *strings.Builder, rows []*github.CheckRunAnnotation) {
	markers := append(GradleFailureMarkers(), "Android Gradle invocation failed", "Android evidence check failed", "Android missing AAR", "kotlin-ktlint", "kotlin-detekt")
	for _, reason := range []string{"missing report", "wrong suite", "wrong counts", "invalid testcase", "missing testcase"} {
		markers = append(markers, "Android debug "+reason, "Android release "+reason)
	}
	for _, marker := range markers {
		for _, row := range rows {
			if strings.Contains(row.GetMessage(), marker) || strings.Contains(row.GetTitle(), marker) {
				out.WriteString("; " + marker)

				break
			}
		}
	}
}
