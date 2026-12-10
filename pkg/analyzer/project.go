package analyzer

import (
	"go/ast"
	"go/token"
	"path"
	"regexp"
	"strings"
)

// goFile is one parsed, non-test .go file of the scanned project.
type goFile struct {
	path    string            // path as walked (ProjectPath joined with the relative path)
	dir     string            // directory relative to the project root, slash-separated ("." for the root)
	ast     *ast.File         // parsed with comments
	imports map[string]string // local package name -> import path
}

// funcInfo is a top-level function or method declaration.
type funcInfo struct {
	decl *ast.FuncDecl
	file *goFile
	recv string // receiver base type name; "" for plain functions
}

// typeInfo is a top-level type declaration.
type typeInfo struct {
	spec  *ast.TypeSpec
	file  *goFile
	local bool // declared inside a function: documented inline, never as a component
}

// valueInfo is a top-level var or const declaration.
type valueInfo struct {
	spec  *ast.ValueSpec
	index int // position of the name within spec.Names
	file  *goFile
	tok   token.Token
}

// tref is a type expression together with the file it must be resolved in.
type tref struct {
	expr ast.Expr
	file *goFile
}

func (t tref) ok() bool { return t.expr != nil && t.file != nil }

// project indexes every parsed file so routes, handlers and types can be resolved across files and packages.
type project struct {
	module   string
	files    []*goFile
	dirPkg   map[string]string // dir -> package name
	funcs    map[string][]*funcInfo
	types    map[string][]*typeInfo
	values   map[string][]*valueInfo
	fileOf   map[*ast.File]*goFile
	declFunc map[*ast.FuncDecl]*funcInfo
	locals   map[*goFile][]localType
	ext      *extPackages // dependency packages read for their types; nil when disabled
}

// localType is a type declared inside a function body, visible within [from, to).
type localType struct {
	ti       *typeInfo
	from, to token.Pos
}

func newProject(module string) *project {
	return &project{
		module:   module,
		dirPkg:   make(map[string]string),
		funcs:    make(map[string][]*funcInfo),
		types:    make(map[string][]*typeInfo),
		values:   make(map[string][]*valueInfo),
		fileOf:   make(map[*ast.File]*goFile),
		declFunc: make(map[*ast.FuncDecl]*funcInfo),
		locals:   make(map[*goFile][]localType),
	}
}

func (p *project) addFile(f *goFile) {
	p.files = append(p.files, f)
	p.fileOf[f.ast] = f
	if _, ok := p.dirPkg[f.dir]; !ok {
		p.dirPkg[f.dir] = f.ast.Name.Name
	}
	for _, decl := range f.ast.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			fi := &funcInfo{decl: d, file: f, recv: receiverTypeName(d)}
			p.funcs[d.Name.Name] = append(p.funcs[d.Name.Name], fi)
			p.declFunc[d] = fi
			if d.Body != nil {
				p.indexLocalTypes(f, d.Body)
			}
		case *ast.GenDecl:
			for _, spec := range d.Specs {
				switch s := spec.(type) {
				case *ast.TypeSpec:
					p.types[s.Name.Name] = append(p.types[s.Name.Name], &typeInfo{spec: s, file: f})
				case *ast.ValueSpec:
					for i, name := range s.Names {
						p.values[name.Name] = append(p.values[name.Name], &valueInfo{spec: s, index: i, file: f, tok: d.Tok})
					}
				}
			}
		}
	}
}

// indexLocalTypes records type declarations inside a function body with the block they are scoped to.
func (p *project) indexLocalTypes(f *goFile, body *ast.BlockStmt) {
	var blocks []*ast.BlockStmt
	ast.Inspect(body, func(n ast.Node) bool {
		if n == nil {
			return true
		}
		switch x := n.(type) {
		case *ast.BlockStmt:
			blocks = append(blocks, x)
		case *ast.DeclStmt:
			gd, ok := x.Decl.(*ast.GenDecl)
			if !ok || gd.Tok != token.TYPE {
				return true
			}
			scope := body
			for _, b := range blocks {
				if b.Pos() <= x.Pos() && x.End() <= b.End() && b.End()-b.Pos() < scope.End()-scope.Pos() {
					scope = b
				}
			}
			for _, spec := range gd.Specs {
				if ts, ok := spec.(*ast.TypeSpec); ok {
					p.locals[f] = append(p.locals[f], localType{ti: &typeInfo{spec: ts, file: f, local: true}, from: ts.Pos(), to: scope.End()})
				}
			}
		}
		return true
	})
}

