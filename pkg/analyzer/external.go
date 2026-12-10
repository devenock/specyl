package analyzer

import (
	"bytes"
	"context"
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Types declared in other modules (a shared DTO module, generated protobuf or
// sqlc code, a dependency's request types) are read from source, the same way
// as project types. `go list -find` locates each package the way the build
// would, honouring replace directives, vendoring and go.work, without
// compiling anything. It runs offline: a module that isn't in the module
// cache or vendor directory stays unknown ({}) instead of being downloaded.

const (
	extPackageBudget = 16 << 20 // bytes of source parsed per package
	extTotalBudget   = 96 << 20 // bytes parsed across all packages
	extListTimeout   = 30 * time.Second
	extMaxSourceFile = 4 << 20
	extDirPrefix     = "ext:"
)

type extPackages struct {
	projectDir string
	goBin      string
	loaded     map[string]string // import path -> dir key ("" when unavailable)
	files      map[string][]*goFile
	methods    map[string]bool // dir + "." + receiver + "." + method
	parsed     int64
	failures   []string // import paths that couldn't be loaded, for the hint
	fset       *token.FileSet
	onTypes    func([]*typeInfo)
}

func newExtPackages(projectDir string) *extPackages {
	e := &extPackages{
		projectDir: projectDir,
		loaded:     make(map[string]string),
		files:      make(map[string][]*goFile),
		methods:    make(map[string]bool),
		fset:       token.NewFileSet(),
	}
	if p, err := exec.LookPath("go"); err == nil {
		e.goBin = p
	}
	return e
}

// lookupExternalType resolves pkg.Name written in f to a type declared in a
// package outside the project, loading that package on first use.
func (p *project) lookupExternalType(f *goFile, sel *ast.SelectorExpr) *typeInfo {
	if p.ext == nil {
		return nil
	}
	q, ok := sel.X.(*ast.Ident)
	if !ok {
		return nil
	}
	ipath, ok := f.imports[q.Name]
	if !ok {
		return nil
	}
	if _, inProject := p.importDir(ipath); inProject {
		return nil
	}
	dir := p.ext.load(p, ipath)
	if dir == "" {
		return nil
	}
	for _, ti := range p.types[sel.Sel.Name] {
		if ti.file.dir == dir {
			return ti
		}
	}
	return nil
}

// validImportPath rejects anything that isn't a plain import path, so a
// crafted import string can't be passed to `go list` as a flag.
func validImportPath(s string) bool {
	if s == "" || s[0] == '-' || s[0] == '/' || s[0] == '.' || strings.Contains(s, "..") || strings.Contains(s, "//") {
		return false
	}
	for _, r := range s {
		ok := r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("._~/+-", r)
		if !ok {
			return false
		}
	}
	return true
}

type listedPackage struct {
	ImportPath string
	Name       string
	Dir        string
	GoFiles    []string
	Error      *struct{ Err string }
}

// load parses the package at ipath and indexes its types, returning its dir
// key, or "" if it can't be loaded.
func (e *extPackages) load(p *project, ipath string) string {
	if dir, done := e.loaded[ipath]; done {
		return dir
	}
	e.loaded[ipath] = ""
	if e.goBin == "" || !validImportPath(ipath) || e.parsed >= extTotalBudget {
		return ""
	}
	pkg, err := e.list(ipath)
	if err != nil || pkg.Dir == "" || len(pkg.GoFiles) == 0 {
		e.failures = append(e.failures, ipath)
		return ""
	}

	dir := extDirPrefix + ipath
	var budget int64
	var newTypes []*typeInfo
	for _, name := range pkg.GoFiles {
		full := filepath.Join(pkg.Dir, filepath.Base(name))
		src, err := readCapped(full, extMaxSourceFile)
		if err != nil {
			continue
		}
		if budget += int64(len(src)); budget > extPackageBudget {
			break
		}
		node, err := parser.ParseFile(e.fset, full, src, parser.SkipObjectResolution)
		if err != nil {
			continue
		}
		f := &goFile{path: full, dir: dir, ast: node, imports: importTable(node)}
		e.files[dir] = append(e.files[dir], f)
		for _, decl := range node.Decls {
			switch d := decl.(type) {
			case *ast.FuncDecl:
				if recv := receiverTypeName(d); recv != "" {
					e.methods[dir+"."+recv+"."+d.Name.Name] = true
				}
			case *ast.GenDecl:
				if d.Tok != token.TYPE {
					continue
				}
				for _, spec := range d.Specs {
					if ts, ok := spec.(*ast.TypeSpec); ok && ts.Name.IsExported() {
						ti := &typeInfo{spec: ts, file: f}
						p.types[ts.Name.Name] = append(p.types[ts.Name.Name], ti)
						newTypes = append(newTypes, ti)
					}
				}
			}
		}
	}
	e.parsed += budget
	e.loaded[ipath] = dir
	sort.Slice(newTypes, func(i, j int) bool { return newTypes[i].spec.Name.Name < newTypes[j].spec.Name.Name })
	if e.onTypes != nil {
		e.onTypes(newTypes)
	}
	return dir
}

func (e *extPackages) list(ipath string) (*listedPackage, error) {
	ctx, cancel := context.WithTimeout(context.Background(), extListTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, e.goBin, "list", "-e", "-find", "-json", ipath) // #nosec G204 -- ipath passed validImportPath
	cmd.Dir = e.projectDir
	cmd.Env = append(os.Environ(), "GOTOOLCHAIN=local", "GOPROXY=off", "GOFLAGS=")
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = io.Discard
	if err := cmd.Run(); err != nil {
		return nil, err
	}
	var pkg listedPackage
	if err := json.Unmarshal(out.Bytes(), &pkg); err != nil {
		return nil, err
	}
	if pkg.Error != nil {
		return nil, errString(pkg.Error.Err)
	}
	return &pkg, nil
}

type errString string

func (e errString) Error() string { return string(e) }

func readCapped(path string, limit int64) ([]byte, error) {
	f, err := os.Open(path) // #nosec G304 -- a file go list reported for a dependency package
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, errString("file too large")
	}
	return data, nil
}

// importTable maps the local names a dependency file uses for its imports.
func importTable(node *ast.File) map[string]string {
	out := make(map[string]string)
	for _, imp := range node.Imports {
		ipath := strings.Trim(imp.Path.Value, `"`)
		name := guessPackageName(ipath)
		if imp.Name != nil {
			name = imp.Name.Name
		}
		if name != "_" && name != "." {
			out[name] = ipath
		}
	}
	return out
}

// filesIn returns the parsed files of a package directory, project or external.
func (p *project) filesIn(dir string) []*goFile {
	if strings.HasPrefix(dir, extDirPrefix) {
		if p.ext == nil {
			return nil
		}
		return p.ext.files[dir]
	}
	var out []*goFile
	for _, f := range p.files {
		if f.dir == dir {
			out = append(out, f)
		}
	}
	return out
}

// hasMethod reports whether the type ti declares a method named name.
func (p *project) hasMethod(ti *typeInfo, name string) bool {
	if strings.HasPrefix(ti.file.dir, extDirPrefix) {
		return p.ext != nil && p.ext.methods[ti.file.dir+"."+ti.spec.Name.Name+"."+name]
	}
	return len(p.methodsOf(ti.file.dir, ti.spec.Name.Name, name)) > 0
}

// ExternalTypeFailures lists dependency packages whose types couldn't be read,
// usually because the module isn't downloaded.
func (a *Analyzer) ExternalTypeFailures() []string {
	if a.proj == nil || a.proj.ext == nil {
		return nil
	}
	return a.proj.ext.failures
}
