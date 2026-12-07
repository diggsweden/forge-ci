// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"

	"github.com/diggsweden/forge-ci/test/live/internal/livetest"
)

// environment is the launcher's environment as a recipe changes it: what
// it sets, empty included, and unsets over the process's own.
type environment struct {
	base    func(string) string
	changed map[string]*string
	order   []string
}

func newEnvironment(base func(string) string) *environment {
	return &environment{base: base, changed: map[string]*string{}}
}

func (env *environment) get(name string) string {
	if value, ok := env.changed[name]; ok {
		if value == nil {
			return ""
		}

		return *value
	}

	return env.base(name)
}

func (env *environment) set(name, value string) {
	if _, ok := env.changed[name]; !ok {
		env.order = append(env.order, name)
	}

	env.changed[name] = &value
}

func (env *environment) unset(names ...string) {
	for _, name := range names {
		if _, ok := env.changed[name]; !ok {
			env.order = append(env.order, name)
		}

		env.changed[name] = nil
	}
}

// apply makes the changes in the process's environment.
func (env *environment) apply() error {
	for _, name := range env.order {
		var err error
		if value := env.changed[name]; value == nil {
			err = os.Unsetenv(name)
		} else {
			err = os.Setenv(name, *value)
		}

		if err != nil {
			return err
		}
	}

	return nil
}

// refusal is a recipe's refusal of its words: the message and exit status.
type refusal struct {
	message string
	status  int
}

func (r refusal) Error() string { return r.message }

func refuse(format string, args ...any) error {
	return refusal{fmt.Sprintf(format, args...), 2}
}

// The forges a recipe names, and the trial event both recipes treat
// apart.
const (
	forgeForgejo   = "forgejo"
	forgeGitLab    = "gitlab"
	forgeGitHub    = "github"
	eventLifecycle = "lifecycle"
)

// gitLabArchives are the variables a GitLab recipe's image archive words
// set, by key; a demo also takes buildah-archive and job-archive-<name>.
var gitLabArchives = map[string]string{
	"job-archive":    "FORGE_CI_LIVE_JOB_IMAGE_ARCHIVE",
	"build-archive":  "FORGE_CI_LIVE_BUILD_IMAGE_ARCHIVE",
	"signer-archive": "FORGE_CI_LIVE_SIGNER_IMAGE_ARCHIVE",
	"lint-archive":   "FORGE_CI_LIVE_LINT_IMAGE_ARCHIVE",
}

// releaseArchives are the archive words a GitLab release or lifecycle
// needs.
var releaseArchives = []string{"job-archive", "build-archive", "signer-archive"}

// demoPlan is what a demo runs: a live run of scenario, or the hosted
// GitHub trial, with the environment the recipe's words make.
type demoPlan struct {
	forge, scenario, checkout string
	env                       *environment
}

var (
	demoName       = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)
	jobArchiveName = regexp.MustCompile(`^[a-z][a-z0-9]*$`)
)

// planDemo turns `just demo <forge> <name> <words>` into its plan. The
// checkout is the one checkout= names, else empty for the built-in demo.
func planDemo(forge, name string, words []string, getenv func(string) string) (demoPlan, error) {
	plan := demoPlan{forge: forge, env: newEnvironment(getenv)}
	env := plan.env

	switch forge {
	case forgeForgejo:
		plan.scenario = "^TestForgejoLayer_ConsumerTrial$"
	case forgeGitLab:
		plan.scenario = "^TestGitLabRelease_ConsumerTrial$"
	case forgeGitHub:
		plan.scenario = "^TestGitHubLayer_ConsumerTrial$"
	default:
		return plan, refuse("forge must be forgejo, gitlab or github, got %s", shellQuote(forge))
	}

	if !demoName.MatchString(name) {
		return plan, refuse("demo name must be lowercase letters, digits and hyphens, got %s", shellQuote(name))
	}

	event, settings, err := plan.readWords(words)
	if err != nil {
		return plan, err
	}

	if event == "pull-request" {
		if forge == forgeGitLab {
			if err := plan.gitLabMergeRequest(words, settings); err != nil {
				return plan, err
			}
		}

		env.set("FORGE_CI_LIVE_CONSUMER_VISIBILITY", "public")
	}

	if event == eventLifecycle {
		if err := plan.lifecycle(); err != nil {
			return plan, err
		}

		env.set("FORGE_CI_LIVE_CONSUMER_VISIBILITY", "public")
	}

	env.set("FORGE_CI_LIVE_DEMO", name)
	env.set("FORGE_CI_LIVE_CONSUMER_EVENT", event)
	env.set("FORGE_CI_LIVE_CONSUMER_SETTINGS", strings.Join(settings, "\n"))

	// A demo drives one endpoint, so it takes the lab lock shared and a
	// demo on another forge can run beside it; LAB_ENDPOINTS may name
	// another Forgejo endpoint, such as arbinel.
	if forge != forgeGitHub && env.get("LAB_ENDPOINTS") == "" {
		env.set("LAB_ENDPOINTS", forge)
	}

	return plan, nil
}

