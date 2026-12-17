// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

//go:build live

package live_test

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/registry"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/empty"
	"github.com/google/go-containerregistry/pkg/v1/mutate"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/google/go-containerregistry/pkg/v1/static"
	"github.com/google/go-containerregistry/pkg/v1/types"
)

const stageBundleMedia = "application/vnd.dev.sigstore.bundle.v0.3+json"

func TestOfflineCopiedSignatures(t *testing.T) {
	if _, err := exec.LookPath("cosign"); err != nil {
		t.Skip("cosign is required for the signed registry fixture")
	}
	server := httptest.NewServer(registry.New(registry.Logger(log.New(io.Discard, "", 0))))
	defer server.Close()
	repo, err := name.NewRepository(server.Listener.Addr().String()+"/scratch/stage", name.Insecure)
	if err != nil {
		t.Fatal(err)
	}
	if err = remote.Write(repo.Tag("image"), empty.Image); err != nil {
		t.Fatal(err)
	}
	hash, err := empty.Image.Digest()
	if err != nil {
		t.Fatal(err)
	}
	ref := repo.Digest(hash.String())
	keys := ephemeralSigningDir(t)
	check := stageSignatures{ref, filepath.Join(keys, "cosign.pub"), t.TempDir(), []remote.Option{remote.WithContext(t.Context())}}
	for _, att := range []struct{ kind, predicate string }{
		{"cyclonedx", `{"bomFormat":"CycloneDX","specVersion":"1.5","version":1,"components":[]}`},
		{"slsaprovenance1", `{"buildDefinition":{"buildType":"https://example.invalid/build"},"runDetails":{"builder":{"id":"https://example.invalid/builder"}}}`},
	} {
		if err = os.WriteFile(filepath.Join(keys, "predicate.json"), []byte(att.predicate), 0o600); err != nil {
			t.Fatal(err)
		}
		signStageFixture(t, keys, "attest", "--type", att.kind, "--predicate", "predicate.json", ref.Name())
	}
	refs, err := remote.Referrers(ref, check.opts...)
	if err != nil {
		t.Fatal(err)
	}
	index, err := refs.IndexManifest()
	if err != nil {
		t.Fatal(err)
	}
	if len(index.Manifests) != 2 {
		t.Fatalf("expected two stage attestation referrers, got %d", len(index.Manifests))
	}
	if err = check.inspect(t.Context(), http.DefaultTransport); err == nil || !strings.Contains(err.Error(), "no recognized Cosign signature") {
		t.Fatalf("expected attestations alone to fail the image signature check, got %v", err)
	}
	raw := signStageFixture(t, keys, "sign", ref.Name())
	if err = check.inspect(t.Context(), http.DefaultTransport); err != nil {
		t.Fatal(err)
	}
	wrongKey := check
	otherKeys := ephemeralSigningDir(t)
	wrongKey.key = filepath.Join(otherKeys, "cosign.pub")
	wrongSubject := check
	wrongSubject.ref = repo.Digest("sha256:" + strings.Repeat("a", 64))

	manifest, err := empty.Image.RawManifest()
	if err != nil {
		t.Fatal(err)
	}
	message := signStageBlob(t, keys, manifest)
	payload := []byte(fmt.Sprintf(`{"critical":{"type":"cosign container image signature","image":{"docker-manifest-digest":"%s"}}}`, hash))
	var signed struct {
		Message struct {
			Signature string `json:"signature"`
		} `json:"messageSignature"`
	}
	otherMessage := signStageBlob(t, keys, payload)
	if err := json.Unmarshal(otherMessage, &signed); err != nil {
		t.Fatal(err)
	}
	legacy := v1.Descriptor{MediaType: "application/vnd.dev.cosign.simplesigning.v1+json",
		Annotations: map[string]string{"dev.cosignproject.cosign/signature": signed.Message.Signature}}
	bundle := v1.Descriptor{MediaType: stageBundleMedia}
	entries := func(field, entries string) []byte {
		var doc map[string]json.RawMessage
		var material map[string]json.RawMessage
		if err := json.Unmarshal(raw, &doc); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(doc["verificationMaterial"], &material); err != nil {
			t.Fatal(err)
		}
		material[field] = json.RawMessage(entries)
		updated, err := json.Marshal(material)
		if err != nil {
			t.Fatal(err)
		}
		doc["verificationMaterial"] = updated
		result, err := json.Marshal(doc)
		if err != nil {
			t.Fatal(err)
		}

		return result
	}
	envelope := func(stmt string) []byte {
		return []byte(`{"verificationMaterial":{},"dsseEnvelope":{"signatures":[{"sig":"AQ=="}],"payload":"` + base64.StdEncoding.EncodeToString([]byte(stmt)) + `"}}`)
	}
	for _, tc := range []struct {
		name  string
		check stageSignatures
		layer v1.Descriptor
		raw   []byte
		want  string
	}{
		{"empty entries", check, bundle, entries("tlogEntries", "[]"), ""},
		{"logged", check, bundle, entries("tlogEntries", `[{"logIndex":"1"}]`), "embedded transparency-log entries"},
		{"proto logged", check, bundle, entries("tlog_entries", `[{}]`), "embedded transparency-log entries"},
		{"wrong signing key", wrongKey, bundle, raw, "cosign verify-blob-attestation"},
		{"wrong signed digest", wrongSubject, bundle, raw, "cosign verify-blob-attestation"},
		{"subjectless", check, bundle, envelope(`{"predicateType":"https://sigstore.dev/cosign/sign/v1"}`), "cosign verify-blob-attestation"},
		{"unknown format", check, bundle, []byte(`{"verificationMaterial":{},"unknown":{}}`), "unrecognized"},
		{"message signature", check, bundle, message, ""},
		{"wrong message digest", check, bundle, otherMessage, "cosign verify-blob"},
		{"wrong message key", wrongKey, bundle, message, "cosign verify-blob"},
		{"legacy", check, legacy, payload, ""},
		{"wrong legacy key", wrongKey, legacy, payload, "cosign verify-blob"},
		{"wrong legacy digest", wrongSubject, legacy, payload, "invalid legacy signature or subject"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ok, err := tc.check.verifyLayer(t.Context(), tc.layer, tc.raw)
			if ok != (tc.want == "") || (err == nil) != ok || err != nil && !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got signature=%t, err=%v, want %q", ok, err, tc.want)
			}
		})
	}
	provenance := envelope(`{"predicateType":"https://slsa.dev/provenance/v1"}`)
	if ok, err := check.verifyLayer(t.Context(), bundle, provenance); ok || err != nil {
		t.Fatalf("provenance classified as image signature: %t, %v", ok, err)
	}
	// The first valid signature must not mask a second one by another key.
	signStageFixture(t, otherKeys, "sign", ref.Name())
	if err := check.inspect(t.Context(), http.DefaultTransport); err == nil || !strings.Contains(err.Error(), "cosign verify-blob-attestation") {
		t.Fatalf("expected wrong-key rejection alongside valid signature, got %v", err)
	}
}

