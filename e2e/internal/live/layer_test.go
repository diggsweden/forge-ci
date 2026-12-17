// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package live

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"codefloe.com/itiquette/forge-lab-contract/labcontract"
)

func TestRendererArchive(t *testing.T) {
	data := []byte("pinned archive")
	digest := fmt.Sprintf("%x", sha256.Sum256(data))
	for renderer, want := range map[string]string{
		"git-cliff":  "git-cliff-1.2.3-x86_64-unknown-linux-musl.tar.gz",
		"git-chglog": "git-chglog_1.2.3_linux_amd64.tar.gz",
	} {
		if got, err := RendererArchive(renderer, "1.2.3", digest, data); err != nil || got != want {
			t.Fatalf("archive = %q, %v", got, err)
		}
		if _, err := RendererArchive(renderer, "1.2.3", digest, []byte("changed archive")); err == nil {
			t.Fatal("accepted different bytes")
		}
		if _, err := RendererArchive(renderer, "../1.2.3", digest, data); err == nil {
			t.Fatal("accepted a path as a version")
		}
	}
}

func TestGitLabRendererReuse(t *testing.T) {
	const archive = "pinned"
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte(archive)))
	var puts, gets atomic.Int32
	var corrupt atomic.Bool
	mux := http.NewServeMux()
	const path = "/projects/42/packages/generic/git-cliff/v1.2.3/git-cliff-1.2.3-x86_64-unknown-linux-musl.tar.gz"
	mux.HandleFunc("PUT "+path, func(w http.ResponseWriter, _ *http.Request) {
		puts.Add(1)
		w.WriteHeader(http.StatusCreated)
	})
	mux.HandleFunc("GET "+path, func(w http.ResponseWriter, _ *http.Request) {
		gets.Add(1)
		if corrupt.Load() {
			_, _ = io.WriteString(w, "broken")

			return
		}
		_, _ = io.WriteString(w, archive)
	})
	d := GitLabDriver{localAPI(t, labcontract.GitLab, mux)}
	layer := PublishedLayer{Repo: Repo{ID: 42}, renderers: &rendererMirror{digests: make(map[string]string)}}
	for _, tc := range []struct {
		step, local string
		corrupt     bool
		wantErr     error
		puts, gets  int32
	}{
		{"failed staging", archive, true, ErrVerification, 1, 1},
		{"retry", archive, false, nil, 2, 2},
		{"invalid local bytes", "broken", false, ErrVerification, 2, 2},
		{"reuse", archive, false, nil, 2, 3},
		{"remote drift", archive, true, ErrVerification, 2, 4},
		{"restage", archive, false, nil, 3, 5},
	} {
		corrupt.Store(tc.corrupt)
		_, err := layer.stageRenderer(t.Context(), &d, "git-cliff", "1.2.3", digest, []byte(tc.local))
		if !errors.Is(err, tc.wantErr) || puts.Load() != tc.puts || gets.Load() != tc.gets {
			t.Fatalf("%s: PUTs=%d GETs=%d err=%v", tc.step, puts.Load(), gets.Load(), err)
		}
	}

	t.Run("concurrent consumers of a fresh layer", func(t *testing.T) {
		puts.Store(0)
		gets.Store(0)
		fresh := PublishedLayer{Repo: Repo{ID: 42}, renderers: &rendererMirror{digests: make(map[string]string)}}
		results := make(chan error, 2)
		for range 2 {
			go func(consumer PublishedLayer) {
				_, err := consumer.stageRenderer(t.Context(), &d, "git-cliff", "1.2.3", digest, []byte(archive))
				results <- err
			}(fresh)
		}
		for range 2 {
			if err := <-results; err != nil {
				t.Error(err)
			}
		}
		if puts.Load() != 1 || gets.Load() != 2 {
			t.Fatalf("want one upload and two readbacks, got PUTs=%d GETs=%d", puts.Load(), gets.Load())
		}
	})
}

