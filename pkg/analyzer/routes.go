package analyzer

import (
	"go/ast"
	"go/token"
	"sort"
	"strings"

	"github.com/devenock/specyl/pkg/models"
)

// Route discovery follows routers as symbolic values through the whole project.
//
// A router value is a root plus a path prefix relative to it plus whether auth middleware
// applies. Roots are where a router enters a function: a parameter, a constructor call
// (gin.New(), chi.NewRouter(), ...), a struct field, or a package-level variable. Passing a
// router to a function, mounting one (chi Mount, gorilla PathPrefix().Handler) or storing
// it in a field records an edge into the receiving root. Once every function has been
// walked, each root resolves to the concrete prefixes reaching it through those edges,
// so a module registering routes on a *gin.RouterGroup parameter is documented under the
// group its caller passed in, and under every group if it is called more than once.

type rootKind int

const (
	rootParam rootKind = iota
	rootCtor
	rootField
	rootGlobal
	rootUnknown
	rootReturn // the routers a function constructs, as seen by a Mount of that function's result
)

type rootKey struct {
	kind rootKind
	fn   *funcInfo
	idx  int
	name string
	pos  token.Pos
}

// auth fields hold the security scheme name protecting a route ("" when public).
type routerVal struct {
	root   int
	prefix string
	auth   string
}

type routeEdge struct {
	from routerVal
}

type routeRec struct {
	method     string
	path       string // relative to val
	val        routerVal
	inlineAuth string
	handler    ast.Expr
	scope      *funcScope
	file       *goFile
	pos        token.Pos // the route registration call
}

type concretePrefix struct {
	prefix string
	auth   string
}

type routeFlow struct {
	a        *Analyzer
	roots    []rootKey
	rootIDs  map[rootKey]int
	edges    map[int][]routeEdge
	ctorsOf  map[*funcInfo][]int
	recs     []routeRec
	consumed map[*ast.CallExpr]bool
	resolved map[int][]concretePrefix
	visiting map[int]bool
}

func newRouteFlow(a *Analyzer) *routeFlow {
	return &routeFlow{
		a:        a,
		rootIDs:  make(map[rootKey]int),
		edges:    make(map[int][]routeEdge),
		ctorsOf:  make(map[*funcInfo][]int),
		consumed: make(map[*ast.CallExpr]bool),
		resolved: make(map[int][]concretePrefix),
		visiting: make(map[int]bool),
	}
}

func (rf *routeFlow) root(k rootKey) int {
	if id, ok := rf.rootIDs[k]; ok {
		return id
	}
	id := len(rf.roots)
	rf.roots = append(rf.roots, k)
	rf.rootIDs[k] = id
	return id
}

func (rf *routeFlow) addEdge(to int, from routerVal) {
	for _, e := range rf.edges[to] {
		if e.from == from {
			return
		}
	}
	rf.edges[to] = append(rf.edges[to], routeEdge{from: from})
}

// routerEnv maps a variable (or selector chain such as s.api) to the router it holds.
type routerEnv map[string]routerVal

func (e routerEnv) clone() routerEnv {
	c := make(routerEnv, len(e))
	for k, v := range e {
		c[k] = v
	}
	return c
}

// discoverRoutes walks every function of the project and returns the resolved endpoints' raw records.
func (a *Analyzer) discoverRoutes() []resolvedRoute {
	rf := newRouteFlow(a)
	for _, f := range a.proj.files {
		for _, decl := range f.ast.Decls {
			fd, ok := decl.(*ast.FuncDecl)
			if !ok || fd.Body == nil {
				continue
			}
			fi := a.proj.declFunc[fd]
			scope := a.proj.newFuncScope(f, fi, fd.Type, fd.Body)
			env := make(routerEnv)
			idx := 0
			if fd.Type.Params != nil {
				for _, field := range fd.Type.Params.List {
					names := field.Names
					if len(names) == 0 {
						idx++
						continue
					}
					for _, n := range names {
						env[n.Name] = routerVal{root: rf.root(rootKey{kind: rootParam, fn: fi, idx: idx})}
						idx++
					}
				}
			}
			rf.walk(fd.Body, env, scope, f, fi)
		}
	}
	return rf.resolveAll()
}

