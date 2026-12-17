// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

//go:build live

package live_test

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"codefloe.com/itiquette/forge-lab-contract/labclient"
	"codefloe.com/itiquette/forge-lab-contract/labcontract"
	"github.com/diggsweden/forge-ci/e2e/internal/lanetime"
	"github.com/diggsweden/forge-ci/e2e/internal/live"
)

type liveSuiteState struct {
	budget   lanetime.Budget
	work     func() context.Context
	mu       sync.Mutex
	session  *labclient.Session
	layers   map[string]live.PublishedLayer
	packages []live.OwnerPackage
}

//nolint:gochecknoglobals // TestMain owns the work lifetime, session and layers for this test binary.
var suite = &liveSuiteState{layers: map[string]live.PublishedLayer{}}

// liveCase declares a child before t.Run applies its filter. This keeps
// a group with no selected children from being mistaken for a passing case.
func liveCase(t *testing.T, name string) string {
	t.Helper()
	if suite.work().Err() != nil {
		t.Fatal("live suite interrupted")
	}
	t.Attr("live-case", name)

	return name
}

func TestMain(m *testing.M) {
	signals, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	work, cancelWork := context.WithCancel(suite.budget.WithBudget(context.Background()))
	interrupt := func(at time.Time) {
		suite.budget.Interrupt(at)
		cancelWork()
	}
	context.AfterFunc(signals, func() { interrupt(time.Now()) })
	suite.work = func() context.Context { return work }
	if path := os.Getenv("FORGE_CI_E2E_LANE_GUARD"); path != "" {
		checked := time.Now()
		if _, err := os.Stat(path); err != nil {
			cancelWork()
			stop()
			os.Exit(130)
		}
		go watchLauncher(work, interrupt, path, checked)
	}
	code := m.Run()

	suite.mu.Lock()
	ctx, cancel := lanetime.CleanupContext(work, 2*time.Minute)
	for _, layer := range suite.layers {
		if handle, ok := layer.Repo.Handle.(*labclient.Repository); ok && handle != nil {
			if err := handle.Delete(ctx); err != nil {
				fmt.Fprintf(os.Stderr, "delete scratch layer %s: %v\n", layer.OwnerRepo, err)
				code = 1
			}
		}
	}
	cancel()

	if suite.session != nil {
		audit, cancelAudit := suite.budget.AuditContext(work)
		left, err := suite.session.RunLeftovers(audit)
		// Owner coordinates such as Maven and scoped npm are not run-prefixed.
		// Audit only the exact versions admitted before publication, read-only.
		for _, pkg := range suite.packages {
			if present, lookupErr := pkg.Present(audit); lookupErr != nil || present {
				fmt.Fprintf(os.Stderr, "scratch %s package leftover %q: present=%t confirmed=%t\n",
					suite.session.RunPrefix(), pkg.Coordinate(), present, lookupErr == nil)
				code = 1
			}
		}
		cancelAudit()
		if err != nil || len(left) != 0 {
			fmt.Fprintf(os.Stderr, "scratch cleanup %s: %d resources remain, inventory confirmed=%t\n", suite.session.RunPrefix(), len(left), err == nil)
			code = 1
		}
		suite.session.Close()
	}
	suite.mu.Unlock()

	if work.Err() != nil || signals.Err() != nil {
		code = 130
	}
	cancelWork()
	stop()
	os.Exit(code)
}

// The launcher removes its private directory on interruption. Keep the Go
// test process and the JSON stream alive while normal cleanup unwinds.
func watchLauncher(ctx context.Context, interrupt func(time.Time), path string, checked time.Time) {
	tick := time.NewTicker(200 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		now := time.Now()
		if _, err := os.Stat(path); err != nil {
			// Charge the polling delay against grace, even after a slow wakeup.
			interrupt(checked)

			return
		}
		checked = now
	}
}

// Keep test completion and lane interruption independent. Cleanup operations
// use their own bounded contexts rather than continuing canceled work.
func workContext(t *testing.T) context.Context {
	t.Helper()
	parent := suite.budget.WithBudget(t.Context())
	if parent.Err() != nil {
		return parent
	}
	ctx, cancel := context.WithCancel(parent)
	work := suite.work()
	stop := context.AfterFunc(work, cancel)
	if work.Err() != nil {
		cancel()
	}
	t.Cleanup(func() { stop(); cancel() })

	return ctx
}

