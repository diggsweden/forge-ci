// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package main

import (
	"maps"
	"strings"
	"testing"
)

// shell is the environment a recipe starts in.
func shell(values ...string) func(string) string {
	env := map[string]string{}

	for _, value := range values {
		name, value, _ := strings.Cut(value, "=")
		env[name] = value
	}

	return func(name string) string { return env[name] }
}

// requireEnv requires the plan's environment to set want and to leave the
// names of gone empty or unset.
func requireEnv(t *testing.T, env *environment, want map[string]string, gone ...string) {
	t.Helper()

	for name, value := range want {
		if got := env.get(name); got != value {
			t.Errorf("%s=%q, want %q", name, got, value)
		}
	}

	for _, name := range gone {
		if got := env.get(name); got != "" {
			t.Errorf("%s=%q is kept", name, got)
		}
	}
}

// A GitLab demo's event picks its scenario, and a merge request takes its
// archives from this command line alone, whatever the shell left set.
func TestPlanDemo_GitLabMergeRequest(t *testing.T) {
	t.Parallel()

	plan, err := planDemo("gitlab", "myapp", []string{"checkout=/abs/myapp", "event=pull-request", "job-archive=/abs/job.tar",
		"lint-archive=/abs/lint.tar", "job-archive-node=/abs/node.tar"}, shell("FORGE_CI_LIVE_BUILD_IMAGE_ARCHIVE=/stale/build.tar"))
	if err != nil {
		t.Fatal(err)
	}

	if plan.scenario != "^TestGitLabLayer_ConsumerTrial$" || plan.checkout != "/abs/myapp" {
		t.Errorf("plan %+v", plan)
	}

	requireEnv(t, plan.env, map[string]string{
		"FORGE_CI_LIVE_DEMO": "myapp", "FORGE_CI_LIVE_CONSUMER_EVENT": "pull-request", "FORGE_CI_LIVE_CONSUMER_VISIBILITY": "public",
		"FORGE_CI_LIVE_CONSUMER_IMAGE_ARCHIVE": "/abs/job.tar", "FORGE_CI_LIVE_LINT_IMAGE_ARCHIVE": "/abs/lint.tar",
		"FORGE_CI_LIVE_JOB_IMAGE_ARCHIVE_NODE": "/abs/node.tar", "LAB_ENDPOINTS": "gitlab", "FORGE_CI_LIVE_CONSUMER_SETTINGS": "",
	}, "FORGE_CI_LIVE_JOB_IMAGE_ARCHIVE", "FORGE_CI_LIVE_BUILD_IMAGE_ARCHIVE")

	release, err := planDemo("gitlab", "myapp", []string{"checkout=/abs/myapp", "job-archive=/abs/job.tar", "version=0.2.0"}, shell("LAB_ENDPOINTS=gitlab2"))
	if err != nil {
		t.Fatal(err)
	}

	if release.scenario != "^TestGitLabRelease_ConsumerTrial$" {
		t.Errorf("a release ran %s", release.scenario)
	}

	requireEnv(t, release.env, map[string]string{"FORGE_CI_LIVE_JOB_IMAGE_ARCHIVE": "/abs/job.tar", "FORGE_CI_LIVE_CONSUMER_EVENT": "release",
		"FORGE_CI_LIVE_CONSUMER_SETTINGS": "version=0.2.0", "LAB_ENDPOINTS": "gitlab2"})

	for name, refused := range map[string]struct {
		shell []string
		words []string
	}{
		"no job archive":               {words: []string{"lint-archive=/abs/lint.tar"}},
		"a job archive the shell left": {shell: []string{"FORGE_CI_LIVE_JOB_IMAGE_ARCHIVE=/stale/job.tar"}},
		"a release archive":            {words: []string{"job-archive=/abs/job.tar", "signer-archive=/abs/signer.tar"}},
		"a release setting":            {words: []string{"job-archive=/abs/job.tar", "version=0.2.0"}},
	} {
		_, err := planDemo("gitlab", "myapp", append([]string{"event=pull-request"}, refused.words...), shell(refused.shell...))
		if err == nil || !strings.Contains(err.Error(), "a GitLab merge request demo takes") || statusOf(err) != 2 {
			t.Errorf("%s: not refused: %v", name, err)
		}
	}
}

