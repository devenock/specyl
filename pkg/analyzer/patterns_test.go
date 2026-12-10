package analyzer

import (
	"testing"

	"github.com/devenock/specyl/pkg/config"
)

// Patterns from real projects that earlier versions missed.

func TestAnalyze_GinWrapperStructAndHelperParams(t *testing.T) {
	dir := writeProject(t, map[string]string{
		"go.mod": "module example.com/api\n\ngo 1.24\n\nrequire github.com/gin-gonic/gin v1.10.0\n",
		"app/app.go": `package app

import (
	"strconv"

	"github.com/gin-gonic/gin"
)

type Gin struct {
	C *gin.Context
}

type Response struct {
	Code int         ` + "`json:\"code\"`" + `
	Msg  string      ` + "`json:\"msg\"`" + `
	Data interface{} ` + "`json:\"data\"`" + `
}

func (g *Gin) Response(httpCode, errCode int, data interface{}) {
	g.C.JSON(httpCode, Response{Code: errCode, Data: data})
}

func GetPage(c *gin.Context) int {
	page, _ := strconv.Atoi(c.Query("page"))
	return page
}
`,
		"main.go": `package main

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"example.com/api/app"
)

func main() {
	r := gin.New()
	r.GET("/tags", GetTags)
}

func GetTags(c *gin.Context) {
	appG := app.Gin{C: c}
	_ = app.GetPage(c)
	appG.Response(http.StatusOK, 0, nil)
}
`,
	})
	spec := analyze(t, dir, "")
	ep := findEndpoint(t, spec, "GET", "/tags")
	if _, ok := paramOf(ep, "query", "page"); !ok {
		t.Errorf("query param page read inside app.GetPage(c) was not found; params = %v", ep.Parameters)
	}
	resp, ok := ep.Responses[200]
	if !ok {
		t.Fatalf("200 written through appG.Response was not found; responses = %v", ep.Responses)
	}
	if s := deref(spec, resp.Content["application/json"].Schema); s.Properties["code"].Type != "integer" {
		t.Errorf("200 schema = %+v, want the app.Response struct", s)
	}
}

func TestAnalyze_ChiRenderRespondAndNoBody(t *testing.T) {
	dir := writeProject(t, map[string]string{
		"go.mod": "module example.com/api\n\ngo 1.24\n\nrequire (\n\tgithub.com/go-chi/chi/v5 v5.0.12\n\tgithub.com/go-chi/render v1.0.3\n)\n",
		"main.go": `package main

import (
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/render"
)

type Profile struct {
	Name string ` + "`json:\"name\"`" + `
}

func main() {
	r := chi.NewRouter()
	r.Get("/profile", getProfile)
	r.Delete("/profile", deleteProfile)
	http.ListenAndServe(":3000", r)
}

func getProfile(w http.ResponseWriter, r *http.Request) {
	render.Respond(w, r, &Profile{})
}

func deleteProfile(w http.ResponseWriter, r *http.Request) {
	render.Status(r, http.StatusNoContent)
	render.Respond(w, r, http.NoBody)
}
`,
	})
	spec := analyze(t, dir, "")
	get := findEndpoint(t, spec, "GET", "/profile")
	if s := deref(spec, get.Responses[200].Content["application/json"].Schema); s.Properties["name"].Type != "string" {
		t.Errorf("GET 200 = %+v, want the Profile schema from render.Respond", get.Responses[200])
	}
	del := findEndpoint(t, spec, "DELETE", "/profile")
	r, ok := del.Responses[204]
	if !ok || len(r.Content) != 0 {
		t.Errorf("DELETE responses = %+v, want a bodiless 204", del.Responses)
	}
}

func TestAnalyze_OnlyErrorResponsesGetPlaceholderSuccess(t *testing.T) {
	dir := writeProject(t, map[string]string{
		"go.mod": "module example.com/api\n\ngo 1.24\n\nrequire github.com/gin-gonic/gin v1.10.0\n",
		"main.go": `package main

import "github.com/gin-gonic/gin"

func main() {
	r := gin.New()
	r.GET("/thing", Thing)
}

func Thing(c *gin.Context) {
	if c.Query("id") == "" {
		c.JSON(400, gin.H{"error": "id required"})
		return
	}
	load(c)
}

func load(c *gin.Context) { c.Header("X-Loaded", "1") }
`,
	})
	ep := findEndpoint(t, analyze(t, dir, ""), "GET", "/thing")
	if _, ok := ep.Responses[200]; !ok {
		t.Errorf("responses = %v, want a placeholder 200 next to the 400", ep.Responses)
	}
	if _, ok := ep.Responses[400]; !ok {
		t.Errorf("responses = %v, want the 400 kept", ep.Responses)
	}
}

func TestAnalyze_AuthMiddlewareFailureResponsesAreDocumented(t *testing.T) {
	dir := writeProject(t, map[string]string{
		"go.mod": "module example.com/api\n\ngo 1.24\n\nrequire github.com/gin-gonic/gin v1.10.0\n",
		"main.go": `package main

import "github.com/gin-gonic/gin"

func main() {
	r := gin.New()
	r.GET("/public", Public)
	api := r.Group("/api", Auth())
	api.GET("/me", Me)
}

func Public(c *gin.Context) { c.JSON(200, gin.H{"ok": true}) }
func Me(c *gin.Context)     { c.JSON(200, gin.H{"ok": true}) }

func Auth() gin.HandlerFunc {
	return func(c *gin.Context) {
		if c.GetHeader("Authorization") == "" {
			c.AbortWithStatusJSON(401, gin.H{"error": "unauthorized"})
			return
		}
		c.Next()
	}
}
`,
	})
	spec := analyze(t, dir, "")
	if _, ok := findEndpoint(t, spec, "GET", "/api/me").Responses[401]; !ok {
		t.Errorf("protected route has no 401 from its auth middleware")
	}
	if _, ok := findEndpoint(t, spec, "GET", "/public").Responses[401]; ok {
		t.Errorf("public route got a 401 it never returns")
	}
}

func TestAnalyze_AngleBracketParamsAndUnsupportedRouter(t *testing.T) {
	dir := writeProject(t, map[string]string{
		"go.mod": "module example.com/api\n\ngo 1.24\n\nrequire github.com/go-ozzo/ozzo-routing/v2 v2.4.0\n",
		"main.go": `package main

import routing "github.com/go-ozzo/ozzo-routing/v2"

func main() {
	r := routing.New()
	r.Get("/albums/<id>", getAlbum)
	r.Get("/tracks/<id:\\d+>", getAlbum)
}

func getAlbum(c *routing.Context) error { return nil }
`,
	})
	cfg := &config.Config{ProjectPath: dir, DocType: "swagger", Title: "T", Version: "1"}
	a := NewAnalyzer(cfg)
	spec, err := a.Analyze()
	if err != nil {
		t.Fatalf("Analyze: %v", err)
	}
	findEndpoint(t, spec, "GET", "/albums/{id}")
	findEndpoint(t, spec, "GET", "/tracks/{id}")
	if got := a.UnsupportedRouter(); got == "" {
		t.Errorf("UnsupportedRouter() is empty for an ozzo-routing project")
	}
}
