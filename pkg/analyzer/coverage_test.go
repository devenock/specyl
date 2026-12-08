package analyzer

import (
	"testing"

	"github.com/devenock/specyl/pkg/models"
)

func paramOf(ep models.Endpoint, in, name string) (models.Parameter, bool) {
	for _, p := range ep.Parameters {
		if p.In == in && p.Name == name {
			return p, true
		}
	}
	return models.Parameter{}, false
}

func schemeOf(t *testing.T, spec *models.APISpec, ep models.Endpoint) models.SecurityScheme {
	t.Helper()
	if len(ep.Security) != 1 || len(ep.Security[0]) != 1 {
		t.Fatalf("%s %s security = %v, want exactly one scheme", ep.Method, ep.Path, ep.Security)
	}
	for name := range ep.Security[0] {
		s, ok := spec.SecuritySchemes[name]
		if !ok {
			t.Fatalf("scheme %q referenced but not declared in %v", name, spec.SecuritySchemes)
		}
		return s
	}
	return models.SecurityScheme{}
}

func TestAnalyze_HeaderAndCookieParameters(t *testing.T) {
	dir := writeProject(t, map[string]string{
		"go.mod": "module example.com/api\n\ngo 1.24\n\nrequire github.com/gin-gonic/gin v1.10.0\n",
		"main.go": `package main

import (
	"strconv"

	"github.com/gin-gonic/gin"
)

func main() {
	r := gin.New()
	r.GET("/items", ListItems)
}

func ListItems(c *gin.Context) {
	_ = c.GetHeader("X-Request-ID")
	_ = c.GetHeader("Authorization") // documented by the security scheme, never as a parameter
	page, _ := strconv.Atoi(c.Request.Header.Get("X-Page"))
	_ = page
	_, _ = c.Cookie("theme")
	c.JSON(200, gin.H{"ok": true})
}
`,
	})
	ep := findEndpoint(t, analyze(t, dir, ""), "GET", "/items")
	if _, ok := paramOf(ep, "header", "X-Request-ID"); !ok {
		t.Errorf("missing header parameter X-Request-ID in %+v", ep.Parameters)
	}
	if p, ok := paramOf(ep, "header", "X-Page"); !ok || p.Schema.Type != "integer" {
		t.Errorf("X-Page = %+v, want an integer header parameter (parsed with strconv.Atoi)", p)
	}
	if _, ok := paramOf(ep, "header", "Authorization"); ok {
		t.Error("Authorization must not be a header parameter (OpenAPI ignores it; security schemes describe it)")
	}
	if _, ok := paramOf(ep, "cookie", "theme"); !ok {
		t.Errorf("missing cookie parameter theme in %+v", ep.Parameters)
	}
}

