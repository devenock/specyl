package analyzer

import (
	"go/ast"
	"go/token"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"github.com/devenock/specyl/pkg/models"
)

const componentRefPrefix = "#/components/schemas/"

// assignComponentNames gives every struct type a unique components/schemas name: the bare type
// name when it is unique in the project, otherwise package-qualified (users.Response, orders.Response).
func (a *Analyzer) assignComponentNames() {
	a.compNames = make(map[*typeInfo]string)
	a.typePackageName = make(map[string]string)
	names := make([]string, 0, len(a.proj.types))
	for name := range a.proj.types {
		names = append(names, name)
	}
	sort.Strings(names)
	taken := make(map[string]bool)
	a.pinned = make(map[string]string, len(a.config.SchemaNames))
	a.pinsUsed = make(map[string]bool)
	for _, p := range a.config.SchemaNames {
		a.pinned[p.Type] = p.Name
		taken[p.Name] = true // reserved, so no other type takes a pinned name
	}
	for _, name := range names {
		var structs []*typeInfo
		for _, ti := range a.proj.types[name] {
			if _, ok := ti.spec.Type.(*ast.StructType); ok {
				structs = append(structs, ti)
			}
		}
		sort.Slice(structs, func(i, j int) bool { return structs[i].file.dir < structs[j].file.dir })
		for _, ti := range structs {
			if pin, ok := a.pinnedName(ti); ok {
				a.compNames[ti] = pin
				a.typePackageName[name] = ti.file.ast.Name.Name
				continue
			}
			comp := name
			if len(structs) > 1 || taken[comp] {
				comp = ti.file.ast.Name.Name + "." + name
				if taken[comp] {
					comp = strings.ReplaceAll(strings.Trim(ti.file.dir, "./"), "/", ".") + "." + name
				}
				for n := 2; taken[comp]; n++ {
					comp = ti.file.ast.Name.Name + "." + name + strconv.Itoa(n)
				}
			}
			taken[comp] = true
			a.compNames[ti] = comp
			a.typePackageName[name] = ti.file.ast.Name.Name
		}
	}
	a.takenNames = taken
}

// typeKey identifies a declared type as <import path>.<Name>, the form
// schema_names uses.
func (a *Analyzer) typeKey(ti *typeInfo) string {
	dir := ti.file.dir
	var ipath string
	switch {
	case strings.HasPrefix(dir, extDirPrefix):
		ipath = strings.TrimPrefix(dir, extDirPrefix)
	case a.proj.module == "":
		ipath = dir
	case dir == ".":
		ipath = a.proj.module
	default:
		ipath = a.proj.module + "/" + dir
	}
	return ipath + "." + ti.spec.Name.Name
}

func (a *Analyzer) pinnedName(ti *typeInfo) (string, bool) {
	key := a.typeKey(ti)
	name, ok := a.pinned[key]
	if ok {
		a.pinsUsed[key] = true
	}
	return name, ok
}

// ComponentTypes maps each documented component to the Go type it was built
// from (<import path>.<Name>), the key schema_names takes.
func (a *Analyzer) ComponentTypes() map[string]string {
	out := make(map[string]string)
	for ti, name := range a.compNames {
		if _, documented := a.models[name]; documented {
			out[name] = a.typeKey(ti)
		}
	}
	return out
}

// UnusedSchemaNames lists schema_names entries that matched no documented
// type, usually because the type was renamed or moved.
func (a *Analyzer) UnusedSchemaNames() []string {
	var out []string
	for _, p := range a.config.SchemaNames {
		if !a.pinsUsed[p.Type] {
			out = append(out, p.Type)
		}
	}
	return out
}

// nameExternalTypes names the struct types of a dependency package as it is
// loaded: the bare type name when free, otherwise package-qualified.
func (a *Analyzer) nameExternalTypes(tis []*typeInfo) {
	for _, ti := range tis {
		if _, ok := ti.spec.Type.(*ast.StructType); !ok {
			continue
		}
		if pin, ok := a.pinnedName(ti); ok {
			a.compNames[ti] = pin
			continue
		}
		base := ti.spec.Name.Name
		name := base
		if a.takenNames[name] {
			name = ti.file.ast.Name.Name + "." + base
		}
		for n := 2; a.takenNames[name]; n++ {
			name = ti.file.ast.Name.Name + "." + base + strconv.Itoa(n)
		}
		a.takenNames[name] = true
		a.compNames[ti] = name
	}
}