// finishImports fills each file's import table once every file (and so every package name) is known.
func (p *project) finishImports() {
	for _, f := range p.files {
		f.imports = make(map[string]string)
		for _, imp := range f.ast.Imports {
			ipath := strings.Trim(imp.Path.Value, `"`)
			name := ""
			if imp.Name != nil {
				name = imp.Name.Name
			} else if dir, ok := p.importDir(ipath); ok && p.dirPkg[dir] != "" {
				name = p.dirPkg[dir]
			} else {
				name = guessPackageName(ipath)
			}
			if name == "_" || name == "." {
				continue
			}
			f.imports[name] = ipath
		}
	}
}

var majorVersionRe = regexp.MustCompile(`^v[0-9]+$`)

// guessPackageName derives a package name from an import path outside the project.
func guessPackageName(ipath string) string {
	parts := strings.Split(ipath, "/")
	name := parts[len(parts)-1]
	if majorVersionRe.MatchString(name) && len(parts) > 1 {
		name = parts[len(parts)-2]
	}
	if i := strings.Index(name, ".v"); i > 0 { // gopkg.in/yaml.v3
		name = name[:i]
	}
	name = strings.TrimPrefix(name, "go-")
	return strings.ReplaceAll(name, "-", "")
}

// importDir maps an import path inside the scanned module to its project-relative directory.
func (p *project) importDir(ipath string) (string, bool) {
	if p.module == "" {
		return "", false
	}
	if ipath == p.module {
		return ".", true
	}
	if rest, ok := strings.CutPrefix(ipath, p.module+"/"); ok {
		return path.Clean(rest), true
	}
	return "", false
}

// pkgDir resolves a package qualifier used in f (e.g. "handlers" in handlers.Create) to a project directory.
func (p *project) pkgDir(f *goFile, qualifier string) (string, bool) {
	ipath, ok := f.imports[qualifier]
	if !ok {
		return "", false
	}
	return p.importDir(ipath)
}

func receiverTypeName(fd *ast.FuncDecl) string {
	if fd.Recv == nil || len(fd.Recv.List) == 0 {
		return ""
	}
	return baseTypeName(fd.Recv.List[0].Type)
}

// baseTypeName strips pointers and type parameters: *Store[T] -> Store.
func baseTypeName(e ast.Expr) string {
	switch t := e.(type) {
	case *ast.Ident:
		return t.Name
	case *ast.StarExpr:
		return baseTypeName(t.X)
	case *ast.IndexExpr:
		return baseTypeName(t.X)
	case *ast.IndexListExpr:
		return baseTypeName(t.X)
	}
	return ""
}

// funcsIn returns the plain functions named name declared in dir.
func (p *project) funcsIn(dir, name string) []*funcInfo {
	var out []*funcInfo
	for _, fi := range p.funcs[name] {
		if fi.recv == "" && fi.file.dir == dir {
			out = append(out, fi)
		}
	}
	return out
}

// methodsOf returns methods named name on the type (dir, typeName).
func (p *project) methodsOf(dir, typeName, name string) []*funcInfo {
	var out []*funcInfo
	for _, fi := range p.funcs[name] {
		if fi.recv == typeName && fi.file.dir == dir {
			out = append(out, fi)
		}
	}
	return out
}

// methodsNamed returns every method named name, preferring those declared in preferDir.
func (p *project) methodsNamed(name, preferDir string) []*funcInfo {
	var same, all []*funcInfo
	for _, fi := range p.funcs[name] {
		if fi.recv == "" {
			continue
		}
		all = append(all, fi)
		if fi.file.dir == preferDir {
			same = append(same, fi)
		}
	}
	if len(same) > 0 {
		return same
	}
	return all
}

