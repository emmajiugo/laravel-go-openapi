// Package generate writes an OpenAPI 3.1 document for a Laravel for Go
// application from its routes and the source of their handlers. It reads source
// code, so it belongs in the openapi command, never in an application's binary.
//
// Nothing is annotated. The request body is the type a handler passes to
// r.Validate, query parameters come from r.Query, responses from each web.JSON
// call and its WithStatus, including those made by helpers and middleware the
// handler goes through, and field constraints from the type's Rules method.
package generate

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"maps"
	"net/http"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/tools/go/packages"

	"github.com/emmajiugo/laravel-go-openapi"
)

// Route is one row of the application's `route:list --json` output.
type Route struct {
	Methods    []string `json:"methods"`
	URI        string   `json:"uri"`
	Name       string   `json:"name"`
	Handler    string   `json:"handler"`
	Middleware []string `json:"middleware"`
}

// Config describes the application being documented.
type Config struct {
	// Dir is the root of the application's Go module.
	Dir     string
	Title   string
	Version string
	// Warn, when set, is told about each route the generator cannot document,
	// such as one served by a closure.
	Warn func(msg string)
}

// LoadRoutes asks the application in dir for its routes. Routes are only known
// once the application has registered them, so this runs it rather than reading
// the routes file.
func LoadRoutes(ctx context.Context, dir string) ([]Route, error) {
	cmd := exec.CommandContext(ctx, "go", "run", ".", "route:list", "--json")
	cmd.Dir = dir
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		if msg := bytes.TrimSpace(stderr.Bytes()); len(msg) > 0 {
			return nil, fmt.Errorf("route:list: %w\n%s", err, msg)
		}
		return nil, fmt.Errorf("route:list: %w", err)
	}
	var routes []Route
	if err := json.Unmarshal(out, &routes); err != nil {
		return nil, fmt.Errorf("decode route:list output: %w", err)
	}
	return routes, nil
}

// Generate documents routes from the source in cfg.Dir.
func Generate(cfg Config, routes []Route) (*Document, error) {
	prog, err := load(cfg.Dir)
	if err != nil {
		return nil, err
	}
	g := &generator{
		prog:       prog,
		components: map[string]*Schema{},
		names:      map[string]string{},
		taken:      map[string]string{},
		opIDs:      map[string]bool{},
		warn:       cfg.Warn,
	}
	doc := &Document{
		OpenAPI: "3.1.0",
		Info:    Info{Title: cfg.Title, Version: cfg.Version},
		Paths:   map[string]PathItem{},
	}
	for _, route := range routes {
		// The framework's own routes, such as the fallback, are not the API.
		if strings.HasPrefix(route.Handler, "go.laravel.com") {
			continue
		}
		// Nor are the docs that serve this document.
		if route.Name == openapi.DocsRoute || route.Name == openapi.SpecRoute {
			continue
		}
		if len(route.Methods) == 0 {
			if g.warn != nil {
				g.warn(fmt.Sprintf("ANY %s: route accepts any HTTP method and cannot be documented", route.URI))
			}
			continue
		}
		methods := slices.DeleteFunc(slices.Clone(route.Methods), func(m string) bool { return m == http.MethodHead })
		for _, method := range methods {
			op := g.operation(route, method, len(methods) > 1)
			if op == nil {
				break
			}
			path := pathParam.ReplaceAllString(route.URI, "{$1}")
			if doc.Paths[path] == nil {
				doc.Paths[path] = PathItem{}
			}
			doc.Paths[path][strings.ToLower(method)] = op
		}
	}
	doc.Components.Schemas = g.components
	if g.bearer {
		doc.Components.SecuritySchemes = map[string]*SecurityScheme{bearerAuth: {Type: "http", Scheme: "bearer"}}
	}
	return doc, nil
}

// pathParam matches a route parameter, including a model binding column
// ({post:slug}) or a catch-all ({path...}), neither of which OpenAPI spells.
var pathParam = regexp.MustCompile(`\{([A-Za-z_][A-Za-z0-9_]*)(?::[^}?]*)?(?:\?|\.\.\.)?\}`)

type generator struct {
	prog       *program
	components map[string]*Schema
	names      map[string]string // type → component name
	taken      map[string]string // component name → type
	opIDs      map[string]bool   // operationId values already used
	bearer     bool              // some operation needs a bearer token
	warn       func(string)
}

const bearerAuth = "bearerAuth"