// A GitLab lifecycle demo runs the lifecycle, public, and refuses to start
// without the archives the release phase needs; a Forgejo one probes its
// service.
func TestPlanDemo_Lifecycle(t *testing.T) {
	t.Parallel()

	archives := []string{"event=lifecycle", "job-archive=/abs/job.tar", "build-archive=/abs/build.tar", "signer-archive=/abs/signer.tar"}

	plan, err := planDemo("gitlab", "myapp", append(archives, "lint-archive=/abs/lint.tar"), shell("FORGE_CI_LIVE_CONSUMER_VISIBILITY=private"))
	if err != nil {
		t.Fatal(err)
	}

	if plan.scenario != "^TestGitLabLayer_ConsumerLifecycle$" {
		t.Errorf("scenario %s", plan.scenario)
	}

	requireEnv(t, plan.env, map[string]string{
		"FORGE_CI_LIVE_CONSUMER_EVENT": "lifecycle", "FORGE_CI_LIVE_CONSUMER_VISIBILITY": "public", "FORGE_CI_LIVE_JOB_IMAGE_ARCHIVE": "/abs/job.tar",
		"FORGE_CI_LIVE_BUILD_IMAGE_ARCHIVE": "/abs/build.tar", "FORGE_CI_LIVE_LINT_IMAGE_ARCHIVE": "/abs/lint.tar",
	})

	for _, missing := range archives[1:] {
		var words []string

		for _, word := range archives {
			if word != missing {
				words = append(words, word)
			}
		}

		if _, err := planDemo("gitlab", "myapp", words, shell()); err == nil || !strings.Contains(err.Error(), "a GitLab lifecycle demo needs") {
			t.Errorf("without %s: not refused: %v", missing, err)
		}
	}

	forgejo, err := planDemo("forgejo", "hello-go-service", []string{"event=lifecycle", "version=0.2.0"}, shell("FORGE_CI_LIVE_SERVICE_FIXTURE=x"))
	if err != nil {
		t.Fatal(err)
	}

	if forgejo.scenario != "^TestForgejoLayer_ConsumerLifecycle$" || forgejo.env.changed["FORGE_CI_LIVE_SERVICE_FIXTURE"] == nil {
		t.Errorf("plan %+v", forgejo)
	}

	requireEnv(t, forgejo.env, map[string]string{"FORGE_CI_LIVE_SERVICE_READINESS_URL": "http://127.0.0.1:8080/health", "FORGE_CI_LIVE_SERVICE_FIXTURE": ""})
}

// A demo's forge, name and archive names are checked before anything runs.
func TestPlanDemo_RefusesWhatCannotBeADemo(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		forge, name string
		words       []string
		refusal     string
	}{
		{"bitbucket", "myapp", nil, "forge must be forgejo, gitlab or github, got \"bitbucket\""},
		{"forgejo", "My App", nil, `demo name must be lowercase letters, digits and hyphens, got "My App"`},
		{"gitlab", "myapp", []string{"job-archive-Node=/abs/node.tar"}, "want job-archive-<name>=, name lowercase letters and digits, got \"job-archive-Node=/abs/node.tar\""},
	} {
		if _, err := planDemo(tc.forge, tc.name, tc.words, shell()); err == nil || err.Error() != tc.refusal {
			t.Errorf("%s %s %v: %v, want %q", tc.forge, tc.name, tc.words, err, tc.refusal)
		}
	}

	// A word another forge takes is a setting here.
	plan, err := planDemo("forgejo", "myapp", []string{"job-archive=/abs/job.tar", "org=1", "event=release"}, shell())
	if err != nil {
		t.Fatal(err)
	}

	requireEnv(t, plan.env, map[string]string{"FORGE_CI_LIVE_CONSUMER_SETTINGS": "job-archive=/abs/job.tar\norg=1\nevent=release"}, "FORGE_CI_LIVE_JOB_IMAGE_ARCHIVE")
}

