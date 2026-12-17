// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

//go:build live && hosted

package live_test

import (
	"archive/zip"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/diggsweden/forge-ci/e2e/internal/live"
)

func androidPR(t *testing.T, family string, files, head map[string]string) string {
	t.Helper()
	root := fixturePath(t, "android-pr")
	read := func(project, path string) string {
		t.Helper()

		return string(readFixtureBytes(t, filepath.Join(root, project, path)))
	}
	gradle981Wrapper(t, files)
	files[".gitignore"] = read("shared", ".gitignore")
	files["nanolinter.toml"] = read("shared", "nanolinter.toml")
	files["CheckArchives.java"] = read("shared", "CheckArchives.java")
	files["CheckReports.java"] = read("shared", "CheckReports.java")

	module, pkg := "app", "org/example/trial/hello"
	switch family {
	case "android":
		const activity = "app/src/main/kotlin/org/example/trial/hello/MainActivity.kt"
		head[activity] = read(family, activity)
	case "android-library":
		module, pkg = "lib", pkg+"/library"
	default:
		t.Fatal("unknown Android consumer")
	}
	for _, path := range []string{"settings.gradle.kts", "build.gradle.kts", "gradle.properties",
		module + "/build.gradle.kts", module + "/src/main/AndroidManifest.xml"} {
		files[path] = read(family, path)
	}
	for _, path := range []string{module + "/src/main/kotlin/" + pkg + "/Greeter.kt",
		module + "/src/test/kotlin/" + pkg + "/GreeterTest.kt"} {
		head[path] = read(family, path)
	}

	// Overlays lose the executable bit. Start with a clean checkout and
	// require both variants' JUnit evidence, even when Gradle reports success.
	if family == "android-library" {
		return androidBuild("./gradlew --no-daemon lib:test lib:lintRelease lib:assembleRelease") + androidReports + `
  lib/build/test-results/testDebugUnitTest/TEST-org.example.trial.hello.library.GreeterTest.xml \
  lib/build/test-results/testReleaseUnitTest/TEST-org.example.trial.hello.library.GreeterTest.xml
test -s lib/build/outputs/aar/lib-release.aar || { echo "::error::Android missing AAR"; exit 1; }
java CheckArchives lib/build/outputs/aar/lib-release.aar`
	}

	return androidBuild("./gradlew --no-daemon app:test assembleDemoDebug assembleDemoRelease bundleDemoRelease") + androidReports + `
  app/build/test-results/testDemoDebugUnitTest/TEST-org.example.trial.hello.GreeterTest.xml \
  app/build/test-results/testDemoReleaseUnitTest/TEST-org.example.trial.hello.GreeterTest.xml
java CheckArchives \
  app/build/outputs/apk/demo/debug/app-demo-debug.apk \
  app/build/outputs/apk/demo/release/app-demo-release-unsigned.apk \
  app/build/outputs/bundle/demoRelease/app-demo-release.aab`
}

// Generate annotations from fixed strings only. GitHub's default failure
// annotation otherwise reports just the shell exit code for the entire job.
func androidBuild(command string) string {
	var script strings.Builder
	script.WriteString(`chmod +x gradlew
export GRADLE_USER_HOME="$HOME/.gradle"
log=$(mktemp)
trap 'rm -f "$log"' EXIT
` + command + ` >"$log" 2>&1 || {
  status=$?
  echo "::error::Android Gradle invocation failed"
`)
	for _, marker := range live.GradleFailureMarkers() {
		script.WriteString("  grep -Fq '" + marker + "' \"$log\" && echo '::error::" + marker + "'\n")
	}
	script.WriteString(`  exit "$status"
}
rm -f "$log"
trap 'status=$?; if [ "$status" -ne 0 ]; then echo "::error::Android evidence check failed"; fi; exit "$status"' EXIT
`)

	return script.String()
}

const compileArchiveCheck = "javac CheckArchives.java CheckReports.java\n"

