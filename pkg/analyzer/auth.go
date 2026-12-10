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

// Auth middleware is classified by what its own code reads, not by its name: a middleware that
// calls r.BasicAuth() is HTTP Basic, one that reads an X-API-Key header is an API key, one that
// strips a "Bearer " prefix from Authorization is a bearer token. Only when the middleware can't
// be resolved (it lives outside the project) does the name decide, and Bearer stays the default
// because that is how most Go APIs authenticate.
//
// OAuth2 and OpenID Connect are never inferred: a resource server only ever sees the access
// token, which arrives as a bearer token, and the authorization/token URLs those schemes require
// are not something a server's routing code contains. They are documented only when declared
// under security_schemes: in the config (see auth_declared.go); otherwise such routes are Bearer,
// which is what a client actually has to send.

// authEvidence is what an auth middleware's code was seen doing.
type authEvidence struct {
	basic   bool
	bearer  bool   // a "Bearer" scheme literal was seen
	authz   bool   // the Authorization header was read
	prefix  string // a custom Authorization scheme the value is checked against ("Token")
	jwt     bool
	headers []string // request headers read, other than Authorization
	queries []string
	cookies []string
}

// Auth keys are internal strings naming the schemes protecting a route.
// authAlternativeSep joins the scheme names of credentials a middleware accepts as alternatives
// (any one of them authenticates), e.g. "TokenAuth\x1dApiKeyAuth". A scheme name may be followed by
// authScopesSep and the scopes it requires, separated by authScopeSep. Control characters are used
// because OAuth2 scope names may contain any printable character.
const (
	authAlternativeSep = "\x1d"
	authScopesSep      = "\x1e"
	authScopeSep       = "\x1f"
)

// securitySchemeFor classifies an auth middleware, registers its schemes and returns their names:
// the primary credential first, then any alternative credentials the middleware also accepts.
func (a *Analyzer) securitySchemeFor(mw ast.Expr, scope *funcScope) string {
	ev := &authEvidence{}
	if id, ok := mw.(*ast.Ident); ok && scope != nil { // jwt := auth.JWT(); g.POST("", h, jwt)
		if v, ok := scope.values[id.Name]; ok {
			mw = v
		}
	}
	names := middlewareNames(mw)
	for _, n := range names {
		lower := strings.ToLower(n)
		switch {
		case strings.Contains(lower, "basicauth"):
			ev.basic = true
		case strings.Contains(lower, "jwt"):
			ev.jwt = true
		}
	}
	if scope != nil {
		a.collectAuthEvidence(ev, mw, scope, map[*ast.BlockStmt]bool{}, 0)
	}
	label := strings.Join(names, ".")
	primary := ev.scheme()
	out := []string{a.registerScheme(primary, label)}
	for _, alt := range ev.alternatives(primary) {
		if name := a.registerScheme(alt, label); name != out[0] {
			out = append(out, name)
		}
	}
	key := strings.Join(out, authAlternativeSep)
	a.recordAuthFailures(key, mw, scope)
	return key
}

func (a *Analyzer) recordAuthFailures(key string, mw ast.Expr, scope *funcScope) {
	if scope == nil {
		return
	}
	if a.authFailures == nil {
		a.authFailures = make(map[string]map[int]models.Response)
	}
	if a.authFailures[key] == nil {
		a.authFailures[key] = make(map[int]models.Response)
	}
	for code, r := range a.authFailureResponses(mw, scope) {
		a.authFailures[key][code] = r
	}
}

