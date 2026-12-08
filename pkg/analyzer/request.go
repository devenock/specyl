package analyzer

import (
	"go/ast"
	"go/token"
	"strings"

	"github.com/devenock/specyl/pkg/models"
)

// bodyBindMethods are calls that decode the request body into their last argument.
var bodyBindMethods = map[string]bool{
	"ShouldBindJSON": true, "BindJSON": true, "ShouldBind": true, "Bind": true,
	"ShouldBindWith": true, "BindWith": true, "ShouldBindBodyWith": true, "ShouldBindBodyWithJSON": true,
	"BodyParser": true, "Decode": true, "Unmarshal": true, "DecodeJSON": true,
	"ShouldBindXML": true, "BindXML": true, "ShouldBindYAML": true, "BindYAML": true,
	"ShouldBindTOML": true, "BindTOML": true,
}

const (
	mediaJSON      = "application/json"
	mediaXML       = "application/xml"
	mediaYAML      = "application/yaml"
	mediaForm      = "application/x-www-form-urlencoded"
	mediaMultipart = "multipart/form-data"
	mediaText      = "text/plain"
	mediaHTML      = "text/html"
	mediaBinary    = "application/octet-stream"
)

// multipartCalls read uploaded files; a handler making one accepts multipart/form-data.
var multipartCalls = map[string]bool{
	"FormFile": true, "MultipartForm": true, "ParseMultipartForm": true, "MultipartReader": true, "SaveUploadedFile": true,
}

// nonBodyBindMethods bind something other than the body.
var nonBodyBindMethods = map[string]bool{
	"ShouldBindQuery": true, "BindQuery": true, "ShouldBindUri": true, "BindUri": true,
	"ShouldBindHeader": true, "BindHeader": true, "QueryParser": true, "ParamsParser": true,
	"ReqHeaderParser": true, "BindQueryParams": true, "BindPathParams": true, "BindHeaders": true,
}

var bindMethodHints = []string{"bind", "decode", "unmarshal", "parse"}

func hasBindHint(text string) bool {
	lower := strings.ToLower(text)
	for _, hint := range bindMethodHints {
		if strings.Contains(lower, hint) {
			return true
		}
	}
	return false
}

func (a *Analyzer) recordBindHintMatch(text string) {
	if !a.config.Verbose {
		return
	}
	for _, seen := range a.bindHintMatches {
		if seen == text {
			return
		}
	}
	a.bindHintMatches = append(a.bindHintMatches, text)
}

// inferRequestBody sets the endpoint's request body from the type its handler binds, if any.
func (a *Analyzer) inferRequestBody(ep *models.Endpoint, hf *handlerFunc, hp handlerParams) {
	switch ep.Method {
	case "GET", "HEAD", "DELETE", "OPTIONS":
		// Bodies on these methods are unusual; a generic Bind() here binds the query string.
		if ep.Method != "DELETE" {
			return
		}
	}
	t := a.boundBodyType(hf, hp, ep.Method, 0)
	if !t.ok() {
		return
	}
	schema := a.typeSchema(t.file, t.expr)
	if !isBodySchema(schema) {
		return
	}
	ep.RequestTypeName = typeExprToName(t.expr)
	if i := strings.LastIndex(ep.RequestTypeName, "."); i >= 0 {
		ep.RequestTypeName = ep.RequestTypeName[i+1:]
	}
	media := a.bodyMediaType(hf, t)
	if media == mediaForm || media == mediaMultipart {
		if fs, ok := a.formStructSchema(t); ok {
			schema = fs
		}
	}
	ep.RequestBody = &models.RequestBody{
		Required: true,
		Content:  map[string]models.Content{media: {Schema: schema}},
	}
}

// bodyMediaType decides how a bound body is encoded: by the bind call (ShouldBindXML,
// ShouldBindWith(&x, binding.Form)), by file uploads in the handler or the bound struct, else JSON.
func (a *Analyzer) bodyMediaType(hf *handlerFunc, t tref) string {
	media := ""
	ast.Inspect(hf.body, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		name := calleeBaseName(call.Fun)
		switch {
		case multipartCalls[name]:
			media = mediaMultipart
		case media != "":
		case bodyBindMethods[name] && strings.Contains(name, "XML") || name == "Decode" && decoderPkg(call) == "xml" || isPkgCall(call, hf.file, "encoding/xml", "Unmarshal"):
			media = mediaXML
		case bodyBindMethods[name] && strings.Contains(name, "YAML"):
			media = mediaYAML
		case (name == "ShouldBindWith" || name == "BindWith" || name == "MustBindWith") && len(call.Args) == 2:
			switch calleeBaseName(call.Args[1]) {
			case "Form", "FormPost":
				media = mediaForm
			case "FormMultipart":
				media = mediaMultipart
			case "XML":
				media = mediaXML
			case "YAML":
				media = mediaYAML
			}
		}
		return true
	})
	if media == "" && a.hasFileField(t) {
		media = mediaMultipart
	}
	if media == "" {
		media = mediaJSON
	}
	return media
}

