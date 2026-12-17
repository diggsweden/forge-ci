// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package org.example.fixture;

import static org.junit.jupiter.api.Assertions.assertEquals;

import java.io.IOException;
import java.net.URI;
import java.net.http.HttpClient;
import java.net.http.HttpRequest;
import java.net.http.HttpResponse;
import java.nio.file.Path;
import java.time.Duration;
import org.junit.jupiter.api.AfterAll;
import org.junit.jupiter.api.BeforeAll;
import org.junit.jupiter.api.Test;

class ServerTest {
  private static Process server;
  private static URI base;

  @BeforeAll
  static void start() throws IOException {
    String java = Path.of(System.getProperty("java.home"), "bin", "java").toString();
    ProcessBuilder builder = new ProcessBuilder(java, "-jar", System.getProperty("server.jar"));
    builder.environment().put("PORT", "0");
    server = builder.redirectError(ProcessBuilder.Redirect.INHERIT).start();
    base = URI.create("http://127.0.0.1:" + Integer.parseInt(server.inputReader().readLine()));
  }

  @AfterAll
  static void stop() {
    if (server != null) {
      server.destroyForcibly();
    }
  }

  private static void check(String path, int status, String body) throws Exception {
    var request = HttpRequest.newBuilder(base.resolve(path)).timeout(Duration.ofSeconds(5)).build();
    try (var client = HttpClient.newHttpClient()) {
      var response = client.send(request, HttpResponse.BodyHandlers.ofString());
      assertEquals(status, response.statusCode());
      assertEquals(body, response.body());
    }
  }

  @Test
  void rootGreets() throws Exception {
    check("/", 200, "Hello, world!");
  }

  @Test
  void healthIsOk() throws Exception {
    check("/health", 200, "ok");
  }

  @Test
  void otherPathsAreNotFound() throws Exception {
    check("/missing", 404, "not found");
  }
}