// authFailureResponses returns the 401 and 403 responses an auth middleware
// writes itself, so protected operations document them. Only statuses found
// in the middleware's code are returned; nothing is assumed.
func (a *Analyzer) authFailureResponses(mw ast.Expr, scope *funcScope) map[int]models.Response {
	var fns []*handlerFunc
	addWithLiterals := func(hf *handlerFunc) {
		fns = append(fns, hf)
		ast.Inspect(hf.body, func(n ast.Node) bool {
			if lit, ok := n.(*ast.FuncLit); ok {
				fns = append(fns, &handlerFunc{ftype: lit.Type, body: lit.Body, file: hf.file, fi: hf.fi, scope: hf.scope.child(lit.Type, lit.Body)})
			}
			return true
		})
	}
	e := mw
	for {
		if p, ok := e.(*ast.ParenExpr); ok {
			e = p.X
			continue
		}
		if id, ok := e.(*ast.Ident); ok {
			if v, ok := scope.values[id.Name]; ok && v != e {
				e = v
				continue
			}
		}
		break
	}
	switch x := e.(type) {
	case *ast.FuncLit:
		addWithLiterals(&handlerFunc{ftype: x.Type, body: x.Body, file: scope.file, fi: scope.fn, scope: scope.child(x.Type, x.Body)})
		e = nil
	case *ast.CallExpr:
		for _, arg := range x.Args {
			if lit, ok := arg.(*ast.FuncLit); ok {
				addWithLiterals(&handlerFunc{ftype: lit.Type, body: lit.Body, file: scope.file, fi: scope.fn, scope: scope.child(lit.Type, lit.Body)})
			}
		}
		e = x.Fun
	}
	if e != nil {
		for _, fn := range scope.resolveCallee(e) {
			if hf := a.handlerFromDecl(fn); hf != nil {
				addWithLiterals(hf)
			}
		}
	}
	out := make(map[int]models.Response)
	for _, hf := range fns {
		hp := a.paramsOf(hf)
		if hp.style == styleUnknown {
			continue
		}
		responses := make(map[int]models.Response)
		a.collectResponses(&responseCtx{hf: hf, hp: hp}, responses, 1)
		for code, r := range responses {
			if code == 401 || code == 403 {
				out[code] = r
			}
		}
	}
	return out
}

// alternatives are the other credential-like inputs the middleware reads besides the primary one,
// such as an access_token query parameter accepted when the Authorization header is absent.
// Inputs that don't look like credentials (X-Request-ID, page) are ignored.
func (ev *authEvidence) alternatives(primary models.SecurityScheme) []models.SecurityScheme {
	var out []models.SecurityScheme
	add := func(in string, names []string) {
		for _, n := range names {
			if !isCredentialName(n) || primary.Type == "apiKey" && primary.In == in && strings.EqualFold(primary.Name, n) {
				continue
			}
			out = append(out, models.SecurityScheme{Type: "apiKey", In: in, Name: n})
		}
	}
	add("header", ev.headers)
	add("query", ev.queries)
	add("cookie", ev.cookies)
	return out
}

func isCredentialName(name string) bool {
	lower := strings.ToLower(name)
	for _, hint := range []string{"key", "token", "auth", "secret", "session", "jwt"} {
		if strings.Contains(lower, hint) {
			return true
		}
	}
	return false
}

func (ev *authEvidence) scheme() models.SecurityScheme {
	switch {
	case ev.basic && !ev.bearer:
		return models.SecurityScheme{Type: "http", Scheme: "basic"}
	case ev.prefix != "" && !ev.bearer && !ev.basic:
		return models.SecurityScheme{Type: "apiKey", In: "header", Name: "Authorization", ValuePrefix: ev.prefix}
	case ev.bearer || ev.authz:
		return ev.bearerScheme()
	case len(ev.headers) > 0:
		return models.SecurityScheme{Type: "apiKey", In: "header", Name: mostCredentialLike(ev.headers)}
	case len(ev.queries) > 0:
		return models.SecurityScheme{Type: "apiKey", In: "query", Name: mostCredentialLike(ev.queries)}
	case len(ev.cookies) > 0:
		return models.SecurityScheme{Type: "apiKey", In: "cookie", Name: mostCredentialLike(ev.cookies)}
	}
	return ev.bearerScheme()
}

func (ev *authEvidence) bearerScheme() models.SecurityScheme {
	s := models.SecurityScheme{Type: "http", Scheme: "bearer"}
	if ev.jwt {
		s.BearerFormat = "JWT"
	}
	return s
}

