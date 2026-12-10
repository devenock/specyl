package overlay

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func testDoc(t *testing.T) any {
	t.Helper()
	var v any
	src := `{
	  "openapi": "3.0.3",
	  "info": {"title": "T", "version": "1"},
	  "paths": {
	    "/books": {
	      "get":  {"operationId": "listBooks", "tags": ["books"], "responses": {"200": {"description": "OK"}}},
	      "post": {"operationId": "createBook", "tags": ["books"], "x-internal": true,
	               "responses": {"200": {"description": "Response shape could not be inferred"}}}
	    },
	    "/admin/stats": {"get": {"operationId": "stats", "tags": ["admin"], "responses": {}}}
	  },
	  "tags": [{"name": "books"}, {"name": "admin"}]
	}`
	dec := json.NewDecoder(strings.NewReader(src))
	dec.UseNumber()
	if err := dec.Decode(&v); err != nil {
		t.Fatal(err)
	}
	return Normalize(v)
}

func apply(t *testing.T, doc any, overlay string) (any, []Unmatched) {
	t.Helper()
	ov, err := Parse([]byte(overlay))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	ov.Path = "test.yaml"
	out, unmatched, err := Apply(doc, []*Document{ov})
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	return out, unmatched
}

func get(t *testing.T, doc any, path string) any {
	t.Helper()
	steps, err := parsePath(path)
	if err != nil {
		t.Fatal(err)
	}
	nodes := []node{{value: doc}}
	for _, s := range steps {
		nodes = s.apply(nodes)
	}
	if len(nodes) != 1 {
		t.Fatalf("%s selected %d nodes, want 1", path, len(nodes))
	}
	return nodes[0].value
}

func TestApply_UpdateMergesIntoOperation(t *testing.T) {
	doc, unmatched := apply(t, testDoc(t), `
overlay: 1.0.0
info: {title: fixes, version: 1.0.0}
actions:
  - target: $.paths['/books'].post.responses
    update:
      "201":
        description: Created
        content:
          application/json:
            schema: {$ref: '#/components/schemas/Book'}
  - target: $.paths['/books'].post.responses['200']
    remove: true
`)
	if len(unmatched) != 0 {
		t.Fatalf("unmatched = %v", unmatched)
	}
	responses := get(t, doc, "$.paths['/books'].post.responses").(map[string]any)
	if _, ok := responses["200"]; ok {
		t.Error("200 placeholder was not removed")
	}
	if got := get(t, doc, `$.paths["/books"].post.responses["201"].content["application/json"].schema["$ref"]`); got != "#/components/schemas/Book" {
		t.Errorf("201 schema ref = %v", got)
	}
	// untouched siblings survive the merge
	if get(t, doc, "$.paths['/books'].post.operationId") != "createBook" {
		t.Error("merge dropped operationId")
	}
}

func TestApply_FilterAndWildcard(t *testing.T) {
	doc, _ := apply(t, testDoc(t), `
overlay: 1.0.0
info: {title: t, version: "1"}
actions:
  - target: $.paths.*[?(@.operationId == 'stats')]
    update: {summary: Usage statistics}
  - target: $.paths.*[?(@['x-internal'] == true)]
    remove: true
  - target: $.tags[?(@.name == 'admin')]
    remove: true
`)
	if get(t, doc, "$.paths['/admin/stats'].get.summary") != "Usage statistics" {
		t.Error("filter by operationId did not update stats")
	}
	if _, ok := get(t, doc, "$.paths['/books']").(map[string]any)["post"]; ok {
		t.Error("x-internal operation was not removed")
	}
	tags := get(t, doc, "$.tags").([]any)
	if len(tags) != 1 || tags[0].(map[string]any)["name"] != "books" {
		t.Errorf("tags = %v, want only books", tags)
	}
}

func TestApply_RecursiveDescentAndArrayAppend(t *testing.T) {
	doc, _ := apply(t, testDoc(t), `
overlay: 1.0.0
info: {title: t, version: "1"}
actions:
  - target: $..tags
    update: public
  - target: $.info.title
    update: Bookstore API
`)
	if got := get(t, doc, "$.paths['/books'].get.tags"); !reflect.DeepEqual(got, []any{"books", "public"}) {
		t.Errorf("tags = %v, want books + appended public", got)
	}
	if get(t, doc, "$.info.title") != "Bookstore API" {
		t.Error("scalar target was not replaced")
	}
}

func TestApply_ReportsUnmatchedTargets(t *testing.T) {
	_, unmatched := apply(t, testDoc(t), `
overlay: 1.0.0
info: {title: t, version: "1"}
actions:
  - target: $.paths['/renamed'].get
    update: {summary: x}
`)
	if len(unmatched) != 1 || unmatched[0].Index != 1 || !strings.Contains(unmatched[0].String(), "matched nothing") {
		t.Fatalf("unmatched = %v", unmatched)
	}
}

func TestParse_RejectsInvalidOverlays(t *testing.T) {
	cases := map[string]string{
		"no version":          "info: {title: t}\nactions: [{target: $, update: {}}]",
		"no actions":          "overlay: 1.0.0\nactions: []",
		"no update or remove": "overlay: 1.0.0\nactions: [{target: $.info}]",
		"bad path":            "overlay: 1.0.0\nactions: [{target: info, update: {}}]",
		"bad selector":        "overlay: 1.0.0\nactions: [{target: '$.paths[1:2]', update: {}}]",
	}
	for name, src := range cases {
		if _, err := Parse([]byte(src)); err == nil {
			t.Errorf("%s: Parse accepted %q", name, src)
		}
	}
}

func TestApply_TypeMismatchIsAnError(t *testing.T) {
	ov, err := Parse([]byte("overlay: 1.0.0\nactions: [{target: $.info, update: [1]}]"))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := Apply(testDoc(t), []*Document{ov}); err == nil {
		t.Error("updating an object with an array should fail")
	}
}
