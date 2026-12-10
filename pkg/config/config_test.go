package config

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestValidate_ProjectPathMustExist(t *testing.T) {
	cfg := &Config{ProjectPath: filepath.Join(t.TempDir(), "does-not-exist"), DocType: "swagger"}
	if err := cfg.Validate(); err == nil {
		t.Fatal("expected error for nonexistent project path, got nil")
	}
}

func TestValidate_RejectsUnknownDocType(t *testing.T) {
	cfg := &Config{ProjectPath: t.TempDir(), DocType: "docx"}
	if err := cfg.Validate(); err == nil {
		t.Fatal("expected error for invalid doc type, got nil")
	}
}

func TestValidate_AcceptsSwaggerAndPostman(t *testing.T) {
	for _, dt := range []string{"swagger", "postman"} {
		cfg := &Config{ProjectPath: t.TempDir(), DocType: dt}
		if err := cfg.Validate(); err != nil {
			t.Errorf("DocType %q: unexpected error: %v", dt, err)
		}
	}
}

func TestValidate_FillsDefaults(t *testing.T) {
	cfg := &Config{ProjectPath: t.TempDir(), DocType: "swagger"}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.Output != "./docs" {
		t.Errorf("Output = %q, want ./docs", cfg.Output)
	}
	if cfg.Version != "1.0.0" {
		t.Errorf("Version = %q, want 1.0.0", cfg.Version)
	}
	if cfg.Title != "API Documentation" {
		t.Errorf("Title = %q, want fallback %q (no go.mod present)", cfg.Title, "API Documentation")
	}
	wantExclude := []string{"vendor", "node_modules", ".git", "test", "tests"}
	if len(cfg.Exclude) != len(wantExclude) {
		t.Fatalf("Exclude = %v, want %v", cfg.Exclude, wantExclude)
	}
	for i, v := range wantExclude {
		if cfg.Exclude[i] != v {
			t.Errorf("Exclude[%d] = %q, want %q", i, cfg.Exclude[i], v)
		}
	}
}

func TestValidate_DoesNotOverrideExplicitValues(t *testing.T) {
	cfg := &Config{
		ProjectPath: t.TempDir(),
		DocType:     "swagger",
		Output:      "./out",
		Title:       "My API",
		Version:     "2.0.0",
		Exclude:     []string{"fixtures"},
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.Output != "./out" || cfg.Title != "My API" || cfg.Version != "2.0.0" {
		t.Errorf("Validate overwrote explicit config: %+v", cfg)
	}
	if len(cfg.Exclude) != 1 || cfg.Exclude[0] != "fixtures" {
		t.Errorf("Exclude = %v, want [fixtures]", cfg.Exclude)
	}
}

func TestValidate_TitleFromGoMod(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "go.mod"), "module github.com/acme/my-cool_api\n\ngo 1.24\n")

	cfg := &Config{ProjectPath: dir, DocType: "swagger"}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.Title != "My Cool Api" {
		t.Errorf("Title = %q, want %q", cfg.Title, "My Cool Api")
	}
}

func TestValidate_SymlinkedGoModIsIgnored(t *testing.T) {
	dir := t.TempDir()
	outside := filepath.Join(t.TempDir(), "real.mod")
	writeFile(t, outside, "module should-not-be-read\n")
	if err := os.Symlink(outside, filepath.Join(dir, "go.mod")); err != nil {
		t.Skipf("symlinks not supported on this platform: %v", err)
	}

	cfg := &Config{ProjectPath: dir, DocType: "swagger"}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.Title != "API Documentation" {
		t.Errorf("Title = %q, want fallback (symlinked go.mod must not be followed)", cfg.Title)
	}
}

func TestValidate_RejectsOutputEscapingWorkingDirWhenNotFromFlag(t *testing.T) {
	outside := filepath.Join(t.TempDir(), "elsewhere")
	cfg := &Config{ProjectPath: t.TempDir(), DocType: "swagger", Output: outside}
	if err := cfg.Validate(); err == nil {
		t.Fatal("expected error for Output escaping the working directory, got nil")
	}
}

