// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package container_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	appcontainer "github.com/diggsweden/forge-ci/internal/app/container"
	domaincontainer "github.com/diggsweden/forge-ci/internal/domain/container"
	"github.com/diggsweden/forge-ci/internal/domain/errs"
	"github.com/diggsweden/forge-ci/internal/testutil/fakeoutputsink"
)

type fakeBuildahSetupTool struct {
	commands           map[string]bool
	driverCalls        int
	failOverlayProbe   bool
	probeError         error
	probeCalls         []string
	probeContainerfile string
	probeDir           string
	// calls records RemoveImage/ProbeBuild in the order they arrive, so a
	// probe that could pass on a leftover image is visible.
	calls     []string
	probeEnvs [][]string
	infoJSON  func([]string) ([]byte, error)
	// host is what the job offers rootless Buildah; the zero value is root.
	host domaincontainer.RootlessHost
	// hostErr is a probe of the host that could not run.
	hostErr error
}

func (f *fakeBuildahSetupTool) RootlessHost(context.Context) (domaincontainer.RootlessHost, error) {
	return f.host, f.hostErr
}

func (f *fakeBuildahSetupTool) CommandExists(name string) bool {
	return f.commands[name]
}

func (f *fakeBuildahSetupTool) InfoDriver(_ context.Context, env []string) (string, error) {
	f.driverCalls++

	return storageDriverFromEnv(env)
}

func (f *fakeBuildahSetupTool) InfoJSON(_ context.Context, env []string) ([]byte, error) {
	if f.infoJSON == nil {
		return []byte(`{"store":{"GraphDriverName":"vfs"}}`), nil
	}

	return f.infoJSON(env)
}

func (f *fakeBuildahSetupTool) ProbeBuild(_ context.Context, env []string, probeDir, image string, _ io.Writer) error {
	driver, err := storageDriverFromEnv(env)
	if err != nil {
		return err
	}

	if body, readErr := os.ReadFile(filepath.Join(probeDir, "Containerfile")); readErr == nil {
		f.probeContainerfile = string(body)
	}

	f.probeDir = probeDir
	f.calls = append(f.calls, "build:"+image)
	f.probeEnvs = append(f.probeEnvs, env)

	f.probeCalls = append(f.probeCalls, driver)
	if f.probeError != nil {
		return f.probeError
	}

	if driver == "overlay" && f.failOverlayProbe {
		return errors.New("simulated overlay probe failure")
	}

	return nil
}

func (f *fakeBuildahSetupTool) RemoveImage(_ context.Context, env []string, image string, _ io.Writer) error {
	f.calls = append(f.calls, "remove:"+image)
	f.probeEnvs = append(f.probeEnvs, env)

	return nil
}

type fakePackageInstaller struct {
	packages []string
}

func (f *fakePackageInstaller) Install(_ context.Context, packages []string, _ io.Writer) error {
	f.packages = append([]string{}, packages...)

	return nil
}

type fakeSummarySink struct {
	body string
}

func (f *fakeSummarySink) Append(_ context.Context, markdown string) error {
	f.body += markdown

	return nil
}