// readWords reads a demo's words: the checkout, the event and the
// variables they set; the words left are the trial's settings.
func (plan *demoPlan) readWords(words []string) (string, []string, error) {
	event := "release"

	var settings []string

	for _, word := range words {
		key, value, hasValue := strings.Cut(word, "=")

		switch {
		case strings.HasPrefix(word, "checkout="):
			plan.checkout = value
		case word == "event=pull-request", word == "event=lifecycle":
			event = value
		case hasValue:
			variable, err := demoVariable(plan.forge, key, word)
			if err != nil {
				return "", nil, err
			}

			if variable == "" {
				settings = append(settings, word)

				continue
			}

			plan.env.set(variable, value)
		default:
			settings = append(settings, word)
		}
	}

	return event, settings, nil
}

// demoVariable is the variable a demo's word key=value sets on forge, or
// empty when the word is a setting of the trial's.
func demoVariable(forge, key, word string) (string, error) {
	switch forge {
	case forgeGitLab:
		if variable, ok := gitLabArchives[key]; ok {
			return variable, nil
		}

		if key == "buildah-archive" {
			return "FORGE_CI_LIVE_BUILDAH_JOB_IMAGE_ARCHIVE", nil
		}

		if archive, ok := strings.CutPrefix(key, "job-archive-"); ok {
			if !jobArchiveName.MatchString(archive) {
				return "", refuse("want job-archive-<name>=, name lowercase letters and digits, got %s", shellQuote(word))
			}

			return "FORGE_CI_LIVE_JOB_IMAGE_ARCHIVE_" + strings.ToUpper(archive), nil
		}
	case forgeGitHub:
		if key == "org" {
			return "FORGE_CI_LIVE_GITHUB_ORG_ID", nil
		}
	}

	return "", nil
}

// gitLabMergeRequest makes a GitLab demo the merge request trial. Only
// this command line names the archives, as for `just test-live-consumer
// gitlab <checkout> pull-request`.
func (plan *demoPlan) gitLabMergeRequest(words, settings []string) error {
	jobArchive := ""

	for _, word := range words {
		key, value, hasValue := strings.Cut(word, "=")
		if !hasValue {
			continue
		}

		switch variable := gitLabArchives[key]; {
		case variable == "FORGE_CI_LIVE_JOB_IMAGE_ARCHIVE":
			jobArchive = value
		case variable == "FORGE_CI_LIVE_BUILD_IMAGE_ARCHIVE", variable == "FORGE_CI_LIVE_SIGNER_IMAGE_ARCHIVE", key == "buildah-archive":
			settings = append(settings, word)
		}
	}

	if jobArchive == "" || len(settings) != 0 {
		return refuse("a GitLab merge request demo takes job-archive=<path>, lint-archive=<path> and job-archive-<name>=<path> alone")
	}

	plan.env.unset("FORGE_CI_LIVE_JOB_IMAGE_ARCHIVE", "FORGE_CI_LIVE_BUILD_IMAGE_ARCHIVE",
		"FORGE_CI_LIVE_SIGNER_IMAGE_ARCHIVE", "FORGE_CI_LIVE_BUILDAH_JOB_IMAGE_ARCHIVE")
	plan.env.set("FORGE_CI_LIVE_CONSUMER_IMAGE_ARCHIVE", jobArchive)

	plan.scenario = "^TestGitLabLayer_ConsumerTrial$"

	return nil
}

