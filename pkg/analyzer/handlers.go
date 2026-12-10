package analyzer

import (
	"go/ast"
	"go/token"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"github.com/devenock/specyl/pkg/models"
)

// handlerFunc is a resolved handler body, from a declaration or a function literal.
type handlerFunc struct {
	name  string // declared name; "" for anonymous handlers
	doc   *ast.CommentGroup
	ftype *ast.FuncType
	body  *ast.BlockStmt
	file  *goFile
	fi    *funcInfo // declaration the body belongs to (the factory, for returned literals)
	scope *funcScope
}

// handlerStyle identifies how a handler reads requests and writes responses.
type handlerStyle int

const (
	styleUnknown handlerStyle = iota
	styleGin
	styleEcho
	styleFiber
	styleNetHTTP
)

// handlerParams describes the request-side parameters of a handler.
type handlerParams struct {
	style  handlerStyle
	ctx    string // gin/echo/fiber context parameter
	writer string // net/http ResponseWriter parameter
	req    string // net/http *Request parameter
}

func (a *Analyzer) handlerFromDecl(fi *funcInfo) *handlerFunc {
	if fi == nil || fi.decl.Body == nil {
		return nil
	}
	return &handlerFunc{
		name:  fi.decl.Name.Name,
		doc:   fi.decl.Doc,
		ftype: fi.decl.Type,
		body:  fi.decl.Body,
		file:  fi.file,
		fi:    fi,
		scope: a.proj.newFuncScope(fi.file, fi, fi.decl.Type, fi.decl.Body),
	}
}

// child returns a scope for a function literal nested in s, keeping the closure's variables.
func (s *funcScope) child(ftype *ast.FuncType, body *ast.BlockStmt) *funcScope {
	c := &funcScope{p: s.p, file: s.file, fn: s.fn, vars: make(map[string]tref), values: make(map[string]ast.Expr)}
	for k, v := range s.vars {
		c.vars[k] = v
	}
	for k, v := range s.values {
		c.values[k] = v
	}
	c.addFields(ftype.Params)
	c.collect(body)
	return c
}

// resolveHandler finds the function body a route's handler expression runs.
func (a *Analyzer) resolveHandler(expr ast.Expr, scope *funcScope, depth int) *handlerFunc {
	if depth > 4 || expr == nil {
		return nil
	}
	switch h := expr.(type) {
	case *ast.ParenExpr:
		return a.resolveHandler(h.X, scope, depth+1)
	case *ast.FuncLit:
		return &handlerFunc{ftype: h.Type, body: h.Body, file: scope.file, fi: scope.fn, scope: scope.child(h.Type, h.Body)}
	case *ast.Ident:
		if _, isVar := scope.vars[h.Name]; isVar {
			if v, ok := scope.values[h.Name]; ok {
				return a.resolveHandler(v, scope, depth+1)
			}
			return nil
		}
	case *ast.CallExpr:
		return a.resolveHandlerCall(h, scope, depth)
	}
	targets := scope.resolveCallee(expr)
	if len(targets) != 1 {
		return nil
	}
	return a.handlerFromDecl(targets[0])
}

// resolveHandlerCall handles handler factories (GetUser(db) returning a closure) and wrappers (http.HandlerFunc(h)).
func (a *Analyzer) resolveHandlerCall(call *ast.CallExpr, scope *funcScope, depth int) *handlerFunc {
	// A wrapper takes the real handler as an argument: prefer that.
	for _, arg := range call.Args {
		if !isHandlerExpr(arg) {
			continue
		}
		if hf := a.resolveHandler(arg, scope, depth+1); hf != nil && a.isHandlerShaped(hf) {
			return hf
		}
	}
	targets := scope.resolveCallee(call.Fun)
	if len(targets) != 1 {
		return nil
	}
	g := targets[0]
	if g.decl.Body == nil {
		return nil
	}
	if lit := returnedFuncLit(g.decl.Body); lit != nil {
		gs := a.proj.newFuncScope(g.file, g, g.decl.Type, g.decl.Body)
		return &handlerFunc{name: g.decl.Name.Name, doc: g.decl.Doc, ftype: lit.Type, body: lit.Body, file: g.file, fi: g, scope: gs}
	}
	return nil
}