// walk visits a function body in source order, tracking routers and recording routes and edges.
func (rf *routeFlow) walk(body ast.Node, env routerEnv, scope *funcScope, f *goFile, fi *funcInfo) {
	ast.Inspect(body, func(n ast.Node) bool {
		switch st := n.(type) {
		case *ast.AssignStmt:
			if len(st.Lhs) != len(st.Rhs) {
				return true
			}
			for i, lhs := range st.Lhs {
				key := groupVarKey(lhs)
				if key == "" || key == "_" {
					continue
				}
				if v, ok := rf.eval(st.Rhs[i], env, scope, f, fi, false); ok {
					env[key] = v
					if sel, isSel := lhs.(*ast.SelectorExpr); isSel {
						if fieldRoot, ok := rf.fieldRoot(sel, scope); ok {
							rf.addEdge(fieldRoot, v)
						}
					} else if id, isIdent := lhs.(*ast.Ident); isIdent && st.Tok == token.ASSIGN {
						if _, local := scope.vars[id.Name]; !local {
							if vi := rf.a.proj.lookupValue(f, id); vi != nil {
								rf.addEdge(rf.root(rootKey{kind: rootGlobal, name: vi.file.dir + "." + id.Name}), v)
							}
						}
					}
				}
			}
		case *ast.ValueSpec:
			for i, id := range st.Names {
				if i < len(st.Values) {
					if v, ok := rf.eval(st.Values[i], env, scope, f, fi, false); ok {
						env[id.Name] = v
					}
				}
			}
		case *ast.CallExpr:
			return rf.handleCall(st, env, scope, f, fi)
		}
		return true
	})
}

// handleCall interprets one call. It returns false when it has already walked the call's arguments itself.
func (rf *routeFlow) handleCall(call *ast.CallExpr, env routerEnv, scope *funcScope, f *goFile, fi *funcInfo) bool {
	if rf.consumed[call] {
		return true
	}
	sel, isSel := call.Fun.(*ast.SelectorExpr)
	fw := rf.a.framework

	if isSel {
		name := sel.Sel.Name

		// gorilla: r.HandleFunc(...).Methods("GET").Name("x")
		if base, methods, ok := rf.unwrapRouteChain(call); ok {
			rf.consumed[base] = true
			rf.recordHandleFunc(base, methods, env, scope, f, fi)
			return true
		}

		switch {
		case name == "Use":
			rf.handleUse(call, sel, env, scope, f, fi)
			return true
		case name == "Route" && len(call.Args) >= 2 && (fw == models.FrameWorkChi || fw == models.FrameWorkFiber || fw == models.FrameWorkUnknown):
			path, ok := rf.pathArg(call.Args[0], scope, f)
			recv, rok := rf.eval(sel.X, env, scope, f, fi, true)
			if !ok || !rok {
				return true
			}
			child := derive(recv, path, "")
			rf.walkSubrouterFunc(call.Args[1], child, env, scope, f, fi)
			return false
		case name == "Group" && len(call.Args) == 1 && (fw == models.FrameWorkChi || fw == models.FrameWorkUnknown):
			recv, ok := rf.eval(sel.X, env, scope, f, fi, true)
			if !ok {
				return true
			}
			rf.walkSubrouterFunc(call.Args[0], recv, env, scope, f, fi)
			return false
		case name == "Mount" && len(call.Args) == 2:
			path, ok := rf.pathArg(call.Args[0], scope, f)
			recv, rok := rf.eval(sel.X, env, scope, f, fi, true)
			if ok && rok {
				rf.mount(call.Args[1], derive(recv, path, ""), env, scope, f, fi)
			}
			return true
		case name == "Handler" && len(call.Args) == 1:
			// gorilla: r.PathPrefix("/admin").Handler(adminRouter)
			if inner, ok := sel.X.(*ast.CallExpr); ok {
				if innerSel, ok := inner.Fun.(*ast.SelectorExpr); ok && innerSel.Sel.Name == "PathPrefix" && len(inner.Args) == 1 {
					path, ok := rf.pathArg(inner.Args[0], scope, f)
					recv, rok := rf.eval(innerSel.X, env, scope, f, fi, true)
					if ok && rok {
						rf.mount(call.Args[0], derive(recv, path, ""), env, scope, f, fi)
					}
				}
			}
			return true
		}

		if method, path, handler, mws, ok := rf.matchRouteCall(call, sel, scope, f); ok {
			if recv, ok := rf.eval(sel.X, env, scope, f, fi, true); ok {
				rf.recs = append(rf.recs, routeRec{
					method: method, path: path, val: recv,
					inlineAuth: rf.anyAuth(mws, scope), handler: handler, scope: scope, file: f, pos: call.Pos(),
				})
			}
			return true
		}
	}

	rf.recordCallEdges(call, env, scope, f, fi)
	return true
}

