// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package container

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/diggsweden/forge-ci/internal/domain/errs"
)

// The login's default auth file follows the containers-auth / docker-config
// search order. $DOCKER_CONFIG matters on a self-hosted runner: it is how a
// job scopes its credentials to a directory that goes away with the job, so
// a break that skipped it would write them to the home directory instead,
// where they outlive the run.
func TestDefaultRegistryAuthFile_Ladder(t *testing.T) {
	home := t.TempDir()
	authFile := filepath.Join(t.TempDir(), "auth.json")
	dockerConfig := t.TempDir()

	t.Setenv("HOME", home)
	t.Setenv("REGISTRY_AUTH_FILE", authFile)
	t.Setenv("DOCKER_CONFIG", dockerConfig)

	path, err := defaultRegistryAuthFile()
	require.NoError(t, err)
	require.Equal(t, authFile, path, "REGISTRY_AUTH_FILE wins over DOCKER_CONFIG")

	t.Setenv("REGISTRY_AUTH_FILE", "")

	path, err = defaultRegistryAuthFile()
	require.NoError(t, err)
	require.Equal(t, filepath.Join(dockerConfig, "config.json"), path)

	t.Setenv("DOCKER_CONFIG", "")

	path, err = defaultRegistryAuthFile()
	require.NoError(t, err)
	require.Equal(t, filepath.Join(home, ".docker", "config.json"), path)

	t.Setenv("HOME", "")

	_, err = defaultRegistryAuthFile()
	require.ErrorIs(t, err, errs.ErrPrerequisite)
	require.ErrorContains(t, err, "HOME is not set")
	require.ErrorContains(t, err, "DOCKER_CONFIG")
}
