// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

//go:build live

package live_test

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io/fs"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/diggsweden/forge-ci/e2e/internal/live"
	"gopkg.in/yaml.v3"
)

func TestPackages_GradleFreshConsumer(t *testing.T) {
	session, drivers := openLabDrivers(t)
	for _, d := range drivers {
		t.Run(liveCase(t, string(endpointOf(t, d).Name)), func(t *testing.T) {
			fj, ok := d.(*live.ForgejoDriver)
			if !ok {
				t.Skip("requires Forgejo Maven registry")
			}
			layer := publishedLayerFor(t, session, d)
			files := gradleWrappers(t, layer)
			image := pinnedImage(t, "GRADLE_IMAGE")
			p := live.ExportedMaven{Group: "org.example.fixture", Artifact: "hello-gradle-library"}
			run := live.RunScenario(workContext(t), t, d, live.Scenario{
				Label: "gradle-registry", FixtureDir: fixturePath(t, "gradle-jvm"),
				BeforePush: func(ctx context.Context, t *testing.T, _ live.ForgeDriver, repo *live.Repo) {
					t.Helper()
					pkg := fj.GradlePackage(*repo)
					if found, err := pkg.Present(ctx); err != nil || found {
						t.Fatalf("expected unused Gradle coordinate: found=%v err=%v", found, err)
					}
					cleanupPackage(t, *repo, pkg)
					provisionPackage(ctx, t, fj, *repo, "gradle-package")
					p.Version = fmt.Sprintf("0.1.%d", repo.ID)
					files["producer/gradle.properties"] = "version=" + p.Version + "\n"
					files[".forgejo/workflows/gradle.yml"] = gradleWorkflow(layer, image, repo.Owner, p.Version)
				},
				Trigger: live.Trigger{Kind: live.TriggerPush, Workflow: "gradle.yml", BaseBranch: "main", Overlays: files, Timeout: 25 * time.Minute},
			})
			ctx := workContext(t)
			if found, err := fj.GradlePackage(run.Repo).Present(ctx); err != nil || !found {
				t.Fatalf("missing Gradle publication: %v", err)
			}
			ids, err := fj.RunArtifacts(ctx, run, "gradle-receipt")
			if err != nil {
				t.Fatal(err)
			}
			receipt := forgejoSnapshotFile(t, fj, run.Repo, ids["gradle-receipt"], "receipt")
			p.Repo = run.Repo
			read := func(suffix string) []byte {
				t.Helper()
				body, err := p.Read(ctx, fj, p.Artifact+"-"+p.Version+suffix)
				if err != nil {
					t.Fatalf("read Gradle %s: %v", suffix, err)
				}

				return body
			}
			pom, module, jar, sources := read(".pom"), read(".module"), read(".jar"), read("-sources.jar")
			if err := verifyGradleReceipt(p, receipt, pom, module, jar, sources); err != nil {
				t.Fatal(err)
			}
			if err := verifyGradlePublication(p, pom, module, jar, sources); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// Match the exact sha256sum output frozen before deploy, including filenames.
func verifyGradleReceipt(p live.ExportedMaven, receipt, pom, module, jar, sources []byte) error {
	stem := p.Artifact + "-" + p.Version
	for _, file := range []struct {
		suffix string
		body   []byte
	}{
		{".pom", pom}, {".module", module}, {".jar", jar}, {"-sources.jar", sources},
	} {
		name := stem + file.suffix
		line := fmt.Appendf(nil, "%x  %s\n", sha256.Sum256(file.body), name)
		var ok bool
		receipt, ok = bytes.CutPrefix(receipt, line)
		if !ok {
			return fmt.Errorf("%w: registry %s does not match Gradle producer receipt", live.ErrVerification, name)
		}
	}
	if len(receipt) != 0 {
		return fmt.Errorf("%w: extra Gradle receipt data", live.ErrVerification)
	}

	return nil
}

func TestOfflineGradleReceipt(t *testing.T) {
	p := live.ExportedMaven{Artifact: "library", Version: "1"}
	pom, module, jar, sources := []byte("pom"), []byte("module"), []byte("jar"), []byte("sources")
	receipt := fmt.Sprintf(`%x  library-1.pom
%x  library-1.module
%x  library-1.jar
%x  library-1-sources.jar
`, sha256.Sum256(pom), sha256.Sum256(module), sha256.Sum256(jar), sha256.Sum256(sources))
	if err := verifyGradleReceipt(p, []byte(receipt), pom, module, jar, sources); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, receipt             string
		pom, module, jar, sources []byte
	}{
		{"changed POM", receipt, []byte("pom "), module, jar, sources},
		{"changed module", receipt, pom, []byte("module "), jar, sources},
		{"changed JAR", receipt, pom, module, []byte("Jar"), sources},
		{"changed sources", receipt, pom, module, jar, []byte("Sources")},
		{"foreign version", strings.ReplaceAll(receipt, "library-1", "library-2"), pom, module, jar, sources},
		{"truncated", receipt[:len(receipt)-1], pom, module, jar, sources},
		{"duplicate", receipt + receipt, pom, module, jar, sources},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if verifyGradleReceipt(p, []byte(tc.receipt), tc.pom, tc.module, tc.jar, tc.sources) == nil {
				t.Fatal("accepted inconsistent producer receipt or registry bytes")
			}
		})
	}
}

// A successful run alone does not establish what both variants advertise
// or whether a consumer requesting sources gets the library's source.
func verifyGradlePublication(p live.ExportedMaven, pom, module, jar, sources []byte) error {
	var project struct {
		XMLName  xml.Name `xml:"project"`
		Group    string   `xml:"groupId"`
		Artifact string   `xml:"artifactId"`
		Version  string   `xml:"version"`
	}
	if err := xml.Unmarshal(pom, &project); err != nil {
		return fmt.Errorf("Gradle POM: %w", err)
	}
	if project.Group != p.Group || project.Artifact != p.Artifact || project.Version != p.Version ||
		!bytes.Contains(pom, []byte("published-with-gradle-metadata")) {
		return fmt.Errorf("%w: Gradle POM lacks the expected coordinate or module metadata marker", live.ErrVerification)
	}
	type file struct {
		Name   string `json:"name"`
		SHA256 string `json:"sha256"`
		Size   int    `json:"size"`
	}
	var metadata struct {
		Component struct {
			Group   string `json:"group"`
			Module  string `json:"module"`
			Version string `json:"version"`
		} `json:"component"`
		CreatedBy struct {
			Gradle struct {
				Version string `json:"version"`
			} `json:"gradle"`
		} `json:"createdBy"`
		Variants []struct {
			Name  string `json:"name"`
			Files []file `json:"files"`
		} `json:"variants"`
	}
	if err := json.Unmarshal(module, &metadata); err != nil {
		return fmt.Errorf("Gradle module: %w", err)
	}
	c := metadata.Component
	if c.Group != p.Group || c.Module != p.Artifact || c.Version != p.Version || metadata.CreatedBy.Gradle.Version == "" {
		return fmt.Errorf("%w: Gradle module lacks the expected coordinate or Gradle version", live.ErrVerification)
	}
	want := file{Name: p.Artifact + "-" + p.Version + ".jar", Size: len(jar), SHA256: fmt.Sprintf("%x", sha256.Sum256(jar))}
	for _, name := range []string{"apiElements", "runtimeElements"} {
		matches := 0
		for _, v := range metadata.Variants {
			if v.Name == name {
				matches++
				if len(v.Files) != 1 || v.Files[0] != want {
					return fmt.Errorf("%w: %s does not describe the registry JAR %s", live.ErrVerification, name, want.Name)
				}
			}
		}
		if matches != 1 {
			return fmt.Errorf("%w: expected one %s variant, got %d", live.ErrVerification, name, matches)
		}
	}
	for entry, body := range map[string][]byte{"Greeting.class": jar, "Greeting.java": sources} {
		archive, err := zip.NewReader(bytes.NewReader(body), int64(len(body)))
		if err != nil {
			return fmt.Errorf("archive for %s: %w", entry, err)
		}
		if _, err := fs.Stat(archive, "org/example/fixture/gradlelibrary/"+entry); err != nil {
			return fmt.Errorf("Gradle library: %w", err)
		}
	}

	return nil
}

func TestOfflineGradlePublication(t *testing.T) {
	const prefix = "org/example/fixture/gradlelibrary/"
	jar := artifactZip(t, map[string][]byte{"Greeting.class": []byte("compiled")}, prefix)
	sources := artifactZip(t, map[string][]byte{"Greeting.java": []byte("source")}, prefix)
	p := live.ExportedMaven{Group: "org.example.fixture", Artifact: "hello-gradle-library", Version: "0.1.42"}
	const pom = `<project><!-- do_not_remove: published-with-gradle-metadata -->
<groupId>org.example.fixture</groupId><artifactId>hello-gradle-library</artifactId><version>0.1.42</version></project>`
	file := fmt.Sprintf(`{"name":"hello-gradle-library-0.1.42.jar","size":%d,"sha256":"%x"}`, len(jar), sha256.Sum256(jar))
	module := `{"component":{"group":"org.example.fixture","module":"hello-gradle-library","version":"0.1.42"},
"createdBy":{"gradle":{"version":"9.0"}},"variants":[{"name":"apiElements","files":[` + file + `]},
{"name":"runtimeElements","files":[` + file + `]}]}`
	if err := verifyGradlePublication(p, []byte(pom), []byte(module), jar, sources); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, pom, module string
		sources           []byte
	}{
		{"missing marker", strings.Replace(pom, "published-with-gradle-metadata", "", 1), module, sources},
		{"wrong component", pom, strings.Replace(module, "0.1.42", "0.1.41", 1), sources},
		{"wrong API digest", pom, strings.Replace(module, `"sha256":"`, `"sha256":"0`, 1), sources},
		{"missing runtime", pom, strings.Replace(module, "runtimeElements", "other", 1), sources},
		{"binary as sources", pom, module, jar},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if verifyGradlePublication(p, []byte(tc.pom), []byte(tc.module), jar, tc.sources) == nil {
				t.Fatal("accepted inconsistent Gradle publication")
			}
		})
	}
}