func TestValidate_AllowsOutputEscapingWorkingDirWhenFromFlag(t *testing.T) {
	outside := filepath.Join(t.TempDir(), "elsewhere")
	cfg := &Config{ProjectPath: t.TempDir(), DocType: "swagger", Output: outside, OutputFromFlag: true}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("unexpected error for explicit --output: %v", err)
	}
}

func TestValidate_AllowsOutputUnderWorkingDir(t *testing.T) {
	for _, out := range []string{"", "./docs", "docs", "./nested/docs"} {
		cfg := &Config{ProjectPath: t.TempDir(), DocType: "swagger", Output: out}
		if err := cfg.Validate(); err != nil {
			t.Errorf("Output=%q: unexpected error: %v", out, err)
		}
	}
}

func TestValidate_RejectsSymlinkedOutputEscapingWorkingDir(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("creating symlinks requires elevated privileges on Windows")
	}
	cwd := t.TempDir()
	if err := os.Symlink(t.TempDir(), filepath.Join(cwd, "docs")); err != nil {
		t.Fatal(err)
	}
	t.Chdir(cwd)

	for _, out := range []string{"./docs", "./docs/api"} {
		cfg := &Config{ProjectPath: cwd, DocType: "swagger", Output: out}
		if err := cfg.Validate(); err == nil {
			t.Errorf("Output=%q: expected error for a symlink resolving outside the working directory, got nil", out)
		}
	}
}

func TestValidate_AllowsSymlinkedOutputInsideWorkingDir(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("creating symlinks requires elevated privileges on Windows")
	}
	cwd := t.TempDir()
	if err := os.Mkdir(filepath.Join(cwd, "real-docs"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(cwd, "real-docs"), filepath.Join(cwd, "docs")); err != nil {
		t.Fatal(err)
	}
	t.Chdir(cwd)

	cfg := &Config{ProjectPath: cwd, DocType: "swagger", Output: "./docs/api"}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestShouldExclude(t *testing.T) {
	cfg := &Config{Exclude: []string{"vendor", ".git"}}
	if !cfg.ShouldExclude("vendor") {
		t.Error("expected vendor to be excluded")
	}
	if cfg.ShouldExclude("git") {
		t.Error("bare \"git\" must not match \".git\" (exact match only)")
	}
	if cfg.ShouldExclude("src") {
		t.Error("src should not be excluded")
	}
}

func TestShouldExclude_PathEntriesMatchFromProjectRoot(t *testing.T) {
	cfg := &Config{Exclude: []string{"./internal/legacy/", `tools\gen`, "vendor"}}
	cases := map[string]bool{
		"internal/legacy":                      true,
		filepath.Join("tools", "gen"):          true,
		"internal/legacy/sub":                  false, // its parent is skipped, so the walk never gets here
		"legacy":                               false,
		"pkg/internal/legacy":                  false,
		filepath.Join("third_party", "vendor"): true,
	}
	for rel, want := range cases {
		if got := cfg.ShouldExclude(rel); got != want {
			t.Errorf("ShouldExclude(%q) = %v, want %v", rel, got, want)
		}
	}
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func TestDetectProjectName_SkipsMajorVersionSuffix(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "go.mod"), "module github.com/acme/billing-api/v2\n\ngo 1.24\n")
	if got := DetectProjectName(dir); got != "Billing Api" {
		t.Errorf("DetectProjectName = %q, want %q", got, "Billing Api")
	}
}

func TestValidate_RejectsUnknownFramework(t *testing.T) {
	cfg := &Config{ProjectPath: t.TempDir(), DocType: "swagger", Framework: "express"}
	if err := cfg.Validate(); err == nil {
		t.Fatal("expected an error for an unsupported framework, got nil")
	}
}

