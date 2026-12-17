// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

//go:build live

package live_test

import (
	"testing"

	"github.com/diggsweden/forge-ci/e2e/internal/live"
)

func forgejoSnapshotFile(t *testing.T, d *live.ForgejoDriver, repo live.Repo, id int64, file string) []byte {
	t.Helper()
	body, err := d.ArtifactZip(workContext(t), repo, id, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	files, err := live.ReadArtifactZip(body, "", map[string]int64{file: 1 << 20}, 1<<20)
	if err != nil {
		t.Fatal(err)
	}

	return files[file]
}

func forgejoSnapshotArtifacts(t *testing.T, d *live.ForgejoDriver, run live.RunResult, ids map[string]int64, head string) live.SnapshotArtifacts {
	t.Helper()
	epoch, err := d.CommitEpoch(workContext(t), run.Repo, head)
	if err != nil {
		t.Fatal(err)
	}

	return live.SnapshotArtifacts{
		Epoch:    epoch,
		Plan:     forgejoSnapshotFile(t, d, run.Repo, ids["snapshot-images-plan"], "snapshot-plan.json"),
		Receipts: forgejoSnapshotFile(t, d, run.Repo, ids["snapshot-images"], "container-images.json"),
	}
}
