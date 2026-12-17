// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

import java.nio.file.Files;
import java.nio.file.Path;
import java.util.HashSet;
import java.util.Set;
import javax.xml.parsers.DocumentBuilderFactory;
import org.w3c.dom.Element;

class CheckReports {
  public static void main(String[] args) throws Exception {
    if (args.length != 2) {
      throw new IllegalArgumentException("Expected debug and release reports");
    }
    check(Path.of(args[0]), "debug");
    check(Path.of(args[1]), "release");
  }

  private static void check(Path report, String variant) throws Exception {
    if (!Files.isRegularFile(report)) {
      fail(variant, "missing report");
    }
    var factory = DocumentBuilderFactory.newInstance();
    factory.setFeature("http://apache.org/xml/features/disallow-doctype-decl", true);
    var suite = factory.newDocumentBuilder().parse(report.toFile()).getDocumentElement();
    String filename = report.getFileName().toString();
    String expected = filename.substring("TEST-".length(), filename.length() - ".xml".length());
    if (!suite.getTagName().equals("testsuite") || !suite.getAttribute("name").equals(expected)) {
      fail(variant, "wrong suite");
    }
    if (!suite.getAttribute("tests").equals("2")
        || !suite.getAttribute("skipped").equals("0")
        || !suite.getAttribute("failures").equals("0")
        || !suite.getAttribute("errors").equals("0")) {
      fail(variant, "wrong counts");
    }
    var remaining = new HashSet<>(Set.of("trimsNames", "handlesMissingNames"));
    var children = suite.getChildNodes();
    for (int i = 0; i < children.getLength(); i++) {
      if (children.item(i) instanceof Element test && test.getTagName().equals("testcase")) {
        if (!test.getAttribute("classname").equals(expected)
            || !remaining.remove(test.getAttribute("name"))
            || test.getElementsByTagName("skipped").getLength() != 0
            || test.getElementsByTagName("failure").getLength() != 0
            || test.getElementsByTagName("error").getLength() != 0) {
          fail(variant, "invalid testcase");
        }
      }
    }
    if (!remaining.isEmpty()) {
      fail(variant, "missing testcase");
    }
  }

  private static void fail(String variant, String reason) {
    System.out.println("::error::Android " + variant + " " + reason);
    System.exit(1);
  }
}
