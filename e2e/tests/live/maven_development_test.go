// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

//go:build live

package live_test

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/diggsweden/forge-ci/e2e/internal/live"
	"gopkg.in/yaml.v3"
)

const reactorVersion = "0.1.0-SNAPSHOT"

func TestForgejoMavenReactorConsumer_Development(t *testing.T) {
	session, drivers := openLabDrivers(t)
	for _, driver := range drivers {
		t.Run(liveCase(t, string(endpointOf(t, driver).Name)), func(t *testing.T) {
			d, ok := driver.(*live.ForgejoDriver)
			if !ok {
				t.Skip("requires Forgejo Maven packages")
			}
			runMavenDevelopment(t, d, publishedLayerFor(t, session, d))
		})
	}
}

func runMavenDevelopment(t *testing.T, d *live.ForgejoDriver, layer live.PublishedLayer) {
	t.Helper()
	ctx := workContext(t)
	root := fixturePath(t, "maven-reactor")
	image := pinnedImage(t, "MAVEN_IMAGE")
	repo := live.NewScratchRepo(ctx, t, d, "maven-dev", live.RepoOpts{})
	group := live.MavenGroup(repo)
	publications := make([]live.ExportedMaven, 0, 3)
	for _, module := range []string{"parent", "library", "app"} {
		p := live.ExportedMaven{Repo: repo, Group: group, Artifact: module, Version: reactorVersion}
		if found, err := p.Present(ctx, d); err != nil || found {
			t.Fatalf("expected unused %s coordinate: found=%t err=%v", module, found, err)
		}
		publications = append(publications, p)
	}
	// Refuse any collision before claiming cleanup of even one coordinate.
	for _, p := range publications {
		cleanupPackage(t, repo, p.OwnerVersion(d))
	}
	provisionPackage(ctx, t, d, repo, "maven-package")
	if err := d.ConfigureAuth(ctx, repo, nil, map[string]string{"CI_RUNNER_LABEL": labelsJSON(layer.RunnerTags)}); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{".forgejo/workflows/development.yml": reactorWorkflow(t, layer, image, group)}
	for _, file := range []string{"pom.xml", "app/pom.xml", "library/pom.xml", "consumer/pom.xml.in"} {
		files[file] = strings.ReplaceAll(string(readFixtureBytes(t, filepath.Join(root, file))), "org.example.fixture.reactor", group)
	}
	main, err := d.PushTree(ctx, repo, root, live.Trigger{Kind: live.TriggerPush, BaseBranch: "main", Overlays: files})
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	git := fixtureGit(ctx, t, d, dir)
	git("clone", "--branch", "main", repo.CloneURL, ".")
	git("switch", "-c", "development")
	// A stale library built from main must fail the installed application's check.
	for _, file := range []string{"library/src/main/java/org/example/fixture/reactor/library/Greeting.java", "consumer/src/main/java/ReactorSmoke.java"} {
		path := filepath.Join(dir, file)
		body := strings.Replace(string(readFixtureBytes(t, path)), "from the library", "from development", 1)
		if err = os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	git("commit", "-am", "feat: change the development greeting")
	head := git("rev-parse", "HEAD")
	git("push", "origin", "development")
	defer func() {
		if refErr := d.VerifyDevelopmentRefs(ctx, repo, map[string]string{"main": main, "development": head}); refErr != nil {
			t.Error(refErr)
		}
	}()
	run, err := d.WaitForRun(ctx, repo, live.Trigger{Kind: live.TriggerPush, HeadSHA: head, Workflow: "development.yml", Timeout: 30 * time.Minute})
	if err != nil || !run.Succeeded() {
		t.Fatalf("reactor run %s (%s) at %s: %s: %v; %s", run.ID, run.WebURL, head, run.Status, err, run.FailureMarkers())
	}
	run.Repo, run.HeadSHA = repo, head
	t.Logf("%s main=%s development=%s", run.WebURL, main, head)
	if err = d.VerifyOnlyRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	if err = d.VerifyJobMarker(ctx, run, "consume", "LIBRARY_REGISTRY_ORACLE_OK:"+head, layer.RunnerTags); err != nil {
		t.Fatal(err)
	}
	checkReactorDelivery(t, d, run, publications)
}

func reactorWorkflow(t *testing.T, layer live.PublishedLayer, image, group string) string {
	t.Helper()
	template := readFixtureBytes(t, filepath.Join(fixturePath(t, "maven-reactor"), "development.yml.tmpl"))

	return strings.NewReplacer(
		"@ACTIONS@", layer.WebBaseURL+"/"+layer.OwnerRepo+"/.forgejo/actions/",
		"@PIN@", layer.SHA, "@IMAGE@", image,
		"@GROUP_PATH@", strings.ReplaceAll(group, ".", "/"), "@VERSION@", reactorVersion,
	).Replace(string(template))
}

// Compare the native build handoff to registry downloads, independently of
// the fresh Maven consumer. The parent publishes a POM only.
func checkReactorDelivery(t *testing.T, d *live.ForgejoDriver, run live.RunResult, publications []live.ExportedMaven) {
	t.Helper()
	ctx := workContext(t)
	const artifact = "maven-build-artifacts"
	ids, err := d.RunArtifacts(ctx, run, artifact)
	if err != nil {
		t.Fatal(err)
	}
	body, err := d.ArtifactZip(ctx, run.Repo, ids[artifact], 16<<20)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]int64{"pom.xml": 1 << 20}
	for _, module := range []string{"library", "app"} {
		want[module+"/pom.xml"] = 1 << 20
		for _, suffix := range []string{".jar", "-sources.jar", "-javadoc.jar"} {
			want[module+"/target/"+module+"-"+reactorVersion+suffix] = 1 << 20
		}
	}
	files, err := live.ReadArtifactZip(body, "", want, 16<<20)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range publications {
		meta, readErr := p.Read(ctx, d, "maven-metadata.xml")
		if readErr != nil {
			t.Fatal(readErr)
		}
		paths, parseErr := reactorPaths(meta, p.Artifact)
		if parseErr != nil {
			t.Fatalf("%s metadata: %v", p.Artifact, parseErr)
		}
		for file, remote := range paths {
			data, fetchErr := p.Read(ctx, d, remote)
			if fetchErr != nil || len(data) == 0 || !bytes.Equal(data, files[file]) {
				t.Fatalf("registry %s differs from %s: %v", remote, file, fetchErr)
			}
		}
	}
}