// returnedFuncLit finds `return func(...) {...}` in a handler factory.
func returnedFuncLit(body *ast.BlockStmt) *ast.FuncLit {
	var found *ast.FuncLit
	for _, stmt := range body.List {
		ret, ok := stmt.(*ast.ReturnStmt)
		if !ok || len(ret.Results) == 0 {
			continue
		}
		switch r := ret.Results[0].(type) {
		case *ast.FuncLit:
			found = r
		case *ast.CallExpr: // return http.HandlerFunc(func(w, r) {...})
			for _, arg := range r.Args {
				if lit, ok := arg.(*ast.FuncLit); ok {
					found = lit
				}
			}
		}
	}
	return found
}

func (a *Analyzer) isHandlerShaped(hf *handlerFunc) bool {
	return a.paramsOf(hf).style != styleUnknown
}

// paramsOf classifies a handler by its parameter types.
func (a *Analyzer) paramsOf(hf *handlerFunc) handlerParams {
	var hp handlerParams
	if hf.ftype.Params != nil {
		for _, field := range hf.ftype.Params.List {
			name := ""
			if len(field.Names) > 0 {
				name = field.Names[0].Name
			}
			classifyParam(&hp, name, field.Type, hf.file)
		}
	}
	if hp.style == styleUnknown {
		a.receiverContext(hf, &hp)
	}
	return hp
}

// receiverContext handles response helpers that are methods on a struct
// holding the framework context, such as
//
//	type Gin struct{ C *gin.Context }
//	func (g *Gin) Response(code int, data any) { g.C.JSON(code, data) }
//
// The context is then referred to as "g.C".
func (a *Analyzer) receiverContext(hf *handlerFunc, hp *handlerParams) {
	if hf.fi == nil || hf.fi.decl.Body != hf.body || hf.fi.decl.Recv == nil || len(hf.fi.decl.Recv.List) == 0 {
		return
	}
	recv := hf.fi.decl.Recv.List[0]
	if len(recv.Names) == 0 {
		return
	}
	ti := a.proj.lookupType(hf.file, recv.Type)
	if ti == nil {
		return
	}
	st, ok := ti.spec.Type.(*ast.StructType)
	if !ok {
		return
	}
	var fieldHP handlerParams
	for _, f := range st.Fields.List {
		for _, n := range f.Names {
			classifyParam(&fieldHP, recv.Names[0].Name+"."+n.Name, f.Type, ti.file)
		}
	}
	if fieldHP.ctx != "" {
		hp.style, hp.ctx = fieldHP.style, fieldHP.ctx
	}
}

// classifyParam records a parameter (or receiver field) that is a request,
// response writer or framework context.
func classifyParam(hp *handlerParams, name string, typeExpr ast.Expr, file *goFile) {
	pkg, typ := qualifiedTypeParts(typeExpr)
	ipath := file.imports[pkg]
	switch {
	case typ == "ResponseWriter" && ipath == "net/http":
		hp.style, hp.writer = styleNetHTTP, name
	case typ == "Request" && ipath == "net/http":
		hp.req = name
	case typ == "Context" && strings.HasPrefix(ipath, "github.com/gin-gonic/gin"):
		if hp.ctx == "" {
			hp.style, hp.ctx = styleGin, name
		}
	case typ == "Context" && strings.HasPrefix(ipath, "github.com/labstack/echo"):
		if hp.ctx == "" {
			hp.style, hp.ctx = styleEcho, name
		}
	case typ == "Ctx" && strings.HasPrefix(ipath, "github.com/gofiber/fiber"):
		if hp.ctx == "" {
			hp.style, hp.ctx = styleFiber, name
		}
	}
}

// qualifiedTypeParts splits *pkg.Type into ("pkg", "Type").
func qualifiedTypeParts(e ast.Expr) (string, string) {
	switch t := e.(type) {
	case *ast.StarExpr:
		return qualifiedTypeParts(t.X)
	case *ast.SelectorExpr:
		if q, ok := t.X.(*ast.Ident); ok {
			return q.Name, t.Sel.Name
		}
	}
	return "", ""
}

