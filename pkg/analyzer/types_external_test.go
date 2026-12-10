package analyzer

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/devenock/specyl/pkg/config"
	"github.com/devenock/specyl/pkg/models"
)

func TestAnalyze_GenericsAreInstantiatedPerTypeArgument(t *testing.T) {
	dir := writeProject(t, map[string]string{
		"go.mod": "module example.com/api\n\ngo 1.24\n\nrequire github.com/gin-gonic/gin v1.10.0\n",
		"main.go": `package main

import "github.com/gin-gonic/gin"

type User struct {
	Name string ` + "`json:\"name\"`" + `
}

type Order struct {
	Total float64 ` + "`json:\"total\"`" + `
}

type Envelope[T any] struct {
	Data T ` + "`json:\"data\"`" + `
}

type Page[T any] struct {
	Items []T ` + "`json:\"items\"`" + `
}

type Pair[K comparable, V any] struct {
	Key   K ` + "`json:\"key\"`" + `
	Value V ` + "`json:\"value\"`" + `
}

type Wrapped struct {
	Envelope[User]
	Note string ` + "`json:\"note\"`" + `
}

func main() {
	r := gin.New()
	r.GET("/user", func(c *gin.Context) { c.JSON(200, Envelope[User]{}) })
	r.GET("/orders", func(c *gin.Context) { c.JSON(200, Envelope[Page[Order]]{}) })
	r.GET("/pair", func(c *gin.Context) { c.JSON(200, Pair[string, User]{}) })
	r.GET("/wrapped", func(c *gin.Context) { c.JSON(200, Wrapped{}) })
}
`,
	})
	spec := analyze(t, dir, "")
	schemaOf := func(path string) models.Schema {
		return findEndpoint(t, spec, "GET", path).Responses[200].Content["application/json"].Schema
	}
	if got := schemaOf("/user").Ref; got != "#/components/schemas/Envelope_User" {
		t.Fatalf("/user ref = %q", got)
	}
	if got := spec.Models["Envelope_User"].Properties["data"].Ref; got != "#/components/schemas/User" {
		t.Errorf("Envelope_User.data = %q, want a ref to User", got)
	}
	page := spec.Models["Page_Order"]
	if page.Properties["items"].Items == nil || page.Properties["items"].Items.Ref != "#/components/schemas/Order" {
		t.Errorf("Page_Order.items = %+v", page.Properties["items"])
	}
	if got := spec.Models["Envelope_Page_Order"].Properties["data"].Ref; got != "#/components/schemas/Page_Order" {
		t.Errorf("nested instantiation data = %q", got)
	}
	pair := spec.Models["Pair_string_User"]
	if pair.Properties["key"].Type != "string" || pair.Properties["value"].Ref != "#/components/schemas/User" {
		t.Errorf("Pair_string_User = %+v", pair)
	}
	if got := spec.Models["Wrapped"].Properties["data"].Ref; got != "#/components/schemas/User" {
		t.Errorf("embedded Envelope[User] promoted data = %q", got)
	}
}

func TestAnalyze_TypesWithTheirOwnEncoding(t *testing.T) {
	dir := writeProject(t, map[string]string{
		"go.mod": "module example.com/api\n\ngo 1.24\n\nrequire github.com/gin-gonic/gin v1.10.0\n",
		"main.go": `package main

import "github.com/gin-gonic/gin"

type Level int

func (l Level) MarshalText() ([]byte, error) { return []byte("high"), nil }

type Money struct{ cents int64 }

func (m Money) MarshalJSON() ([]byte, error) { return []byte("\"1.00\""), nil }

type Item struct {
	Level Level ` + "`json:\"level\"`" + `
	Price Money ` + "`json:\"price\"`" + `
}

func main() {
	r := gin.New()
	r.GET("/item", func(c *gin.Context) { c.JSON(200, Item{}) })
}
`,
	})
	spec := analyze(t, dir, "")
	item := spec.Models["Item"]
	if item.Properties["level"].Type != "string" {
		t.Errorf("MarshalText type = %+v, want string", item.Properties["level"])
	}
	if p := item.Properties["price"]; p.Type != "" || len(p.Properties) != 0 || p.Description == "" {
		t.Errorf("MarshalJSON type = %+v, want an unknown shape with an explanation, not its fields", p)
	}
}

