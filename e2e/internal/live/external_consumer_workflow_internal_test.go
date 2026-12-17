// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package live

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"codefloe.com/itiquette/forge-lab-contract/labcontract"
	"gopkg.in/yaml.v3"
)

func TestExternalConsumer_GitLabCheckOnly(t *testing.T) {
	const workflow = ".gitlab/merge-request.yml"
	consumer := ExternalConsumer{dir: t.TempDir()}
	consumer.git(t, "init", "--initial-branch=main")
	consumer.put(t, workflow, "100644", `workflow:
  rules:
    - if: '$CI_PIPELINE_SOURCE == "merge_request_event"'
include:
  - component: source.invalid/team/engine/check@1111111111111111111111111111111111111111
    inputs:
      forge-ci-repository: team/engine
      server-url: https://source.invalid
      runner-tags: [source-runner]
      job-name: Markdown checks
      job-image: source.invalid/tools@sha256:2222222222222222222222222222222222222222222222222222222222222222
      commands:
        - nanolinter lint markdown
`)
	consumer.git(t, "checkout-index", "--all")
	consumer.git(t, "commit", "-m", "consumer")
	source := FreezeConsumer(t, consumer.dir, consumer.git(t, "rev-parse", "HEAD"))

	endpoint := labcontract.Endpoint{Runners: labcontract.Runners{
		{Role: labcontract.RoleRestricted, Platform: labcontract.LinuxAMD64, JobProfile: "restricted-v2", Tags: []string{"ordinary", "linux-amd64"}},
	}}
	layer := PublishedLayer{
		Host: "lab.invalid", OwnerRepo: "lab/engine", WebBaseURL: "https://lab.invalid",
		SHA: strings.Repeat("a", 40), RunnerTags: restrictedRunnerTags(endpoint),
	}
	image := "registry.invalid/tools@sha256:" + strings.Repeat("b", 64)
	staged := source.Stage(t, &GitLabDriver{}, layer, "", image, "")
	if staged.Workflow != workflow || !slices.Equal(staged.Checks, []string{"Markdown checks"}) || staged.ReportsResults() {
		t.Fatalf("workflow=%q checks=%v reports=%t", staged.Workflow, staged.Checks, staged.ReportsResults())
	}

	var got map[string]any
	if err := yaml.Unmarshal([]byte(staged.Policy), &got); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{
		"workflow": map[string]any{"rules": []any{map[string]any{"if": `$CI_PIPELINE_SOURCE == "merge_request_event"`}}},
		"include": []any{map[string]any{
			"component": "lab.invalid/lab/engine/check@" + layer.SHA,
			"inputs": map[string]any{
				"forge-ci-repository": layer.OwnerRepo,
				"server-url":          layer.WebBaseURL,
				"runner-tags":         []any{"ordinary", "linux-amd64"},
				"job-name":            "Markdown checks",
				"job-image":           image,
				"commands":            []any{"nanolinter lint markdown"},
			},
		}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("staged policy:\n%s\nwant:\n%s", staged.Policy, consumerYAML(t, want))
	}
}