func reactorPaths(meta []byte, module string) (map[string]string, error) {
	want := map[string]string{".pom": "pom.xml"}
	if module != "parent" {
		want[".pom"] = module + "/pom.xml"
		for _, suffix := range []string{".jar", "-sources.jar", "-javadoc.jar"} {
			want[suffix] = module + "/target/" + module + "-" + reactorVersion + suffix
		}
	}

	return firstSnapshotPaths(meta, module, want)
}

// firstSnapshotPaths matches every expected suffix to one timestamped build.
func firstSnapshotPaths(meta []byte, module string, want map[string]string) (map[string]string, error) {
	var doc struct {
		Files []struct {
			Extension  string `xml:"extension"`
			Classifier string `xml:"classifier"`
			Value      string `xml:"value"`
		} `xml:"versioning>snapshotVersions>snapshotVersion"`
	}
	if err := xml.Unmarshal(meta, &doc); err != nil {
		return nil, err
	}
	timestamp := regexp.MustCompile(`^0\.1\.0-[0-9]{8}\.[0-9]{6}-1$`)
	result := map[string]string{}
	for _, f := range doc.Files {
		suffix := "." + f.Extension
		if f.Classifier != "" {
			suffix = "-" + f.Classifier + suffix
		}
		path, ok := want[suffix]
		if !ok || !timestamp.MatchString(f.Value) || f.Value != doc.Files[0].Value {
			return nil, live.ErrVerification
		}
		result[path] = module + "-" + f.Value + suffix
		delete(want, suffix)
	}
	if len(want) != 0 {
		return nil, live.ErrVerification
	}

	return result, nil
}