// walkSubrouterFunc walks a chi/fiber sub-router function argument with its router parameter bound to child.
func (rf *routeFlow) walkSubrouterFunc(arg ast.Expr, child routerVal, env routerEnv, scope *funcScope, f *goFile, fi *funcInfo) {
	switch fn := arg.(type) {
	case *ast.FuncLit:
		inner := env.clone()
		if fn.Type.Params != nil && len(fn.Type.Params.List) > 0 && len(fn.Type.Params.List[0].Names) > 0 {
			inner[fn.Type.Params.List[0].Names[0].Name] = child
		}
		rf.walk(fn.Body, inner, scope, f, fi)
	default:
		// r.Route("/users", h.routes) — a function value; its first parameter receives the router.
		for _, target := range scope.resolveCallee(arg) {
			rf.addEdge(rf.root(rootKey{kind: rootParam, fn: target, idx: 0}), child)
		}
	}
}

// mount records that the router(s) produced by target are served under at.
func (rf *routeFlow) mount(target ast.Expr, at routerVal, env routerEnv, scope *funcScope, f *goFile, fi *funcInfo) {
	switch t := target.(type) {
	case *ast.CallExpr:
		if v, ok := rf.eval(t, env, scope, f, fi, false); ok {
			rf.addEdge(v.root, at)
			return
		}
		for _, g := range scope.resolveCallee(t.Fun) {
			rf.addEdge(rf.root(rootKey{kind: rootReturn, fn: g}), at)
		}
	default:
		if v, ok := rf.eval(t, env, scope, f, fi, false); ok && v.prefix == "" {
			rf.addEdge(v.root, at)
		}
	}
}

func (rf *routeFlow) handleUse(call *ast.CallExpr, sel *ast.SelectorExpr, env routerEnv, scope *funcScope, f *goFile, fi *funcInfo) {
	args := call.Args
	if len(args) > 0 {
		if p, ok := rf.pathArg(args[0], scope, f); ok {
			if p != "" && p != "/" {
				return // fiber app.Use("/api", mw): scoped to a prefix we don't model; don't guess
			}
			args = args[1:]
		}
	}
	scheme := rf.anyAuth(args, scope)
	if scheme == "" {
		return
	}
	key := groupVarKey(sel.X)
	if key == "" {
		return
	}
	v, ok := rf.eval(sel.X, env, scope, f, fi, true)
	if !ok {
		return
	}
	v.auth = scheme
	env[key] = v
}

// recordCallEdges propagates router arguments into project functions' parameters.
func (rf *routeFlow) recordCallEdges(call *ast.CallExpr, env routerEnv, scope *funcScope, f *goFile, fi *funcInfo) {
	var args []routerVal
	var idxs []int
	for i, arg := range call.Args {
		if v, ok := rf.eval(arg, env, scope, f, fi, false); ok {
			args = append(args, v)
			idxs = append(idxs, i)
		}
	}
	if len(args) == 0 {
		return
	}
	targets := scope.resolveCallee(call.Fun)
	if len(targets) > 16 {
		return
	}
	for _, g := range targets {
		for k, v := range args {
			rf.addEdge(rf.root(rootKey{kind: rootParam, fn: g, idx: idxs[k]}), v)
		}
	}
}

func derive(v routerVal, path string, auth string) routerVal {
	return routerVal{root: v.root, prefix: joinPath(v.prefix, path), auth: innerAuth(v.auth, auth)}
}

// innerAuth combines an outer and an inner scheme: middleware closer to the route wins.
func innerAuth(outer, inner string) string {
	if inner == "" {
		return outer
	}
	return mergeScopes(outer, inner)
}

