// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

//go:build live

package live_test

import (
	"context"
	"testing"

	"codefloe.com/itiquette/forge-lab-contract/labcontract"
	"github.com/diggsweden/forge-ci/e2e/internal/live"
)

func verifyJobMarker(t *testing.T, driver live.ForgeDriver, run live.RunResult, name, marker string, tags []string) {
	t.Helper()
	probe, ok := driver.(interface {
		VerifyJobMarker(ctx context.Context, run live.RunResult, name, marker string, tags []string) error
	})
	if !ok {
		t.Fatal("provider cannot verify job markers")
	}
	if err := probe.VerifyJobMarker(workContext(t), run, name, marker, tags); err != nil {
		t.Fatal(err)
	}
}

func forForgejoConsumer(t *testing.T, check func(*testing.T, *live.ForgejoDriver, live.PublishedLayer, live.RepoOpts)) {
	t.Helper()
	session, drivers := openLabDrivers(t)
	for _, driver := range drivers {
		t.Run(liveCase(t, string(endpointOf(t, driver).Name)), func(t *testing.T) {
			d, ok := driver.(*live.ForgejoDriver)
			if !ok {
				t.Skip("requires Forgejo consumer actions")
			}
			layer := publishedLayerFor(t, session, d)
			for _, pair := range consumerPairs() {
				t.Run(liveCase(t, pair.name), func(t *testing.T) { check(t, d, layer, pair.opts) })
			}
		})
	}
}

type consumerPair struct {
	name string
	opts live.RepoOpts
}

func consumerPairs() []consumerPair {
	return []consumerPair{
		{"public-sha1", live.RepoOpts{ObjectFormat: "sha1"}},
		{"private-sha256", live.RepoOpts{Private: true, ObjectFormat: "sha256"}},
	}
}

func gitlabScenario(t *testing.T, run func(*testing.T, *live.GitLabDriver, string)) {
	t.Helper()
	_, drivers := openLabDrivers(t)
	for _, driver := range drivers {
		ep := endpointOf(t, driver)
		t.Run(liveCase(t, string(ep.Name)), func(t *testing.T) {
			gl, ok := driver.(*live.GitLabDriver)
			if !ok {
				t.Skip("requires GitLab")
			}
			pool, ok := ep.Runners.Ordinary(labcontract.LinuxAMD64)
			if !ok || pool.Tags == nil {
				t.Fatal("missing ordinary amd64 runner")
			}
			run(t, gl, labelsJSON(pool.Tags))
		})
	}
}
