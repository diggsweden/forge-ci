// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package live

import (
	"context"
	"fmt"
	"io/fs"
	"strings"
)

// GoReleaseArchives reads both handoffs by job ID from the same verified
// child. File-only Go releases transfer the build directly to the signer.
func (d *GitLabDriver) GoReleaseArchives(ctx context.Context, run RunResult) ([]byte, []byte, error) {
	build, sign, err := d.verifiedReleaseJobs(ctx, run, "go")
	if err != nil {
		return nil, nil, err
	}
	archive := func(id int64) ([]byte, error) {
		endpoint := fmt.Sprintf("%s/projects/%d/jobs/%d/artifacts", strings.TrimRight(d.endpoint.APIBaseURL, "/"), run.Repo.ID, id)

		return labGetBytes(ctx, d.client, endpoint, 64<<20)
	}
	unsigned, err := archive(build)
	if err != nil {
		return nil, nil, err
	}
	signed, err := archive(sign)

	return unsigned, signed, err
}

// ReleaseBuildFile reads one file from the unsigned dist handed to the signer
// by the specific "Build: release files" job returned by VerifiedReleaseBuild.
func (d *GitLabDriver) ReleaseBuildFile(ctx context.Context, repo Repo, buildID int64, name string) ([]byte, error) {
	if repo.ID <= 0 || buildID <= 0 || !fs.ValidPath(name) || name == "." || strings.ContainsAny(name, `\?#%`) {
		return nil, ErrMissingInput
	}
	endpoint := fmt.Sprintf("%s/projects/%d/jobs/%d/artifacts/_release-build/dist/%s",
		strings.TrimRight(d.endpoint.APIBaseURL, "/"), repo.ID, buildID, name)

	return labGetBytes(ctx, d.client, endpoint, 32<<20)
}