func TestAnalyze_TypesFromAnotherModuleAreRead(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go not installed")
	}
	root := t.TempDir()
	writeProjectAt(t, filepath.Join(root, "shared"), map[string]string{
		"go.mod": "module example.com/shared\n\ngo 1.24\n",
		"dto/dto.go": `package dto

type Status string

const (
	StatusOpen   Status = "open"
	StatusClosed Status = "closed"
)

type Order struct {
	ID     string ` + "`json:\"id\" binding:\"required\"`" + `
	Status Status ` + "`json:\"status\"`" + `
}
`,
	})
	api := filepath.Join(root, "api")
	writeProjectAt(t, api, map[string]string{
		"go.mod": "module example.com/api\n\ngo 1.24\n\nrequire example.com/shared v0.0.0\n\nreplace example.com/shared => ../shared\n",
		"main.go": `package main

import (
	"encoding/json"
	"net/http"

	"example.com/shared/dto"
)

func main() {
	http.HandleFunc("GET /orders/{id}", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(dto.Order{})
	})
}
`,
	})
	spec := analyze(t, api, "")
	order, ok := spec.Models["Order"]
	if !ok {
		t.Fatalf("Order from the shared module wasn't documented; models = %v", keys(spec.Models))
	}
	if order.Properties["id"].Type != "string" || len(order.Required) != 1 {
		t.Errorf("Order = %+v", order)
	}
	if got := order.Properties["status"].Enum; len(got) != 2 {
		t.Errorf("enum declared in the shared module = %v", got)
	}
}

func writeProjectAt(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for rel, content := range files {
		p := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func keys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

func TestValidImportPath(t *testing.T) {
	for _, ok := range []string{"github.com/a/b", "example.com/x/v2", "gopkg.in/yaml.v3", "net/http"} {
		if !validImportPath(ok) {
			t.Errorf("%q rejected", ok)
		}
	}
	for _, bad := range []string{"-toolexec=x", "../x", "/abs", "a b", "a;b", "x//y", ""} {
		if validImportPath(bad) {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestAnalyze_SchemaNamesPinComponentNames(t *testing.T) {
	files := map[string]string{
		"go.mod": "module example.com/api\n\ngo 1.24\n\nrequire github.com/gin-gonic/gin v1.10.0\n",
		"users/users.go": `package users

type Response struct {
	Name string ` + "`json:\"name\"`" + `
}
`,
		"main.go": `package main

import (
	"github.com/gin-gonic/gin"
	"example.com/api/users"
)

func main() {
	r := gin.New()
	r.GET("/user", func(c *gin.Context) { c.JSON(200, users.Response{}) })
}
`,
	}
	run := func(files map[string]string, pins []config.SchemaName) (*models.APISpec, *Analyzer) {
		dir := writeProject(t, files)
		a := NewAnalyzer(&config.Config{ProjectPath: dir, DocType: "swagger", Title: "T", Version: "1", SchemaNames: pins})
		spec, err := a.Analyze()
		if err != nil {
			t.Fatal(err)
		}
		return spec, a
	}
	spec, _ := run(files, nil)
	if _, ok := spec.Models["Response"]; !ok {
		t.Fatalf("baseline: expected bare name Response, got %v", keys(spec.Models))
	}

	// A second package adds its own Response: without a pin, users.Response is renamed.
	files["orders/orders.go"] = "package orders\n\ntype Response struct {\n\tTotal int `json:\"total\"`\n}\n"
	spec, _ = run(files, nil)
	if _, ok := spec.Models["Response"]; ok {
		t.Fatalf("expected both Responses to be qualified once they collide, got %v", keys(spec.Models))
	}

	pins := []config.SchemaName{
		{Type: "example.com/api/users.Response", Name: "Response"},
		{Type: "example.com/api/gone.Thing", Name: "Thing"},
	}
	spec, a := run(files, pins)
	if got := findEndpoint(t, spec, "GET", "/user").Responses[200].Content["application/json"].Schema.Ref; got != "#/components/schemas/Response" {
		t.Errorf("pinned ref = %q, want #/components/schemas/Response", got)
	}
	if unused := a.UnusedSchemaNames(); len(unused) != 1 || unused[0] != "example.com/api/gone.Thing" {
		t.Errorf("UnusedSchemaNames = %v", unused)
	}
}
