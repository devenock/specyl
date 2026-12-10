package config

import (
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	pathpkg "path"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/devenock/specyl/internal/projectfs"
)

// Config is the merged result of the config file, environment and flags for one run.
type Config struct {
	ProjectPath       string
	Output            string
	DocType           string
	Framework         string
	Exclude           []string
	BasePath          string
	Title             string
	Version           string
	Description       string
	Servers           []ServerConfig
	Verbose           bool
	Quiet             bool
	WriteAnnotations  bool
	Force             bool // overwrite files in Output that Specyl didn't write
	OutputFromFlag    bool // Output was typed on the command line, so it may point outside the project.
	SkipBuildCheck    bool
	RequiredByDefault bool
	AuthMiddleware    []string
	Tags              []string

	// SchemaNames pins the components/schemas name of Go types, so renaming a
	// type (or adding a same-named type elsewhere) doesn't rename it in the spec.
	SchemaNames []SchemaName

	// SourceLocations adds x-specyl-source (route and handler file:line) to
	// every operation, so a reader can check what each one was inferred from.
	SourceLocations bool

	// OpenAPIVersion is "3.0" (the default, written as 3.0.3) or "3.1".
	OpenAPIVersion string

	// SecuritySchemes are auth schemes declared in the config and the middleware
	// that enforces each. They take precedence over the inferred scheme.
	SecuritySchemes []SecuritySchemeConfig

	// ErrorResponse declares the type every error response body uses. It fills
	// 4xx/5xx bodies whose shape couldn't be inferred; inferred ones are kept.
	ErrorResponse ErrorResponse

	// Overlays are OpenAPI Overlay files applied to the output, in order.
	// The command layer resolves them to paths usable from the working directory.
	Overlays []string
}

// SchemaName is an entry under schema_names: in .specyl.yaml. Type is the Go
// type as <import path>.<Name>, e.g. example.com/api/internal/users.Response.
type SchemaName struct {
	Type string `mapstructure:"type" yaml:"type"`
	Name string `mapstructure:"name" yaml:"name"`
}

// ErrorResponse is the error_response: section of .specyl.yaml.
type ErrorResponse struct {
	Type      string `mapstructure:"type" yaml:"type"`             // <import path>.<Name>
	MediaType string `mapstructure:"media_type" yaml:"media_type"` // default application/json
}

// SecuritySchemeConfig is an entry under security_schemes: in .specyl.yaml.
// Lists are used instead of maps because config keys are case-insensitive and
// OAuth2 scope names are not.
type SecuritySchemeConfig struct {
	Name         string     `mapstructure:"name" yaml:"name"`             // component name, e.g. OAuth2
	Middleware   []string   `mapstructure:"middleware" yaml:"middleware"` // middleware identifiers that enforce it
	Type         string     `mapstructure:"type" yaml:"type"`             // oauth2, openIdConnect, http or apiKey
	Description  string     `mapstructure:"description" yaml:"description"`
	Scopes       []string   `mapstructure:"scopes" yaml:"scopes"` // scopes every route behind the middleware requires
	Flows        OAuthFlows `mapstructure:"flows" yaml:"flows"`
	OpenIDURL    string     `mapstructure:"open_id_connect_url" yaml:"open_id_connect_url"`
	Scheme       string     `mapstructure:"scheme" yaml:"scheme"`               // http: bearer, basic, ...
	BearerFormat string     `mapstructure:"bearer_format" yaml:"bearer_format"` // http bearer
	In           string     `mapstructure:"in" yaml:"in"`                       // apiKey: header, query or cookie
	ParamName    string     `mapstructure:"param_name" yaml:"param_name"`       // apiKey: header/query/cookie name
}

// OAuthFlows are the flows of a declared oauth2 scheme.
type OAuthFlows struct {
	AuthorizationCode *OAuthFlow `mapstructure:"authorization_code" yaml:"authorization_code"`
	ClientCredentials *OAuthFlow `mapstructure:"client_credentials" yaml:"client_credentials"`
	Password          *OAuthFlow `mapstructure:"password" yaml:"password"`
	Implicit          *OAuthFlow `mapstructure:"implicit" yaml:"implicit"`
}

