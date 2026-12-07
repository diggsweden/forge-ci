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

func TestRunnerLending_GitHubPilot(t *testing.T) {
	livetest.RegisterLiveScenario(t)

	if os.Getenv(livetest.GitHubContextEnv) == "" {
		t.Skipf("no GitHub backend: run inside Forge Lab github run, which sets %s", livetest.GitHubContextEnv)
	}

	if os.Getenv(livetest.GitHubLendingRunEnv) == "" && os.Getenv(livetest.GitHubLendingCommitEnv) == "" && os.Getenv(livetest.GitHubLendingWorkerEnv) == "" {
		livetest.NotCoveredf(t, "no hosted lending receipt: set %s, %s and %s after the approved pilot dispatch", livetest.GitHubLendingRunEnv, livetest.GitHubLendingCommitEnv, livetest.GitHubLendingWorkerEnv)
	}

	receipt, err := livetest.ReadGitHubLendingReceipt(os.Getenv)
	if err != nil {
		t.Fatal(err)
	}

	id, err := strconv.ParseInt(os.Getenv(organizationEnv), 10, 64)
	if err != nil || id <= 0 {
		t.Fatalf("%s must be the numeric ID of the authorized test organization", organizationEnv)
	}

	livetest.OpenGitHubTrial(t, id).CheckGitHubLendingRun(receipt)
}
