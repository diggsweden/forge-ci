// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package main

import (
	"context"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/registry"
	"github.com/google/go-containerregistry/pkg/v1/random"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/google/go-containerregistry/pkg/v1/remote/transport"
)

type anonymous struct{}

func (anonymous) Resolve(_ authn.Resource) (authn.Authenticator, error) { return authn.Anonymous, nil }

func TestRegistryControls(t *testing.T) {
	for _, tc := range []struct {
		name, restricted string
		pass             bool
	}{
		{"publication denied", "/v2/publish/", true},
		{"deletion allowed", "delete", false},
		{"overwrite allowed", "overwrite", false},
		{"publication writable", "", false},
		{"both denied", "/v2/", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := registry.New(registry.Logger(log.New(io.Discard, "", 0)))
			var seeded atomic.Bool
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if seeded.Load() && tc.restricted != "" && strings.HasPrefix(r.URL.Path, "/v2/publish/app/manifests/") && (r.Method == http.MethodPut || r.Method == http.MethodDelete) {
					if tc.restricted == "delete" && r.Method == http.MethodDelete || tc.restricted == "overwrite" && strings.HasSuffix(r.URL.Path, "/sentinel") {
						w.WriteHeader(http.StatusAccepted)

						return
					}
					http.Error(w, "denied", http.StatusForbidden)

					return
				}
				if tc.restricted == "/v2/" && strings.HasPrefix(r.URL.Path, "/v2/staging/") {
					http.Error(w, "denied", http.StatusForbidden)

					return
				}
				store.ServeHTTP(w, r)
			}))
			defer server.Close()
			host := strings.TrimPrefix(server.URL, "http://")
			tag, err := name.NewTag(host+"/publish/app:sentinel", name.StrictValidation)
			if err != nil {
				t.Fatal(err)
			}
			image, err := random.Image(1024, 1)
			if err != nil {
				t.Fatal(err)
			}
			if err = remote.Write(tag, image, remote.WithAuth(authn.Anonymous), remote.WithContext(t.Context())); err != nil {
				t.Fatal(err)
			}
			seeded.Store(true)
			digest, err := image.Digest()
			if err != nil {
				t.Fatal(err)
			}
			t.Setenv("CI_REGISTRY_IMAGE", host+"/staging/app")
			t.Setenv("PUBLICATION_IMAGE", tag.Context().Name())
			t.Setenv("SENTINEL_DIGEST", digest.String())
			if err := check(t.Context(), anonymous{}); (err == nil) != tc.pass {
				t.Fatalf("unexpected boundary: %v", err)
			}
		})
	}
}

func TestRequireDenial(t *testing.T) {
	for _, tc := range []struct {
		err    error
		denied bool
	}{
		{nil, false},
		{context.DeadlineExceeded, false},
		{&transport.Error{StatusCode: 404}, false},
		{&transport.Error{StatusCode: 500}, false},
		{&transport.Error{StatusCode: 401}, true},
		{&transport.Error{StatusCode: 403}, true},
	} {
		if got := requireDenial(tc.err) == nil; got != tc.denied {
			t.Errorf("denial=%v, expected %v for %v", got, tc.denied, tc.err)
		}
	}
}
