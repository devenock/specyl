package generator

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"

	"github.com/devenock/specyl/pkg/analyzer"
	"github.com/devenock/specyl/pkg/config"
	"github.com/devenock/specyl/pkg/models"
)

func validateOpenAPI(t *testing.T, path string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	doc, err := openapi3.NewLoader().LoadFromData(data)
	if err != nil {
		t.Fatalf("%s did not parse as OpenAPI: %v", path, err)
	}
	if err := doc.Validate(context.Background()); err != nil {
		t.Errorf("%s is not a valid OpenAPI 3.0 document: %v", path, err)
	}
}

func TestSwaggerGenerate_OutputIsValidOpenAPI(t *testing.T) {
	tests := []struct {
		name string
		spec *models.APISpec
	}{
		{"empty", &models.APISpec{Title: "Empty API", Version: "1.0.0"}},
		{
			"minimal",
			&models.APISpec{
				Title: "Minimal API", Version: "1.0.0",
				Endpoints: []models.Endpoint{
					{Method: "GET", Path: "/health", Responses: map[int]models.Response{200: {Description: "ok"}}},
				},
			},
		},
		{"kitchen sink", kitchenSinkSpec()},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			cfg := &config.Config{Output: dir, Title: tt.spec.Title, Version: tt.spec.Version, Quiet: true}
			if err := NewSwaggerGenerator(cfg).Generate(tt.spec); err != nil {
				t.Fatalf("Generate: %v", err)
			}
			validateOpenAPI(t, filepath.Join(dir, "openapi.json"))
		})
	}
}

func TestSwaggerGenerate_RealProjectOutputIsValidOpenAPI(t *testing.T) {
	projectPath := filepath.Join("..", "..", "examples", "ecommerce-gin")
	if _, err := os.Stat(projectPath); err != nil {
		t.Skipf("example project not available: %v", err)
	}

	cfg := &config.Config{
		ProjectPath: projectPath,
		Framework:   "gin",
		DocType:     "swagger",
		Title:       "Ecommerce API",
		Version:     "1.0.0",
		Quiet:       true,
	}
	spec, err := analyzer.NewAnalyzer(cfg).Analyze()
	if err != nil {
		t.Fatalf("Analyze: %v", err)
	}
	if len(spec.Endpoints) == 0 {
		t.Fatal("expected at least one endpoint from the example project")
	}

	dir := t.TempDir()
	cfg.Output = dir
	if err := NewSwaggerGenerator(cfg).Generate(spec); err != nil {
		t.Fatalf("Generate: %v", err)
	}
	validateOpenAPI(t, filepath.Join(dir, "openapi.json"))
}

func TestSwaggerGenerate_AnalyzedProjectsAreValidOpenAPI(t *testing.T) {
	tests := []struct {
		name, framework, source string
	}{
		{
			// Go 1.22+ ServeMux patterns used to leak the method into the path ("GET /items").
			name: "net/http method patterns",
			source: `package main

import (
	"encoding/json"
	"net/http"
)

type Item struct {
	ID string ` + "`json:\"id\"`" + `
}

func main() {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /items/{id}", GetItem)
	mux.HandleFunc("POST /items", CreateItem)
}

func GetItem(w http.ResponseWriter, r *http.Request) {}

func CreateItem(w http.ResponseWriter, r *http.Request) {
	var it Item
	json.NewDecoder(r.Body).Decode(&it)
	json.NewEncoder(w).Encode(it)
}
`,
		},
		{
			// A struct referenced only through an array property used to be left out of components.
			name:      "refs nested in array properties",
			framework: "gin",
			source: `package main

import "github.com/gin-gonic/gin"

type Address struct {
	City string ` + "`json:\"city\"`" + `
}

type User struct {
	Addresses []Address ` + "`json:\"addresses\"`" + `
}

func main() {
	r := gin.Default()
	r.GET("/users", GetUser)
}

func GetUser(c *gin.Context) {
	c.JSON(200, User{})
}
`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			projectPath := t.TempDir()
			files := map[string]string{
				"go.mod":  "module example.com/api\n\ngo 1.24\n",
				"main.go": tt.source,
			}
			for name, content := range files {
				if err := os.WriteFile(filepath.Join(projectPath, name), []byte(content), 0o644); err != nil {
					t.Fatal(err)
				}
			}

			cfg := &config.Config{
				ProjectPath: projectPath,
				Framework:   tt.framework,
				DocType:     "swagger",
				Title:       "Test API",
				Version:     "1.0.0",
				Quiet:       true,
			}
			spec, err := analyzer.NewAnalyzer(cfg).Analyze()
			if err != nil {
				t.Fatalf("Analyze: %v", err)
			}

			cfg.Output = t.TempDir()
			if err := NewSwaggerGenerator(cfg).Generate(spec); err != nil {
				t.Fatalf("Generate: %v", err)
			}
			validateOpenAPI(t, filepath.Join(cfg.Output, "openapi.json"))
		})
	}
}

