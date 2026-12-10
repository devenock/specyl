package analyzer

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/devenock/specyl/internal/projectfs"
	"github.com/devenock/specyl/pkg/config"
	"github.com/devenock/specyl/pkg/models"
)

// Analyzer scans one Go project and builds its APISpec.
type Analyzer struct {
	config *config.Config
	fset   *token.FileSet

	declaredUsed map[string]bool // security_schemes entries matched to middleware
	framework    models.FrameWorkType
	proj         *project
	endpoints    []models.Endpoint
	gaps         []endpointGap

	models          map[string]models.Schema // components emitted in the spec
	typeRegistry    map[string]models.Schema // every struct component built so far
	compNames       map[*typeInfo]string
	takenNames      map[string]bool   // component names in use
	pinned          map[string]string // schema_names: type key -> component name
	pinsUsed        map[string]bool
	building        map[*typeInfo]bool
	instBuilding    map[string]bool      // generic instantiations being built, by component name
	typeEnv         []map[string]typeArg // type-parameter bindings of the instantiations being built
	typePackageName map[string]string

	parseDiagnostics  []ParseDiagnostic
	skippedModules    []string
	authMatches       []string
	securitySchemes   map[string]models.SecurityScheme
	bindHintMatches   []string
	detectedPort      string
	resolvedLocalPort string

	// Failure responses written by auth middleware, keyed by Endpoint security key.
	authFailures map[string]map[int]models.Response

	// Before --tags filtering, so an empty result can be blamed on the filter.
	unfilteredCount int
	allTags         []string

	root *os.Root
}

// endpointGap records what could not be inferred for an endpoint.
type endpointGap struct {
	Method  string
	Path    string
	Handler string
	Reasons []string
}

// Gap is a documented endpoint whose docs are known to be incomplete.
type Gap struct {
	Method  string
	Path    string
	Handler string
	Reasons []string
}

// Gaps returns the endpoints whose handler or success response could not be inferred.
func (a *Analyzer) Gaps() []Gap {
	out := make([]Gap, 0, len(a.gaps))
	for _, g := range a.gaps {
		out = append(out, Gap(g))
	}
	return out
}

func (a *Analyzer) walkProjectDir(fn func(fullPath, rel string, d fs.DirEntry) error) error {
	return fs.WalkDir(a.root.FS(), ".", func(relPath string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Type()&fs.ModeSymlink != 0 {
			return nil
		}
		return fn(filepath.Join(a.config.ProjectPath, relPath), relPath, d)
	})
}

// walkGoFiles calls fn for every non-test .go file in the project, skipping excluded
// directories and nested Go modules (a directory with its own go.mod is a separate project).
func (a *Analyzer) walkGoFiles(fn func(fullPath, rel string) error) error {
	return a.walkProjectDir(func(fullPath, rel string, d fs.DirEntry) error {
		if d.IsDir() {
			if rel == "." {
				return nil
			}
			if a.config.ShouldExclude(rel) {
				return filepath.SkipDir
			}
			if info, err := a.root.Lstat(filepath.Join(rel, "go.mod")); err == nil && info.Mode().IsRegular() {
				a.skippedModules = append(a.skippedModules, filepath.ToSlash(rel))
				return filepath.SkipDir
			}
			return nil
		}
		if filepath.Ext(fullPath) != ".go" || strings.HasSuffix(fullPath, "_test.go") {
			return nil
		}
		return fn(fullPath, rel)
	})
}

func (a *Analyzer) rootReadFile(rel string) ([]byte, error) {
	info, err := a.root.Lstat(rel)
	if err != nil {
		return nil, err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return nil, os.ErrNotExist
	}
	return a.root.ReadFile(rel)
}

func (a *Analyzer) BindHintMatches() []string {
	return a.bindHintMatches
}

func (a *Analyzer) AuthMiddlewareMatches() []string {
	return a.authMatches
}

type ParseDiagnostic struct {
	File string
	Err  error
}

func (a *Analyzer) Diagnostics() []ParseDiagnostic {
	return a.parseDiagnostics
}

// SkippedModules lists nested Go modules (directories with their own go.mod) that were not scanned.
func (a *Analyzer) SkippedModules() []string {
	return a.skippedModules
}

// NewAnalyzer returns an Analyzer for cfg. Nothing is read until Analyze is called.
func NewAnalyzer(cfg *config.Config) *Analyzer {
	return &Analyzer{
		config:       cfg,
		framework:    models.FrameWorkUnknown,
		models:       make(map[string]models.Schema),
		typeRegistry: make(map[string]models.Schema),
		instBuilding: make(map[string]bool),
		building:     make(map[*typeInfo]bool),
	}
}

// UnfilteredEndpointCount is the number of endpoints found before --tags filtering.
func (a *Analyzer) UnfilteredEndpointCount() int { return a.unfilteredCount }

