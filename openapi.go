// Package openapi serves a Laravel for Go application's OpenAPI document, and a
// page that renders it, at /api/docs. Write the document with the openapi
// command, embed it in the application, and install the docs in bootstrap/app.go:
//
//	//go:embed openapi.json
//	var spec []byte
//
//	Packages: []laravel.Package{openapi.New(spec)},
//
// The page is Scalar. Pass SwaggerUI to New for Swagger UI instead.
//
// The docs are off unless OPENAPI_DOCS=true, so a production deployment that
// never mentions them does not publish its API's shape. When on, they are public.
package openapi

import (
	"cmp"
	"encoding/json"
	"fmt"
	"html"
	"strings"

	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/routing"
	"go.laravel.com/web"
)

// The names of the docs' routes.
const (
	DocsRoute = "openapi.docs"
	SpecRoute = "openapi.spec"
)

const docsPath = "/api/docs"

// UI is the page that renders the document.
type UI int

const (
	Scalar UI = iota
	SwaggerUI
)

// Docs serves an API's documentation. Install it with laravel.Options.Packages.
type Docs struct {
	spec []byte
	ui   UI
	page string
}

// New returns the docs for spec, an OpenAPI document the openapi command wrote,
// rendered with Scalar unless ui names another page.
func New(spec []byte, ui ...UI) *Docs {
	d := &Docs{spec: spec}
	if len(ui) > 0 {
		d.ui = ui[0]
	}
	return d
}

// Register adds the docs' routes as bare routes, outside the API's prefix and
// middleware, so reading them needs no token and they are not part of the API.
func (d *Docs) Register(app *laravel.Registrar) error {
	page, ok := pages[d.ui]
	if !ok {
		return fmt.Errorf("openapi: unknown UI %d", d.ui)
	}
	var doc *struct {
		Info struct {
			Title string `json:"title"`
		} `json:"info"`
	}
	if err := json.Unmarshal(d.spec, &doc); err != nil {
		return fmt.Errorf("the OpenAPI document is not JSON, so regenerate it with the openapi command: %w", err)
	}
	if doc == nil {
		return fmt.Errorf("the OpenAPI document must be a JSON object, so regenerate it with the openapi command")
	}
	if !app.Env().Bool("OPENAPI_DOCS", false) {
		return nil
	}
	d.page = strings.Replace(page, "%s", html.EscapeString(cmp.Or(doc.Info.Title, "API")), 1)

	app.Bare(func(route *routing.Router, cfg *config.Config) {
		route.Get(docsPath, d.Show).Name(DocsRoute)
		route.Get(docsPath+"/openapi.json", d.Spec).Name(SpecRoute)
	})
	return nil
}

// Show renders the document.
func (d *Docs) Show(r *web.Request) *web.Response {
	return web.HTML(d.page)
}

// Spec returns the document itself, for clients and code generators.
func (d *Docs) Spec(r *web.Request) *web.Response {
	return web.JSON(json.RawMessage(d.spec))
}

// The scripts are pinned and checked against their hashes because either page can
// be handed an API token to try requests with.
var pages = map[UI]string{
	Scalar: `<!doctype html>
<html>
<head>
	<meta charset="utf-8">
	<meta name="viewport" content="width=device-width, initial-scale=1">
	<title>%s</title>
</head>
<body>
	<div id="app"></div>
	<script src="https://cdn.jsdelivr.net/npm/@scalar/api-reference@1.87.0/dist/browser/standalone.js"
		integrity="sha384-+sgZYb2eSTs2GLw3iFI0qYbCoogQntMNTpDj7r+JdL53zyrzVGjlh2zhF9SPmc7M"
		crossorigin="anonymous"></script>
	<script>Scalar.createApiReference('#app', { url: '` + docsPath + `/openapi.json' })</script>
</body>
</html>
`,
	SwaggerUI: `<!doctype html>
<html>
<head>
	<meta charset="utf-8">
	<meta name="viewport" content="width=device-width, initial-scale=1">
	<title>%s</title>
	<link rel="stylesheet" href="https://cdn.jsdelivr.net/npm/swagger-ui-dist@5.36.0/swagger-ui.css"
		integrity="sha384-z/AtSaOHGn5MJ5auAHXUypohywlIWLBZo1jeGmhdpVIbCnFhxAH92cwdV41oyINc"
		crossorigin="anonymous">
</head>
<body>
	<div id="swagger-ui"></div>
	<script src="https://cdn.jsdelivr.net/npm/swagger-ui-dist@5.36.0/swagger-ui-bundle.js"
		integrity="sha384-fUpRgC19yPykTqzdrUbdAg8NTiu16NEKf9U12J+IJWCg8/1mEI8f2+PEIz60Wyd+"
		crossorigin="anonymous"></script>
	<script>SwaggerUIBundle({ url: '` + docsPath + `/openapi.json', dom_id: '#swagger-ui' })</script>
</body>
</html>
`,
}
