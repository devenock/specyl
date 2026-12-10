package annotations

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/devenock/specyl/pkg/models"
)

func WriteSwagAnnotations(projectPath string, endpoints []models.Endpoint, basePath string, typePackageName map[string]string) (written int, err error) {
	root, err := os.OpenRoot(projectPath)
	if err != nil {
		return 0, fmt.Errorf("open project directory: %w", err)
	}
	defer root.Close()

	// Group by (SourceFile, HandlerName); collect all (path, method) per handler
	type key struct{ file, handler string }
	groups := make(map[key][]models.Endpoint)
	for _, ep := range endpoints {
		if ep.SourceFile == "" || ep.HandlerName == "" {
			continue
		}
		k := key{ep.SourceFile, ep.HandlerName}
		groups[k] = append(groups[k], ep)
	}

	for k, eps := range groups {
		n, e := writeSwagToFile(root, projectPath, k.file, k.handler, eps, basePath, typePackageName)
		if e != nil {
			return written, e
		}
		written += n
	}
	return written, nil
}

// SkippedRoutes lists the routes WriteSwagAnnotations can't annotate because
// their handler is an anonymous function (swag reads comments above a named
// declaration), formatted as "METHOD /path" and sorted.
func SkippedRoutes(endpoints []models.Endpoint) []string {
	var out []string
	for _, ep := range endpoints {
		if ep.SourceFile == "" || ep.HandlerName == "" {
			out = append(out, ep.Method+" "+ep.Path)
		}
	}
	sort.Strings(out)
	return out
}