// mergeScopes combines stacked middleware enforcing the same declared scheme:
// a group requiring orders:read and a route requiring orders:write means the
// route needs both.
func mergeScopes(outer, inner string) string {
	if outer == "" || strings.Contains(outer, authAlternativeSep) || strings.Contains(inner, authAlternativeSep) {
		return inner
	}
	oName, oScopes, _ := strings.Cut(outer, authScopesSep)
	iName, iScopes, _ := strings.Cut(inner, authScopesSep)
	if oName != iName || oScopes == "" {
		return inner
	}
	set := make(map[string]bool)
	for _, part := range []string{oScopes, iScopes} {
		for _, sc := range strings.Split(part, authScopeSep) {
			if sc != "" {
				set[sc] = true
			}
		}
	}
	scopes := make([]string, 0, len(set))
	for sc := range set {
		scopes = append(scopes, sc)
	}
	sort.Strings(scopes)
	return iName + authScopesSep + strings.Join(scopes, authScopeSep)
}

var routerConstructors = map[string]map[string]bool{
	"github.com/gin-gonic/gin":            {"New": true, "Default": true},
	"github.com/labstack/echo":            {"New": true},
	"github.com/gofiber/fiber":            {"New": true},
	"github.com/go-chi/chi":               {"NewRouter": true, "NewMux": true},
	"github.com/gorilla/mux":              {"NewRouter": true},
	"net/http":                            {"NewServeMux": true},
	"github.com/julienschmidt/httprouter": {"New": true},
}

func isRouterConstructor(f *goFile, call *ast.CallExpr) bool {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	q, ok := sel.X.(*ast.Ident)
	if !ok {
		return false
	}
	ipath := f.imports[q.Name]
	for prefix, names := range routerConstructors {
		if (ipath == prefix || strings.HasPrefix(ipath, prefix+"/")) && names[sel.Sel.Name] {
			return true
		}
	}
	return false
}

// eval returns the router an expression denotes. Lenient evaluation (used for route-call
// receivers) gives unknown expressions their own root instead of failing.
func (rf *routeFlow) eval(expr ast.Expr, env routerEnv, scope *funcScope, f *goFile, fi *funcInfo, lenient bool) (routerVal, bool) {
	switch e := expr.(type) {
	case *ast.ParenExpr:
		return rf.eval(e.X, env, scope, f, fi, lenient)
	case *ast.StarExpr:
		return rf.eval(e.X, env, scope, f, fi, lenient)
	case *ast.UnaryExpr:
		if e.Op == token.AND {
			return rf.eval(e.X, env, scope, f, fi, lenient)
		}
		return routerVal{}, false
	case *ast.Ident:
		if v, ok := env[e.Name]; ok {
			return v, true
		}
		if _, local := scope.vars[e.Name]; !local {
			if vi := rf.a.proj.lookupValue(f, e); vi != nil && vi.tok == token.VAR {
				return routerVal{root: rf.root(rootKey{kind: rootGlobal, name: vi.file.dir + "." + e.Name})}, true
			}
			if _, isPkg := f.imports[e.Name]; isPkg {
				if lenient && f.imports[e.Name] == "net/http" {
					// http.HandleFunc / http.Handle register on the default ServeMux.
					return routerVal{root: rf.root(rootKey{kind: rootGlobal, name: "net/http.DefaultServeMux"})}, true
				}
				return routerVal{}, false
			}
		}
	case *ast.SelectorExpr:
		if key := groupVarKey(e); key != "" {
			if v, ok := env[key]; ok {
				return v, true
			}
		}
		if id, ok := rf.fieldRoot(e, scope); ok {
			return routerVal{root: id}, true
		}
		if q, ok := e.X.(*ast.Ident); ok {
			if _, local := scope.vars[q.Name]; !local {
				if _, isPkg := f.imports[q.Name]; isPkg {
					if vi := rf.a.proj.lookupValue(f, e); vi != nil && vi.tok == token.VAR {
						return routerVal{root: rf.root(rootKey{kind: rootGlobal, name: vi.file.dir + "." + e.Sel.Name})}, true
					}
					return routerVal{}, false // pkg.Func / pkg.Const, not a router
				}
			}
		}
	case *ast.CallExpr:
		if isRouterConstructor(f, e) {
			id := rf.root(rootKey{kind: rootCtor, fn: fi, pos: e.Pos()})
			if fi != nil {
				rf.addCtor(fi, id)
			}
			return routerVal{root: id}, true
		}
		if sel, ok := e.Fun.(*ast.SelectorExpr); ok {
			if v, ok := rf.evalDerivation(e, sel, env, scope, f, fi); ok {
				return v, true
			}
		}
	}
	if lenient {
		key := "?" + exprKey(expr)
		return routerVal{root: rf.root(rootKey{kind: rootUnknown, fn: fi, name: key})}, true
	}
	return routerVal{}, false
}