// TestSetupBuildah_ChoosesTheDriverItsProbeAccepts covers driver selection in
// both directions: overlay is tried first and kept when a probe build works,
// and vfs is the fallback when it does not.
//
// Only the fallback was covered. A change that always ended up on vfs would
// have passed, and nothing would report it -- vfs is the slow path, so the
// symptom is builds quietly taking longer rather than failing.
func TestSetupBuildah_ChoosesTheDriverItsProbeAccepts(t *testing.T) {
	t.Parallel()

	for name, testCase := range map[string]struct {
		failOverlayProbe bool
		wantDriver       string
		wantProbes       []string
	}{
		"overlay works":       {failOverlayProbe: false, wantDriver: "overlay", wantProbes: []string{"overlay"}},
		"overlay probe fails": {failOverlayProbe: true, wantDriver: "vfs", wantProbes: []string{"overlay", "vfs"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			scratch := t.TempDir()
			tool := &fakeBuildahSetupTool{
				commands: map[string]bool{
					"buildah":        true,
					"fuse-overlayfs": true,
				},
				failOverlayProbe: testCase.failOverlayProbe,
			}
			sink := fakeoutputsink.New(t)
			summary := &fakeSummarySink{}
			envFile := filepath.Join(scratch, "env")

			got, err := appcontainer.SetupBuildah(context.Background(), tool, nil, sink, summary, io.Discard, appcontainer.SetupBuildahInput{
				InstallPackages: false,
				ProbeBuild:      true,
				WriteSummary:    true,
				StorageConf:     filepath.Join(scratch, "storage.conf"),
				RunnerTemp:      scratch,
				EnvFile:         envFile,
			})
			if err != nil {
				t.Fatal(err)
			}

			if got.Driver != testCase.wantDriver {
				t.Errorf("driver = %q, want %q", got.Driver, testCase.wantDriver)
			}

			// Overlay is always tried first; vfs only appears after it fails.
			if !slices.Equal(tool.probeCalls, testCase.wantProbes) {
				t.Errorf("probe calls = %v, want %v", tool.probeCalls, testCase.wantProbes)
			}

			// The driver buildah will actually use comes from this file, not
			// from the returned value.
			if body := readText(t, got.StorageConf); !strings.Contains(body, `driver = "`+testCase.wantDriver+`"`) {
				t.Errorf("storage conf does not select %s:\n%s", testCase.wantDriver, body)
			}

			env := readText(t, envFile)
			require.NotContains(t, env, "XDG_RUNTIME_DIR")
			require.NotContains(t, readText(t, got.StorageConf), "rootless_storage_path")

			if got.Driver == "overlay" {
				require.Contains(t, readText(t, got.StorageConf), `runroot = "`+got.StorageRoot+`/run"`)
			}

			for _, want := range []string{
				"CONTAINERS_STORAGE_CONF=" + got.StorageConf,
				"TMPDIR=" + got.TmpDir,
			} {
				if !strings.Contains(env, want) {
					t.Errorf("env file missing %q:\n%s", want, env)
				}
			}

			for key, want := range map[string]string{
				"driver":       testCase.wantDriver,
				"storage-conf": got.StorageConf,
				"storage-root": got.StorageRoot,
			} {
				if sink.Single(key) != want {
					t.Errorf("output %s = %q, want %q", key, sink.Single(key), want)
				}
			}

			if !strings.Contains(summary.body, "* Driver: `"+testCase.wantDriver+"`") {
				t.Errorf("summary does not report the driver:\n%s", summary.body)
			}
		})
	}
}

func TestSetupBuildah_LayeredStorageRequiresProbeBeforeSetup(t *testing.T) {
	t.Parallel()

	_, err := appcontainer.SetupBuildah(t.Context(), nil, nil, nil, nil, io.Discard, appcontainer.SetupBuildahInput{
		RequireLayeredStorage: true,
	})
	require.ErrorIs(t, err, errs.ErrUsage)
	require.ErrorContains(t, err, "--probe-build")
}

