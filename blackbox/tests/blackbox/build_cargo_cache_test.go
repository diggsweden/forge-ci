// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

//go:build blackbox

package blackbox

import (
	"archive/tar"
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestCargoFetch_CacheChecksum serves two tar files differing by one payload
// byte. Only the matching crate may reach Cargo's cache. An empty offline
// index stops the subsequent locked fetch before it can repair either result.
func TestCargoFetch_CacheChecksum(t *testing.T) {
	t.Parallel()
	lockToolchains(t, "cargo")

	requireTool(t, "cargo")
	const entry = "index.crates.io-1949cf8c6b5b557f/witness-1.0.0.crate"
	const original = "crate"
	dir := copyTree(t, fixture("cargo-hello"))
	manifest, lock := filepath.Join(dir, "Cargo.toml"), filepath.Join(dir, "Cargo.lock")
	writeHandoffFile(t, manifest, readFile(t, manifest)+"\n[dependencies]\nwitness = '=1.0.0'\n")
	writeHandoffFile(t, lock, readFile(t, lock)+fmt.Sprintf(`
dependencies = ["witness"]

[[package]]
name = "witness"
version = "1.0.0"
source = "registry+https://github.com/rust-lang/crates.io-index"
checksum = "%x"
`, sha256.Sum256([]byte(original))))

	for _, payload := range []string{original, "cratE"} {
		var archive bytes.Buffer
		tw := tar.NewWriter(&archive)
		if err := tw.WriteHeader(&tar.Header{Name: entry, Mode: 0o600, Size: int64(len(payload))}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(payload)); err != nil {
			t.Fatal(err)
		}
		if err := tw.Close(); err != nil {
			t.Fatal(err)
		}

		mux := http.NewServeMux()
		server := httptest.NewServer(mux)
		t.Cleanup(server.Close)
		mux.HandleFunc("GET /_apis/artifactcache/cache", func(w http.ResponseWriter, r *http.Request) {
			_ = json.NewEncoder(w).Encode(map[string]string{
				"cacheKey": r.URL.Query().Get("keys"), "archiveLocation": server.URL + "/archive",
			})
		})
		mux.HandleFunc("GET /archive", func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write(archive.Bytes())
		})
		home := t.TempDir()
		_, stderr, code := run(t, runOpts{dir: dir, env: map[string]string{
			"CARGO_HOME": home, "CARGO_NET_OFFLINE": "true",
			"ACTIONS_CACHE_URL": server.URL, "ACTIONS_RUNTIME_TOKEN": "fixture",
		}}, "build", "cargo", "fetch", "--cache")
		if code == 0 || !strings.Contains(stderr, "no matching package named `witness`") ||
			!strings.Contains(stderr, fmt.Sprintf("cache downloaded (pending verification): bytes=%d ", archive.Len())) {
			t.Fatalf("%q: expected complete download then offline index failure: %s", payload, stderr)
		}
		path := filepath.Join(home, "registry", "cache", entry)
		restored := strings.Contains(stderr, "cache restored;")
		if payload == original {
			if !restored || readFile(t, path) != original {
				t.Fatalf("matching crate not restored: %s", stderr)
			}
		} else if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) || restored ||
			!strings.Contains(stderr, "cache restore unavailable or rejected;") {
			t.Fatalf("changed crate must be rejected without publication: lstat=%v: %s", err, stderr)
		}
	}
}
