// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package ociregistry

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/registry"
	"github.com/google/go-containerregistry/pkg/v1/empty"
	"github.com/google/go-containerregistry/pkg/v1/mutate"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/stretchr/testify/require"

	"github.com/diggsweden/forge-ci/internal/domain/errs"
)

func TestImportCredentials_CopyPrivateIndex(t *testing.T) {
	const (
		host                = "registry.example"
		source, destination = host + "/team/build", host + "/team/release"
	)

	store := registry.New()
	original := remote.DefaultTransport

	t.Cleanup(func() { remote.DefaultTransport = original })

	remote.DefaultTransport = pullAuthTestTransport(func(req *http.Request) (*http.Response, error) {
		if req.Body != nil {
			defer func() { _ = req.Body.Close() }()
		}

		rec := httptest.NewRecorder()
		user, password, ok := req.BasicAuth()

		build := strings.HasPrefix(req.URL.Path, "/v2/team/build/")
		if !ok || (build && (user != "reader" || password != "fixture")) || (!build && (user != "ci" || password != "secret")) {
			rec.Header().Set("WWW-Authenticate", `Basic realm="registry"`)
			rec.WriteHeader(http.StatusUnauthorized)
		} else {
			serverRequest := req.Clone(req.Context())
			if serverRequest.Body == nil {
				serverRequest.Body = http.NoBody
			}

			store.ServeHTTP(rec, serverRequest)
		}

		response := rec.Result()
		response.Request = req

		return response, nil
	})

	index := mutate.AppendManifests(empty.Index, mutate.IndexAddendum{Add: empty.Image})
	ref, err := name.NewTag(source + ":staged")
	require.NoError(t, err)
	require.NoError(t, remote.WriteIndex(ref, index, remote.WithContext(t.Context()), remote.WithAuth(&authn.Basic{Username: "reader", Password: "fixture"})))
	digest, err := index.Digest()
	require.NoError(t, err)
	a, err := WithImportCredentials(source, destination, "reader", "fixture", "", writeRegistryAuth(t, t.TempDir(), host))
	require.NoError(t, err)
	require.NoError(t, a.CopyTag(t.Context(), source+"@"+digest.String(), destination+":candidate"))
	got, err := a.ResolveDigest(t.Context(), destination+":candidate")
	require.NoError(t, err)
	require.Equal(t, digest.String(), got)
	// Named-stage promotion also copies the source's Cosign evidence.
	signature := strings.Replace(digest.String(), ":", "-", 1) + ".sig"
	require.NoError(t, remote.Write(ref.Context().Tag(signature), empty.Image, remote.WithContext(t.Context()), remote.WithAuth(&authn.Basic{Username: "reader", Password: "fixture"})))
	require.NoError(t, a.CopyWithSignatures(t.Context(), ref.String(), destination+":qa"))
	got, err = a.ResolveDigest(t.Context(), destination+":"+signature)
	require.NoError(t, err)
	want, err := empty.Image.Digest()
	require.NoError(t, err)
	require.Equal(t, want.String(), got)
}

func TestImportCredentials_ExactRepositoriesOnSharedHost(t *testing.T) {
	t.Parallel()

	const source, destination = "registry.example/team/build", "registry.example/team/release"

	file := writeRegistryAuth(t, t.TempDir(), "registry.example")
	a, err := WithImportCredentials(source, destination, "reader", "fixture", "https://gitlab.example", file)
	require.NoError(t, err)

	for repo, user := range map[string]string{
		source: "reader", destination: "ci", source + "/child": "", destination + "-other": "", "other.example/team/build": "",
	} {
		target, err := name.NewRepository(repo, name.StrictValidation)
		require.NoError(t, err)

		auth, err := a.keychain().Resolve(target)
		if user == "" {
			require.ErrorIs(t, err, errs.ErrInvalidConfig)
			require.Nil(t, auth)

			continue
		}

		require.NoError(t, err)
		login, err := auth.Authorization()
		require.NoError(t, err)
		require.Equal(t, user, login.Username)
	}

	for _, dest := range []string{source, "other.example/team/release"} {
		_, err := WithImportCredentials(source, dest, "reader", "fixture", "", file)
		require.ErrorIs(t, err, errs.ErrInvalidConfig)
	}
}

type pullAuthTestTransport func(*http.Request) (*http.Response, error)

func (f pullAuthTestTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestScopedPull_RejectsCredentialsOutsideTrustedOrigins(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		url        string
		authOrigin string
		authorize  bool
		wantPassed bool
	}{
		{"https://registry.example/v2/", "", true, true},
		{"https://REGISTRY.example:443/v2/", "", true, true},
		{"https://registry.example:8443/v2/", "", true, false},
		{"https://tokens.example:8443/token", "", true, false},
		{"https://tokens.example:8443/token", "https://tokens.example:8443", true, true},
		{"https://tokens.example/token", "https://tokens.example:8443", true, false},
		{"https://other.registry.example/blobs", "", true, false},
		{"https://storage.example/blobs", "", false, true},
		{"http://tokens.example:8443/token", "https://tokens.example:8443", true, false},
	} {
		t.Run(tc.url, func(t *testing.T) {
			t.Parallel()

			adapter, err := WithRepositoryPullCredentials("registry.example/org/image", "reader", "fixture", tc.authOrigin)
			require.NoError(t, err)

			forwarded := false
			transport := verifiedRegistryTransport{
				trustedAuth: adapter.pullAuth.trusted,
				base: pullAuthTestTransport(func(*http.Request) (*http.Response, error) {
					forwarded = true

					return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}, nil
				}),
			}
			req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, tc.url, nil)
			require.NoError(t, err)

			if tc.authorize {
				req.SetBasicAuth("reader", "fixture")
			}

			resp, err := transport.RoundTrip(req)
			if tc.wantPassed {
				require.NoError(t, err)
				require.NoError(t, resp.Body.Close())
			} else {
				require.ErrorIs(t, err, errs.ErrValidation)
			}

			require.Equal(t, tc.wantPassed, forwarded)
		})
	}
}

func TestScopedPullTokenPosts_RequireTrustedOrigin(t *testing.T) {
	t.Parallel()

	adapter, err := WithRepositoryPullCredentials("registry.example/org/image", "reader", "fixture", "https://tokens.example")
	require.NoError(t, err)

	transport := verifiedRegistryTransport{trustedAuth: adapter.pullAuth.trusted, base: pullAuthTestTransport(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}, nil
	})}
	for _, tc := range []struct {
		endpoint string
		trusted  bool
	}{{"https://tokens.example/exchange", true}, {"https://other.example/exchange", false}} {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, tc.endpoint, nil)
		require.NoError(t, err)

		resp, err := transport.RoundTrip(req)
		if !tc.trusted {
			require.ErrorIs(t, err, errs.ErrValidation)

			continue
		}

		require.NoError(t, err)
		require.NoError(t, resp.Body.Close())
	}
}

func TestScopedPullAuthOrigin_RejectsNonOrigins(t *testing.T) {
	t.Parallel()

	for _, origin := range []string{"http://tokens.example", "//tokens.example", "https://tokens.example/token", "https://tokens.example/?", "https://tokens.example/#", "https://user@tokens.example"} {
		_, err := WithRepositoryPullCredentials("registry.example/org/image", "reader", "fixture", origin)
		require.ErrorIs(t, err, errs.ErrInvalidConfig, origin)
	}
}