func signStageBlob(t *testing.T, keys string, raw []byte) []byte {
	t.Helper()
	if err := os.WriteFile(filepath.Join(keys, "blob"), raw, 0o600); err != nil {
		t.Fatal(err)
	}

	return signStageFixture(t, keys, "sign-blob", "blob")
}

func signStageFixture(t *testing.T, keys, verb string, args ...string) []byte {
	t.Helper()
	for file, data := range map[string]string{
		"config.json": `{"mediaType":"application/vnd.dev.sigstore.signingconfig.v0.2+json","rekorTlogConfig":{},"tsaConfig":{}}`,
		"root.json":   `{"mediaType":"application/vnd.dev.sigstore.trustedroot+json;version=0.1"}`,
	} {
		if err := os.WriteFile(filepath.Join(keys, file), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.CommandContext(t.Context(), "cosign", verb, "--yes", "--key", "cosign.key",
		"--signing-config", "config.json", "--trusted-root", "root.json", "--bundle", "bundle.json")
	cmd.Args = append(cmd.Args, args...)
	cmd.Dir = keys
	cmd.Env = []string{"HOME=" + keys, "DOCKER_CONFIG=" + keys, "COSIGN_PASSWORD="}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("sign: %v: %s", err, out)
	}

	return readFixtureBytes(t, filepath.Join(keys, "bundle.json"))
}

func TestOfflineStageReferrerDiscovery(t *testing.T) {
	store := registry.New(registry.Logger(log.New(io.Discard, "", 0)))
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.URL.Path, "/referrers/") {
			store.ServeHTTP(w, r)

			return
		}
		if strings.Contains(r.URL.Path, "/paged/") {
			w.Header().Set("Link", `</next>; rel="next"`)
		}
		w.Header().Set("Content-Type", string(types.OCIImageIndex))
		_, _ = io.WriteString(w, `{"schemaVersion":2,"manifests":[]}`)
	}))
	defer server.Close()
	hash, err := empty.Image.Digest()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		repo, want string
	}{
		{"paged", "paginated"},
		{"missing", "no recognized Cosign signature"},
		{"subjectless", "missing or wrong OCI subject"},
		{"fallback", "embedded transparency-log entries"},
		{"legacy", "embedded Rekor bundle"},
	} {
		t.Run(tc.repo, func(t *testing.T) {
			repo, err := name.NewRepository(server.Listener.Addr().String()+"/scratch/"+tc.repo, name.Insecure)
			if err != nil {
				t.Fatal(err)
			}
			check := stageSignatures{repo.Digest(hash.String()), "", t.TempDir(), []remote.Option{remote.WithContext(t.Context())}}
			tag := "sha256-" + hash.Hex
			const logged = `{"verificationMaterial":{"tlogEntries":[{}]},"messageSignature":{}}`
			img, err := mutate.AppendLayers(empty.Image, static.NewLayer([]byte(logged), stageBundleMedia))
			if err != nil {
				t.Fatal(err)
			}
			switch tc.repo {
			case "legacy":
				legacy, buildErr := mutate.Append(empty.Image, mutate.Addendum{
					Layer:       static.NewLayer([]byte("{}"), "application/vnd.dev.cosign.simplesigning.v1+json"),
					Annotations: map[string]string{"dev.sigstore.cosign/bundle": "{}"},
				})
				if buildErr != nil {
					t.Fatal(buildErr)
				}
				err = remote.Write(repo.Tag(tag+".sig"), legacy)
			case "fallback", "subjectless":
				if tc.repo == "fallback" {
					var ok bool
					img, ok = mutate.Subject(img, v1.Descriptor{Digest: hash}).(v1.Image)
					if !ok {
						t.Fatal("expected image with subject")
					}
				}
				err = remote.WriteIndex(repo.Tag(tag), mutate.AppendManifests(empty.Index, mutate.IndexAddendum{Add: img}))
			}
			if err != nil {
				t.Fatal(err)
			}
			if err := check.inspect(t.Context(), http.DefaultTransport); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want %q", err, tc.want)
			}
		})
	}
}