func TestSetupBuildah_LayeredStorageRetriesWithFreshOverlay(t *testing.T) {
	t.Parallel()

	scratch := t.TempDir()
	conf := filepath.Join(scratch, "storage.conf")
	storage := filepath.Join(scratch, "containers-storage")
	runtimeDir := filepath.Join(storage, "run")
	marker := filepath.Join(runtimeDir, "fuse-state")
	envFile := filepath.Join(scratch, "env")
	wantEnv := []string{"CONTAINERS_STORAGE_CONF=" + conf, "TMPDIR=" + filepath.Join(scratch, "container-tmp"), "XDG_RUNTIME_DIR=" + runtimeDir}
	tool := &fakeBuildahSetupTool{commands: map[string]bool{"buildah": true, "fuse-overlayfs": true}}
	inspections := 0
	tool.infoJSON = func(env []string) ([]byte, error) {
		inspections++

		require.Equal(t, wantEnv, env)

		info, err := os.Lstat(runtimeDir)
		require.NoError(t, err)
		require.True(t, info.IsDir())
		require.Equal(t, os.FileMode(0o700), info.Mode().Perm())
		body := readText(t, conf)
		require.True(t, strings.HasPrefix(body, fmt.Sprintf("[storage]\ndriver = \"overlay\"\nrunroot = %q\ngraphroot = %q\nrootless_storage_path = %q\n",
			filepath.Join(runtimeDir, "containers"), filepath.Join(storage, "graph"), filepath.Join(storage, "graph"))))
		require.NoFileExists(t, marker)

		if len(tool.probeCalls) == 0 {
			require.Contains(t, body, `mount_program = "/usr/bin/fuse-overlayfs"`)
			require.NoError(t, os.WriteFile(marker, nil, 0o600))

			tool.probeError = errors.New("/dev/fuse unavailable")
		} else {
			require.NotContains(t, body, "mount_program")

			tool.probeError = nil
		}

		return []byte(fmt.Sprintf(`{"store":{"GraphDriverName":"overlay","GraphRoot":"%s/graph","RunRoot":"%s/run/containers"}}`, storage, storage)), nil
	}

	var log strings.Builder

	got, err := appcontainer.SetupBuildah(t.Context(), tool, nil, nil, nil, &log, appcontainer.SetupBuildahInput{
		RunnerTemp: scratch, StorageConf: conf, ProbeBuild: true, RequireLayeredStorage: true, EnvFile: envFile,
	})
	require.NoError(t, err)
	require.Equal(t, "overlay", got.Driver)
	require.Equal(t, []string{"overlay", "overlay"}, tool.probeCalls)
	require.Equal(t, [][]string{wantEnv, wantEnv, wantEnv, wantEnv}, tool.probeEnvs)
	require.Equal(t, strings.Join(wantEnv, "\n")+"\n", readText(t, envFile))
	require.Zero(t, tool.driverCalls)
	require.Equal(t, 2, inspections)
	require.Equal(t, 2, strings.Count(log.String(), "Buildah overlay graph and run roots verified\n"))
	require.Contains(t, log.String(), "/dev/fuse unavailable")
	require.NotContains(t, log.String(), "falling back to vfs")
}

func TestSetupBuildah_LayeredStorageRejectsUnprovenOverlay(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		fuse      bool
		driver    string
		probes    []string
		wantError string
	}{
		"both probes fail":                   {true, "overlay", []string{"overlay", "overlay"}, "simulated overlay probe failure"},
		"missing helper and driver mismatch": {false, "vfs", nil, "buildah selected vfs"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			scratch := t.TempDir()
			conf := filepath.Join(scratch, "storage.conf")
			env := filepath.Join(scratch, "env")
			tool := &fakeBuildahSetupTool{
				commands:         map[string]bool{"buildah": true, "fuse-overlayfs": tc.fuse},
				failOverlayProbe: true,
				infoJSON: func([]string) ([]byte, error) {
					require.Contains(t, readText(t, conf), `driver = "overlay"`)

					return []byte(fmt.Sprintf(`{"store":{"GraphDriverName":%q,"GraphRoot":"%s/containers-storage/graph","RunRoot":"%s/containers-storage/run/containers"}}`, tc.driver, scratch, scratch)), nil
				},
			}
			sink := fakeoutputsink.New(t)
			got, err := appcontainer.SetupBuildah(t.Context(), tool, nil, sink, nil, io.Discard, appcontainer.SetupBuildahInput{
				RunnerTemp: scratch, StorageConf: conf, EnvFile: env, ProbeBuild: true, RequireLayeredStorage: true,
			})
			require.ErrorContains(t, err, "refusing vfs fallback")
			require.ErrorContains(t, err, tc.wantError)
			require.Nil(t, got)
			require.Equal(t, tc.probes, tool.probeCalls)
			require.Empty(t, sink.Keys())
			require.NoFileExists(t, env)
		})
	}
}

