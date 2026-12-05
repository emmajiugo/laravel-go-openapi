package generate

import (
	"cmp"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

func ref(name string) *Schema { return &Schema{Ref: "#/components/schemas/" + name} }

// schema describes how encoding/json writes a value of type t.
func (g *generator) schema(t types.Type) *Schema {
	switch t := types.Unalias(t).(type) {
	case *types.Pointer:
		return nullable(g.schema(t.Elem()))
	case *types.Named:
		return g.named(t)
	case *types.Basic:
		return basic(t)
	case *types.Slice:
		if b, ok := t.Elem().Underlying().(*types.Basic); ok && b.Kind() == types.Byte {
			return &Schema{Type: "string", Format: "byte"}
		}
		return &Schema{Type: "array", Items: g.schema(t.Elem())}
	case *types.Array:
		n := int(t.Len())
		return &Schema{Type: "array", Items: g.schema(t.Elem()), MinItems: &n, MaxItems: &n}
	case *types.Map:
		return &Schema{Type: "object", AdditionalProperties: g.schema(t.Elem())}
	case *types.Struct:
		return g.object(t, nil)
	}
	return &Schema{}
}

func (g *generator) named(t *types.Named) *Schema {
	if elem, ok := sometimesElem(t); ok {
		return g.schema(elem)
	}
	key := typeKey(t)
	switch key {
	case "time.Time":
		return &Schema{Type: "string", Format: "date-time"}
	case "time.Duration":
		return &Schema{Type: "integer", Description: "Nanoseconds."}
	case "go.laravel.com/date.Date":
		return &Schema{Type: "string", Format: "date"}
	}
	if name, ok := g.names[key]; ok {
		return ref(name)
	}

	// A type that writes its own JSON could be anything; one that writes text is
	// a string.
	methods := types.NewMethodSet(types.NewPointer(t))
	if methods.Lookup(nil, "MarshalJSON") != nil || methods.Lookup(nil, "MarshalJSONTo") != nil {
		return &Schema{}
	}
	if methods.Lookup(nil, "MarshalText") != nil {
		return &Schema{Type: "string"}
	}

	switch u := t.Underlying().(type) {
	case *types.Struct:
		name := g.componentName(t)
		g.components[name] = &Schema{} // a recursive type finds its own ref while it is built
		s := g.object(u, t)
		s.Description = g.prog.doc(t.Obj())
		g.components[name] = s
		return ref(name)
	case *types.Basic:
		enum := enumValues(t)
		if len(enum) == 0 {
			return basic(u)
		}
		name := g.componentName(t)
		s := basic(u)
		s.Enum = enum
		s.Description = g.prog.doc(t.Obj())
		g.components[name] = s
		return ref(name)
	}
	return g.schema(t.Underlying())
}

func sometimesElem(t types.Type) (types.Type, bool) {
	named, ok := types.Unalias(t).(*types.Named)
	if !ok {
		return nil, false
	}
	obj := named.Origin().Obj()
	if obj.Pkg() != nil && obj.Pkg().Path() == "go.laravel.com/validation" && obj.Name() == "Sometimes" && named.TypeArgs().Len() == 1 {
		return named.TypeArgs().At(0), true
	}
	return nil, false
}

// componentName names t's component after the type, qualifying it with the
// package's name only when two packages declare a type of the same name.
func (g *generator) componentName(t *types.Named) string {
	key := typeKey(t)
	base := t.Obj().Name()
	if args := t.TypeArgs(); args != nil && args.Len() > 0 {
		for i := range args.Len() {
			base += typeArgName(args.At(i))
		}
	}
	name := base
	if other, ok := g.taken[name]; ok && other != key {
		if pkg := t.Obj().Pkg(); pkg != nil {
			name = capitalize(pkg.Name()) + base
		}
	}
	if other, ok := g.taken[name]; ok && other != key {
		prefix := name
		for n := 2; ; n++ {
			candidate := prefix + strconv.Itoa(n)
			if other, ok := g.taken[candidate]; !ok || other == key {
				name = candidate
				break
			}
		}
	}
	g.names[key] = name
	g.taken[name] = key
	return name
}

func typeArgName(t types.Type) string {
	switch t := types.Unalias(t).(type) {
	case *types.Pointer:
		return typeArgName(t.Elem())
	case *types.Named:
		name := capitalize(t.Obj().Name())
		if args := t.TypeArgs(); args != nil && args.Len() > 0 {
			for i := range args.Len() {
				name += typeArgName(args.At(i))
			}
		}
		return name
	case *types.Slice:
		return typeArgName(t.Elem()) + "List"
	case *types.Basic:
		return capitalize(t.Name())
	default:
		return "Any"
	}
}

func capitalize(s string) string {
	if s == "" {
		return ""
	}
	r, size := utf8.DecodeRuneInString(s)
	return string(unicode.ToUpper(r)) + s[size:]
}

// object describes a struct. Its required properties are those its Rules method
// marks rule.Required when it has one, since that is what a request must send, and
// otherwise every property encoding/json always writes.
func (g *generator) object(st *types.Struct, named *types.Named) *Schema {
	s := &Schema{Type: "object", Properties: &Properties{}}
	var always []string
	g.addFields(s, st, &always, map[string]bool{})
	if named != nil {
		if required, ok := g.applyRules(named, s.Properties.Get); ok {
			s.Required = required
			return s
		}
	}
	s.Required = always
	return s
}

func (g *generator) addFields(s *Schema, st *types.Struct, always *[]string, skip map[string]bool) {
	// Direct fields shadow embedded fields of the same JSON name.
	direct := map[string]bool{}
	for i := range st.NumFields() {
		field := st.Field(i)
		name, opts := jsonTag(st.Tag(i))
		if (name == "-" && len(opts) == 0) || (field.Embedded() && name == "") || !field.Exported() {
			continue
		}
		direct[cmp.Or(name, field.Name())] = true
	}
	for i := range st.NumFields() {
		field := st.Field(i)
		name, opts := jsonTag(st.Tag(i))
		if name == "-" && len(opts) == 0 {
			continue
		}
		if field.Embedded() && name == "" {
			if inner, ok := underlyingStruct(field.Type()); ok {
				merged := map[string]bool{}
				for k := range skip {
					merged[k] = true
				}
				for k := range direct {
					merged[k] = true
				}
				g.addFields(s, inner, always, merged)
				continue
			}
		}
		if !field.Exported() {
			continue
		}
		name = cmp.Or(name, field.Name())
		if skip[name] {
			continue
		}
		skip[name] = true
		prop := g.schema(field.Type())
		if slices.Contains(opts, "string") {
			prop = &Schema{Type: "string"}
		}
		if doc := g.prog.doc(field); doc != "" {
			prop.Description = doc
		}
		s.Properties.Set(name, prop)
		_, sometimes := sometimesElem(field.Type())
		if !sometimes && !slices.Contains(opts, "omitempty") && !slices.Contains(opts, "omitzero") {
			*always = append(*always, name)
		}
	}
}

func jsonTag(tag string) (name string, opts []string) {
	name, rest, _ := strings.Cut(reflect.StructTag(tag).Get("json"), ",")
	if rest != "" {
		opts = strings.Split(rest, ",")
	}
	return name, opts
}

func underlyingStruct(t types.Type) (*types.Struct, bool) {
	t = types.Unalias(t)
	if p, ok := t.(*types.Pointer); ok {
		t = types.Unalias(p.Elem())
	}
	st, ok := t.Underlying().(*types.Struct)
	return st, ok
}

// queryParameters describes the struct a handler reads with r.Query. A list is
// sent with brackets, ?status[]=a&status[]=b, so its parameter is named that way.
func (g *generator) queryParameters(t types.Type) []*Parameter {
	t = types.Unalias(t)
	if p, ok := t.(*types.Pointer); ok {
		t = types.Unalias(p.Elem())
	}
	named, _ := t.(*types.Named)
	st, ok := underlyingStruct(t)
	if !ok {
		return nil
	}
	var params []*Parameter
	byName := map[string]*Schema{}
	g.addQueryFields(st, &params, byName, map[string]bool{})
	if named != nil {
		required, _ := g.applyRules(named, func(name string) *Schema { return byName[name] })
		for _, p := range params {
			p.Required = slices.Contains(required, strings.TrimSuffix(p.Name, "[]"))
		}
	}
	return params
}

func (g *generator) addQueryFields(st *types.Struct, params *[]*Parameter, byName map[string]*Schema, skip map[string]bool) {
	direct := map[string]bool{}
	for i := range st.NumFields() {
		field := st.Field(i)
		name, opts := jsonTag(st.Tag(i))
		if (name == "-" && len(opts) == 0) || (field.Embedded() && name == "") || !field.Exported() {
			continue
		}
		direct[cmp.Or(name, field.Name())] = true
	}
	for i := range st.NumFields() {
		field := st.Field(i)
		name, opts := jsonTag(st.Tag(i))
		if name == "-" && len(opts) == 0 {
			continue
		}
		if field.Embedded() && name == "" {
			if inner, ok := underlyingStruct(field.Type()); ok {
				merged := map[string]bool{}
				for k := range skip {
					merged[k] = true
				}
				for k := range direct {
					merged[k] = true
				}
				g.addQueryFields(inner, params, byName, merged)
				continue
			}
		}
		if !field.Exported() {
			continue
		}
		name = cmp.Or(name, field.Name())
		if skip[name] {
			continue
		}
		skip[name] = true
		s := g.schema(field.Type())
		byName[name] = s
		param := &Parameter{Name: name, In: "query", Description: g.prog.doc(field), Schema: s}
		if isArraySchema(s) {
			param.Name += "[]"
		}
		*params = append(*params, param)
	}
}

func isArraySchema(s *Schema) bool {
	if s.Type == "array" {
		return true
	}
	if types, ok := s.Type.([]string); ok {
		return slices.Contains(types, "array")
	}
	return false
}

func (g *generator) validationError() *Schema {
	const key = webPkg + ".ValidationError"
	if name, ok := g.names[key]; ok {
		return ref(name)
	}
	name := "ValidationError"
	if other, ok := g.taken[name]; ok && other != key {
		for n := 2; ; n++ {
			candidate := name + strconv.Itoa(n)
			if _, ok := g.taken[candidate]; !ok {
				name = candidate
				break
			}
		}
	}
	g.names[key] = name
	g.taken[name] = key
	props := &Properties{}
	props.Set("message", &Schema{Type: "string", Description: "The first error, and a count of the rest."})
	props.Set("errors", &Schema{
		Type:                 "object",
		Description:          "Each invalid field's messages, keyed by its dot-separated path.",
		AdditionalProperties: &Schema{Type: "array", Items: &Schema{Type: "string"}},
	})
	g.components[name] = &Schema{
		Type:        "object",
		Description: "The input failed validation.",
		Properties:  props,
		Required:    []string{"message", "errors"},
	}
	return ref(name)
}

func nullable(s *Schema) *Schema {
	if s.Ref != "" {
		return &Schema{OneOf: []*Schema{s, {Type: "null"}}}
	}
	if t, ok := s.Type.(string); ok {
		s.Type = []string{t, "null"}
	}
	return s
}

func basic(b *types.Basic) *Schema {
	if b.Kind() == types.UntypedNil {
		return &Schema{Type: "null"}
	}
	info := b.Info()
	switch {
	case info&types.IsBoolean != 0:
		return &Schema{Type: "boolean"}
	case info&types.IsInteger != 0:
		s := &Schema{Type: "integer"}
		switch b.Kind() {
		case types.Int32, types.Uint32:
			s.Format = "int32"
		case types.Int64, types.Uint64:
			s.Format = "int64"
		}
		return s
	case info&types.IsFloat != 0:
		return &Schema{Type: "number"}
	case info&types.IsString != 0:
		return &Schema{Type: "string"}
	}
	return &Schema{}
}

// enumValues lists the constants declared with type t, in declaration order.
func enumValues(t *types.Named) []any {
	pkg := t.Obj().Pkg()
	if pkg == nil {
		return nil
	}
	var exported, all []*types.Const
	for _, name := range pkg.Scope().Names() {
		if c, ok := pkg.Scope().Lookup(name).(*types.Const); ok && types.Identical(c.Type(), t) {
			all = append(all, c)
			if c.Exported() {
				exported = append(exported, c)
			}
		}
	}
	consts := all
	if t.Obj().Exported() && len(exported) > 0 {
		consts = exported
	}
	slices.SortFunc(consts, func(a, b *types.Const) int { return cmp.Compare(a.Pos(), b.Pos()) })
	values := make([]any, 0, len(consts))
	for _, c := range consts {
		v := goValue(c.Val())
		if !slices.Contains(values, v) {
			values = append(values, v)
		}
	}
	return values
}

func goValue(v constant.Value) any {
	switch v.Kind() {
	case constant.String:
		return constant.StringVal(v)
	case constant.Bool:
		return constant.BoolVal(v)
	case constant.Int:
		n, _ := constant.Int64Val(v)
		return n
	case constant.Float:
		f, _ := constant.Float64Val(v)
		return f
	}
	return v.ExactString()
}

// applyRules reads named's Rules method, applies each constraint JSON Schema can
// express to the schema lookup returns for that field, and adds the rest to its
// description. It reports the fields a request must always send, and false when
// named has no Rules method.
func (g *generator) applyRules(named *types.Named, lookup func(name string) *Schema) ([]string, bool) {
	src := g.prog.method(typeKey(named), "Rules")
	if src == nil {
		return nil, false
	}
	recv := src.decl.Recv.List[0]
	if len(recv.Names) == 0 {
		return nil, true
	}
	r := &rules{g: g, info: src.info, self: src.info.Defs[recv.Names[0]]}

	var required []string
	ast.Inspect(src.decl.Body, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		if name, _ := ruleCall(src.info, call); name != "Field" || len(call.Args) == 0 {
			return true
		}
		path, field := r.path(call.Args[0])
		if field == nil {
			return false
		}
		s := lookup(path[0])
		if s == nil {
			return false
		}
		// A nested field's schema is its type's component, which every type holding
		// one shares, so its rules are only described, on this type's property.
		nested := len(path) > 1
		target := s
		if nested {
			target = &Schema{}
		}
		_, sometimes := sometimesElem(field.Type())
		var notes []string
		for _, e := range call.Args[1:] {
			req, n := r.apply(ruleScope{}, target, field.Type(), e)
			notes = append(notes, n...)
			if sometimes {
				req = false
			}
			switch {
			case req && nested:
				notes = append(notes, "Required.")
			case req && !slices.Contains(required, path[0]):
				required = append(required, path[0])
			}
		}
		if nested {
			for i, note := range notes {
				notes[i] = "`" + strings.Join(path, ".") + "`: " + note
			}
		}
		addNotes(s, notes)
		return false
	})
	return required, true
}