func TestValidate_SchemaNames(t *testing.T) {
	cases := map[string][]SchemaName{
		"missing package": {{Type: "Response", Name: "R"}},
		"bad name":        {{Type: "example.com/x.Response", Name: "has space"}},
		"duplicate name":  {{Type: "example.com/x.A", Name: "Same"}, {Type: "example.com/y.B", Name: "Same"}},
		"duplicate type":  {{Type: "example.com/x.A", Name: "A1"}, {Type: "example.com/x.A", Name: "A2"}},
	}
	for name, pins := range cases {
		cfg := &Config{ProjectPath: t.TempDir(), DocType: "swagger", SchemaNames: pins}
		if err := cfg.Validate(); err == nil {
			t.Errorf("%s: accepted %v", name, pins)
		}
	}
	ok := &Config{ProjectPath: t.TempDir(), DocType: "swagger", SchemaNames: []SchemaName{{Type: "example.com/api/users.Response", Name: "UserResponse"}}}
	if err := ok.Validate(); err != nil {
		t.Errorf("valid pin rejected: %v", err)
	}
}

func TestValidate_ErrorResponse(t *testing.T) {
	for _, bad := range []ErrorResponse{{Type: "Error"}, {Type: "example.com/x."}, {Type: "example.com/x.E", MediaType: "json"}} {
		cfg := &Config{ProjectPath: t.TempDir(), DocType: "swagger", ErrorResponse: bad}
		if err := cfg.Validate(); err == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
	ok := &Config{ProjectPath: t.TempDir(), DocType: "swagger", ErrorResponse: ErrorResponse{Type: "example.com/api/httperr.Error", MediaType: "application/problem+json"}}
	if err := ok.Validate(); err != nil {
		t.Errorf("valid error_response rejected: %v", err)
	}
}

func TestValidate_SecuritySchemes(t *testing.T) {
	flow := &OAuthFlow{TokenURL: "https://id.example.com/token", Scopes: []OAuthScope{{Name: "read"}}}
	bad := map[string]SecuritySchemeConfig{
		"no middleware":       {Name: "O", Type: "oauth2", Flows: OAuthFlows{ClientCredentials: flow}},
		"unknown type":        {Name: "O", Type: "magic", Middleware: []string{"M"}},
		"no flows":            {Name: "O", Type: "oauth2", Middleware: []string{"M"}},
		"code flow no authz":  {Name: "O", Type: "oauth2", Middleware: []string{"M"}, Flows: OAuthFlows{AuthorizationCode: flow}},
		"relative token url":  {Name: "O", Type: "oauth2", Middleware: []string{"M"}, Flows: OAuthFlows{ClientCredentials: &OAuthFlow{TokenURL: "/token"}}},
		"undeclared scope":    {Name: "O", Type: "oauth2", Middleware: []string{"M"}, Scopes: []string{"write"}, Flows: OAuthFlows{ClientCredentials: flow}},
		"oidc without url":    {Name: "O", Type: "openIdConnect", Middleware: []string{"M"}},
		"apikey without name": {Name: "K", Type: "apiKey", In: "header", Middleware: []string{"M"}},
		"bad name":            {Name: "has space", Type: "http", Scheme: "bearer", Middleware: []string{"M"}},
		"scopes on http":      {Name: "B", Type: "http", Scheme: "bearer", Middleware: []string{"M"}, Scopes: []string{"x"}},
	}
	for name, sc := range bad {
		cfg := &Config{ProjectPath: t.TempDir(), DocType: "swagger", SecuritySchemes: []SecuritySchemeConfig{sc}}
		if err := cfg.Validate(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	dup := &Config{ProjectPath: t.TempDir(), DocType: "swagger", SecuritySchemes: []SecuritySchemeConfig{
		{Name: "A", Type: "http", Scheme: "bearer", Middleware: []string{"Auth"}},
		{Name: "B", Type: "http", Scheme: "basic", Middleware: []string{"auth"}},
	}}
	if err := dup.Validate(); err == nil {
		t.Error("the same middleware mapped to two schemes was accepted")
	}
	ok := &Config{ProjectPath: t.TempDir(), DocType: "swagger", SecuritySchemes: []SecuritySchemeConfig{
		{Name: "OAuth2", Type: "OAuth2", Middleware: []string{"RequireScope"}, Scopes: []string{"read"}, Flows: OAuthFlows{ClientCredentials: flow}},
	}}
	if err := ok.Validate(); err != nil {
		t.Fatalf("valid scheme rejected: %v", err)
	}
	if ok.SecuritySchemes[0].Type != "oauth2" {
		t.Errorf("type not normalized: %q", ok.SecuritySchemes[0].Type)
	}
}
