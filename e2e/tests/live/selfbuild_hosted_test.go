// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

//go:build live && hosted

package live_test

import (
	"context"
	"testing"
	"time"

	"github.com/diggsweden/forge-ci/e2e/internal/live"
)

func TestGitHub_SelfBuild(t *testing.T) {
	t.Run(liveCase(t, "github"), func(t *testing.T) {
		source := selfBuildCandidate(t)
		d := openGitHubDriver(t)
		ctx, cancel := context.WithTimeout(workContext(t), 35*time.Minute)
		defer cancel()
		repo := live.NewScratchRepo(ctx, t, d, "self-build", live.RepoOpts{})
		// The initial push must not select the runtime publisher.
		vars := map[string]string{
			"FORGE_CI_PUBLICATION_BRANCH":  "disabled-self-build-publication",
			"FORGE_CI_PRERELEASE_BRANCH":   "disabled-self-build-publication",
			"FORGE_CI_COSIGN_TRANSPARENCY": "none",
		}
		run, err := d.DispatchSelfBuild(ctx, repo, source, vars)
		if err != nil {
			t.Fatal(err)
		}
		jobs, err := d.SelfBuildJobs(ctx, run)
		checkSelfBuild(t, source, run, jobs, err, "Go (build, test, lint)")
	})
}
