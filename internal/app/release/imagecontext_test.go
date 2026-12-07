// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package release_test

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	apprelease "github.com/diggsweden/forge-ci/internal/app/release"
	"github.com/diggsweden/forge-ci/internal/domain/errs"
)

// goReleaserDist writes a dist directory with the given artifacts.json and a
// file at each named path, and returns the dist directory.
func goReleaserDist(t *testing.T, index string, files ...string) string {
	t.Helper()

	root := t.TempDir()
	t.Chdir(root)

	for _, file := range files {
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(file, []byte(file), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	if err := os.MkdirAll("dist", 0o755); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Join("dist", "artifacts.json"), []byte(index), 0o600); err != nil {
		t.Fatal(err)
	}

	return "dist"
}

const pieIndex = `[
 {"name":"app","path":"dist/app-pie_linux_amd64_v1/app","goos":"linux","goarch":"amd64","type":"Binary","extra":{"ID":"app-pie","Binary":"app"}},
 {"name":"app","path":"dist/app-pie_linux_arm64_v8.0/app","goos":"linux","goarch":"arm64","type":"Binary","extra":{"ID":"app-pie","Binary":"app"}},
 {"name":"app","path":"dist/app-static_linux_amd64_v1/app","goos":"linux","goarch":"amd64","type":"Binary","extra":{"ID":"app-static","Binary":"app"}},
 {"name":"app.exe","path":"dist/app-pie_windows_amd64_v1/app.exe","goos":"windows","goarch":"amd64","type":"Binary","extra":{"ID":"app-pie","Binary":"app"}},
 {"name":"app_1.0.0_linux_amd64.tar.gz","path":"dist/app_1.0.0_linux_amd64.tar.gz","goos":"linux","goarch":"amd64","type":"Archive","extra":{"ID":"app-pie"}}
]`

func TestStageGoReleaserImageContext_StagesEachLinuxBinaryOfTheBuild(t *testing.T) {
	dist := goReleaserDist(t, pieIndex, "dist/app-pie_linux_amd64_v1/app", "dist/app-pie_linux_arm64_v8.0/app", "dist/app-static_linux_amd64_v1/app")

	staged, err := apprelease.StageGoReleaserImageContext(apprelease.GoReleaserImageContextInput{DistDir: dist, Build: "app-pie", OutputDir: "context"})
	if err != nil {
		t.Fatal(err)
	}

	want := []string{"dist/linux-amd64/app-linux-amd64", "dist/linux-arm64/app-linux-arm64"}
	if !slices.Equal(staged, want) {
		t.Fatalf("staged %q, want %q", staged, want)
	}

	body, err := os.ReadFile(filepath.Join("context", "dist", "linux-arm64", "app-linux-arm64"))
	if err != nil || string(body) != "dist/app-pie_linux_arm64_v8.0/app" {
		t.Fatalf("the arm64 binary is %q (%v), want the pie build's", body, err)
	}
}

func TestStageGoReleaserImageContext_Refuses(t *testing.T) {
	for _, test := range []struct {
		name, index, build string
		files              []string
	}{
		{"unknown build", pieIndex, "other", nil},
		{"two binaries of one architecture", `[
 {"name":"app","path":"dist/a/app","goos":"linux","goarch":"amd64","type":"Binary","extra":{"ID":"app"}},
 {"name":"app","path":"dist/b/app","goos":"linux","goarch":"amd64","type":"Binary","extra":{"ID":"app"}}]`, "app", []string{"dist/a/app", "dist/b/app"}},
		{"binary outside dist", `[{"name":"app","path":"elsewhere/app","goos":"linux","goarch":"amd64","type":"Binary","extra":{"ID":"app"}}]`, "app", []string{"elsewhere/app"}},
		{"name with a path", `[{"name":"../app","path":"dist/a/app","goos":"linux","goarch":"amd64","type":"Binary","extra":{"ID":"app"}}]`, "app", []string{"dist/a/app"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			dist := goReleaserDist(t, test.index, test.files...)

			_, err := apprelease.StageGoReleaserImageContext(apprelease.GoReleaserImageContextInput{DistDir: dist, Build: test.build, OutputDir: "context"})
			if !errors.Is(err, errs.ErrInvalidConfig) {
				t.Fatalf("got %v, want a refused configuration", err)
			}
		})
	}
}

func TestStageGoReleaserImageContext_RefusesAFilledOutput(t *testing.T) {
	dist := goReleaserDist(t, pieIndex, "dist/app-pie_linux_amd64_v1/app", "dist/app-pie_linux_arm64_v8.0/app", "context/stale")

	_, err := apprelease.StageGoReleaserImageContext(apprelease.GoReleaserImageContextInput{DistDir: dist, Build: "app-pie", OutputDir: "context"})
	if !errors.Is(err, errs.ErrUsage) {
		t.Fatalf("got %v, want a refused output directory", err)
	}
}
