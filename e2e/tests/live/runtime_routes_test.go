// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

//go:build live

package live_test

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"codefloe.com/itiquette/forge-lab-contract/labcontract"
	"github.com/diggsweden/forge-ci/e2e/internal/live"
)

// Capacity is a local operator action. Pass the acknowledged project identity,
// never a command or setting supplied by the checkout being built.
func provisionRuntimeCapacity(ctx context.Context, program string, repo live.Repo) error {
	if !filepath.IsAbs(program) || repo.ID <= 0 || repo.Owner == "" || repo.Name == "" {
		return fmt.Errorf("expected an absolute capacity provisioner and a scratch project identity: %w", live.ErrMissingInput)
	}
	// #nosec G702 -- operator-selected executable, absolute path and no shell.
	return exec.CommandContext(ctx, program, strconv.FormatInt(repo.ID, 10), repo.Owner+"/"+repo.Name).Run()
}

func TestOfflineRuntimeCapacity(t *testing.T) {
	program := filepath.Join(t.TempDir(), "capacity")
	if err := os.WriteFile(program, []byte("#!/bin/sh\n[ \"$#\" = 2 ] && [ \"$1\" = 42 ] && [ \"$2\" = owner/scratch ]\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	repo := live.Repo{ID: 42, Owner: "owner", Name: "scratch"}
	if err := provisionRuntimeCapacity(t.Context(), program, repo); err != nil {
		t.Fatal(err)
	}
	repo.ID++
	if err := provisionRuntimeCapacity(t.Context(), program, repo); err == nil {
		t.Fatal("ignored capacity refusal")
	}
}

func disposableRuntime(t *testing.T, provider string) bool {
	t.Helper()
	gl := os.Getenv("FORGE_CI_E2E_GITLAB_EPHEMERAL_RUNTIME") == "1"
	fj := os.Getenv("FORGE_CI_E2E_FORGEJO_EPHEMERAL_SIGNING") == "1"
	if !gl && !fj {
		return false
	}
	if gl != (provider == "gitlab") || fj != (provider == "forgejo") ||
		os.Getenv("FORGE_CI_E2E_PROVISION_RELEASE") != "" || os.Getenv("FORGE_CI_E2E_COSIGN_PUBLIC_KEY_FILE") != "" {
		t.Fatal("select only the current provider's disposable runtime signing without external signing inputs")
	}

	return true
}

func runtimeForgejoVars(t *testing.T, ep labcontract.Endpoint, namespace, public string, disposable bool) map[string]string {
	t.Helper()
	pool, err := live.ForgejoRuntimeBuilder(ep)
	if err != nil {
		t.Fatal(err)
	}
	ordinary, ok := ep.Runners.Ordinary(labcontract.LinuxAMD64)
	if !ok || len(ordinary.Tags) == 0 {
		t.Fatal("runtime signing requires ordinary linux/amd64 labels")
	}
	vars := map[string]string{
		"FORGE_CI_IMAGE_NAMESPACE":  namespace,
		"CI_RUNNER_LABEL":           labelsJSON(ordinary.Tags),
		"CI_RUNNER_LABEL_CONTAINER": labelsJSON(pool.Tags),
		"CI_IMAGE_BUILDER":          "buildah",
		"COSIGN_PUBLIC_KEY":         public,
		"RELEASE_PLATFORMS":         "linux/amd64",
	}
	if disposable {
		api, err := url.Parse(ep.APIBaseURL)
		if err != nil || api.Scheme != "https" || api.Host == "" || !strings.HasPrefix(namespace, api.Host+"/"+ep.Owner()+"/") {
			t.Fatal("disposable runtime publication requires the Forgejo registry and scratch owner")
		}
		vars["RELEASE_REGISTRY_USER"] = ep.Owner()
	} else {
		vars["RELEASE_REGISTRY_USER"] = requiredEnv(t, "REGISTRY_USERNAME")
	}
	if pool.JobProfile == labcontract.JobProfileNestedContainer {
		vars["CI_IMAGE_BUILDER_JOB_IMAGE"] = pinnedImage(t, "BUILDAH_IMAGE")
	}

	return vars
}

func TestOfflineRuntimeForgejoRoutes(t *testing.T) {
	const image = "registry.invalid/owner/buildah@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	t.Setenv("FORGE_CI_E2E_BUILDAH_IMAGE", image)
	t.Setenv("FORGE_CI_E2E_REGISTRY_USERNAME", "publisher")
	ep := labcontract.Endpoint{Runners: labcontract.Runners{
		{Role: labcontract.RoleRestricted, Platform: labcontract.LinuxAMD64, Tags: []string{"ordinary"}},
		{Role: labcontract.RolePrivileged, Platform: labcontract.LinuxAMD64, JobProfile: labcontract.JobProfileNestedContainer, Exclusive: true, Tags: []string{"nested", "native"}},
	}}
	vars := runtimeForgejoVars(t, ep, "registry.invalid/owner/project", "public", false)
	if vars["CI_RUNNER_LABEL"] != `["ordinary"]` || vars["CI_RUNNER_LABEL_CONTAINER"] != `["nested","native"]` ||
		vars["CI_IMAGE_BUILDER"] != "buildah" || vars["CI_IMAGE_BUILDER_JOB_IMAGE"] != image || vars["RELEASE_REGISTRY_USER"] != "publisher" {
		t.Fatal("expected separate ordinary and nested Buildah routes with the pinned job image")
	}
	ep.APIBaseURL = "https://registry.invalid/api/v1"
	ep.Credential.Username = "owner"
	if got := runtimeForgejoVars(t, ep, "registry.invalid/owner/project", "public", true); got["RELEASE_REGISTRY_USER"] != "owner" {
		t.Fatal("disposable runtime must publish as the scratch owner")
	}
}

func checkForgejoRuntimeRoutes(jobs live.ForgejoRuntimeJobs, targets []string) error {
	if len(targets) == 0 || !slices.Equal(jobs.Callers, []string{"Publish: runtime images"}) {
		return fmt.Errorf("runtime targets=%q callers=%q: %w", targets, jobs.Callers, live.ErrVerification)
	}
	// The caller selects linux/amd64 only. Forgejo can append the two
	// matrix values in either order; both spellings identify the same leg.
	aliases := make(map[string]string)
	leg := func(stage, target string) string {
		name := stage + " (" + target + ", amd64)"
		aliases[stage+" (amd64, "+target+")"] = name

		return name
	}
	var builds []string
	ordinary := []string{"coordinates", "plan", "build-cli", "request-runner", "collect", "request-smoke-runner"}
	for _, target := range targets {
		builds = append(builds, leg("Build: runtime candidate", target))
		ordinary = append(ordinary, leg("Check: runtime smoke", target),
			"Publish: scanned runtime candidates ("+target+")",
			"Sign: runtime image ("+target+")", "Promote: runtime image ("+target+")")
	}
	for _, route := range []struct {
		name      string
		got, want []string
	}{
		{"Buildah", slices.Clone(jobs.Builders), builds},
		{"ordinary", slices.Clone(jobs.Ordinary), ordinary},
	} {
		for i, name := range route.got {
			if canonical, ok := aliases[name]; ok {
				route.got[i] = canonical
			}
		}
		slices.Sort(route.got)
		slices.Sort(route.want)
		if !slices.Equal(route.got, route.want) {
			return fmt.Errorf("runtime %s jobs=%q, want %q: %w", route.name, route.got, route.want, live.ErrVerification)
		}
	}

	return nil
}

func TestOfflineRuntimeForgejoMatrix(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		change func(*live.ForgejoRuntimeJobs)
	}{
		{"native", nil},
		{"swapped_routes", func(j *live.ForgejoRuntimeJobs) { j.Builders[1], j.Ordinary[7] = j.Ordinary[7], j.Builders[1] }},
		{"duplicate_alias", func(j *live.ForgejoRuntimeJobs) {
			j.Builders = append(j.Builders, "Build: runtime candidate (go, amd64)")
		}},
		{"wrong_platform", func(j *live.ForgejoRuntimeJobs) { j.Ordinary[7] = "Check: runtime smoke (go, arm64)" }},
		{"missing_promote", func(j *live.ForgejoRuntimeJobs) { j.Ordinary = j.Ordinary[:len(j.Ordinary)-1] }},
		{"unexpected_caller", func(j *live.ForgejoRuntimeJobs) { j.Callers = append(j.Callers, "plan") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			jobs := live.ForgejoRuntimeJobs{
				Callers:  []string{"Publish: runtime images"},
				Builders: []string{"Build: runtime candidate (base, amd64)", "Build: runtime candidate (amd64, go)"},
				Ordinary: []string{"plan", "coordinates", "build-cli", "request-runner", "collect", "request-smoke-runner",
					"Check: runtime smoke (amd64, base)", "Check: runtime smoke (go, amd64)",
					"Publish: scanned runtime candidates (base)", "Publish: scanned runtime candidates (go)",
					"Sign: runtime image (base)", "Sign: runtime image (go)",
					"Promote: runtime image (base)", "Promote: runtime image (go)"},
			}
			if tc.change != nil {
				tc.change(&jobs)
			}
			if err := checkForgejoRuntimeRoutes(jobs, []string{"base", "go"}); (err != nil) != (tc.change != nil) {
				t.Fatalf("runtime routes: %v", err)
			}
		})
	}
}