// buildEndpoint turns a resolved route into an endpoint, analyzing its handler.
func (a *Analyzer) buildEndpoint(rt resolvedRoute) (models.Endpoint, endpointGap) {
	ep := models.Endpoint{
		Path:       rt.path,
		Method:     rt.method,
		Parameters: extractPathParams(rt.path),
		Responses:  make(map[int]models.Response),
	}
	if tag := tagFromPath(rt.path); tag != "" {
		ep.Tags = []string{tag}
	}
	if rt.auth != "" {
		// Each scheme is its own requirement: OpenAPI reads the list as "any one of these".
		for _, alt := range strings.Split(rt.auth, authAlternativeSep) {
			ep.Security = append(ep.Security, securityRequirement(alt))
		}
	}
	gap := endpointGap{Method: rt.method, Path: rt.path}
	ep.Source = &models.SourceLocation{Route: a.sourcePos(rt.pos)}

	hf := a.resolveHandler(rt.handler, rt.scope, 0)
	if hf == nil {
		gap.Handler = exprString(rt.handler)
		gap.Reasons = append(gap.Reasons, "handler function could not be resolved")
		return ep, gap
	}
	gap.Handler = hf.name
	if hf.ftype != nil {
		ep.Source.Handler = a.sourcePos(hf.ftype.Pos())
	}
	if hf.name != "" {
		ep.HandlerName = hf.name
		ep.Summary = humanizeHandlerName(hf.name)
		ep.OperationID = lowerCamel(hf.name)
	}
	if hf.fi != nil {
		ep.SourceFile = hf.fi.file.path
		ep.HandlerPackage = hf.fi.file.ast.Name.Name
	}
	ep.Description = docDescription(hf.doc, hf.name)

	hp := a.paramsOf(hf)
	a.inferRequestBody(&ep, hf, hp)
	a.inferParameters(&ep, hf, hp)
	for status, resp := range a.inferResponses(hf, hp) {
		ep.Responses[status] = resp
	}
	failures := a.authFailures[rt.auth]
	if failures == nil {
		name, _, _ := strings.Cut(rt.auth, authScopesSep)
		failures = a.authFailures[name]
	}
	for status, resp := range failures {
		if _, ok := ep.Responses[status]; !ok {
			ep.Responses[status] = resp
		}
	}
	if !hasSuccessSchema(ep.Responses) {
		gap.Reasons = append(gap.Reasons, "success response shape could not be inferred")
	}
	return ep, gap
}

// hasSuccessSchema reports whether a 2xx response was recognized (204-style empty bodies count).
func hasSuccessSchema(responses map[int]models.Response) bool {
	for status, r := range responses {
		if status < 200 || status >= 300 {
			continue
		}
		if r.Content == nil {
			return true
		}
		for _, c := range r.Content {
			if !isEmptySchema(c.Schema) {
				return true
			}
		}
	}
	return false
}

// docDescription renders a handler's doc comment as an OpenAPI description: swag annotations and
// compiler directives are dropped, and a leading "HandlerName " (the godoc convention) is removed.
func docDescription(doc *ast.CommentGroup, name string) string {
	if doc == nil {
		return ""
	}
	var lines []string
	for _, c := range doc.List {
		text := strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(c.Text, "//"), "/*"))
		text = strings.TrimSpace(strings.TrimSuffix(text, "*/"))
		if text == "" || strings.HasPrefix(text, "@") || strings.HasPrefix(text, "go:") || strings.HasPrefix(text, "nolint") {
			continue
		}
		lines = append(lines, text)
	}
	desc := strings.Join(lines, " ")
	if name != "" {
		if rest, ok := strings.CutPrefix(desc, name+" "); ok && rest != "" {
			r := []rune(rest)
			r[0] = unicode.ToUpper(r[0])
			desc = string(r)
		}
	}
	return desc
}

func exprString(e ast.Expr) string {
	names := middlewareNames(e)
	if len(names) == 0 {
		return "<expression>"
	}
	return strings.Join(names, ".")
}