func TestSetupBuildah_LayeredStorageRefusesUnverifiedRootsBeforeProbe(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct{ name, response, want string }{
		{"wrong_graph", `{"store":{"GraphDriverName":"overlay","GraphRoot":"/other","RunRoot":"ROOT/run/containers"}}`, "graph root"},
		{"old_run", `{"store":{"GraphDriverName":"overlay","GraphRoot":"ROOT/graph","RunRoot":"ROOT/run"}}`, "run root"},
		{"wrong_run", `{"store":{"GraphDriverName":"overlay","GraphRoot":"ROOT/graph","RunRoot":"/other"}}`, "run root"},
		{"missing_graph", `{"store":{"GraphDriverName":"overlay","RunRoot":"ROOT/run/containers"}}`, "graph root"},
		{"missing_run", `{"store":{"GraphDriverName":"overlay","GraphRoot":"ROOT/graph"}}`, "run root"},
		{"missing_store", `{"store":null}`, "invalid buildah info"},
		{"malformed", `{"store":`, "invalid buildah info"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			scratch := t.TempDir()
			envFile := filepath.Join(scratch, "env")
			tool := &fakeBuildahSetupTool{
				commands: map[string]bool{"buildah": true, "fuse-overlayfs": true},
				infoJSON: func([]string) ([]byte, error) {
					return []byte(strings.ReplaceAll(tc.response, "ROOT", filepath.Join(scratch, "containers-storage"))), nil
				},
			}
			sink := fakeoutputsink.New(t)

			var log strings.Builder

			got, err := appcontainer.SetupBuildah(t.Context(), tool, nil, sink, nil, &log, appcontainer.SetupBuildahInput{
				RunnerTemp: scratch, StorageConf: filepath.Join(scratch, "storage.conf"), EnvFile: envFile, ProbeBuild: true, RequireLayeredStorage: true,
			})
			require.ErrorIs(t, err, errs.ErrValidation)
			require.ErrorContains(t, err, tc.want)
			require.Nil(t, got)
			require.Empty(t, tool.calls)
			require.Empty(t, sink.Keys())
			require.NoFileExists(t, envFile)
			require.NotContains(t, log.String(), "roots verified")
		})
	}
}

func TestSetupBuildah_InstallsOnlyMissingPackages(t *testing.T) {
	t.Parallel()

	scratch := t.TempDir()
	tool := &fakeBuildahSetupTool{commands: map[string]bool{
		"apt-get": true,
		"buildah": true,
		"curl":    true,
	}}
	installer := &fakePackageInstaller{}

	_, err := appcontainer.SetupBuildah(context.Background(), tool, installer, fakeoutputsink.New(t), nil, io.Discard, appcontainer.SetupBuildahInput{
		ExtraPackages:   "curl gettext custom buildah",
		InstallPackages: true,
		ProbeBuild:      false,
		StorageConf:     filepath.Join(scratch, "storage.conf"),
		RunnerTemp:      scratch,
	})
	if err != nil {
		t.Fatal(err)
	}

	want := []string{"fuse-overlayfs", "netavark", "aardvark-dns", "gettext", "custom"}
	if !slices.Equal(installer.packages, want) {
		t.Fatalf("installed packages = %v, want %v", installer.packages, want)
	}
}

func TestSetupBuildah_NetworkingPackages(t *testing.T) {
	t.Parallel()

	for _, installed := range []bool{false, true} {
		name := "helpers missing"
		if installed {
			name = "helpers installed"
		}

		t.Run(name, func(t *testing.T) {
			t.Parallel()

			tool := &fakeBuildahSetupTool{commands: map[string]bool{
				"apt-get": true, "buildah": true, "fuse-overlayfs": true,
				"netavark": installed, "aardvark-dns": installed,
			}}
			installer := &fakePackageInstaller{}

			_, err := appcontainer.SetupBuildah(t.Context(), tool, installer, nil, nil, io.Discard,
				appcontainer.SetupBuildahInput{RunnerTemp: t.TempDir(), InstallPackages: true, ExtraPackages: "netavark aardvark-dns"})
			if err != nil {
				t.Fatal(err)
			}

			var want []string
			if !installed {
				want = []string{"netavark", "aardvark-dns"}
			}

			if !slices.Equal(installer.packages, want) {
				t.Fatalf("installed %v, want %v", installer.packages, want)
			}
		})
	}
}