func TestAnalyze_FormAndMultipartBodies(t *testing.T) {
	dir := writeProject(t, map[string]string{
		"go.mod": "module example.com/api\n\ngo 1.24\n",
		"main.go": `package main

import (
	"encoding/xml"
	"mime/multipart"
	"net/http"
)

type Upload struct {
	Title string                ` + "`form:\"title\" binding:\"required\"`" + `
	File  *multipart.FileHeader ` + "`form:\"file\"`" + `
}

type Note struct {
	Text string ` + "`xml:\"text\"`" + `
}

func main() {
	http.HandleFunc("POST /avatar", Avatar)
	http.HandleFunc("POST /login", Login)
	http.HandleFunc("POST /notes", CreateNote)
	http.HandleFunc("GET /search", Search)
}

func Avatar(w http.ResponseWriter, r *http.Request) {
	f, _, err := r.FormFile("avatar")
	if err != nil {
		http.Error(w, "missing file", http.StatusBadRequest)
		return
	}
	defer f.Close()
	_ = r.FormValue("caption")
	w.WriteHeader(http.StatusNoContent)
}

func Login(w http.ResponseWriter, r *http.Request) {
	_ = r.PostFormValue("username")
	_ = r.PostFormValue("password")
	w.WriteHeader(http.StatusNoContent)
}

func CreateNote(w http.ResponseWriter, r *http.Request) {
	var n Note
	if err := xml.NewDecoder(r.Body).Decode(&n); err != nil {
		return
	}
	w.Header().Set("Content-Type", "application/xml")
	xml.NewEncoder(w).Encode(n)
}

func Search(w http.ResponseWriter, r *http.Request) {
	_ = r.FormValue("q") // on a GET this is the query string
	w.WriteHeader(http.StatusOK)
}
`,
	})
	spec := analyze(t, dir, "")

	avatar := findEndpoint(t, spec, "POST", "/avatar")
	mp, ok := avatar.RequestBody.Content["multipart/form-data"]
	if !ok {
		t.Fatalf("avatar body = %+v, want multipart/form-data", avatar.RequestBody)
	}
	if f := mp.Schema.Properties["avatar"]; f.Format != "binary" {
		t.Errorf("avatar field = %+v, want a binary file", f)
	}
	if _, ok := mp.Schema.Properties["caption"]; !ok {
		t.Errorf("caption field missing from %+v", mp.Schema.Properties)
	}
	if c, ok := avatar.Responses[400].Content["text/plain"]; !ok || c.Schema.Type != "string" {
		t.Errorf("http.Error response = %+v, want text/plain string", avatar.Responses[400])
	}

	login := findEndpoint(t, spec, "POST", "/login")
	form, ok := login.RequestBody.Content["application/x-www-form-urlencoded"]
	if !ok || len(form.Schema.Properties) != 2 {
		t.Errorf("login body = %+v, want urlencoded username+password", login.RequestBody)
	}

	note := findEndpoint(t, spec, "POST", "/notes")
	if _, ok := note.RequestBody.Content["application/xml"]; !ok {
		t.Errorf("notes body = %+v, want application/xml", note.RequestBody)
	}
	if _, ok := note.Responses[200].Content["application/xml"]; !ok {
		t.Errorf("notes response = %+v, want application/xml", note.Responses[200])
	}

	search := findEndpoint(t, spec, "GET", "/search")
	if search.RequestBody != nil {
		t.Errorf("GET got a request body: %+v", search.RequestBody)
	}
	if _, ok := paramOf(search, "query", "q"); !ok {
		t.Errorf("FormValue on GET should be a query parameter, got %+v", search.Parameters)
	}
}

func TestAnalyze_BoundMultipartStruct(t *testing.T) {
	dir := writeProject(t, map[string]string{
		"go.mod": "module example.com/api\n\ngo 1.24\n\nrequire github.com/gin-gonic/gin v1.10.0\n",
		"main.go": `package main

import (
	"mime/multipart"

	"github.com/gin-gonic/gin"
)

type Upload struct {
	Title string                ` + "`form:\"title\" binding:\"required\"`" + `
	File  *multipart.FileHeader ` + "`form:\"file\" binding:\"required\"`" + `
}

func main() {
	r := gin.New()
	r.POST("/uploads", CreateUpload)
}

func CreateUpload(c *gin.Context) {
	var u Upload
	if err := c.ShouldBind(&u); err != nil {
		c.String(400, err.Error())
		return
	}
	c.File("/tmp/receipt.pdf")
}
`,
	})
	ep := findEndpoint(t, analyze(t, dir, ""), "POST", "/uploads")
	mp, ok := ep.RequestBody.Content["multipart/form-data"]
	if !ok {
		t.Fatalf("body = %+v, want multipart/form-data (struct has a *multipart.FileHeader)", ep.RequestBody)
	}
	if mp.Schema.Properties["file"].Format != "binary" || mp.Schema.Properties["title"].Type != "string" {
		t.Errorf("properties = %+v, want form-tag names with file as binary", mp.Schema.Properties)
	}
	if len(mp.Schema.Required) != 2 {
		t.Errorf("required = %v, want title and file", mp.Schema.Required)
	}
	if _, ok := ep.Responses[200].Content["application/octet-stream"]; !ok {
		t.Errorf("c.File response = %+v, want application/octet-stream", ep.Responses[200])
	}
	if _, ok := ep.Responses[400].Content["text/plain"]; !ok {
		t.Errorf("c.String response = %+v, want text/plain", ep.Responses[400])
	}
}