// OAuthFlow is one OAuth2 flow.
type OAuthFlow struct {
	AuthorizationURL string       `mapstructure:"authorization_url" yaml:"authorization_url"`
	TokenURL         string       `mapstructure:"token_url" yaml:"token_url"`
	RefreshURL       string       `mapstructure:"refresh_url" yaml:"refresh_url"`
	Scopes           []OAuthScope `mapstructure:"scopes" yaml:"scopes"`
}

// OAuthScope is a scope a flow can grant.
type OAuthScope struct {
	Name        string `mapstructure:"name" yaml:"name"`
	Description string `mapstructure:"description" yaml:"description"`
}

// ServerConfig is an entry under servers: in .specyl.yaml.
type ServerConfig struct {
	URL         string `yaml:"url"`
	Description string `yaml:"description"`
}

// DetectProjectName turns the go.mod module path into a title: the last path
// element (skipping a /vN major-version suffix), title-cased.
func DetectProjectName(projectPath string) string {
	data, err := projectfs.ReadFile(projectPath, "go.mod")
	if err != nil {
		return "API Documentation"
	}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "module ") {
			continue
		}
		parts := strings.Split(strings.TrimSpace(strings.TrimPrefix(line, "module ")), "/")
		mod := parts[len(parts)-1]
		if len(parts) > 1 && isMajorVersion(mod) {
			mod = parts[len(parts)-2]
		}
		mod = strings.ReplaceAll(mod, "-", " ")
		mod = strings.ReplaceAll(mod, "_", " ")
		words := strings.Fields(mod)
		for i, w := range words {
			if len(w) > 0 {
				words[i] = strings.ToUpper(w[:1]) + strings.ToLower(w[1:])
			}
		}
		if result := strings.Join(words, " "); result != "" {
			return result
		}
	}
	return "API Documentation"
}

// Validate checks the config and fills in defaults.
func (c *Config) Validate() error {
	if _, err := os.Stat(c.ProjectPath); os.IsNotExist(err) {
		return errors.New("project path does not exist: " + c.ProjectPath + " (check the path or run from the project root)")
	}

	validTypes := map[string]bool{
		"swagger": true,
		"postman": true,
	}

	if !validTypes[c.DocType] {
		return errors.New("invalid documentation type \"" + c.DocType + "\": use swagger or postman (set --type or run with interactive mode)")
	}

	switch c.Framework {
	case "", "gin", "echo", "fiber", "gorilla", "chi":
	default:
		return fmt.Errorf("unknown framework %q: use gin, echo, fiber, gorilla or chi, or leave it empty to detect it", c.Framework)
	}

	switch c.OpenAPIVersion {
	case "", "3.0", "3.0.3":
		c.OpenAPIVersion = "3.0"
	case "3.1", "3.1.0":
		c.OpenAPIVersion = "3.1"
	default:
		return fmt.Errorf("unsupported openapi_version %q: use 3.0 or 3.1", c.OpenAPIVersion)
	}

	if err := validateSchemaNames(c.SchemaNames); err != nil {
		return err
	}
	if err := validateSecuritySchemes(c.SecuritySchemes); err != nil {
		return err
	}
	if t := c.ErrorResponse.Type; t != "" {
		if dot := strings.LastIndex(t, "."); dot <= 0 || dot == len(t)-1 {
			return fmt.Errorf("error_response: type %q must be <import path>.<TypeName>, e.g. example.com/api/httperr.Error", t)
		}
	}
	if mt := c.ErrorResponse.MediaType; mt != "" && !strings.Contains(mt, "/") {
		return fmt.Errorf("error_response: media_type %q is not a media type such as application/json", mt)
	}

	if c.Output == "" {
		c.Output = "./docs"
	}

	if !c.OutputFromFlag {
		if err := checkOutputWithinWorkingDir(c.Output); err != nil {
			return err
		}
	}

	if c.Title == "" {
		c.Title = DetectProjectName(c.ProjectPath)
	}

	if c.Version == "" {
		c.Version = "1.0.0"
	}

	if len(c.Exclude) == 0 {
		c.Exclude = []string{"vendor", "node_modules", ".git", "test", "tests"}
	}
	return nil
}

