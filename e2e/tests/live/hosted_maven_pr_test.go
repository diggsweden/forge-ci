// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

//go:build live && hosted

package live_test

import (
	"path/filepath"
	"strings"
	"testing"
)

// The container UID may have no passwd entry. Use GitHub's writable HOME.
const mavenBuild = `javac -version | grep -E '^javac 25([.]|$)'
mvn --batch-mode --no-transfer-progress -Dmaven.repo.local="$HOME/.m2/repository" verify
`

// The monorepo runs from services/backend. Its unrelated ServerTest can
// satisfy failIfNoTests even if the reviewed greeting tests never ran.
const mavenVerify = mavenBuild + `module=
suite=org.example.fixture.GreetingTest
` + mavenReportCheck

const mavenReportCheck = junitChecker + `java CheckSuite.java "${module}target/surefire-reports/TEST-${suite}.xml" "$suite" greetsTheWorld greetsByName greetsTheWorldForABlankName`

func replacePRPom(t *testing.T, pom, before, after string) string {
	t.Helper()
	if strings.Count(pom, before) != 1 {
		t.Fatalf("expected exactly one %q in Maven fixture", before)
	}

	return strings.Replace(pom, before, after, 1)
}

func mavenPR(t *testing.T, family string, files, head map[string]string) (string, string) {
	t.Helper()
	fixture, module, pkg := "maven-lib", "", "se.digg.e2e"
	if family == "maven-reactor" {
		fixture, module, pkg = "maven-reactor", "library/", "org.example.fixture.reactor.library"
	}
	dir := fixturePath(t, fixture)
	pom := func(name string) string { return string(readFixtureBytes(t, filepath.Join(dir, name))) }
	files["pom.xml"] = replacePRPom(t, pom("pom.xml"), "<maven.compiler.release>21</maven.compiler.release>", "<maven.compiler.release>25</maven.compiler.release>")

	// Only the library owns tests. Inheriting failIfNoTests in the app would fail verify.
	library := files["pom.xml"]
	if module != "" {
		library = pom("library/pom.xml")
	}
	files[module+"pom.xml"] = replacePRPom(t, library, "</project>", `  <dependencies>
    <dependency>
      <groupId>org.junit.jupiter</groupId>
      <artifactId>junit-jupiter</artifactId>
      <version>5.13.4</version>
      <scope>test</scope>
    </dependency>
  </dependencies>
  <build>
    <plugins>
      <plugin>
        <artifactId>maven-surefire-plugin</artifactId>
        <version>3.5.3</version>
        <configuration><failIfNoTests>true</failIfNoTests></configuration>
      </plugin>
    </plugins>
  </build>
</project>`)
	javaGreetingPR(head, module, pkg)
	build := mavenBuild + "module=" + module + "\nsuite=" + pkg + ".GreetingTest\n" + mavenReportCheck
	if family == "maven-reactor" {
		files["app/pom.xml"] = replacePRPom(t, pom("app/pom.xml"), "</project>", `  <build>
    <plugins>
      <plugin>
        <artifactId>maven-jar-plugin</artifactId>
        <version>3.4.2</version>
        <configuration>
          <archive>
            <manifest>
              <mainClass>org.example.fixture.reactor.app.App</mainClass>
              <addClasspath>true</addClasspath>
            </manifest>
          </archive>
        </configuration>
      </plugin>
    </plugins>
  </build>
</project>`)
		head["app/src/main/java/org/example/fixture/reactor/app/App.java"] = `package org.example.fixture.reactor.app;

import org.example.fixture.reactor.library.Greeting;

public final class App {
    public static void main(String[] args) {
        System.out.println(args.length == 0 ? Greeting.greet() : Greeting.greet(args[0]));
    }
}
`
		// Exercise both manifest entries without a checkout or an explicit class path.
		build += `
run=$(mktemp -d app/target/run.XXXXXX)
cp library/target/library-*.jar app/target/app-*.jar "$run/"
cd "$run"
set -- *.jar
test "$#" -eq 2
named=$(java -jar app-*.jar Ada ignored)
test "$named" = "Hello, Ada!"
default=$(java -jar app-*.jar)
test "$default" = "Hello, world!"`
	}

	return dir, build
}

// Maven verify resolves plugins and JUnit, so the offline suite checks the rendered inputs.
func checkMavenPR(t *testing.T, family, dir, build, options string) {
	t.Helper()
	root := string(readFixtureBytes(t, filepath.Join(dir, "pom.xml")))
	library := root
	report := "module=\nsuite=se.digg.e2e.GreetingTest\n"
	if family == "monorepo" {
		report = "module=\nsuite=org.example.fixture.GreetingTest\n"
	}
	if family == "maven-reactor" {
		report = "module=library/\nsuite=org.example.fixture.reactor.library.GreetingTest\n"
		library = string(readFixtureBytes(t, filepath.Join(dir, "library/pom.xml")))
		app := string(readFixtureBytes(t, filepath.Join(dir, "app/pom.xml")))
		if !strings.Contains(app, "<mainClass>org.example.fixture.reactor.app.App</mainClass>") ||
			!strings.Contains(app, "<addClasspath>true</addClasspath>") ||
			!strings.Contains(build, "java -jar app-*.jar Ada ignored)") ||
			!strings.Contains(build, "java -jar app-*.jar)") {
			t.Fatal("expected an executable reactor app tested with and without arguments")
		}
	}
	if !strings.Contains(root, "<maven.compiler.release>25</maven.compiler.release>") ||
		!strings.Contains(library, "<failIfNoTests>true</failIfNoTests>") ||
		!strings.Contains(build, mavenBuild+report+mavenReportCheck) ||
		options != "--user 1001:0" {
		t.Fatal("expected Java 25 verification with mandatory tests and writable Maven storage")
	}
}
