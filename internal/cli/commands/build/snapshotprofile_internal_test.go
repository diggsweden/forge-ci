// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package build

import (
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/diggsweden/forge-ci/internal/testutil/mockbinary"
	"github.com/diggsweden/forge-ci/internal/testutil/testenv"
	"github.com/stretchr/testify/require"
)

func TestSnapshotMavenProfile_AppliesToEveryPhaseAsOneArgument(t *testing.T) {
	for _, kind := range []string{"app", "lib"} {
		t.Run(kind, func(t *testing.T) {
			env := testenv.New(t)
			t.Chdir(env.Temp)
			require.NoError(t, os.WriteFile("pom.xml", []byte(`<project><modelVersion>4.0.0</modelVersion><groupId>fixture</groupId><artifactId>fixture</artifactId><version>1.2.3</version></project>`), 0o600))

			// Record argv without asking a runner's JVM to import its lab CA.
			env.Setenv("SSL_CERT_FILE", "")
			env.Setenv("CI_SERVER_TLS_CA_FILE", "")

			mock := mockbinary.New(t)
			mock.Add("mvn", "")
			mock.OnPath()
			require.NoError(t, mavenRunCmd().Run(t.Context(), []string{"run", "--working-dir", ".", "--build-type", kind, "--profile", "one, two", "--build-sbom=false"}))

			calls := mock.Invocations("mvn")
			require.GreaterOrEqual(t, len(calls), 2)

			for _, call := range calls {
				args := call.Args
				index := slices.Index(args, "-P")
				require.GreaterOrEqual(t, index, 0)
				require.Less(t, index+1, len(args))
				require.Equal(t, "one, two", args[index+1])
				require.Equal(t, 1, strings.Count(strings.Join(args, "\x00"), "-P"))
			}
		})
	}
}
