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
)

func TestOfflineMavenGreetingReport(t *testing.T) {
	if _, err := exec.LookPath("javac"); err != nil {
		t.Skip("requires a JDK for the Surefire report check")
	}
	const suite = "org.example.fixture.GreetingTest"
	const valid = `<testsuite name="` + suite + `" tests="3" errors="0" failures="0" skipped="0">
  <testcase name="greetsTheWorld" classname="` + suite + `"/>
  <testcase name="greetsByName" classname="` + suite + `"/>
  <testcase name="greetsTheWorldForABlankName" classname="` + suite + `"/>
</testsuite>`
	const rejected = "Incomplete or unsuccessful suite"
	for name, tc := range map[string]struct{ report, diagnostic string }{
		"valid":       {valid, ""},
		"missing":     {"", "FileNotFoundException"},
		"truncated":   {strings.TrimSuffix(valid, "</testsuite>"), "SAXParseException"},
		"wrong suite": {strings.ReplaceAll(valid, "GreetingTest", "ServerTest"), rejected},
		"incomplete":  {strings.Replace(valid, `tests="3"`, `tests="2"`, 1), rejected},
		"duplicate":   {strings.Replace(valid, "greetsByName", "greetsTheWorld", 1), "Missing " + suite + ".greetsByName"},
		"skipped":     {strings.Replace(valid, `skipped="0"`, `skipped="1"`, 1), rejected},
		"skip marker": {strings.Replace(valid, "/>", "><skipped/></testcase>", 1), rejected},
		"system-out": {strings.Replace(valid, `<testcase name="greetsByName" classname="`+suite+`"/>`,
			`<testcase name="unrelated" classname="`+suite+`"/>
  <system-out><![CDATA[<testcase name="greetsByName" classname="`+suite+`"/>]]></system-out>`, 1), "Missing " + suite + ".greetsByName"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			reports := filepath.Join(dir, "target/surefire-reports")
			if err := os.MkdirAll(reports, 0o700); err != nil {
				t.Fatal(err)
			}
			if tc.report != "" {
				if err := os.WriteFile(filepath.Join(reports, "TEST-"+suite+".xml"), []byte(tc.report), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			out, err := runConsumerBuild(t, dir, "module=\nsuite="+suite+"\n"+mavenReportCheck)
			if (err == nil) != (tc.diagnostic == "") || !strings.Contains(string(out), tc.diagnostic) {
				t.Fatalf("report check: %v: %s", err, out)
			}
		})
	}
}