// mostCredentialLike prefers names that look like credentials (X-API-Key over X-Request-ID).
func mostCredentialLike(names []string) string {
	for _, hint := range []string{"key", "token", "auth", "secret", "session", "api"} {
		for _, n := range names {
			if strings.Contains(strings.ToLower(n), hint) {
				return n
			}
		}
	}
	return names[0]
}

// collectAuthEvidence inspects the code a middleware expression runs: a function, a method value,
// a factory's body (and the closure it returns), or a function literal, following project calls
// two levels deep.
func (a *Analyzer) collectAuthEvidence(ev *authEvidence, e ast.Expr, scope *funcScope, seen map[*ast.BlockStmt]bool, depth int) {
	if depth > 2 || e == nil {
		return
	}
	switch x := e.(type) {
	case *ast.ParenExpr:
		a.collectAuthEvidence(ev, x.X, scope, seen, depth)
		return
	case *ast.FuncLit:
		a.inspectAuthBody(ev, x.Body, scope, seen, depth)
		return
	case *ast.Ident:
		if v, ok := scope.values[x.Name]; ok {
			a.collectAuthEvidence(ev, v, scope, seen, depth)
			return
		}
	case *ast.CallExpr:
		for _, arg := range x.Args { // wrappers: http.HandlerFunc(authFn)
			if lit, ok := arg.(*ast.FuncLit); ok {
				a.inspectAuthBody(ev, lit.Body, scope, seen, depth)
			}
		}
		e = x.Fun
	}
	for _, fn := range scope.resolveCallee(e) {
		if fn.decl.Body == nil {
			continue
		}
		if importsJWT(fn.file) {
			ev.jwt = true
		}
		a.inspectAuthBody(ev, fn.decl.Body, a.proj.newFuncScope(fn.file, fn, fn.decl.Type, fn.decl.Body), seen, depth)
	}
}

func importsJWT(f *goFile) bool {
	for _, path := range f.imports {
		if strings.Contains(strings.ToLower(path), "jwt") {
			return true
		}
	}
	return false
}

func (a *Analyzer) inspectAuthBody(ev *authEvidence, body *ast.BlockStmt, scope *funcScope, seen map[*ast.BlockStmt]bool, depth int) {
	if body == nil || seen[body] {
		return
	}
	seen[body] = true
	fiberCtx := fiberContextParams(body, scope)
	ast.Inspect(body, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.BinaryExpr: // strings.ToUpper(h[:6]) == "TOKEN "
			if x.Op == token.EQL || x.Op == token.NEQ { // only "Token "-style prefixes, never role == "admin"
				ev.schemeLiteral(x.X, true)
				ev.schemeLiteral(x.Y, true)
			}
		case *ast.BasicLit:
			if x.Kind == token.STRING {
				if v, err := strconv.Unquote(x.Value); err == nil {
					switch strings.TrimSpace(strings.ToLower(v)) {
					case "bearer":
						ev.bearer = true
					case "basic":
						ev.basic = true
					}
				}
			}
		case *ast.CallExpr:
			a.authCallEvidence(ev, x, scope, fiberCtx)
			// strings.HasPrefix(h, "Token "), or extractor("Authorization", "Token")
			switch name := calleeBaseName(x.Fun); {
			case name == "HasPrefix" || name == "TrimPrefix" || name == "CutPrefix" || hasAuthorizationLiteral(x):
				for _, arg := range x.Args {
					ev.schemeLiteral(arg, false)
				}
			}
			if depth < 2 {
				if targets := scope.resolveCallee(x.Fun); len(targets) == 1 && targets[0].decl.Body != nil {
					fn := targets[0]
					a.inspectAuthBody(ev, fn.decl.Body, a.proj.newFuncScope(fn.file, fn, fn.decl.Type, fn.decl.Body), seen, depth+1)
				}
			}
		}
		return true
	})
}