// Tags lists every tag found in the project, before --tags filtering.
func (a *Analyzer) Tags() []string { return a.allTags }

// GoFileCount is the number of Go files read, excluding nested modules.
func (a *Analyzer) GoFileCount() int {
	if a.proj == nil {
		return 0
	}
	return len(a.proj.files)
}

// Framework is the router the analyzer used, or "unknown".
func (a *Analyzer) Framework() string {
	return string(a.framework)
}

func (a *Analyzer) DetectedPort() string {
	if len(a.config.Servers) > 0 {
		return ""
	}
	return a.resolvedLocalPort
}

// Analyze parses the project, resolves its routes and infers each endpoint's
// parameters, bodies, responses and auth.
func (a *Analyzer) Analyze() (*models.APISpec, error) {
	root, err := os.OpenRoot(a.config.ProjectPath)
	if err != nil {
		return nil, fmt.Errorf("open project directory: %w", err)
	}
	a.root = root
	defer a.root.Close()

	if err := a.loadProject(); err != nil {
		return nil, err
	}

	if a.config.Framework == "" {
		a.detectFramework()
	} else {
		a.framework = models.FrameWorkType(a.config.Framework)
	}

	a.assignComponentNames()
	a.registerDeclaredSchemes()
	for _, f := range a.proj.files {
		ast.Inspect(f.ast, func(n ast.Node) bool {
			a.detectListenPort(f, n)
			return true
		})
	}

	routes := a.discoverRoutes()
	seen := make(map[string]bool)
	for _, rt := range routes {
		key := rt.method + " " + rt.path
		if seen[key] {
			continue
		}
		seen[key] = true
		ep, gap := a.buildEndpoint(rt)
		if !hasSuccessResponse(ep.Responses) {
			ep.Responses[200] = models.Response{
				Description: models.UninferredResponseDescription,
				Content:     map[string]models.Content{"application/json": {Schema: models.Schema{}}},
			}
		}
		a.endpoints = append(a.endpoints, ep)
		if len(gap.Reasons) > 0 {
			a.gaps = append(a.gaps, gap)
		}
	}

	a.unfilteredCount = len(a.endpoints)
	a.allTags = endpointTags(a.endpoints)
	a.endpoints = a.filterEndpointsByTags(a.endpoints)
	a.gaps = a.filterGaps(a.endpoints)
	assignOperationIDs(a.endpoints)
	if err := a.applyErrorResponse(); err != nil {
		return nil, err
	}
	a.addModelsReferencedByEndpoints()

	spec := &models.APISpec{
		Title:           a.config.Title,
		Version:         a.config.Version,
		Description:     a.config.Description,
		BasePath:        a.config.BasePath,
		Endpoints:       a.endpoints,
		Models:          a.models,
		SecuritySchemes: a.usedSecuritySchemes(a.endpoints),
		TypePackageName: a.typePackageName,
	}

	if len(a.config.Servers) > 0 {
		for _, srv := range a.config.Servers {
			spec.Servers = append(spec.Servers, models.Server{URL: srv.URL, Description: srv.Description})
		}
	} else {
		url := detectServerURL(a.config.ProjectPath)
		if a.detectedPort != "" {
			url = "http://localhost:" + a.detectedPort
		}
		if idx := strings.LastIndex(url, ":"); idx >= 0 {
			a.resolvedLocalPort = url[idx+1:]
		}
		spec.Servers = []models.Server{{URL: url, Description: "Development server"}}
	}

	if !a.config.Quiet {
		if len(a.parseDiagnostics) > 0 {
			fmt.Fprintf(os.Stderr, "⚠️  %d file(s) could not be parsed (use -v for detail)\n", len(a.parseDiagnostics))
			if a.config.Verbose {
				for _, d := range a.parseDiagnostics {
					fmt.Fprintf(os.Stderr, "   %s: %v\n", d.File, d.Err)
				}
			}
		}
		if a.config.Verbose {
			if len(a.authMatches) > 0 {
				fmt.Fprintf(os.Stderr, "   Matched as auth middleware: %s\n", strings.Join(a.authMatches, ", "))
			}
			if len(a.bindHintMatches) > 0 {
				fmt.Fprintf(os.Stderr, "   Matched as request-body binding by name hint: %s\n", strings.Join(a.bindHintMatches, ", "))
			}
		}
	}
	return spec, nil
}