func TestLayerRunnerSSH(t *testing.T) {
	ssh := &labcontract.SSH{BaseURL: "ssh://git@operator.invalid:2222", HostKeyFingerprint: "SHA256:fixture"}
	for _, host := range []string{"forgejo.k3s.forgelab", "gitlab.k3s.forgelab"} {
		ep := labcontract.Endpoint{APIBaseURL: "https://" + host, SSH: ssh}
		base, pin := endpointSSH(ep)
		if base == "" || base == ssh.BaseURL || pin != ssh.HostKeyFingerprint {
			t.Errorf("%s: expected pinned runner route, got %q %q", host, base, pin)
		}
	}
	for _, ep := range []labcontract.Endpoint{
		{APIBaseURL: "https://unknown.invalid", SSH: ssh},
		{APIBaseURL: "https://forgejo.k3s.forgelab"},
		{APIBaseURL: "https://forgejo.k3s.forgelab", SSH: &labcontract.SSH{BaseURL: ssh.BaseURL}},
	} {
		if base, pin := endpointSSH(ep); base != "" || pin != "" {
			t.Error("exposed an unsupported or unpinned route")
		}
	}
}

func TestSelfBuildFailureNames(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	dir, sha, err := initAndCommitTree(t.Context(), t.TempDir(), "main", "sha1", "", map[string]string{
		"internal/app/gate_test.go": "package app\nfunc TestGate(t *testing.T) {}\n",
		"scripts/ci/gate_test.go":   "package ci\nfunc TestScript(t *testing.T) {}\n",
		"blackbox/gate_test.go":     "package blackbox\nfunc TestIndependent(t *testing.T) {}\n",
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.RemoveAll(dir) }()
	source := SelfBuildSource{dir: dir, SHA: sha}
	run := RunResult{HeadSHA: sha, Details: `--- FAIL: TestUnknown (0s)
--- FAIL: TestGateExtra (0s)
--- FAIL: TestGate (0s)
--- FAIL: TestIndependent (0s)
--- FAIL: TestScript (0s)
    --- FAIL: TestGate/private-value (0s)`}
	if got := source.FailedTests(t.Context(), run); len(got) != 2 || got[0] != "TestGate" || got[1] != "TestScript" {
		t.Fatalf("want only declared root module test names, got %q", got)
	}
}

func TestFrozenLayer(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	const checksum = ".engine/bin/forge-ci-linux-amd64.sha256"
	digest := strings.Repeat("a", 64)
	dir, sha, err := initAndCommitTree(t.Context(), t.TempDir(), "main", "sha1", "", map[string]string{checksum: digest + "  bin/forge-ci\n"})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.RemoveAll(dir) }()
	if head, err := cleanLayerHEAD(t.Context(), dir); err != nil || head != sha {
		t.Fatalf("clean source: %s %v", head, err)
	}
	if got, err := readRecordedEngineDigest(dir, "amd64"); err != nil || got != digest {
		t.Fatalf("recorded digest: %s %v", got, err)
	}
	if err := applyOverlays(dir, map[string]string{checksum: strings.Repeat("x", 64)}); err != nil {
		t.Fatal(err)
	}
	if _, err := cleanLayerHEAD(t.Context(), dir); !errors.Is(err, ErrVerification) {
		t.Fatal("dirty source accepted")
	}
	if _, err := readRecordedEngineDigest(dir, "amd64"); !errors.Is(err, ErrVerification) {
		t.Fatal("invalid digest accepted")
	}
}

func TestRecordedEngineDigest(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, ".engine", "bin")
	if err := os.MkdirAll(bin, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(bin, "forge-ci-linux-arm64.sha256")
	digest := strings.Repeat("a", 64)
	record := digest + "  bin/forge-ci"
	for _, tc := range []struct {
		name, content string
		valid         bool
	}{
		{"no final newline", record, true},
		{"shell whitespace", " \t" + digest + "\tbin/forge-ci \t\n", true},
		{"missing name", digest, false},
		{"package filename", record + "-linux-arm64", false},
		{"uppercase", strings.ToUpper(digest) + "  bin/forge-ci", false},
		{"extra field", record + " extra", false},
		{"two records", record + "\n" + record, false},
		{"blank line", record + "\n\n", false},
		{"carriage return", record + "\r\n", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := os.WriteFile(path, []byte(tc.content), 0o600); err != nil {
				t.Fatal(err)
			}
			got, err := readRecordedEngineDigest(dir, "arm64")
			if tc.valid {
				if err != nil || got != digest {
					t.Fatalf("digest %q: %v", got, err)
				}
			} else if !errors.Is(err, ErrVerification) {
				t.Fatalf("invalid record: got %q, %v", got, err)
			}
		})
	}
	if err := os.WriteFile(path, []byte(record), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Base(path), filepath.Join(bin, "forge-ci-linux-amd64.sha256")); err != nil {
		t.Fatal(err)
	}
	if _, err := readRecordedEngineDigest(dir, "amd64"); !errors.Is(err, ErrVerification) {
		t.Fatal("accepted a symlink to a valid record")
	}
}