// lookupType finds a declared type named by expr (Ident or pkg.Ident) as seen from f.
func (p *project) lookupType(f *goFile, expr ast.Expr) *typeInfo {
	var dir, name string
	switch t := expr.(type) {
	case *ast.Ident:
		if lt := p.localTypeAt(f, t); lt != nil {
			return lt
		}
		dir, name = f.dir, t.Name
	case *ast.SelectorExpr:
		q, ok := t.X.(*ast.Ident)
		if !ok {
			return nil
		}
		d, ok := p.pkgDir(f, q.Name)
		if !ok {
			return nil
		}
		dir, name = d, t.Sel.Name
	case *ast.StarExpr:
		return p.lookupType(f, t.X)
	case *ast.IndexExpr:
		return p.lookupType(f, t.X)
	case *ast.IndexListExpr:
		return p.lookupType(f, t.X)
	default:
		return nil
	}
	for _, ti := range p.types[name] {
		if ti.file.dir == dir {
			return ti
		}
	}
	return nil
}

// localTypeAt returns the innermost function-local type named by id at its position.
func (p *project) localTypeAt(f *goFile, id *ast.Ident) *typeInfo {
	if !id.Pos().IsValid() {
		return nil
	}
	var best *localType
	for i := range p.locals[f] {
		lt := &p.locals[f][i]
		if lt.ti.spec.Name.Name != id.Name || id.Pos() < lt.from || id.Pos() >= lt.to {
			continue
		}
		if best == nil || lt.to-lt.from < best.to-best.from {
			best = lt
		}
	}
	if best == nil {
		return nil
	}
	return best.ti
}

// lookupValue finds a package-level var/const named by expr (Ident or pkg.Ident) as seen from f.
func (p *project) lookupValue(f *goFile, expr ast.Expr) *valueInfo {
	var dir, name string
	switch t := expr.(type) {
	case *ast.Ident:
		dir, name = f.dir, t.Name
	case *ast.SelectorExpr:
		q, ok := t.X.(*ast.Ident)
		if !ok {
			return nil
		}
		d, ok := p.pkgDir(f, q.Name)
		if !ok {
			return nil
		}
		dir, name = d, t.Sel.Name
	default:
		return nil
	}
	for _, vi := range p.values[name] {
		if vi.file.dir == dir {
			return vi
		}
	}
	return nil
}

// structFieldType returns the type of field name on the struct type t (following embedded structs).
func (p *project) structFieldType(t tref, name string, depth int) tref {
	if depth > 5 || !t.ok() {
		return tref{}
	}
	ti := p.lookupType(t.file, t.expr)
	if ti == nil {
		return tref{}
	}
	st, ok := ti.spec.Type.(*ast.StructType)
	if !ok || st.Fields == nil {
		return tref{}
	}
	for _, field := range st.Fields.List {
		for _, n := range field.Names {
			if n.Name == name {
				return tref{field.Type, ti.file}
			}
		}
	}
	for _, field := range st.Fields.List {
		if len(field.Names) == 0 {
			if r := p.structFieldType(tref{field.Type, ti.file}, name, depth+1); r.ok() {
				return r
			}
		}
	}
	return tref{}
}

// funcScope tracks what is known about the identifiers of one function body.
type funcScope struct {
	p      *project
	file   *goFile
	fn     *funcInfo // nil for function literals not inside an indexed declaration
	vars   map[string]tref
	values map[string]ast.Expr // ident -> last assigned value expression
}

// newFuncScope builds a scope for the given signature and body.
func (p *project) newFuncScope(file *goFile, fn *funcInfo, ftype *ast.FuncType, body *ast.BlockStmt) *funcScope {
	s := &funcScope{p: p, file: file, fn: fn, vars: make(map[string]tref), values: make(map[string]ast.Expr)}
	if fn != nil && fn.decl.Recv != nil {
		for _, field := range fn.decl.Recv.List {
			for _, n := range field.Names {
				s.vars[n.Name] = tref{field.Type, file}
			}
		}
	}
	if ftype != nil {
		s.addFields(ftype.Params)
		s.addFields(ftype.Results)
	}
	if body != nil {
		s.collect(body)
	}
	return s
}

func (s *funcScope) addFields(fl *ast.FieldList) {
	if fl == nil {
		return
	}
	for _, field := range fl.List {
		for _, n := range field.Names {
			s.vars[n.Name] = tref{field.Type, s.file}
		}
	}
}

