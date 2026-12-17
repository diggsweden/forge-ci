// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package live

import (
	"context"
	"net/http"
	"time"
)

// DispatchSnapshotFiles runs the example caller on the source branch itself.
func (d *ForgejoDriver) DispatchSnapshotFiles(ctx context.Context, repo Repo, branch, head string) (RunResult, error) {
	const workflow = "test-snapshot-files.yml"
	if branch == "" || head == "" {
		return RunResult{}, ErrMissingInput
	}
	address := d.repoURL(repo) + "/actions/workflows/" + workflow + "/dispatches"
	if err := labSendJSON(ctx, d.client, http.MethodPost, address, map[string]string{"ref": branch}); err != nil {
		return RunResult{}, err
	}
	run, err := d.WaitForRun(ctx, repo, Trigger{Kind: forgejoDispatch, Workflow: workflow, HeadSHA: head, Timeout: 25 * time.Minute})
	run.Repo, run.HeadSHA = repo, head

	return run, err
}