func checkOutputWithinWorkingDir(output string) error {
	cwd, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("resolve working directory: %w", err)
	}
	if cwd, err = filepath.EvalSymlinks(cwd); err != nil {
		return fmt.Errorf("resolve working directory: %w", err)
	}
	absOutput, err := filepath.Abs(output)
	if err != nil {
		return fmt.Errorf("resolve output path %q: %w", output, err)
	}
	// Resolve symlinks too: a lexically in-tree path like ./docs can still point
	// anywhere if docs is a symlink shipped by the project being scanned.
	if absOutput, err = evalExistingSymlinks(absOutput); err != nil {
		return fmt.Errorf("resolve output path %q: %w", output, err)
	}
	rel, err := filepath.Rel(cwd, absOutput)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return fmt.Errorf(
			"output directory %q resolves outside the current directory (%s) — "+
				"this came from a config file, env var, or the default, not something typed on the command line. "+
				"Pass --output explicitly to confirm this is intentional",
			output, cwd,
		)
	}
	return nil
}

// evalExistingSymlinks resolves symlinks in the longest existing prefix of the
// absolute path p and re-appends the part that doesn't exist yet.
func evalExistingSymlinks(p string) (string, error) {
	var missing []string
	for {
		resolved, err := filepath.EvalSymlinks(p)
		if err == nil {
			return filepath.Join(append([]string{resolved}, missing...)...), nil
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return "", err
		}
		parent := filepath.Dir(p)
		if parent == p {
			return "", err
		}
		missing = append([]string{filepath.Base(p)}, missing...)
		p = parent
	}
}

