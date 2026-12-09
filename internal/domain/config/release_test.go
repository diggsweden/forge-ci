// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package config_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/diggsweden/forge-ci/internal/domain/config"
)

func TestReleaseSettings_ParseAndValidateValidBlock(t *testing.T) {
	t.Parallel()

	cfg, err := config.Parse([]byte(`
artifacts:
  - name: app
    project-type: go
release:
  changelog-creator: git-cliff
  changelog-config: .forge-ci/gitcliff/cliff.toml
  commit-body-config: .forge-ci/gitcliff/commit-body.toml
  bot-name: Release Bot
  bot-email: release-bot@example.org
  asset-retention: 30
`))
	require.NoError(t, err)
	require.NoError(t, config.Validate(cfg))
	require.NotNil(t, cfg.Release)
	require.Equal(t, "git-cliff", cfg.Release.ChangelogCreator)
	require.Equal(t, ".forge-ci/gitcliff/cliff.toml", cfg.Release.ChangelogConfig)
	require.Equal(t, ".forge-ci/gitcliff/commit-body.toml", cfg.Release.CommitBodyConfig)
	require.Equal(t, "Release Bot", cfg.Release.BotName)
	require.Equal(t, "release-bot@example.org", cfg.Release.BotEmail)
	require.NotNil(t, cfg.Release.AssetRetention)
	require.Equal(t, 30, *cfg.Release.AssetRetention)
}

func TestReleaseSettings_RefusesInvalidValues(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		yaml string
	}{
		{
			name: "unknown changelog creator",
			yaml: "release:\n  changelog-creator: bogus\n",
		},
		{
			name: "escaping changelog config path",
			yaml: "release:\n  changelog-config: ../outside.toml\n",
		},
		{
			name: "absolute commit body config path",
			yaml: "release:\n  commit-body-config: /etc/passwd\n",
		},
		{
			name: "invalid bot email",
			yaml: "release:\n  bot-email: not-an-email\n",
		},
		{
			name: "zero asset retention",
			yaml: "release:\n  asset-retention: 0\n",
		},
		{
			name: "negative asset retention",
			yaml: "release:\n  asset-retention: -1\n",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			cfg, err := config.Parse([]byte("artifacts:\n  - {name: app, project-type: meta}\n" + tc.yaml))
			require.NoError(t, err)
			require.Error(t, config.Validate(cfg))
		})
	}
}