// operationIDFromRoute builds an operationId for handlers without a usable name.
func operationIDFromRoute(method, path string) string {
	var b strings.Builder
	b.WriteString(strings.ToLower(method))
	for _, seg := range strings.Split(path, "/") {
		seg = strings.Trim(seg, "{}")
		var word strings.Builder
		upper := true
		for _, r := range seg {
			if !unicode.IsLetter(r) && !unicode.IsDigit(r) {
				upper = true
				continue
			}
			if upper {
				word.WriteRune(unicode.ToUpper(r))
				upper = false
			} else {
				word.WriteRune(r)
			}
		}
		b.WriteString(word.String())
	}
	return b.String()
}

// assignOperationIDs makes operationIds unique: a handler reused on several routes keeps
// its name on the first by path and method, and the others get route-derived ids.
// Going by path rather than registration order means reordering route code never
// renames an operation in generated clients.
func assignOperationIDs(endpoints []models.Endpoint) {
	order := make([]int, len(endpoints))
	for i := range order {
		order[i] = i
	}
	sort.SliceStable(order, func(i, j int) bool {
		a, b := endpoints[order[i]], endpoints[order[j]]
		if a.Path != b.Path {
			return a.Path < b.Path
		}
		return a.Method < b.Method
	})
	used := make(map[string]bool)
	for _, i := range order {
		ep := &endpoints[i]
		id := ep.OperationID
		if id == "" || used[id] {
			id = operationIDFromRoute(ep.Method, ep.Path)
		}
		for n := 2; used[id]; n++ {
			id = operationIDFromRoute(ep.Method, ep.Path) + strconv.Itoa(n)
		}
		used[id] = true
		ep.OperationID = id
	}
}

// paramRead is a read of a named request input inside a handler.
type paramRead struct {
	in   string // "path", "query", "header", "cookie", or the body-field kinds "form" and "file"
	name string
	def  string // default value, when the read supplies one
}

var (
	ginQueryReads   = map[string]bool{"Query": true, "DefaultQuery": true, "GetQuery": true, "QueryArray": true, "GetQueryArray": true}
	echoQueryReads  = map[string]bool{"QueryParam": true}
	fiberQueryReads = map[string]bool{"Query": true, "QueryInt": true, "QueryBool": true, "QueryFloat": true}
	ctxPathReads    = map[string]bool{"Param": true, "Params": true, "ParamsInt": true}
)

// isRequestHeaderOf matches r.Header, c.Request.Header and c.Request().Header (never w.Header()).
func isRequestHeaderOf(e ast.Expr, hp handlerParams) bool {
	sel, ok := e.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != "Header" {
		return false
	}
	if isRequestExpr(sel.X, hp) {
		return true
	}
	call, ok := sel.X.(*ast.CallExpr) // echo: c.Request().Header
	if !ok {
		return false
	}
	inner, ok := call.Fun.(*ast.SelectorExpr)
	return ok && inner.Sel.Name == "Request" && isIdentNamed(inner.X, hp.ctx)
}

