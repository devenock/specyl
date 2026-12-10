package analyzer

import (
	"go/ast"
	"sort"
	"strings"

	"github.com/devenock/specyl/pkg/config"
	"github.com/devenock/specyl/pkg/models"
)

// registerDeclaredSchemes registers the security_schemes from the config up
// front, so inferred schemes never take their names.
func (a *Analyzer) registerDeclaredSchemes() {
	if len(a.config.SecuritySchemes) == 0 {
		return
	}
	if a.securitySchemes == nil {
		a.securitySchemes = make(map[string]models.SecurityScheme)
	}
	for _, d := range a.config.SecuritySchemes {
		a.securitySchemes[d.Name] = declaredSchemeModel(d)
	}
}

// declaredAuth returns the auth key for mw when it is mapped to a declared
// scheme. Required scopes are the declared ones plus any string argument of
// the middleware call that names a declared scope: RequireScope("orders:write").
func (a *Analyzer) declaredAuth(mw ast.Expr, scope *funcScope) (string, bool) {
	if len(a.config.SecuritySchemes) == 0 {
		return "", false
	}
	if id, ok := mw.(*ast.Ident); ok && scope != nil {
		if v, ok := scope.values[id.Name]; ok {
			mw = v
		}
	}
	names := middlewareNames(mw)
	d := a.declaredSchemeFor(names)
	if d == nil {
		return "", false
	}
	a.recordAuthMatch(strings.Join(names, "."))
	if a.declaredUsed == nil {
		a.declaredUsed = make(map[string]bool)
	}
	a.declaredUsed[d.Name] = true

	known := declaredScopeNames(d)
	required := make(map[string]bool)
	for _, sc := range d.Scopes {
		required[sc] = true
	}
	if call, ok := mw.(*ast.CallExpr); ok && scope != nil {
		for _, arg := range call.Args {
			if v, ok := a.proj.stringValue(scope.file, arg, 0); ok && known[v] {
				required[v] = true
			}
		}
	}
	key := d.Name
	if len(required) > 0 {
		scopes := make([]string, 0, len(required))
		for sc := range required {
			scopes = append(scopes, sc)
		}
		sort.Strings(scopes)
		key += authScopesSep + strings.Join(scopes, authScopeSep)
	}
	a.recordAuthFailures(key, mw, scope)
	// Stacked middleware merges scope lists into a key nothing was recorded
	// under, so the scheme's failures are also kept under its bare name.
	if key != d.Name && a.authFailures != nil {
		if a.authFailures[d.Name] == nil {
			a.authFailures[d.Name] = make(map[int]models.Response)
		}
		for code, r := range a.authFailures[key] {
			a.authFailures[d.Name][code] = r
		}
	}
	return key, true
}

// UnusedSecuritySchemes lists security_schemes entries whose middleware
// wasn't found on any route, usually because it was renamed.
func (a *Analyzer) UnusedSecuritySchemes() []string {
	var out []string
	for _, d := range a.config.SecuritySchemes {
		if !a.declaredUsed[d.Name] {
			out = append(out, d.Name)
		}
	}
	return out
}

// declaredSchemeFor finds the declared scheme whose middleware matches one of
// the identifiers in a middleware expression. A dotted entry (auth.Require)
// must match the end of the expression.
func (a *Analyzer) declaredSchemeFor(names []string) *config.SecuritySchemeConfig {
	if len(names) == 0 {
		return nil
	}
	joined := strings.ToLower(strings.Join(names, "."))
	for i := range a.config.SecuritySchemes {
		d := &a.config.SecuritySchemes[i]
		for _, m := range d.Middleware {
			m = strings.ToLower(m)
			if strings.Contains(m, ".") {
				if joined == m || strings.HasSuffix(joined, "."+m) {
					return d
				}
				continue
			}
			for _, n := range names {
				if strings.ToLower(n) == m {
					return d
				}
			}
		}
	}
	return nil
}

func declaredScopeNames(d *config.SecuritySchemeConfig) map[string]bool {
	out := make(map[string]bool)
	for _, f := range []*config.OAuthFlow{d.Flows.AuthorizationCode, d.Flows.ClientCredentials, d.Flows.Password, d.Flows.Implicit} {
		if f == nil {
			continue
		}
		for _, sc := range f.Scopes {
			out[sc.Name] = true
		}
	}
	if d.Type == "openIdConnect" {
		for _, sc := range d.Scopes {
			out[sc] = true
		}
	}
	return out
}

func declaredSchemeModel(d config.SecuritySchemeConfig) models.SecurityScheme {
	s := models.SecurityScheme{Type: d.Type, Description: d.Description}
	switch d.Type {
	case "http":
		s.Scheme, s.BearerFormat = d.Scheme, d.BearerFormat
	case "apiKey":
		s.In, s.Name = d.In, d.ParamName
	case "openIdConnect":
		s.OpenIDConnectURL = d.OpenIDURL
	case "oauth2":
		s.Flows = &models.OAuthFlows{
			AuthorizationCode: flowModel(d.Flows.AuthorizationCode),
			ClientCredentials: flowModel(d.Flows.ClientCredentials),
			Password:          flowModel(d.Flows.Password),
			Implicit:          flowModel(d.Flows.Implicit),
		}
	}
	return s
}

func flowModel(f *config.OAuthFlow) *models.OAuthFlow {
	if f == nil {
		return nil
	}
	out := &models.OAuthFlow{AuthorizationURL: f.AuthorizationURL, TokenURL: f.TokenURL, RefreshURL: f.RefreshURL, Scopes: make(map[string]string, len(f.Scopes))}
	for _, sc := range f.Scopes {
		out.Scopes[sc.Name] = sc.Description
	}
	return out
}

// securityRequirement turns one alternative of an auth key into an OpenAPI
// security requirement.
func securityRequirement(alt string) map[string][]string {
	name, scopes, _ := strings.Cut(alt, authScopesSep)
	req := []string{}
	if scopes != "" {
		req = strings.Split(scopes, authScopeSep)
	}
	return map[string][]string{name: req}
}
