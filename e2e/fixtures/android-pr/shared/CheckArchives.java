// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

import java.io.DataInputStream;
import java.io.IOException;
import java.io.OutputStream;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.zip.CRC32;
import java.util.zip.CheckedInputStream;
import java.util.zip.ZipEntry;
import java.util.zip.ZipFile;

class CheckArchives {
  private static final int DEX_MAGIC = 0x6465780a; // "dex\n"
  private static final int CLASS_MAGIC = 0xcafebabe;

  public static void main(String[] args) throws IOException {
    if (args.length == 0) {
      throw new IOException("Missing Android outputs");
    }
    for (String file : args) {
      try (var zip = new ZipFile(file)) {
        verifyContents(zip);
        if (file.endsWith(".aab")) {
          require(zip, "base/manifest/AndroidManifest.xml");
          checkMagic(zip, "base/dex/classes.dex", DEX_MAGIC);
        } else if (file.endsWith(".apk")) {
          require(zip, "AndroidManifest.xml");
          checkMagic(zip, "classes.dex", DEX_MAGIC);
        } else if (file.endsWith(".aar")) {
          require(zip, "AndroidManifest.xml");
          checkLibrary(zip);
        } else {
          throw new IOException("Unexpected Android output: " + file);
        }
      }
    }
  }

  private static void checkMagic(ZipFile zip, String name, int expected) throws IOException {
    try (var in = new DataInputStream(zip.getInputStream(require(zip, name)))) {
      if (in.readInt() != expected) {
        throw new IOException(zip.getName() + ": invalid header in " + name);
      }
    }
  }

  private static ZipEntry require(ZipFile zip, String name) throws IOException {
    ZipEntry entry = zip.getEntry(name);
    if (entry == null || entry.isDirectory() || entry.getSize() <= 0) {
      throw new IOException(zip.getName() + ": missing or empty " + name);
    }
    return entry;
  }

  // ZipFile reads the central directory but does not check payload CRCs.
  private static void verifyContents(ZipFile zip) throws IOException {
    var entries = zip.entries();
    while (entries.hasMoreElements()) {
      ZipEntry entry = entries.nextElement();
      try (var in = new CheckedInputStream(zip.getInputStream(entry), new CRC32())) {
        if (in.transferTo(OutputStream.nullOutputStream()) != entry.getSize()
            || in.getChecksum().getValue() != entry.getCrc()) {
          throw new IOException(zip.getName() + ": corrupt " + entry.getName());
        }
      }
    }
  }

  private static void checkLibrary(ZipFile aar) throws IOException {
    Path classes = Files.createTempFile("classes-", ".jar");
    try (var in = aar.getInputStream(require(aar, "classes.jar"))) {
      Files.copy(in, classes, java.nio.file.StandardCopyOption.REPLACE_EXISTING);
      try (var jar = new ZipFile(classes.toFile())) {
        verifyContents(jar);
        checkMagic(jar, "org/example/trial/hello/library/Greeter.class", CLASS_MAGIC);
      }
    } finally {
      Files.deleteIfExists(classes);
    }
  }
}