// lookupAnyType resolves a type in the project, then in dependency packages.
func (a *Analyzer) lookupAnyType(f *goFile, expr ast.Expr) *typeInfo {
	if ti := a.proj.lookupType(f, expr); ti != nil {
		return ti
	}
	switch t := expr.(type) {
	case *ast.SelectorExpr:
		return a.proj.lookupExternalType(f, t)
	case *ast.StarExpr:
		return a.lookupAnyType(f, t.X)
	case *ast.IndexExpr:
		return a.lookupAnyType(f, t.X)
	case *ast.IndexListExpr:
		return a.lookupAnyType(f, t.X)
	}
	return nil
}

// componentSchema returns (building on first use) the schema of a struct component.
func (a *Analyzer) componentSchema(ti *typeInfo) models.Schema {
	name := a.compNames[ti]
	if s, ok := a.typeRegistry[name]; ok {
		return s
	}
	st := ti.spec.Type.(*ast.StructType)
	a.building[ti] = true
	s := a.structSchema(ti.file, st, 0)
	delete(a.building, ti)
	a.typeRegistry[name] = s
	return s
}

// refTo returns a $ref to the struct component ti, registering it for output.
func (a *Analyzer) refTo(ti *typeInfo) models.Schema {
	name := a.compNames[ti]
	if !a.building[ti] {
		a.componentSchema(ti)
	}
	return models.Schema{Ref: componentRefPrefix + name}
}

// structSchema builds an object schema from a struct type, promoting embedded fields.
func (a *Analyzer) structSchema(f *goFile, st *ast.StructType, depth int) models.Schema {
	schema := models.Schema{Type: "object", Properties: map[string]models.Schema{}}
	if st.Fields == nil {
		return schema
	}
	var required []string
	addRequired := func(name string) {
		for _, r := range required {
			if r == name {
				return
			}
		}
		required = append(required, name)
	}
	for _, field := range st.Fields.List {
		tags := parseFieldTags(field.Tag)
		if tags.skip {
			continue
		}
		if len(field.Names) == 0 {
			if tags.name == "" {
				for name, prop := range a.embeddedProperties(f, field.Type, depth) {
					if _, exists := schema.Properties[name]; !exists {
						schema.Properties[name] = prop.schema
						if prop.required {
							addRequired(name)
						}
					}
				}
				continue
			}
			schema.Properties[tags.name] = a.fieldSchema(f, field.Type, tags)
			continue
		}
		for _, n := range field.Names {
			if !n.IsExported() {
				continue
			}
			name := n.Name
			if tags.name != "" {
				name = tags.name
			}
			schema.Properties[name] = a.fieldSchema(f, field.Type, tags)
			if (tags.required || a.config.RequiredByDefault) && !tags.omitempty {
				addRequired(name)
			}
		}
	}
	schema.Required = required
	return schema
}

type embeddedProp struct {
	schema   models.Schema
	required bool
}

// embeddedProperties returns the properties an embedded field promotes into its parent.
func (a *Analyzer) embeddedProperties(f *goFile, expr ast.Expr, depth int) map[string]embeddedProp {
	out := make(map[string]embeddedProp)
	if depth > 6 {
		return out
	}
	if sel, ok := expr.(*ast.SelectorExpr); ok {
		if q, ok := sel.X.(*ast.Ident); ok {
			if ext, ok := externalEmbeddedFields[q.Name+"."+sel.Sel.Name]; ok {
				for name, s := range ext {
					out[name] = embeddedProp{schema: s}
				}
				return out
			}
		}
	}
	ti := a.lookupAnyType(f, expr)
	if ti == nil || a.building[ti] {
		return out
	}
	st, ok := ti.spec.Type.(*ast.StructType)
	if !ok {
		return out
	}
	var s models.Schema
	if inst := unstar(expr); len(typeArgsOf(inst)) > 0 && ti.spec.TypeParams != nil {
		// An embedded generic (struct{ Envelope[User] }) promotes its instantiated fields.
		ref := a.instantiate(f, ti, inst, depth)
		s = a.typeRegistry[strings.TrimPrefix(ref.Ref, componentRefPrefix)]
	} else {
		a.building[ti] = true
		s = a.structSchema(ti.file, st, depth+1)
		delete(a.building, ti)
	}
	req := make(map[string]bool)
	for _, r := range s.Required {
		req[r] = true
	}
	for name, prop := range s.Properties {
		out[name] = embeddedProp{schema: prop, required: req[name]}
	}
	return out
}

