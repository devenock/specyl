package analyzer

import (
	"go/ast"
	"strings"

	"github.com/devenock/specyl/pkg/models"
)

// Generic types are documented per instantiation: Envelope[User] and
// Envelope[Order] are different shapes, so each gets its own component
// (Envelope_User, Envelope_Order) with the type parameters substituted.

// typeArg is a type argument together with where it was written, so it can
// be resolved in its own file and with the bindings in effect there.
type typeArg struct {
	file *goFile
	expr ast.Expr
	env  map[string]typeArg
}

func (a *Analyzer) currentTypeEnv() map[string]typeArg {
	if n := len(a.typeEnv); n > 0 {
		return a.typeEnv[n-1]
	}
	return nil
}

func (a *Analyzer) withTypeEnv(env map[string]typeArg, fn func()) {
	a.typeEnv = append(a.typeEnv, env)
	defer func() { a.typeEnv = a.typeEnv[:len(a.typeEnv)-1] }()
	fn()
}

// boundTypeParam resolves an identifier that names a type parameter of the
// generic type currently being instantiated.
func (a *Analyzer) boundTypeParam(name string, depth int) (models.Schema, bool) {
	arg, ok := a.currentTypeEnv()[name]
	if !ok {
		return models.Schema{}, false
	}
	var s models.Schema
	a.withTypeEnv(arg.env, func() { s = a.typeSchemaDepth(arg.file, arg.expr, depth+1) })
	return s, true
}

func typeArgsOf(expr ast.Expr) []ast.Expr {
	switch t := expr.(type) {
	case *ast.IndexExpr:
		return []ast.Expr{t.Index}
	case *ast.IndexListExpr:
		return t.Indices
	}
	return nil
}

// instantiate builds the schema of generic type ti applied to the type
// arguments in expr (written in f).
func (a *Analyzer) instantiate(f *goFile, ti *typeInfo, expr ast.Expr, depth int) models.Schema {
	args := typeArgsOf(expr)
	var params []string
	for _, field := range ti.spec.TypeParams.List {
		for _, n := range field.Names {
			params = append(params, n.Name)
		}
	}
	env := make(map[string]typeArg, len(params))
	outer := a.currentTypeEnv()
	for i, p := range params {
		if i < len(args) {
			env[p] = typeArg{file: f, expr: args[i], env: outer}
		}
	}

	st, isStruct := ti.spec.Type.(*ast.StructType)
	if !isStruct || ti.local {
		var s models.Schema
		a.withTypeEnv(env, func() { s = a.typeSchemaDepth(ti.file, ti.spec.Type, depth+1) })
		return s
	}
	name := a.instanceName(f, ti, args)
	ref := models.Schema{Ref: componentRefPrefix + name}
	if _, done := a.typeRegistry[name]; done || a.instBuilding[name] {
		return ref
	}
	a.instBuilding[name] = true
	var s models.Schema
	a.withTypeEnv(env, func() { s = a.structSchema(ti.file, st, 0) })
	delete(a.instBuilding, name)
	a.typeRegistry[name] = s
	return ref
}

// instanceName names a component for ti applied to args: Envelope_User,
// Page_Order, Pair_string_User, Envelope_Page_Order.
func (a *Analyzer) instanceName(f *goFile, ti *typeInfo, args []ast.Expr) string {
	parts := []string{a.compNames[ti]}
	for _, arg := range args {
		parts = append(parts, a.typeArgName(f, arg, a.currentTypeEnv(), 0))
	}
	return strings.Join(parts, "_")
}

func (a *Analyzer) typeArgName(f *goFile, expr ast.Expr, env map[string]typeArg, depth int) string {
	if depth > 8 {
		return "Any"
	}
	switch t := expr.(type) {
	case *ast.Ident:
		if arg, ok := env[t.Name]; ok {
			return a.typeArgName(arg.file, arg.expr, arg.env, depth+1)
		}
		if ti := a.proj.lookupType(f, t); ti != nil {
			if name := a.compNames[ti]; name != "" {
				return name
			}
		}
		return t.Name
	case *ast.StarExpr:
		return a.typeArgName(f, t.X, env, depth+1)
	case *ast.SelectorExpr:
		if ti := a.proj.lookupType(f, t); ti != nil {
			if name := a.compNames[ti]; name != "" {
				return name
			}
		}
		return t.Sel.Name
	case *ast.ArrayType:
		return a.typeArgName(f, t.Elt, env, depth+1) + "List"
	case *ast.MapType:
		return "MapOf" + a.typeArgName(f, t.Value, env, depth+1)
	case *ast.IndexExpr, *ast.IndexListExpr:
		base := a.typeArgName(f, typeBase(t), env, depth+1)
		for _, arg := range typeArgsOf(t) {
			base += "_" + a.typeArgName(f, arg, env, depth+1)
		}
		return base
	case *ast.InterfaceType:
		return "Any"
	}
	return "Any"
}

func typeBase(expr ast.Expr) ast.Expr {
	switch t := expr.(type) {
	case *ast.IndexExpr:
		return t.X
	case *ast.IndexListExpr:
		return t.X
	}
	return expr
}
