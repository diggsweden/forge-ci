// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

//go:build live

package live_test

import (
	"context"
	"errors"
	"net/http"
	"os"
	"testing"

	"github.com/diggsweden/forge-ci/e2e/internal/live"
	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/v1/empty"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/google/go-containerregistry/pkg/v1/remote/transport"
)

func TestGitLabRelease_PrivateParent(t *testing.T) {
	gitlabScenario(t, func(t *testing.T, gl *live.GitLabDriver, _ string) {
		t.Helper()
		if os.Getenv("FORGE_CI_E2E_GITLAB_PROJECT_PUBLISHER") != "1" {
			t.Skip("enable the project publisher for the independent private registry control")
		}
		test := releaseCase{label: "private-base", kind: "base", fixture: "base-images", options: releaseOptions{privateParent: true}}
		if os.Getenv("FORGE_CI_E2E_GITLAB_EPHEMERAL_RELEASE") != "1" {
			requiredEnv(t, "RELEASE_SSH_PUBLIC_KEY_FILE")
		}
		run, _, bot := startConsumerRelease(t, gl, test, live.RepoOpts{Private: true})
		if bot == nil {
			bot = provisionedReleaseSigner(t)
		}
		final, dir := checkDelivery(t, gl, test, run, bot, releaseTag)
		ctx := workContext(t)
		if err := gl.VerifySingleDelivery(ctx, run, final, releaseTag); err != nil {
			t.Fatal(err)
		}
		for _, ref := range verifiedBases(ctx, t, gl, run, dir) {
			digest, err := name.NewDigest(ref, name.StrictValidation)
			if err != nil {
				t.Fatal(err)
			}
			requireRegistryDenial(workContext(t), t, digest, authn.Anonymous)
			got, err := remote.Head(digest, registryOptions(ctx)...)
			if err != nil || got.Digest.String() != digest.DigestStr() {
				t.Fatal("pull-only grant did not resolve the signed parent digest")
			}
		}
	})
}

func preparePrivateParent(ctx context.Context, t *testing.T, gl *live.GitLabDriver, consumer, publication live.Repo) {
	t.Helper()
	user, reader := gl.ProvisionParentReader(ctx, t, consumer, publication)
	defer clear(reader)
	host := registryHost(t, gl)
	t.Setenv("DOCKER_CONFIG", t.TempDir())
	registryLogin(ctx, t, host, user, reader)
	parent, err := name.NewRepository(baseRepository(t, gl, consumer), name.StrictValidation)
	if err != nil {
		t.Fatal(err)
	}
	auth, err := authn.DefaultKeychain.Resolve(parent)
	if err != nil {
		t.Fatal("cannot load isolated parent reader")
	}
	cfg, err := auth.Authorization()
	if err != nil || cfg == nil || cfg.Username != user || cfg.Password != string(reader) {
		t.Fatal("registry readback is not using the issued parent reader")
	}

	// A missing image would not establish project isolation. Seed a real
	// manifest with a different project's own publisher and read it back.
	other := auxRepo(ctx, t, gl, "parent-control")
	repo, err := name.NewRepository(host+"/"+other.Owner+"/"+other.Name, name.StrictValidation)
	if err != nil {
		t.Fatal(err)
	}
	writer, token := gl.ProjectPublisher(ctx, t, other)
	defer clear(token)
	opts := []remote.Option{remote.WithContext(ctx), remote.WithTransport(suite.session.HTTP().Transport),
		remote.WithAuth(&authn.Basic{Username: writer, Password: string(token)})}
	if err = remote.Write(repo.Tag("control"), empty.Image, opts...); err != nil {
		t.Fatal("cannot seed independent private registry control")
	}
	hash, err := empty.Image.Digest()
	if err != nil {
		t.Fatal(err)
	}
	ref := repo.Digest(hash.String())
	if got, err := remote.Head(ref, opts...); err != nil || got.Digest != hash {
		t.Fatal("private registry control is not readable by its publisher")
	}
	requireRegistryDenial(ctx, t, ref, auth)
}

func requireRegistryDenial(ctx context.Context, t *testing.T, ref name.Digest, auth authn.Authenticator) {
	t.Helper()
	_, err := remote.Head(ref, remote.WithContext(ctx), remote.WithTransport(suite.session.HTTP().Transport), remote.WithAuth(auth))
	var denied *transport.Error
	if !errors.As(err, &denied) || denied.StatusCode != http.StatusUnauthorized && denied.StatusCode != http.StatusForbidden {
		t.Fatal("expected registry authorization denial, not absence or a transport failure")
	}
}
