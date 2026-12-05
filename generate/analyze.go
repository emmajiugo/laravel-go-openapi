package generate

import (
	"fmt"
	"go/ast"
	"go/constant"
	"go/types"
	"net/http"
)

const (
	webPkg  = "go.laravel.com/web"
	rulePkg = "go.laravel.com/validation/rule"
)

// maxDepth bounds how far collect follows calls from a handler into helpers.
const maxDepth = 6

// facts is what a handler, its middleware, and the helpers they call reveal about
// an operation.
type facts struct {
	body      types.Type
	query     types.Type
	validates bool
	bearer    bool                 // the request's bearer token is read, so the operation needs one
	responses map[int][]types.Type // a nil type is a response without a body
	seen      map[string]bool
}

func (f *facts) respond(status int, t types.Type) {
	for _, have := range f.responses[status] {
		if typeKey(have) == typeKey(t) {
			return
		}
	}
	f.responses[status] = append(f.responses[status], t)
}

func typeKey(t types.Type) string {
	if t == nil {
		return ""
	}
	return types.TypeString(t, nil)
}

// collect records what src does, following calls to the application's own
// functions that return a response. args are the constant arguments src was
// called with, so a helper like Fail(http.StatusConflict, err) reports a 409.
func (g *generator) collect(f *facts, src *source, args []constant.Value, depth int) {
	visit := fmt.Sprint(src.fn.FullName(), args)
	if depth > maxDepth || f.seen[visit] {
		return
	}
	f.seen[visit] = true

	parents := map[ast.Node]ast.Node{}
	var stack []ast.Node
	ast.Inspect(src.decl.Body, func(n ast.Node) bool {
		if n == nil {
			stack = stack[:len(stack)-1]
			return true
		}
		if len(stack) > 0 {
			parents[n] = stack[len(stack)-1]
		}
		stack = append(stack, n)
		return true
	})

	ast.Inspect(src.decl.Body, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		fn := callee(src.info, call)
		if fn == nil {
			return true
		}
		if fn.Pkg() != nil && fn.Pkg().Path() == webPkg {
			g.webCall(f, src, args, call, fn, parents)
			return true
		}
		if next := g.prog.funcs[fn.Origin().FullName()]; next != nil && returnsResponse(fn) {
			consts := make([]constant.Value, len(call.Args))
			for i, arg := range call.Args {
				consts[i] = constValue(src, args, arg)
			}
			g.collect(f, next, consts, depth+1)
		}
		return true
	})
}

func (g *generator) webCall(f *facts, src *source, args []constant.Value, call *ast.CallExpr, fn *types.Func, parents map[ast.Node]ast.Node) {
	if recv := fn.Signature().Recv(); recv != nil {
		if typeKey(recv.Type()) != "*"+webPkg+".Request" {
			return
		}
		switch fn.Name() {
		case "Validate", "ValidateIn", "Bind":
			f.body = firstResult(src.info, call)
			f.validates = true
		case "ValidateInto", "BindInto":
			if t := derefArg(src.info, call.Args, 0); t != nil {
				f.body = t
			}
			f.validates = true
		case "ValidateInInto":
			if t := derefArg(src.info, call.Args, 1); t != nil {
				f.body = t
			}
			f.validates = true
		case "Query":
			f.query = firstResult(src.info, call)
		case "QueryInto":
			if t := derefArg(src.info, call.Args, 0); t != nil {
				f.query = t
			}
		case "BearerToken":
			f.bearer = true
		}
		return
	}
	switch fn.Name() {
	case "JSON":
		if status, ok := responseStatus(src, args, call, parents, http.StatusOK); ok && len(call.Args) == 1 {
			f.respond(status, src.info.TypeOf(call.Args[0]))
		}
	case "Created":
		if status, ok := responseStatus(src, args, call, parents, http.StatusCreated); ok && len(call.Args) == 1 {
			f.respond(status, src.info.TypeOf(call.Args[0]))
		}
	case "NoContent":
		if status, ok := responseStatus(src, args, call, parents, http.StatusNoContent); ok {
			f.respond(status, nil)
		}
	case "Abort", "Abortf":
		if len(call.Args) > 0 {
			if status, ok := intValue(constValue(src, args, call.Args[0])); ok {
				f.respond(status, nil)
			}
		}
	case "Invalid", "InvalidErrors":
		f.validates = true
	}
}

func derefArg(info *types.Info, args []ast.Expr, idx int) types.Type {
	if idx >= len(args) {
		return nil
	}
	t := types.Unalias(info.TypeOf(args[idx]))
	if p, ok := t.(*types.Pointer); ok {
		return p.Elem()
	}
	return t
}

// responseStatus finds the status of the response a web.JSON call builds: the
// argument of a WithStatus somewhere along its chain, or 200 without one.
func responseStatus(src *source, args []constant.Value, call *ast.CallExpr, parents map[ast.Node]ast.Node, defaultStatus int) (int, bool) {
	var node ast.Node = call
	for {
		sel, ok := parents[node].(*ast.SelectorExpr)
		if !ok {
			return defaultStatus, true
		}
		outer, ok := parents[sel].(*ast.CallExpr)
		if !ok || outer.Fun != sel {
			return defaultStatus, true
		}
		if sel.Sel.Name == "WithStatus" && len(outer.Args) == 1 {
			return intValue(constValue(src, args, outer.Args[0]))
		}
		node = outer
	}
}

// constValue is e's value if it is a constant, or a parameter of src that was
// called with one.
func constValue(src *source, args []constant.Value, e ast.Expr) constant.Value {
	if tv, ok := src.info.Types[e]; ok && tv.Value != nil {
		return tv.Value
	}
	id, ok := ast.Unparen(e).(*ast.Ident)
	if !ok {
		return nil
	}
	params := src.fn.Signature().Params()
	for i := range params.Len() {
		if params.At(i) == src.info.Uses[id] && i < len(args) {
			return args[i]
		}
	}
	return nil
}

func intValue(v constant.Value) (int, bool) {
	if v == nil {
		return 0, false
	}
	n, ok := constant.Int64Val(constant.ToInt(v))
	return int(n), ok
}

func firstResult(info *types.Info, call *ast.CallExpr) types.Type {
	if tuple, ok := info.TypeOf(call).(*types.Tuple); ok && tuple.Len() > 0 {
		return tuple.At(0).Type()
	}
	return nil
}

func returnsResponse(fn *types.Func) bool {
	results := fn.Signature().Results()
	return results.Len() == 1 && typeKey(results.At(0).Type()) == "*"+webPkg+".Response"
}

// callee is the function or method a call invokes, or nil for a call through a
// function value.
func callee(info *types.Info, call *ast.CallExpr) *types.Func {
	fun := ast.Unparen(call.Fun)
	switch e := fun.(type) {
	case *ast.IndexExpr:
		fun = e.X
	case *ast.IndexListExpr:
		fun = e.X
	}
	var id *ast.Ident
	switch e := fun.(type) {
	case *ast.Ident:
		id = e
	case *ast.SelectorExpr:
		id = e.Sel
	default:
		return nil
	}
	fn, _ := info.Uses[id].(*types.Func)
	return fn
}