// classifyParamRead recognizes a call that reads a named request input.
func classifyParamRead(call *ast.CallExpr, hp handlerParams, scope *funcScope) (paramRead, bool) {
	if len(call.Args) == 0 {
		return paramRead{}, false
	}
	name, ok := scope.p.stringValue(scope.file, call.Args[0], 0)
	if !ok {
		// chi.URLParam(r, "id")
		if len(call.Args) == 2 {
			if sel, isSel := call.Fun.(*ast.SelectorExpr); isSel && sel.Sel.Name == "URLParam" {
				if n, ok := scope.p.stringValue(scope.file, call.Args[1], 0); ok {
					return paramRead{in: "path", name: n}, true
				}
			}
		}
		return paramRead{}, false
	}
	sel, isSel := call.Fun.(*ast.SelectorExpr)
	if !isSel {
		return paramRead{}, false
	}
	method := sel.Sel.Name
	recv, _ := sel.X.(*ast.Ident)
	onCtx := recv != nil && hp.ctx != "" && recv.Name == hp.ctx
	onReq := recv != nil && hp.req != "" && recv.Name == hp.req
	def := ""
	if len(call.Args) > 1 {
		def, _ = scope.p.stringValue(scope.file, call.Args[1], 0)
	}

	switch {
	case onCtx && ctxPathReads[method]:
		return paramRead{in: "path", name: name}, true
	case onCtx && method == "GetHeader",
		onCtx && hp.style == styleFiber && method == "Get",
		(method == "Get" || method == "Values") && isRequestHeaderOf(sel.X, hp):
		return paramRead{in: "header", name: name}, true
	case (onCtx || onReq) && (method == "Cookie" || method == "Cookies"):
		return paramRead{in: "cookie", name: name}, true
	case (onCtx || onReq) && method == "FormFile":
		return paramRead{in: "file", name: name}, true
	case onCtx && hp.style == styleGin && (method == "PostForm" || method == "DefaultPostForm" || method == "GetPostForm" || method == "PostFormArray"):
		return paramRead{in: "form", name: name, def: def}, true
	case onCtx && (hp.style == styleEcho || hp.style == styleFiber) && method == "FormValue",
		onReq && (method == "FormValue" || method == "PostFormValue"):
		return paramRead{in: "form", name: name, def: def}, true
	case onCtx && hp.style == styleGin && ginQueryReads[method]:
		return paramRead{in: "query", name: name, def: def}, true
	case onCtx && hp.style == styleEcho && echoQueryReads[method]:
		return paramRead{in: "query", name: name}, true
	case onCtx && hp.style == styleFiber && fiberQueryReads[method]:
		return paramRead{in: "query", name: name, def: def}, true
	case onReq && method == "PathValue":
		return paramRead{in: "path", name: name}, true
	case method == "Get":
		// r.URL.Query().Get("q"), c.QueryParams().Get("q"), or q := r.URL.Query(); q.Get("q")
		inner := sel.X
		if id, ok := sel.X.(*ast.Ident); ok {
			if v, ok := scope.values[id.Name]; ok {
				inner = v
			}
		}
		if ic, ok := inner.(*ast.CallExpr); ok {
			if is, ok := ic.Fun.(*ast.SelectorExpr); ok && (is.Sel.Name == "Query" || is.Sel.Name == "QueryParams") {
				return paramRead{in: "query", name: name}, true
			}
		}
	}
	return paramRead{}, false
}

// typedReadSchema returns the schema implied by the read call itself (fiber's QueryInt, ParamsInt, ...).
func typedReadSchema(call *ast.CallExpr) (models.Schema, bool) {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return models.Schema{}, false
	}
	switch sel.Sel.Name {
	case "QueryInt", "ParamsInt":
		return models.Schema{Type: "integer", Format: "int64"}, true
	case "QueryBool":
		return models.Schema{Type: "boolean"}, true
	case "QueryFloat":
		return models.Schema{Type: "number", Format: "double"}, true
	case "QueryArray", "GetQueryArray":
		return models.Schema{Type: "array", Items: &models.Schema{Type: "string"}}, true
	}
	return models.Schema{}, false
}

// conversionSchema maps a parsing call applied to a parameter to the parameter's real type.
func conversionSchema(call *ast.CallExpr) (models.Schema, bool) {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return models.Schema{}, false
	}
	q, ok := sel.X.(*ast.Ident)
	if !ok {
		return models.Schema{}, false
	}
	switch q.Name + "." + sel.Sel.Name {
	case "strconv.Atoi", "strconv.ParseInt", "strconv.ParseUint":
		return models.Schema{Type: "integer", Format: "int64"}, true
	case "strconv.ParseFloat":
		return models.Schema{Type: "number", Format: "double"}, true
	case "strconv.ParseBool":
		return models.Schema{Type: "boolean"}, true
	case "uuid.Parse", "uuid.MustParse", "uuid.FromString":
		return models.Schema{Type: "string", Format: "uuid"}, true
	case "time.Parse":
		return models.Schema{Type: "string", Format: "date-time"}, true
	}
	return models.Schema{}, false
}