// schemeLiteral records an Authorization scheme a header value is compared with. In a plain ==
// comparison the literal must end in a space ("TOKEN ") to count as a header prefix.
func (ev *authEvidence) schemeLiteral(e ast.Expr, needSpace bool) {
	lit, ok := e.(*ast.BasicLit)
	if !ok || lit.Kind != token.STRING {
		return
	}
	v, err := strconv.Unquote(lit.Value)
	if err != nil {
		return
	}
	if needSpace && !strings.HasSuffix(v, " ") {
		return
	}
	v = strings.TrimSpace(v)
	switch strings.ToLower(v) {
	case "bearer":
		ev.bearer = true
	case "basic":
		ev.basic = true
	case "", "authorization":
	default:
		if len(v) <= 16 && isSchemeToken(v) && ev.prefix == "" {
			ev.prefix = v
		}
	}
}

// isSchemeToken matches an auth-scheme name such as "Token" or "JWT".
func isSchemeToken(v string) bool {
	for _, r := range v {
		if !unicode.IsLetter(r) && r != '-' {
			return false
		}
	}
	return true
}

func hasAuthorizationLiteral(call *ast.CallExpr) bool {
	for _, arg := range call.Args {
		if lit, ok := arg.(*ast.BasicLit); ok && lit.Kind == token.STRING {
			if v, err := strconv.Unquote(lit.Value); err == nil && strings.EqualFold(v, "Authorization") {
				return true
			}
		}
	}
	return false
}

// authCallEvidence records what a single call inside auth middleware reads.
func (a *Analyzer) authCallEvidence(ev *authEvidence, call *ast.CallExpr, scope *funcScope, fiberCtx map[string]bool) {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return
	}
	method := sel.Sel.Name
	if method == "BasicAuth" {
		ev.basic = true
		return
	}
	if len(call.Args) == 0 {
		return
	}
	name, ok := a.proj.stringValue(scope.file, call.Args[0], 0)
	if !ok || name == "" {
		return
	}
	addHeader := func() {
		if strings.EqualFold(name, "Authorization") {
			ev.authz = true
			return
		}
		ev.headers = appendUnique(ev.headers, name)
	}
	switch {
	case method == "GetHeader" || method == "GetReqHeaders":
		addHeader()
	case (method == "Get" || method == "Values") && isRequestHeaderSel(sel.X):
		addHeader()
	case method == "Get" && isIdentIn(sel.X, fiberCtx):
		addHeader()
	case method == "Query" || method == "QueryParam" || method == "DefaultQuery" || method == "GetQuery":
		ev.queries = appendUnique(ev.queries, name)
	case method == "Get" && isQueryValuesCall(sel.X):
		ev.queries = appendUnique(ev.queries, name)
	case method == "Cookie" || method == "Cookies":
		ev.cookies = appendUnique(ev.cookies, name)
	}
}

// isRequestHeaderSel matches r.Header, c.Request.Header and c.Request().Header (not w.Header()).
func isRequestHeaderSel(e ast.Expr) bool {
	sel, ok := e.(*ast.SelectorExpr)
	return ok && sel.Sel.Name == "Header"
}

// isQueryValuesCall matches r.URL.Query() / c.QueryParams().
func isQueryValuesCall(e ast.Expr) bool {
	call, ok := e.(*ast.CallExpr)
	if !ok {
		return false
	}
	name := calleeBaseName(call.Fun)
	return name == "Query" || name == "QueryParams"
}

func isIdentIn(e ast.Expr, set map[string]bool) bool {
	id, ok := e.(*ast.Ident)
	return ok && set[id.Name]
}

// fiberContextParams lists parameters typed *fiber.Ctx in a body and its enclosing function,
// whose Get method reads a request header.
func fiberContextParams(body *ast.BlockStmt, scope *funcScope) map[string]bool {
	out := make(map[string]bool)
	isFiberCtx := func(t ast.Expr) bool {
		return strings.HasSuffix(typeExprToName(t), "fiber.Ctx")
	}
	addFields := func(fl *ast.FieldList) {
		if fl == nil {
			return
		}
		for _, f := range fl.List {
			if isFiberCtx(f.Type) {
				for _, n := range f.Names {
					out[n.Name] = true
				}
			}
		}
	}
	if scope != nil && scope.fn != nil {
		addFields(scope.fn.decl.Type.Params)
	}
	ast.Inspect(body, func(n ast.Node) bool {
		if lit, ok := n.(*ast.FuncLit); ok {
			addFields(lit.Type.Params)
		}
		return true
	})
	return out
}