// lifecycle makes a demo its forge's lifecycle trial.
func (plan *demoPlan) lifecycle() error {
	switch plan.forge {
	case forgeForgejo:
		// As `just test-live-consumer forgejo <checkout> lifecycle`.
		plan.env.set("FORGE_CI_LIVE_SERVICE_READINESS_URL", "http://127.0.0.1:8080/health")
		plan.env.set("FORGE_CI_LIVE_SERVICE_FIXTURE", "")

		plan.scenario = "^TestForgejoLayer_ConsumerLifecycle$"
	case forgeGitLab:
		if archive := missingArchive(plan.env); archive != "" {
			return refuse("a GitLab lifecycle demo needs %s=<path>", archive)
		}

		plan.scenario = "^TestGitLabLayer_ConsumerLifecycle$"
	case forgeGitHub:
		plan.scenario = "^TestGitHubLayer_ConsumerLifecycle$"
	}

	return nil
}

// missingArchive is the first release archive word env has no path for,
// or empty when it has them all.
func missingArchive(env *environment) string {
	for _, archive := range releaseArchives {
		if env.get(gitLabArchives[archive]) == "" {
			return archive
		}
	}

	return ""
}

// demo shows a consumer and keeps it: `just demo`. A built-in demo becomes
// a repository of one commit, which the trial reads like any consumer
// checkout and which is removed when the demo ends.
func (l *launcher) demo(forge, name string, words []string) int {
	plan, err := planDemo(forge, name, words, os.Getenv)
	if err != nil {
		return l.refused(err)
	}

	checkout := plan.checkout
	if checkout == "" {
		if info, err := os.Stat(filepath.Join(l.repo, "test/live/fixtures/consumers", name, "consumer")); err != nil || !info.IsDir() { //nolint:gosec // G703: a name planDemo matched, under the launcher's repository.
			_, _ = fmt.Fprintf(l.stderr, "no demo %s in test/live/fixtures/consumers; name another consumer with checkout=/absolute/path\n", shellQuote(name))

			return 2
		}

		if checkout, err = os.MkdirTemp("", "forge-ci-demo."); err != nil {
			_, _ = fmt.Fprintf(l.stderr, "live: %v\n", err)

			return 1
		}

		l.sv.onCleanup(func() { _ = os.RemoveAll(checkout) })

		if err := livetest.DemoCheckout(context.Background(), nil, l.stderr, l.repo, name, checkout); err != nil {
			_, _ = fmt.Fprintf(l.stderr, "demo-checkout: %v\n", err)

			return 1
		}
	}

	plan.env.set("FORGE_CI_LIVE_CONSUMER", checkout)

	if err := plan.env.apply(); err != nil {
		_, _ = fmt.Fprintf(l.stderr, "live: %v\n", err)

		return 1
	}

	if forge != forgeGitHub {
		return l.live("focused", plan.scenario)
	}

	return l.github(false, []string{"-v", "-run=" + plan.scenario})
}

// consumerPlan is what a consumer trial runs: a live run of scenario, or
// the hosted GitHub trial when github is set.
type consumerPlan struct {
	scenario string
	github   bool
	env      *environment
	// check, when set, is the GitLab check of the settings that names the
	// scenario.
	check func(settings string) (string, error)
}