// collect records declared and assigned local variable types in source order.
func (s *funcScope) collect(body *ast.BlockStmt) {
	ast.Inspect(body, func(n ast.Node) bool {
		switch st := n.(type) {
		case *ast.FuncLit:
			s.addFields(st.Type.Params)
		case *ast.GenDecl:
			if st.Tok != token.VAR && st.Tok != token.CONST {
				return true
			}
			for _, spec := range st.Specs {
				vs, ok := spec.(*ast.ValueSpec)
				if !ok {
					continue
				}
				for i, id := range vs.Names {
					if vs.Type != nil {
						s.vars[id.Name] = tref{vs.Type, s.file}
					} else if i < len(vs.Values) {
						s.assign(id.Name, vs.Values[i], 0)
					}
				}
			}
		case *ast.AssignStmt:
			if len(st.Lhs) == len(st.Rhs) {
				for i, lhs := range st.Lhs {
					if id, ok := lhs.(*ast.Ident); ok && id.Name != "_" {
						s.assign(id.Name, st.Rhs[i], 0)
					}
				}
			} else if len(st.Rhs) == 1 {
				// a, err := f() / v, ok := m[k] / v, ok := x.(T)
				for i, lhs := range st.Lhs {
					if id, ok := lhs.(*ast.Ident); ok && id.Name != "_" {
						s.assign(id.Name, st.Rhs[0], i)
					}
				}
			}
		case *ast.RangeStmt:
			if id, ok := st.Value.(*ast.Ident); ok && id.Name != "_" {
				if t := s.typeOf(st.X); t.ok() {
					if elem := elemType(t); elem.ok() {
						s.vars[id.Name] = elem
					}
				}
			}
		}
		return true
	})
}

func (s *funcScope) assign(name string, rhs ast.Expr, resultIndex int) {
	if resultIndex == 0 {
		s.values[name] = rhs
	}
	if _, isAssert := rhs.(*ast.TypeAssertExpr); isAssert && resultIndex > 0 {
		return // the ", ok" of a type assertion
	}
	var t tref
	if call, ok := rhs.(*ast.CallExpr); ok && resultIndex > 0 {
		t = s.callResult(call, resultIndex)
	} else if resultIndex == 0 {
		t = s.typeOf(rhs)
	}
	if t.ok() {
		s.vars[name] = t
	} else if _, known := s.vars[name]; !known {
		s.vars[name] = tref{}
	}
}

// elemType returns the element type of a slice, array or map type.
func elemType(t tref) tref {
	switch e := t.expr.(type) {
	case *ast.ArrayType:
		return tref{e.Elt, t.file}
	case *ast.MapType:
		return tref{e.Value, t.file}
	case *ast.StarExpr:
		return elemType(tref{e.X, t.file})
	}
	return tref{}
}

var (
	identString = ast.NewIdent("string")
	identInt    = ast.NewIdent("int")
	identInt64  = ast.NewIdent("int64")
	identUint64 = ast.NewIdent("uint64")
	identFloat  = ast.NewIdent("float64")
	identBool   = ast.NewIdent("bool")
)

// knownCallResults maps common standard-library calls to their result type.
var knownCallResults = map[string]*ast.Ident{
	"strconv.Itoa": identString, "strconv.FormatInt": identString, "strconv.FormatFloat": identString,
	"strconv.FormatBool": identString, "strconv.Quote": identString, "fmt.Sprintf": identString,
	"fmt.Sprint": identString, "strings.Join": identString, "strings.ToLower": identString,
	"strings.ToUpper": identString, "strings.TrimSpace": identString, "strings.Repeat": identString,
	"strconv.Atoi": identInt, "strconv.ParseInt": identInt64, "strconv.ParseUint": identUint64,
	"strconv.ParseFloat": identFloat, "strconv.ParseBool": identBool,
}

var timeNowType = &ast.SelectorExpr{X: ast.NewIdent("time"), Sel: ast.NewIdent("Time")}

// typeOf infers the static type of expr, or returns an empty tref when it can't.
func (s *funcScope) typeOf(expr ast.Expr) tref {
	return s.typeOfDepth(expr, 0)
}

