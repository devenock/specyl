package diff

import (
	"bytes"
	"strings"
	"testing"

	"github.com/devenock/specyl/pkg/overlay"
	"gopkg.in/yaml.v3"
)

const baseSpec = `
openapi: 3.0.3
info: {title: T, version: "1"}
paths:
  /books:
    get:
      operationId: listBooks
      parameters:
        - {name: limit, in: query, schema: {type: integer}}
      responses:
        "200":
          description: OK
          content:
            application/json:
              schema: {type: array, items: {$ref: '#/components/schemas/Book'}}
    post:
      operationId: createBook
      security: [{BearerAuth: []}]
      requestBody:
        required: true
        content:
          application/json:
            schema: {$ref: '#/components/schemas/CreateBook'}
      responses:
        "201":
          description: Created
          headers: {Location: {schema: {type: string}}}
          content:
            application/json:
              schema: {$ref: '#/components/schemas/Book'}
        "400": {description: Bad Request}
  /books/{id}:
    get:
      operationId: getBook
      parameters:
        - {name: id, in: path, required: true, schema: {type: string}}
      responses:
        "200":
          description: OK
          content:
            application/json:
              schema: {$ref: '#/components/schemas/Book'}
    delete:
      operationId: deleteBook
      parameters:
        - {name: id, in: path, required: true, schema: {type: string}}
      responses:
        "204": {description: No Content}
components:
  schemas:
    Book:
      type: object
      required: [id, title]
      properties:
        id: {type: integer}
        title: {type: string}
        genre: {type: string, enum: [fiction, poetry]}
        author: {$ref: '#/components/schemas/Author'}
        related: {type: array, items: {$ref: '#/components/schemas/Book'}}
    Author:
      type: object
      properties:
        name: {type: string}
    CreateBook:
      type: object
      required: [title]
      properties:
        title: {type: string, maxLength: 200}
        genre: {type: string, enum: [fiction, poetry]}
  securitySchemes:
    BearerAuth: {type: http, scheme: bearer}
`

func load(t *testing.T, src string) map[string]any {
	t.Helper()
	var v any
	if err := yaml.Unmarshal([]byte(src), &v); err != nil {
		t.Fatal(err)
	}
	return overlay.Normalize(v).(map[string]any)
}

// edit applies an overlay to the base spec, which keeps each test's change readable.
func edit(t *testing.T, actions string) map[string]any {
	t.Helper()
	ov, err := overlay.Parse([]byte("overlay: 1.0.0\ninfo: {title: t, version: '1'}\nactions:\n" + actions))
	if err != nil {
		t.Fatal(err)
	}
	out, unmatched, err := overlay.Apply(load(t, baseSpec), []*overlay.Document{ov})
	if err != nil || len(unmatched) > 0 {
		t.Fatalf("apply: %v %v", err, unmatched)
	}
	return out.(map[string]any)
}

func expect(t *testing.T, changes []Change, sev Severity, op, fragment string) {
	t.Helper()
	for _, ch := range changes {
		if ch.Severity == sev && ch.Operation == op && strings.Contains(ch.Location+" "+ch.Message, fragment) {
			return
		}
	}
	var buf bytes.Buffer
	_ = WriteText(&buf, changes)
	t.Errorf("no %s change on %q containing %q; got:\n%s", sev, op, fragment, buf.String())
}

func TestCompare_IdenticalDocumentsHaveNoChanges(t *testing.T) {
	if ch := Compare(load(t, baseSpec), load(t, baseSpec)); len(ch) != 0 {
		t.Errorf("changes = %v", ch)
	}
}

func TestCompare_Endpoints(t *testing.T) {
	newDoc := edit(t, `
  - target: $.paths['/books/{id}'].delete
    remove: true
  - target: $.paths
    update:
      /authors:
        get: {operationId: listAuthors, responses: {"200": {description: OK}}}
  - target: $.paths['/books'].get
    update: {operationId: listAllBooks}
`)
	ch := Compare(load(t, baseSpec), newDoc)
	expect(t, ch, Breaking, "DELETE /books/{id}", "endpoint removed")
	expect(t, ch, Info, "GET /authors", "endpoint added")
	expect(t, ch, Warning, "GET /books", "operationId changed from listBooks to listAllBooks")
	if ch[0].Severity != Breaking {
		t.Error("changes are not sorted most severe first")
	}
}

func TestCompare_RenamedPathParameterIsTheSameEndpoint(t *testing.T) {
	src := strings.ReplaceAll(baseSpec, "/books/{id}", "/books/{bookId}")
	src = strings.ReplaceAll(src, "{name: id, in: path", "{name: bookId, in: path")
	ch := Compare(load(t, baseSpec), load(t, src))
	for _, c := range ch {
		if c.Severity != Info {
			t.Errorf("renaming a path parameter produced %s: %s %s", c.Severity, c.Operation, c.Message)
		}
	}
	expect(t, ch, Info, "GET /books/{bookId}", "path parameters renamed")
}

func TestCompare_RequestSide(t *testing.T) {
	newDoc := edit(t, `
  - target: $.paths['/books'].get.parameters
    update: {name: cursor, in: query, required: true, schema: {type: string}}
  - target: $.components.schemas.CreateBook
    update:
      required: [title, isbn]
      properties:
        isbn: {type: string}
        title: {type: string, maxLength: 100}
        genre: {type: string, enum: [fiction]}
  - target: $.paths['/books'].get.parameters[0].schema
    update: {type: number}
`)
	ch := Compare(load(t, baseSpec), newDoc)
	expect(t, ch, Breaking, "GET /books", "query parameter cursor new required parameter")
	expect(t, ch, Info, "GET /books", "now accepts any number")
	expect(t, ch, Breaking, "POST /books", "isbn new required field")
	expect(t, ch, Breaking, "POST /books", "maxLength tightened from 200 to 100")
	expect(t, ch, Breaking, "POST /books", "no longer accepts poetry")
}

