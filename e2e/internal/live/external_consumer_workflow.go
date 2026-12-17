// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package live

import (
	"cmp"
	"path"
	"regexp"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func (c ExternalConsumer) workflowFile(t *testing.T, file string) (map[string]any, string) {
	t.Helper()
	entry := c.git(t, "ls-tree", c.source, "--", file)
	mode, _, _ := strings.Cut(entry, " ")
	if mode != "100644" && mode != "100755" {
		t.Fatalf("expected regular committed workflow %s", file)
	}
	var body map[string]any
	if err := yaml.Unmarshal([]byte(c.git(t, "cat-file", "blob", c.source+":"+file)+"\n"), &body); err != nil || body == nil {
		t.Fatalf("invalid consumer workflow %s: %v", file, err)
	}

	return body, mode
}

func consumerYAML(t *testing.T, body map[string]any) string {
	t.Helper()
	out, err := yaml.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}

	return string(out)
}

var consumerAction = regexp.MustCompile(`^(https://[^/\s]+/)?([^/\s]+/[^/\s]+)/\.forgejo/(actions/[A-Za-z0-9_-]+|workflows/[A-Za-z0-9_.-]+)@([^@\s]+)$`)

type consumerPin struct {
	host, repo, ref string
}

func (pin *consumerPin) bind(t *testing.T, step map[string]any, layer PublishedLayer) bool {
	t.Helper()
	uses, _ := step["uses"].(string)
	match := consumerAction.FindStringSubmatch(uses)
	if match == nil {
		return false
	}
	host, repo, target, ref := match[1], match[2], match[3], match[4]
	pin.record(t, host, repo, ref)
	base := layer.OwnerRepo
	if strings.HasPrefix(target, "actions/") {
		base = layer.WebBaseURL + "/" + base
	}
	step["uses"] = base + "/.forgejo/" + target + "@" + layer.SHA
	inputs, _ := step["with"].(map[string]any)
	for key, value := range map[string]string{"forge-ci-sha": layer.SHA, "forge-ci-repository": layer.OwnerRepo, "expected-sha256": layer.EngineDigest} {
		if _, ok := inputs[key]; ok {
			inputs[key] = value
		}
	}

	return true
}

func (pin *consumerPin) record(t *testing.T, host, repo, ref string) {
	t.Helper()
	if ref != "PIN_FORGE_CI_SHA" && !matchesFormat(ref, formatSHA1) && !matchesFormat(ref, formatSHA256) {
		t.Fatal("expected a full forge-ci commit pin")
	}
	if pin.ref != "" && (pin.ref != ref || pin.repo != repo) || host != "" && pin.host != "" && pin.host != host {
		t.Fatal("consumer workflows disagree on the forge-ci project or revision")
	}
	pin.host, pin.repo, pin.ref = cmp.Or(host, pin.host), repo, ref
}

// Keep sibling workflows on the same pin for the consumer's isolation check.
// Only layer references are rewritten; never substitute inside shell scripts.
func (c *ExternalConsumer) bindActions(t *testing.T, layer PublishedLayer) {
	t.Helper()
	const dir = ".forgejo/workflows/"
	var selected bool
	var pin consumerPin
	files := c.git(t, "ls-tree", "--name-only", c.source, "--", dir)
	for file := range strings.SplitSeq(files, "\n") {
		if !strings.HasSuffix(file, ".yml") && !strings.HasSuffix(file, ".yaml") {
			continue
		}
		body, mode := c.workflowFile(t, file)
		checks := pin.bindJobs(t, body, layer)
		if len(checks) == 0 {
			continue
		}
		if file == dir+c.Workflow {
			c.Checks = append(c.Checks, checks...)
			selected = includesPullRequest(body["on"])
		}
		c.put(t, file, mode, consumerYAML(t, body))
	}
	if !selected {
		t.Fatalf("expected %s%s with pull_request and forge-ci uses", dir, c.Workflow)
	}
}

