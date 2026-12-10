package generator

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/devenock/specyl/pkg/analyzer"
	"github.com/devenock/specyl/pkg/config"
	"github.com/devenock/specyl/pkg/models"
)

func writeOverlay(t *testing.T, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "overlay.yaml")
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// An overlay that only touches what Postman doesn't show must leave the
// collection byte-identical: proves the document -> model round trip is lossless
// for everything the analyzer produces.
func TestOverlay_PostmanRoundTripIsLossless(t *testing.T) {
	noop := writeOverlay(t, "overlay: 1.0.0\ninfo: {title: t, version: '1'}\nactions:\n  - target: $.info\n    update: {x-note: unchanged}\n")
	examples, _ := filepath.Glob(filepath.Join("..", "..", "examples", "*", "go.mod"))
	for _, mod := range examples {
		projectPath := filepath.Dir(mod)
		name := filepath.Base(projectPath)
		t.Run(name, func(t *testing.T) {
			for _, base := range []string{"", "/api/v2"} {
				cfg := &config.Config{ProjectPath: projectPath, Title: name, Version: "1.0.0", Quiet: true, BasePath: base}
				spec, err := analyzer.NewAnalyzer(cfg).Analyze()
				if err != nil {
					t.Fatal(err)
				}
				plain, err := NewPostmanGenerator(cfg).Render(spec)
				if err != nil {
					t.Fatal(err)
				}
				withOverlay := *cfg
				withOverlay.Overlays = []string{noop}
				overlaid, err := NewPostmanGenerator(&withOverlay).Render(spec)
				if err != nil {
					t.Fatal(err)
				}
				if !bytes.Equal(plain["collection.json"], overlaid["collection.json"]) {
					t.Errorf("base path %q: collection changed after a no-op overlay", base)
				}
			}
		})
	}
}

func TestOverlay_FixAppearsInBothFormats(t *testing.T) {
	spec := &models.APISpec{
		Title: "T", Version: "1",
		Endpoints: []models.Endpoint{{
			Method: "GET", Path: "/export", OperationID: "export",
			Responses: map[int]models.Response{200: {Description: "Response shape could not be inferred", Content: map[string]models.Content{"application/json": {}}}},
		}},
		Models: map[string]models.Schema{},
	}
	ov := writeOverlay(t, `
overlay: 1.0.0
info: {title: fixes, version: "1"}
actions:
  - target: $.paths['/export'].get.responses['200']
    update:
      description: CSV export
      content:
        text/csv:
          schema: {type: string, example: "id,name"}
  - target: $.paths['/export'].get.responses['200'].content['application/json']
    remove: true
`)
	cfg := &config.Config{Title: "T", Version: "1", Overlays: []string{ov}, Quiet: true}
	sw, err := NewSwaggerGenerator(cfg).Render(spec)
	if err != nil {
		t.Fatal(err)
	}
	yml := string(sw["openapi.yaml"])
	if !strings.Contains(yml, "text/csv") || strings.Contains(yml, "could not be inferred") || strings.Contains(yml, "application/json") {
		t.Errorf("overlay not applied to openapi.yaml:\n%s", yml)
	}
	if !strings.Contains(string(sw["index.html"]), "text/csv") {
		t.Error("overlay not applied to the spec embedded in index.html")
	}
	pm, err := NewPostmanGenerator(cfg).Render(spec)
	if err != nil {
		t.Fatal(err)
	}
	if col := string(pm["collection.json"]); !strings.Contains(col, "text/csv") || !strings.Contains(col, "id,name") || strings.Contains(col, "application/json") {
		t.Errorf("overlay not applied to collection.json:\n%s", col)
	}
}