// Reuse the repository's existing checksum-pinned wrapper at the layer
// revision, without executing any helper from the product or blackbox module.
func gradleWrappers(t *testing.T, layer live.PublishedLayer) map[string]string {
	t.Helper()
	const root = "blackbox/fixtures/gradle-hello/"
	const jar = "gradle/wrapper/gradle-wrapper.jar"
	files := map[string]string{}
	for _, path := range []string{"gradlew", jar, "gradle/wrapper/gradle-wrapper.properties"} {
		body := layerFile(t, layer, root+path)
		if path == jar {
			sum := sha256.Sum256([]byte(body))
			if !strings.HasPrefix(layerFile(t, layer, root+jar+".sha256"), hex.EncodeToString(sum[:])+"  ") {
				t.Fatal("Gradle wrapper checksum mismatch")
			}
		}
		files["producer/"+path] = body
		files["consumer/"+path] = body
	}

	return files
}

func gradleWorkflow(layer live.PublishedLayer, image, owner, version string) string {
	return fmt.Sprintf(`name: Gradle publication
on: [push]
jobs:
  library:
    runs-on: %[1]s
    container:
      image: %[2]s
    env:
      VERSION: "%[3]s"
      REGISTRY: %[4]s/api/packages/%[5]s/maven
    steps:
      - uses: %[4]s/%[6]s/.forgejo/actions/setup-forge-ci@%[7]s
      - uses: %[4]s/%[6]s/.forgejo/actions/checkout-consumer@%[7]s
        with:
          object-format: sha1
      - shell: bash
        run: |
          set -euo pipefail
          chmod +x producer/gradlew consumer/gradlew
          export GRADLE_USER_HOME="$PWD/producer-home"
          forge-ci build gradle export-publications --working-dir producer --output publication --version "$VERSION"
          stem="hello-gradle-library-$VERSION"
          (cd "publication/org/example/fixture/hello-gradle-library/$VERSION" &&
            sha256sum "$stem.pom" "$stem.module" "$stem.jar" "$stem-sources.jar") > receipt
          forge-ci artifact upload --name gradle-receipt --file receipt --if-no-files error
      - shell: bash
        env:
          FORGEJO_TOKEN: ${{ secrets.RC_PACKAGE_TOKEN }}
        run: forge-ci publish forge-packages deploy --project-type gradle --working-dir publication --version "$VERSION"
      - shell: bash
        run: |
          set -euo pipefail
          export GRADLE_USER_HOME="$PWD/consumer-home"
          test ! -e "$GRADLE_USER_HOME"
          mkdir -p "$GRADLE_USER_HOME/wrapper" served
          cp -R producer-home/wrapper/dists "$GRADLE_USER_HOME/wrapper/"
          path="org/example/fixture/hello-gradle-library/$VERSION"
          while read -r sum file; do
            curl -fsS "$REGISTRY/$path/$file" -o "served/$file"
          done < receipt
          (cd served && sha256sum -c ../receipt)
          (cd consumer && ./gradlew --no-daemon --quiet run -PregistryUrl="$REGISTRY" -PlibraryVersion="$VERSION") > result
          grep -Fxq 'hello, fresh consumer, from hello-gradle-library' result
          resolved="$GRADLE_USER_HOME/caches/modules-2/files-2.1/org.example.fixture/hello-gradle-library/$VERSION"
          for ext in jar module; do
            file="hello-gradle-library-$VERSION.$ext"
            cmp "served/$file" "$(find "$resolved" -type f -name "$file")"
          done
`, labelsJSON(layer.RunnerTags), image, version, layer.WebBaseURL, owner, layer.OwnerRepo, layer.SHA)
}