// inferParameters adds query parameters and types the path and query parameters a handler reads.
func (a *Analyzer) inferParameters(ep *models.Endpoint, hf *handlerFunc, hp handlerParams) {
	type found struct {
		read   paramRead
		schema models.Schema
	}
	var order []string
	reads := make(map[string]*found)
	readOf := make(map[ast.Expr]string) // read call -> key
	key := func(r paramRead) string { return r.in + ":" + r.name }

	// Reads in the handler, and in project helpers it hands the request to
	// (page := getPage(c)), two levels deep.
	type visited struct {
		body  *ast.BlockStmt
		scope *funcScope
	}
	var bodies []visited
	var visit func(body *ast.BlockStmt, hp handlerParams, scope *funcScope, depth int)
	visit = func(body *ast.BlockStmt, hp handlerParams, scope *funcScope, depth int) {
		bodies = append(bodies, visited{body, scope})
		ast.Inspect(body, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			if r, ok := classifyParamRead(call, hp, scope); ok {
				k := key(r)
				if _, seen := reads[k]; !seen {
					reads[k] = &found{read: r, schema: models.Schema{Type: "string"}}
					order = append(order, k)
				}
				if s, ok := typedReadSchema(call); ok {
					reads[k].schema = s
				}
				readOf[call] = k
				return true
			}
			if depth < 2 && passesRequest(call, hp) {
				if targets := scope.resolveCallee(call.Fun); len(targets) == 1 {
					if sub := a.handlerFromDecl(targets[0]); sub != nil && sub.body != nil && sub.body != body {
						visit(sub.body, a.delegateParams(sub, call, hp), sub.scope, depth+1)
					}
				}
			}
			return true
		})
	}
	visit(hf.body, hp, hf.scope, 0)
	// gorilla: vars := mux.Vars(r); vars["id"] / mux.Vars(r)["id"]
	ast.Inspect(hf.body, func(n ast.Node) bool {
		ix, ok := n.(*ast.IndexExpr)
		if !ok {
			return true
		}
		src := ix.X
		if id, ok := ix.X.(*ast.Ident); ok {
			if v, ok := hf.scope.values[id.Name]; ok {
				src = v
			}
		}
		c, ok := src.(*ast.CallExpr)
		if !ok {
			return true
		}
		if s, ok := c.Fun.(*ast.SelectorExpr); !ok || s.Sel.Name != "Vars" {
			return true
		}
		if name, ok := hf.scope.p.stringValue(hf.file, ix.Index, 0); ok {
			k := key(paramRead{in: "path", name: name})
			if _, seen := reads[k]; !seen {
				reads[k] = &found{read: paramRead{in: "path", name: name}, schema: models.Schema{Type: "string"}}
				order = append(order, k)
			}
			readOf[ix] = k
		}
		return true
	})

	// Conversions applied to a read, directly or through a variable: strconv.Atoi(c.Param("id")).
	for _, v := range bodies {
		scope := v.scope
		readKeyOf := func(e ast.Expr) string {
			if k, ok := readOf[e]; ok {
				return k
			}
			if id, ok := e.(*ast.Ident); ok {
				if v, ok := scope.values[id.Name]; ok {
					return readOf[v]
				}
			}
			return ""
		}
		ast.Inspect(v.body, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok || len(call.Args) == 0 {
				return true
			}
			if s, ok := conversionSchema(call); ok {
				if k := readKeyOf(call.Args[0]); k != "" {
					reads[k].schema = s
				}
				return true
			}
			// A raw read passed to a project function that converts it there:
			// FindArticles(c.Query("limit")) -> func FindArticles(limit string) { strconv.Atoi(limit) }
			for i, arg := range call.Args {
				k := readKeyOf(arg)
				if k == "" || reads[k].schema.Type != "string" || reads[k].schema.Format != "" {
					continue
				}
				if s, ok := a.calleeConvertsParam(scope, call, i); ok {
					reads[k].schema = s
				}
			}
			return true
		})
	}

	for i := range ep.Parameters {
		p := &ep.Parameters[i]
		if f, ok := reads[key(paramRead{in: p.In, name: p.Name})]; ok {
			p.Schema = f.schema
		}
	}
	existing := make(map[string]bool)
	for _, p := range ep.Parameters {
		existing[p.In+":"+p.Name] = true
	}
	bodyless := ep.Method == "GET" || ep.Method == "HEAD" || ep.Method == "DELETE" || ep.Method == "OPTIONS"
	var formFields []*found
	for _, k := range order {
		f := reads[k]
		in := f.read.in
		switch {
		case in == "form" && bodyless:
			in = "query" // FormValue on a GET reads the query string
		case in == "form" || in == "file":
			if !bodyless {
				formFields = append(formFields, f)
			}
			continue
		case in == "path":
			continue
		}
		if in == "header" && (ignoredHeaderParam(f.read.name) || a.isSecurityParam(ep, "header", f.read.name)) ||
			in == "cookie" && a.isSecurityParam(ep, "cookie", f.read.name) {
			continue
		}
		pk := in + ":" + f.read.name
		if existing[pk] {
			continue
		}
		s := f.schema
		if f.read.def != "" {
			s.Default = typedValue(s.Type, f.read.def)
		}
		ep.Parameters = append(ep.Parameters, models.Parameter{Name: f.read.name, In: in, Schema: s})
		existing[pk] = true
	}
	if len(formFields) > 0 {
		multipart := hasMultipartCall(hf)
		fields := make([]formField, 0, len(formFields))
		for _, f := range formFields {
			multipart = multipart || f.read.in == "file"
			fields = append(fields, formField{name: f.read.name, file: f.read.in == "file", schema: f.schema})
		}
		a.addFormFields(ep, multipart, fields)
	}
	for _, p := range a.queryStructParams(ep.Method, hf, hp) {
		if !existing["query:"+p.Name] {
			ep.Parameters = append(ep.Parameters, p)
			existing["query:"+p.Name] = true
		}
	}
}

