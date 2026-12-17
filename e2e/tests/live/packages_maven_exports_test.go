// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

//go:build live

package live_test

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"os/exec"
	"regexp"
	"strings"
	"testing"

	"github.com/diggsweden/forge-ci/e2e/internal/live"
	"gopkg.in/yaml.v3"
)

func TestInRunner_ExportedMavenPublications(t *testing.T) {
	session, drivers := openLabDrivers(t)
	for _, driver := range drivers {
		for _, mode := range []string{"release", "snapshot"} {
			t.Run(liveCase(t, string(endpointOf(t, driver).Name)+"-"+mode), func(t *testing.T) {
				layer := publishedLayerFor(t, session, driver)
				files := map[string]string{}
				var publications []live.ExportedMaven
				live.RunScenario(workContext(t), t, driver, live.Scenario{
					Label: "maven-" + mode, FixtureDir: t.TempDir(),
					BeforePush: func(ctx context.Context, t *testing.T, d live.ForgeDriver, repo *live.Repo) {
						t.Helper()
						version := fmt.Sprintf("0.2.%d", repo.ID)
						if mode == "snapshot" {
							version += "-SNAPSHOT"
						}
						for _, kind := range []string{"jar", "aar"} {
							p := live.ExportedMaven{Repo: *repo, Group: "com.example.livetest", Artifact: "fci-export-" + kind, Version: version}
							if found, err := p.Present(ctx, d); err != nil || found {
								t.Fatalf("expected unused %s coordinate: found=%t err=%v", kind, found, err)
							}
							if fj, ok := d.(*live.ForgejoDriver); ok {
								cleanupPackage(t, *repo, p.OwnerVersion(fj))
							}
							publications = append(publications, p)
						}
						if fj, ok := d.(*live.ForgejoDriver); ok {
							provisionPackage(ctx, t, fj, *repo, "maven-package")
						}
						path, body := exportWorkflow(t, layer, d.Name(), pinnedImage(t, "MAVEN_IMAGE"), version)
						files[path] = body
					},
					Trigger: live.Trigger{Kind: live.TriggerPush, Workflow: "export.yml", BaseBranch: "main", Overlays: files},
				})
				for _, p := range publications {
					checkExport(workContext(t), t, driver, p)
				}
			})
		}
	}
}

func checkExport(ctx context.Context, t *testing.T, d live.ForgeDriver, p live.ExportedMaven) {
	t.Helper()
	if present, err := p.Present(ctx, d); err != nil || !present {
		t.Fatalf("missing %s %s: %v", p.Artifact, p.Version, err)
	}
	kind := strings.TrimPrefix(p.Artifact, "fci-export-")
	version := p.Version
	if strings.HasSuffix(version, "-SNAPSHOT") {
		data, err := p.Read(ctx, d, "maven-metadata.xml")
		if err != nil {
			t.Fatal(err)
		}
		version, err = secondSnapshot(data, kind, version)
		if err != nil {
			t.Fatal(err)
		}
	}
	body, err := p.Read(ctx, d, p.Artifact+"-"+version+"."+kind)
	if err != nil {
		t.Fatal(err)
	}
	reader, err := zip.NewReader(bytes.NewReader(body), int64(len(body)))
	if err != nil {
		t.Fatal(err)
	}
	payload, err := reader.Open("payload.txt")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = payload.Close() }()
	data, err := io.ReadAll(io.LimitReader(payload, 256))
	if err != nil || string(data) != kind+":"+p.Version {
		t.Fatalf("wrong %s payload: %v", kind, err)
	}
}

func secondSnapshot(data []byte, kind, version string) (string, error) {
	var meta struct {
		Build int `xml:"versioning>snapshot>buildNumber"`
		Files []struct {
			Extension  string `xml:"extension"`
			Classifier string `xml:"classifier"`
			Value      string `xml:"value"`
		} `xml:"versioning>snapshotVersions>snapshotVersion"`
	}
	if err := xml.Unmarshal(data, &meta); err != nil {
		return "", err
	}
	pattern := regexp.MustCompile("^" + regexp.QuoteMeta(strings.TrimSuffix(version, "SNAPSHOT")) + `[0-9]{8}\.[0-9]{6}-2$`)
	var found string
	for _, f := range meta.Files {
		if f.Extension != kind || f.Classifier != "" {
			continue
		}
		if found != "" || !pattern.MatchString(f.Value) {
			return "", live.ErrVerification
		}
		found = f.Value
	}
	if meta.Build != 2 || found == "" {
		return "", fmt.Errorf("metadata did not resolve second %s publication: %w", kind, live.ErrVerification)
	}

	return found, nil
}

