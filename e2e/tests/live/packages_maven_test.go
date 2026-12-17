// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

//go:build live

package live_test

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/diggsweden/forge-ci/e2e/internal/live"
)

// TestPackages_PublishAndConsumeRoundTrip proves a released Maven library is
// published to the forge's real package registry and resolvable by a fresh
// consumer build on the same forge.
func TestPackages_PublishAndConsumeRoundTrip(t *testing.T) {
	runRelease(t, releaseCase{label: "pkg-maven-pub", fixture: "maven-lib", kind: "maven", forge: "forgejo", verify: consumeMaven})
}

// The pinned image provides Java and Maven. Keep the example's build action
// and give only its post-release package step the owner-scoped publisher.
func disposableMavenWorkflow(t *testing.T, body, image string) string {
	t.Helper()
	const build = "    name: \"Build: release files\"\n"
	const publish = "          token: ${{ secrets.RELEASE_REGISTRY_TOKEN }}"
	before, setup, ok := strings.Cut(body, "      - name: Set up toolchain\n")
	_, after, found := strings.Cut(setup, "      - name: Build\n")
	if !ok || !found || strings.Count(before, build) != 1 || strings.Count(after, publish) != 1 {
		t.Fatal("unexpected Maven build or package publication boundary")
	}
	before = strings.Replace(before, build, build+"    container:\n      image: "+image+"\n", 1)
	after = strings.Replace(after, publish, "          token: ${{ secrets.MAVEN_PACKAGE_TOKEN }}", 1)

	return before + "      - name: Build\n" + after
}

func prepareMaven(ctx context.Context, t *testing.T, d *live.ForgejoDriver, repo live.Repo, files map[string]string) {
	t.Helper()
	files["pom.xml"] = mavenLibraryPOM(ctx, t, repo)
	pkg := d.MavenPackage(repo)
	if found, err := pkg.Present(ctx); err != nil || found {
		t.Fatalf("expected unused Maven coordinate: found=%v err=%v", found, err)
	}
	cleanupPackage(t, repo, pkg)
}

func mavenLibraryPOM(ctx context.Context, t *testing.T, repo live.Repo) string {
	t.Helper()
	pom := string(readFixtureBytes(t, live.FixturePath(ctx, t, "maven-lib/pom.xml")))
	const group = "<groupId>se.digg.e2e</groupId>"
	if strings.Count(pom, group) != 1 {
		t.Fatal("missing unique fixture group")
	}

	return strings.Replace(pom, group, "<groupId>"+live.MavenGroup(repo)+"</groupId>", 1)
}

func consumeMaven(ctx context.Context, t *testing.T, d live.ForgeDriver, run live.RunResult, signed string) {
	t.Helper()
	for asset, data := range resolveMavenLibrary(t, ctx, d, run.Repo, "0.1.0", "0.1.0") {
		checkReleaseCopy(t, signed, asset, data)
	}
}

func resolveMavenLibrary(t *testing.T, ctx context.Context, d live.ForgeDriver, repo live.Repo, version, remoteVersion string) map[string][]byte {
	t.Helper()
	endpoint := endpointOf(t, d)
	dir := t.TempDir()
	registry := fmt.Sprintf("%s/api/packages/%s/maven", strings.TrimRight(endpoint.WebBaseURL, "/"), repo.Owner)
	if d.Name() == "gitlab" {
		registry = fmt.Sprintf("%s/projects/%d/packages/maven", strings.TrimRight(endpoint.APIBaseURL, "/"), repo.ID)
	}
	coordinate := `<groupId>` + live.MavenGroup(repo) + `</groupId><artifactId>e2e-maven-lib</artifactId><version>` + version + `</version>`
	pom := `<project><modelVersion>4.0.0</modelVersion><groupId>example</groupId><artifactId>consumer</artifactId><version>1</version>
<repositories><repository><id>scratch</id><url>` + registry + `</url></repository></repositories>
<dependencies>
  <dependency>` + coordinate + `</dependency>
  <dependency>` + coordinate + `<classifier>sources</classifier></dependency>
  <dependency>` + coordinate + `<classifier>javadoc</classifier></dependency>
</dependencies></project>`
	if err := os.WriteFile(filepath.Join(dir, "pom.xml"), []byte(pom), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "settings.xml"), []byte("<settings/>"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Use the engine's job-local JVM trust bridge, just as a runner would.
	cmd := exec.CommandContext(ctx, buildLabCLIContext(ctx, t), "build", "maven", "exec", "--", "-B", "-s", "settings.xml", "-gs", "settings.xml",
		"-Dmaven.repo.local="+filepath.Join(dir, "cache"), "org.apache.maven.plugins:maven-dependency-plugin:3.8.1:copy-dependencies", "-DoutputDirectory="+dir)
	cmd.Dir = dir
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + dir, "JAVA_HOME=" + os.Getenv("JAVA_HOME"),
		"TMPDIR=" + dir, "SSL_CERT_FILE=" + suite.session.CAFile()}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("fresh Maven resolution from scratch registry failed: %v", err)
	}
	origin := registry + "/" + strings.ReplaceAll(live.MavenGroup(repo), ".", "/") + "/e2e-maven-lib/" + version + "/"
	resolved := map[string][]byte{}
	for _, suffix := range []string{".jar", "-sources.jar", "-javadoc.jar"} {
		asset := "e2e-maven-lib-" + version + suffix
		if !strings.Contains(string(out), "Downloaded from scratch: "+origin+"e2e-maven-lib-"+remoteVersion+suffix+" ") {
			t.Fatalf("no completed scratch registry download for %s", asset)
		}
		resolved[asset] = readFixtureBytes(t, filepath.Join(dir, asset))
	}
	source := `class Check {public static void main(String[] args) {System.out.print(se.digg.e2e.Greeting.message());}}`
	if err = os.WriteFile(filepath.Join(dir, "Check.java"), []byte(source), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd = exec.CommandContext(ctx, "java", "--class-path", "e2e-maven-lib-"+version+".jar", "Check.java")
	cmd.Dir = dir
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + dir}
	if out, err = cmd.Output(); err != nil || string(out) != "hello from forge-ci-e2e maven" {
		t.Fatalf("Maven consumer failed: %v", err)
	}

	return resolved
}