func (rf *routeFlow) addCtor(fi *funcInfo, id int) {
	for _, existing := range rf.ctorsOf[fi] {
		if existing == id {
			return
		}
	}
	rf.ctorsOf[fi] = append(rf.ctorsOf[fi], id)
}

// evalDerivation handles calls that return a router derived from their receiver.
func (rf *routeFlow) evalDerivation(call *ast.CallExpr, sel *ast.SelectorExpr, env routerEnv, scope *funcScope, f *goFile, fi *funcInfo) (routerVal, bool) {
	fw := rf.a.framework
	switch sel.Sel.Name {
	case "Group":
		if fw == models.FrameWorkChi || len(call.Args) == 0 {
			if fw == models.FrameWorkChi && len(call.Args) == 1 {
				return rf.eval(sel.X, env, scope, f, fi, true) // chi Group(fn) returns a router at the same prefix
			}
			return routerVal{}, false
		}
		path, ok := rf.pathArg(call.Args[0], scope, f)
		if !ok {
			return routerVal{}, false
		}
		recv, ok := rf.eval(sel.X, env, scope, f, fi, true)
		if !ok {
			return routerVal{}, false
		}
		return derive(recv, path, rf.anyAuth(call.Args[1:], scope)), true
	case "Route":
		if (fw == models.FrameWorkChi || fw == models.FrameWorkFiber) && len(call.Args) >= 2 {
			path, ok := rf.pathArg(call.Args[0], scope, f)
			if !ok {
				return routerVal{}, false
			}
			recv, ok := rf.eval(sel.X, env, scope, f, fi, true)
			if !ok {
				return routerVal{}, false
			}
			return derive(recv, path, ""), true
		}
	case "With":
		if fw == models.FrameWorkChi || fw == models.FrameWorkUnknown {
			recv, ok := rf.eval(sel.X, env, scope, f, fi, true)
			if !ok {
				return routerVal{}, false
			}
			return derive(recv, "", rf.anyAuth(call.Args, scope)), true
		}
	case "Subrouter":
		inner, ok := sel.X.(*ast.CallExpr)
		if !ok {
			return routerVal{}, false
		}
		innerSel, ok := inner.Fun.(*ast.SelectorExpr)
		if !ok {
			return routerVal{}, false
		}
		switch innerSel.Sel.Name {
		case "PathPrefix":
			if len(inner.Args) != 1 {
				return routerVal{}, false
			}
			path, ok := rf.pathArg(inner.Args[0], scope, f)
			if !ok {
				return routerVal{}, false
			}
			recv, ok := rf.eval(innerSel.X, env, scope, f, fi, true)
			if !ok {
				return routerVal{}, false
			}
			return derive(recv, path, ""), true
		case "Host", "Schemes", "Headers", "NewRoute", "Queries":
			return rf.eval(innerSel.X, env, scope, f, fi, true)
		}
	}
	return routerVal{}, false
}

// fieldRoot returns the root for a struct field router (s.router), keyed by the struct type.
func (rf *routeFlow) fieldRoot(sel *ast.SelectorExpr, scope *funcScope) (int, bool) {
	t := scope.typeOf(sel.X)
	if !t.ok() {
		return 0, false
	}
	ti := rf.a.proj.lookupType(t.file, t.expr)
	if ti == nil {
		return 0, false
	}
	if _, ok := ti.spec.Type.(*ast.StructType); !ok {
		return 0, false
	}
	return rf.root(rootKey{kind: rootField, name: ti.file.dir + "." + ti.spec.Name.Name + "." + sel.Sel.Name}), true
}

func exprKey(e ast.Expr) string {
	if k := groupVarKey(e); k != "" {
		return k
	}
	return "expr"
}