func kitchenSinkSpec() *models.APISpec {
	return &models.APISpec{
		Title:       "Kitchen Sink API",
		Version:     "1.0.0",
		Description: "Exercises every schema shape at once.",
		BasePath:    "/api/v1",
		Servers:     []models.Server{{URL: "http://localhost:8080", Description: "dev"}},
		Endpoints: []models.Endpoint{
			{
				Method: "POST", Path: "/users", Tags: []string{"users"},
				Security: []map[string][]string{{"BearerAuth": {}}},
				RequestBody: &models.RequestBody{
					Required: true,
					Content: map[string]models.Content{"application/json": {
						Schema: models.Schema{Ref: "#/components/schemas/CreateUserRequest"},
					}},
				},
				Responses: map[int]models.Response{
					201: {Description: "Created", Content: map[string]models.Content{
						"application/json": {Schema: models.Schema{Ref: "#/components/schemas/User"}},
					}},
					400: {Description: "Bad Request", Content: map[string]models.Content{
						"application/json": {Schema: models.Schema{Type: "object"}},
					}},
				},
			},
			{
				Method: "DELETE", Path: "/users/{id}", Tags: []string{"users"},
				Parameters: []models.Parameter{{Name: "id", In: "path", Required: true, Schema: models.Schema{Type: "string"}}},
				Security:   []map[string][]string{{"BearerAuth": {}}},
				Responses:  map[int]models.Response{204: {Description: "No Content"}},
			},
		},
		Models: map[string]models.Schema{
			"CreateUserRequest": {
				Type:     "object",
				Required: []string{"email"},
				Properties: map[string]models.Schema{
					"email":   {Type: "string"},
					"balance": {Type: "number", Format: "double", Nullable: true},
				},
			},
			"User": {
				Type: "object",
				Properties: map[string]models.Schema{
					"id":    {Type: "string"},
					"email": {Type: "string"},
					"tags":  {Type: "array", Items: &models.Schema{Ref: "#/components/schemas/Tag"}},
					"meta":  {Type: "object"},
				},
			},
			"Tag": {
				Type:       "object",
				Properties: map[string]models.Schema{"name": {Type: "string"}},
			},
		},
	}
}

// Every non-JSON media type, header/cookie parameter, response header and security scheme kind
// must still produce a valid OpenAPI 3.0 document.
func TestSwaggerGenerate_MediaHeadersAndSchemesAreValidOpenAPI(t *testing.T) {
	str := models.Schema{Type: "string"}
	spec := &models.APISpec{
		Title: "Media", Version: "1.0.0",
		SecuritySchemes: map[string]models.SecurityScheme{
			"BasicAuth":  {Type: "http", Scheme: "basic"},
			"ApiKeyAuth": {Type: "apiKey", In: "header", Name: "X-API-Key"},
			"CookieAuth": {Type: "apiKey", In: "cookie", Name: "session_id"},
			"BearerAuth": {Type: "http", Scheme: "bearer", BearerFormat: "JWT"},
		},
		Endpoints: []models.Endpoint{{
			Method: "POST", Path: "/upload",
			Parameters: []models.Parameter{
				{Name: "X-Request-ID", In: "header", Schema: str},
				{Name: "theme", In: "cookie", Schema: str},
			},
			RequestBody: &models.RequestBody{Required: true, Content: map[string]models.Content{
				"multipart/form-data": {Schema: models.Schema{Type: "object", Properties: map[string]models.Schema{
					"file": {Type: "string", Format: "binary"}, "title": str,
				}}},
			}},
			Responses: map[int]models.Response{
				201: {Description: "Created", Headers: map[string]models.Header{"Location": {Schema: str}},
					Content: map[string]models.Content{"application/xml": {Schema: models.Schema{}}}},
				400: {Description: "Bad Request", Content: map[string]models.Content{"text/plain": {Schema: str}}},
				200: {Description: "OK", Content: map[string]models.Content{"application/octet-stream": {Schema: models.Schema{Type: "string", Format: "binary"}}}},
			},
			Security: []map[string][]string{{"BasicAuth": {}}, {"ApiKeyAuth": {}}, {"CookieAuth": {}}, {"BearerAuth": {}}},
		}},
	}
	dir := t.TempDir()
	cfg := &config.Config{Output: dir, Title: spec.Title, Version: spec.Version, Quiet: true}
	if err := NewSwaggerGenerator(cfg).Generate(spec); err != nil {
		t.Fatalf("Generate: %v", err)
	}
	validateOpenAPI(t, filepath.Join(dir, "openapi.json"))

	doc := NewSwaggerGenerator(cfg).convertToOpenAPI(spec)
	schemes := doc["components"].(map[string]interface{})["securitySchemes"].(map[string]interface{})
	if got := schemes["ApiKeyAuth"].(map[string]interface{}); got["in"] != "header" || got["name"] != "X-API-Key" {
		t.Errorf("ApiKeyAuth = %v", got)
	}
	if got := schemes["BasicAuth"].(map[string]interface{}); got["scheme"] != "basic" {
		t.Errorf("BasicAuth = %v", got)
	}
}