func TestAnalyze_ResponseHeadersAreScopedToTheirBlock(t *testing.T) {
	dir := writeProject(t, map[string]string{
		"go.mod": "module example.com/api\n\ngo 1.24\n",
		"main.go": `package main

import (
	"encoding/json"
	"net/http"
	"strconv"
)

type Item struct {
	ID int ` + "`json:\"id\"`" + `
}

func main() {
	http.HandleFunc("POST /items", CreateItem)
}

func CreateItem(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Request-ID", "abc")
	if r.ContentLength == 0 {
		http.Error(w, "empty", http.StatusBadRequest)
		return
	}
	it := Item{ID: 1}
	w.Header().Set("Location", "/items/1")
	w.Header().Set("X-Total-Count", strconv.Itoa(1))
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	json.NewEncoder(w).Encode(it)
}
`,
	})
	ep := findEndpoint(t, analyze(t, dir, ""), "POST", "/items")
	created := ep.Responses[201].Headers
	if _, ok := created["Location"]; !ok {
		t.Errorf("201 headers = %v, want Location", created)
	}
	if created["X-Total-Count"].Schema.Type != "integer" {
		t.Errorf("X-Total-Count = %+v, want integer (strconv.Itoa)", created["X-Total-Count"])
	}
	if _, ok := created["Content-Type"]; ok {
		t.Error("Content-Type must be expressed as the media type, not a header")
	}
	bad := ep.Responses[400].Headers
	if _, ok := bad["X-Request-Id"]; !ok {
		t.Errorf("400 headers = %v, want X-Request-Id (set before the error)", bad)
	}
	if _, ok := bad["Location"]; ok {
		t.Error("Location is set after the 400 is written and must not be on it")
	}
}

func TestAnalyze_AuthSchemesClassifiedFromMiddlewareCode(t *testing.T) {
	dir := writeProject(t, map[string]string{
		"go.mod": "module example.com/api\n\ngo 1.24\n\nrequire github.com/gin-gonic/gin v1.10.0\n",
		"main.go": `package main

import (
	"strings"

	"github.com/gin-gonic/gin"
)

func main() {
	r := gin.New()
	r.GET("/public", Public)
	r.GET("/admin", BasicAuthRequired(), Public)
	r.GET("/partner", APIKeyAuth(), Public)
	r.GET("/me", SessionAuth(), Public)
	r.GET("/token", JWTAuth(), Public)
	r.GET("/token2", RequireAuth(), Public)
	r.GET("/realworld", TokenAuth(), Public)
}

// TokenAuth expects "Authorization: Token <jwt>" (the RealWorld convention), not Bearer.
func TokenAuth() gin.HandlerFunc {
	return func(c *gin.Context) {
		h := c.GetHeader("Authorization")
		if len(h) > 6 && strings.ToUpper(h[0:6]) == "TOKEN " {
			return
		}
		c.AbortWithStatus(401)
	}
}

func Public(c *gin.Context) { c.JSON(200, gin.H{"ok": true}) }

func BasicAuthRequired() gin.HandlerFunc {
	return func(c *gin.Context) {
		if _, _, ok := c.Request.BasicAuth(); !ok {
			c.AbortWithStatus(401)
		}
	}
}

func APIKeyAuth() gin.HandlerFunc {
	return func(c *gin.Context) {
		if c.GetHeader("X-API-Key") == "" {
			c.AbortWithStatus(401)
		}
	}
}

func SessionAuth() gin.HandlerFunc {
	return func(c *gin.Context) {
		if _, err := c.Cookie("session_id"); err != nil {
			c.AbortWithStatus(401)
		}
	}
}

func JWTAuth() gin.HandlerFunc {
	return func(c *gin.Context) {
		h := c.GetHeader("Authorization")
		_ = strings.TrimPrefix(h, "Bearer ")
	}
}

func RequireAuth() gin.HandlerFunc {
	return func(c *gin.Context) {
		_ = c.GetHeader("Authorization")
		if role := c.GetString("role"); role == "admin" { // a role check is not an auth scheme
			return
		}
	}
}
`,
	})
	spec := analyze(t, dir, "")
	if ep := findEndpoint(t, spec, "GET", "/public"); len(ep.Security) != 0 {
		t.Errorf("/public security = %v, want none", ep.Security)
	}
	tests := []struct {
		path string
		want models.SecurityScheme
	}{
		{"/admin", models.SecurityScheme{Type: "http", Scheme: "basic"}},
		{"/partner", models.SecurityScheme{Type: "apiKey", In: "header", Name: "X-API-Key"}},
		{"/me", models.SecurityScheme{Type: "apiKey", In: "cookie", Name: "session_id"}},
		{"/token", models.SecurityScheme{Type: "http", Scheme: "bearer", BearerFormat: "JWT"}},
		{"/token2", models.SecurityScheme{Type: "http", Scheme: "bearer"}},
		{"/realworld", models.SecurityScheme{Type: "apiKey", In: "header", Name: "Authorization", ValuePrefix: "TOKEN"}},
	}
	for _, tt := range tests {
		got := schemeOf(t, spec, findEndpoint(t, spec, "GET", tt.path))
		got.Description = ""
		if tt.want.BearerFormat == "" {
			got.BearerFormat = "" // bearer middlewares share one scheme; the JWT hint comes from /token
		}
		if got != tt.want {
			t.Errorf("%s scheme = %+v, want %+v", tt.path, got, tt.want)
		}
	}
	if p, ok := paramOf(findEndpoint(t, spec, "GET", "/partner"), "header", "X-API-Key"); ok {
		t.Errorf("X-API-Key documented twice (scheme and parameter): %+v", p)
	}
}

