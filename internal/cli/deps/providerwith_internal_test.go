// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package deps

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/urfave/cli/v3"

	"github.com/diggsweden/forge-ci/internal/adapters/forgejo"
	"github.com/diggsweden/forge-ci/internal/adapters/github"
	"github.com/diggsweden/forge-ci/internal/adapters/gitlab"
	"github.com/diggsweden/forge-ci/internal/cli/cienv"
	"github.com/diggsweden/forge-ci/internal/domain/errs"
	"github.com/diggsweden/forge-ci/internal/domain/provider"
	"github.com/diggsweden/forge-ci/internal/testutil/testenv"
)

const givenToken = "given-token"

// chainNames is every variable the adapter can read the token from.
func chainNames(k providerEnvKey) []string {
	if slices.Contains(k.chain, k.name) {
		return k.chain
	}

	return append([]string{k.name}, k.chain...)
}

// adapterEnv returns the environment the adapter built by ProviderWith reads.
func adapterEnv(t *testing.T, token string) func(string) string {
	t.Helper()

	built, err := ProviderWith(&cli.Command{}, token)
	require.NoError(t, err)

	switch adapter := built.(type) {
	case *forgejo.Provider:
		return adapter.Env
	case *gitlab.Provider:
		return adapter.Env
	case *github.Provider:
		return adapter.Env
	default:
		require.Failf(t, "no Env seam", "%T", built)

		return nil
	}
}

// An explicit token is the one the adapter uses, with every variable the
// adapter could read a token from set to another value in the job
// environment. An empty token leaves all of them to the environment.
func TestProviderWith_AnExplicitTokenWinsOverEveryVariableOfItsChain(t *testing.T) {
	for _, forge := range []provider.ForgeAPI{provider.ForgeForgejo, provider.ForgeGitLab, provider.ForgeGitHub} {
		t.Run(string(forge), func(t *testing.T) {
			testenv.New(t)
			t.Setenv("FORGE_CI_PROVIDER", string(forge))

			key := providerEnvKeysFor(forge).token
			require.NotEmpty(t, key.name)

			for _, name := range chainNames(key) {
				t.Setenv(name, "ambient-"+name)
			}

			env := adapterEnv(t, "")
			for _, name := range chainNames(key) {
				require.Equal(t, "ambient-"+name, env(name), name)
			}

			env = adapterEnv(t, givenToken)

			for _, name := range chainNames(key) {
				want := ""
				if name == key.name {
					want = givenToken
				}

				require.Equal(t, want, env(name), name)
			}
		})
	}
}

// forgeHost records the requests one fake forge receives.
type forgeHost struct {
	server *httptest.Server
	mu     sync.Mutex
	seen   []string // "<path> <credential header>"
}

func newForgeHost(t *testing.T) *forgeHost {
	t.Helper()

	host := &forgeHost{}
	host.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host.mu.Lock()
		host.seen = append(host.seen, r.URL.Path+" "+r.Header.Get("Authorization")+r.Header.Get("PRIVATE-TOKEN")+r.Header.Get("JOB-TOKEN"))
		host.mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
	}))
	t.Cleanup(host.server.Close)

	return host
}

func (h *forgeHost) requests() []string {
	h.mu.Lock()
	defer h.mu.Unlock()

	return slices.Clone(h.seen)
}

// runTarget runs a command whose action fetches repository metadata for the
// global --repository through the adapter fetch builds.
func runTarget(t *testing.T, fetch func(context.Context, *cli.Command) (provider.RepoMetadataFetcher, error), args ...string) {
	t.Helper()

	require.NoError(t, runTargetErr(t, fetch, args...))
}

// runTargetErr is runTarget returning the command's error.
func runTargetErr(t *testing.T, fetch func(context.Context, *cli.Command) (provider.RepoMetadataFetcher, error), args ...string) error {
	t.Helper()

	root := &cli.Command{
		Name:  "forge-ci",
		Flags: cienv.GlobalFlags(),
		Commands: []*cli.Command{{Name: "leaf", Action: func(ctx context.Context, cmd *cli.Command) error {
			fetcher, err := fetch(ctx, cmd)
			if err != nil {
				return err
			}

			_, err = fetcher.FetchRepoMetadata(ctx, cienv.RepositoryOf(cmd))

			return err
		}}},
	}

	return root.Run(t.Context(), append([]string{"forge-ci"}, args...))
}

// fromCmd fetches through the adapter FromCmd wires, as every role does.
func fromCmd(ctx context.Context, cmd *cli.Command) (provider.RepoMetadataFetcher, error) {
	var fetcher provider.RepoMetadataFetcher

	err := FromCmd(ctx, cmd, func(d *Deps) error {
		fetcher = d.RepoMetadataFetcher()

		return nil
	})

	return fetcher, err
}

