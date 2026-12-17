// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

//go:build live && hosted

package live_test

import (
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/diggsweden/forge-ci/e2e/internal/live"
	"github.com/google/go-github/v91/github"
)

func TestHosted_ForkPrivateDependencies(t *testing.T) {
	t.Run(liveCase(t, "github"), func(t *testing.T) {
		if os.Getenv("FORGE_CI_E2E_FORK_REPO") == "" {
			t.Skip("requires an existing public fork PR")
		}
		number := func(key string) int64 {
			t.Helper()
			n, err := strconv.ParseInt(requiredEnv(t, key), 10, 64)
			if err != nil || n <= 0 {
				t.Fatalf("expected positive %s", key)
			}

			return n
		}
		driver := openGitHubDriver(t)
		repo := live.Repo{Owner: driver.Owner(), Name: requiredEnv(t, "FORK_REPO"), ID: number("FORK_REPO_ID")}
		pr, id := number("FORK_PR"), number("FORK_RUN_ID")
		head := requiredEnv(t, "FORK_HEAD")
		layer, sha := requiredEnv(t, "LAYER_REPO"), requiredEnv(t, "ENGINE_REF")
		run, jobs, err := driver.ForkRun(workContext(t), repo, int(pr), id, head)
		if err != nil {
			t.Fatal(err)
		}
		if run.GetConclusion() != "failure" || len(sha) != 40 {
			t.Fatal("expected a failed fork PR run and a full engine pin")
		}
		var builds, refused int
		var expected string
		for _, ref := range run.GetReferencedWorkflows() {
			for family, label := range map[string]string{"maven": "Maven", "npm": "npm", "gradle-app": "Gradle"} {
				if ref.GetPath() == layer+"/.github/workflows/build-"+family+".yml@"+sha && ref.GetSHA() == sha {
					builds++
					expected = " / Build: " + label
				}
			}
		}
		for _, job := range jobs {
			if forkRefusal(t, job) {
				if expected == "" || !strings.HasSuffix(job.GetName(), expected) {
					t.Fatal("the refusing job does not match the pinned build workflow")
				}
				annotations, err := driver.ForkJobAnnotations(workContext(t), repo, job)
				if err != nil {
					t.Fatal(err)
				}
				requireForkDiagnostic(t, annotations)
				refused++
				t.Logf("%s PR #%d fork=%d head=%s run=%d refused by job=%d", repo.Name, pr, run.GetHeadRepository().GetID(), head, id, job.GetID())
			}
		}
		if builds != 1 || refused != 1 {
			t.Fatalf("expected one pinned dependency build and one refusal, got %d and %d", builds, refused)
		}
	})
}

func requireForkDiagnostic(t *testing.T, annotations []*github.CheckRunAnnotation) {
	t.Helper()
	for _, row := range annotations {
		if row.GetAnnotationLevel() == "failure" && row.GetTitle() == "Refused trigger event" &&
			strings.HasPrefix(row.GetMessage(), `trigger event "pull_request" is not allowed (allowed: `) {
			return
		}
	}
	t.Fatal("missing pull_request event refusal annotation on the fork guard job")
}

func forkRefusal(t *testing.T, job *github.WorkflowJob) bool {
	t.Helper()
	const guard = "Refuse private dependency access from fork pull requests"
	for i, step := range job.Steps {
		if step.GetName() != guard {
			continue
		}
		if job.GetConclusion() != "failure" || step.GetConclusion() != "failure" {
			t.Fatal("the fork guard must fail its job")
		}
		for _, before := range job.Steps[:i] {
			if before.GetName() != "Set up job" && before.GetName() != "Initialize containers" {
				t.Fatal("workflow step preceded the fork guard")
			}
		}
		checked := false
		for _, after := range job.Steps[i+1:] {
			name := after.GetName()
			if name == "Complete job" || name == "Stop containers" || strings.HasPrefix(name, "Post ") {
				continue
			}
			if name == guard || after.GetConclusion() != "skipped" {
				t.Fatal("duplicate guard or workflow step ran after refusal")
			}
			checked = checked || name == "Checkout repository"
		}
		if !checked {
			t.Fatal("missing skipped checkout")
		}

		return true
	}

	return false
}