func TestAnalyze_AlternativeCredentialsAreORedRequirements(t *testing.T) {
	dir := writeProject(t, map[string]string{
		"go.mod": "module example.com/api\n\ngo 1.24\n\nrequire github.com/gin-gonic/gin v1.10.0\n",
		"main.go": `package main

import (
	"strings"

	"github.com/gin-gonic/gin"
)

func main() {
	r := gin.New()
	r.GET("/feed", AuthMiddleware(), Feed)
}

func Feed(c *gin.Context) { c.JSON(200, gin.H{"ok": true}) }

func extractToken(c *gin.Context) string {
	if h := c.GetHeader("Authorization"); strings.HasPrefix(h, "Bearer ") {
		return h[7:]
	}
	_ = c.GetHeader("X-Request-ID") // logged, not a credential
	return c.Query("access_token")
}

func AuthMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		if extractToken(c) == "" {
			c.AbortWithStatus(401)
		}
	}
}
`,
	})
	spec := analyze(t, dir, "")
	ep := findEndpoint(t, spec, "GET", "/feed")
	if len(ep.Security) != 2 {
		t.Fatalf("security = %v, want two alternative requirements (bearer OR access_token)", ep.Security)
	}
	var kinds []string
	for _, req := range ep.Security {
		for name := range req {
			s := spec.SecuritySchemes[name]
			kinds = append(kinds, s.Type+":"+s.Scheme+s.In+":"+s.Name)
		}
	}
	if kinds[0] != "http:bearer:" || kinds[1] != "apiKey:query:access_token" {
		t.Errorf("requirements = %v, want bearer first, then the access_token query alternative", kinds)
	}
}

func TestAnalyze_ParameterTypedByConversionInCallee(t *testing.T) {
	dir := writeProject(t, map[string]string{
		"go.mod": "module example.com/api\n\ngo 1.24\n\nrequire github.com/gin-gonic/gin v1.10.0\n",
		"main.go": `package main

import (
	"strconv"

	"github.com/gin-gonic/gin"
)

func main() {
	r := gin.New()
	r.GET("/articles", List)
}

func List(c *gin.Context) {
	limit := c.Query("limit")
	items := find(c.Query("tag"), limit)
	c.JSON(200, items)
}

func find(tag, limit string) []string {
	n, err := strconv.Atoi(limit)
	if err != nil {
		n = 20
	}
	return make([]string, 0, n)
}
`,
	})
	ep := findEndpoint(t, analyze(t, dir, ""), "GET", "/articles")
	if p, _ := paramOf(ep, "query", "limit"); p.Schema.Type != "integer" {
		t.Errorf("limit = %+v, want integer (converted with strconv.Atoi inside find)", p.Schema)
	}
	if p, _ := paramOf(ep, "query", "tag"); p.Schema.Type != "string" {
		t.Errorf("tag = %+v, want string (never converted)", p.Schema)
	}
}