func openLabDrivers(t *testing.T) (*labclient.Session, []live.ForgeDriver) {
	t.Helper()
	if suite.work().Err() != nil {
		t.Fatal("live suite interrupted")
	}

	suite.mu.Lock()
	defer suite.mu.Unlock()

	session := suite.session
	if session == nil {
		cfg, err := live.ConfigFromEnv()
		if err != nil {
			t.Fatalf("load config: %v", err)
		}

		session, err = live.OpenLabSession(cfg)
		if err != nil {
			t.Fatalf("open forge-lab session: %v", err)
		}

		defer func() {
			if suite.session == nil {
				session.Close()
			}
		}()
		t.Logf("Forge Lab generation %s, scratch run prefix %s", session.Generation(), session.RunPrefix())
	}

	drivers := make([]live.ForgeDriver, 0, len(session.Endpoints()))
	for _, ep := range session.Endpoints() {
		d, err := live.NewLabDriver(session, ep)
		if err != nil {
			t.Fatalf("initialize %s: %v", ep.Name, err)
		}
		if suite.session == nil {
			admitEndpoint(t, ep, d)
		}
		drivers = append(drivers, d)
	}

	if len(drivers) == 0 {
		t.Fatal("no forge-lab endpoints available in contract")
	}

	suite.session = session

	return session, drivers
}

func pipelineWait() time.Duration {
	wait, _ := lanetime.Plan(os.Getenv(labcontract.EndpointsEnv), strings.Fields(os.Getenv("FORGE_CI_E2E_REQUIRED_TESTS")))

	return wait
}

func admitEndpoint(t *testing.T, ep labcontract.Endpoint, d live.ForgeDriver) {
	t.Helper()
	// OpenSession validates the credential now. Cleanup needs the same
	// account after the lane, with the contract's remaining-time margin.
	deadline, ok := t.Deadline()
	minimum := time.Now().Add(pipelineWait() + lanetime.Setup + lanetime.Cleanup)
	if !ok || deadline.Before(minimum) {
		deadline = minimum
	}
	if err := ep.Credential.CheckLifetime(deadline); err != nil {
		t.Fatalf("%s: credential will not cover this lane: %v", ep.Name, err)
	}
	if err := d.Preflight(workContext(t)); err != nil {
		t.Fatalf("[%s] preflight: %v", ep.Name, err)
	}
}

func endpointOf(t *testing.T, d live.ForgeDriver) labcontract.Endpoint {
	t.Helper()
	bound, ok := d.(interface{ Endpoint() labcontract.Endpoint })
	if !ok {
		t.Fatalf("%s is not a lab driver", d.Name())
	}

	return bound.Endpoint()
}

func publishedLayerFor(t *testing.T, session *labclient.Session, d live.ForgeDriver) live.PublishedLayer {
	t.Helper()
	ep := endpointOf(t, d)

	suite.mu.Lock()
	defer suite.mu.Unlock()

	if layer, ok := suite.layers[string(ep.Name)]; ok {
		return layer
	}

	cfg, err := live.ConfigFromEnv()
	if err != nil {
		t.Fatalf("load config: %v", err)
	}

	layer, err := live.PublishScratchLayer(workContext(t), session, ep, cfg.EngineSourceDir)
	if err != nil {
		t.Fatalf("[%s] publish scratch layer: %v", ep.Name, err)
	}

	suite.layers[string(ep.Name)] = layer

	return layer
}

// runUnpublished checks the same scratch account before and after the run,
// while the disposable repository is still available for inspection.
func runUnpublished(t *testing.T, d *live.ForgejoDriver, spec live.Scenario, artifacts ...string) live.RunResult {
	t.Helper()
	before, err := d.OwnerInventory(workContext(t))
	if err != nil {
		t.Fatal(err)
	}
	run := live.RunScenario(workContext(t), t, d, spec)
	if _, err = d.VerifyUnpublished(workContext(t), run, spec.Trigger, before, artifacts...); err != nil {
		t.Fatal(err)
	}

	return run
}

func goJobImage(t *testing.T) string {
	t.Helper()
	if os.Getenv("FORGE_CI_E2E_GO_IMAGE") != "" {
		return pinnedImage(t, "GO_IMAGE")
	}

	return live.DefaultGoJobImage
}

func buildLabOverlays(t *testing.T, session *labclient.Session, driver live.ForgeDriver, projectType, artifactName, allowedSigners string) map[string]string {
	t.Helper()

	layer := publishedLayerFor(t, session, driver)
	forge := driver.Name()

	overlays, err := live.RenderWorkflowOverlays(live.WorkflowSpec{
		Forge:                 forge,
		JobImage:              goJobImage(t),
		ServerURL:             layer.WebBaseURL,
		Host:                  layer.Host,
		LayerRepo:             layer.OwnerRepo,
		EngineRef:             layer.SHA,
		RunnerTags:            layer.RunnerTags,
		SSHHostKeyFingerprint: layer.SSHHostKeyFingerprint,
		ProjectType:           projectType,
		ArtifactName:          artifactName,
		AllowedSigners:        allowedSigners,
	})
	if err != nil {
		t.Fatalf("render lab overlays (%s/%s): %v", forge, projectType, err)
	}

	return overlays
}

func fixturePath(t *testing.T, name string) string {
	t.Helper()

	return live.FixturePath(workContext(t), t, name)
}