func (s *funcScope) typeOfDepth(expr ast.Expr, depth int) tref {
	if depth > 8 || expr == nil {
		return tref{}
	}
	switch e := expr.(type) {
	case *ast.ParenExpr:
		return s.typeOfDepth(e.X, depth+1)
	case *ast.Ident:
		if t, ok := s.vars[e.Name]; ok {
			return t
		}
		switch e.Name {
		case "true", "false":
			return tref{identBool, s.file}
		}
		if vi := s.p.lookupValue(s.file, e); vi != nil {
			return s.p.valueType(vi, depth+1)
		}
	case *ast.BasicLit:
		switch e.Kind {
		case token.INT:
			return tref{identInt, s.file}
		case token.FLOAT:
			return tref{identFloat, s.file}
		case token.STRING, token.CHAR:
			return tref{identString, s.file}
		}
	case *ast.CompositeLit:
		if e.Type != nil {
			return tref{e.Type, s.file}
		}
	case *ast.UnaryExpr:
		if e.Op == token.AND || e.Op == token.SUB || e.Op == token.ADD {
			return s.typeOfDepth(e.X, depth+1)
		}
		if e.Op == token.NOT {
			return tref{identBool, s.file}
		}
	case *ast.StarExpr:
		return s.typeOfDepth(e.X, depth+1)
	case *ast.BinaryExpr:
		switch e.Op {
		case token.EQL, token.NEQ, token.LSS, token.GTR, token.LEQ, token.GEQ, token.LAND, token.LOR:
			return tref{identBool, s.file}
		}
		if t := s.typeOfDepth(e.X, depth+1); t.ok() {
			return t
		}
		return s.typeOfDepth(e.Y, depth+1)
	case *ast.TypeAssertExpr:
		if e.Type != nil {
			return tref{e.Type, s.file}
		}
	case *ast.IndexExpr:
		return elemType(s.typeOfDepth(e.X, depth+1))
	case *ast.SliceExpr:
		return s.typeOfDepth(e.X, depth+1)
	case *ast.SelectorExpr:
		if q, ok := e.X.(*ast.Ident); ok {
			if _, isVar := s.vars[q.Name]; !isVar {
				if vi := s.p.lookupValue(s.file, e); vi != nil {
					return s.p.valueType(vi, depth+1)
				}
			}
		}
		if base := s.typeOfDepth(e.X, depth+1); base.ok() {
			return s.p.structFieldType(base, e.Sel.Name, 0)
		}
	case *ast.CallExpr:
		return s.callResult(e, 0)
	case *ast.FuncLit:
		return tref{e.Type, s.file}
	}
	return tref{}
}

// callResult returns the type of the index-th result of call.
func (s *funcScope) callResult(call *ast.CallExpr, index int) tref {
	switch fn := call.Fun.(type) {
	case *ast.Ident:
		switch fn.Name {
		case "new":
			if len(call.Args) == 1 && index == 0 {
				return tref{call.Args[0], s.file}
			}
		case "len", "cap":
			return tref{identInt, s.file}
		case "string", "int", "int64", "int32", "uint", "uint64", "float64", "float32", "bool":
			return tref{fn, s.file}
		case "make", "append":
			if len(call.Args) > 0 && index == 0 {
				if fn.Name == "make" {
					return tref{call.Args[0], s.file}
				}
				return s.typeOf(call.Args[0])
			}
		}
	case *ast.SelectorExpr:
		if q, ok := fn.X.(*ast.Ident); ok {
			if t, ok := knownCallResults[q.Name+"."+fn.Sel.Name]; ok && index == 0 {
				return tref{t, s.file}
			}
			if q.Name == "time" && fn.Sel.Name == "Now" && index == 0 {
				return tref{timeNowType, s.file}
			}
		}
		if fn.Sel.Name == "Error" || fn.Sel.Name == "String" {
			if len(call.Args) == 0 && index == 0 {
				return tref{identString, s.file}
			}
		}
	case *ast.ParenExpr, *ast.ArrayType, *ast.MapType:
		// conversion: []byte(x), (T)(x)
		if index == 0 {
			return tref{call.Fun, s.file}
		}
	}
	// Conversion to a named project type: UserID(x)
	if ti := s.p.lookupType(s.file, call.Fun); ti != nil && index == 0 {
		return tref{call.Fun, s.file}
	}
	targets := s.resolveCallee(call.Fun)
	if len(targets) != 1 {
		return tref{}
	}
	return resultType(targets[0], index)
}

// resultType returns the index-th declared result of fi, skipping nothing.
func resultType(fi *funcInfo, index int) tref {
	res := fi.decl.Type.Results
	if res == nil {
		return tref{}
	}
	i := 0
	for _, field := range res.List {
		n := len(field.Names)
		if n == 0 {
			n = 1
		}
		for j := 0; j < n; j++ {
			if i == index {
				return tref{field.Type, fi.file}
			}
			i++
		}
	}
	return tref{}
}

