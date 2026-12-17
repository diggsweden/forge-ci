#!/usr/bin/env node
// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: CC0-1.0
console.log(require("node:fs").readFileSync(`${__dirname}/source.txt`, "utf8").trim());