// calleeConvertsParam reports how a project function converts its i-th parameter, if it does
// (strconv.Atoi(limit), uuid.Parse(id), ...).
func (a *Analyzer) calleeConvertsParam(scope *funcScope, call *ast.CallExpr, i int) (models.Schema, bool) {
	targets := scope.resolveCallee(call.Fun)
	if len(targets) != 1 || targets[0].decl.Body == nil {
		return models.Schema{}, false
	}
	names := flattenParamNames(targets[0].decl.Type.Params)
	if i >= len(names) || names[i] == "" || names[i] == "_" {
		return models.Schema{}, false
	}
	var found models.Schema
	ok := false
	ast.Inspect(targets[0].decl.Body, func(n ast.Node) bool {
		c, isCall := n.(*ast.CallExpr)
		if ok || !isCall || len(c.Args) == 0 {
			return !ok
		}
		if id, isIdent := c.Args[0].(*ast.Ident); isIdent && id.Name == names[i] {
			found, ok = conversionSchema(c)
		}
		return !ok
	})
	return found, ok
}

// ignoredHeaderParam lists headers OpenAPI forbids as parameters (they are described by
// requestBody content types and security schemes instead).
func ignoredHeaderParam(name string) bool {
	switch strings.ToLower(name) {
	case "authorization", "content-type", "accept":
		return true
	}
	return false
}

// isSecurityParam reports whether an endpoint's security scheme already documents this input.
func (a *Analyzer) isSecurityParam(ep *models.Endpoint, in, name string) bool {
	for _, req := range ep.Security {
		for scheme := range req {
			if s, ok := a.securitySchemes[scheme]; ok && s.Type == "apiKey" && s.In == in && strings.EqualFold(s.Name, name) {
				return true
			}
		}
	}
	return false
}

func hasMultipartCall(hf *handlerFunc) bool {
	found := false
	ast.Inspect(hf.body, func(n ast.Node) bool {
		if call, ok := n.(*ast.CallExpr); ok && multipartCalls[calleeBaseName(call.Fun)] {
			found = true
		}
		return !found
	})
	return found
}

// addFormFields adds individually read form fields and files (c.PostForm("name"), r.FormFile("avatar"))
// to the endpoint's form request body, creating it when the handler binds nothing else.
type formField struct {
	name   string
	file   bool
	schema models.Schema
}

