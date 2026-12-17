// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

//go:build live && hosted

package live_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/diggsweden/forge-ci/e2e/internal/live"
	"gopkg.in/yaml.v3"
)

func gradleServicePR(t *testing.T, files, head map[string]string) (string, string) {
	t.Helper()
	gradleGreetingProject(t, files, head, "hello-gradle-service")
	gradle981Wrapper(t, files)
	files["nanolinter.toml"] = strings.ReplaceAll(files["nanolinter.toml"], `"java-checkstyle",`, `"java-checkstyle",
  "typos",
  "kotlin-ktlint",`)
	files["build.gradle.kts"] += `
tasks.jar {
    manifest { attributes("Main-Class" to "org.example.fixture.Server") }
}

tasks.test {
    dependsOn(tasks.jar)
    val server = tasks.jar.get().archiveFile
    systemProperty("server.jar", server.get().asFile.absolutePath)
}
`

	return fixturePath(t, "gradle-service"), `javac -version | grep -E '^javac 25([.]|$)'
export GRADLE_USER_HOME="$HOME/.gradle"
bash gradlew --no-daemon clean test build
` + gradleServiceReports
}

// A successful Gradle build alone allows NO-SOURCE and disabled tests.
const gradleServiceReports = gradleGreetingReport + `
suite=org.example.fixture.ServerTest
java CheckSuite.java "build/test-results/test/TEST-${suite}.xml" "$suite" 'rootGreets()' 'healthIsOk()' 'otherPathsAreNotFound()'`

func checkGradleServicePR(t *testing.T, spec live.Scenario, build consumerPRJob) {
	t.Helper()
	if build.Container["image"] != pinnedImage(t, "MAVEN_IMAGE") || build.Container["options"] != "--user 1001:0" ||
		len(build.Steps) != 2 || !strings.HasPrefix(build.Steps[1].Run, `javac -version | grep -E '^javac 25([.]|$)'`+"\n") ||
		!strings.Contains(build.Steps[1].Run, "bash gradlew --no-daemon clean test build\n"+gradleServiceReports) {
		t.Fatal("expected pinned Java 25 container, wrapper build and both suite checks")
	}
	if missing := missingServiceCheck(spec.Trigger.Overlays["nanolinter.toml"]); missing != "" {
		t.Fatalf("missing blocking service check %s", missing)
	}
	properties := string(readFixtureBytes(t, filepath.Join(spec.FixtureDir, "gradle/wrapper/gradle-wrapper.properties")))
	if !strings.Contains(properties, "/gradle-9.8.1-bin.zip") {
		t.Fatal("expected the historical Gradle 9.8.1 distribution")
	}
	script := string(readFixtureBytes(t, filepath.Join(spec.FixtureDir, "build.gradle.kts")))
	test := string(readFixtureBytes(t, filepath.Join(spec.FixtureDir, "src/test/java/org/example/fixture/ServerTest.java")))
	if !strings.Contains(script, `"Main-Class" to "org.example.fixture.Server"`) ||
		!strings.Contains(test, `"-jar", System.getProperty("server.jar")`) {
		t.Fatal("expected routes tested against the executable server jar")
	}
}

func missingServiceCheck(config string) string {
	checks, policy, ok := strings.Cut(config, "[policy]")
	for _, check := range []string{`"secrets"`, `"commits"`, `"typos"`, `"yaml"`, `"markdown"`, `"shell"`, `"java-checkstyle"`, `"kotlin-ktlint"`} {
		if !ok || !strings.Contains(checks, check) || !strings.Contains(policy, check) {
			return check
		}
	}

	return ""
}

func TestOfflineGradleServiceReports(t *testing.T) {
	t.Setenv("FORGE_CI_E2E_MAVEN_IMAGE", "example.invalid/java@sha256:"+strings.Repeat("b", 64))
	files, head := map[string]string{}, map[string]string{}
	fixture, script := gradleServicePR(t, files, head)
	spec := live.Scenario{FixtureDir: fixture, Trigger: live.Trigger{
		Kind: live.TriggerPR, Branch: hostedDevelopment, BaseBranch: "main", Overlays: files, HeadChanges: head,
	}}
	_, spec.FixtureDir = live.OfflinePRTrees(t, spec)
	var jobs map[string]consumerPRJob
	job := consumerBuildJob(t, "build", "gradle-service", "MAVEN_IMAGE", "", script)
	if err := yaml.Unmarshal([]byte(job), &jobs); err != nil {
		t.Fatal(err)
	}
	checkGradleServicePR(t, spec, jobs["build"])
	checks, policy, _ := strings.Cut(files["nanolinter.toml"], "[policy]")
	for _, check := range []string{`"typos"`, `"commits"`, `"shell"`} {
		if missingServiceCheck(checks+"[policy]"+strings.Replace(policy, check+",", "", 1)) != check {
			t.Fatalf("accepted advisory-only %s check", check)
		}
	}

	if _, err := exec.LookPath("javac"); err != nil {
		t.Skip("requires a JDK for the Gradle report check")
	}
	dir := spec.FixtureDir
	reports := filepath.Join(dir, "build/test-results/test")
	if err := os.MkdirAll(reports, 0o700); err != nil {
		t.Fatal(err)
	}
	write := func(suite, methods, counts, output string) {
		t.Helper()
		var xml strings.Builder
		class := "org.example.fixture." + suite
		xml.WriteString(`<testsuite name="` + class + `" tests="3" ` + counts + `>`)
		for _, method := range strings.Fields(methods) {
			xml.WriteString("\n<testcase name=\"" + method + "()\" classname=\"" + class + "\"/>")
		}
		xml.WriteString(output + "</testsuite>")
		if err := os.WriteFile(filepath.Join(reports, "TEST-org.example.fixture."+suite+".xml"), []byte(xml.String()), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	const greetings = "greetsTheWorld greetsByName greetsTheWorldForABlankName"
	const routes = "rootGreets healthIsOk otherPathsAreNotFound"
	const zeroCounts = `skipped="0" failures="0" errors="0"`
	write("GreetingTest", greetings, zeroCounts, "")
	if _, err := runConsumerBuild(t, dir, gradleServiceReports); err == nil {
		t.Fatal("accepted missing server suite")
	}
	write("ServerTest", routes, zeroCounts, "")
	if out, err := runConsumerBuild(t, dir, gradleServiceReports); err != nil {
		t.Fatalf("complete reports: %v: %s", err, out)
	}
	for suite, methods := range map[string]string{"GreetingTest": greetings, "ServerTest": routes} {
		for _, attr := range []string{"skipped", "failures", "errors"} {
			write(suite, methods, strings.Replace(zeroCounts, attr+`="0"`, attr+`="1"`, 1), "")
			if _, err := runConsumerBuild(t, dir, gradleServiceReports); err == nil {
				t.Fatalf("accepted nonzero %s in %s", attr, suite)
			}
		}
		write(suite, methods, zeroCounts, "")
	}
	const missingHealth = "rootGreets unrelated otherPathsAreNotFound"
	write("ServerTest", missingHealth, zeroCounts, "")
	if _, err := runConsumerBuild(t, dir, gradleServiceReports); err == nil {
		t.Fatal("accepted missing health test")
	}
	write("ServerTest", missingHealth, zeroCounts, `<system-out><![CDATA[<testcase name="healthIsOk()"/>]]></system-out>`)
	if out, err := runConsumerBuild(t, dir, gradleServiceReports); err == nil || !strings.Contains(string(out), "Missing org.example.fixture.ServerTest.healthIsOk()") {
		t.Fatalf("health test printed in system-out: %v: %s", err, out)
	}
}
