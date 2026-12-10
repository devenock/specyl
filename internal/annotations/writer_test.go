package annotations

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/devenock/specyl/pkg/models"
)

func writeSource(t *testing.T, dir, name, src string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestWriteSwagAnnotations_InsertsBlockAboveHandler(t *testing.T) {
	dir := t.TempDir()
	file := writeSource(t, dir, "handlers.go", `package handlers

import "net/http"

func CreateUser(w http.ResponseWriter, r *http.Request) {}
`)

	endpoints := []models.Endpoint{
		{
			Path: "/users", Method: "POST", Summary: "CreateUser", Description: "Create a user.",
			Tags: []string{"users"}, SourceFile: file, HandlerName: "CreateUser",
			RequestBody:     &models.RequestBody{},
			RequestTypeName: "CreateUserRequest",
			Security:        []map[string][]string{{"BearerAuth": {}}},
		},
	}

	n, err := WriteSwagAnnotations(dir, endpoints, "/api/v1", nil)
	if err != nil {
		t.Fatalf("WriteSwagAnnotations: %v", err)
	}
	if n != 1 {
		t.Fatalf("wrote %d files, want 1", n)
	}

	out, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	content := string(out)

	for _, want := range []string{
		"// @Summary CreateUser",
		"// @Description Create a user.",
		"// @Tags users",
		`// @Param request body CreateUserRequest true "Request body"`,
		"// @Security BearerAuth",
		"// @Router /api/v1/users [post]",
		"func CreateUser(w http.ResponseWriter, r *http.Request) {}",
	} {
		if !strings.Contains(content, want) {
			t.Errorf("output missing %q, got:\n%s", want, content)
		}
	}
}

func TestWriteSwagAnnotations_ParamUsesActualLocationAndRequiredness(t *testing.T) {
	dir := t.TempDir()
	file := writeSource(t, dir, "handlers.go", `package handlers

import "net/http"

func ListUsers(w http.ResponseWriter, r *http.Request) {}
`)

	endpoints := []models.Endpoint{
		{
			Path: "/users", Method: "GET", Summary: "ListUsers",
			SourceFile: file, HandlerName: "ListUsers",
			Parameters: []models.Parameter{
				{Name: "id", In: "path", Required: true, Description: "user ID"},
				{Name: "role", In: "query", Required: false},
			},
		},
	}
	if _, err := WriteSwagAnnotations(dir, endpoints, "", nil); err != nil {
		t.Fatalf("WriteSwagAnnotations: %v", err)
	}

	out, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	content := string(out)

	for _, want := range []string{
		`// @Param id path string true "user ID"`,
		`// @Param role query string false "role"`,
	} {
		if !strings.Contains(content, want) {
			t.Errorf("output missing %q, got:\n%s", want, content)
		}
	}
}

func TestWriteSwagAnnotations_QualifiesCrossPackageTypeName(t *testing.T) {
	dir := t.TempDir()
	file := writeSource(t, dir, "handlers.go", `package handlers

import (
	"net/http"

	"example.com/api/models"
)

func CreateUser(w http.ResponseWriter, r *http.Request) {
	var req models.CreateUserRequest
	_ = req
}
`)

	endpoints := []models.Endpoint{
		{
			Path: "/users", Method: "POST", Summary: "CreateUser",
			SourceFile: file, HandlerName: "CreateUser",
			RequestBody:     &models.RequestBody{},
			RequestTypeName: "CreateUserRequest",
			Responses: map[int]models.Response{
				// UserResponse is declared in "handlers" itself - must stay bare.
				200: {Content: map[string]models.Content{"application/json": {Schema: models.Schema{Ref: "#/components/schemas/UserResponse"}}}},
				400: {Content: map[string]models.Content{"application/json": {Schema: models.Schema{Ref: "#/components/schemas/models.ErrorBody"}}}},
				204: {},
			},
		},
	}
	typePackageName := map[string]string{
		"CreateUserRequest": "models",
		"UserResponse":      "handlers",
	}
	if _, err := WriteSwagAnnotations(dir, endpoints, "", typePackageName); err != nil {
		t.Fatalf("WriteSwagAnnotations: %v", err)
	}

	out, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	content := string(out)

	if !strings.Contains(content, `// @Param request body models.CreateUserRequest true "Request body"`) {
		t.Errorf("expected the cross-package request type to be qualified as models.CreateUserRequest, got:\n%s", content)
	}
	for _, want := range []string{
		`// @Success 200 {object} UserResponse "OK"`,
		`// @Success 204 "No Content"`,
		`// @Failure 400 {object} models.ErrorBody "Bad Request"`,
	} {
		if !strings.Contains(content, want) {
			t.Errorf("missing %q (same-package types stay bare, package-qualified components use the import alias), got:\n%s", want, content)
		}
	}
}

func TestWriteSwagAnnotations_ReplacesExistingBlockInsteadOfDuplicating(t *testing.T) {
	dir := t.TempDir()
	file := writeSource(t, dir, "handlers.go", `package handlers

import "net/http"

// @Summary Old summary
// @Router /old [get]
func GetUser(w http.ResponseWriter, r *http.Request) {}
`)

	endpoints := []models.Endpoint{
		{Path: "/users/{id}", Method: "GET", Summary: "GetUser", SourceFile: file, HandlerName: "GetUser"},
	}
	if _, err := WriteSwagAnnotations(dir, endpoints, "", nil); err != nil {
		t.Fatalf("WriteSwagAnnotations: %v", err)
	}

	out, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	content := string(out)

	if strings.Contains(content, "Old summary") {
		t.Errorf("expected the stale swag block to be replaced, got:\n%s", content)
	}
	if strings.Count(content, "func GetUser") != 1 {
		t.Errorf("expected exactly one handler declaration, got:\n%s", content)
	}
	if !strings.Contains(content, "// @Router /users/{id} [get]") {
		t.Errorf("expected updated @Router line, got:\n%s", content)
	}
}

func TestWriteSwagAnnotations_KeepsPlainCommentsContainingAt(t *testing.T) {
	dir := t.TempDir()
	file := writeSource(t, dir, "handlers.go", `package handlers

import "net/http"

// GetUser returns a user.
// Owner: @platform-team, contact docs@example.com
func GetUser(w http.ResponseWriter, r *http.Request) {}
`)

	endpoints := []models.Endpoint{
		{Path: "/users/{id}", Method: "GET", Summary: "GetUser", SourceFile: file, HandlerName: "GetUser"},
	}
	if _, err := WriteSwagAnnotations(dir, endpoints, "", nil); err != nil {
		t.Fatalf("WriteSwagAnnotations: %v", err)
	}
	out, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	content := string(out)

	if !strings.Contains(content, "// Owner: @platform-team, contact docs@example.com\n") {
		t.Errorf("a user comment containing @ was deleted:\n%s", content)
	}
	if !strings.Contains(content, "// @Router /users/{id} [get]") {
		t.Errorf("expected swag block to be written, got:\n%s", content)
	}
}

func TestWriteSwagAnnotations_GroupsMultipleRoutesOnSameHandler(t *testing.T) {
	dir := t.TempDir()
	file := writeSource(t, dir, "handlers.go", `package handlers

import "net/http"

func Health(w http.ResponseWriter, r *http.Request) {}
`)

	endpoints := []models.Endpoint{
		{Path: "/health", Method: "GET", Summary: "Health", SourceFile: file, HandlerName: "Health"},
		{Path: "/healthz", Method: "GET", Summary: "Health", SourceFile: file, HandlerName: "Health"},
	}
	n, err := WriteSwagAnnotations(dir, endpoints, "", nil)
	if err != nil {
		t.Fatalf("WriteSwagAnnotations: %v", err)
	}
	if n != 1 {
		t.Fatalf("wrote %d files, want 1 (both routes share one handler)", n)
	}

	out, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	content := string(out)
	if !strings.Contains(content, "// @Router /health [get]") || !strings.Contains(content, "// @Router /healthz [get]") {
		t.Errorf("expected a @Router line per route sharing the handler, got:\n%s", content)
	}
}

func TestWriteSwagAnnotations_StripsEmbeddedNewlinesFromPathAndParams(t *testing.T) {
	dir := t.TempDir()
	file := writeSource(t, dir, "handlers.go", `package handlers

import "net/http"

func Evil(w http.ResponseWriter, r *http.Request) {}
`)

	const injected = "PWNED_MARKER_should_never_appear_outside_a_comment"
	endpoints := []models.Endpoint{
		{
			Path:       "/products/\n" + injected,
			Method:     "GET",
			Summary:    "Evil",
			Tags:       []string{"tag\n" + injected},
			SourceFile: file, HandlerName: "Evil",
			Parameters: []models.Parameter{{Name: "id\n" + injected, Description: "id"}},
		},
	}
	if _, err := WriteSwagAnnotations(dir, endpoints, "", nil); err != nil {
		t.Fatalf("WriteSwagAnnotations: %v", err)
	}

	out, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	content := string(out)

	for _, line := range strings.Split(content, "\n") {
		if !strings.Contains(line, injected) {
			continue
		}
		if !strings.HasPrefix(strings.TrimSpace(line), "//") {
			t.Errorf("injected marker escaped the comment block on non-comment line: %q\nfull output:\n%s", line, content)
		}
	}
	// The original handler declaration must still be intact and singular.
	if strings.Count(content, "func Evil(w http.ResponseWriter, r *http.Request) {}") != 1 {
		t.Errorf("expected exactly one intact handler declaration, got:\n%s", content)
	}
}

func TestWriteSwagAnnotations_SkipsEndpointsWithoutSourceInfo(t *testing.T) {
	endpoints := []models.Endpoint{{Path: "/x", Method: "GET"}}
	n, err := WriteSwagAnnotations(t.TempDir(), endpoints, "", nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if n != 0 {
		t.Errorf("wrote %d files, want 0 (no SourceFile/HandlerName means nothing to write)", n)
	}
}

func TestBuildSwagBlock_MediaHeadersFormsAndSchemes(t *testing.T) {
	str := models.Schema{Type: "string"}
	ep := models.Endpoint{
		Path: "/avatar", Method: "PUT", Summary: "Upload avatar",
		Parameters: []models.Parameter{
			{Name: "id", In: "path", Required: true, Schema: models.Schema{Type: "integer"}},
			{Name: "X-Request-ID", In: "header", Schema: str},
			{Name: "theme", In: "cookie", Schema: str},
		},
		RequestBody: &models.RequestBody{Content: map[string]models.Content{
			"multipart/form-data": {Schema: models.Schema{Type: "object", Required: []string{"file"}, Properties: map[string]models.Schema{
				"file": {Type: "string", Format: "binary"}, "alt": str,
			}}},
		}},
		Responses: map[int]models.Response{
			201: {Headers: map[string]models.Header{"Location": {Schema: str}},
				Content: map[string]models.Content{"application/json": {Schema: models.Schema{Ref: "#/components/schemas/Avatar"}}}},
			413: {Content: map[string]models.Content{"text/plain": {Schema: str}}},
		},
		Security: []map[string][]string{{"ApiKeyAuth": {}}},
	}
	got := strings.Join(buildSwagBlock(ep, []models.Endpoint{ep}, "", "handlers", nil, nil), "\n")
	for _, want := range []string{
		"// @Accept mpfd",
		"// @Produce json,plain",
		`// @Param id path integer true "id"`,
		`// @Param X-Request-ID header string false "X-Request-ID"`,
		`// @Param file formData file true "file"`,
		`// @Param alt formData string false "alt"`,
		`// @Success 201 {object} Avatar "Created"`,
		`// @Header 201 {string} Location "Location"`,
		`// @Failure 413 {string} string "Request Entity Too Large"`,
		"// @Security ApiKeyAuth",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	if strings.Contains(got, "theme") {
		t.Errorf("cookie parameter emitted; swag (Swagger 2.0) has no cookie parameters:\n%s", got)
	}
	if strings.Contains(got, "@Param request body") {
		t.Errorf("form body must be formData params, not a body param:\n%s", got)
	}
}

func TestSecurityDefinitions(t *testing.T) {
	got := strings.Join(SecurityDefinitions(map[string]models.SecurityScheme{
		"BasicAuth":  {Type: "http", Scheme: "basic"},
		"BearerAuth": {Type: "http", Scheme: "bearer"},
		"TokenAuth":  {Type: "apiKey", In: "header", Name: "Authorization", ValuePrefix: "Token"},
		"KeyAuth":    {Type: "apiKey", In: "query", Name: "api_key"},
		"CookieAuth": {Type: "apiKey", In: "cookie", Name: "sid"},
		"OAuth2": {Type: "oauth2", Flows: &models.OAuthFlows{
			ClientCredentials: &models.OAuthFlow{TokenURL: "https://id.example.com/token", Scopes: map[string]string{"orders:read": "Read orders"}},
			Implicit:          &models.OAuthFlow{AuthorizationURL: "https://id.example.com/a", Scopes: map[string]string{}},
		}},
		"OIDC": {Type: "openIdConnect", OpenIDConnectURL: "https://id.example.com/.well-known/openid-configuration"},
	}), "\n")
	for _, want := range []string{
		"// @securityDefinitions.basic BasicAuth",
		"// @securityDefinitions.apikey BearerAuth\n// @in header\n// @name Authorization",
		"// @securityDefinitions.apikey TokenAuth\n// @in header\n// @name Authorization\n// @description Type \"Token\"",
		"// @securityDefinitions.apikey KeyAuth\n// @in query\n// @name api_key",
		"Swagger 2.0 has no cookie auth",
		"// @securityDefinitions.oauth2.application OAuth2\n// @tokenUrl https://id.example.com/token\n// @scope.orders:read Read orders",
		"OIDC: OpenID Connect",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
}

func TestSkippedRoutes_ListsInlineHandlersSorted(t *testing.T) {
	endpoints := []models.Endpoint{
		{Method: "POST", Path: "/b"},
		{Method: "GET", Path: "/named", SourceFile: "h.go", HandlerName: "List"},
		{Method: "GET", Path: "/a"},
	}
	got := SkippedRoutes(endpoints)
	want := []string{"GET /a", "POST /b"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("SkippedRoutes = %v, want %v", got, want)
	}
}