func groupVarKey(expr ast.Expr) string {
	switch e := expr.(type) {
	case *ast.Ident:
		return e.Name
	case *ast.SelectorExpr:
		base := groupVarKey(e.X)
		if base == "" {
			return ""
		}
		return base + "." + e.Sel.Name
	case *ast.ParenExpr:
		return groupVarKey(e.X)
	case *ast.StarExpr:
		return groupVarKey(e.X)
	}
	return ""
}

var (
	upperVerbs = map[string]string{"GET": "GET", "POST": "POST", "PUT": "PUT", "DELETE": "DELETE", "PATCH": "PATCH", "HEAD": "HEAD", "OPTIONS": "OPTIONS"}
	titleVerbs = map[string]string{"Get": "GET", "Post": "POST", "Put": "PUT", "Delete": "DELETE", "Patch": "PATCH", "Head": "HEAD", "Options": "OPTIONS"}
)

// matchRouteCall recognizes a route registration and splits its arguments.
func (rf *routeFlow) matchRouteCall(call *ast.CallExpr, sel *ast.SelectorExpr, scope *funcScope, f *goFile) (method, path string, handler ast.Expr, mws []ast.Expr, ok bool) {
	name := sel.Sel.Name
	fw := rf.a.framework
	args := call.Args

	// pkg.Get("/x", h) is a package function call (an HTTP client, say), never a router method.
	if q, isIdent := sel.X.(*ast.Ident); isIdent {
		if _, local := scope.vars[q.Name]; !local {
			if _, isPkg := f.imports[q.Name]; isPkg && (q.Name != "http" || name != "HandleFunc" && name != "Handle") {
				return "", "", nil, nil, false
			}
		}
	}

	ginHandle := fw == models.FrameWorkGin && name == "Handle" && len(args) >= 3 // gin Handle(method, path, handlers...)
	switch name {
	case "HandleFunc", "Handle":
		if ginHandle {
			break
		}
		if len(args) != 2 {
			return "", "", nil, nil, false
		}
		pattern, ok := rf.pathArg(args[0], scope, f)
		if !ok {
			return "", "", nil, nil, false
		}
		m, p, ok := parseServeMuxPattern(pattern)
		if !ok {
			return "", "", nil, nil, false
		}
		return m, p, args[1], nil, isHandlerExpr(args[1])
	case "Add", "Method", "MethodFunc":
	default:
		verbs := upperVerbs
		switch fw {
		case models.FrameWorkFiber, models.FrameWorkChi:
			verbs = titleVerbs
		case models.FrameWorkUnknown:
			if m, ok := titleVerbs[name]; ok {
				name = m
			}
		}
		m, isVerb := verbs[name]
		if !isVerb || len(args) < 2 {
			return "", "", nil, nil, false
		}
		p, ok := rf.pathArg(args[0], scope, f)
		if !ok || !looksLikeRoutePath(p) {
			return "", "", nil, nil, false
		}
		if fw == models.FrameWorkEcho {
			return m, p, args[1], args[2:], isHandlerExpr(args[1])
		}
		h := args[len(args)-1]
		return m, p, h, args[1 : len(args)-1], isHandlerExpr(h)
	}

	// Method-as-argument forms: gin Handle(m, p, hs...), echo/fiber Add(m, p, h...), chi Method(m, p, h).
	if len(args) < 3 {
		return "", "", nil, nil, false
	}
	m, ok := rf.pathArg(args[0], scope, f)
	if !ok {
		if s, isSel := args[0].(*ast.SelectorExpr); isSel {
			m, ok = httpMethodConsts[s.Sel.Name]
		}
	}
	m = strings.ToUpper(m)
	if _, valid := upperVerbs[m]; !ok || !valid {
		return "", "", nil, nil, false
	}
	p, ok := rf.pathArg(args[1], scope, f)
	if !ok || !looksLikeRoutePath(p) {
		return "", "", nil, nil, false
	}
	if fw == models.FrameWorkEcho {
		return m, p, args[2], args[3:], isHandlerExpr(args[2])
	}
	h := args[len(args)-1]
	return m, p, h, args[2 : len(args)-1], isHandlerExpr(h)
}

var httpMethodConsts = map[string]string{
	"MethodGet": "GET", "MethodPost": "POST", "MethodPut": "PUT",
	"MethodDelete": "DELETE", "MethodPatch": "PATCH",
	"MethodHead": "HEAD", "MethodOptions": "OPTIONS",
}