// rules is a Rules method being read.
type rules struct {
	g    *generator
	info *types.Info
	self types.Object // the method's receiver
}

// ruleScope is where a rule sits in a Rules method.
type ruleScope struct {
	conditional bool   // inside rule.When
	when        string // its conditions in terms of the JSON fields, empty when they cannot be put that way
}

func (s ruleScope) scoped(note string) string {
	if s.when == "" {
		return note
	}
	r, size := utf8.DecodeRuneInString(note)
	return "When `" + s.when + "`: " + string(unicode.ToLower(r)) + note[size:]
}

func addNotes(s *Schema, notes []string) {
	if len(notes) > 0 {
		s.Description = strings.TrimSpace(s.Description + "\n\n" + strings.Join(notes, " "))
	}
}

// path resolves f.A.B, a field of the Rules receiver or one nested in it, to the
// JSON names along the way and the field itself.
func (r *rules) path(e ast.Expr) ([]string, *types.Var) {
	e = ast.Unparen(e)
	if addr, ok := e.(*ast.UnaryExpr); ok && addr.Op == token.AND {
		e = addr.X
	}
	var sels []*ast.SelectorExpr
	for {
		sel, ok := e.(*ast.SelectorExpr)
		if !ok {
			break
		}
		sels = append(sels, sel)
		e = sel.X
	}
	if id, ok := e.(*ast.Ident); !ok || len(sels) == 0 || r.info.Uses[id] != r.self {
		return nil, nil
	}

	t := r.self.Type()
	var names []string
	var field *types.Var
	for _, sel := range slices.Backward(sels) {
		selection := r.info.Selections[sel]
		if selection == nil {
			return nil, nil
		}
		for _, idx := range selection.Index() {
			st, ok := underlyingStruct(t)
			if !ok || idx >= st.NumFields() {
				return nil, nil
			}
			field = st.Field(idx)
			name, _ := jsonTag(st.Tag(idx))
			if !(field.Embedded() && name == "") {
				names = append(names, cmp.Or(name, field.Name()))
			}
			t = field.Type()
		}
	}
	if len(names) == 0 {
		return nil, nil
	}
	return names, field
}