func TestSetupBuildah_InstallDisabledPreservesMissingHelperProbeError(t *testing.T) {
	t.Parallel()

	probeErr := errors.New("could not find netavark in /usr/lib/podman or /usr/libexec/podman")
	tool := &fakeBuildahSetupTool{
		commands:   map[string]bool{"buildah": true, "fuse-overlayfs": true},
		probeError: probeErr,
	}
	installer := &fakePackageInstaller{}

	_, err := appcontainer.SetupBuildah(t.Context(), tool, installer, nil, nil, io.Discard,
		appcontainer.SetupBuildahInput{RunnerTemp: t.TempDir(), ProbeBuild: true})
	if !errors.Is(err, probeErr) {
		t.Fatalf("error = %v, want original missing-helper diagnostic", err)
	}

	if len(installer.packages) != 0 {
		t.Fatalf("installation disabled but installed %v", installer.packages)
	}

	if !slices.Equal(tool.probeCalls, []string{"overlay", "vfs"}) {
		t.Fatalf("probes = %v, want overlay and vfs", tool.probeCalls)
	}
}

// A Forgejo job container reports RUNNER_TEMP as /tmp, a directory other jobs
// and users may share. Without explicit paths the setup makes its own private
// directory under runner-temp, so the storage it resets is only ever its own,
// and two setups under one parent never meet.
func TestSetupBuildah_DefaultsIntoAPrivateDirectoryUnderRunnerTemp(t *testing.T) {
	t.Parallel()

	parent := t.TempDir()
	if err := os.WriteFile(filepath.Join(parent, "neighbour"), []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Forgejo keeps the env file with its other command files, outside any
	// temp directory.
	envFile := filepath.Join(t.TempDir(), "workflow", "envs.txt")

	setup := func() *appcontainer.SetupBuildahResult {
		t.Helper()

		got, err := appcontainer.SetupBuildah(context.Background(),
			&fakeBuildahSetupTool{commands: map[string]bool{"buildah": true}}, nil, fakeoutputsink.New(t), nil, io.Discard,
			appcontainer.SetupBuildahInput{RunnerTemp: parent, EnvFile: envFile})
		if err != nil {
			t.Fatal(err)
		}

		return got
	}

	first, second := setup(), setup()

	private := filepath.Dir(first.StorageRoot)
	if filepath.Dir(private) != parent || !strings.HasPrefix(filepath.Base(private), "forge-ci-buildah-") {
		t.Fatalf("storage root %s is not in a private directory under %s", first.StorageRoot, parent)
	}

	if filepath.Dir(second.StorageRoot) == private {
		t.Fatal("two setups under one runner-temp shared a directory")
	}

	for _, path := range []string{first.StorageConf, first.TmpDir} {
		if filepath.Dir(path) != private {
			t.Errorf("%s is outside the private directory %s", path, private)
		}
	}

	info, err := os.Stat(private)
	if err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("private directory = %v, %v; want mode 0700", info, err)
	}

	if readText(t, filepath.Join(parent, "neighbour")) != "keep" {
		t.Fatal("setup changed a file it does not own under runner-temp")
	}

	if env := readText(t, envFile); !strings.Contains(env, "CONTAINERS_STORAGE_CONF="+second.StorageConf) {
		t.Fatalf("env file does not name the storage config:\n%s", env)
	}
}