// fieldSchema is typeSchema plus everything the field's tags add.
func (a *Analyzer) fieldSchema(f *goFile, expr ast.Expr, tags fieldTags) models.Schema {
	s := a.typeSchema(f, expr)
	if _, isPtr := expr.(*ast.StarExpr); isPtr && s.Ref == "" {
		s.Nullable = true
	}
	if tags.asString && s.Ref == "" && (s.Type == "integer" || s.Type == "number" || s.Type == "boolean") {
		s = models.Schema{Type: "string", Nullable: s.Nullable}
	}
	if s.Ref != "" {
		// OpenAPI 3.0 ignores siblings of $ref, so constraints can't be attached.
		return s
	}
	applyValidationTags(&s, tags)
	return s
}

// typeSchema maps a Go type expression (as written in f) to a schema.
func (a *Analyzer) typeSchema(f *goFile, expr ast.Expr) models.Schema {
	return a.typeSchemaDepth(f, expr, 0)
}

func (a *Analyzer) typeSchemaDepth(f *goFile, expr ast.Expr, depth int) models.Schema {
	if depth > 12 || expr == nil {
		return models.Schema{}
	}
	switch t := expr.(type) {
	case *ast.ParenExpr:
		return a.typeSchemaDepth(f, t.X, depth+1)
	case *ast.StarExpr:
		return a.typeSchemaDepth(f, t.X, depth+1)
	case *ast.Ident:
		if s, ok := a.boundTypeParam(t.Name, depth); ok {
			return s
		}
		if s, ok := builtinSchema(t.Name); ok {
			return s
		}
		if ti := a.proj.lookupType(f, t); ti != nil {
			return a.namedTypeSchema(ti, depth)
		}
		return models.Schema{}
	case *ast.SelectorExpr:
		if q, ok := t.X.(*ast.Ident); ok {
			if s, ok := externalTypeSchemas[q.Name+"."+t.Sel.Name]; ok {
				return s
			}
		}
		if ti := a.lookupAnyType(f, t); ti != nil {
			return a.namedTypeSchema(ti, depth)
		}
		return models.Schema{} // a type whose source isn't available: shape unknown
	case *ast.IndexExpr, *ast.IndexListExpr:
		ti := a.lookupAnyType(f, t)
		if ti == nil {
			return models.Schema{}
		}
		if ti.spec.TypeParams != nil && len(ti.spec.TypeParams.List) > 0 {
			return a.instantiate(f, ti, t, depth)
		}
		return a.namedTypeSchema(ti, depth)
	case *ast.ArrayType:
		if id, ok := t.Elt.(*ast.Ident); ok && (id.Name == "byte" || id.Name == "uint8") {
			return models.Schema{Type: "string", Format: "byte"}
		}
		item := a.typeSchemaDepth(f, t.Elt, depth+1)
		return models.Schema{Type: "array", Items: &item}
	case *ast.MapType:
		value := a.typeSchemaDepth(f, t.Value, depth+1)
		if isEmptySchema(value) {
			return models.Schema{Type: "object", AdditionalProperties: true}
		}
		return models.Schema{Type: "object", AdditionalProperties: value}
	case *ast.StructType:
		return a.structSchema(f, t, depth+1)
	case *ast.InterfaceType:
		return models.Schema{}
	}
	return models.Schema{}
}