func (g *generator) operation(route Route, method string, multiMethod bool) *Operation {
	src := g.prog.lookup(route.Handler)
	if src == nil {
		if g.warn != nil {
			g.warn(fmt.Sprintf("%s %s: cannot find handler %s in the source", strings.Join(route.Methods, "|"), route.URI, route.Handler))
		}
		return nil
	}

	f := &facts{responses: map[int][]types.Type{}, seen: map[string]bool{}}
	for _, mw := range route.Middleware {
		if handle := g.prog.method(mw, "Handle"); handle != nil {
			g.collect(f, handle, nil, 0)
		} else if fn := g.prog.lookup(mw); fn != nil {
			g.collect(f, fn, nil, 0)
		}
	}
	g.collect(f, src, nil, 0)

	opID := g.operationID(route.Name, src.fn, method, multiMethod)
	op := &Operation{
		OperationID: opID,
		Tags:        []string{src.fn.Pkg().Name()},
		Responses:   map[string]*Response{},
	}
	op.Summary, op.Description = summarize(src.fn.Name(), cleanDoc(src.decl.Doc))
	if f.bearer {
		op.Security = []map[string][]string{{bearerAuth: {}}}
		g.bearer = true
	}

	for _, m := range pathParam.FindAllStringSubmatch(route.URI, -1) {
		op.Parameters = append(op.Parameters, &Parameter{Name: m[1], In: "path", Required: true, Schema: &Schema{Type: "string"}})
	}
	if f.query != nil {
		op.Parameters = append(op.Parameters, g.queryParameters(f.query)...)
	}
	if f.body != nil {
		op.RequestBody = &RequestBody{Required: true, Content: jsonContent(g.schema(f.body))}
	}

	for _, status := range slices.Sorted(maps.Keys(f.responses)) {
		bodies := f.responses[status]
		res := &Response{Description: http.StatusText(status)}
		var schemas []*Schema
		for _, t := range bodies {
			if t != nil {
				schemas = append(schemas, g.schema(t))
			}
		}
		if status == http.StatusUnprocessableEntity && f.validates {
			schemas = append(schemas, g.validationError())
		}
		switch len(schemas) {
		case 0:
		case 1:
			res.Content = jsonContent(schemas[0])
		default:
			res.Content = jsonContent(&Schema{OneOf: schemas})
		}
		op.Responses[strconv.Itoa(status)] = res
	}
	if f.validates && op.Responses[strconv.Itoa(http.StatusUnprocessableEntity)] == nil {
		op.Responses[strconv.Itoa(http.StatusUnprocessableEntity)] = &Response{
			Description: http.StatusText(http.StatusUnprocessableEntity),
			Content:     jsonContent(g.validationError()),
		}
	}
	if len(op.Responses) == 0 {
		op.Responses["200"] = &Response{Description: http.StatusText(http.StatusOK)}
	}
	return op
}

func (g *generator) operationID(routeName string, fn *types.Func, method string, multiMethod bool) string {
	base := cmp.Or(routeName, fn.Name())
	if multiMethod {
		base += "." + strings.ToLower(method)
	}
	if !g.opIDs[base] {
		g.opIDs[base] = true
		return base
	}
	if routeName == "" && fn.Pkg() != nil {
		qualified := fn.Pkg().Name() + "." + base
		if !g.opIDs[qualified] {
			g.opIDs[qualified] = true
			return qualified
		}
		base = qualified
	}
	for n := 2; ; n++ {
		candidate := base + strconv.Itoa(n)
		if !g.opIDs[candidate] {
			g.opIDs[candidate] = true
			return candidate
		}
	}
}

func jsonContent(s *Schema) map[string]MediaType {
	return map[string]MediaType{"application/json": {Schema: s}}
}

// summarize splits a doc comment into a one-line summary and the rest. Go doc
// comments open with the declaration's name, which reads oddly in API docs, so
// "Show returns one trade." becomes "Returns one trade.".
func summarize(name, text string) (summary, description string) {
	if text == "" {
		return "", ""
	}
	if rest, ok := strings.CutPrefix(text, name+" "); ok {
		r, size := utf8.DecodeRuneInString(rest)
		text = string(unicode.ToUpper(r)) + rest[size:]
	}
	first, _, _ := strings.Cut(text, "\n\n")
	if end := strings.Index(first, ". "); end >= 0 {
		first = first[:end+1]
	}
	if first == text {
		return first, ""
	}
	return first, text
}

func cleanDoc(doc *ast.CommentGroup) string {
	if doc == nil {
		return ""
	}
	var paragraphs []string
	for p := range strings.SplitSeq(strings.TrimSpace(doc.Text()), "\n\n") {
		if cleaned := strings.Join(strings.Fields(p), " "); cleaned != "" {
			paragraphs = append(paragraphs, cleaned)
		}
	}
	return strings.Join(paragraphs, "\n\n")
}

