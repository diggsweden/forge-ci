// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

//go:build live

package live_test

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"io/fs"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/diggsweden/forge-ci/e2e/internal/live"
)

func TestInRunner_NativeMavenPublications(t *testing.T) {
	session, drivers := openLabDrivers(t)
	for _, driver := range drivers {
		for _, mode := range []string{"release", "snapshot"} {
			t.Run(liveCase(t, string(endpointOf(t, driver).Name)+"-"+mode), func(t *testing.T) {
				layer := publishedLayerFor(t, session, driver)
				version := "0.1.0"
				if mode == "snapshot" {
					version = reactorVersion
				}
				build, publish := nativeMavenCommands(driver.Name(), version)
				path, workflow := mavenWorkflow(t, layer, driver.Name(), pinnedImage(t, "MAVEN_IMAGE"), build, publish)
				files := map[string]string{path: workflow}
				p := live.ExportedMaven{Artifact: "e2e-maven-lib", Version: version}
				run := live.RunScenario(workContext(t), t, driver, live.Scenario{
					Label: "native-maven-" + mode, FixtureDir: fixturePath(t, "maven-lib"),
					BeforePush: func(ctx context.Context, t *testing.T, d live.ForgeDriver, repo *live.Repo) {
						t.Helper()
						p.Repo, p.Group = *repo, live.MavenGroup(*repo)
						files["pom.xml"] = strings.Replace(mavenLibraryPOM(ctx, t, *repo), reactorVersion, version, 1)
						if found, err := p.Present(ctx, d); err != nil || found {
							t.Fatalf("expected unused Maven coordinate: found=%t err=%v", found, err)
						}
						if fj, ok := d.(*live.ForgejoDriver); ok {
							cleanupPackage(t, *repo, p.OwnerVersion(fj))
							provisionPackage(ctx, t, fj, *repo, "maven-package")
						}
					},
					Trigger: live.Trigger{Kind: live.TriggerPush, Workflow: "export.yml", BaseBranch: "main", Overlays: files},
				})
				checkNativeMaven(t, driver, run, layer.RunnerTags, p, files["pom.xml"])
			})
		}
	}
}

func nativeMavenCommands(forge, version string) (string, string) {
	build := `set -euo pipefail
home=$(mktemp -d)
trap 'rm -rf "$home"' EXIT
export HOME="$home" MAVEN_OPTS="-Duser.home=$home"
"$ENGINE" build maven exec -- -B --no-transfer-progress clean package -Pcentral-release
stem=target/e2e-maven-lib-` + version + `
sha256sum pom.xml "$stem.jar" "$stem-sources.jar" "$stem-javadoc.jar"
`
	deploy := `"$ENGINE" publish forge-packages deploy --project-type maven --from-build --working-dir . --version ` + version
	if version == reactorVersion {
		deploy += " --snapshot"
	}
	publish := "set -euo pipefail\n" + deploy + "\n"
	// Only Forgejo rejects a duplicate release by default. Change the POM
	// so that accepting the retry would invalidate the first build's digest.
	if forge == "forgejo" && version != reactorVersion {
		publish += `echo '<!-- second publication -->' >> pom.xml
if ` + deploy + ` > retry.log 2>&1; then
  echo 'duplicate release accepted' >&2
  exit 1
fi
grep -qF 'maven registry upload returned HTTP 409' retry.log
`
	}

	return build, publish
}