// loadProject parses every Go file once and indexes it.
func (a *Analyzer) loadProject() error {
	module := ""
	if data, err := projectfs.ReadFile(a.config.ProjectPath, "go.mod"); err == nil {
		module = modulePath(data)
	}
	a.proj = newProject(module)
	a.proj.ext = newExtPackages(a.config.ProjectPath)
	a.proj.ext.onTypes = a.nameExternalTypes
	fset := token.NewFileSet()
	a.fset = fset
	err := a.walkGoFiles(func(fullPath, rel string) error {
		data, err := a.rootReadFile(rel)
		if err != nil {
			return nil
		}
		node, err := parser.ParseFile(fset, fullPath, data, parser.ParseComments)
		if err != nil {
			a.parseDiagnostics = append(a.parseDiagnostics, ParseDiagnostic{File: fullPath, Err: err})
			return nil
		}
		a.proj.addFile(&goFile{path: fullPath, dir: path.Dir(filepath.ToSlash(rel)), ast: node})
		return nil
	})
	if err != nil {
		return err
	}
	a.proj.finishImports()
	return nil
}

func modulePath(gomod []byte) string {
	for _, line := range strings.Split(string(gomod), "\n") {
		line = strings.TrimSpace(line)
		if rest, ok := strings.CutPrefix(line, "module"); ok && (rest == "" || rest[0] == ' ' || rest[0] == '\t') {
			return strings.Trim(strings.TrimSpace(rest), `"`)
		}
	}
	return ""
}

// filterGaps keeps the gaps of endpoints that survived tag filtering.
func (a *Analyzer) filterGaps(endpoints []models.Endpoint) []endpointGap {
	kept := make(map[string]bool, len(endpoints))
	for _, ep := range endpoints {
		kept[ep.Method+" "+ep.Path] = true
	}
	var out []endpointGap
	for _, g := range a.gaps {
		if kept[g.Method+" "+g.Path] {
			out = append(out, g)
		}
	}
	return out
}

func (a *Analyzer) filterEndpointsByTags(endpoints []models.Endpoint) []models.Endpoint {
	if len(a.config.Tags) == 0 {
		return endpoints
	}
	var include, exclude []string
	for _, f := range a.config.Tags {
		f = strings.TrimSpace(f)
		if f == "" {
			continue
		}
		if strings.HasPrefix(f, "!") {
			exclude = append(exclude, strings.TrimPrefix(f, "!"))
		} else {
			include = append(include, f)
		}
	}
	hasAny := func(epTags, filterTags []string) bool {
		for _, want := range filterTags {
			for _, epTag := range epTags {
				if epTag == want {
					return true
				}
			}
		}
		return false
	}
	var out []models.Endpoint
	for _, ep := range endpoints {
		if hasAny(ep.Tags, exclude) {
			continue
		}
		if len(include) > 0 && !hasAny(ep.Tags, include) {
			continue
		}
		out = append(out, ep)
	}
	return out
}

func hasSuccessResponse(responses map[int]models.Response) bool {
	for code := range responses {
		if code >= 200 && code < 400 {
			return true
		}
	}
	return false
}

func endpointTags(endpoints []models.Endpoint) []string {
	seen := map[string]bool{}
	var tags []string
	for _, ep := range endpoints {
		for _, t := range ep.Tags {
			if !seen[t] {
				seen[t] = true
				tags = append(tags, t)
			}
		}
	}
	sort.Strings(tags)
	return tags
}

func detectServerURL(projectPath string) string {
	data, err := projectfs.ReadFile(projectPath, ".env")
	if err != nil {
		return "http://localhost:8080"
	}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "#") || !strings.Contains(line, "=") {
			continue
		}
		for _, key := range []string{"PORT=", "APP_PORT=", "SERVER_PORT=", "HTTP_PORT="} {
			if strings.HasPrefix(line, key) {
				port := strings.Trim(strings.TrimPrefix(line, key), `"' `)
				if isNumericPort(port) {
					return "http://localhost:" + port
				}
			}
		}
	}
	return "http://localhost:8080"
}

func (a *Analyzer) detectListenPort(f *goFile, n ast.Node) {
	if a.detectedPort != "" {
		return
	}
	call, ok := n.(*ast.CallExpr)
	if !ok || len(call.Args) == 0 {
		return
	}
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return
	}
	var addrArg ast.Expr
	switch sel.Sel.Name {
	case "Run", "Listen", "Start":
		addrArg = call.Args[0]
	case "ListenAndServe":
		if pkg, ok := sel.X.(*ast.Ident); ok && pkg.Name == "http" {
			addrArg = call.Args[0]
		}
	}
	if addrArg == nil {
		return
	}
	addr, ok := a.proj.stringValue(f, addrArg, 0)
	if !ok {
		return
	}
	if port := portFromAddr(addr); port != "" {
		a.detectedPort = port
	}
}

func portFromAddr(addr string) string {
	idx := strings.LastIndex(addr, ":")
	if idx == -1 {
		return ""
	}
	if port := addr[idx+1:]; isNumericPort(port) {
		return port
	}
	return ""
}

