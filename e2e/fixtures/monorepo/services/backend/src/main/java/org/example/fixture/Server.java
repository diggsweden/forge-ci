// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package org.example.fixture;

final class Server {
  record Response(int status, String body) {}

  static Response respond(String path) {
    return switch (path) {
      case "/" -> new Response(200, Greeting.greet());
      case "/health" -> new Response(200, "ok");
      default -> new Response(404, "not found");
    };
  }
}