// planConsumer turns `just test-live-consumer <forge> <repo> <event>
// <words>` into its plan.
func planConsumer(forge, repo, event string, words []string, getenv func(string) string) (consumerPlan, error) {
	plan := consumerPlan{env: newEnvironment(getenv)}
	env := plan.env

	env.set("FORGE_CI_LIVE_CONSUMER", repo)
	env.set("FORGE_CI_LIVE_CONSUMER_EVENT", event)
	// Only what this command line names counts: a value left in the shell
	// must not stand in for the organization or an image archive. The lint
	// archive keeps its FORGE_CI_LIVE_LINT_IMAGE_ARCHIVE default.
	env.unset("FORGE_CI_LIVE_GITHUB_ORG_ID", "FORGE_CI_LIVE_JOB_IMAGE_ARCHIVE",
		"FORGE_CI_LIVE_BUILD_IMAGE_ARCHIVE", "FORGE_CI_LIVE_SIGNER_IMAGE_ARCHIVE")

	var settings []string

	for _, word := range words {
		key, value, hasValue := strings.Cut(word, "=")

		if variable := consumerVariable(forge, key); hasValue && variable != "" {
			env.set(variable, value)
		} else {
			settings = append(settings, word)
		}
	}

	env.set("FORGE_CI_LIVE_CONSUMER_SETTINGS", strings.Join(settings, "\n"))

	switch forge {
	case forgeForgejo:
		plan.forgejo(event)
	case forgeGitLab:
		return plan, plan.gitLab(event, settings)
	case forgeGitHub:
		return plan, plan.gitHub(event)
	default:
		return plan, refuse("forge must be forgejo, gitlab or github, got %s", shellQuote(forge))
	}

	return plan, nil
}

// consumerVariable is the variable a consumer trial's word key=value sets
// on forge, or empty when the word is a setting of the trial's.
func consumerVariable(forge, key string) string {
	switch {
	case forge == forgeGitLab:
		return gitLabArchives[key]
	case forge == forgeGitHub && key == "org":
		return "FORGE_CI_LIVE_GITHUB_ORG_ID"
	default:
		return ""
	}
}

// forgejo plans a Forgejo consumer trial of event.
func (plan *consumerPlan) forgejo(event string) {
	switch event {
	case eventLifecycle:
		// Only lifecycle probes the demo's service; snapshot judges
		// publication regardless of image count and needs no readiness
		// configuration.
		plan.env.set("FORGE_CI_LIVE_SERVICE_READINESS_URL", "http://127.0.0.1:8080/health")
		plan.env.set("FORGE_CI_LIVE_SERVICE_FIXTURE", "")

		plan.scenario = "^TestForgejoLayer_ConsumerLifecycle$"
	case "snapshot":
		plan.scenario = "^TestForgejoLayer_Snapshot$"
	default:
		plan.scenario = "^TestForgejoLayer_ConsumerTrial$"
	}
}

// gitLab plans a GitLab consumer trial of event.
func (plan *consumerPlan) gitLab(event string, settings []string) error {
	env := plan.env
	// jobArchiveAlone is whether the words name the job archive and
	// neither the build nor the signer archive.
	jobArchiveAlone := env.get("FORGE_CI_LIVE_JOB_IMAGE_ARCHIVE") != "" &&
		env.get("FORGE_CI_LIVE_BUILD_IMAGE_ARCHIVE")+env.get("FORGE_CI_LIVE_SIGNER_IMAGE_ARCHIVE") == ""

	switch event {
	case "pull-request":
		if !jobArchiveAlone || len(settings) != 0 {
			return refuse("a GitLab merge request takes job-archive=<path> and lint-archive=<path> alone")
		}

		env.set("FORGE_CI_LIVE_CONSUMER_IMAGE_ARCHIVE", env.get("FORGE_CI_LIVE_JOB_IMAGE_ARCHIVE"))
		env.unset("FORGE_CI_LIVE_JOB_IMAGE_ARCHIVE")

		plan.scenario = "^TestGitLabLayer_ConsumerTrial$"
	case "snapshot":
		// The trial itself refuses a setting other than snapshot-declaration=.
		if !jobArchiveAlone {
			return refuse("a GitLab snapshot takes job-archive=<path> and no other archive")
		}

		plan.scenario = "^TestGitLabLayer_Snapshot$"
	case "release", eventLifecycle:
		if archive := missingArchive(env); archive != "" {
			return refuse("a GitLab %s needs %s=<path>", event, archive)
		}

		plan.check = gitLabReleaseScenario
		if event == eventLifecycle {
			plan.check = gitLabLifecycleScenario
		}
	default:
		return refuse("a GitLab trial event is pull-request, release, lifecycle or snapshot, got %s", shellQuote(event))
	}

	return nil
}

