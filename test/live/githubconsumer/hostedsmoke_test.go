// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

//go:build live

package githubconsumer_test

import (
	"os"
	"strconv"
	"testing"

	"github.com/diggsweden/forge-ci/test/live/internal/livetest"
)

func TestHostedBuild_Smoke(t *testing.T) {
	livetest.RegisterLiveScenario(t)

	if os.Getenv(livetest.GitHubContextEnv) == "" {
		t.Skipf("no GitHub backend: set %s through an authorized Forge Lab GitHub session", livetest.GitHubContextEnv)
	}

	commit := os.Getenv(livetest.GitHubHostedSmokeCommitEnv)
	repo := os.Getenv(livetest.GitHubHostedSmokeRepoEnv)

	rawRepoID := os.Getenv(livetest.GitHubHostedSmokeRepoIDEnv)
	if commit == "" || repo == "" || rawRepoID == "" {
		livetest.NotCoveredf(t, "hosted smoke dispatch not authorized: set %s, %s and %s", livetest.GitHubHostedSmokeRepoEnv, livetest.GitHubHostedSmokeRepoIDEnv, livetest.GitHubHostedSmokeCommitEnv)

		return
	}

	repoID, err := strconv.ParseInt(rawRepoID, 10, 64)
	if err != nil || repoID <= 0 {
		t.Fatalf("%s must be the numeric ID of the authorized lender repository", livetest.GitHubHostedSmokeRepoIDEnv)
	}

	orgID, err := strconv.ParseInt(os.Getenv(organizationEnv), 10, 64)
	if err != nil || orgID <= 0 {
		t.Fatalf("%s must be the numeric ID of the authorized test organization", organizationEnv)
	}

	target := os.Getenv(livetest.GitHubHostedSmokeTargetEnv)
	if target == "" {
		target = "darwin/arm64"
	}

	livetest.OpenGitHubTrial(t, orgID).RunGitHubHostedSmoke(repo, repoID, commit, target)
}