func TestSetupBuildah_RejectsUnsafeInputs(t *testing.T) {
	t.Parallel()

	tool := &fakeBuildahSetupTool{commands: map[string]bool{"buildah": true}}

	for name, testCase := range map[string]struct {
		in       appcontainer.SetupBuildahInput
		wantText string
	}{
		// A package name reaches an apt argv, and a shared storage config
		// would be rewritten out from under whatever else is using it.
		"a package name that is not a package name": {
			in:       appcontainer.SetupBuildahInput{ExtraPackages: "evil;rm", InstallPackages: false},
			wantText: "unsafe apt package name",
		},
		"a storage config shared with the system": {
			in:       appcontainer.SetupBuildahInput{InstallPackages: false, StorageConf: "/tmp/containers-storage.conf", RunnerTemp: t.TempDir()},
			wantText: "buildah paths must be below runner-temp",
		},
		// An explicit path is reset in place; under shared temp that could be
		// someone else's directory.
		"an explicit storage config under shared system temp": {
			in:       appcontainer.SetupBuildahInput{InstallPackages: false, StorageConf: "/tmp/containers-storage.conf", RunnerTemp: "/tmp"},
			wantText: "explicit buildah paths need a job-specific runner-temp",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, err := appcontainer.SetupBuildah(context.Background(), tool, nil, nil, nil, io.Discard, testCase.in)
			if !errors.Is(err, errs.ErrUsage) || !strings.Contains(err.Error(), testCase.wantText) {
				t.Fatalf("err = %v, want ErrUsage containing %q", err, testCase.wantText)
			}
		})
	}
}

func storageDriverFromEnv(env []string) (string, error) {
	storageConf := ""

	for _, item := range env {
		if value, ok := strings.CutPrefix(item, "CONTAINERS_STORAGE_CONF="); ok {
			storageConf = value
		}
	}

	if storageConf == "" {
		return "", errors.New("missing CONTAINERS_STORAGE_CONF")
	}

	body, err := os.ReadFile(storageConf)
	if err != nil {
		return "", err
	}

	if strings.Contains(string(body), `driver = "overlay"`) {
		return "overlay", nil
	}

	return "vfs", nil
}

func readText(t *testing.T, path string) string {
	t.Helper()

	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	return string(body)
}

// TestSetupBuildah_ProbeWritesIntoADirectoryItsBaseOwns pins the one property
// that makes the probe worth running.
//
// It used to build "FROM scratch, COPY into /", which is the single build that
// cannot fail the way real builds fail: a scratch image owns nothing, so no
// directory is created inside an existing layer and nothing is copied up. On a
// nested runner whose container storage sits on its own overlay filesystem the
// probe passed and every real build failed, and the report arrived an hour into
// a release as "mkdir /usr/local: operation not permitted" -- naming neither
// the driver nor the nesting.
//
// So this asserts the shape rather than the bytes: a second stage built on the
// first, writing into a directory that first stage already owns. Both stages
// stay offline, which is why the base is a stage and not a pulled image.
func TestSetupBuildah_ProbeWritesIntoADirectoryItsBaseOwns(t *testing.T) {
	t.Parallel()

	tool := &fakeBuildahSetupTool{commands: map[string]bool{
		"buildah": true, "fuse-overlayfs": true, "apt-get": true,
	}}
	runnerTemp := t.TempDir()

	if _, err := appcontainer.SetupBuildah(
		context.Background(), tool, &fakePackageInstaller{}, nil, nil, io.Discard,
		appcontainer.SetupBuildahInput{ProbeBuild: true, RunnerTemp: runnerTemp, EnvFile: filepath.Join(runnerTemp, "env")},
	); err != nil {
		t.Fatalf("SetupBuildah: %v", err)
	}

	body := tool.probeContainerfile
	if body == "" {
		t.Fatal("the probe wrote no Containerfile")
	}

	if strings.Count(body, "FROM ") < 2 {
		t.Fatalf("the probe builds a single stage, so nothing it copies lands in a layer it does not own:\n%s", body)
	}

	if !strings.Contains(body, "FROM scratch AS owner") || !strings.Contains(body, "FROM owner") {
		t.Fatalf("the probe's second stage is not built on its first, so no copy-up is exercised:\n%s", body)
	}

	if strings.Count(body, "COPY probe.txt /owned/") != 2 {
		t.Fatalf("the probe does not write twice into the directory its base owns:\n%s", body)
	}
}

