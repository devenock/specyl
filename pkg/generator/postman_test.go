package generator

import (
	"reflect"
	"testing"
	"time"

	"github.com/devenock/specyl/pkg/config"
	"github.com/devenock/specyl/pkg/models"
)

func TestGenerateExampleFromSchema_SelfReferentialSchema(t *testing.T) {
	g := &PostmanGenerator{config: &config.Config{}}
	components := map[string]models.Schema{
		"Category": {
			Type: "object",
			Properties: map[string]models.Schema{
				"name": {Type: "string"},
				"children": {
					Type:  "array",
					Items: &models.Schema{Ref: "#/components/schemas/Category"},
				},
			},
		},
	}
	ref := models.Schema{Ref: "#/components/schemas/Category"}

	result := runWithTimeout(t, func() interface{} {
		return g.generateExampleFromSchema(ref, components)
	})

	obj, ok := result.(map[string]interface{})
	if !ok {
		t.Fatalf("expected map result, got %T", result)
	}
	if obj["name"] != "string" {
		t.Errorf("obj[name] = %v, want the string placeholder", obj["name"])
	}
	if _, ok := obj["children"]; !ok {
		t.Errorf("expected \"children\" field to still be present, got %v", obj)
	}
}

func TestGenerateExampleFromSchema_MutualCycle(t *testing.T) {
	g := &PostmanGenerator{config: &config.Config{}}
	components := map[string]models.Schema{
		"A": {Type: "object", Properties: map[string]models.Schema{
			"b": {Ref: "#/components/schemas/B"},
		}},
		"B": {Type: "object", Properties: map[string]models.Schema{
			"a": {Ref: "#/components/schemas/A"},
		}},
	}
	ref := models.Schema{Ref: "#/components/schemas/A"}

	result := runWithTimeout(t, func() interface{} {
		return g.generateExampleFromSchema(ref, components)
	})
	if _, ok := result.(map[string]interface{}); !ok {
		t.Fatalf("expected map result, got %T", result)
	}
}

func runWithTimeout(t *testing.T, fn func() interface{}) interface{} {
	t.Helper()
	done := make(chan interface{}, 1)
	go func() { done <- fn() }()
	select {
	case result := <-done:
		return result
	case <-time.After(5 * time.Second):
		t.Fatal("did not terminate on a cyclic schema (missing recursion guard)")
		return nil
	}
}

func TestConvertToPostman_DeterministicFolderOrder(t *testing.T) {
	g := &PostmanGenerator{config: &config.Config{}}
	spec := &models.APISpec{
		Endpoints: []models.Endpoint{
			{Method: "GET", Path: "/zebras", Tags: []string{"zebras"}, Responses: map[int]models.Response{}},
			{Method: "GET", Path: "/apples", Tags: []string{"apples"}, Responses: map[int]models.Response{}},
			{Method: "GET", Path: "/mangoes", Tags: []string{"mangoes"}, Responses: map[int]models.Response{}},
		},
	}

	var first []string
	for i := 0; i < 20; i++ {
		collection := g.convertToPostman(spec)
		var names []string
		for _, item := range collection.Item {
			names = append(names, item.Name)
		}
		if i == 0 {
			first = names
			continue
		}
		if !reflect.DeepEqual(names, first) {
			t.Fatalf("run %d: folder order = %v, want the stable order from run 0: %v", i, names, first)
		}
	}
	want := []string{"apples", "mangoes", "zebras"}
	if !reflect.DeepEqual(first, want) {
		t.Errorf("folder order = %v, want alphabetical %v", first, want)
	}
}

func TestRequestName(t *testing.T) {
	tests := []struct {
		method, path, want string
	}{
		{"GET", "/users", "get_users"},
		{"GET", "/users/:id", "get_user"},
		{"POST", "/products", "add_product"},
		{"DELETE", "/products/{id}", "delete_product"},
		{"PUT", "/categories/:id", "update_category"},
	}
	for _, tt := range tests {
		if got := requestName(tt.method, tt.path); got != tt.want {
			t.Errorf("requestName(%q, %q) = %q, want %q", tt.method, tt.path, got, tt.want)
		}
	}
}

func TestGenerateExampleFromSchema_BasicTypes(t *testing.T) {
	g := &PostmanGenerator{config: &config.Config{}}
	tests := []struct {
		name   string
		schema models.Schema
		want   interface{}
	}{
		{"string", models.Schema{Type: "string"}, "string"},
		{"integer", models.Schema{Type: "integer"}, 0},
		{"number", models.Schema{Type: "number"}, 0.0},
		{"boolean", models.Schema{Type: "boolean"}, false},
		{"explicit example wins", models.Schema{Type: "string", Example: "wins"}, "wins"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := g.generateExampleFromSchema(tt.schema, nil)
			if got != tt.want {
				t.Errorf("got %v (%T), want %v (%T)", got, got, tt.want, tt.want)
			}
		})
	}
}