// decoderPkg returns the package of a NewDecoder(...).Decode receiver ("json", "xml", ...).
func decoderPkg(call *ast.CallExpr) string {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return ""
	}
	inner, ok := sel.X.(*ast.CallExpr)
	if !ok {
		return ""
	}
	if s, ok := inner.Fun.(*ast.SelectorExpr); ok && s.Sel.Name == "NewDecoder" {
		if q, ok := s.X.(*ast.Ident); ok {
			return q.Name
		}
	}
	return ""
}

func isPkgCall(call *ast.CallExpr, f *goFile, importPath, name string) bool {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != name {
		return false
	}
	q, ok := sel.X.(*ast.Ident)
	return ok && f.imports[q.Name] == importPath
}

// hasFileField reports whether a bound struct has a *multipart.FileHeader field.
func (a *Analyzer) hasFileField(t tref) bool {
	st, _ := a.boundStruct(t)
	if st == nil || st.Fields == nil {
		return false
	}
	for _, field := range st.Fields.List {
		if isFileHeaderType(field.Type) {
			return true
		}
	}
	return false
}

func isFileHeaderType(e ast.Expr) bool {
	switch x := e.(type) {
	case *ast.StarExpr:
		return isFileHeaderType(x.X)
	case *ast.ArrayType:
		return isFileHeaderType(x.Elt)
	}
	return typeExprToName(e) == "multipart.FileHeader"
}

func (a *Analyzer) boundStruct(t tref) (*ast.StructType, *typeInfo) {
	expr := t.expr
	for {
		star, ok := expr.(*ast.StarExpr)
		if !ok {
			break
		}
		expr = star.X
	}
	if st, ok := expr.(*ast.StructType); ok {
		return st, nil
	}
	ti := a.proj.lookupType(t.file, expr)
	if ti == nil {
		return nil, nil
	}
	st, _ := ti.spec.Type.(*ast.StructType)
	return st, ti
}

// formStructSchema documents a struct bound from a form: fields are named by their form tag
// (falling back to json, then the Go name) and file fields become binary strings.
func (a *Analyzer) formStructSchema(t tref) (models.Schema, bool) {
	st, ti := a.boundStruct(t)
	if st == nil || st.Fields == nil {
		return models.Schema{}, false
	}
	f := t.file
	if ti != nil {
		f = ti.file
	}
	out := models.Schema{Type: "object", Properties: map[string]models.Schema{}}
	for _, field := range st.Fields.List {
		tags := parseFieldTags(field.Tag)
		if tags.skip || tags.form == "-" {
			continue
		}
		for _, n := range field.Names {
			if !n.IsExported() {
				continue
			}
			name := tags.form
			if name == "" {
				name = tags.name
			}
			if name == "" {
				name = n.Name
			}
			s := a.fieldSchema(f, field.Type, tags)
			s.Nullable = false
			out.Properties[name] = s
			if tags.required {
				out.Required = append(out.Required, name)
			}
		}
	}
	return out, len(out.Properties) > 0
}

// isBodySchema accepts object-, array- and reference-shaped schemas; a bare string or number
// "bound" from a parse call (time.Parse, strconv.ParseInt) is not a request body.
func isBodySchema(s models.Schema) bool {
	return s.Ref != "" || s.Type == "object" || s.Type == "array"
}

