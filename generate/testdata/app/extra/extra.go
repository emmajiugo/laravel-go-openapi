package extra

import (
	"net/http"

	"app/notes"
	"go.laravel.com/date"
	"go.laravel.com/validation"
	"go.laravel.com/validation/rule"
	"go.laravel.com/web"
)

type Status string

const (
	Draft     Status = "draft"
	Published Status = "published"
	Default   Status = Draft // alias constant should not duplicate enum values
)

type Page[T any] struct {
	Items []T `json:"items"`
	Total int `json:"total"`
}

type Error struct {
	Code string `json:"code"`
}

type ValidationError struct {
	Detail string `json:"detail"`
}

type Timestamps struct {
	CreatedOn date.Date `json:"created_on"`
	Title     string    `json:"title"`
}

type SearchBase struct {
	Page int `json:"page"`
}

type SearchQuery struct {
	SearchBase
	Tags *[]string `json:"tags"`
}

func (q *SearchQuery) Rules() validation.Rules {
	return validation.For(q,
		rule.Field(&q.Page, rule.Required, rule.Min(1)),
	)
}

type CreateItem struct {
	Timestamps
	Title string `json:"title,omitempty"` // shadows Timestamps.Title
}

func (c *CreateItem) Rules() validation.Rules {
	return validation.For(c,
		rule.Field(&c.CreatedOn, rule.Required),
	)
}

func AuthFunc(r *web.Request, next web.Next) *web.Response {
	if r.BearerToken() == "" {
		return web.JSON(Error{Code: "unauth"}).WithStatus(http.StatusUnauthorized)
	}
	return next(r)
}

func ListNotes(r *web.Request) *web.Response {
	var q SearchQuery
	if err := r.QueryInto(&q); err != nil {
		return web.Fail(err)
	}
	return web.JSON(Page[notes.Note]{})
}

func ListAuthors(r *web.Request) *web.Response {
	return web.JSON(Page[notes.Author]{})
}

func Create(r *web.Request) *web.Response {
	var body CreateItem
	if err := r.ValidateInto(&body); err != nil {
		return web.Fail(err)
	}
	return web.Created(ValidationError{Detail: "ok"})
}

func BindItem(r *web.Request) *web.Response {
	if _, err := r.Bind[CreateItem](); err != nil {
		return web.Fail(err)
	}
	return web.JSON(Status(Draft))
}

func Index(r *web.Request) *web.Response {
	return web.JSON(Error{Code: "ok"})
}