// Every forge's adapter acts on the run's one target. On a runner that is the
// runner's own server and repository, whatever another forge's names in the
// job environment say; the global --server-url and --repository move it, and
// the runner's job token stays off the host they name. Nothing reaches the
// stray host in either case.
func TestFromCmd_EveryAdapterActsOnTheRunsOneTarget(t *testing.T) {
	const jobToken = "synthetic-job-token"

	for _, tc := range []struct {
		forge provider.ForgeAPI
		// runner sets the runner's own names for server, repository, token.
		runner func(server string) map[string]string
		// stray sets other names for server and repository.
		stray      func(server string) map[string]string
		ownPath    string
		movedPath  string
		sentHeader string
	}{
		{
			forge: provider.ForgeForgejo,
			runner: func(server string) map[string]string {
				return map[string]string{
					"GITHUB_ACTIONS": "true", "FORGEJO_ACTIONS": "true", "FORGEJO_SERVER_URL": server,
					"FORGEJO_REPOSITORY": "own/repo", "FORGEJO_TOKEN": jobToken,
				}
			},
			stray: func(server string) map[string]string {
				return map[string]string{"CI_SERVER_URL": server, "CI_PROJECT_PATH": "stray/repo", "REPOSITORY": "stray/repo"}
			},
			ownPath: "/api/v1/repos/own/repo", movedPath: "/api/v1/repos/moved/repo", sentHeader: "token " + jobToken,
		},
		{
			forge: provider.ForgeGitHub,
			runner: func(server string) map[string]string {
				return map[string]string{
					"GITHUB_ACTIONS": "true", "GITHUB_SERVER_URL": server, "GITHUB_API_URL": server,
					"GITHUB_REPOSITORY": "own/repo", "GITHUB_TOKEN": jobToken,
				}
			},
			stray: func(server string) map[string]string {
				return map[string]string{
					"FORGEJO_SERVER_URL": server, "FORGEJO_REPOSITORY": "stray/repo",
					"CI_SERVER_URL": server, "CI_PROJECT_PATH": "stray/repo",
				}
			},
			ownPath: "/repos/own/repo", movedPath: "/api/v3/repos/moved/repo", sentHeader: "Bearer " + jobToken,
		},
		{
			forge: provider.ForgeGitLab,
			runner: func(server string) map[string]string {
				return map[string]string{
					"GITLAB_CI": "true", "CI_SERVER_URL": server, "CI_PROJECT_PATH": "own/repo", "CI_JOB_TOKEN": jobToken,
				}
			},
			stray: func(server string) map[string]string {
				return map[string]string{"FORGEJO_SERVER_URL": server, "GITHUB_SERVER_URL": server, "REPOSITORY": "stray/repo"}
			},
			ownPath: "/api/v4/projects/own/repo", movedPath: "/api/v4/projects/moved/repo", sentHeader: jobToken,
		},
	} {
		t.Run(string(tc.forge), func(t *testing.T) {
			testenv.New(t)

			own, stray, moved := newForgeHost(t), newForgeHost(t), newForgeHost(t)

			t.Setenv("FORGE_CI_PROVIDER", string(tc.forge))

			for name, value := range tc.stray(stray.server.URL) {
				t.Setenv(name, value)
			}

			for name, value := range tc.runner(own.server.URL) {
				t.Setenv(name, value)
			}

			runTarget(t, fromCmd, "leaf")
			require.Equal(t, []string{tc.ownPath + " " + tc.sentHeader}, own.requests())

			runTarget(t, fromCmd, "--server-url", moved.server.URL, "--repository", "moved/repo", "leaf")
			require.Equal(t, []string{tc.movedPath + " "}, moved.requests(), "the runner's job token must not follow the target")

			require.Empty(t, stray.requests())
			require.Len(t, own.requests(), 1)
		})
	}
}

// crossForge is one forge as a test meets it: its runner's names for its own
// server and repository, the token an operator sets for it on purpose, and
// what that token looks like on the wire.
type crossForge struct {
	runner func(server string) map[string]string
	// own names the forge's server and repository off a runner.
	own        func(server string) map[string]string
	tokenName  string
	token      string
	sentHeader string
	// movedPath is the request at a --server-url, ownPath at its own server.
	movedPath, ownPath string
}