// A consumer trial's forge and event pick its scenario; only this command
// line names the archives and the organization.
func TestPlanConsumer_PicksTheScenario(t *testing.T) {
	t.Parallel()

	stale := shell("FORGE_CI_LIVE_JOB_IMAGE_ARCHIVE=/stale/job.tar", "FORGE_CI_LIVE_GITHUB_ORG_ID=1", "FORGE_CI_LIVE_LINT_IMAGE_ARCHIVE=/default/lint.tar")

	for _, tc := range []struct {
		forge, event string
		words        []string
		scenario     string
		github       bool
		want         map[string]string
	}{
		{"forgejo", "release", []string{"version=0.2.0"}, "^TestForgejoLayer_ConsumerTrial$", false, map[string]string{"FORGE_CI_LIVE_CONSUMER_SETTINGS": "version=0.2.0"}},
		{"forgejo", "snapshot", nil, "^TestForgejoLayer_Snapshot$", false, nil},
		{"forgejo", "lifecycle", nil, "^TestForgejoLayer_ConsumerLifecycle$", false, map[string]string{"FORGE_CI_LIVE_SERVICE_READINESS_URL": "http://127.0.0.1:8080/health"}},
		{"gitlab", "pull-request", []string{"job-archive=/abs/job.tar"}, "^TestGitLabLayer_ConsumerTrial$", false,
			map[string]string{"FORGE_CI_LIVE_CONSUMER_IMAGE_ARCHIVE": "/abs/job.tar", "FORGE_CI_LIVE_JOB_IMAGE_ARCHIVE": "", "FORGE_CI_LIVE_LINT_IMAGE_ARCHIVE": "/default/lint.tar"}},
		{"gitlab", "snapshot", []string{"job-archive=/abs/job.tar", "snapshot-declaration=x"}, "^TestGitLabLayer_Snapshot$", false, nil},
		{"github", "lifecycle", []string{"org=42"}, "^TestGitHubLayer_ConsumerLifecycle$", true, map[string]string{"FORGE_CI_LIVE_GITHUB_ORG_ID": "42"}},
		{"github", "dev-release", []string{"org=42"}, "^TestGitHubLayer_ConsumerTrial$", true, nil},
	} {
		plan, err := planConsumer(tc.forge, "/abs/myapp", tc.event, tc.words, stale)
		if err != nil {
			t.Errorf("%s %s: %v", tc.forge, tc.event, err)

			continue
		}

		if plan.scenario != tc.scenario || plan.github != tc.github {
			t.Errorf("%s %s: plan %+v", tc.forge, tc.event, plan)
		}

		want := map[string]string{"FORGE_CI_LIVE_CONSUMER": "/abs/myapp", "FORGE_CI_LIVE_CONSUMER_EVENT": tc.event}
		maps.Copy(want, tc.want)
		requireEnv(t, plan.env, want)
	}

	release, err := planConsumer("gitlab", "/abs/myapp", "release", []string{"job-archive=/j", "build-archive=/b", "signer-archive=/s"}, shell())
	if err != nil || release.check == nil {
		t.Fatalf("a GitLab release is not checked by its settings: %v", err)
	}

	for _, tc := range []struct {
		forge, event string
		words        []string
		refusal      string
	}{
		{"gitlab", "pull-request", nil, "a GitLab merge request takes job-archive=<path> and lint-archive=<path> alone"},
		{"gitlab", "pull-request", []string{"job-archive=/j", "version=0.2.0"}, "a GitLab merge request takes job-archive=<path> and lint-archive=<path> alone"},
		{"gitlab", "snapshot", []string{"job-archive=/j", "build-archive=/b"}, "a GitLab snapshot takes job-archive=<path> and no other archive"},
		{"gitlab", "release", []string{"job-archive=/j", "signer-archive=/s"}, "a GitLab release needs build-archive=<path>"},
		{"gitlab", "deploy", nil, "a GitLab trial event is pull-request, release, lifecycle or snapshot, got \"deploy\""},
		{"github", "release", nil, "a GitHub trial needs org=<numeric organization ID>"},
		{"gitea", "release", nil, "forge must be forgejo, gitlab or github, got \"gitea\""},
	} {
		if _, err := planConsumer(tc.forge, "/abs/myapp", tc.event, tc.words, stale); err == nil || err.Error() != tc.refusal {
			t.Errorf("%s %s %v: %v, want %q", tc.forge, tc.event, tc.words, err, tc.refusal)
		}
	}
}

// A demo, as a consumer trial, takes the organization and the image
// archives from its command line alone, whatever the shell left set.
func TestPlanDemo_IgnoresWhatTheShellLeftSet(t *testing.T) {
	t.Parallel()

	stale := shell("FORGE_CI_LIVE_GITHUB_ORG_ID=1", "FORGE_CI_LIVE_JOB_IMAGE_ARCHIVE=/stale/job.tar",
		"FORGE_CI_LIVE_BUILD_IMAGE_ARCHIVE=/stale/build.tar", "FORGE_CI_LIVE_SIGNER_IMAGE_ARCHIVE=/stale/signer.tar")

	plan, err := planDemo("github", "hello-go-cli", nil, stale)
	if err != nil {
		t.Fatal(err)
	}

	requireEnv(t, plan.env, nil, commandLineOnly...)

	plan, err = planDemo("github", "hello-go-cli", []string{"org=42"}, stale)
	if err != nil {
		t.Fatal(err)
	}

	requireEnv(t, plan.env, map[string]string{"FORGE_CI_LIVE_GITHUB_ORG_ID": "42"})
}