// boundBodyType finds the type a handler decodes the request body into.
func (a *Analyzer) boundBodyType(hf *handlerFunc, hp handlerParams, method string, depth int) tref {
	// Typed signatures only mean "request body" on the registered handler itself; a delegated
	// helper's parameters are whatever the caller passed (often a model, not the payload).
	if depth == 0 {
		if t := a.signatureRequestType(hf, hp); t.ok() {
			return t
		}
	}
	scope := hf.scope
	var result tref
	var delegates []*ast.CallExpr
	ast.Inspect(hf.body, func(n ast.Node) bool {
		if result.ok() {
			return false
		}
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		if t := a.bindCallTarget(call, hf, hp, method); t.ok() {
			result = t
			return false
		}
		if passesRequest(call, hp) {
			delegates = append(delegates, call)
		}
		return true
	})
	if result.ok() {
		return result
	}
	// Bind helpers that return the value: req, err := decodeCreate(r)
	ast.Inspect(hf.body, func(n ast.Node) bool {
		if result.ok() {
			return false
		}
		as, ok := n.(*ast.AssignStmt)
		if !ok || len(as.Rhs) != 1 {
			return true
		}
		call, ok := as.Rhs[0].(*ast.CallExpr)
		if !ok || !passesRequest(call, hp) || !hasBindHint(calleeText(call.Fun)) {
			return true
		}
		if t := scope.callResult(call, 0); t.ok() && a.isProjectStructish(t) {
			result = t
		}
		return true
	})
	if result.ok() || depth >= 2 {
		return result
	}
	for _, call := range delegates {
		for _, target := range scope.resolveCallee(call.Fun) {
			sub := a.handlerFromDecl(target)
			if sub == nil {
				continue
			}
			if t := a.boundBodyType(sub, a.delegateParams(sub, call, hp), method, depth+1); t.ok() {
				return t
			}
		}
	}
	return tref{}
}

// delegateParams maps the caller's context/request parameters onto a helper's parameter names.
func (a *Analyzer) delegateParams(sub *handlerFunc, call *ast.CallExpr, caller handlerParams) handlerParams {
	hp := a.paramsOf(sub)
	if hp.style != styleUnknown {
		return hp
	}
	hp.style = caller.style
	names := flattenParamNames(sub.ftype.Params)
	for i, arg := range call.Args {
		if i >= len(names) {
			break
		}
		id, ok := arg.(*ast.Ident)
		if !ok {
			continue
		}
		switch id.Name {
		case caller.ctx:
			hp.ctx = names[i]
		case caller.req:
			hp.req = names[i]
		case caller.writer:
			hp.writer = names[i]
		}
	}
	return hp
}

// passesRequest reports whether a call receives the handler's context or *http.Request (or r.Body).
func passesRequest(call *ast.CallExpr, hp handlerParams) bool {
	for _, arg := range call.Args {
		if isRequestExpr(arg, hp) {
			return true
		}
	}
	if sel, ok := call.Fun.(*ast.SelectorExpr); ok {
		if id, ok := sel.X.(*ast.Ident); ok && (id.Name == hp.ctx || id.Name == hp.req) && id.Name != "" {
			return true
		}
	}
	return false
}

func isRequestExpr(e ast.Expr, hp handlerParams) bool {
	switch x := e.(type) {
	case *ast.Ident:
		return x.Name != "" && (x.Name == hp.ctx || x.Name == hp.req)
	case *ast.SelectorExpr: // r.Body, c.Request, c.Request.Body
		return isRequestExpr(x.X, hp)
	}
	return false
}

func calleeText(e ast.Expr) string {
	return strings.Join(middlewareNames(e), ".")
}

// bindCallTarget returns the type a single call binds the request body into, if it is a bind call.
func (a *Analyzer) bindCallTarget(call *ast.CallExpr, hf *handlerFunc, hp handlerParams, method string) tref {
	scope := hf.scope
	name := calleeBaseName(call.Fun)
	if name == "" {
		name = calleeBaseName(genericBaseExpr(call.Fun))
	}
	if nonBodyBindMethods[name] {
		return tref{}
	}
	// fiber v3: c.Bind().Body(&req) / c.Bind().JSON(&req)
	if sel, ok := call.Fun.(*ast.SelectorExpr); ok && (name == "Body" || name == "JSON") {
		if inner, ok := sel.X.(*ast.CallExpr); ok && calleeBaseName(inner.Fun) == "Bind" && len(call.Args) == 1 {
			return a.addressedType(scope, call.Args[0])
		}
	}

	known := bodyBindMethods[name]
	targets := scope.resolveCallee(call.Fun)
	inProject := len(targets) > 0
	if !known {
		text := calleeText(call.Fun)
		if !inProject || !hasBindHint(text) {
			// Not a recognized bind; but a project call receiving both the request and &x binds into x.
			if inProject && (method == "POST" || method == "PUT" || method == "PATCH") && passesRequest(call, hp) {
				for _, arg := range call.Args {
					if u, ok := arg.(*ast.UnaryExpr); ok && u.Op == token.AND {
						if t := a.addressedType(scope, arg); t.ok() && a.isProjectStructish(t) {
							return t
						}
					}
				}
			}
			return tref{}
		}
		a.recordBindHintMatch(text)
	} else if !inProject && !passesRequest(call, hp) && !isDecoderCall(call) {
		// e.g. json.Unmarshal(cfgBytes, &cfg) on something that isn't the request
		if name != "Unmarshal" && name != "Decode" {
			return tref{}
		}
	}

	if t := genericTypeArg(call.Fun); t != nil {
		return tref{t, scope.file}
	}
	// req.bind(c, &model): the receiver's own type defines the request shape.
	if sel, ok := call.Fun.(*ast.SelectorExpr); ok {
		if id, ok := sel.X.(*ast.Ident); ok && id.Name != hp.ctx && id.Name != hp.req {
			if t := scope.vars[id.Name]; t.ok() && inProject {
				if ti := a.proj.lookupType(t.file, t.expr); ti != nil && len(a.proj.methodsOf(ti.file.dir, ti.spec.Name.Name, sel.Sel.Name)) > 0 {
					return t
				}
			}
		}
	}
	for i := len(call.Args) - 1; i >= 0; i-- {
		arg := call.Args[i]
		if isRequestExpr(arg, hp) {
			continue
		}
		if t := a.addressedType(scope, arg); t.ok() && a.isProjectStructish(t) {
			return t
		}
	}
	return tref{}
}