// namedTypeSchema resolves a declared project type: structs become $refs, other named types
// resolve to their underlying schema, with an enum when the package declares typed constants.
func (a *Analyzer) namedTypeSchema(ti *typeInfo, depth int) models.Schema {
	// A type with its own encoding isn't written as its fields.
	if a.proj.hasMethod(ti, "MarshalJSON") {
		return models.Schema{Description: "Custom JSON encoding (" + ti.spec.Name.Name + ".MarshalJSON); shape not inferred"}
	}
	if a.proj.hasMethod(ti, "MarshalText") {
		return models.Schema{Type: "string"}
	}
	switch st := ti.spec.Type.(type) {
	case *ast.StructType:
		if !ti.local {
			return a.refTo(ti)
		}
		if a.building[ti] {
			return models.Schema{Type: "object"}
		}
		a.building[ti] = true
		s := a.structSchema(ti.file, st, depth+1)
		delete(a.building, ti)
		return s
	case *ast.InterfaceType, *ast.FuncType, *ast.ChanType:
		return models.Schema{}
	}
	if a.building[ti] {
		return models.Schema{}
	}
	a.building[ti] = true
	s := a.typeSchemaDepth(ti.file, ti.spec.Type, depth+1)
	delete(a.building, ti)
	if enum := a.enumValues(ti); len(enum) > 0 && (s.Type == "string" || s.Type == "integer") {
		s.Enum = enum
	}
	return s
}

// enumValues collects the constants declared with type ti in its package (const ( A Role = "a"; ... )).
func (a *Analyzer) enumValues(ti *typeInfo) []interface{} {
	var out []interface{}
	seen := make(map[string]bool)
	for _, f := range a.proj.filesIn(ti.file.dir) {
		for _, decl := range f.ast.Decls {
			gd, ok := decl.(*ast.GenDecl)
			if !ok || gd.Tok != token.CONST {
				continue
			}
			var lastType ast.Expr
			for _, spec := range gd.Specs {
				vs, ok := spec.(*ast.ValueSpec)
				if !ok {
					continue
				}
				if vs.Type != nil {
					lastType = vs.Type
				} else if len(vs.Values) > 0 {
					lastType = nil // a new untyped group member resets the implicit type
				}
				id, ok := lastType.(*ast.Ident)
				if !ok || id.Name != ti.spec.Name.Name {
					continue
				}
				for i := range vs.Names {
					if i >= len(vs.Values) {
						continue // iota continuation: value not statically known here
					}
					lit, ok := vs.Values[i].(*ast.BasicLit)
					if !ok {
						continue
					}
					var v interface{}
					switch lit.Kind {
					case token.STRING:
						v, _ = strconv.Unquote(lit.Value)
					case token.INT:
						n, err := strconv.Atoi(lit.Value)
						if err != nil {
							continue
						}
						v = n
					default:
						continue
					}
					key := strconv.Quote(lit.Value)
					if !seen[key] {
						seen[key] = true
						out = append(out, v)
					}
				}
			}
		}
	}
	return out
}

func builtinSchema(name string) (models.Schema, bool) {
	switch name {
	case "string":
		return models.Schema{Type: "string"}, true
	case "bool":
		return models.Schema{Type: "boolean"}, true
	case "int", "int8", "int16", "int32", "int64", "rune":
		return models.Schema{Type: "integer", Format: intFormat(name)}, true
	case "uint", "uint8", "uint16", "uint32", "uint64", "uintptr", "byte":
		zero := 0.0
		return models.Schema{Type: "integer", Format: intFormat(name), Minimum: &zero}, true
	case "float32":
		return models.Schema{Type: "number", Format: "float"}, true
	case "float64":
		return models.Schema{Type: "number", Format: "double"}, true
	case "any", "error":
		return models.Schema{}, true
	}
	return models.Schema{}, false
}

func intFormat(name string) string {
	switch name {
	case "int32", "int16", "int8", "uint16", "uint8", "byte", "rune":
		return "int32"
	}
	return "int64"
}

func isEmptySchema(s models.Schema) bool {
	return s.Type == "" && s.Ref == "" && len(s.Properties) == 0 && s.Items == nil
}

