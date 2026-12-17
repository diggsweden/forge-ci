// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: CC0-1.0

use hello_cargo_container::serve;
use std::io;
use std::net::TcpListener;

fn main() -> io::Result<()> {
    for stream in TcpListener::bind("127.0.0.1:8080")?.incoming() {
        serve(stream?)?;
    }
    Ok(())
}
