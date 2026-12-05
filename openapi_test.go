package openapi_test

import (
	"testing"

	laravel "go.laravel.com"
	"go.laravel.com/laraveltest"

	"github.com/emmajiugo/laravel-go-openapi"
)

const spec = `{"openapi":"3.1.0","info":{"title":"Notes <API>","version":"1.0.0"},"paths":{}}`

func newApp(t testing.TB, docs *openapi.Docs, with ...laraveltest.Option) *laraveltest.Client {
	t.Helper()

	with = append([]laraveltest.Option{laraveltest.Env(map[string]string{"OPENAPI_DOCS": "true"})}, with...)
	return laraveltest.New(t, laravel.Options{
		Packages: []laravel.Package{docs},
	}, with...)
}

func TestTheDocsServeScalarAndTheDocument(t *testing.T) {
	client := newApp(t, openapi.New([]byte(spec)))

	client.Get("/api/docs").AssertOK().
		AssertSee("<title>Notes &lt;API&gt;</title>").
		AssertSee("Scalar.createApiReference")
	client.Get("/api/docs/openapi.json").AssertOK().AssertJSONPath("info.title", "Notes <API>")
}

func TestTheDocsCanServeSwaggerUI(t *testing.T) {
	client := newApp(t, openapi.New([]byte(spec), openapi.SwaggerUI))

	client.Get("/api/docs").AssertOK().AssertSee("SwaggerUIBundle")
}

func TestTheDocsAreOffByDefault(t *testing.T) {
	client := newApp(t, openapi.New([]byte(spec)), laraveltest.Env(map[string]string{"OPENAPI_DOCS": ""}))

	client.Get("/api/docs").AssertNotFound()
	client.Get("/api/docs/openapi.json").AssertNotFound()
}

func TestTheDocsDefaultTitleToAPI(t *testing.T) {
	client := newApp(t, openapi.New([]byte(`{"openapi":"3.1.0","paths":{}}`)))

	client.Get("/api/docs").AssertOK().AssertSee("<title>API</title>")
}

func TestTheDocsRejectInvalidSpecAndUnknownUI(t *testing.T) {
	cases := []struct {
		name string
		docs *openapi.Docs
	}{
		{name: "invalid JSON", docs: openapi.New([]byte("not json"))},
		{name: "null JSON", docs: openapi.New([]byte("null"))},
		{name: "unknown UI", docs: openapi.New([]byte(spec), openapi.UI(99))},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			app, err := laravel.New(laravel.Options{
				Packages: []laravel.Package{tc.docs},
			})
			if app != nil {
				_ = app.Close()
			}
			if err == nil {
				t.Fatalf("expected error for %s, got nil", tc.name)
			}
		})
	}
}
