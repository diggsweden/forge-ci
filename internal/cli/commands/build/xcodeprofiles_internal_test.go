// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package build

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// The command names Xcode's profiles directory under the job user's home;
// the signing setup installs there and never reads HOME itself.
func TestProvisioningProfilesDir_IsUnderTheJobUsersHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	dir, err := provisioningProfilesDir()
	require.NoError(t, err)
	require.Equal(t, filepath.Join(home, "Library", "MobileDevice", "Provisioning Profiles"), dir)

	t.Setenv("HOME", "")

	_, err = provisioningProfilesDir()
	require.Error(t, err)
}