// unwrapRouteChain recognizes gorilla's r.HandleFunc(p, h).Methods(...)[.Name(...)...] chains.
func (rf *routeFlow) unwrapRouteChain(call *ast.CallExpr) (base *ast.CallExpr, methods []string, ok bool) {
	cur := call
	sawMethods := false
	for {
		sel, isSel := cur.Fun.(*ast.SelectorExpr)
		if !isSel {
			return nil, nil, false
		}
		switch sel.Sel.Name {
		case "HandleFunc", "Handle":
			if !sawMethods || cur == call {
				return nil, nil, false
			}
			return cur, methods, true
		case "Methods":
			sawMethods = true
			for _, arg := range cur.Args {
				var m string
				switch v := arg.(type) {
				case *ast.BasicLit:
					if v.Kind == token.STRING {
						m = strings.ToUpper(strings.Trim(v.Value, `"`))
					}
				case *ast.SelectorExpr:
					m = httpMethodConsts[v.Sel.Name]
				}
				if _, valid := upperVerbs[m]; valid {
					methods = append(methods, m)
				}
			}
		case "Name", "Queries", "Headers", "Schemes", "Host":
		default:
			return nil, nil, false
		}
		inner, isCall := sel.X.(*ast.CallExpr)
		if !isCall {
			return nil, nil, false
		}
		cur = inner
	}
}

// recordHandleFunc records a gorilla route whose methods come from a .Methods() chain.
func (rf *routeFlow) recordHandleFunc(base *ast.CallExpr, methods []string, env routerEnv, scope *funcScope, f *goFile, fi *funcInfo) {
	if len(base.Args) != 2 || len(methods) == 0 {
		return
	}
	sel := base.Fun.(*ast.SelectorExpr)
	p, ok := rf.pathArg(base.Args[0], scope, f)
	if !ok || !looksLikeRoutePath(p) || !isHandlerExpr(base.Args[1]) {
		return
	}
	recv, ok := rf.eval(sel.X, env, scope, f, fi, true)
	if !ok {
		return
	}
	for _, m := range methods {
		rf.recs = append(rf.recs, routeRec{method: m, path: p, val: recv, handler: base.Args[1], scope: scope, file: f})
	}
}

// pathArg resolves a path argument: literals, constants (local or package-level) and concatenations.
func (rf *routeFlow) pathArg(expr ast.Expr, scope *funcScope, f *goFile) (string, bool) {
	if id, ok := expr.(*ast.Ident); ok {
		if v, ok := scope.values[id.Name]; ok {
			return rf.a.proj.stringValue(f, v, 0)
		}
	}
	return rf.a.proj.stringValue(f, expr, 0)
}

func looksLikeRoutePath(p string) bool {
	return p == "" || p == "*" || strings.HasPrefix(p, "/")
}

func isHandlerExpr(e ast.Expr) bool {
	switch h := e.(type) {
	case *ast.Ident, *ast.SelectorExpr, *ast.FuncLit, *ast.CallExpr, *ast.IndexExpr, *ast.IndexListExpr:
		return true
	case *ast.ParenExpr:
		return isHandlerExpr(h.X)
	}
	return false
}

// anyAuth returns the security scheme of the first middleware that looks like authentication.
func (rf *routeFlow) anyAuth(mws []ast.Expr, scope *funcScope) string {
	for _, mw := range mws {
		if key, ok := rf.a.declaredAuth(mw, scope); ok {
			return key
		}
		if rf.a.middlewareLooksLikeAuth(mw) {
			return rf.a.securitySchemeFor(mw, scope)
		}
	}
	return ""
}

var middlewareAuthNames = map[string]bool{
	"Auth": true, "JWT": true, "JWTAuth": true, "AuthRequired": true,
	"MiddlewareAuth": true, "AuthMiddleware": true, "RequireAuth": true,
}

// middlewareNames lists the identifiers in a middleware expression: h.auth.Handle -> [h auth Handle].
func middlewareNames(e ast.Expr) []string {
	switch x := e.(type) {
	case *ast.Ident:
		return []string{x.Name}
	case *ast.SelectorExpr:
		return append(middlewareNames(x.X), x.Sel.Name)
	case *ast.CallExpr:
		return middlewareNames(x.Fun)
	case *ast.ParenExpr:
		return middlewareNames(x.X)
	case *ast.IndexExpr:
		return middlewareNames(x.X)
	}
	return nil
}