func crossForges() map[provider.ForgeAPI]crossForge {
	return map[provider.ForgeAPI]crossForge{
		provider.ForgeGitHub: {
			runner: func(server string) map[string]string {
				return map[string]string{"GITHUB_ACTIONS": "true", "GITHUB_SERVER_URL": server, "GITHUB_API_URL": server, "GITHUB_REPOSITORY": "own/repo"}
			},
			own: func(server string) map[string]string {
				return map[string]string{"GITHUB_SERVER_URL": server, "GITHUB_API_URL": server}
			},
			tokenName: "GITHUB_TOKEN", token: "github-pat", sentHeader: "Bearer github-pat",
			movedPath: "/api/v3/repos/moved/repo", ownPath: "/repos/moved/repo",
		},
		provider.ForgeGitLab: {
			runner: func(server string) map[string]string {
				return map[string]string{"GITLAB_CI": "true", "CI_SERVER_URL": server, "CI_PROJECT_PATH": "own/repo"}
			},
			own:       func(server string) map[string]string { return map[string]string{"CI_SERVER_URL": server} },
			tokenName: "GITLAB_TOKEN", token: "gitlab-pat", sentHeader: "gitlab-pat",
			movedPath: "/api/v4/projects/moved/repo", ownPath: "/api/v4/projects/moved/repo",
		},
		provider.ForgeForgejo: {
			runner: func(server string) map[string]string {
				return map[string]string{"GITHUB_ACTIONS": "true", "FORGEJO_ACTIONS": "true", "FORGEJO_SERVER_URL": server, "FORGEJO_REPOSITORY": "own/repo"}
			},
			own:       func(server string) map[string]string { return map[string]string{"FORGEJO_SERVER_URL": server} },
			tokenName: "FORGEJO_TOKEN", token: "forgejo-pat", sentHeader: "token forgejo-pat",
			movedPath: "/api/v1/repos/moved/repo", ownPath: "/api/v1/repos/moved/repo",
		},
	}
}

// On a runner, a forge other than the runner's own has no server by default:
// the runner names its own forge's, and a token set on purpose for the
// selected forge must not be sent there. The command refuses until the global
// --server-url names the forge, and then only that host sees the token.
func TestFromCmd_AnotherForgeOnARunnerTakesAnExplicitServer(t *testing.T) {
	forges := crossForges()

	for runnerForge, runner := range forges {
		for selected, forge := range forges {
			if selected == runnerForge {
				continue
			}

			t.Run(string(runnerForge)+" runner, "+string(selected), func(t *testing.T) {
				testenv.New(t)

				own, moved := newForgeHost(t), newForgeHost(t)

				for name, value := range runner.runner(own.server.URL) {
					t.Setenv(name, value)
				}

				for _, other := range forges {
					t.Setenv(other.tokenName, other.token)
				}

				t.Setenv("FORGE_CI_PROVIDER", string(selected))

				err := runTargetErr(t, fromCmd, "leaf")
				require.ErrorIs(t, err, errs.ErrUsage)
				require.ErrorContains(t, err, "--server-url")
				require.Empty(t, own.requests(), "nothing reaches the runner's server")

				// A Forgejo runner injects $GITHUB_TOKEN as its own job token,
				// which stays off any other server.
				header := forge.sentHeader
				if runnerForge == provider.ForgeForgejo && selected == provider.ForgeGitHub {
					header = ""
				}

				runTarget(t, fromCmd, "--server-url", moved.server.URL, "--repository", "moved/repo", "leaf")
				require.Equal(t, []string{forge.movedPath + " " + header}, moved.requests())
				require.Empty(t, own.requests())
			})
		}
	}
}

// Off a runner each forge's default server comes from its own names only, so
// with every forge's server named in the shell, a --provider sends its token
// to its own host and to no other.
func TestFromCmd_OffARunnerEachForgeReadsItsOwnServer(t *testing.T) {
	forges := crossForges()

	for selected, forge := range forges {
		t.Run(string(selected), func(t *testing.T) {
			testenv.New(t)

			hosts := map[provider.ForgeAPI]*forgeHost{}

			for name, other := range forges {
				hosts[name] = newForgeHost(t)

				for key, value := range other.own(hosts[name].server.URL) {
					t.Setenv(key, value)
				}

				t.Setenv(other.tokenName, other.token)
			}

			t.Setenv("FORGE_CI_PROVIDER", string(selected))

			runTarget(t, fromCmd, "--repository", "moved/repo", "leaf")

			for name, host := range hosts {
				if name == selected {
					require.Equal(t, []string{forge.ownPath + " " + forge.sentHeader}, host.requests(), name)

					continue
				}

				require.Empty(t, host.requests(), "%s's host got %s's request", name, selected)
			}
		})
	}
}