func TestConvertToPostman_AuthBodyAndExamples(t *testing.T) {
	g := &PostmanGenerator{config: &config.Config{}}
	ok := map[int]models.Response{200: {Content: map[string]models.Content{
		"application/json": {Schema: models.Schema{Type: "object", Properties: map[string]models.Schema{"id": {Type: "integer"}}}},
	}}}
	spec := &models.APISpec{Endpoints: []models.Endpoint{
		{Method: "GET", Path: "/health", Summary: "Health", Responses: ok},
		{
			Method: "POST", Path: "/users/{id}/follow", Summary: "Follow user", Responses: ok,
			Parameters: []models.Parameter{{Name: "id", In: "path", Required: true, Schema: models.Schema{Type: "string"}}},
			Security:   []map[string][]string{{"BearerAuth": {}}},
		},
	}}

	c := g.convertToPostman(spec)
	if c.Auth == nil || c.Auth.Type != "bearer" {
		t.Fatalf("collection auth = %+v, want bearer when any endpoint is protected", c.Auth)
	}
	health, follow := c.Item[0], c.Item[1]
	if health.Name != "Health" {
		t.Errorf("name = %q, want the endpoint summary", health.Name)
	}
	if health.Request.Auth == nil || health.Request.Auth.Type != "noauth" {
		t.Errorf("public request auth = %+v, want noauth", health.Request.Auth)
	}
	if follow.Request.Auth != nil {
		t.Errorf("protected request auth = %+v, want inherited (nil)", follow.Request.Auth)
	}
	if follow.Request.Body != nil || len(follow.Request.Header) != 0 {
		t.Errorf("POST without a detected body got body=%+v headers=%+v, want neither", follow.Request.Body, follow.Request.Header)
	}
	if got := follow.Request.URL.Raw; got != "{{baseUrl}}/users/:id/follow" {
		t.Errorf("url = %q, want Postman :id path variable", got)
	}
	if len(follow.Response) != 1 || follow.Response[0].Code != 200 || follow.Response[0].Body == "" {
		t.Errorf("saved responses = %+v, want one 200 example with a body", follow.Response)
	}
}

func TestConvertToPostman_NoAuthWhenNothingProtected(t *testing.T) {
	g := &PostmanGenerator{config: &config.Config{}}
	c := g.convertToPostman(&models.APISpec{Endpoints: []models.Endpoint{{Method: "GET", Path: "/a"}}})
	if c.Auth != nil || c.Item[0].Request.Auth != nil {
		t.Errorf("auth set on a collection with no protected endpoints")
	}
	for _, v := range c.Variable {
		if v.Key == "bearerToken" {
			t.Errorf("bearerToken variable emitted with no protected endpoints")
		}
	}
}

func TestConvertToPostman_SchemesAndFormBodies(t *testing.T) {
	g := &PostmanGenerator{config: &config.Config{}}
	str := models.Schema{Type: "string"}
	spec := &models.APISpec{
		SecuritySchemes: map[string]models.SecurityScheme{
			"ApiKeyAuth": {Type: "apiKey", In: "header", Name: "X-API-Key"},
			"BasicAuth":  {Type: "http", Scheme: "basic"},
			"CookieAuth": {Type: "apiKey", In: "cookie", Name: "session_id"},
		},
		Endpoints: []models.Endpoint{
			{Method: "GET", Path: "/a", Security: []map[string][]string{{"ApiKeyAuth": {}}}},
			{Method: "GET", Path: "/b", Security: []map[string][]string{{"ApiKeyAuth": {}}}},
			{Method: "GET", Path: "/admin", Security: []map[string][]string{{"BasicAuth": {}}}},
			{Method: "GET", Path: "/me", Security: []map[string][]string{{"CookieAuth": {}}}},
			{Method: "POST", Path: "/upload", RequestBody: &models.RequestBody{Content: map[string]models.Content{
				"multipart/form-data": {Schema: models.Schema{Type: "object", Properties: map[string]models.Schema{
					"file": {Type: "string", Format: "binary"}, "title": str,
				}}},
			}}},
			{Method: "POST", Path: "/login", RequestBody: &models.RequestBody{Content: map[string]models.Content{
				"application/x-www-form-urlencoded": {Schema: models.Schema{Type: "object", Properties: map[string]models.Schema{"username": str}}},
			}}},
		},
	}
	c := g.convertToPostman(spec)
	if c.Auth == nil || c.Auth.Type != "apikey" {
		t.Fatalf("collection auth = %+v, want apikey (the most-used scheme)", c.Auth)
	}
	byPath := map[string]PostmanItem{}
	for _, it := range c.Item {
		byPath[it.Request.URL.Raw] = it
	}
	if a := byPath["{{baseUrl}}/a"].Request.Auth; a != nil {
		t.Errorf("/a auth = %+v, want inherited", a)
	}
	if a := byPath["{{baseUrl}}/admin"].Request.Auth; a == nil || a.Type != "basic" {
		t.Errorf("/admin auth = %+v, want basic", a)
	}
	me := byPath["{{baseUrl}}/me"].Request
	if len(me.Header) != 1 || me.Header[0].Key != "Cookie" || me.Header[0].Value != "session_id={{cookieAuth}}" {
		t.Errorf("/me headers = %+v, want a Cookie header carrying the session", me.Header)
	}
	up := byPath["{{baseUrl}}/upload"].Request
	if up.Body == nil || up.Body.Mode != "formdata" || len(up.Body.FormData) != 2 || up.Body.FormData[0].Type != "file" {
		t.Errorf("/upload body = %+v, want formdata with a file field", up.Body)
	}
	if a := up.Auth; a == nil || a.Type != "noauth" {
		t.Errorf("/upload auth = %+v, want noauth (public)", a)
	}
	login := byPath["{{baseUrl}}/login"].Request
	if login.Body == nil || login.Body.Mode != "urlencoded" || len(login.Header) != 0 {
		t.Errorf("/login body = %+v headers = %+v, want urlencoded and no manual Content-Type", login.Body, login.Header)
	}
}