// condition writes a rule.When condition in terms of the JSON fields, so
// e.Kind == ExitLadder becomes kind == "ladder". It reports false for anything it
// cannot put that way, such as a method call or a local variable.
func (r *rules) condition(e ast.Expr) (string, bool) {
	if tv, ok := r.info.Types[e]; ok && tv.Value != nil {
		b, err := json.Marshal(goValue(tv.Value))
		return string(b), err == nil
	}
	switch e := e.(type) {
	case *ast.Ident:
		if _, ok := r.info.Uses[e].(*types.Nil); ok {
			return "null", true
		}
	case *ast.ParenExpr:
		x, ok := r.condition(e.X)
		return "(" + x + ")", ok
	case *ast.StarExpr:
		return r.condition(e.X)
	case *ast.UnaryExpr:
		x, ok := r.condition(e.X)
		return "!" + x, ok && e.Op == token.NOT
	case *ast.BinaryExpr:
		x, okX := r.condition(e.X)
		y, okY := r.condition(e.Y)
		return x + " " + e.Op.String() + " " + y, okX && okY
	case *ast.SelectorExpr:
		if path, field := r.path(e); field != nil {
			return strings.Join(path, "."), true
		}
	}
	return "", false
}

// apply applies one rule to s, the schema of a field of type t. It reports whether
// the rule makes the field required, and notes on what JSON Schema cannot express.
func (r *rules) apply(scope ruleScope, s *Schema, t types.Type, e ast.Expr) (bool, []string) {
	name, args := ruleCall(r.info, e)
	if name == "" {
		return r.custom(scope, e)
	}
	nums := make([]float64, 0, len(args))
	for _, arg := range args {
		if tv, ok := r.info.Types[arg]; ok && tv.Value != nil {
			if v := constant.ToFloat(tv.Value); v.Kind() != constant.Unknown {
				f, _ := constant.Float64Val(v)
				nums = append(nums, f)
			}
		}
	}
	allNumeric := len(nums) == len(args) && len(args) > 0

	switch name {
	case "Message":
		if len(args) > 0 {
			return r.apply(scope, s, t, args[0])
		}
	case "Required":
		if !scope.conditional {
			return true, nil
		}
		if scope.when != "" {
			return false, []string{"Required when `" + scope.when + "`."}
		}
	case "Prohibited":
		if scope.when != "" {
			return false, []string{"Must be omitted when `" + scope.when + "`."}
		}
	case "When":
		if len(args) == 0 {
			break
		}
		// Bounds inside a When still hold whenever the field matters, so they apply;
		// only whether the field is required depends on the condition.
		inner := ruleScope{conditional: true}
		if cond, ok := r.condition(args[0]); ok && (!scope.conditional || scope.when != "") {
			inner.when = cond
			if scope.when != "" {
				inner.when = "(" + scope.when + ") && (" + cond + ")"
			}
		}
		var notes []string
		for _, arg := range args[1:] {
			_, n := r.apply(inner, s, t, arg)
			notes = append(notes, n...)
		}
		return false, notes
	case "GT", "GTE", "LT", "LTE":
		if len(args) == 1 {
			if path, field := r.path(args[0]); field != nil {
				return false, []string{scope.scoped(fmt.Sprintf("Must be %s `%s`.", comparisons[name], strings.Join(path, ".")))}
			}
		}
	case "Min":
		if allNumeric {
			setBound(s, t, nums[0], true)
		}
	case "Max":
		if allNumeric {
			setBound(s, t, nums[0], false)
		}
	case "Between":
		if allNumeric && len(nums) == 2 {
			setBound(s, t, nums[0], true)
			setBound(s, t, nums[1], false)
		}
	case "Size":
		if allNumeric {
			setBound(s, t, nums[0], true)
			setBound(s, t, nums[0], false)
		}
	case "MultipleOf":
		if allNumeric && nums[0] > 0 {
			s.MultipleOf = &nums[0]
		}
	case "In":
		// A named type's own constants already enumerate it in its component.
		if s.Ref == "" && len(s.OneOf) == 0 {
			for _, arg := range args {
				if tv, ok := r.info.Types[arg]; ok && tv.Value != nil {
					v := goValue(tv.Value)
					if !slices.Contains(s.Enum, v) {
						s.Enum = append(s.Enum, v)
					}
				}
			}
		}
	case "Email":
		s.Format = "email"
	case "URL":
		s.Format = "uri"
	case "UUID":
		s.Format = "uuid"
	case "Each":
		if elem := sliceOrArrayElem(t); elem != nil && s.Items != nil {
			var notes []string
			for _, arg := range args {
				_, n := r.apply(scope, s.Items, elem, arg)
				notes = append(notes, n...)
			}
			addNotes(s.Items, notes)
		}
	}
	return false, nil
}

