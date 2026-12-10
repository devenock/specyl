package generator

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/devenock/specyl/pkg/config"
	"github.com/devenock/specyl/pkg/models"
)

func TestSwaggerGenerate_WritesExpectedFiles(t *testing.T) {
	dir := t.TempDir()
	cfg := &config.Config{Output: dir, Title: "My API", Version: "1.0.0", Quiet: true}
	g := NewSwaggerGenerator(cfg)
	spec := &models.APISpec{
		Title:   "My API",
		Version: "1.0.0",
		Endpoints: []models.Endpoint{
			{Method: "GET", Path: "/health", Responses: map[int]models.Response{200: {Description: "ok"}}},
		},
	}
	if err := g.Generate(spec); err != nil {
		t.Fatalf("Generate: %v", err)
	}
	for _, f := range []string{"openapi.json", "openapi.yaml", "index.html"} {
		if _, err := os.Stat(filepath.Join(dir, f)); err != nil {
			t.Errorf("expected %s to be written: %v", f, err)
		}
	}

	raw, err := os.ReadFile(filepath.Join(dir, "openapi.json"))
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]interface{}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("openapi.json is not valid JSON: %v", err)
	}
	paths, ok := doc["paths"].(map[string]interface{})
	if !ok || paths["/health"] == nil {
		t.Errorf("openapi.json paths = %v, want a /health entry", doc["paths"])
	}
}

func TestGenerateSwaggerUI_EscapesTitleAgainstXSS(t *testing.T) {
	cfg := &config.Config{Title: `</title><script>alert(1)</script>`}
	page, err := NewSwaggerGenerator(cfg).swaggerUIPage(map[string]interface{}{})
	if err != nil {
		t.Fatal(err)
	}
	html := string(page)
	if strings.Contains(html, "<script>alert(1)</script>") {
		t.Fatal("title was embedded unescaped: a crafted title can inject a script into the generated Swagger UI page")
	}
	if !strings.Contains(html, "&lt;script&gt;") {
		t.Errorf("expected the title to be HTML-escaped, got: %s", html)
	}
}

func TestSchemaToMap_RefIsExclusive(t *testing.T) {
	s := models.Schema{Ref: "#/components/schemas/Widget", Type: "object", Description: "should be dropped"}
	m := schemaToMap(s)
	if len(m) != 1 || m["$ref"] != "#/components/schemas/Widget" {
		t.Errorf("schemaToMap with Ref set = %v, want only {$ref: ...} (OpenAPI 3.0 forbids $ref siblings)", m)
	}
}

func TestSchemaToMap_NullableOnNonRefSchema(t *testing.T) {
	s := models.Schema{Type: "number", Format: "double", Nullable: true}
	m := schemaToMap(s)
	if m["nullable"] != true {
		t.Errorf("schemaToMap = %v, want nullable: true for a pointer-derived schema", m)
	}
}

func TestSchemaToMap_OmitsNullableWhenFalse(t *testing.T) {
	s := models.Schema{Type: "string"}
	m := schemaToMap(s)
	if _, ok := m["nullable"]; ok {
		t.Errorf("schemaToMap = %v, want no \"nullable\" key for a non-nullable schema", m)
	}
}

func TestConvertToOpenAPI_AddsBearerSecuritySchemeOnlyWhenUsed(t *testing.T) {
	cfg := &config.Config{Title: "T", Version: "1.0.0"}
	g := NewSwaggerGenerator(cfg)

	noAuth := &models.APISpec{Endpoints: []models.Endpoint{
		{Method: "GET", Path: "/x", Responses: map[int]models.Response{}},
	}}
	if _, ok := g.convertToOpenAPI(noAuth)["components"]; ok {
		t.Error("no endpoint uses security, want no components.securitySchemes")
	}

	withAuth := &models.APISpec{Endpoints: []models.Endpoint{
		{Method: "GET", Path: "/x", Security: []map[string][]string{{"BearerAuth": {}}}, Responses: map[int]models.Response{}},
	}}
	comp, ok := g.convertToOpenAPI(withAuth)["components"].(map[string]interface{})
	if !ok {
		t.Fatal("expected components when an endpoint uses security")
	}
	if _, ok := comp["securitySchemes"]; !ok {
		t.Error("expected components.securitySchemes.BearerAuth")
	}
}

func TestConvertEndpoint_NoInventedRequestBody(t *testing.T) {
	g := &SwaggerGenerator{config: &config.Config{}}
	op := g.convertEndpoint(models.Endpoint{Method: "POST", Path: "/x", Responses: map[int]models.Response{204: {}}})
	if _, has := op["requestBody"]; has {
		t.Errorf("requestBody = %v, want none when the analyzer found no body", op["requestBody"])
	}
	if _, has := op["description"]; has {
		t.Errorf("empty description emitted")
	}
	resp := op["responses"].(map[string]interface{})["204"].(map[string]interface{})
	if _, has := resp["content"]; has || resp["description"] != "No Content" {
		t.Errorf("204 response = %v, want status-text description and no content", resp)
	}
}

func TestSchemaToMap_UntypedAndConstraints(t *testing.T) {
	if m := schemaToMap(models.Schema{}); len(m) != 0 {
		t.Errorf("empty schema = %v, want {} (any value)", m)
	}
	one, ten, three := 1.0, 10.0, 3
	m := schemaToMap(models.Schema{
		Type: "integer", Minimum: &one, Maximum: &ten, ExclusiveMaximum: true, Default: 5,
	})
	if m["minimum"] != 1.0 || m["maximum"] != 10.0 || m["exclusiveMaximum"] != true || m["default"] != 5 {
		t.Errorf("numeric constraints = %v", m)
	}
	m = schemaToMap(models.Schema{Type: "string", MinLength: &three})
	if m["minLength"] != 3 {
		t.Errorf("minLength = %v, want 3", m["minLength"])
	}
	m = schemaToMap(models.Schema{Type: "object", AdditionalProperties: models.Schema{Type: "string"}})
	if ap, ok := m["additionalProperties"].(map[string]interface{}); !ok || ap["type"] != "string" {
		t.Errorf("additionalProperties = %#v, want a nested schema map", m["additionalProperties"])
	}
	if m := schemaToMap(models.Schema{Type: "array"}); m["items"] == nil {
		t.Errorf("array without items = %v, want items: {}", m)
	}
}

// The page must work when opened from disk, where browsers block fetch(),
// and must not contact validator.swagger.io.
func TestSwaggerUIPage_EmbedsSpecAndDisablesValidator(t *testing.T) {
	page, err := NewSwaggerGenerator(&config.Config{}).swaggerUIPage(map[string]interface{}{"openapi": "3.0.3"})
	if err != nil {
		t.Fatal(err)
	}
	html := string(page)
	if !strings.Contains(html, `spec: {"openapi":"3.0.3"}`) {
		t.Errorf("spec is not embedded in the page:\n%s", html)
	}
	if strings.Contains(html, "url:") {
		t.Error("page still fetches the spec by URL, which fails from file://")
	}
	if !strings.Contains(html, "validatorUrl: null") {
		t.Error("validatorUrl must be null so the spec URL isn't sent to validator.swagger.io")
	}
}

// A description containing </script> must not end the inline script early.
func TestSwaggerUIPage_SpecCannotCloseScript(t *testing.T) {
	spec := map[string]interface{}{"info": map[string]interface{}{"description": "</script><script>alert(1)</script>"}}
	page, err := NewSwaggerGenerator(&config.Config{}).swaggerUIPage(spec)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(page), "</script><script>alert(1)") {
		t.Fatal("spec text closed the script element")
	}
}