func TestCompare_ResponseSideFollowsNestedRefs(t *testing.T) {
	newDoc := edit(t, `
  - target: $.components.schemas.Book
    update:
      required: [id]
      properties:
        genre: {type: string, enum: [fiction, poetry, drama]}
  - target: $.components.schemas.Book.properties.title
    remove: true
  - target: $.components.schemas.Author.properties.name
    update: {type: integer}
  - target: $.paths['/books'].post.responses['201'].headers.Location
    remove: true
`)
	ch := Compare(load(t, baseSpec), newDoc)
	expect(t, ch, Breaking, "GET /books/{id}", "title field removed")
	expect(t, ch, Warning, "GET /books/{id}", "can now return drama")
	expect(t, ch, Breaking, "GET /books/{id}", "author.name type changed from string to integer")
	expect(t, ch, Warning, "POST /books", "no longer sets the Location header")
	// Book is recursive (related []Book): one report per operation, not one per nesting level.
	n := 0
	for _, c := range ch {
		if c.Operation == "GET /books/{id}" && strings.Contains(c.Location, "title") {
			n++
		}
	}
	if n != 1 {
		t.Errorf("title removal reported %d times on GET /books/{id}, want 1", n)
	}
}

func TestCompare_StatusesSecurityAndComponents(t *testing.T) {
	newDoc := edit(t, `
  - target: $.paths['/books'].post.responses['201']
    remove: true
  - target: $.paths['/books'].post.responses
    update: {"200": {description: OK}}
  - target: $.paths['/books'].get
    update: {security: [{BearerAuth: []}]}
  - target: $.components.schemas
    update:
      Writer: {type: object, properties: {name: {type: string}}}
  - target: $.components.schemas.Author
    remove: true
  - target: $.components.schemas.Book.properties.author
    update: {$ref: '#/components/schemas/Writer'}
`)
	ch := Compare(load(t, baseSpec), newDoc)
	expect(t, ch, Breaking, "POST /books", "no longer returns 201")
	expect(t, ch, Warning, "POST /books", "now returns 200")
	expect(t, ch, Breaking, "GET /books", "now requires authentication")
	expect(t, ch, Warning, "", "schema Author was renamed to Writer")
}

func TestCompare_UnknownSchemasAreNotGuessed(t *testing.T) {
	old := edit(t, `
  - target: $.paths['/books/{id}'].get.responses['200'].content['application/json']
    update: {schema: {}}
`)
	// unknown -> typed is progress, not a break
	ch := Compare(old, load(t, baseSpec))
	for _, c := range ch {
		if c.Severity != Info {
			t.Errorf("unknown -> typed produced %s: %s", c.Severity, c.Message)
		}
	}
}

func TestWriteMarkdown_EscapesNamesFromTheSpec(t *testing.T) {
	ch := []Change{{Severity: Breaking, Operation: "GET /x", Location: "response 200: <img src=x>", Message: "field `a` removed [link](http://evil)"}}
	var buf bytes.Buffer
	if err := WriteMarkdown(&buf, ch); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	if strings.Contains(out, "<img") || !strings.Contains(out, `\[link\]`) || !strings.Contains(out, "\\`a\\`") {
		t.Errorf("markdown not escaped:\n%s", out)
	}
	if !strings.Contains(out, "**1 breaking**") {
		t.Errorf("missing summary:\n%s", out)
	}
}

func TestCompare_OAuth2ScopesAndFlows(t *testing.T) {
	const doc = `
openapi: 3.0.3
info: {title: T, version: "1"}
paths:
  /orders:
    post:
      security: [{OAuth2: [%s]}]
      responses: {"201": {description: Created}}
components:
  securitySchemes:
    OAuth2:
      type: oauth2
      flows:
%s
`
	build := func(required, token, scopes, extraFlow string) map[string]any {
		f := "        authorizationCode:\n          authorizationUrl: https://id.example.com/authorize\n          tokenUrl: " + token + "\n          scopes: {" + scopes + "}\n" + extraFlow
		return load(t, strings.Replace(strings.Replace(doc, "%s", required, 1), "%s", f, 1))
	}
	oldDoc := build("orders:read", "https://id.example.com/token", "orders:read: Read, orders:write: Write", "        clientCredentials:\n          tokenUrl: https://id.example.com/token\n          scopes: {}\n")
	newDoc := build("orders:read, orders:write", "https://auth.example.com/token", "orders:write: Write", "")
	ch := Compare(oldDoc, newDoc)
	expect(t, ch, Breaking, "POST /orders", `now requires scope "orders:write" (OAuth2)`)
	expect(t, ch, Breaking, "", "OAuth2 flow clientCredentials was removed")
	expect(t, ch, Breaking, "", `no longer offers scope "orders:read"`)
	expect(t, ch, Warning, "", "tokenUrl changed")
	if back := Compare(newDoc, oldDoc); len(back) == 0 {
		t.Error("reverse comparison found nothing")
	} else {
		expect(t, back, Info, "POST /orders", `no longer requires scope "orders:write"`)
		expect(t, back, Info, "", "OAuth2 flow clientCredentials was added")
	}
}
