// Command app is a small Laravel for Go application for the generator's tests to
// document.
package main

import (
	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/routing"
	"go.laravel.com/web"

	"github.com/emmajiugo/laravel-go-openapi"

	"app/notes"
)

func main() {
	ctrl := &notes.Controller{}
	laravel.Run(laravel.Options{
		Packages: []laravel.Package{openapi.New([]byte(`{"openapi":"3.1.0"}`))},
		Routes: laravel.Routes{
			API: func(route *routing.Router, cfg *config.Config) {
				route.Middleware(notes.RequireToken{}).Group(func(route *routing.Router) {
					route.Get("/notes", notes.Index).Name("notes.index")
					route.Post("/notes", notes.Store).Name("notes.store")
					route.Get("/notes/{note}", notes.Show).Name("notes.show")
					route.Patch("/notes/{note}", ctrl.Update).Name("notes.update")
					route.Delete("/notes/{note}", ctrl.Destroy).Name("notes.destroy")
				})
				route.Get("/ping", func(r *web.Request) *web.Response { return web.Text("pong") })
			},
		},
	})
}