// isDecoderCall matches json.NewDecoder(...).Decode(&v).
func isDecoderCall(call *ast.CallExpr) bool {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != "Decode" {
		return false
	}
	inner, ok := sel.X.(*ast.CallExpr)
	return ok && calleeBaseName(inner.Fun) == "NewDecoder"
}

// addressedType returns the type of v in a bind argument (&v, v when v is a pointer, or new(T)).
func (a *Analyzer) addressedType(scope *funcScope, arg ast.Expr) tref {
	switch e := arg.(type) {
	case *ast.UnaryExpr:
		if e.Op == token.AND {
			return scope.typeOf(e.X)
		}
	case *ast.Ident:
		return scope.typeOf(e)
	case *ast.CallExpr:
		if id, ok := e.Fun.(*ast.Ident); ok && id.Name == "new" && len(e.Args) == 1 {
			return tref{e.Args[0], scope.file}
		}
	}
	return tref{}
}

// isProjectStructish accepts project structs and maps/slices (decoding into map[string]any is still a body).
func (a *Analyzer) isProjectStructish(t tref) bool {
	switch e := t.expr.(type) {
	case *ast.StarExpr:
		return a.isProjectStructish(tref{e.X, t.file})
	case *ast.MapType, *ast.ArrayType, *ast.StructType:
		return true
	}
	ti := a.proj.lookupType(t.file, t.expr)
	if ti == nil {
		return false
	}
	switch ti.spec.Type.(type) {
	case *ast.StructType, *ast.MapType, *ast.ArrayType:
		return true
	}
	return false
}

// signatureRequestType supports typed handler signatures: func(c *gin.Context, req CreateReq) (Resp, error).
func (a *Analyzer) signatureRequestType(hf *handlerFunc, hp handlerParams) tref {
	if hp.style == styleUnknown || hp.style == styleNetHTTP || hf.ftype.Params == nil {
		return tref{}
	}
	var fields []*ast.Field
	for _, f := range hf.ftype.Params.List {
		n := len(f.Names)
		if n == 0 {
			n = 1
		}
		for i := 0; i < n; i++ {
			fields = append(fields, f)
		}
	}
	if len(fields) < 2 {
		return tref{}
	}
	t := tref{fields[1].Type, hf.file}
	if a.isProjectStructish(t) {
		return t
	}
	return tref{}
}

func calleeBaseName(e ast.Expr) string {
	switch x := e.(type) {
	case *ast.Ident:
		return x.Name
	case *ast.SelectorExpr:
		return x.Sel.Name
	}
	return ""
}

func genericBaseExpr(fun ast.Expr) ast.Expr {
	switch f := fun.(type) {
	case *ast.IndexExpr:
		return f.X
	case *ast.IndexListExpr:
		return f.X
	}
	return nil
}

func genericTypeArg(fun ast.Expr) ast.Expr {
	switch f := fun.(type) {
	case *ast.IndexExpr:
		return f.Index
	case *ast.IndexListExpr:
		if len(f.Indices) > 0 {
			return f.Indices[0]
		}
	}
	return nil
}

func flattenParamNames(fl *ast.FieldList) []string {
	if fl == nil {
		return nil
	}
	var names []string
	for _, f := range fl.List {
		if len(f.Names) == 0 {
			names = append(names, "")
			continue
		}
		for _, n := range f.Names {
			names = append(names, n.Name)
		}
	}
	return names
}
