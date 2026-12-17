// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: CC0-1.0

use hello_cargo_container::{greet, serve};
use std::io::{Read, Write};
use std::net::{Shutdown, TcpListener, TcpStream};
use std::time::Duration;

#[test]
fn greets_by_name() {
    assert_eq!(greet("you"), "Hello, you!\n");
}

#[test]
fn serves_root_and_health() {
    check_response("GET /", "200 OK", "Hello, Forge CI!\n");
    check_response("GET /health", "200 OK", "ok\n");
}

#[test]
fn refuses_unknown_paths_and_methods() {
    check_response("GET /missing", "404 Not Found", "not found\n");
    for request in ["POST /", "invalid", ""] {
        check_response(request, "405 Method Not Allowed", "method not allowed\n");
    }
}

fn check_response(request: &str, status: &str, body: &str) {
    let timeout = Duration::from_secs(5);
    let listener = TcpListener::bind("127.0.0.1:0").unwrap();
    let mut client = TcpStream::connect_timeout(&listener.local_addr().unwrap(), timeout).unwrap();
    let (server, _) = listener.accept().unwrap();
    for stream in [&client, &server] {
        stream.set_read_timeout(Some(timeout)).unwrap();
        stream.set_write_timeout(Some(timeout)).unwrap();
    }
    if !request.is_empty() {
        write!(client, "{request} HTTP/1.1\r\nHost: localhost\r\n\r\n").unwrap();
    }
    // Send EOF even for the zero-byte request, keeping the response side open.
    client.shutdown(Shutdown::Write).unwrap();
    serve(server).unwrap();
    let mut response = String::new();
    client.read_to_string(&mut response).unwrap();
    assert_eq!(
        response,
        format!(
            "HTTP/1.1 {status}\r\nContent-Length: {}\r\nConnection: close\r\n\r\n{body}",
            body.len()
        ),
        "{request:?}"
    );
}