func writeSwagToFile(root *os.Root, projectPath, filePath, handlerName string, endpoints []models.Endpoint, basePath string, typePackageName map[string]string) (int, error) {
	if len(endpoints) == 0 {
		return 0, nil
	}
	ep := endpoints[0] // use first for summary, description, tags, params, body, response

	rel, err := filepath.Rel(projectPath, filePath)
	if err != nil {
		return 0, fmt.Errorf("resolve %s relative to project: %w", filePath, err)
	}

	info, err := root.Lstat(rel)
	if err != nil {
		return 0, fmt.Errorf("stat %s: %w", filePath, err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return 0, fmt.Errorf("refusing to follow symlink %s", filePath)
	}

	content, err := root.ReadFile(rel)
	if err != nil {
		return 0, fmt.Errorf("read %s: %w", filePath, err)
	}

	fset := token.NewFileSet()
	node, err := parser.ParseFile(fset, filePath, content, parser.ParseComments)
	if err != nil {
		return 0, fmt.Errorf("parse %s: %w", filePath, err)
	}

	var funcLine int
	for _, decl := range node.Decls {
		fd, ok := decl.(*ast.FuncDecl)
		if !ok || fd.Name.Name != handlerName {
			continue
		}
		funcLine = fset.Position(fd.Pos()).Line
		break
	}
	if funcLine == 0 {
		return 0, nil
	}

	block := buildSwagBlock(ep, endpoints, basePath, node.Name.Name, node.Imports, typePackageName)
	newContent := insertOrReplaceSwagBlock(content, funcLine, block)
	if string(newContent) == string(content) {
		return 0, nil
	}
	if err := root.WriteFile(rel, newContent, 0644); err != nil {
		return 0, fmt.Errorf("write %s: %w", filePath, err)
	}
	return 1, nil
}

func buildSwagBlock(ep models.Endpoint, all []models.Endpoint, basePath, handlerPkg string, handlerImports []*ast.ImportSpec, typePackageName map[string]string) []string {
	var lines []string
	lines = append(lines, "// @Summary "+escapeSwagLine(ep.Summary))
	if ep.Description != "" {
		lines = append(lines, "// @Description "+escapeSwagLine(ep.Description))
	}
	if len(ep.Tags) > 0 {
		escapedTags := make([]string, len(ep.Tags))
		for i, t := range ep.Tags {
			escapedTags[i] = escapeSwagLine(t)
		}
		lines = append(lines, "// @Tags "+strings.Join(escapedTags, ","))
	}
	qualify := func(name string) string {
		return qualifyTypeName(name, handlerPkg, handlerImports, typePackageName)
	}

	var accepts []string
	if ep.RequestBody != nil {
		accepts = mediaKeys(ep.RequestBody.Content)
	}
	if len(accepts) == 0 {
		accepts = []string{"application/json"}
	}
	produces := map[string]bool{}
	for _, r := range ep.Responses {
		for m := range r.Content {
			produces[m] = true
		}
	}
	if len(produces) == 0 {
		produces["application/json"] = true
	}
	lines = append(lines, "// @Accept "+swagMimes(accepts))
	lines = append(lines, "// @Produce "+swagMimes(sortedSet(produces)))

	for _, p := range ep.Parameters {
		in := p.In
		if in == "" {
			in = "path"
		}
		if in == "cookie" {
			continue // swag (Swagger 2.0) has no cookie parameters
		}
		lines = append(lines, paramLine(p.Name, in, swagParamType(p.Schema), p.Required || in == "path", p.Description))
	}
	if ep.RequestBody != nil {
		media := ""
		if ms := mediaKeys(ep.RequestBody.Content); len(ms) > 0 {
			media = ms[0]
		}
		c := ep.RequestBody.Content[media]
		if media == "multipart/form-data" || media == "application/x-www-form-urlencoded" {
			required := map[string]bool{}
			for _, r := range c.Schema.Required {
				required[r] = true
			}
			for _, name := range sortedKeys(c.Schema.Properties) {
				lines = append(lines, paramLine(name, "formData", swagParamType(c.Schema.Properties[name]), required[name], ""))
			}
		} else {
			typeName := componentName(c.Schema)
			if typeName == "" {
				typeName = ep.RequestTypeName
			}
			typeName = qualify(typeName)
			if typeName == "" {
				typeName = "object"
			}
			lines = append(lines, fmt.Sprintf("// @Param request body %s true \"Request body\"", typeName))
		}
	}

	codes := make([]int, 0, len(ep.Responses))
	for code := range ep.Responses {
		codes = append(codes, code)
	}
	sort.Ints(codes)
	for _, code := range codes {
		keyword := "@Failure"
		if code >= 200 && code < 300 {
			keyword = "@Success"
		}
		resp := ep.Responses[code]
		desc := strconv.Quote(http.StatusText(code))
		if ms := mediaKeys(resp.Content); len(ms) > 0 {
			lines = append(lines, fmt.Sprintf("// %s %d %s %s", keyword, code, swagType(resp.Content[ms[0]].Schema, qualify), desc))
		} else {
			lines = append(lines, fmt.Sprintf("// %s %d %s", keyword, code, desc))
		}
		for _, name := range sortedKeys(resp.Headers) {
			t := swagParamType(resp.Headers[name].Schema)
			lines = append(lines, fmt.Sprintf("// @Header %d {%s} %s %q", code, t, escapeSwagLine(name), name))
		}
	}
	for _, req := range ep.Security {
		for _, name := range sortedKeys(req) {
			line := "// @Security " + escapeSwagLine(name)
			if scopes := req[name]; len(scopes) > 0 {
				line += "[" + escapeSwagLine(strings.Join(scopes, ", ")) + "]"
			}
			lines = append(lines, line)
		}
	}
	for _, e := range all {
		path := escapeSwagLine(e.Path)
		if basePath != "" {
			path = strings.TrimSuffix(escapeSwagLine(basePath), "/") + "/" + strings.TrimPrefix(path, "/")
		}
		lines = append(lines, fmt.Sprintf("// @Router %s [%s]", path, strings.ToLower(e.Method)))
	}
	return lines
}

func paramLine(name, in, typ string, required bool, desc string) string {
	if desc == "" {
		desc = name
	}
	return fmt.Sprintf("// @Param %s %s %s %t %q", escapeSwagLine(name), in, typ, required, escapeSwagLine(desc))
}

// swagParamType maps a schema to swag's parameter types.
func swagParamType(s models.Schema) string {
	if s.Format == "binary" {
		return "file"
	}
	if isPrimitive(s.Type) {
		return s.Type
	}
	return "string"
}

// mediaKeys lists a content map's media types, JSON first.
func mediaKeys(content map[string]models.Content) []string {
	keys := sortedKeys(content)
	sort.SliceStable(keys, func(i, j int) bool { return keys[i] == "application/json" && keys[j] != "application/json" })
	return keys
}

var swagMimeAliases = map[string]string{
	"application/json": "json", "application/xml": "xml", "text/plain": "plain", "text/html": "html",
	"multipart/form-data": "mpfd", "application/x-www-form-urlencoded": "x-www-form-urlencoded",
	"application/octet-stream": "octet-stream", "application/yaml": "application/yaml",
}

// swagMimes renders media types the way swag's @Accept/@Produce expect (aliases where swag has one).
func swagMimes(media []string) string {
	out := make([]string, 0, len(media))
	for _, m := range media {
		if alias, ok := swagMimeAliases[m]; ok {
			m = alias
		}
		out = append(out, m)
	}
	return strings.Join(out, ",")
}

func sortedSet(set map[string]bool) []string {
	keys := make([]string, 0, len(set))
	for k := range set {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	sort.SliceStable(keys, func(i, j int) bool { return keys[i] == "application/json" && keys[j] != "application/json" })
	return keys
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// componentName is the components/schemas name a schema refers to ("" when it is not a $ref).
func componentName(s models.Schema) string {
	return strings.TrimPrefix(s.Ref, "#/components/schemas/")
}

// swagType renders a response schema as swag's "{kind} Type" pair.
func swagType(s models.Schema, qualify func(string) string) string {
	if name := componentName(s); name != "" {
		return "{object} " + qualify(name)
	}
	if s.Type == "array" && s.Items != nil {
		if name := componentName(*s.Items); name != "" {
			return "{array} " + qualify(name)
		}
		if isPrimitive(s.Items.Type) {
			return "{array} " + s.Items.Type
		}
	}
	if s.Format == "binary" {
		return "{file} file"
	}
	if isPrimitive(s.Type) {
		return "{" + s.Type + "} " + s.Type
	}
	return "{object} object"
}

func isPrimitive(t string) bool {
	return t == "string" || t == "integer" || t == "number" || t == "boolean"
}

// qualifyTypeName prefixes a type with the import alias the handler file uses for its package.
// typeName may already be package-qualified ("users.Response", as component names are on collisions).
func qualifyTypeName(typeName, handlerPkg string, handlerImports []*ast.ImportSpec, typePackageName map[string]string) string {
	if typeName == "" {
		return ""
	}
	declPkg := typePackageName[typeName]
	if i := strings.LastIndex(typeName, "."); i >= 0 {
		parts := strings.Split(typeName[:i], ".")
		declPkg, typeName = parts[len(parts)-1], typeName[i+1:]
	}
	if declPkg == "" || declPkg == handlerPkg {
		return typeName
	}
	for _, imp := range handlerImports {
		path := strings.Trim(imp.Path.Value, `"`)
		alias := path
		if idx := strings.LastIndex(path, "/"); idx >= 0 {
			alias = path[idx+1:]
		}
		if imp.Name != nil {
			alias = imp.Name.Name
		}
		if alias == declPkg {
			return alias + "." + typeName
		}
	}
	return typeName
}

func escapeSwagLine(s string) string {
	s = strings.ReplaceAll(s, "\n", " ")
	return strings.TrimSpace(s)
}

// isSwagLine reports whether line is a swag annotation ("// @Keyword ..."). Plain
// comments that merely contain an @ (an email, a @mention) are not.
func isSwagLine(line string) bool {
	text, ok := strings.CutPrefix(strings.TrimSpace(line), "//")
	return ok && strings.HasPrefix(strings.TrimSpace(text), "@")
}

// insertOrReplaceSwagBlock inserts the swag block before the function at funcLine, replacing any swag
// annotation lines directly above it.
func insertOrReplaceSwagBlock(content []byte, funcLine int, block []string) []byte {
	lines := strings.Split(string(content), "\n")
	if funcLine < 1 || funcLine > len(lines) {
		return content
	}
	insertAt := funcLine - 1 // 0-based index of the function line

	start := insertAt
	for start > 0 && isSwagLine(lines[start-1]) {
		start--
	}

	var newLines []string
	newLines = append(newLines, lines[:start]...)
	newLines = append(newLines, block...)
	newLines = append(newLines, lines[insertAt:]...)
	return []byte(strings.Join(newLines, "\n"))
}

// oauth2Definition writes a declared OAuth2 scheme in swag's syntax. Swagger
// 2.0 allows one flow per scheme, so the first of authorization code, client
// credentials, password and implicit is used.
func oauth2Definition(name string, flows *models.OAuthFlows) []string {
	if flows == nil {
		return nil
	}
	for _, f := range []struct {
		flow *models.OAuthFlow
		kind string
	}{
		{flows.AuthorizationCode, "accessCode"},
		{flows.ClientCredentials, "application"},
		{flows.Password, "password"},
		{flows.Implicit, "implicit"},
	} {
		if f.flow == nil {
			continue
		}
		lines := []string{"// @securityDefinitions.oauth2." + f.kind + " " + escapeSwagLine(name)}
		if f.flow.TokenURL != "" {
			lines = append(lines, "// @tokenUrl "+escapeSwagLine(f.flow.TokenURL))
		}
		if f.flow.AuthorizationURL != "" {
			lines = append(lines, "// @authorizationUrl "+escapeSwagLine(f.flow.AuthorizationURL))
		}
		for _, sc := range sortedKeys(f.flow.Scopes) {
			lines = append(lines, "// @scope."+escapeSwagLine(sc)+" "+escapeSwagLine(f.flow.Scopes[sc]))
		}
		return lines
	}
	return nil
}

// SecurityDefinitions returns the swag general-API-info lines (for the file swag init -g reads,
// usually main.go) that declare the schemes the written @Security lines reference. They are
// printed rather than written: that block's location and layout are the project's own.
//
// swag emits Swagger 2.0, which has no bearer type, so bearer and custom Authorization schemes
// become apiKey definitions on the Authorization header (swag's documented convention), and
// cookie keys — which Swagger 2.0 cannot express — are listed as a comment.
func SecurityDefinitions(schemes map[string]models.SecurityScheme) []string {
	var lines []string
	for _, name := range sortedKeys(schemes) {
		s := schemes[name]
		switch {
		case s.Type == "http" && s.Scheme == "basic":
			lines = append(lines, "// @securityDefinitions.basic "+name)
		case s.Type == "http":
			lines = append(lines,
				"// @securityDefinitions.apikey "+name,
				"// @in header",
				"// @name Authorization",
				`// @description Type "Bearer" followed by a space and the token.`)
		case s.Type == "oauth2":
			lines = append(lines, oauth2Definition(name, s.Flows)...)
		case s.Type == "openIdConnect":
			lines = append(lines, "// ("+name+": OpenID Connect — Swagger 2.0 has no such scheme; documented in openapi.yaml only)")
		case s.In == "cookie":
			lines = append(lines, "// ("+name+": cookie "+s.Name+" — Swagger 2.0 has no cookie auth; documented in openapi.yaml only)")
		default:
			lines = append(lines,
				"// @securityDefinitions.apikey "+name,
				"// @in "+s.In,
				"// @name "+s.Name)
			if s.ValuePrefix != "" {
				lines = append(lines, "// @description Type \""+s.ValuePrefix+"\" followed by a space and the token.")
			}
		}
	}
	return lines
}
