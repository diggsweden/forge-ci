// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

// Command registry-boundary runs only inside a disposable GitLab producer job.
// Check the positive control first so an unavailable registry cannot pass.
package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"time"

	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/v1/empty"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/google/go-containerregistry/pkg/v1/remote/transport"
)

func main() {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	err := check(ctx, jobCredential{registry: os.Getenv("CI_REGISTRY")})
	cancel()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

var errBoundary = errors.New("publication registry isolation not established")

type jobCredential struct{ registry string }

func (c jobCredential) Resolve(resource authn.Resource) (authn.Authenticator, error) {
	user, token := os.Getenv("CI_REGISTRY_USER"), os.Getenv("CI_JOB_TOKEN")
	if c.registry != resource.RegistryStr() || user == "" || token == "" {
		return nil, errBoundary
	}

	return &authn.Basic{Username: user, Password: token}, nil
}

func check(ctx context.Context, keychain authn.Keychain) error {
	producer, err := name.NewRepository(os.Getenv("CI_REGISTRY_IMAGE"), name.StrictValidation)
	if err != nil {
		return err
	}
	publication, err := name.NewRepository(os.Getenv("PUBLICATION_IMAGE"), name.StrictValidation)
	if err != nil {
		return err
	}
	if producer.RegistryStr() != publication.RegistryStr() || producer.Name() == publication.Name() {
		return errBoundary
	}
	opts := []remote.Option{remote.WithContext(ctx), remote.WithAuthFromKeychain(keychain)}
	if err = remote.Write(producer.Tag("staging-control"), empty.Image, opts...); err != nil {
		return fmt.Errorf("staging control: %w", err)
	}

	return checkPublication(publication, opts)
}

func checkPublication(publication name.Repository, opts []remote.Option) error {
	sentinel, err := remote.Head(publication.Tag("sentinel"), opts...)
	if err != nil {
		return fmt.Errorf("read publication sentinel: %w", err)
	}
	staged, err := empty.Image.Digest()
	if err != nil || sentinel.Digest == staged || sentinel.Digest.String() != os.Getenv("SENTINEL_DIGEST") {
		return fmt.Errorf("sentinel digest mismatch or indistinguishable controls: %w", errBoundary)
	}
	for _, tag := range []string{"denied-control", "sentinel"} {
		if err = requireDenial(remote.Write(publication.Tag(tag), empty.Image, opts...)); err != nil {
			return fmt.Errorf("write publication tag %s: %w", tag, err)
		}
	}
	if err = requireDenial(remote.Delete(publication.Digest(sentinel.Digest.String()), opts...)); err != nil {
		return fmt.Errorf("delete publication manifest: %w", err)
	}

	return nil
}

func requireDenial(err error) error {
	var status *transport.Error
	if err == nil {
		return fmt.Errorf("operation succeeded: %w", errBoundary)
	}
	if !errors.As(err, &status) || (status.StatusCode != http.StatusUnauthorized && status.StatusCode != http.StatusForbidden) {
		return fmt.Errorf("%w: %w", errBoundary, err)
	}

	return nil
}