func TestOfflineGradleWorkflow(t *testing.T) {
	root, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("FORGE_CI_TEST_SOURCE", root)
	layer := live.PublishedLayer{SHA: "HEAD", OwnerRepo: "lab/layer", WebBaseURL: "https://lab.invalid", RunnerTags: []string{"linux"}}
	gradleWrappers(t, layer)
	var workflow struct {
		Jobs map[string]struct {
			Steps []struct {
				Run string `yaml:"run"`
			} `yaml:"steps"`
		} `yaml:"jobs"`
	}
	if err = yaml.Unmarshal([]byte(gradleWorkflow(layer, "jdk:fixture", "lab", "0.1.42")), &workflow); err != nil {
		t.Fatal(err)
	}
	steps := workflow.Jobs["library"].Steps
	if len(steps) != 5 {
		t.Fatal("missing publication steps")
	}
	_, after, found := strings.Cut(steps[2].Run, `sha256sum "$stem.pom" "$stem.module" "$stem.jar" "$stem-sources.jar") > receipt`)
	if !found || !strings.Contains(after, "forge-ci artifact upload --name gradle-receipt --file receipt --if-no-files error") ||
		!strings.Contains(steps[3].Run, "forge-ci publish forge-packages deploy") {
		t.Fatal("expected producer receipt upload before deployment")
	}
	for _, step := range steps[2:] {
		cmd := exec.CommandContext(workContext(t), "bash", "-n")
		cmd.Stdin = strings.NewReader(step.Run)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
	}
}
