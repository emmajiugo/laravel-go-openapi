package notes

import (
	"context"
	"net/http"
	"strings"

	"go.laravel.com/validation"
	"go.laravel.com/validation/rule"
	"go.laravel.com/web"
)

type Priority string

const (
	Low  Priority = "low"
	High Priority = "high"
)

type CreateNote struct {
	Title    string   `json:"title"`
	Body     string   `json:"body,omitempty"`
	Priority Priority `json:"priority"`
	Pinned   bool     `json:"pinned,omitempty"`
	RemindIn int      `json:"remind_in,omitempty"`
	Tags     []string `json:"tags,omitempty"`
}

type UpdateNote struct {
	Title    validation.Sometimes[string] `json:"title"`
	RemindIn *int                         `json:"remind_in,omitempty"`
	Meta     map[string]string            `json:"meta,omitempty"`
}

func (n *UpdateNote) Rules() validation.Rules {
	return validation.For(n,
		rule.Field(&n.Title, rule.Message(rule.Max(120), "Title is too long.")),
		rule.Field(&n.RemindIn, rule.When(n.RemindIn != nil, rule.Required, rule.Between(1, 60))),
		rule.Field(&n.Meta, rule.Max(10)),
	)
}

func (n *CreateNote) Rules() validation.Rules {
	return validation.For(n,
		rule.Field(&n.Title, rule.Required, rule.Max(120)),
		rule.Field(&n.Priority, rule.Required, rule.In(Low, High)),
		rule.Field(&n.RemindIn, rule.When(n.Pinned, rule.Required, rule.Between(1, 60))),
		rule.Field(&n.Tags, rule.Each(lowercase{})),
		rule.Field(&n.Body, rule.When(n.Priority == High && n.Body == "", reject("A high priority note needs a body."))),
	)
}

type reject string

func (m reject) Validate(_ context.Context, f validation.Field) error { return f.Fail(string(m)) }
func (reject) Implicit() bool                                         { return true }

// lowercase requires text without capital letters. It keeps tags matching however
// they were typed.
type lowercase struct{}

func (lowercase) Validate(_ context.Context, f validation.Field) error {
	if s := f.String(); s != strings.ToLower(s) {
		return f.Fail("The :attribute field must be lowercase.")
	}
	return nil
}

type Filters struct {
	Priority []Priority `json:"priority"`
	Query    string     `json:"q"`
}

type Note struct {
	ID       string   `json:"id"`
	Title    string   `json:"title"`
	Priority Priority `json:"priority"`
	Tags     []string `json:"tags"`
	Author   *Author  `json:"author"`
}

type Author struct {
	Name string `json:"name"`
}

type Error struct {
	Error string `json:"error"`
}

// Index lists notes, optionally only those of the given priorities.
func Index(r *web.Request) *web.Response {
	if _, err := r.Query[Filters](); err != nil {
		return web.Fail(err)
	}
	return web.JSON([]Note{})
}

// Store creates a note.
//
// Titles are unique.
func Store(r *web.Request) *web.Response {
	n, err := r.Validate[CreateNote]()
	if err != nil {
		return web.Fail(err)
	}
	if n.Title == "taken" {
		return fail(http.StatusConflict, "a note with that title exists")
	}
	return web.JSON(Note{ID: "2", Title: n.Title, Priority: n.Priority}).WithStatus(http.StatusCreated)
}

// Show returns one note.
func Show(r *web.Request) *web.Response {
	if r.PathValue("note") != "1" {
		return web.Abort(http.StatusNotFound)
	}
	return web.JSON(Note{ID: "1"})
}

type Controller struct{}

// Update edits an existing note.
func (c *Controller) Update(r *web.Request) *web.Response {
	if _, err := r.Validate[UpdateNote](); err != nil {
		return web.Fail(err)
	}
	if r.PathValue("note") != "1" {
		return web.Abortf(http.StatusNotFound, "note %s not found", r.PathValue("note"))
	}
	return web.JSON(Note{ID: "1"})
}

// Destroy deletes a note.
func (Controller) Destroy(r *web.Request) *web.Response {
	if r.PathValue("note") != "1" {
		return web.Abort(http.StatusNotFound)
	}
	return web.NoContent()
}

func fail(status int, msg string) *web.Response {
	return web.JSON(Error{Error: msg}).WithStatus(status)
}

type RequireToken struct{}

func (RequireToken) Handle(r *web.Request, next web.Next) *web.Response {
	if r.BearerToken() != "secret" {
		return fail(http.StatusUnauthorized, "unauthorized")
	}
	return next(r)
}
