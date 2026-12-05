package generate_test

import (
	"bytes"
	"encoding/json"
	"flag"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/emmajiugo/laravel-go-openapi/generate"
)

var update = flag.Bool("update", false, "rewrite testdata/notes.json from the fixture app")

const fixture = "testdata/app"

func TestGenerateDocumentsTheFixtureApp(t *testing.T) {
	if testing.Short() {
		t.Skip("builds and runs the fixture app to list its routes")
	}
	// With the docs on, their routes are listed, which proves Generate leaves them out.
	t.Setenv("OPENAPI_DOCS", "true")

	routes, err := generate.LoadRoutes(t.Context(), fixture)
	if err != nil {
		t.Fatal(err)
	}
	var warnings []string
	doc, err := generate.Generate(generate.Config{
		Dir:     fixture,
		Title:   "Notes",
		Version: "1.0.0",
		Warn:    func(msg string) { warnings = append(warnings, msg) },
	}, routes)
	if err != nil {
		t.Fatal(err)
	}

	got, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	got = append(got, '\n')
	if *update {
		if err := os.WriteFile("testdata/notes.json", got, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile("testdata/notes.json")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Error("the document differs from testdata/notes.json; if the change is intended, rerun with -update and review the diff")
	}

	if len(warnings) != 1 || !strings.Contains(warnings[0], "/api/ping") {
		t.Errorf("warnings = %q, want one for the closure at /api/ping", warnings)
	}
	if doc.Paths["/api/docs"] != nil || doc.Paths["/api/docs/openapi.json"] != nil {
		t.Error("the docs' own routes are documented")
	}

	store := doc.Paths["/api/notes"]["post"]
	if store == nil {
		t.Fatal("POST /api/notes is not documented")
	}
	if store.Summary != "Creates a note." || !strings.Contains(store.Description, "Titles are unique.") {
		t.Errorf("store summary = %q, description = %q, want them from the doc comment", store.Summary, store.Description)
	}
	for status, schema := range map[string]string{
		"201": "Note",            // web.JSON(...).WithStatus(http.StatusCreated)
		"409": "Error",           // fail(http.StatusConflict, ...), a helper's status from its call site
		"401": "Error",           // the RequireToken middleware
		"422": "ValidationError", // r.Validate
	} {
		res := store.Responses[status]
		if res == nil {
			t.Errorf("store has no %s response", status)
			continue
		}
		if got := res.Content["application/json"].Schema.Ref; got != "#/components/schemas/"+schema {
			t.Errorf("store %s = %q, want %s", status, got, schema)
		}
	}
	if len(store.Security) != 1 || store.Security[0]["bearerAuth"] == nil {
		t.Errorf("store security = %v, want bearerAuth from the middleware's r.BearerToken()", store.Security)
	}

	if show := doc.Paths["/api/notes/{note}"]["get"]; show == nil || show.Responses["404"] == nil {
		t.Error("show has no 404, which web.Abort returns")
	}
	if updateOp := doc.Paths["/api/notes/{note}"]["patch"]; updateOp == nil || updateOp.Responses["404"] == nil || updateOp.Responses["422"] == nil {
		t.Errorf("update = %+v, want pointer-receiver method handler with 404 from web.Abortf and 422 from r.Validate", updateOp)
	}
	if destroyOp := doc.Paths["/api/notes/{note}"]["delete"]; destroyOp == nil || destroyOp.Responses["204"] == nil {
		t.Errorf("destroy = %+v, want value-receiver method handler with 204 from web.NoContent", destroyOp)
	}
	index := doc.Paths["/api/notes"]["get"]
	if len(index.Parameters) != 2 || index.Parameters[0].Name != "priority[]" || index.Parameters[0].Schema.Items.Ref != "#/components/schemas/Priority" {
		t.Errorf("index parameters = %+v, want priority[] and q from r.Query", index.Parameters)
	}

	schemas := doc.Components.Schemas
	if got := schemas["Priority"].Enum; !slices.Equal(got, []any{"low", "high"}) {
		t.Errorf("Priority enum = %v", got)
	}
	note := schemas["CreateNote"]
	if !slices.Equal(note.Required, []string{"title", "priority"}) {
		t.Errorf("CreateNote required = %v", note.Required)
	}
	remind := note.Properties.Get("remind_in")
	if remind.Minimum == nil || *remind.Minimum != 1 || remind.Maximum == nil || *remind.Maximum != 60 || remind.Description != "Required when `pinned`." {
		t.Errorf("remind_in = %+v, want the bounds and condition of its rule.When", remind)
	}
	if got := note.Properties.Get("body").Description; got != "A high priority note needs a body." {
		t.Errorf("body description = %q, want the custom rule's message", got)
	}
	if got := note.Properties.Get("tags").Items.Description; got != "Requires text without capital letters." {
		t.Errorf("tags items description = %q, want the custom rule's doc comment", got)
	}

	updateSchema := schemas["UpdateNote"]
	if updateSchema == nil {
		t.Fatal("UpdateNote schema is missing")
	}
	if len(updateSchema.Required) != 0 {
		t.Errorf("UpdateNote required = %v, want empty (Sometimes field is optional)", updateSchema.Required)
	}
	if title := updateSchema.Properties.Get("title"); title.Type != "string" || title.MaxLength == nil || *title.MaxLength != 120 {
		t.Errorf("UpdateNote.title = %+v, want unwrapped Sometimes[string] with maxLength 120 from rule.Message", title)
	}
	if r := updateSchema.Properties.Get("remind_in"); r.Description != "Required when `remind_in != null`." {
		t.Errorf("UpdateNote.remind_in description = %q, want condition with null", r.Description)
	}
	if meta := updateSchema.Properties.Get("meta"); meta.MaxProperties == nil || *meta.MaxProperties != 10 {
		t.Errorf("UpdateNote.meta = %+v, want maxProperties 10", meta)
	}
}

func TestGenerateEdgeCases(t *testing.T) {
	var warnings []string
	routes := []generate.Route{
		{Methods: []string{"GET"}, URI: "/api/extra/notes", Handler: "app/extra.ListNotes", Middleware: []string{"app/extra.AuthFunc"}},
		{Methods: []string{"GET"}, URI: "/api/extra/authors", Handler: "app/extra.ListAuthors"},
		{Methods: []string{"POST"}, URI: "/api/extra/items/{id?}", Handler: "app/extra.Create"},
		{Methods: []string{"PUT"}, URI: "/api/extra/bind", Handler: "app/extra.BindItem"},
		{Methods: []string{"GET"}, URI: "/api/notes-unnamed", Handler: "app/notes.Index"},
		{Methods: []string{"GET"}, URI: "/api/extra-unnamed", Handler: "app/extra.Index"},
		{Methods: nil, URI: "/api/any", Handler: "app/extra.Index"},
	}

	doc, err := generate.Generate(generate.Config{
		Dir:     fixture,
		Title:   "Extra",
		Version: "1.0.0",
		Warn:    func(msg string) { warnings = append(warnings, msg) },
	}, routes)
	if err != nil {
		t.Fatal(err)
	}

	// ANY route should warn rather than silently disappear.
	if len(warnings) != 1 || !strings.Contains(warnings[0], "/api/any") {
		t.Errorf("warnings = %q, want one for /api/any", warnings)
	}

	// MiddlewareFunc (AuthFunc) should contribute 401 and bearerAuth.
	listNotes := doc.Paths["/api/extra/notes"]["get"]
	if listNotes == nil {
		t.Fatal("GET /api/extra/notes missing")
	}
	if listNotes.Responses["401"] == nil || len(listNotes.Security) != 1 {
		t.Errorf("listNotes middleware facts missing: responses=%v security=%v", listNotes.Responses, listNotes.Security)
	}
	// QueryInto with embedded SearchBase and *[]string Tags.
	if len(listNotes.Parameters) != 2 || listNotes.Parameters[0].Name != "page" || !listNotes.Parameters[0].Required || listNotes.Parameters[1].Name != "tags[]" {
		t.Errorf("listNotes params = %+v, want required page and tags[]", listNotes.Parameters)
	}

	// Generic Page[Note] and Page[Author] must have distinct component schemas.
	if doc.Components.Schemas["PageNote"] == nil || doc.Components.Schemas["PageAuthor"] == nil {
		t.Errorf("generic schemas missing: got keys %v", doc.Components.Schemas)
	}

	// Optional path parameter {id?} should normalize to /api/extra/items/{id}.
	createOp := doc.Paths["/api/extra/items/{id}"]["post"]
	if createOp == nil {
		t.Fatal("POST /api/extra/items/{id} missing")
	}
	if len(createOp.Parameters) != 1 || createOp.Parameters[0].Name != "id" || !createOp.Parameters[0].Required {
		t.Errorf("createOp path params = %+v, want required id", createOp.Parameters)
	}
	// web.Created returns 201 and ValidateInto records body + 422 without colliding with user's ValidationError struct.
	if createOp.Responses["201"] == nil || createOp.Responses["422"] == nil {
		t.Fatalf("createOp responses = %v, want 201 and 422", createOp.Responses)
	}
	res201 := createOp.Responses["201"].Content["application/json"].Schema.Ref
	res422 := createOp.Responses["422"].Content["application/json"].Schema.Ref
	if res201 == res422 {
		t.Errorf("user ValidationError (%s) collided with framework ValidationError (%s)", res201, res422)
	}

	// Embedded struct promoted rule & date.Date format & direct field shadowing.
	createItem := doc.Components.Schemas["CreateItem"]
	if createItem == nil {
		t.Fatal("CreateItem schema missing")
	}
	if !slices.Equal(createItem.Required, []string{"created_on"}) {
		t.Errorf("CreateItem.Required = %v, want [created_on]", createItem.Required)
	}
	if got := createItem.Properties.Get("created_on"); got == nil || got.Format != "date" {
		t.Errorf("CreateItem.created_on = %+v, want format date", got)
	}

	// r.Bind records requestBody + 422, and duplicate enum alias constant is deduplicated.
	bindOp := doc.Paths["/api/extra/bind"]["put"]
	if bindOp == nil || bindOp.RequestBody == nil || bindOp.Responses["422"] == nil {
		t.Errorf("bindOp = %+v, want requestBody and 422", bindOp)
	}
	if status := doc.Components.Schemas["Status"]; status == nil || !slices.Equal(status.Enum, []any{"draft", "published"}) {
		t.Errorf("Status enum = %+v, want deduplicated [draft published]", status)
	}

	// Unnamed routes with the same handler name must get unique operationIds.
	op1 := doc.Paths["/api/notes-unnamed"]["get"].OperationID
	op2 := doc.Paths["/api/extra-unnamed"]["get"].OperationID
	if op1 == "" || op2 == "" || op1 == op2 {
		t.Errorf("unnamed operationIds = %q and %q, want distinct non-empty IDs", op1, op2)
	}
}

func TestPropertiesNilGet(t *testing.T) {
	var p *generate.Properties
	if got := p.Get("missing"); got != nil {
		t.Errorf("nil Properties.Get = %v, want nil", got)
	}
}