// isNumericPort reports whether s is a decimal TCP port in 1-65535.
func isNumericPort(s string) bool {
	n, err := strconv.Atoi(s)
	return err == nil && n >= 1 && n <= 65535 && strconv.Itoa(n) == s
}

var frameworkMarkers = []struct {
	framework string
	marker    string
}{
	{string(models.FrameWorkGin), "github.com/gin-gonic/gin"},
	{string(models.FrameWorkEcho), "github.com/labstack/echo"},
	{string(models.FrameWorkFiber), "github.com/gofiber/fiber"},
	{string(models.FrameWorkGorilla), "github.com/gorilla/mux"},
	{string(models.FrameWorkChi), "github.com/go-chi/chi"},
}

func DetectFrameworks(projectPath string) []string {
	content, err := projectfs.ReadFile(projectPath, "go.mod")
	if err != nil {
		return nil
	}
	var found []string
	for _, fm := range frameworkMarkers {
		for _, line := range strings.Split(string(content), "\n") {
			if strings.Contains(line, "// indirect") {
				continue
			}
			if strings.Contains(line, fm.marker) {
				found = append(found, fm.framework)
				break
			}
		}
	}
	return found
}

func DetectFramework(projectPath string) string {
	frameworks := DetectFrameworks(projectPath)
	if len(frameworks) == 1 {
		return frameworks[0]
	}
	return ""
}

// importedFrameworks lists the frameworks the project's source files actually import.
// unsupportedRouters are routers people commonly use that Specyl has no
// dedicated support for, keyed by import-path prefix.
var unsupportedRouters = map[string]string{
	"github.com/julienschmidt/httprouter": "httprouter",
	"github.com/go-ozzo/ozzo-routing":     "ozzo-routing",
	"github.com/kataras/iris":             "Iris",
	"github.com/beego/beego":              "Beego",
	"github.com/astaxie/beego":            "Beego",
	"github.com/emicklei/go-restful":      "go-restful",
	"github.com/cloudwego/hertz":          "Hertz",
	"github.com/gogf/gf":                  "GoFrame",
	"github.com/uptrace/bunrouter":        "bunrouter",
	"github.com/fasthttp/router":          "fasthttp/router",
	"github.com/go-martini/martini":       "Martini",
	"github.com/dimfeld/httptreemux":      "httptreemux",
	"github.com/gorilla/pat":              "gorilla/pat",
	"github.com/bmizerany/pat":            "pat",
}

// UnsupportedRouter names a router the project imports that Specyl has no
// dedicated support for, or returns "" when there is none.
func (a *Analyzer) UnsupportedRouter() string {
	if a.proj == nil {
		return ""
	}
	for _, f := range a.proj.files {
		for _, imp := range f.ast.Imports {
			ipath := strings.Trim(imp.Path.Value, `"`)
			for prefix, name := range unsupportedRouters {
				if ipath == prefix || strings.HasPrefix(ipath, prefix+"/") {
					return name
				}
			}
		}
	}
	return ""
}

func (a *Analyzer) importedFrameworks() []string {
	found := make(map[string]bool)
	for _, f := range a.proj.files {
		for _, imp := range f.ast.Imports {
			ipath := strings.Trim(imp.Path.Value, `"`)
			for _, fm := range frameworkMarkers {
				if ipath == fm.marker || strings.HasPrefix(ipath, fm.marker+"/") {
					found[fm.framework] = true
				}
			}
		}
	}
	var out []string
	for fw := range found {
		out = append(out, fw)
	}
	sort.Strings(out)
	return out
}

// detectFramework picks the framework from go.mod, falling back to (or disambiguating with)
// what the source actually imports - e.g. a project without go.mod, or one whose go.mod lists
// a second framework only some tooling uses.
func (a *Analyzer) detectFramework() {
	declared := DetectFrameworks(a.config.ProjectPath)
	if len(declared) == 1 {
		a.framework = models.FrameWorkType(declared[0])
		return
	}
	imported := a.importedFrameworks()
	candidates := imported
	if len(declared) > 1 {
		candidates = nil
		for _, d := range declared {
			for _, i := range imported {
				if d == i {
					candidates = append(candidates, d)
				}
			}
		}
	}
	if len(candidates) == 1 {
		a.framework = models.FrameWorkType(candidates[0])
		return
	}
	if (len(declared) > 1 || len(candidates) > 1) && !a.config.Quiet {
		list := declared
		if len(list) <= 1 {
			list = candidates
		}
		fmt.Fprintf(os.Stderr,
			"⚠️  Multiple frameworks detected (%s) — pass --framework to disambiguate. Falling back to generic route detection.\n",
			strings.Join(list, ", "))
	}
	a.framework = models.FrameWorkUnknown
}
