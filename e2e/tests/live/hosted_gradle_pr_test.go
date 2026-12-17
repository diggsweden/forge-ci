// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

//go:build live && hosted

package live_test

import (
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/diggsweden/forge-ci/e2e/internal/live"
)

// Read the harness blob, not the public engine checkout. Output preserves
// the binary JAR and script line endings.
func gradleBlob(t *testing.T, path string) string {
	t.Helper()
	out, err := exec.CommandContext(workContext(t), "git", "show", "HEAD:"+path).Output()
	if err != nil {
		t.Fatalf("read committed harness input %s: %v", path, err)
	}

	return string(out)
}

func TestOfflineGradleGreetingReport(t *testing.T) {
	if _, err := exec.LookPath("javac"); err != nil {
		t.Skip("requires a JDK for the Gradle report check")
	}
	dir := t.TempDir()
	reports := filepath.Join(dir, "build/test-results/test")
	if err := os.MkdirAll(reports, 0o700); err != nil {
		t.Fatal(err)
	}
	const suite = "org.example.fixture.GreetingTest"
	const valid = `<testsuite name="` + suite + `" tests="3" errors="0" failures="0" skipped="0">
  <testcase name="greetsTheWorld()" classname="` + suite + `"/>
  <testcase name="greetsByName()" classname="` + suite + `"/>
  <testcase name="greetsTheWorldForABlankName()" classname="` + suite + `"/>
</testsuite>`
	const rejected = "Incomplete or unsuccessful suite"
	for name, tc := range map[string]struct{ report, diagnostic string }{
		"valid":       {valid, ""},
		"unrelated":   {strings.ReplaceAll(valid, "GreetingTest", "OtherTest"), rejected},
		"wrong class": {strings.Replace(valid, `classname="`+suite+`"`, `classname="OtherTest"`, 1), "Missing " + suite + ".greetsTheWorld()"},
		"ignored":     {strings.Replace(valid, "/>", "><skipped/></testcase>", 1), rejected},
		"zero":        {`<testsuite name="` + suite + `" tests="0" skipped="0" failures="0" errors="0"><system-out><![CDATA[tests="3"]]></system-out></testsuite>`, rejected},
	} {
		t.Run(name, func(t *testing.T) {
			if err := os.WriteFile(filepath.Join(reports, "TEST-"+suite+".xml"), []byte(tc.report), 0o600); err != nil {
				t.Fatal(err)
			}
			out, err := runConsumerBuild(t, dir, gradleGreetingReport)
			if (err == nil) != (tc.diagnostic == "") || !strings.Contains(string(out), tc.diagnostic) {
				t.Fatalf("report check: %v: %s", err, out)
			}
		})
	}
}

// Android and the Java service use identical 9.8.1 wrapper inputs.
// The properties pin both the distribution URL and its ZIP digest.
func gradle981Wrapper(t *testing.T, files map[string]string) {
	t.Helper()
	for path, want := range map[string]string{
		"gradlew":                                  "a5a5c199ba02189ae8c46a334223371a20599d9c298ef65e7540ede4a3f72d59",
		"gradle/wrapper/gradle-wrapper.jar":        "3b8a25775a69158b5ad2b1d17a80a88dc7b40a352a73eb27d06c612a7ce68e98",
		"gradle/wrapper/gradle-wrapper.properties": "b9c24447093e4fab2b1f37bfb461d2a1eb14157a4808dff50e0f954801a8f8f1",
	} {
		files[path] = gradleBlob(t, "e2e/fixtures/android-pr/shared/"+path)
		if fmt.Sprintf("%x", sha256.Sum256([]byte(files[path]))) != want {
			t.Fatalf("unexpected Gradle 9.8.1 wrapper input %s", path)
		}
	}
}

