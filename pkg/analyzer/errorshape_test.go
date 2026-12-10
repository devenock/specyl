package analyzer

import (
	"errors"
	"strings"
	"testing"

	"github.com/devenock/specyl/pkg/config"
)

func TestErrorResponse_FillsOnlyUnknownErrorBodies(t *testing.T) {
	dir := writeProject(t, map[string]string{
		"go.mod": "module example.com/api\n\ngo 1.24\n\nrequire github.com/gin-gonic/gin v1.10.0\n",
		"apierr/apierr.go": `package apierr

type Error struct {
	Code    string ` + "`json:\"code\"`" + `
	Message string ` + "`json:\"message\"`" + `
}
`,
		"main.go": `package main

import "github.com/gin-gonic/gin"

func main() {
	r := gin.Default()
	r.GET("/items", list)
	r.Run()
}

func list(c *gin.Context) {
	var body any
	if c.Query("a") != "" {
		c.JSON(500, body)
		return
	}
	if c.Query("b") != "" {
		c.JSON(400, gin.H{"error": "bad"})
		return
	}
	if c.Query("c") != "" {
		c.AbortWithStatus(404)
		return
	}
	c.JSON(200, gin.H{"ok": true})
}
`,
	})
	cfg := &config.Config{ProjectPath: dir, Quiet: true, ErrorResponse: config.ErrorResponse{Type: "example.com/api/apierr.Error"}}
	spec, err := NewAnalyzer(cfg).Analyze()
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := spec.Models["Error"]; !ok {
		t.Fatalf("Error schema not documented; models = %v", keys(spec.Models))
	}
	resp := spec.Endpoints[0].Responses
	if got := resp[500].Content["application/json"].Schema.Ref; got != "#/components/schemas/Error" {
		t.Errorf("500 schema = %+v, want a $ref to Error", resp[500].Content)
	}
	if s := resp[400].Content["application/json"].Schema; s.Ref != "" || s.Properties["error"].Type != "string" {
		t.Errorf("400 was inferred and must be kept, got %+v", s)
	}
	if len(resp[404].Content) != 0 {
		t.Errorf("404 has no body and must stay that way, got %+v", resp[404].Content)
	}
	if strings.Contains(resp[200].Content["application/json"].Schema.Ref, "Error") {
		t.Error("success responses must not get the error type")
	}

	cfg.ErrorResponse.Type = "example.com/api/apierr.Missing"
	_, err = NewAnalyzer(cfg).Analyze()
	var cfgErr *ConfigError
	if !errors.As(err, &cfgErr) || !strings.Contains(err.Error(), "apierr.Missing not found") {
		t.Errorf("unknown type: err = %v, want a not-found ConfigError", err)
	}
}

func TestDeclaredSecuritySchemes_MapMiddlewareAndScopes(t *testing.T) {
	dir := writeProject(t, map[string]string{
		"go.mod": "module example.com/shop\n\ngo 1.24\n\nrequire github.com/gin-gonic/gin v1.10.0\n",
		"main.go": `package main

import "github.com/gin-gonic/gin"

const scopeWrite = "orders:write"

func RequireScope(scope string) gin.HandlerFunc {
	return func(c *gin.Context) {
		if c.GetHeader("Authorization") == "" {
			c.AbortWithStatusJSON(401, gin.H{"error": "unauthorized"})
			return
		}
		c.Next()
	}
}

func main() {
	r := gin.Default()
	api := r.Group("/orders", RequireScope("orders:read"))
	api.GET("", func(c *gin.Context) { c.JSON(200, []string{}) })
	api.POST("", RequireScope(scopeWrite), func(c *gin.Context) { c.JSON(201, gin.H{"id": 1}) })
	api.DELETE("/:id", RequireScope("not-declared"), func(c *gin.Context) { c.Status(204) })
	r.Run()
}
`,
	})
	cfg := &config.Config{ProjectPath: dir, Quiet: true, DocType: "swagger", SecuritySchemes: []config.SecuritySchemeConfig{{
		Name: "OAuth2", Type: "oauth2", Middleware: []string{"RequireScope"},
		Flows: config.OAuthFlows{ClientCredentials: &config.OAuthFlow{TokenURL: "https://id.example.com/token", Scopes: []config.OAuthScope{{Name: "orders:read"}, {Name: "orders:write"}}}},
	}, {
		Name: "Partner", Type: "apiKey", In: "header", ParamName: "X-Partner", Middleware: []string{"partnerOnly"},
	}}}
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	a := NewAnalyzer(cfg)
	spec, err := a.Analyze()
	if err != nil {
		t.Fatal(err)
	}
	if unused := a.UnusedSecuritySchemes(); len(unused) != 1 || unused[0] != "Partner" {
		t.Errorf("UnusedSecuritySchemes = %v, want [Partner]", unused)
	}
	want := map[string]string{
		"GET /orders":         "orders:read",
		"POST /orders":        "orders:read orders:write",
		"DELETE /orders/{id}": "orders:read",
	}
	for _, ep := range spec.Endpoints {
		key := ep.Method + " " + ep.Path
		if len(ep.Security) != 1 {
			t.Errorf("%s: security = %v", key, ep.Security)
			continue
		}
		if got := strings.Join(ep.Security[0]["OAuth2"], " "); got != want[key] {
			t.Errorf("%s: scopes = %q, want %q", key, got, want[key])
		}
		if _, ok := ep.Responses[401]; !ok {
			t.Errorf("%s: the middleware's 401 is missing", key)
		}
	}
	s := spec.SecuritySchemes["OAuth2"]
	if s.Type != "oauth2" || s.Flows == nil || s.Flows.ClientCredentials.TokenURL != "https://id.example.com/token" {
		t.Errorf("declared scheme not documented: %+v", s)
	}
	if len(spec.SecuritySchemes) != 1 {
		t.Errorf("an inferred scheme was added next to the declared one: %v", spec.SecuritySchemes)
	}
}

func TestSourceLocations_PointAtRouteAndHandler(t *testing.T) {
	dir := writeProject(t, map[string]string{
		"go.mod": "module example.com/api\n\ngo 1.24\n\nrequire github.com/gin-gonic/gin v1.10.0\n",
		"main.go": `package main

import (
	"example.com/api/handlers"
	"github.com/gin-gonic/gin"
)

func main() {
	r := gin.Default()
	r.GET("/users", handlers.List)
	r.Run()
}
`,
		"handlers/users.go": `package handlers

import "github.com/gin-gonic/gin"

// List lists users.
func List(c *gin.Context) {
	c.JSON(200, []string{})
}
`,
	})
	spec, err := NewAnalyzer(&config.Config{ProjectPath: dir, Quiet: true}).Analyze()
	if err != nil {
		t.Fatal(err)
	}
	src := spec.Endpoints[0].Source
	if src == nil || src.Route != "main.go:10" || src.Handler != "handlers/users.go:6" {
		t.Errorf("source = %+v, want route main.go:10 and handler handlers/users.go:6", src)
	}
}
