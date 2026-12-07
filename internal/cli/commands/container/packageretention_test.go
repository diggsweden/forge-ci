// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package container

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestPackageRetentionTokenEnv_WithholdsAnotherRunnersToken(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		env  map[string]string
		want []string
	}{
		{
			name: "GitHub runner",
			env:  map[string]string{"GITHUB_ACTIONS": "true", "GITHUB_SERVER_URL": "https://github.com"},
			want: []string{"GH_TOKEN", "GITHUB_TOKEN"},
		},
		{
			name: "Forgejo runner",
			env: map[string]string{
				"GITHUB_ACTIONS": "true", "FORGEJO_ACTIONS": "true",
				"FORGEJO_SERVER_URL": "https://forgejo.example", "GITHUB_SERVER_URL": "https://forgejo.example",
			},
			want: []string{"GH_TOKEN"},
		},
		{
			name: "off a runner",
			env:  map[string]string{},
			want: []string{"GH_TOKEN", "GITHUB_TOKEN"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got := packageRetentionTokenEnv(func(key string) string { return tt.env[key] })
			assert.Equal(t, tt.want, got)
		})
	}
}