const androidReports = compileArchiveCheck + `java CheckReports \`

func checkAndroidPR(t *testing.T, spec live.Scenario, family string, build consumerPRJob) {
	t.Helper()
	if build.Container["image"] != pinnedImage(t, "ANDROID_IMAGE") || build.Container["options"] != "--user 1001:0" ||
		len(build.Steps) != 2 {
		t.Fatal("expected a separate pinned Android SDK build as the runner user")
	}
	files := spec.Trigger.Overlays
	policy := files["nanolinter.toml"]
	if !strings.Contains(policy, `checks = ["kotlin-ktlint", "kotlin-detekt", "secrets", "sast"]`) ||
		!strings.Contains(policy, `block = ["kotlin-ktlint", "kotlin-detekt", "secrets"]`) {
		t.Fatal("expected blocking Kotlin and secrets checks with advisory SAST")
	}
	module, plugin, pkg := "app", "application", "org/example/trial/hello"
	tasks := "./gradlew --no-daemon app:test assembleDemoDebug assembleDemoRelease bundleDemoRelease"
	if family == "android-library" {
		module, plugin, pkg = "lib", "library", pkg+"/library"
		tasks = "./gradlew --no-daemon lib:test lib:lintRelease lib:assembleRelease"
	}
	if !strings.Contains(build.Steps[1].Run, androidBuild(tasks)+androidReports) ||
		!strings.Contains(files["build.gradle.kts"], `id("com.android.`+plugin+`") version "9.4.1"`) {
		t.Fatal("expected historical AGP tasks and unit test checks")
	}
	script := files[module+"/build.gradle.kts"]
	for _, want := range []string{"compileSdk = 35", "minSdk = 26", "JvmTarget.JVM_17", "junit:junit:4.13.2",
		`beforeVariants(selector().withBuildType("release"))`, "hostTests.getValue(HostTestBuilder.UNIT_TEST_TYPE).enable = true"} {
		if !strings.Contains(script, want) {
			t.Fatalf("missing Android toolchain requirement %s", want)
		}
	}
	test := spec.Trigger.HeadChanges[module+"/src/test/kotlin/"+pkg+"/GreeterTest.kt"]
	if spec.Trigger.HeadChanges[module+"/src/main/kotlin/"+pkg+"/Greeter.kt"] == "" ||
		!strings.Contains(test, `Greeter.greet(" Forge CI ")`) || !strings.Contains(test, `Greeter.greet("  ")`) ||
		!strings.Contains(test, "Greeter.greet(null)") {
		t.Fatal("expected Kotlin greeting and tests for trimmed, blank and null names on the PR head")
	}
}

func TestOfflineAndroidBuildDiagnostics(t *testing.T) {
	dir := t.TempDir()
	const wrapper = "#!/bin/sh\necho 'Could not resolve PRIVATE_VALUE' >&2\nexit 17\n"
	if err := os.WriteFile(filepath.Join(dir, "gradlew"), []byte(wrapper), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := runConsumerBuild(t, dir, androidBuild("./gradlew")+"echo unexpected")
	if err == nil || strings.TrimSpace(string(out)) != "::error::Android Gradle invocation failed\n::error::Could not resolve" {
		t.Fatalf("unexpected Gradle failure diagnostics: %v: %s", err, out)
	}
	out, err = runConsumerBuild(t, dir, androidBuild("true")+"false")
	if err == nil || strings.TrimSpace(string(out)) != "::error::Android evidence check failed" {
		t.Fatalf("unexpected evidence failure diagnostics: %v: %s", err, out)
	}
}

// Exercise only the evidence checks. Never invoke the wrapper in offline tests.
func TestOfflineAndroidPRReports(t *testing.T) {
	t.Setenv("FORGE_CI_E2E_ANDROID_IMAGE", "example.invalid/android@sha256:"+strings.Repeat("a", 64))
	for _, tc := range []struct {
		family, debug, release string
		outputs                []string
	}{
		{"android", "app/build/test-results/testDemoDebugUnitTest/TEST-org.example.trial.hello.GreeterTest.xml",
			"app/build/test-results/testDemoReleaseUnitTest/TEST-org.example.trial.hello.GreeterTest.xml",
			[]string{"app/build/outputs/apk/demo/debug/app-demo-debug.apk", "app/build/outputs/apk/demo/release/app-demo-release-unsigned.apk",
				"app/build/outputs/bundle/demoRelease/app-demo-release.aab"}},
		{"android-library", "lib/build/test-results/testDebugUnitTest/TEST-org.example.trial.hello.library.GreeterTest.xml",
			"lib/build/test-results/testReleaseUnitTest/TEST-org.example.trial.hello.library.GreeterTest.xml",
			[]string{"lib/build/outputs/aar/lib-release.aar"}},
	} {
		t.Run(tc.family, func(t *testing.T) {
			files, head := map[string]string{}, map[string]string{}
			script := androidPR(t, tc.family, files, head)
			spec := live.Scenario{FixtureDir: t.TempDir(), Trigger: live.Trigger{
				Kind: live.TriggerPR, Branch: hostedDevelopment, BaseBranch: "main", Overlays: files, HeadChanges: head,
			}}
			base, dir := live.OfflinePRTrees(t, spec)
			for _, tree := range []string{base, dir} {
				const jar = "gradle/wrapper/gradle-wrapper.jar"
				if string(readFixtureBytes(t, filepath.Join(tree, jar))) != files[jar] {
					t.Fatal("wrapper JAR changed during staging")
				}
			}
			checkAndroidPR(t, spec, tc.family, consumerPRJob{
				Container: map[string]string{"image": pinnedImage(t, "ANDROID_IMAGE"), "options": "--user 1001:0"},
				Steps:     []consumerPRStep{{}, {Run: script}},
			})
			_, checks, ok := strings.Cut(script, compileArchiveCheck)
			if !ok {
				t.Fatal("missing Android evidence checks")
			}
			if out, err := runConsumerBuild(t, dir, compileArchiveCheck); err != nil {
				t.Fatalf("compile Android archive check: %v: %s", err, out)
			}
			write := func(name, content string) {
				t.Helper()
				path := filepath.Join(dir, name)
				if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			class := strings.TrimSuffix(strings.TrimPrefix(filepath.Base(tc.debug), "TEST-"), ".xml")
			suite := strings.ReplaceAll(`<testsuite name="@class@" tests="2" skipped="0" failures="0" errors="0">