// gitHub plans the hosted GitHub consumer trial of event.
func (plan *consumerPlan) gitHub(event string) error {
	if plan.env.get("FORGE_CI_LIVE_GITHUB_ORG_ID") == "" {
		return refuse("a GitHub trial needs org=<numeric organization ID>")
	}

	plan.github = true

	plan.scenario = "^TestGitHubLayer_ConsumerTrial$"
	if event == eventLifecycle {
		plan.scenario = "^TestGitHubLayer_ConsumerLifecycle$"
	}

	return nil
}

// gitLabReleaseScenario is the GitLab release trial the settings name.
func gitLabReleaseScenario(settings string) (string, error) {
	parsed, err := livetest.ParseGitLabReleaseSettings(settings)
	if err != nil {
		return "", err
	}

	scenario, err := livetest.GitLabConsumerReleaseScenario(parsed.Scenario)

	return "^" + scenario + "$", err
}

// gitLabLifecycleScenario checks the lifecycle settings.
func gitLabLifecycleScenario(settings string) (string, error) {
	_, err := livetest.ParseGitLabLifecycleSettings(settings)

	return "^TestGitLabLayer_ConsumerLifecycle$", err
}

// consumer runs a consumer against this engine: `just test-live-consumer`.
func (l *launcher) consumer(forge, repo, event string, words []string) int {
	plan, err := planConsumer(forge, repo, event, words, os.Getenv)
	if err != nil {
		return l.refused(err)
	}

	if plan.check != nil {
		if plan.scenario, err = plan.check(plan.env.get("FORGE_CI_LIVE_CONSUMER_SETTINGS")); err != nil {
			// As the live tools' Go command said it through go run.
			return l.refused(refusal{"live preflight: " + err.Error(), 1})
		}
	}

	if err := plan.env.apply(); err != nil {
		_, _ = fmt.Fprintf(l.stderr, "live: %v\n", err)

		return 1
	}

	if !plan.github {
		return l.live("focused", plan.scenario)
	}

	return l.github(true, []string{"-parallel=2", "-v", "-run=" + plan.scenario})
}

func (l *launcher) refused(err error) int {
	if r, ok := errors.AsType[refusal](err); ok {
		_, _ = fmt.Fprintln(l.stderr, r.message)

		return r.status
	}

	_, _ = fmt.Fprintf(l.stderr, "live: %v\n", err)

	return 1
}

// github runs the hosted GitHub trial with go test, inside Forge Lab's
// `just github run`, its evidence outside the checkouts. As the consumer
// trial (replace) the go command takes the launcher's place, signals and
// all; a demo runs it to its end and then removes its checkout.
func (l *launcher) github(replace bool, flags []string) int {
	dir, err := livetest.EvidenceDir(os.Getenv, time.Now())
	if err != nil {
		_, _ = fmt.Fprintf(l.stderr, "live preflight: %v\n", err)

		return 1
	}

	_, _ = fmt.Fprintf(l.stderr, "live: evidence in %s\n", dir)

	if err := os.Setenv("FORGE_CI_LIVE_SNAPSHOT_EVIDENCE_DIR", dir); err != nil {
		_, _ = fmt.Fprintf(l.stderr, "live: %v\n", err)

		return 1
	}

	args := append([]string{"test", liveTag, "-count=1", noVCSStamp, "-timeout=5h"}, flags...)
	args = append(args, "./test/live/githubconsumer/")
	env := append(os.Environ(), "GOTOOLCHAIN=local", "GOPROXY=off", "GOSUMDB=off")

	if replace {
		path, err := exec.LookPath(l.goBin)
		if err == nil {
			l.sv.cleanup()

			if err = os.Chdir(l.repo); err == nil {
				err = syscall.Exec(path, append([]string{l.goBin}, args...), env) //nolint:gosec // The go command the run builds with.
			}
		}

		_, _ = fmt.Fprintf(l.stderr, "live: %v\n", err)

		return 127
	}

	command := l.command(l.goBin, args, "GOTOOLCHAIN=local", "GOPROXY=off", "GOSUMDB=off")

	// The demo's go test answers a signal itself; the demo waits for it.
	return exitStatus(l.sv.foreground(command))
}