// A token the runner injected is not offered as a forge's own token for a
// target the global --server-url moves off the runner's server: handed to
// ProviderWith as explicit, it would follow the target there. A token an
// operator set (GH_TOKEN) stays.
func TestProviderTokenEnv_WithholdsTheRunnersTokenFromAnotherServer(t *testing.T) {
	for _, tc := range []struct {
		forge    provider.ForgeAPI
		runner   map[string]string
		injected []string
	}{
		{
			forge:    provider.ForgeGitHub,
			runner:   map[string]string{"GITHUB_ACTIONS": "true", "GITHUB_SERVER_URL": "https://github.example"},
			injected: []string{"GITHUB_TOKEN"},
		},
		{
			forge:    provider.ForgeForgejo,
			runner:   map[string]string{"GITHUB_ACTIONS": "true", "FORGEJO_ACTIONS": "true", "FORGEJO_SERVER_URL": "https://forge.example"},
			injected: []string{"FORGEJO_TOKEN", "GITEA_TOKEN"},
		},
	} {
		t.Run(string(tc.forge), func(t *testing.T) {
			testenv.New(t)

			for name, value := range tc.runner {
				t.Setenv(name, value)
			}

			t.Setenv("FORGE_CI_PROVIDER", string(tc.forge))

			names := func(args ...string) []string {
				var got []string

				root := &cli.Command{
					Name:  "forge-ci",
					Flags: cienv.GlobalFlags(),
					Commands: []*cli.Command{{Name: "leaf", Action: func(_ context.Context, cmd *cli.Command) error {
						got = ProviderTokenEnv(cmd)

						return nil
					}}},
				}
				require.NoError(t, root.Run(t.Context(), append([]string{"forge-ci"}, args...)))

				return got
			}

			own := providerEnvKeysFor(tc.forge).ownTokens
			require.Equal(t, own, names("leaf"), "the runner's own server")

			elsewhere := names("--server-url", "https://other.example", "leaf")
			for _, name := range tc.injected {
				require.NotContains(t, elsewhere, name)
			}

			require.Len(t, elsewhere, len(own)-len(tc.injected))
		})
	}
}

// An explicit token goes to the target the global flags name, even on a
// Forgejo runner whose own server that is not.
func TestProviderWith_AnExplicitTokenGoesToTheTarget(t *testing.T) {
	testenv.New(t)

	own, moved := newForgeHost(t), newForgeHost(t)

	for name, value := range map[string]string{
		"FORGE_CI_PROVIDER": "forgejo", "GITHUB_ACTIONS": "true", "FORGEJO_ACTIONS": "true",
		"FORGEJO_SERVER_URL": own.server.URL, "FORGEJO_REPOSITORY": "own/repo", "FORGEJO_TOKEN": "job-token",
	} {
		t.Setenv(name, value)
	}

	withToken := func(_ context.Context, cmd *cli.Command) (provider.RepoMetadataFetcher, error) {
		forge, err := ProviderWith(cmd, givenToken)
		if err != nil {
			return nil, err
		}

		return RoleFrom[provider.RepoMetadataFetcher](forge, "repository metadata")
	}

	runTarget(t, withToken, "--server-url", moved.server.URL, "--repository", "moved/repo", "leaf")
	require.Equal(t, []string{"/api/v1/repos/moved/repo token " + givenToken}, moved.requests())
	require.Empty(t, own.requests())
}

// A forge's own token variables are ones its adapter reads, and no two forges
// share one: a verb that falls back to them cannot hand one forge's token to
// another forge's server.
func TestProviderTokenEnv_NamesTheDetectedForgeOnly(t *testing.T) {
	owner := map[string]provider.ForgeAPI{}

	for _, forge := range []provider.ForgeAPI{provider.ForgeForgejo, provider.ForgeGitLab, provider.ForgeGitHub, provider.ForgeLocal} {
		testenv.New(t)
		t.Setenv("FORGE_CI_PROVIDER", string(forge))

		keys := providerEnvKeysFor(forge)
		require.Equal(t, keys.ownTokens, ProviderTokenEnv(&cli.Command{}), forge)
		require.Equal(t, forge == provider.ForgeLocal, len(keys.ownTokens) == 0, forge)

		for _, name := range keys.ownTokens {
			require.Contains(t, chainNames(keys.token), name, forge)
			require.NotContains(t, owner, name, forge)

			owner[name] = forge
		}
	}
}

// Outside CI the error for a forge-only capability says how to reach a forge,
// with the variables the adapters really read.
func TestLocalUnsupportedError_SaysHowToReachAForge(t *testing.T) {
	t.Parallel()

	err := unsupportedRoleError(provider.ForgeLocal, "release asset retention")
	require.ErrorIs(t, err, errs.ErrUnsupported)

	for _, want := range []string{
		"--provider github with GH_TOKEN or GITHUB_TOKEN",
		"--provider forgejo with FORGEJO_TOKEN or GITEA_TOKEN and --server-url",
		"--provider gitlab with GITLAB_TOKEN",
	} {
		require.ErrorContains(t, err, want)
	}

	require.NotContains(t, unsupportedRoleError(provider.ForgeGitHub, "x").Error(), "--provider")
}
