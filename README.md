# laravel-go-openapi

OpenAPI 3.1 documentation for [Laravel for Go](https://go.laravel.com)
applications, generated from your code with no annotations.

The generator reads your routes and the source of their handlers. It
documents:

- the request body, from the type you pass to `r.Validate`
- query parameters, from the type you pass to `r.Query`
- responses, from each `web.JSON` call and its status, including calls made in
  helpers and middleware
- field constraints, from your request types' validation rules

A small package then serves the document, and a page that renders it, at
`/api/docs`.

> [!NOTE]
> This is an early release, built against Laravel for Go v0.2.0. Expect the
> API to change until v1.

## Requirements

- Go 1.27 or later
- `go.laravel.com` v0.2.0

## Installation

Run this from your application's root:

```sh
go get -tool github.com/emmajiugo/laravel-go-openapi/cmd/openapi
```

This adds the module to your `go.mod`, and registers the generator as a
[Go tool](https://go.dev/doc/modules/managing-dependencies#tools) that you run
with `go tool openapi`. The generator depends on `golang.org/x/tools`. Go only
compiles the packages your application imports, so that dependency never ends
up in your server binary.

## Usage

### 1. Generate the document

```sh
go tool openapi -title "My API" -out routes/openapi.json
```

The command builds your application and runs `route:list --json` to read the
routes, then analyzes the handlers' source.

| Flag | Default | Meaning |
| --- | --- | --- |
| `-dir` | `.` | Root of your application's Go module |
| `-prefix` | `/api` | Document only routes under this path |
| `-out` | `openapi.json` | File to write |
| `-title` | `API` | The API's title |
| `-version` | `1.0.0` | The API's version |

The command prints a warning for each route it can't document, such as a
route served by a closure.

### 2. Embed it

`go:embed` can't read files outside a package's directory, so embed the
document next to the file that holds it:

```go
// routes/openapi.go
package routes

import _ "embed"

//go:embed openapi.json
var OpenAPI []byte
```

### 3. Serve it

List the package in `bootstrap/app.go`:

```go
import "github.com/emmajiugo/laravel-go-openapi"

return laravel.Options{
	Packages: []laravel.Package{openapi.New(routes.OpenAPI)},
	// ...
}
```

This adds two routes. They are bare routes, so they skip your API's prefix and
middleware:

| Route | Name | Serves |
| --- | --- | --- |
| `GET /api/docs` | `openapi.docs` | A page that renders the document |
| `GET /api/docs/openapi.json` | `openapi.spec` | The document itself |

The generator never documents these two routes.

### 4. Turn the docs on

The docs are **off unless you set `OPENAPI_DOCS=true`**. A deployment that
doesn't mention the setting doesn't publish the shape of your API. When the
docs are on, anyone who can reach the server can read them, without a token.

```sh
# .env
OPENAPI_DOCS=true
```

If the embedded document isn't valid JSON, the application refuses to start.

### Scalar or Swagger UI

The page uses [Scalar](https://github.com/scalar/scalar) by default. To use
[Swagger UI](https://github.com/swagger-api/swagger-ui) instead:

```go
openapi.New(routes.OpenAPI, openapi.SwaggerUI)
```

Both pages load their scripts from jsDelivr. The versions are pinned and
checked against a Subresource Integrity hash, because a user can paste an API
token into either page to try requests.

Any other OpenAPI tool can read `/api/docs/openapi.json`, for example Postman,
Insomnia or a client generator.

## Keeping the document current

The document is generated, so it falls behind when you change the API and
forget to regenerate it. A feature test can catch that. It generates the
document and compares it with the file you serve:

```go
func TestTheOpenAPIDocumentIsCurrent(t *testing.T) {
	if testing.Short() {
		t.Skip("builds and runs the application to list its routes")
	}
	routes, err := generate.LoadRoutes(t.Context(), "../..")
	if err != nil {
		t.Fatal(err)
	}
	routes = slices.DeleteFunc(routes, func(r generate.Route) bool {
		return r.URI != "/api" && !strings.HasPrefix(r.URI, "/api/")
	})
	doc, err := generate.Generate(generate.Config{Dir: "../..", Title: "My API", Version: "1.0.0"}, routes)
	if err != nil {
		t.Fatal(err)
	}
	generated, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	served, err := os.ReadFile("../../routes/openapi.json")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(append(generated, '\n'), served) {
		t.Error("routes/openapi.json is out of date: run go tool openapi")
	}
}
```

`LoadRoutes` runs your application, which then reads your `.env`. If your
`.env` can hold production secrets, set the variables your tests pin with
`t.Setenv` before you call it.

Use the same `-title`, `-version` and `-prefix` in the test and on the
command line, or the two documents won't match.

## What the generator understands

### Handlers

| In your code | In the document |
| --- | --- |
| `r.Validate[T]()`, `r.ValidateInto(&v)`, `r.Bind[T]()` (and `ValidateIn`, `ValidateInInto`, `BindInto`) | A request body of type `T`, and a 422 response |
| `r.Query[T]()`, `r.QueryInto(&v)` | Query parameters, one per field of `T` (a slice field `status` becomes `status[]`) |
| `web.JSON(v)` | A 200 response with `v`'s type as its schema |
| `web.JSON(v).WithStatus(n)` | A response with status `n` |
| `web.Created(v)` | A 201 response with `v`'s type as its schema |
| `web.NoContent()` | A 204 response with no body |
| `web.Abort(n)`, `web.Abortf(n, ...)` | A response with status `n` and no body |
| `web.Invalid(...)`, `web.InvalidErrors(...)` | A 422 response |
| `r.BearerToken()` in middleware or a handler | The `bearerAuth` security scheme on that operation |
| A call to your own function that returns `*web.Response` | Whatever that function returns. A status passed as a constant, such as `fail(http.StatusConflict, ...)`, is documented at the call site |
| The handler's doc comment | The operation's summary (its first sentence) and description |
| The route's name | The operation ID |

The generator follows calls into the route's middleware (both struct middleware
and `web.MiddlewareFunc`), so a 401 returned by your auth middleware appears on
every route that uses it.

### Types

- It reads `json` tags. A field tagged `omitempty` or `omitzero`, or wrapped in
  `validation.Sometimes[T]`, is optional and any other field is required, unless
  the field's rules say otherwise.
- A named basic type with constants becomes an enum.
- A pointer becomes "the type or `null`".
- `time.Time` becomes a string with `format: date-time`, and `date.Date` becomes
  a string with `format: date`.
- Each named struct becomes a reusable schema under `components/schemas`.

### Validation rules

The generator reads your type's `Rules()` method:

| Rule | In the document |
| --- | --- |
| `rule.Required` | The field is required |
| `rule.Min`, `rule.Max`, `rule.Between`, `rule.Size` | `minimum` and `maximum` for numbers, `minLength` and `maxLength` for strings, `minItems` and `maxItems` for arrays, `minProperties` and `maxProperties` for maps |
| `rule.MultipleOf` | `multipleOf` |
| `rule.In` | `enum` |
| `rule.Email`, `rule.URL`, `rule.UUID` | `format` |
| `rule.Each` | The rules apply to the array's items |
| `rule.Message(r, ...)` | Applies the inner rule `r` |
| `rule.GT`, `rule.GTE`, `rule.LT`, `rule.LTE` | A note, such as "Must be greater than `low`" |
| `rule.Prohibited` inside `rule.When` | A note, such as "Must be omitted when `kind == "market"`" |
| `rule.When(cond, ...)` | The inner rules, with a note: "Required when `kind == "ladder"`" |
| A custom rule | A note, taken from the message of a type conversion such as `reject("...")`, or from the first sentence of the rule type's doc comment |

A custom rule whose `Implicit()` method returns `true` makes the field
required.

## Limits

- The generator only recognizes the patterns listed above. If a handler builds
  its response another way, some of its responses are missing from the
  document. A status computed at runtime is not documented.
- Path parameters are always strings.
- Request and response bodies are always `application/json`.
- A rule the generator doesn't recognize is left out of the document, without
  a warning.

## Contributing

Issues and pull requests are welcome. If you're unsure whether a change fits,
open an issue first to discuss it.

```sh
go test ./...                    # run the tests
go test -short ./...             # skip the test that builds the fixture app
go test ./generate -update       # rewrite the golden file after an intended change
```

The generator's tests document a small application in
`generate/testdata/app`. It is a separate Go module, as a real application
would be. When you teach the generator a new pattern:

1. Use the pattern somewhere in the fixture app.
2. Run `go test ./generate -update`.
3. Review the diff of `generate/testdata/notes.json`.
4. Add a targeted assertion to `generate/generate_test.go`.

Run `gofmt` and `go vet ./...` before you open a pull request.

## License

MIT. See [LICENSE](LICENSE).