func TestSwaggerGenerate_DeclaredOAuth2AndOIDCAreValid(t *testing.T) {
	spec := &models.APISpec{
		Title: "Shop", Version: "1",
		Endpoints: []models.Endpoint{
			{Method: "POST", Path: "/orders", Security: []map[string][]string{{"OAuth2": {"orders:write"}}}, Responses: map[int]models.Response{201: {Description: "Created"}}},
			{Method: "GET", Path: "/me", Security: []map[string][]string{{"OIDC": {}}}, Responses: map[int]models.Response{200: {Description: "OK"}}},
		},
		SecuritySchemes: map[string]models.SecurityScheme{
			"OAuth2": {Type: "oauth2", Flows: &models.OAuthFlows{
				AuthorizationCode: &models.OAuthFlow{AuthorizationURL: "https://id.example.com/authorize", TokenURL: "https://id.example.com/token", Scopes: map[string]string{"orders:write": "Create orders"}},
				ClientCredentials: &models.OAuthFlow{TokenURL: "https://id.example.com/token", Scopes: map[string]string{}},
			}},
			"OIDC": {Type: "openIdConnect", OpenIDConnectURL: "https://id.example.com/.well-known/openid-configuration"},
		},
	}
	dir := t.TempDir()
	cfg := &config.Config{Output: dir, Title: "Shop", Version: "1", Quiet: true}
	if err := NewSwaggerGenerator(cfg).Generate(spec); err != nil {
		t.Fatal(err)
	}
	validateOpenAPI(t, filepath.Join(dir, "openapi.json"))
	validateOpenAPI(t, filepath.Join(dir, "openapi.yaml"))
}

func TestSwaggerRender_OAuthRedirectPageOnlyForBrowserFlows(t *testing.T) {
	render := func(flows *models.OAuthFlows) map[string][]byte {
		spec := &models.APISpec{Title: "T", Version: "1",
			Endpoints:       []models.Endpoint{{Method: "GET", Path: "/a", Security: []map[string][]string{{"OAuth2": {}}}, Responses: map[int]models.Response{200: {Description: "OK"}}}},
			SecuritySchemes: map[string]models.SecurityScheme{"OAuth2": {Type: "oauth2", Flows: flows}},
		}
		files, err := NewSwaggerGenerator(&config.Config{Title: "T", Version: "1", Quiet: true}).Render(spec)
		if err != nil {
			t.Fatal(err)
		}
		return files
	}
	machine := render(&models.OAuthFlows{ClientCredentials: &models.OAuthFlow{TokenURL: "https://id.example.com/token", Scopes: map[string]string{}}})
	if _, ok := machine["oauth2-redirect.html"]; ok {
		t.Error("client credentials needs no redirect page")
	}
	browser := render(&models.OAuthFlows{AuthorizationCode: &models.OAuthFlow{AuthorizationURL: "https://id.example.com/a", TokenURL: "https://id.example.com/token", Scopes: map[string]string{}}})
	for _, name := range []string{"oauth2-redirect.html", "oauth2-redirect.js"} {
		if len(browser[name]) == 0 {
			t.Errorf("%s missing for the authorization code flow", name)
		}
	}
}

func TestSwaggerGenerate_RemovesRedirectPageWhenFlowIsGone(t *testing.T) {
	dir := t.TempDir()
	cfg := &config.Config{Output: dir, Title: "T", Version: "1", Quiet: true}
	spec := func(flows *models.OAuthFlows) *models.APISpec {
		return &models.APISpec{Title: "T", Version: "1",
			Endpoints:       []models.Endpoint{{Method: "GET", Path: "/a", Security: []map[string][]string{{"OAuth2": {}}}, Responses: map[int]models.Response{200: {Description: "OK"}}}},
			SecuritySchemes: map[string]models.SecurityScheme{"OAuth2": {Type: "oauth2", Flows: flows}},
		}
	}
	code := &models.OAuthFlows{AuthorizationCode: &models.OAuthFlow{AuthorizationURL: "https://id.example.com/a", TokenURL: "https://id.example.com/t", Scopes: map[string]string{}}}
	machine := &models.OAuthFlows{ClientCredentials: &models.OAuthFlow{TokenURL: "https://id.example.com/t", Scopes: map[string]string{}}}
	gen := NewSwaggerGenerator(cfg)
	if err := gen.Generate(spec(code)); err != nil {
		t.Fatal(err)
	}
	files, err := gen.Render(spec(machine))
	if err != nil {
		t.Fatal(err)
	}
	if stale, _ := Diff(dir, files); !slices.Contains(stale, "oauth2-redirect.html") {
		t.Errorf("--check doesn't report the leftover redirect page: %v", stale)
	}
	if err := gen.Generate(spec(machine)); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "oauth2-redirect.html")); !os.IsNotExist(err) {
		t.Error("redirect page left behind after the flow was removed")
	}
	// A file the user wrote under that name is not Specyl's to delete.
	custom := filepath.Join(dir, "oauth2-redirect.js")
	if err := os.WriteFile(custom, []byte("// mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := gen.Generate(spec(machine)); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(custom); err != nil {
		t.Error("a user's own oauth2-redirect.js was removed")
	}
}
