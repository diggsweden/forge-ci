// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

//go:build live && hosted

package live_test

// Use the build JDK so neither Gradle nor Surefire needs additional XML utilities.
const junitChecker = `cat > CheckSuite.java <<'JAVA'
import java.io.File;
import javax.xml.parsers.DocumentBuilderFactory;
import javax.xml.xpath.XPathConstants;
import javax.xml.xpath.XPathFactory;

class CheckSuite {
    public static void main(String[] args) throws Exception {
        var factory = DocumentBuilderFactory.newInstance();
        factory.setFeature("http://apache.org/xml/features/disallow-doctype-decl", true);
        var root = factory.newDocumentBuilder().parse(new File(args[0])).getDocumentElement();
        var xpath = XPathFactory.newInstance().newXPath();
        String passed = "self::testsuite[@tests='3' and @skipped='0' and @errors='0' and @failures='0']"
            + " and count(testcase)=3 and not(testcase/skipped or testcase/error or testcase/failure)";
        if (args.length != 5 || !args[1].equals(root.getAttribute("name")) || !(boolean) xpath.evaluate(passed, root, XPathConstants.BOOLEAN)) {
            throw new AssertionError("Incomplete or unsuccessful suite: " + args[0]);
        }
        for (int i = 2; i < args.length; i++) {
            String owner = xpath.evaluate("testcase[@name='" + args[i] + "']/@classname", root);
            if (!args[1].equals(owner)) {
                throw new AssertionError("Missing " + args[1] + "." + args[i]);
            }
        }
    }
}
JAVA
`