func TestLayerEngines(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	amd := labcontract.RunnerPool{Role: labcontract.RoleRestricted, Platform: labcontract.LinuxAMD64}
	arm := labcontract.RunnerPool{Role: labcontract.RoleRestricted, Platform: labcontract.LinuxARM64}
	privileged := labcontract.RunnerPool{Role: labcontract.RolePrivileged, Platform: labcontract.LinuxARM64, Exclusive: true}
	amdDigest := fmt.Sprintf("%x", sha256.Sum256([]byte("engine-amd64")))
	armDigest := fmt.Sprintf("%x", sha256.Sum256([]byte("engine-arm64")))
	for _, tc := range []struct {
		name      string
		forge     labcontract.Forge
		pools     labcontract.Runners
		armRecord string
		wantErr   error
	}{
		{"amd64 only", labcontract.Forgejo, labcontract.Runners{amd}, "", nil},
		{"privileged arm", labcontract.Forgejo, labcontract.Runners{amd, privileged}, "", nil},
		{"gitlab", labcontract.GitLab, labcontract.Runners{amd, arm}, "", nil},
		{"dual", labcontract.Forgejo, labcontract.Runners{arm, amd}, armDigest, nil},
		{"missing arm record", labcontract.Forgejo, labcontract.Runners{amd, arm}, "", os.ErrNotExist},
		{"stale arm record", labcontract.Forgejo, labcontract.Runners{amd, arm}, amdDigest, ErrVerification},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := map[string]string{
				"scripts/ci/engine-binary.sh":             `[[ $1 == build ]] && printf 'engine-%s' "$2" > "$3"`,
				".engine/bin/forge-ci-linux-amd64.sha256": amdDigest + "  bin/forge-ci\n",
			}
			if tc.armRecord != "" {
				files[".engine/bin/forge-ci-linux-arm64.sha256"] = tc.armRecord + "  bin/forge-ci\n"
			}
			dir, sha, err := initAndCommitTree(t.Context(), t.TempDir(), "main", "sha1", "", files)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = os.RemoveAll(dir) }()
			ep := labcontract.Endpoint{Forge: tc.forge, Runners: tc.pools}
			engines, err := buildLayerEngines(t.Context(), ep, dir, sha, t.TempDir())
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("build: got %v, want %v", err, tc.wantErr)
			}
			if err != nil {
				return
			}
			if len(engines) == 0 || engines[0].digest != amdDigest {
				t.Fatal("lost the default amd64 pin")
			}
			if tc.armRecord == "" {
				if len(engines) != 1 {
					t.Fatal("unexpected extra engine")
				}

				return
			}
			checkDualEngineUpload(t, ep, engines, amdDigest, armDigest)
		})
	}
}

func checkDualEngineUpload(t *testing.T, ep labcontract.Endpoint, engines []enginePackage, amdDigest, armDigest string) {
	t.Helper()
	mux := http.NewServeMux()
	for arch, digest := range map[string]string{"amd64": amdDigest, "arm64": armDigest} {
		path := "/api/packages/lab/generic/forge-ci/" + digest + "/forge-ci-linux-" + arch
		var puts, gets atomic.Int32
		mux.HandleFunc("PUT "+path, func(w http.ResponseWriter, r *http.Request) {
			body, err := io.ReadAll(r.Body)
			if err != nil || string(body) != "engine-"+arch {
				t.Errorf("wrong engine at %s: %q, %v", path, body, err)
			}
			puts.Add(1)
			w.WriteHeader(http.StatusConflict)
		})
		mux.HandleFunc("GET "+path, func(w http.ResponseWriter, _ *http.Request) {
			gets.Add(1)
			_, _ = io.WriteString(w, "engine-"+arch)
		})
		t.Cleanup(func() {
			if puts.Load() != 1 || gets.Load() != 1 {
				t.Errorf("%s: expected one upload and readback", path)
			}
		})
	}
	server := forgejoPackageServer(t, mux)
	ep.WebBaseURL = server.URL
	if err := uploadEnginePackages(t.Context(), testAPI{server.Client()}, ep, Repo{Owner: "lab"}, engines); err != nil {
		t.Fatal(err)
	}
}