func (a *Analyzer) addFormFields(ep *models.Endpoint, multipart bool, fields []formField) {
	media := mediaForm
	if multipart {
		media = mediaMultipart
	}
	if ep.RequestBody == nil {
		ep.RequestBody = &models.RequestBody{Required: true, Content: map[string]models.Content{}}
	}
	content := ep.RequestBody.Content
	if _, isJSON := content[mediaJSON]; isJSON && !multipart {
		return // a JSON body is bound; stray form reads don't change how the request is encoded
	}
	// A struct bound alongside file uploads is part of the same multipart form.
	for _, other := range []string{mediaJSON, mediaForm} {
		c, ok := content[other]
		if !ok || other == media {
			continue
		}
		delete(content, other)
		if _, has := content[media]; !has {
			content[media] = models.Content{Schema: a.inlineRef(c.Schema)}
		}
	}
	c := content[media]
	c.Schema = a.inlineRef(c.Schema)
	if c.Schema.Type == "" {
		c.Schema.Type = "object"
	}
	props := make(map[string]models.Schema, len(c.Schema.Properties)+len(fields))
	for k, v := range c.Schema.Properties {
		props[k] = v
	}
	for _, f := range fields {
		s := f.schema
		if f.file {
			s = models.Schema{Type: "string", Format: "binary"}
		}
		if _, ok := props[f.name]; !ok {
			props[f.name] = s
		}
	}
	c.Schema.Properties = props
	content[media] = c
}

// inlineRef replaces a component reference with a copy of the component, for form bodies whose
// fields are listed individually.
func (a *Analyzer) inlineRef(s models.Schema) models.Schema {
	if s.Ref == "" {
		return s
	}
	if comp, ok := a.typeRegistry[strings.TrimPrefix(s.Ref, componentRefPrefix)]; ok {
		return comp
	}
	return models.Schema{Type: "object"}
}

var queryBindMethods = map[string]bool{
	"ShouldBindQuery": true, "BindQuery": true, "QueryParser": true, "BindQueryParams": true,
}

// queryStructParams expands structs bound from the query string (c.ShouldBindQuery(&q),
// c.QueryParser(&q), or a generic Bind on a GET) into query parameters.
func (a *Analyzer) queryStructParams(method string, hf *handlerFunc, hp handlerParams) []models.Parameter {
	var params []models.Parameter
	bodyless := method == "GET" || method == "DELETE" || method == "HEAD"
	ast.Inspect(hf.body, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok || len(call.Args) == 0 {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		name := sel.Sel.Name
		if !queryBindMethods[name] && (!bodyless || name != "ShouldBind" && name != "Bind") {
			return true
		}
		t := hf.scope.typeOf(call.Args[len(call.Args)-1])
		ti := a.proj.lookupType(t.file, t.expr)
		if !t.ok() || ti == nil {
			return true
		}
		st, ok := ti.spec.Type.(*ast.StructType)
		if !ok || st.Fields == nil {
			return true
		}
		for _, field := range st.Fields.List {
			tags := parseFieldTags(field.Tag)
			for _, n := range field.Names {
				if !n.IsExported() {
					continue
				}
				pname := tags.form
				if pname == "" {
					pname = n.Name
				}
				s := a.fieldSchema(ti.file, field.Type, tags)
				s.Nullable = false
				params = append(params, models.Parameter{Name: pname, In: "query", Required: tags.required, Schema: s})
			}
		}
		return false
	})
	return params
}

// statusFromExpr resolves an HTTP status: literals, http./fiber. constants, and project constants.
func (a *Analyzer) statusFromExpr(scope *funcScope, expr ast.Expr) (int, bool) {
	if code, ok := resolveStatusCode(expr); ok {
		return code, true
	}
	if id, ok := expr.(*ast.Ident); ok {
		if v, ok := scope.values[id.Name]; ok {
			return a.statusFromExpr(scope, v)
		}
	}
	vi := a.proj.lookupValue(scope.file, expr)
	if vi == nil || vi.index >= len(vi.spec.Values) {
		return 0, false
	}
	if lit, ok := vi.spec.Values[vi.index].(*ast.BasicLit); ok && lit.Kind == token.INT {
		n, err := strconv.Atoi(lit.Value)
		return n, err == nil
	}
	return resolveStatusCode(vi.spec.Values[vi.index])
}