// externalTypeSchemas maps well-known types from outside the project to their verified JSON shape.
var externalTypeSchemas = map[string]models.Schema{
	"time.Time":            {Type: "string", Format: "date-time"},
	"time.Duration":        {Type: "integer", Format: "int64"},
	"uuid.UUID":            {Type: "string", Format: "uuid"},
	"json.RawMessage":      {},
	"multipart.FileHeader": {Type: "string", Format: "binary"},
	"json.Number":          {Type: "number"},
	"decimal.Decimal":      {Type: "string"},
	"primitive.ObjectID":   {Type: "string"},
	"gorm.DeletedAt":       {Type: "string", Format: "date-time", Nullable: true},

	"sql.NullString": {Type: "object", Properties: map[string]models.Schema{
		"String": {Type: "string"}, "Valid": {Type: "boolean"},
	}},
	"sql.NullBool": {Type: "object", Properties: map[string]models.Schema{
		"Bool": {Type: "boolean"}, "Valid": {Type: "boolean"},
	}},
	"sql.NullFloat64": {Type: "object", Properties: map[string]models.Schema{
		"Float64": {Type: "number"}, "Valid": {Type: "boolean"},
	}},
	"sql.NullInt64": {Type: "object", Properties: map[string]models.Schema{
		"Int64": {Type: "integer", Format: "int64"}, "Valid": {Type: "boolean"},
	}},
	"sql.NullInt32": {Type: "object", Properties: map[string]models.Schema{
		"Int32": {Type: "integer", Format: "int32"}, "Valid": {Type: "boolean"},
	}},
	"sql.NullInt16": {Type: "object", Properties: map[string]models.Schema{
		"Int16": {Type: "integer"}, "Valid": {Type: "boolean"},
	}},
	"sql.NullByte": {Type: "object", Properties: map[string]models.Schema{
		"Byte": {Type: "integer"}, "Valid": {Type: "boolean"},
	}},
	"sql.NullTime": {Type: "object", Properties: map[string]models.Schema{
		"Time": {Type: "string", Format: "date-time"}, "Valid": {Type: "boolean"},
	}},
}

// externalEmbeddedFields lists the promoted JSON fields of well-known embeddable external structs.
var externalEmbeddedFields = map[string]map[string]models.Schema{
	// gorm.Model has no json tags, so encoding/json uses the Go field names.
	"gorm.Model": {
		"ID":        {Type: "integer", Format: "int64"},
		"CreatedAt": {Type: "string", Format: "date-time"},
		"UpdatedAt": {Type: "string", Format: "date-time"},
		"DeletedAt": {Type: "string", Format: "date-time", Nullable: true},
	},
}

type fieldTags struct {
	name      string
	skip      bool
	omitempty bool
	asString  bool
	required  bool
	rules     []string // binding/validate rules other than "required"
	form      string   // form/query tag name, for query-parameter binding
	example   string
	enums     string
	format    string
}

func parseFieldTags(tag *ast.BasicLit) fieldTags {
	var ft fieldTags
	if tag == nil {
		return ft
	}
	raw, err := strconv.Unquote(tag.Value)
	if err != nil {
		raw = strings.Trim(tag.Value, "`")
	}
	st := reflect.StructTag(raw)

	if jsonTag, ok := st.Lookup("json"); ok {
		parts := strings.Split(jsonTag, ",")
		if parts[0] == "-" && len(parts) == 1 {
			ft.skip = true
			return ft
		}
		ft.name = parts[0]
		for _, opt := range parts[1:] {
			switch opt {
			case "omitempty", "omitzero":
				ft.omitempty = true
			case "string":
				ft.asString = true
			}
		}
	}
	for _, key := range []string{"binding", "validate"} {
		v, ok := st.Lookup(key)
		if !ok {
			continue
		}
		for _, rule := range splitRules(v) {
			if rule == "required" {
				ft.required = true
				continue
			}
			ft.rules = append(ft.rules, rule)
		}
	}
	for _, key := range []string{"form", "query"} {
		if v, ok := st.Lookup(key); ok {
			if name := strings.Split(v, ",")[0]; name != "" && name != "-" {
				ft.form = name
				break
			}
		}
	}
	ft.example = st.Get("example")
	ft.enums = st.Get("enums")
	ft.format = st.Get("format")
	return ft
}