func gradlePR(t *testing.T, files, head map[string]string) string {
	t.Helper()
	const root = "blackbox/fixtures/gradle-hello/"
	const jar = "gradle/wrapper/gradle-wrapper.jar"
	const properties = "gradle/wrapper/gradle-wrapper.properties"
	for _, path := range []string{"gradlew", jar, properties} {
		files[path] = gradleBlob(t, root+path)
	}
	want := strings.TrimSpace(gradleBlob(t, root+jar+".sha256"))
	if fmt.Sprintf("%x  gradle-wrapper.jar", sha256.Sum256([]byte(files[jar]))) != want {
		t.Fatal("Gradle wrapper JAR checksum mismatch")
	}
	if !regexp.MustCompile(`(?m)^distributionUrl=https\\://services\.gradle\.org/distributions/gradle-\d+\.\d+\.\d+-bin\.zip$`).MatchString(files[properties]) ||
		!regexp.MustCompile(`(?m)^distributionSha256Sum=[a-f0-9]{64}$`).MatchString(files[properties]) {
		t.Fatal("expected a versioned Gradle distribution with SHA-256 verification")
	}
	gradleGreetingProject(t, files, head, "hello-gradle")

	// Overlays do not carry executable bits. A green NO-SOURCE test task
	// or a skipped greeting must not qualify the reviewed revision.
	return `javac -version | grep -E '^javac 25([.]|$)'
bash gradlew --no-daemon clean test build
` + gradleGreetingReport
}

const gradleGreetingReport = junitChecker + `suite=org.example.fixture.GreetingTest
java CheckSuite.java "build/test-results/test/TEST-${suite}.xml" "$suite" 'greetsTheWorld()' 'greetsByName()' 'greetsTheWorldForABlankName()'`

func gradleGreetingProject(t *testing.T, files, head map[string]string, name string) {
	t.Helper()
	files["nanolinter.toml"] = gradleBlob(t, "examples/gradle-app/nanolinter.toml")
	files["settings.gradle.kts"] = fmt.Sprintf("rootProject.name = %q\n", name)
	files["build.gradle.kts"] = `plugins { id("java-library") }

java {
    toolchain { languageVersion = JavaLanguageVersion.of(25) }
}

repositories { mavenCentral() }

dependencies {
    testImplementation(platform("org.junit:junit-bom:5.13.4"))
    testImplementation("org.junit.jupiter:junit-jupiter")
    testRuntimeOnly("org.junit.platform:junit-platform-launcher")
}

tasks.test { useJUnitPlatform() }
`
	javaGreetingPR(head, "", "org.example.fixture")

}

// Distribution and JUnit resolution belong to the hosted job.
func checkGradlePR(t *testing.T, spec live.Scenario, steps []consumerPRStep) {
	t.Helper()
	if len(steps) != 3 || steps[1].Uses != "actions/setup-java@be666c2fcd27ec809703dec50e508c2fdc7f6654" ||
		steps[1].With["distribution"] != "temurin" || steps[1].With["java-version"] != "25" ||
		!strings.Contains(steps[2].Run, `javac -version | grep -E '^javac 25([.]|$)'
bash gradlew --no-daemon clean test build
`+gradleGreetingReport) {
		t.Fatal("expected pinned Temurin 25 setup and wrapper build with greeting test results")
	}
	build := string(readFixtureBytes(t, filepath.Join(spec.FixtureDir, "build.gradle.kts")))
	if !strings.Contains(build, "JavaLanguageVersion.of(25)") || !strings.Contains(build, "useJUnitPlatform()") ||
		spec.Trigger.HeadChanges["src/main/java/org/example/fixture/Greeting.java"] == "" ||
		spec.Trigger.HeadChanges["src/test/java/org/example/fixture/GreetingTest.java"] == "" {
		t.Fatal("expected a Java 25 library and JUnit tests on the PR head")
	}
	checks, policy, ok := strings.Cut(spec.Trigger.Overlays["nanolinter.toml"], "[policy]")
	if !ok || !strings.Contains(checks, `"sast"`) {
		t.Fatal("missing Gradle lint plan")
	}
	for _, check := range []string{"secrets", "commits", "yaml", "markdown", "shell", "java-checkstyle"} {
		if !strings.Contains(checks, `"`+check+`"`) || !strings.Contains(policy, `"`+check+`"`) {
			t.Fatalf("missing blocking Gradle check %s", check)
		}
	}
}
