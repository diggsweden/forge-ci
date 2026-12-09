// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package container_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	containercmd "github.com/diggsweden/forge-ci/internal/cli/commands/container"
	"github.com/diggsweden/forge-ci/internal/domain/errs"
)

func TestReleaseImages_TagScopedDeletionRefusedOnForgeRegistryAndGHCR(t *testing.T) {
	t.Parallel()

	for _, verb := range []string{"cleanup", "rollback"} {
		for _, tc := range []struct {
			name string
			args []string
		}{
			{
				name: "forge own registry",
				args: []string{
					"release-images", verb,
					"--dist-dir", t.TempDir(),
					"--tag", "v1.0.0",
					"--registry", "codefloe.com",
					"--expected-image-repository", "codefloe.com/org/app",
					"--tag-scoped-deletion",
				},
			},
			{
				name: "ghcr",
				args: []string{
					"release-images", verb,
					"--dist-dir", t.TempDir(),
					"--tag", "v1.0.0",
					"--registry", "codefloe.com",
					"--expected-image-repository", "ghcr.io/org/app",
					"--tag-scoped-deletion",
				},
			},
		} {
			t.Run(verb+"/"+tc.name, func(t *testing.T) {
				t.Parallel()

				err := containercmd.New().Run(context.Background(), append([]string{"container"}, tc.args...))
				if !errors.Is(err, errs.ErrUsage) {
					t.Fatalf("err = %v, want ErrUsage", err)
				}

				if !strings.Contains(err.Error(), "tag-scoped-deletion") {
					t.Errorf("error should name tag-scoped-deletion: %v", err)
				}
			})
		}
	}
}
