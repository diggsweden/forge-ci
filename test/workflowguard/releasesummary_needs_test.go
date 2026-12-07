// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package workflowguard

import (
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	appsummary "github.com/diggsweden/forge-ci/internal/app/summary"
	domainsummary "github.com/diggsweden/forge-ci/internal/domain/summary"
	"github.com/diggsweden/forge-ci/internal/testutil/reporoot"
)

// TestReleaseSummary_JobResultsMatchOrchestrator pins the job ids and outputs
// `report release` reads from JOB_RESULTS to the orchestrator: the map names
// exactly those fields, never whole needs, every id is a job the summary job
// needs, and every output read is one that job's workflow declares. A renamed job or output would
// otherwise leave its row silently empty, which the summary reports as a
// job that never ran.
func TestReleaseSummary_JobResultsMatchOrchestrator(t *testing.T) {
	t.Parallel()

	doc, err := effectiveWorkflow(reporoot.ReadFile(t, ".github/workflows/release-orchestrator.yml"))
	require.NoError(t, err)

	jobs := mappingChild(doc, "jobs")
	summary := mappingChild(jobs, "release-summary")
	require.NotNil(t, summary)

	needList := mappingChild(summary, "needs").Content

	needs := make([]string, 0, len(needList))
	for _, need := range needList {
		needs = append(needs, need.Value)
	}

	var jobResults string

	for _, step := range mappingChild(summary, "steps").Content {
		if scalarChild(step, "run") == "forge-ci report release" {
			jobResults = scalarChild(mappingChild(step, "env"), "JOB_RESULTS")
		}
	}

	require.NotEmpty(t, jobResults, "the release summary step passes the job results")

	// Whole needs carries every output of every job, the config plan too,
	// into one variable, which the kernel caps at 128 KiB.
	require.NotRegexp(t, `(?i)tojson\(\s*needs\s*\)`, jobResults, "pass only the results and outputs the summary reads")

	// With each expression standing in for a JSON string, the map is the
	// exact job-results contract: every job and output read, nothing else.
	expression := regexp.MustCompile(`\$\{\{ toJSON\(needs\.([a-z-]+)\.(result|outputs\.([a-z-]+))\) \}\}`)
	rendered := expression.ReplaceAllStringFunc(jobResults, func(match string) string {
		parts := expression.FindStringSubmatch(match)

		return strconv.Quote(parts[1] + "/" + parts[2])
	})
	require.NotContains(t, rendered, "${{", "every value is a toJSON of one needs field")

	parsed, err := domainsummary.ParseJobNeeds([]byte(rendered))
	require.NoError(t, err)

	outputs := appsummary.ReleaseJobOutputs()

	want := map[string]domainsummary.JobNeed{}

	for _, id := range appsummary.ReleaseJobIDs() {
		need := domainsummary.JobNeed{Result: id + "/result", Outputs: map[string]string{}}
		for _, name := range outputs[id] {
			need.Outputs[name] = id + "/outputs." + name
		}

		want[id] = need
	}

	require.Equal(t, want, parsed)

	for _, id := range appsummary.ReleaseJobIDs() {
		require.Contains(t, needs, id, "release-summary must need %s", id)

		names := outputs[id]
		if len(names) == 0 {
			continue
		}

		job := mappingChild(jobs, id)

		declared := mappingChild(job, "outputs")
		if uses := scalarChild(job, "uses"); declared == nil {
			require.True(t, strings.HasPrefix(uses, "./.github/workflows/"), "%s declares no outputs and calls no local workflow", id)

			callee, err := effectiveWorkflow(reporoot.ReadFile(t, strings.TrimPrefix(uses, "./")))
			require.NoError(t, err)

			declared = mappingChild(mappingChild(mappingChild(callee, "on"), "workflow_call"), "outputs")
		}

		for _, name := range names {
			require.NotNil(t, mappingChild(declared, name), "%s declares no output %s", id, name)
		}
	}
}