func checkNativeMaven(t *testing.T, d live.ForgeDriver, run live.RunResult, tags []string, p live.ExportedMaven, pom string) {
	t.Helper()
	ctx := workContext(t)
	if found, err := p.Present(ctx, d); err != nil || !found {
		t.Fatalf("missing Maven publication: %v", err)
	}
	remote := p.Version
	if p.Version == reactorVersion {
		meta, err := p.Read(ctx, d, "maven-metadata.xml")
		if err != nil {
			t.Fatal(err)
		}
		paths, err := firstSnapshotPaths(meta, p.Artifact, map[string]string{
			".pom": "pom", ".jar": "main", "-sources.jar": "sources", "-javadoc.jar": "javadoc",
		})
		if err != nil {
			t.Fatal(err)
		}
		remote = strings.TrimSuffix(strings.TrimPrefix(paths["pom"], p.Artifact+"-"), ".pom")
	}
	resolved := resolveMavenLibrary(t, ctx, d, run.Repo, p.Version, remote)
	reader, ok := d.(interface {
		SingleJobLog(ctx context.Context, run live.RunResult, name string, tags ...string) (string, error)
	})
	if !ok {
		t.Fatal("expected a standalone Maven publication job")
	}
	trace, err := reader.SingleJobLog(ctx, run, "publish", tags...)
	if err != nil {
		t.Fatal(err)
	}
	for suffix, entry := range map[string]string{
		".pom": "", ".jar": "Greeting.class", "-sources.jar": "Greeting.java", "-javadoc.jar": "Greeting.html",
	} {
		name := p.Artifact + "-" + remote + suffix
		body, err := p.Read(ctx, d, name)
		if err != nil {
			t.Fatal(err)
		}
		// Match the pre-deploy sha256sum line in this exact revision's job.
		asset := p.Artifact + "-" + p.Version + suffix
		path := "target/" + asset
		if entry == "" {
			path = "pom.xml"
		}
		if !strings.Contains(trace, fmt.Sprintf("%x  %s", sha256.Sum256(body), path)) {
			t.Fatalf("registry %s does not match the pre-deploy digest", name)
		}
		if entry == "" {
			if string(body) != pom {
				t.Fatal("registry POM differs from the original publication")
			}

			continue
		}
		if !bytes.Equal(body, resolved[asset]) {
			t.Fatalf("anonymous download differs from registry %s", name)
		}
		archive, err := zip.NewReader(bytes.NewReader(resolved[asset]), int64(len(resolved[asset])))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := fs.Stat(archive, "se/digg/e2e/"+entry); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if suffix == "-sources.jar" {
			want := readFixtureBytes(t, filepath.Join(fixturePath(t, "maven-lib"), "src/main/java", mavenSource))
			if err := verifyMavenSource(archive, want); err != nil {
				t.Fatalf("%s: %v", name, err)
			}
		}
	}
}

const mavenSource = "se/digg/e2e/Greeting.java"

func verifyMavenSource(archive *zip.Reader, want []byte) error {
	var source *zip.File
	for _, entry := range archive.File {
		if entry.Name != mavenSource {
			continue
		}
		if source != nil || !entry.Mode().IsRegular() {
			return fmt.Errorf("duplicate or non-regular %s: %w", mavenSource, live.ErrVerification)
		}
		source = entry
	}
	if source == nil {
		return fmt.Errorf("missing %s: %w", mavenSource, live.ErrVerification)
	}
	stream, err := source.Open()
	if err != nil {
		return err
	}
	defer func() { _ = stream.Close() }()
	got, err := io.ReadAll(io.LimitReader(stream, int64(len(want))+1))
	if err != nil {
		return err
	}
	if !bytes.Equal(got, want) {
		return fmt.Errorf("%s differs from fixture: %w", mavenSource, live.ErrVerification)
	}

	return nil
}

func TestOfflineNativeMavenSource(t *testing.T) {
	want := readFixtureBytes(t, filepath.Join(fixturePath(t, "maven-lib"), "src/main/java", mavenSource))
	changed := bytes.Clone(want)
	changed[0] ^= 1
	for _, tc := range []struct {
		name      string
		source    []byte
		duplicate bool
		wantErr   bool
	}{
		{"original", want, false, false},
		{"changed_same_size", changed, false, true},
		{"trailing_byte", append(bytes.Clone(want), '\n'), false, true},
		{"duplicate", want, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := artifactZip(t, map[string][]byte{mavenSource: tc.source}, "")
			archive, err := zip.NewReader(bytes.NewReader(body), int64(len(body)))
			if err != nil {
				t.Fatal(err)
			}
			if tc.duplicate {
				archive.File = append(archive.File, archive.File[0])
			}
			if err := verifyMavenSource(archive, want); (err != nil) != tc.wantErr {
				t.Fatalf("verifyMavenSource error = %v, wantErr %t", err, tc.wantErr)
			}
		})
	}
}

func TestOfflineNativeMavenCommands(t *testing.T) {
	for _, forge := range []string{"forgejo", "gitlab"} {
		for _, version := range []string{"0.1.0", reactorVersion} {
			build, publish := nativeMavenCommands(forge, version)
			if strings.Contains(publish, "HTTP 409") != (forge == "forgejo" && version == "0.1.0") ||
				strings.Contains(publish, "--snapshot") != (version == reactorVersion) {
				t.Fatalf("incorrect publication policy for %s %s", forge, version)
			}
			for _, script := range []string{build, publish} {
				cmd := exec.CommandContext(workContext(t), "bash", "-n")
				cmd.Stdin = strings.NewReader(script)
				if out, err := cmd.CombinedOutput(); err != nil {
					t.Fatalf("%s %s: %v: %s", forge, version, err, out)
				}
			}
		}
	}
}