func sliceOrArrayElem(t types.Type) types.Type {
	t = unwrapFieldType(t)
	switch u := t.Underlying().(type) {
	case *types.Slice:
		return u.Elem()
	case *types.Array:
		return u.Elem()
	}
	return nil
}

func unwrapFieldType(t types.Type) types.Type {
	for {
		t = types.Unalias(t)
		if elem, ok := sometimesElem(t); ok {
			t = elem
			continue
		}
		if p, ok := t.(*types.Pointer); ok {
			t = p.Elem()
			continue
		}
		return t
	}
}

var comparisons = map[string]string{"GT": "greater than", "GTE": "at least", "LT": "less than", "LTE": "at most"}

// custom describes a rule the application wrote: by the message it is built with,
// as in reject("..."), or else by the first sentence of its type's or
// constructor's doc comment. An implicit rule fails on a missing field, so outside
// a rule.When it makes the field required.
func (r *rules) custom(scope ruleScope, e ast.Expr) (bool, []string) {
	var t types.Type
	var name, doc string
	switch e := ast.Unparen(e).(type) {
	case *ast.CompositeLit, *ast.Ident, *ast.SelectorExpr:
		t = r.info.TypeOf(e)
	case *ast.CallExpr:
		if tv := r.info.Types[e.Fun]; tv.IsType() {
			// A message says itself when it applies. A computed one, as in
			// reject(fmt.Sprintf(...)), is not known, and the type's doc comment
			// describes the mechanism rather than this rule.
			var notes []string
			if len(e.Args) == 1 {
				if arg := r.info.Types[e.Args[0]]; arg.Value != nil && arg.Value.Kind() == constant.String {
					notes = []string{constant.StringVal(arg.Value)}
				}
			}
			return !scope.conditional && r.g.implicit(tv.Type), notes
		}
		t = r.info.TypeOf(e)
		if fn := callee(r.info, e); fn != nil {
			if src := r.g.prog.funcs[fn.Origin().FullName()]; src != nil {
				name, doc = fn.Name(), cleanDoc(src.decl.Doc)
			}
		}
	}
	if t != nil {
		unwrapped := unwrapFieldType(t)
		if named, ok := unwrapped.(*types.Named); ok && doc == "" {
			name, doc = named.Obj().Name(), r.g.prog.doc(named.Obj())
		}
		t = unwrapped
	}
	required := !scope.conditional && t != nil && r.g.implicit(t)
	if summary, _ := summarize(name, doc); summary != "" {
		return required, []string{scope.scoped(summary)}
	}
	return required, nil
}