// ShouldExclude reports whether the directory at rel (relative to the project
// root) is excluded. A bare name such as "vendor" matches a directory of that
// name anywhere; an entry containing a slash, such as "internal/legacy",
// matches that path from the project root.
func (c *Config) ShouldExclude(rel string) bool {
	rel = filepath.ToSlash(filepath.Clean(rel))
	name := pathpkg.Base(rel)
	for _, e := range c.Exclude {
		e = strings.TrimSuffix(strings.TrimPrefix(strings.ReplaceAll(e, `\`, "/"), "./"), "/")
		if e == "" {
			continue
		}
		if strings.Contains(e, "/") {
			if rel == pathpkg.Clean(e) {
				return true
			}
		} else if name == e {
			return true
		}
	}
	return false
}

var componentNameRe = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

func validateSchemaNames(pins []SchemaName) error {
	byName := make(map[string]string)
	seenType := make(map[string]bool)
	for _, p := range pins {
		dot := strings.LastIndex(p.Type, ".")
		if p.Type == "" || dot <= 0 || dot == len(p.Type)-1 {
			return fmt.Errorf("schema_names: type %q must be <import path>.<TypeName>, e.g. example.com/api/users.Response", p.Type)
		}
		if !componentNameRe.MatchString(p.Name) {
			return fmt.Errorf("schema_names: name %q for %s may only contain letters, digits, '.', '-' and '_'", p.Name, p.Type)
		}
		if seenType[p.Type] {
			return fmt.Errorf("schema_names: %s is listed twice", p.Type)
		}
		seenType[p.Type] = true
		if other, dup := byName[p.Name]; dup {
			return fmt.Errorf("schema_names: %s and %s both map to %q", other, p.Type, p.Name)
		}
		byName[p.Name] = p.Type
	}
	return nil
}

// validateSecuritySchemes checks declared schemes and normalizes their type.
func validateSecuritySchemes(schemes []SecuritySchemeConfig) error {
	names := make(map[string]bool)
	middleware := make(map[string]string)
	for i := range schemes {
		s := &schemes[i]
		where := fmt.Sprintf("security_schemes[%d]", i)
		if s.Name != "" {
			where = "security_schemes: " + s.Name
		}
		if !componentNameRe.MatchString(s.Name) {
			return fmt.Errorf("%s: name %q may only contain letters, digits, '.', '-' and '_'", where, s.Name)
		}
		if names[s.Name] {
			return fmt.Errorf("%s is declared twice", where)
		}
		names[s.Name] = true
		if len(s.Middleware) == 0 {
			return fmt.Errorf("%s: list the middleware that enforces it under the middleware key", where)
		}
		for _, m := range s.Middleware {
			key := strings.ToLower(m)
			if other, dup := middleware[key]; dup {
				return fmt.Errorf("%s: middleware %q is already mapped to %s", where, m, other)
			}
			middleware[key] = s.Name
		}
		switch strings.ToLower(s.Type) {
		case "oauth2":
			s.Type = "oauth2"
			if err := validateFlows(where, s); err != nil {
				return err
			}
		case "openidconnect":
			s.Type = "openIdConnect"
			if err := checkURL(where, "open_id_connect_url", s.OpenIDURL); err != nil {
				return err
			}
		case "http":
			s.Type = "http"
			if s.Scheme == "" {
				return fmt.Errorf("%s: http schemes need scheme: (bearer, basic, ...)", where)
			}
			s.Scheme = strings.ToLower(s.Scheme)
		case "apikey":
			s.Type = "apiKey"
			if s.In != "header" && s.In != "query" && s.In != "cookie" {
				return fmt.Errorf("%s: in: must be header, query or cookie", where)
			}
			if s.ParamName == "" {
				return fmt.Errorf("%s: apiKey schemes need param_name: (the header, query or cookie name)", where)
			}
		default:
			return fmt.Errorf("%s: type %q must be oauth2, openIdConnect, http or apiKey", where, s.Type)
		}
		if s.Type != "oauth2" && s.Type != "openIdConnect" && len(s.Scopes) > 0 {
			return fmt.Errorf("%s: scopes: only apply to oauth2 and openIdConnect schemes", where)
		}
	}
	return nil
}

func validateFlows(where string, s *SecuritySchemeConfig) error {
	type flow struct {
		name      string
		f         *OAuthFlow
		needsAuth bool
		needsTok  bool
	}
	flows := []flow{
		{"authorization_code", s.Flows.AuthorizationCode, true, true},
		{"client_credentials", s.Flows.ClientCredentials, false, true},
		{"password", s.Flows.Password, false, true},
		{"implicit", s.Flows.Implicit, true, false},
	}
	declared := make(map[string]bool)
	hasFlow := false
	for _, fl := range flows {
		if fl.f == nil {
			continue
		}
		hasFlow = true
		w := where + " flows." + fl.name
		if fl.needsAuth {
			if err := checkURL(w, "authorization_url", fl.f.AuthorizationURL); err != nil {
				return err
			}
		}
		if fl.needsTok {
			if err := checkURL(w, "token_url", fl.f.TokenURL); err != nil {
				return err
			}
		}
		if fl.f.RefreshURL != "" {
			if err := checkURL(w, "refresh_url", fl.f.RefreshURL); err != nil {
				return err
			}
		}
		for _, sc := range fl.f.Scopes {
			if sc.Name == "" {
				return fmt.Errorf("%s: every scope needs a name", w)
			}
			declared[sc.Name] = true
		}
	}
	if !hasFlow {
		return fmt.Errorf("%s: oauth2 schemes need at least one flow under flows: (authorization_code, client_credentials, password or implicit)", where)
	}
	for _, sc := range s.Scopes {
		if !declared[sc] {
			return fmt.Errorf("%s: required scope %q is not declared in any flow", where, sc)
		}
	}
	return nil
}

func checkURL(where, key, raw string) error {
	if raw == "" {
		return fmt.Errorf("%s: %s is required", where, key)
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" && u.Scheme != "http" || u.Host == "" {
		return fmt.Errorf("%s: %s %q must be an absolute http(s) URL", where, key, raw)
	}
	return nil
}

// isMajorVersion matches a module major-version suffix such as v2.
func isMajorVersion(s string) bool {
	if len(s) < 2 || s[0] != 'v' {
		return false
	}
	for _, r := range s[1:] {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}