// program is the application's type-checked source.
type program struct {
	fset      *token.FileSet
	funcs     map[string]*source // by types.Func.FullName
	byRuntime map[string]*source // methods indexed by runtime.FuncForPC names
	docs      map[string]string  // doc comments of types and fields, by docKey
}

type source struct {
	decl *ast.FuncDecl
	fn   *types.Func
	info *types.Info
}

func load(dir string) (*program, error) {
	cfg := &packages.Config{Mode: packages.LoadSyntax, Dir: dir, Fset: token.NewFileSet()}
	pkgs, err := packages.Load(cfg, "./...")
	if err != nil {
		return nil, fmt.Errorf("load packages: %w", err)
	}
	var loadErrs []error
	packages.Visit(pkgs, nil, func(pkg *packages.Package) {
		for _, e := range pkg.Errors {
			loadErrs = append(loadErrs, e)
		}
	})
	if len(loadErrs) > 0 {
		return nil, fmt.Errorf("the application's packages do not compile:\n%w", errors.Join(loadErrs...))
	}

	// Each package is type-checked on its own, with its imports read from export
	// data, so the same function is a different *types.Func in every package that
	// mentions it. Everything is keyed by name rather than by pointer for that reason.
	prog := &program{
		fset:      cfg.Fset,
		funcs:     map[string]*source{},
		byRuntime: map[string]*source{},
		docs:      map[string]string{},
	}
	for _, pkg := range pkgs {
		for _, file := range pkg.Syntax {
			for _, decl := range file.Decls {
				switch decl := decl.(type) {
				case *ast.FuncDecl:
					if fn, ok := pkg.TypesInfo.Defs[decl.Name].(*types.Func); ok && decl.Body != nil {
						src := &source{decl: decl, fn: fn, info: pkg.TypesInfo}
						prog.funcs[fn.FullName()] = src
						for _, name := range runtimeNames(fn) {
							prog.byRuntime[name] = src
						}
					}
				case *ast.GenDecl:
					prog.indexDocs(decl)
				}
			}
		}
	}
	return prog, nil
}

func runtimeNames(fn *types.Func) []string {
	recv := fn.Signature().Recv()
	if recv == nil {
		return nil
	}
	t := recv.Type()
	ptr := false
	if p, ok := t.(*types.Pointer); ok {
		ptr = true
		t = p.Elem()
	}
	named, ok := t.(*types.Named)
	if !ok || named.Obj().Pkg() == nil {
		return nil
	}
	pkg := named.Obj().Pkg().Path()
	typeName := named.Obj().Name()
	if ptr {
		return []string{pkg + ".(*" + typeName + ")." + fn.Name()}
	}
	// A value-receiver method can be passed via either T.M or (&T{}).M.
	return []string{
		pkg + "." + typeName + "." + fn.Name(),
		pkg + ".(*" + typeName + ")." + fn.Name(),
	}
}

func (p *program) lookup(name string) *source {
	if src := p.funcs[name]; src != nil {
		return src
	}
	return p.byRuntime[name]
}

func (p *program) indexDocs(decl *ast.GenDecl) {
	for _, spec := range decl.Specs {
		ts, ok := spec.(*ast.TypeSpec)
		if !ok {
			continue
		}
		doc := ts.Doc
		if doc == nil && len(decl.Specs) == 1 {
			doc = decl.Doc
		}
		p.docs[p.docKey(ts.Name.Pos(), ts.Name.Name)] = cleanDoc(doc)

		st, ok := ts.Type.(*ast.StructType)
		if !ok {
			continue
		}
		for _, field := range st.Fields.List {
			doc := cmp.Or(cleanDoc(field.Doc), cleanDoc(field.Comment))
			for _, name := range field.Names {
				p.docs[p.docKey(name.Pos(), name.Name)] = doc
			}
		}
	}
}

// docKey identifies a declaration by where it is written, which is the one thing
// an object read from export data shares with the same object parsed from source.
func (p *program) docKey(pos token.Pos, name string) string {
	at := p.fset.Position(pos)
	return fmt.Sprintf("%s:%d:%s", at.Filename, at.Line, name)
}

func (p *program) doc(obj types.Object) string {
	return p.docs[p.docKey(obj.Pos(), obj.Name())]
}

// method finds a method of the named type, such as "app/middleware.RequireToken",
// whichever receiver it is declared on.
func (p *program) method(typeName, name string) *source {
	if src := p.funcs["("+typeName+")."+name]; src != nil {
		return src
	}
	return p.funcs["(*"+typeName+")."+name]
}
