// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

//go:build live

package live_test

import (
	"testing"
	"time"

	"github.com/diggsweden/forge-ci/e2e/internal/live"
)

func TestPR_QualityGate(t *testing.T) {
	forConsumerPR(t, func(t *testing.T, d live.ForgeDriver, spec live.Scenario) {
		t.Helper()
		runQualityGate(t, d, spec)
	})
}

func TestPR_PrivateHeadFinding(t *testing.T) {
	forConsumerPR(t, func(t *testing.T, d live.ForgeDriver, spec live.Scenario) {
		t.Helper()
		spec.Label = "pr-private-finding"
		spec.RepoOpts.Private = true
		spec.RejectionReason = "controlled finding on private PR head"
		spec.Trigger.HeadChanges["finding_test.go"] = `package main
import "testing"
func TestPrivateHead(t *testing.T) { t.Fatal("controlled finding on private PR head") }
`
		runQualityGate(t, d, spec)
	})
}

func forConsumerPR(t *testing.T, check func(*testing.T, live.ForgeDriver, live.Scenario)) {
	t.Helper()
	session, drivers := openLabDrivers(t)
	for _, driver := range drivers {
		t.Run(liveCase(t, string(endpointOf(t, driver).Name)), func(t *testing.T) {
			files := buildLabOverlays(t, session, driver, "go", "e2e-go-cli", "")
			check(t, driver, consumerPR(t, files))
		})
	}
}

func consumerPR(t *testing.T, files map[string]string) live.Scenario {
	t.Helper()

	return live.Scenario{
		Label: "pr-go-cli", FixtureDir: fixturePath(t, "go-cli"),
		Trigger: live.Trigger{
			Kind: live.TriggerPR, Workflow: "pullrequest.yml",
			BaseBranch: "main", Branch: "e2e-pr-check",
			HeadChanges: map[string]string{"pr-head.txt": "consumer head\n"},
			Overlays:    files, Timeout: 15 * time.Minute,
		},
	}
}

func runQualityGate(t *testing.T, driver live.ForgeDriver, spec live.Scenario, markers ...string) live.RunResult {
	t.Helper()
	layer := publishedLayerFor(t, suite.session, driver)
	if gl, ok := driver.(*live.GitLabDriver); ok {
		ctx := workContext(t)
		run := live.RunScenario(ctx, t, gl, spec)
		if err := gl.VerifyQualityGate(ctx, run, spec.Trigger, layer.RunnerTags, spec.RejectionReason); err != nil {
			t.Fatal(err)
		}

		return run
	}
	d, ok := driver.(*live.ForgejoDriver)
	if !ok {
		t.Fatal("unsupported quality gate provider")
	}
	run := runUnpublished(t, d, spec)
	_, isolation := spec.Trigger.Overlays[".forgejo/workflows/release-workflow.yml"]
	if err := d.VerifyQualityGate(workContext(t), run, layer.RunnerTags, isolation, markers...); err != nil {
		t.Fatal(err)
	}

	return run
}