// valueType infers the type of a package-level var/const.
func (p *project) valueType(vi *valueInfo, depth int) tref {
	if vi.spec.Type != nil {
		return tref{vi.spec.Type, vi.file}
	}
	if vi.index < len(vi.spec.Values) {
		s := &funcScope{p: p, file: vi.file, vars: map[string]tref{}, values: map[string]ast.Expr{}}
		return s.typeOfDepth(vi.spec.Values[vi.index], depth+1)
	}
	return tref{}
}

// resolveCallee resolves a call's function expression to project declarations.
// Ambiguous method names resolve to every candidate; callers decide whether that is acceptable.
func (s *funcScope) resolveCallee(fun ast.Expr) []*funcInfo {
	switch f := fun.(type) {
	case *ast.Ident:
		if _, isVar := s.vars[f.Name]; isVar {
			return nil
		}
		return s.p.funcsIn(s.file.dir, f.Name)
	case *ast.IndexExpr: // generic instantiation: Bind[T](c)
		return s.resolveCallee(f.X)
	case *ast.IndexListExpr:
		return s.resolveCallee(f.X)
	case *ast.SelectorExpr:
		if q, ok := f.X.(*ast.Ident); ok {
			if _, isVar := s.vars[q.Name]; !isVar {
				if dir, ok := s.p.pkgDir(s.file, q.Name); ok {
					return s.p.funcsIn(dir, f.Sel.Name)
				}
				if _, external := s.file.imports[q.Name]; external {
					return nil
				}
			}
		}
		if recvT := s.typeOf(f.X); recvT.ok() {
			if ti := s.p.lookupType(recvT.file, recvT.expr); ti != nil {
				if ms := s.p.methodsOf(ti.file.dir, ti.spec.Name.Name, f.Sel.Name); len(ms) > 0 {
					return ms
				}
				// Interface-typed or embedded: fall through to name-based lookup.
				if _, isStruct := ti.spec.Type.(*ast.StructType); isStruct {
					if m := s.p.promotedMethod(ti, f.Sel.Name, 0); m != nil {
						return []*funcInfo{m}
					}
				}
			} else {
				return nil // a known type from outside the project
			}
		}
		return s.p.methodsNamed(f.Sel.Name, s.file.dir)
	}
	return nil
}

// promotedMethod finds a method promoted through embedded struct fields.
func (p *project) promotedMethod(ti *typeInfo, name string, depth int) *funcInfo {
	st, ok := ti.spec.Type.(*ast.StructType)
	if !ok || st.Fields == nil || depth > 4 {
		return nil
	}
	for _, field := range st.Fields.List {
		if len(field.Names) != 0 {
			continue
		}
		emb := p.lookupType(ti.file, field.Type)
		if emb == nil {
			continue
		}
		if ms := p.methodsOf(emb.file.dir, emb.spec.Name.Name, name); len(ms) == 1 {
			return ms[0]
		}
		if m := p.promotedMethod(emb, name, depth+1); m != nil {
			return m
		}
	}
	return nil
}

// stringValue resolves a constant string expression: literals, named constants (local or pkg.Name), and + concatenation.
func (p *project) stringValue(f *goFile, expr ast.Expr, depth int) (string, bool) {
	if depth > 8 {
		return "", false
	}
	switch e := expr.(type) {
	case *ast.BasicLit:
		if e.Kind != token.STRING {
			return "", false
		}
		if strings.HasPrefix(e.Value, "`") {
			return strings.Trim(e.Value, "`"), true
		}
		return strings.Trim(e.Value, `"`), true
	case *ast.ParenExpr:
		return p.stringValue(f, e.X, depth+1)
	case *ast.BinaryExpr:
		if e.Op != token.ADD {
			return "", false
		}
		l, ok := p.stringValue(f, e.X, depth+1)
		if !ok {
			return "", false
		}
		r, ok := p.stringValue(f, e.Y, depth+1)
		if !ok {
			return "", false
		}
		return l + r, true
	case *ast.Ident, *ast.SelectorExpr:
		vi := p.lookupValue(f, e)
		if vi == nil || vi.index >= len(vi.spec.Values) {
			return "", false
		}
		return p.stringValue(vi.file, vi.spec.Values[vi.index], depth+1)
	}
	return "", false
}