func forgejoPackageServer(t *testing.T, mux *http.ServeMux) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if (r.Header.Get("X-Test-Lab") != "") != (r.Method == http.MethodPut) {
			t.Errorf("expected authorized PUT and anonymous GET, got wrong authorization for %s", r.Method)
			w.WriteHeader(http.StatusForbidden)

			return
		}
		mux.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)

	return server
}

func TestEnginePublicationReadback(t *testing.T) {
	const binary = "engine"
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte(binary)))
	file := filepath.Join(t.TempDir(), "engine")
	if err := os.WriteFile(file, []byte(binary), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		status int
		body   string
		want   error
	}{
		{"created", 201, binary, nil},
		{"already present", 409, binary, nil},
		{"corrupt conflict", 409, "broken", ErrVerification},
		{"extra bytes", 201, binary + "!", ErrVerification},
		{"truncated", 201, "eng", ErrVerification},
		{"upload denied", 403, binary, ErrHTTPStatus},
		{"anonymous download denied", 409, "", ErrHTTPStatus},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mux := http.NewServeMux()
			mux.HandleFunc("PUT /package", func(w http.ResponseWriter, r *http.Request) {
				body, err := io.ReadAll(r.Body)
				if err != nil || string(body) != binary || r.ContentLength != int64(len(binary)) {
					t.Error("wrong engine uploaded")
				}
				w.WriteHeader(tc.status)
			})
			mux.HandleFunc("GET /package", func(w http.ResponseWriter, _ *http.Request) {
				if tc.body == "" {
					w.WriteHeader(http.StatusUnauthorized)

					return
				}
				_, _ = io.WriteString(w, tc.body)
			})
			server := forgejoPackageServer(t, mux)
			publisher := packagePublisher{client: testAPI{server.Client()}, forge: labcontract.Forgejo}
			err := publisher.publishAndCheck(t.Context(), server.URL+"/package", digest, file)
			if !errors.Is(err, tc.want) {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
		})
	}
	t.Run("authenticated GitLab readback", func(t *testing.T) {
		mux := http.NewServeMux()
		mux.HandleFunc("PUT /package", func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusCreated)
		})
		mux.HandleFunc("GET /package", func(w http.ResponseWriter, _ *http.Request) {
			_, _ = io.WriteString(w, binary)
		})
		driver := localAPI(t, labcontract.GitLab, mux)
		publisher := packagePublisher{client: driver.client, forge: driver.endpoint.Forge}
		if err := publisher.publishAndCheck(t.Context(), driver.endpoint.APIBaseURL+"/package", digest, file); err != nil {
			t.Fatal(err)
		}
	})
}

func TestLayerPackageCoordinates(t *testing.T) {
	repo := Repo{Owner: "lab", ID: 42}
	for _, tc := range []struct {
		forge labcontract.Forge
		path  string
	}{
		{labcontract.Forgejo, "/api/packages/lab/generic/forge-ci/abc/forge-ci-linux-amd64"},
		{labcontract.GitLab, "/api/v4/projects/42/packages/generic/forge-ci/abc/forge-ci-linux-amd64"},
	} {
		ep := labcontract.Endpoint{Forge: tc.forge, WebBaseURL: "https://lab.invalid/", APIBaseURL: "https://lab.invalid/api/v4/"}
		if got, err := enginePackageURL(ep, repo, "abc", "amd64"); err != nil || got != "https://lab.invalid"+tc.path {
			t.Fatalf("package URL %s: %v", got, err)
		}
	}
}