const exportScript = `set -euo pipefail
home=$(mktemp -d)
trap 'rm -rf "$home"' EXIT
export HOME="$home" MAVEN_OPTS="-Duser.home=$home"
for kind in jar aar; do
  artifact="fci-export-$kind"
  destination="publication/com/example/livetest/$artifact/$version"
  mkdir -p "$destination" contents
  printf '%s' "$kind:$version" > contents/payload.txt
  printf '%s' '<manifest package="com.example.fixture"/>' > contents/AndroidManifest.xml
  jar --create --file "$destination/$artifact-$version.$kind" -C contents .
  printf '%s' "<project><modelVersion>4.0.0</modelVersion><groupId>com.example.livetest</groupId><artifactId>$artifact</artifactId><version>$version</version><packaging>$kind</packaging></project>" > "$destination/$artifact-$version.pom"
done
deploy() { "$ENGINE" publish forge-packages deploy --project-type gradle --working-dir publication "$@"; }
if [[ "$version" == *-SNAPSHOT ]]; then
  deploy --snapshot --version "$version"
  echo MAVEN_FIRST_SNAPSHOT_OK
  deploy --snapshot
else
  deploy --version "$version"
fi`

func exportWorkflow(t *testing.T, layer live.PublishedLayer, forge, image, version string) (string, string) {
	t.Helper()

	return mavenWorkflow(t, layer, forge, image, "", "version='"+version+"'\n"+exportScript)
}

func mavenWorkflow(t *testing.T, layer live.PublishedLayer, forge, image, build, publish string) (string, string) {
	t.Helper()
	path := ".gitlab-ci.yml"
	var workflow map[string]any
	if forge == "forgejo" {
		path = ".forgejo/workflows/export.yml"
		actions := layer.WebBaseURL + "/" + layer.OwnerRepo + "/.forgejo/actions/"
		steps := []map[string]any{{"uses": actions + "setup-forge-ci@" + layer.SHA}}
		if build != "" {
			steps = append(steps, map[string]any{"uses": actions + "checkout-consumer@" + layer.SHA},
				map[string]any{"shell": "bash", "env": map[string]string{"ENGINE": "forge-ci"}, "run": build})
		}
		// #nosec G101 -- runner secret reference, never its value.
		env := map[string]string{"FORGEJO_TOKEN": "${{ secrets.RC_PACKAGE_TOKEN }}", "ENGINE": "forge-ci"}
		steps = append(steps, map[string]any{"shell": "bash", "env": env, "run": publish})
		job := map[string]any{"runs-on": layer.RunnerTags, "container": map[string]string{"image": image}, "steps": steps}
		workflow = map[string]any{"on": []string{"push"}, "jobs": map[string]any{"publish": job}}
	} else {
		workflow = map[string]any{"publish": map[string]any{"image": image, "tags": layer.RunnerTags, "script": []string{gitlabEngine(layer) + build + publish}}}
	}
	data, err := yaml.Marshal(workflow)
	if err != nil {
		t.Fatal(err)
	}

	return path, string(data)
}

func TestOfflineExportedPublications(t *testing.T) {
	const metadata = `<metadata><versioning><snapshot><buildNumber>2</buildNumber></snapshot><snapshotVersions><snapshotVersion><extension>aar</extension><value>0.2.5-20261122.013245-2</value></snapshotVersion></snapshotVersions></versioning></metadata>`
	for _, bad := range []string{"", "-1", "../other-2"} {
		body := metadata
		if bad != "" {
			body = strings.Replace(body, "-2</value>", bad+"</value>", 1)
		}
		if _, err := secondSnapshot([]byte(body), "aar", "0.2.5-SNAPSHOT"); (err == nil) != (bad == "") {
			t.Fatalf("metadata %s: %v", bad, err)
		}
	}
	for _, forge := range []string{"gitlab", "forgejo"} {
		_, body := exportWorkflow(t, live.PublishedLayer{}, forge, "fixture", "0.2.5-SNAPSHOT")
		var parsed struct {
			Publish struct {
				Script []string `yaml:"script"`
			} `yaml:"publish"`
			Jobs map[string]struct {
				Steps []struct {
					Run string `yaml:"run"`
				} `yaml:"steps"`
			} `yaml:"jobs"`
		}
		if err := yaml.Unmarshal([]byte(body), &parsed); err != nil {
			t.Fatal(err)
		}
		script := strings.Join(parsed.Publish.Script, "\n")
		if forge == "forgejo" {
			script = parsed.Jobs["publish"].Steps[1].Run
		}
		if !strings.HasSuffix(script, exportScript) {
			t.Fatal("missing publication commands")
		}
		cmd := exec.CommandContext(workContext(t), "bash", "-n")
		cmd.Stdin = strings.NewReader(script)
		if err := cmd.Run(); err != nil {
			t.Fatal(err)
		}
	}
}