// splitRules splits a validator tag into rules. "dive" ends the field-level rules (the rest apply to elements).
func splitRules(v string) []string {
	var out []string
	for _, r := range strings.Split(v, ",") {
		r = strings.TrimSpace(r)
		if r == "dive" {
			break
		}
		if r != "" && r != "omitempty" {
			out = append(out, r)
		}
	}
	return out
}

// applyValidationTags turns go-playground/validator rules and swag-style tags into schema constraints.
func applyValidationTags(s *models.Schema, tags fieldTags) {
	for _, rule := range tags.rules {
		key, val, _ := strings.Cut(rule, "=")
		switch key {
		case "oneof":
			var enum []interface{}
			for _, v := range strings.Fields(val) {
				enum = append(enum, typedValue(s.Type, strings.Trim(v, "'")))
			}
			s.Enum = enum
		case "min", "gte", "max", "lte", "len", "gt", "lt":
			n, err := strconv.ParseFloat(val, 64)
			if err != nil {
				continue
			}
			applyBound(s, key, n)
		case "email":
			s.Format = "email"
		case "url", "uri", "http_url":
			s.Format = "uri"
		case "uuid", "uuid4", "uuid_rfc4122", "uuid4_rfc4122":
			s.Format = "uuid"
		case "datetime":
			if val == "2006-01-02" {
				s.Format = "date"
			}
		case "ip", "ipv4":
			s.Format = "ipv4"
		case "ipv6":
			s.Format = "ipv6"
		}
	}
	if tags.enums != "" {
		var enum []interface{}
		for _, v := range strings.Split(tags.enums, ",") {
			enum = append(enum, typedValue(s.Type, strings.TrimSpace(v)))
		}
		s.Enum = enum
	}
	if tags.format != "" {
		s.Format = tags.format
	}
	if tags.example != "" {
		s.Example = typedValue(s.Type, tags.example)
	}
}

func applyBound(s *models.Schema, rule string, n float64) {
	i := int(n)
	switch s.Type {
	case "string":
		switch rule {
		case "min", "gte":
			s.MinLength = &i
		case "max", "lte":
			s.MaxLength = &i
		case "len":
			s.MinLength, s.MaxLength = &i, &i
		}
	case "array":
		switch rule {
		case "min", "gte":
			s.MinItems = &i
		case "max", "lte":
			s.MaxItems = &i
		case "len":
			s.MinItems, s.MaxItems = &i, &i
		}
	case "integer", "number":
		switch rule {
		case "min", "gte":
			s.Minimum = &n
		case "max", "lte":
			s.Maximum = &n
		case "gt":
			s.Minimum, s.ExclusiveMinimum = &n, true
		case "lt":
			s.Maximum, s.ExclusiveMaximum = &n, true
		case "len":
			s.Minimum, s.Maximum = &n, &n
		}
	}
}

// typedValue converts a tag string to the JSON type of the schema it describes.
func typedValue(schemaType, v string) interface{} {
	switch schemaType {
	case "integer":
		if n, err := strconv.ParseInt(v, 10, 64); err == nil {
			return n
		}
	case "number":
		if n, err := strconv.ParseFloat(v, 64); err == nil {
			return n
		}
	case "boolean":
		if b, err := strconv.ParseBool(v); err == nil {
			return b
		}
	}
	return v
}

// addSchemaAndRefsToModels adds every component s references, at any depth, to the spec's models.
func (a *Analyzer) addReferencedModels(s models.Schema) {
	visitSchemaRefs(s, func(refName string) {
		if _, done := a.models[refName]; done {
			return // also stops recursion on self-referential types
		}
		if nested, ok := a.typeRegistry[refName]; ok {
			a.models[refName] = nested
			a.addReferencedModels(nested)
		}
	})
}

