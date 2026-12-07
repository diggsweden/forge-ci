// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package release

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/diggsweden/forge-ci/internal/cliio"

	"github.com/diggsweden/forge-ci/internal/domain/errs"
	"github.com/diggsweden/forge-ci/internal/domain/git"
	"github.com/diggsweden/forge-ci/internal/domain/version"
)

// SignPublishContextInput drives `release sign-publish-context`.
type SignPublishContextInput struct {
	ReleasePolicy string
	ReleaseSHA    string
	ReleaseTag    string
	ArtifactPath  string
	EnvFile       string
	RunnerTemp    string
}

// SignPublishContext validates the release hand-off inputs, creates the
// per-job state directory, and appends the environment contract consumed by the
// sign/promote/publish steps.
func SignPublishContext(out io.Writer, in SignPublishContextInput) error {
	releaseSHA := strings.TrimSpace(in.ReleaseSHA)
	if !git.ValidCommitSHA(releaseSHA) {
		return fmt.Errorf("sign-publish-context: release-sha must be a 40- or 64-character lowercase commit hex digest: %w", errs.ErrUsage)
	}

	releaseTag := strings.TrimSpace(in.ReleaseTag)
	if _, err := version.ValidateReleaseTag(releaseTag, in.ReleasePolicy); err != nil {
		return fmt.Errorf("sign-publish-context: release-tag must be stable or an explicitly permitted prerelease: %w: %w", err, errs.ErrUsage)
	}

	distDir := strings.TrimRight(strings.TrimSpace(in.ArtifactPath), "/")
	if distDir == "" {
		return fmt.Errorf("sign-publish-context: artifact-path is required: %w", errs.ErrUsage)
	}

	if strings.TrimSpace(in.EnvFile) == "" {
		return fmt.Errorf("sign-publish-context: env-file is required: %w", errs.ErrUsage)
	}

	if strings.TrimSpace(in.RunnerTemp) == "" {
		return fmt.Errorf("sign-publish-context: temp-dir is required: %w", errs.ErrUsage)
	}

	stateDir, err := os.MkdirTemp(in.RunnerTemp, "forge-ci-sign-and-publish.*")
	if err != nil {
		return fmt.Errorf("sign-publish-context: create state dir: %w", err)
	}

	if err := os.Chmod(stateDir, 0o700); err != nil { //nolint:gosec // G302 false positive: 0o700 is the intentionally private mode for the per-job state directory.
		return fmt.Errorf("sign-publish-context: chmod state dir %s: %w", stateDir, err)
	}

	entries := []string{
		"RELEASE_TAG=" + releaseTag,
		"RELEASE_SHA=" + releaseSHA,
		"DIST_DIR=" + distDir,
		// Neutral default basename (matches DefaultReleaseFilesManifest); a
		// consumer overrides the whole path via $RELEASE_FILES_MANIFEST.
		"RELEASE_FILES_MANIFEST=" + distDir + "/release-files.json",
		"SIGN_AND_PUBLISH_STATE_DIR=" + stateDir,
	}
	if err := appendReleaseEnvFile(in.EnvFile, entries...); err != nil {
		return err
	}

	if out != nil {
		_, _ = fmt.Fprintf(out, "sign-and-publish context exported for %s (%s)\n", releaseTag, releaseSHA)
	}

	return nil
}

func appendReleaseEnvFile(path string, entries ...string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil { //nolint:gosec // CI runner env file directory chosen by caller.
		return fmt.Errorf("sign-publish-context: create env file dir %s: %w", filepath.Dir(path), err)
	}

	if err := cliio.AppendLines(path, entries...); err != nil {
		return fmt.Errorf("sign-publish-context: append env entries: %w", err)
	}

	return nil
}
