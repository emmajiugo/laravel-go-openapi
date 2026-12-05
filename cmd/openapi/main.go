// Command openapi writes an OpenAPI document for the Laravel for Go application
// in the current directory:
//
//	go tool openapi -prefix /api -out openapi.json
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"

	"github.com/emmajiugo/laravel-go-openapi/generate"
)

func main() {
	dir := flag.String("dir", ".", "root of the application's Go module")
	prefix := flag.String("prefix", "/api", "document only routes under this path")
	out := flag.String("out", "openapi.json", "file to write the document to")
	title := flag.String("title", "API", "the API's title")
	version := flag.String("version", "1.0.0", "the API's version")
	flag.Parse()

	if err := run(*dir, *prefix, *out, *title, *version); err != nil {
		fmt.Fprintln(os.Stderr, "openapi:", err)
		os.Exit(1)
	}
}

func run(dir, prefix, out, title, version string) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	routes, err := generate.LoadRoutes(ctx, dir)
	if err != nil {
		return err
	}
	var documented []generate.Route
	for _, route := range routes {
		if matchPrefix(route.URI, prefix) {
			documented = append(documented, route)
		}
	}

	doc, err := generate.Generate(generate.Config{
		Dir:     dir,
		Title:   title,
		Version: version,
		Warn:    func(msg string) { fmt.Fprintln(os.Stderr, "openapi:", msg) },
	}, documented)
	if err != nil {
		return err
	}
	b, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(out, append(b, '\n'), 0o644); err != nil {
		return err
	}
	operations := 0
	for _, item := range doc.Paths {
		operations += len(item)
	}
	fmt.Fprintf(os.Stderr, "openapi: documented %d operations in %s\n", operations, out)
	return nil
}

func matchPrefix(uri, prefix string) bool {
	if prefix == "" || prefix == "/" {
		return true
	}
	p := strings.TrimRight(prefix, "/")
	return uri == p || strings.HasPrefix(uri, p+"/")
}