// addModelsReferencedByEndpoints makes every $ref reachable from an endpoint resolve.
func (a *Analyzer) addModelsReferencedByEndpoints() {
	for _, ep := range a.endpoints {
		for _, p := range ep.Parameters {
			a.addReferencedModels(p.Schema)
		}
		if ep.RequestBody != nil {
			for _, c := range ep.RequestBody.Content {
				a.addReferencedModels(c.Schema)
			}
		}
		for _, resp := range ep.Responses {
			for _, c := range resp.Content {
				a.addReferencedModels(c.Schema)
			}
			for _, h := range resp.Headers {
				a.addReferencedModels(h.Schema)
			}
		}
	}
}

// visitSchemaRefs calls fn with the component name of every $ref in s.
func visitSchemaRefs(s models.Schema, fn func(refName string)) {
	if refName := strings.TrimPrefix(s.Ref, componentRefPrefix); refName != "" {
		fn(refName)
	}
	for _, prop := range s.Properties {
		visitSchemaRefs(prop, fn)
	}
	if s.Items != nil {
		visitSchemaRefs(*s.Items, fn)
	}
	if ap, ok := s.AdditionalProperties.(models.Schema); ok {
		visitSchemaRefs(ap, fn)
	}
}

// humanizeHandlerName turns a handler name like "CreateProduct" into "Create product".
func humanizeHandlerName(name string) string {
	words := splitIdentifier(name)
	if len(words) == 0 {
		return ""
	}
	for i := range words {
		if !isAcronym(words[i]) {
			words[i] = strings.ToLower(words[i])
		}
	}
	r := []rune(words[0])
	r[0] = unicode.ToUpper(r[0])
	words[0] = string(r)
	return strings.Join(words, " ")
}

// splitIdentifier splits CamelCase / snake_case into words, keeping acronyms together (GetUserByID -> Get User By ID).
func splitIdentifier(name string) []string {
	var words []string
	var cur []rune
	runes := []rune(name)
	flush := func() {
		if len(cur) > 0 {
			words = append(words, string(cur))
			cur = nil
		}
	}
	for i, r := range runes {
		switch {
		case r == '_' || r == '-' || r == ' ':
			flush()
		case unicode.IsUpper(r):
			prevLower := i > 0 && (unicode.IsLower(runes[i-1]) || unicode.IsDigit(runes[i-1]))
			nextLower := i+1 < len(runes) && unicode.IsLower(runes[i+1])
			prevUpper := i > 0 && unicode.IsUpper(runes[i-1])
			if prevLower || (prevUpper && nextLower) {
				flush()
			}
			cur = append(cur, r)
		default:
			cur = append(cur, r)
		}
	}
	flush()
	return words
}

func isAcronym(w string) bool {
	if len(w) < 2 {
		return false
	}
	for _, r := range w {
		if !unicode.IsUpper(r) && !unicode.IsDigit(r) {
			return false
		}
	}
	return true
}

// lowerCamel turns an identifier into lowerCamelCase for operationIds (GetUserByID -> getUserByID).
func lowerCamel(name string) string {
	words := splitIdentifier(name)
	for i, w := range words {
		if i == 0 {
			if isAcronym(w) {
				words[i] = strings.ToLower(w)
			} else {
				r := []rune(w)
				r[0] = unicode.ToLower(r[0])
				words[i] = string(r)
			}
			continue
		}
		r := []rune(w)
		r[0] = unicode.ToUpper(r[0])
		words[i] = string(r)
	}
	return strings.Join(words, "")
}

func typeExprToName(expr ast.Expr) string {
	switch t := expr.(type) {
	case *ast.Ident:
		return t.Name
	case *ast.StarExpr:
		return typeExprToName(t.X)
	case *ast.SelectorExpr:
		if id, ok := t.X.(*ast.Ident); ok {
			return id.Name + "." + t.Sel.Name
		}
	case *ast.IndexExpr:
		return typeExprToName(t.X)
	case *ast.IndexListExpr:
		return typeExprToName(t.X)
	}
	return ""
}

func unstar(e ast.Expr) ast.Expr {
	if st, ok := e.(*ast.StarExpr); ok {
		return st.X
	}
	return e
}
