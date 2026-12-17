// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package commonflags_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/urfave/cli/v3"

	"github.com/diggsweden/forge-ci/internal/cli/commonflags"
	"github.com/diggsweden/forge-ci/internal/domain/errs"
)

func TestTrivyDBFlags(t *testing.T) {
	for _, tc := range []struct {
		name       string
		args       []string
		wantError  bool
		wantMirror string
		wantCache  string
	}{
		{name: "omitted"},
		{name: "mirror pair", args: []string{"--trivy-db-repository=mirror.example/db:2", "--trivy-java-db-repository=mirror.example/java:1"}, wantMirror: "mirror.example/db:2"},
		{name: "staged cache", args: []string{"--trivy-cache-dir=/runner/trivy", "--trivy-db-max-age=48h"}, wantCache: "/runner/trivy"},
		{name: "explicitly empty mirrors", args: []string{"--trivy-db-repository=", "--trivy-java-db-repository="}, wantError: true},
		{name: "explicitly empty cache", args: []string{"--trivy-cache-dir="}, wantError: true},
		{name: "age without cache", args: []string{"--trivy-db-max-age=48h"}, wantError: true},
		{name: "mixed modes", args: []string{"--trivy-db-repository=mirror.example/db:2", "--trivy-java-db-repository=mirror.example/java:1", "--trivy-cache-dir=/runner/trivy", "--trivy-db-max-age=48h"}, wantError: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cmd := &cli.Command{Flags: commonflags.TrivyDBFlags(), Action: func(ctx context.Context, cmd *cli.Command) error {
				sources, err := commonflags.TrivyDBSources(cmd)
				if err != nil {
					return err
				}

				mirror, _ := sources.Mirrors()
				cache, maxAge := sources.LocalCache()

				require.Equal(t, tc.wantMirror, mirror)
				require.Equal(t, tc.wantCache, cache)

				if tc.wantCache != "" {
					require.Equal(t, 48*time.Hour, maxAge)
				}

				nested := &cli.Command{Flags: commonflags.TrivyDBFlags(), Action: func(_ context.Context, child *cli.Command) error {
					got, err := commonflags.TrivyDBSources(child)
					require.NoError(t, err)
					require.Equal(t, sources, got)

					return nil
				}}

				return nested.Run(ctx, append([]string{"publish"}, commonflags.TrivyDBArgs(sources)...))
			}}

			err := cmd.Run(t.Context(), append([]string{"test"}, tc.args...))
			if tc.wantError {
				require.ErrorIs(t, err, errs.ErrUsage)
			} else {
				require.NoError(t, err)
			}
		})
	}
}
