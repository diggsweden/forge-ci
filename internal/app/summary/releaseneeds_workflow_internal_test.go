// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package summary

import (
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	domainsummary "github.com/diggsweden/forge-ci/internal/domain/summary"
	"github.com/diggsweden/forge-ci/internal/testutil/reporoot"
)

// releaseJobOutputs names every job id the release summary reads, with the
// outputs it reads of each (none for a job read only for its result), by
// running applyNeeds, the summary's one reader, with a recorder.
func releaseJobOutputs() map[string][]string {
	read := map[string][]string{}

	var in ReleaseSummaryInput

	_ = in.applyNeeds(
		func(job string) string {
			if _, seen := read[job]; !seen {
				read[job] = nil
			}

			return ""
		},
		func(job, name string) string {
			read[job] = append(read[job], name)

			return ""
		})

	return read
}

// workflowNode parses a workflow with its anchors and aliases expanded.
func workflowNode(body []byte) (*yaml.Node, error) {
	var value map[string]any
	if err := yaml.Unmarshal(body, &value); err != nil {
		return nil, err
	}

	data, err := yaml.Marshal(value)
	if err != nil {
		return nil, err
	}

	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, err
	}

	return doc.Content[0], nil
}

func mappingChild(node *yaml.Node, key string) *yaml.Node {
	if node == nil || node.Kind != yaml.MappingNode {
		return nil
	}

	for i := 0; i < len(node.Content); i += 2 {
		if node.Content[i].Value == key {
			return node.Content[i+1]
		}
	}

	return nil
}

func scalarChild(node *yaml.Node, key string) string {
	if child := mappingChild(node, key); child != nil && child.Kind == yaml.ScalarNode {
		return child.Value
	}

	return ""
}

// TestReleaseSummary_JobResultsMatchOrchestrator pins the job ids and outputs
// `report release` reads from JOB_RESULTS to the orchestrator: the map names
// exactly those fields, never whole needs, every id is a job the summary job
// needs, and every output read is one that job's workflow declares. A renamed job or output would
// otherwise leave its row silently empty, which the summary reports as a
// job that never ran.
func TestReleaseSummary_JobResultsMatchOrchestrator(t *testing.T) {
	t.Parallel()

	doc, err := workflowNode(reporoot.ReadFile(t, ".github/workflows/release-orchestrator.yml"))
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

	outputs := releaseJobOutputs()

	want := map[string]domainsummary.JobNeed{}

	for id, names := range outputs {
		need := domainsummary.JobNeed{Result: id + "/result", Outputs: map[string]string{}}
		for _, name := range names {
			need.Outputs[name] = id + "/outputs." + name
		}

		want[id] = need
	}

	require.Equal(t, want, parsed)

	for id, names := range outputs {
		require.Contains(t, needs, id, "release-summary must need %s", id)

		if len(names) == 0 {
			continue
		}

		job := mappingChild(jobs, id)

		declared := mappingChild(job, "outputs")
		if uses := scalarChild(job, "uses"); declared == nil {
			require.True(t, strings.HasPrefix(uses, "./.github/workflows/"), "%s declares no outputs and calls no local workflow", id)

			callee, err := workflowNode(reporoot.ReadFile(t, strings.TrimPrefix(uses, "./")))
			require.NoError(t, err)

			declared = mappingChild(mappingChild(mappingChild(callee, "on"), "workflow_call"), "outputs")
		}

		for _, name := range names {
			require.NotNil(t, mappingChild(declared, name), "%s declares no output %s", id, name)
		}
	}
}