func (a *Analyzer) middlewareLooksLikeAuth(e ast.Expr) bool {
	names := middlewareNames(e)
	if len(names) == 0 {
		return false
	}
	if len(a.config.AuthMiddleware) > 0 {
		for _, n := range names {
			for _, configured := range a.config.AuthMiddleware {
				if strings.EqualFold(configured, n) {
					a.recordAuthMatch(n)
					return true
				}
			}
		}
		return false
	}
	for _, n := range names {
		lower := strings.ToLower(n)
		if middlewareAuthNames[n] || strings.Contains(lower, "auth") || strings.Contains(lower, "jwt") || strings.Contains(lower, "apikey") {
			a.recordAuthMatch(n)
			return true
		}
	}
	return false
}

func (a *Analyzer) recordAuthMatch(name string) {
	if !a.config.Verbose {
		return
	}
	for _, seen := range a.authMatches {
		if seen == name {
			return
		}
	}
	a.authMatches = append(a.authMatches, name)
}

// resolvePrefixes returns every concrete (prefix, auth) reaching root.
func (rf *routeFlow) resolvePrefixes(root int) []concretePrefix {
	if r, ok := rf.resolved[root]; ok {
		return r
	}
	if rf.visiting[root] {
		return nil
	}
	rf.visiting[root] = true
	defer delete(rf.visiting, root)

	incoming := rf.edges[root]
	k := rf.roots[root]
	if k.kind == rootCtor && k.fn != nil {
		incoming = append(append([]routeEdge(nil), incoming...), rf.edges[rf.root(rootKey{kind: rootReturn, fn: k.fn})]...)
	}
	var out []concretePrefix
	seen := make(map[concretePrefix]bool)
	if len(incoming) == 0 {
		out = []concretePrefix{{prefix: ""}}
	}
	for _, e := range incoming {
		for _, base := range rf.resolvePrefixes(e.from.root) {
			c := concretePrefix{prefix: joinPath(base.prefix, e.from.prefix), auth: innerAuth(base.auth, e.from.auth)}
			if !seen[c] {
				seen[c] = true
				out = append(out, c)
			}
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].prefix != out[j].prefix {
			return out[i].prefix < out[j].prefix
		}
		return out[i].auth < out[j].auth
	})
	if len(out) > 64 {
		out = out[:64]
	}
	rf.resolved[root] = out
	return out
}

// resolvedRoute is a route with its final path and auth, ready for handler analysis.
type resolvedRoute struct {
	method  string
	path    string
	auth    string
	handler ast.Expr
	scope   *funcScope
	file    *goFile
	pos     token.Pos
}

func (rf *routeFlow) resolveAll() []resolvedRoute {
	var out []resolvedRoute
	for _, rec := range rf.recs {
		for _, base := range rf.resolvePrefixes(rec.val.root) {
			full := joinPath(joinPath(base.prefix, rec.val.prefix), rec.path)
			path, ok := normalizeRoutePath(full)
			if !ok || isDocsRoute(path, rec.handler) {
				continue
			}
			out = append(out, resolvedRoute{
				method:  rec.method,
				path:    path,
				auth:    innerAuth(innerAuth(base.auth, rec.val.auth), rec.inlineAuth),
				handler: rec.handler,
				scope:   rec.scope,
				file:    rec.file,
				pos:     rec.pos,
			})
		}
	}
	return out
}

// isDocsRoute reports routes that serve API documentation rather than the API itself.
func isDocsRoute(path string, handler ast.Expr) bool {
	if strings.Contains(strings.ToLower(path), "/swagger") {
		return true
	}
	for _, n := range middlewareNames(handler) {
		if strings.Contains(strings.ToLower(n), "swagger") {
			return true
		}
	}
	return false
}

func joinPath(prefix, path string) string {
	prefix = strings.Trim(prefix, "/")
	path = strings.Trim(path, "/")
	switch {
	case prefix == "" && path == "":
		return "/"
	case prefix == "":
		return "/" + path
	case path == "":
		return "/" + prefix
	}
	return "/" + prefix + "/" + path
}
