// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: CC0-1.0

package main

import (
	"flag"
	"fmt"
	"html/template"
	"net/http"
)

var greetingTemplate = template.Must(template.New("greeting").Parse("Hello from {{.}}!\n"))

func main() {
	flag.Parse()
	fmt.Println(greeting(flag.Arg(0)))
}

func routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_ = greetingTemplate.Execute(w, serviceName)
	})
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprintln(w, "ok")
	})
	return mux
}