// TestSetupBuildah_ProbeCopiesFilesThatExist checks the probe build could
// actually run. Its sibling above pins the Containerfile's shape, which is
// the closest a unit test gets to "this build exercises copy-up" -- but a
// Containerfile naming a COPY source that was never written fails every
// real probe while satisfying any assertion made about its text.
//
// So this reads the sources out of the Containerfile the product wrote and
// requires each to be a real file in the probe directory. It survives
// renaming probe.txt or adding a stage; it fails if the two halves of
// runBuildahProbe stop agreeing.
func TestSetupBuildah_ProbeCopiesFilesThatExist(t *testing.T) {
	t.Parallel()

	tool := &fakeBuildahSetupTool{commands: map[string]bool{
		"buildah": true, "fuse-overlayfs": true, "apt-get": true,
	}}
	runnerTemp := t.TempDir()

	if _, err := appcontainer.SetupBuildah(
		context.Background(), tool, &fakePackageInstaller{}, nil, nil, io.Discard,
		appcontainer.SetupBuildahInput{ProbeBuild: true, RunnerTemp: runnerTemp, EnvFile: filepath.Join(runnerTemp, "env")},
	); err != nil {
		t.Fatalf("SetupBuildah: %v", err)
	}

	sources := copySources(t, tool.probeContainerfile)
	if len(sources) == 0 {
		t.Fatalf("the probe Containerfile copies nothing:\n%s", tool.probeContainerfile)
	}

	for _, source := range sources {
		if info, err := os.Stat(filepath.Join(tool.probeDir, source)); err != nil || !info.Mode().IsRegular() {
			t.Errorf("COPY %s names a file the probe never wrote into %s: %v", source, tool.probeDir, err)
		}
	}
}

// copySources returns the source operand of every COPY instruction.
func copySources(t *testing.T, containerfile string) []string {
	t.Helper()

	var sources []string

	for line := range strings.SplitSeq(containerfile, "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 3 && strings.EqualFold(fields[0], "COPY") {
			sources = append(sources, fields[1])
		}
	}

	return sources
}

// TestSetupBuildah_ProbeRemovesAStaleImageBeforeBuilding covers the reason
// the probe deletes before it builds: the probe image name is fixed, so on
// a self-hosted runner an image left by an earlier run is already there.
// Building over it without removing it first would let a probe "succeed"
// against storage that cannot in fact build anything.
func TestSetupBuildah_ProbeRemovesAStaleImageBeforeBuilding(t *testing.T) {
	t.Parallel()

	tool := &fakeBuildahSetupTool{commands: map[string]bool{
		"buildah": true, "fuse-overlayfs": true, "apt-get": true,
	}}
	runnerTemp := t.TempDir()

	if _, err := appcontainer.SetupBuildah(
		context.Background(), tool, &fakePackageInstaller{}, nil, nil, io.Discard,
		appcontainer.SetupBuildahInput{ProbeBuild: true, RunnerTemp: runnerTemp, EnvFile: filepath.Join(runnerTemp, "env")},
	); err != nil {
		t.Fatalf("SetupBuildah: %v", err)
	}

	// The removal has to name the image the build then produces, or it
	// deletes something else and the stale one survives.
	if len(tool.calls) != 2 {
		t.Fatalf("calls = %v, want one removal followed by one build", tool.calls)
	}

	removed, isRemoval := strings.CutPrefix(tool.calls[0], "remove:")
	built, isBuild := strings.CutPrefix(tool.calls[1], "build:")

	if !isRemoval || !isBuild {
		t.Fatalf("calls = %v, want the stale image removed before the build", tool.calls)
	}

	if removed == "" || removed != built {
		t.Errorf("removed %q but built %q; the removal must target the probe image", removed, built)
	}
}