// implicit reports whether t's Implicit method returns true, which makes the
// validator run the rule on a missing field too.
func (g *generator) implicit(t types.Type) bool {
	named, ok := types.Unalias(t).(*types.Named)
	if !ok {
		return false
	}
	src := g.prog.method(typeKey(named), "Implicit")
	if src == nil || len(src.decl.Body.List) != 1 {
		return false
	}
	ret, ok := src.decl.Body.List[0].(*ast.ReturnStmt)
	if !ok || len(ret.Results) != 1 {
		return false
	}
	v := src.info.Types[ret.Results[0]].Value
	return v != nil && v.Kind() == constant.Bool && constant.BoolVal(v)
}

// setBound sets a lower or upper bound in the terms of t: a length for text, a
// count for a list, and a value for a number.
func setBound(s *Schema, t types.Type, n float64, lower bool) {
	t = unwrapFieldType(t)
	count := int(n)
	switch u := t.Underlying().(type) {
	case *types.Basic:
		switch {
		case u.Info()&types.IsString != 0:
			if lower {
				s.MinLength = &count
			} else {
				s.MaxLength = &count
			}
		case u.Info()&types.IsNumeric != 0:
			if lower {
				s.Minimum = &n
			} else {
				s.Maximum = &n
			}
		}
	case *types.Slice, *types.Array:
		if lower {
			s.MinItems = &count
		} else {
			s.MaxItems = &count
		}
	case *types.Map:
		if lower {
			s.MinProperties = &count
		} else {
			s.MaxProperties = &count
		}
	}
}

// ruleCall names the member of the rule package e refers to, rule.Required or
// rule.Max(255), with its arguments. The name is empty for anything else.
func ruleCall(info *types.Info, e ast.Expr) (string, []ast.Expr) {
	fun := e
	var args []ast.Expr
	if call, ok := e.(*ast.CallExpr); ok {
		fun, args = call.Fun, call.Args
	}
	fun = ast.Unparen(fun)
	switch f := fun.(type) {
	case *ast.IndexExpr:
		fun = f.X
	case *ast.IndexListExpr:
		fun = f.X
	}
	sel, ok := fun.(*ast.SelectorExpr)
	if !ok {
		return "", nil
	}
	obj := info.Uses[sel.Sel]
	if obj == nil || obj.Pkg() == nil || obj.Pkg().Path() != rulePkg {
		return "", nil
	}
	return obj.Name(), args
}