func TestOfflineMavenReactorReadback(t *testing.T) {
	workflow := reactorWorkflow(t, live.PublishedLayer{SHA: "pin", WebBaseURL: "https://lab.invalid", OwnerRepo: "lab/ci"}, "image", "test.group")
	var parsed struct {
		Jobs map[string]struct {
			Steps []struct {
				Run string `yaml:"run"`
			} `yaml:"steps"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal([]byte(workflow), &parsed); err != nil {
		t.Fatal(err)
	}
	steps := parsed.Jobs["consume"].Steps
	if len(steps) == 0 {
		t.Fatal("missing consumer steps")
	}
	_, script, ok := strings.Cut(steps[len(steps)-1].Run, " ReactorSmoke\n")
	if !ok {
		t.Fatal("missing consumer smoke test")
	}
	// Stand in for Maven and the artifact service, leaving the real comparisons
	// and success marker in the rendered runner script.
	const setup = `set -euo pipefail
fresh=$PWD
SOURCE_SHA=test
v=0.1.0-SNAPSHOT
root=cache/test/group
mkdir -p "$root/parent/$v" producer
echo parent | tee producer/pom.xml > "$root/parent/$v/parent-$v.pom"
for m in library app; do
  mkdir -p "$root/$m/$v" "producer/$m/target"
  echo "$m" | tee "producer/$m/pom.xml" > "$root/$m/$v/$m-$v.pom"
  echo "$m" | tee "producer/$m/target/$m-$v.jar" > "$root/$m/$v/$m-$v.jar"
done
forge-ci() {
  if [[ $1 == artifact ]]; then return; fi
  [[ " $* " == *" -Dclassifier=$classifier "* ]] || return 1
  for m in library app; do
    file="$m-$v-$classifier.jar"
    echo "$file" | tee "producer/$m/target/$file" > "$root/$m/$v/$file"
    if [[ $file == "$bad" ]]; then echo wrong > "$root/$m/$v/$file"; fi
  done
}
`
	for _, bad := range []string{"", "library-0.1.0-SNAPSHOT-sources.jar", "app-0.1.0-SNAPSHOT-javadoc.jar"} {
		cmd := exec.CommandContext(t.Context(), "bash", "-c", setup+script)
		cmd.Dir = t.TempDir()
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "bad=" + bad}
		out, err := cmd.CombinedOutput()
		if (err == nil) != (bad == "") || strings.Contains(string(out), "LIBRARY_REGISTRY_ORACLE_OK:test") != (bad == "") {
			t.Errorf("corrupt file %q: %v: %s", bad, err, out)
		}
	}
}

func TestOfflineMavenReactorMetadata(t *testing.T) {
	entry := func(ext, classifier string) string {
		return fmt.Sprintf(`<snapshotVersion><extension>%s</extension><classifier>%s</classifier><value>0.1.0-20261213.110000-1</value></snapshotVersion>`, ext, classifier)
	}
	pom, jar := entry("pom", ""), entry("jar", "")
	child := pom + jar + entry("jar", "sources") + entry("jar", "javadoc")
	for _, tc := range []struct {
		module, rows string
		count        int
	}{
		{"parent", pom, 1}, {"app", child, 4}, {"parent", pom + jar, 0}, {"library", pom + jar, 0},
		{"app", child + jar, 0}, {"app", strings.Replace(child, "110000", "120000", 1), 0},
		{"parent", strings.Replace(pom, "20261213.110000-1", "SNAPSHOT", 1), 0},
	} {
		meta := "<metadata><versioning><snapshotVersions>" + tc.rows + "</snapshotVersions></versioning></metadata>"
		got, err := reactorPaths([]byte(meta), tc.module)
		if len(got) != tc.count || (err == nil) != (tc.count > 0) {
			t.Errorf("%s: expected %d files, got %v: %v", tc.module, tc.count, got, err)
		}
	}
}