func (pin *consumerPin) bindJobs(t *testing.T, body map[string]any, layer PublishedLayer) []string {
	t.Helper()
	jobs, _ := body["jobs"].(map[string]any)
	var checks []string
	for id, value := range jobs {
		job, _ := value.(map[string]any)
		steps, _ := job["steps"].([]any)
		bound := pin.bind(t, job, layer)
		for _, item := range steps {
			step, _ := item.(map[string]any)
			bound = pin.bind(t, step, layer) || bound
		}
		if bound {
			name, _ := job["name"].(string)
			checks = append(checks, cmp.Or(name, id))
		}
	}

	return checks
}

func includesPullRequest(on any) bool {
	const event = string(TriggerPR)
	events, _ := on.(map[string]any)
	_, pr := events[event]
	list, _ := on.([]any)

	return pr || on == event || slices.Contains(list, any(event))
}

// The independent policy is the committed gate with only its lab coordinates
// rebound. Retain the consumer's rules, commands, job names and extra images.
func (c *ExternalConsumer) bindComponents(t *testing.T, layer PublishedLayer, image, lintImage string, release bool) {
	t.Helper()
	c.Workflow = ".gitlab/merge-request.yml"
	if c.git(t, "ls-tree", c.source, "--", c.Workflow) == "" {
		if release {
			return
		}
		c.Workflow = ".gitlab-ci.yml"
	}
	body, _ := c.workflowFile(t, c.Workflow)
	entries, ok := body["include"].([]any)
	if !ok {
		entries = []any{body["include"]}
	}
	var pin consumerPin
	for _, raw := range entries {
		entry, _ := raw.(map[string]any)
		name, inputs := pin.component(t, entry, c.Workflow)
		bindComponentInputs(t, name, inputs, layer)
		c.bindGateJob(t, name, body, inputs, image, lintImage)
		entry["component"] = layer.Host + "/" + layer.OwnerRepo + "/" + name + "@" + layer.SHA
	}
	if len(c.Checks) == 0 {
		t.Fatal("the consumer MR gate must include check")
	}
	if c.ReportsResults() || release {
		if err := validateConsumerGate(body, entries, c.report); err != nil {
			t.Fatal(err)
		}
	}
	c.Policy = consumerYAML(t, body)
}

func (c *ExternalConsumer) bindGateJob(t *testing.T, name string, body, inputs map[string]any, image, lintImage string) {
	t.Helper()
	switch name {
	case "check":
		c.bindCheck(t, body, inputs, image)
	case nanoComponent:
		c.bindNanolinter(t, inputs, lintImage)
	default:
		if strings.HasPrefix(name, "build-") && inputs["runtime-image"] == "$CI_JOB_IMAGE" && image != "" {
			inputs["runtime-image"] = image
		}
	}
}

func bindComponentInputs(t *testing.T, name string, inputs map[string]any, layer PublishedLayer) {
	t.Helper()
	switch name {
	case "check", nanoComponent, "megalinter":
		inputs["forge-ci-repository"] = layer.OwnerRepo
		inputs["server-url"] = layer.WebBaseURL
	case "build-go", "build-gradle", "build-gradle-android", "build-cargo", "build-maven", "build-npm":
	default:
		t.Fatalf("unsupported MR component %q", name)
	}
	inputs["runner-tags"] = layer.RunnerTags
}

func (c *ExternalConsumer) bindCheck(t *testing.T, body, inputs map[string]any, image string) {
	t.Helper()
	job, _ := inputs["job-name"].(string)
	job = cmp.Or(job, "check")
	if slices.Contains(c.Checks, job) || body[job] != nil {
		t.Fatalf("ambiguous check job %q", job)
	}
	c.Checks = append(c.Checks, job)
	if image != "" {
		inputs["job-image"] = image
	}
}

func (pin *consumerPin) component(t *testing.T, entry map[string]any, workflow string) (string, map[string]any) {
	t.Helper()
	component, _ := entry["component"].(string)
	coordinate, ref, _ := strings.Cut(component, "@")
	owner, name := path.Split(coordinate)
	inputs, _ := entry["inputs"].(map[string]any)
	if owner == "" || ref == "" || inputs == nil || pin.repo != "" && (pin.repo != owner || pin.ref != ref) {
		t.Fatalf("%s requires component includes from one forge-ci revision", workflow)
	}
	pin.repo, pin.ref = owner, ref

	return name, inputs
}