func appendUnique(list []string, v string) []string {
	for _, x := range list {
		if x == v {
			return list
		}
	}
	return append(list, v)
}

// registerScheme stores a scheme under a stable name and returns that name. Identical schemes
// share a name; a different scheme of the same kind gets a name derived from its key.
func (a *Analyzer) registerScheme(s models.SecurityScheme, label string) string {
	if a.securitySchemes == nil {
		a.securitySchemes = make(map[string]models.SecurityScheme)
	}
	var base string
	switch {
	case s.Type == "http" && s.Scheme == "basic":
		base = "BasicAuth"
	case s.Type == "http":
		base = "BearerAuth"
	case s.ValuePrefix != "":
		base = identifierFrom(strings.ToLower(s.ValuePrefix)) + "Auth" // "TOKEN" and "Token" -> TokenAuth
	case s.In == "cookie":
		base = "CookieAuth"
	case s.In == "query":
		base = identifierFrom(s.Name) + "Auth" // access_token -> AccessTokenAuth
	default:
		base = "ApiKeyAuth"
	}
	sameKind := func(o models.SecurityScheme) bool {
		return o.Type == s.Type && o.Scheme == s.Scheme && o.In == s.In && o.Name == s.Name && o.ValuePrefix == s.ValuePrefix
	}
	name := base
	if existing, ok := a.securitySchemes[name]; ok && !sameKind(existing) {
		name = base + identifierFrom(s.Name)
	}
	if existing, ok := a.securitySchemes[name]; ok {
		if s.BearerFormat != "" && existing.BearerFormat == "" {
			existing.BearerFormat = s.BearerFormat
			a.securitySchemes[name] = existing
		}
		return name
	}
	s.Description = schemeDescription(s, label)
	a.securitySchemes[name] = s
	return name
}

func schemeDescription(s models.SecurityScheme, label string) string {
	var what string
	switch {
	case s.Type == "http" && s.Scheme == "basic":
		what = "HTTP Basic credentials in the Authorization header"
	case s.Type == "http" && s.BearerFormat == "JWT":
		what = "JWT bearer token in the Authorization header"
	case s.Type == "http":
		what = "Bearer token in the Authorization header"
	case s.ValuePrefix != "":
		what = "Credential in the Authorization header, sent as `" + s.ValuePrefix + " <token>`"
	case s.In == "query":
		what = "API key in the " + s.Name + " query parameter"
	default:
		what = "API key in the " + s.Name + " " + s.In
	}
	if label != "" {
		what += " (checked by " + label + ")"
	}
	return what
}

// identifierFrom turns "X-API-Key" into "XAPIKey" for use in a scheme name.
func identifierFrom(s string) string {
	var b strings.Builder
	upper := true
	for _, r := range s {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) {
			upper = true
			continue
		}
		if upper {
			r = unicode.ToUpper(r)
			upper = false
		}
		b.WriteRune(r)
	}
	return b.String()
}

// usedSecuritySchemes returns the registered schemes the given endpoints reference.
func (a *Analyzer) usedSecuritySchemes(endpoints []models.Endpoint) map[string]models.SecurityScheme {
	used := make(map[string]models.SecurityScheme)
	for _, ep := range endpoints {
		for _, req := range ep.Security {
			names := make([]string, 0, len(req))
			for name := range req {
				names = append(names, name)
			}
			sort.Strings(names)
			for _, name := range names {
				if s, ok := a.securitySchemes[name]; ok {
					used[name] = s
				}
			}
		}
	}
	if len(used) == 0 {
		return nil
	}
	return used
}