<testcase classname="@class@" name="trimsNames"/>
<testcase classname="@class@" name="handlesMissingNames"/>
</testsuite>`, "@class@", class)
			write(tc.debug, suite)
			write(tc.release, suite)
			for _, output := range tc.outputs {
				write(output, androidZip(t, androidEntries(t, output)))
			}
			if out, err := runConsumerBuild(t, dir, checks); err != nil {
				t.Fatalf("complete Android evidence: %v: %s", err, out)
			}
			for _, report := range []string{tc.debug, tc.release} {
				for _, bad := range []string{
					strings.Replace(suite, `skipped="0"`, `skipped="1"`, 1),
					strings.Replace(suite, `/>`, `><skipped/></testcase>`, 1),
					strings.Replace(suite, "trimsNames", "handlesMissingNames", 1),
					strings.Replace(suite, class, "OtherTest", 1),
				} {
					write(report, bad)
					if _, err := runConsumerBuild(t, dir, checks); err == nil {
						t.Fatalf("accepted invalid test evidence in %s", report)
					}
				}
				write(report, suite)
			}
			for _, output := range tc.outputs {
				checkBadAndroidOutput(t, dir, checks, output, write)
			}
		})
	}
}

func checkBadAndroidOutput(t *testing.T, dir, checks, output string, write func(string, string)) {
	t.Helper()
	entries := androidEntries(t, output)
	valid := androidZip(t, entries)
	if err := os.Remove(filepath.Join(dir, output)); err != nil {
		t.Fatal(err)
	}
	if _, err := runConsumerBuild(t, dir, checks); err == nil {
		t.Fatalf("accepted missing %s", output)
	}
	bad := map[string]string{
		"empty": "", "not a ZIP": "artifact", "truncated": valid[:len(valid)-1],
		"bad CRC": strings.Replace(valid, "<manifest/>", "<Manifest/>", 1),
	}
	for name := range entries {
		partial := androidEntries(t, output)
		delete(partial, name)
		bad["missing "+name] = androidZip(t, partial)
		partial[name] = ""
		bad["empty "+name] = androidZip(t, partial)
		if strings.HasSuffix(name, ".dex") {
			partial[name] = "junk"
			bad["invalid DEX header"] = androidZip(t, partial)
		}
	}
	if filepath.Ext(output) == ".aar" {
		entries["classes.jar"] = androidZip(t, map[string]string{"Other.class": "other"})
		bad["missing Greeter"] = androidZip(t, entries)
		entries["classes.jar"] = "invalid"
		bad["invalid classes.jar"] = androidZip(t, entries)
		entries["classes.jar"] = androidZip(t, map[string]string{"org/example/trial/hello/library/Greeter.class": "junk"})
		bad["invalid Greeter header"] = androidZip(t, entries)
	}
	for defect, content := range bad {
		write(output, content)
		if _, err := runConsumerBuild(t, dir, checks); err == nil {
			t.Fatalf("accepted %s: %s", output, defect)
		}
	}
	write(output, valid)
}

func androidEntries(t *testing.T, output string) map[string]string {
	t.Helper()
	manifest, code, payload := "AndroidManifest.xml", "classes.dex", "dex\n"
	switch filepath.Ext(output) {
	case ".aab":
		manifest, code = "base/manifest/AndroidManifest.xml", "base/dex/classes.dex"
	case ".aar":
		code = "classes.jar"
		payload = androidZip(t, map[string]string{"org/example/trial/hello/library/Greeter.class": "\xca\xfe\xba\xbe"})
	}

	return map[string]string{manifest: "<manifest/>", code: payload}
}

func androidZip(t *testing.T, entries map[string]string) string {
	t.Helper()
	var buf strings.Builder
	w := zip.NewWriter(&buf)
	for name, content := range entries {
		entry, err := w.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Store})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := entry.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}

	return buf.String()
}