func TestOverlay_UnmatchedTargetsAreReported(t *testing.T) {
	ov := writeOverlay(t, "overlay: 1.0.0\ninfo: {title: t, version: '1'}\nactions:\n  - target: $.paths['/gone'].get\n    update: {summary: x}\n")
	cfg := &config.Config{Title: "T", Version: "1", Overlays: []string{ov}}
	_, unmatched, err := Document(&models.APISpec{Title: "T"}, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if len(unmatched) != 1 {
		t.Fatalf("unmatched = %v, want the /gone action", unmatched)
	}
}

func TestOverlay_DuplicateOperationIDIsRejected(t *testing.T) {
	spec := &models.APISpec{Title: "T", Endpoints: []models.Endpoint{
		{Method: "GET", Path: "/a", OperationID: "a", Responses: map[int]models.Response{200: {Description: "OK"}}},
		{Method: "GET", Path: "/b", OperationID: "b", Responses: map[int]models.Response{200: {Description: "OK"}}},
	}}
	ov := writeOverlay(t, "overlay: 1.0.0\ninfo: {title: t, version: '1'}\nactions:\n  - target: $.paths['/b'].get\n    update: {operationId: a}\n")
	_, _, err := Document(spec, &config.Config{Title: "T", Overlays: []string{ov}})
	if err == nil || !strings.Contains(err.Error(), `operationId "a" is used by both GET /a and GET /b`) {
		t.Errorf("err = %v", err)
	}
}

// With openapi_version 3.1 the output must be a valid 3.1 document (no nullable,
// numeric exclusive bounds) and Postman, rebuilt from that document, must match
// the 3.0 collection exactly.
func TestOpenAPI31_OutputAndPostmanParity(t *testing.T) {
	noop := writeOverlay(t, "overlay: 1.0.0\ninfo: {title: t, version: '1'}\nactions:\n  - target: $.info\n    update: {x-note: unchanged}\n")
	examples, _ := filepath.Glob(filepath.Join("..", "..", "examples", "*", "go.mod"))
	for _, mod := range examples {
		projectPath := filepath.Dir(mod)
		name := filepath.Base(projectPath)
		t.Run(name, func(t *testing.T) {
			cfg := &config.Config{ProjectPath: projectPath, Title: name, Version: "1.0.0", Quiet: true}
			spec, err := analyzer.NewAnalyzer(cfg).Analyze()
			if err != nil {
				t.Fatal(err)
			}
			plain, err := NewPostmanGenerator(cfg).Render(spec)
			if err != nil {
				t.Fatal(err)
			}
			v31 := *cfg
			v31.OpenAPIVersion = "3.1"
			v31.Overlays = []string{noop}
			files, err := NewSwaggerGenerator(&v31).Render(spec)
			if err != nil {
				t.Fatal(err)
			}
			js := string(files["openapi.json"])
			if !strings.Contains(js, `"openapi": "3.1.0"`) {
				t.Error("openapi.json does not declare 3.1.0")
			}
			if strings.Contains(js, `"nullable"`) || strings.Contains(js, `"exclusiveMinimum": true`) || strings.Contains(js, `"exclusiveMaximum": true`) {
				t.Error("3.1 output still contains 3.0-only keywords")
			}
			if !strings.Contains(string(files["openapi.yaml"]), "openapi: 3.1.0") {
				t.Error("openapi.yaml does not declare 3.1.0")
			}
			overlaid, err := NewPostmanGenerator(&v31).Render(spec)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(plain["collection.json"], overlaid["collection.json"]) {
				t.Error("3.1 Postman collection differs from the 3.0 one")
			}
		})
	}
}

// The custom Authorization prefix isn't an OpenAPI field, so it must survive
// the document round trip some other way.
func TestOverlay_KeepsAuthorizationValuePrefix(t *testing.T) {
	noop := writeOverlay(t, "overlay: 1.0.0\ninfo: {title: t, version: '1'}\nactions:\n  - target: $.info\n    update: {x-note: unchanged}\n")
	spec := &models.APISpec{
		Title: "T", Version: "1",
		Endpoints: []models.Endpoint{{
			Method: "GET", Path: "/me", OperationID: "me",
			Security:  []map[string][]string{{"TokenAuth": {}}},
			Responses: map[int]models.Response{200: {Description: "OK"}},
		}},
		SecuritySchemes: map[string]models.SecurityScheme{"TokenAuth": {Type: "apiKey", In: "header", Name: "Authorization", ValuePrefix: "Token"}},
	}
	cfg := &config.Config{Title: "T", Version: "1", Quiet: true}
	plain, err := NewPostmanGenerator(cfg).Render(spec)
	if err != nil {
		t.Fatal(err)
	}
	withOverlay := *cfg
	withOverlay.Overlays = []string{noop}
	overlaid, err := NewPostmanGenerator(&withOverlay).Render(spec)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(plain["collection.json"], overlaid["collection.json"]) {
		t.Errorf("collection changed after a no-op overlay:\n%s", overlaid["collection.json"])
	}
}
