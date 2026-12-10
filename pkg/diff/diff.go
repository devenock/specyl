// Package diff compares two OpenAPI 3 documents and classifies every change
// by what it does to existing clients.
package diff

import (
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/devenock/specyl/pkg/oas"
)

// Severity says how a change affects existing clients.
type Severity int

const (
	// Info changes are additive or loosen the contract.
	Info Severity = iota
	// Warning changes keep the wire format working but can break generated
	// SDKs or strict clients: a renamed operationId or schema, a new enum
	// value in a response, a removed response header.
	Warning
	// Breaking changes make requests that used to work fail, or responses
	// that used to parse not parse.
	Breaking
)

func (s Severity) String() string {
	switch s {
	case Breaking:
		return "breaking"
	case Warning:
		return "warning"
	}
	return "info"
}

// ParseSeverity reads "breaking", "warning" or "info".
func ParseSeverity(s string) (Severity, error) {
	switch strings.ToLower(s) {
	case "breaking":
		return Breaking, nil
	case "warning":
		return Warning, nil
	case "info":
		return Info, nil
	}
	return 0, fmt.Errorf("unknown severity %q (use breaking, warning or info)", s)
}

// Change is one difference between the documents.
type Change struct {
	Severity  Severity `json:"-"`
	Level     string   `json:"severity"`
	Operation string   `json:"operation,omitempty"` // "GET /books/{id}"; empty for document-level changes
	Location  string   `json:"location,omitempty"`  // where in the operation: "request body: author.name"
	Message   string   `json:"message"`
}

// Compare returns the changes from old to new, most severe first.
func Compare(old, new map[string]any) []Change {
	// 3.0 and 3.1 spell nullability and exclusive bounds differently; compare
	// both in the 3.0 form so a version bump alone isn't reported as changes.
	old, new = as30(old), as30(new)
	c := &comparer{old: old, new: new}
	c.operations()
	c.components()
	sort.SliceStable(c.changes, func(i, j int) bool {
		a, b := c.changes[i], c.changes[j]
		if a.Severity != b.Severity {
			return a.Severity > b.Severity
		}
		if a.Operation != b.Operation {
			return a.Operation < b.Operation
		}
		return a.Location < b.Location
	})
	for i := range c.changes {
		c.changes[i].Level = c.changes[i].Severity.String()
	}
	return c.changes
}

func as30(doc map[string]any) map[string]any {
	if v, _ := doc["openapi"].(string); !strings.HasPrefix(v, "3.1") {
		return doc
	}
	cp, _ := deepCopy(doc).(map[string]any)
	oas.DowngradeTo30(cp)
	return cp
}

func deepCopy(v any) any {
	switch t := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, e := range t {
			out[k] = deepCopy(e)
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, e := range t {
			out[i] = deepCopy(e)
		}
		return out
	}
	return v
}

type comparer struct {
	old, new map[string]any
	changes  []Change
	seen     map[string]bool // ref pairs already compared under the current top-level schema
}

func (c *comparer) add(sev Severity, op, loc, format string, args ...any) {
	c.changes = append(c.changes, Change{Severity: sev, Operation: op, Location: loc, Message: fmt.Sprintf(format, args...)})
}

var pathParam = regexp.MustCompile(`\{[^}]*\}`)

type opRef struct {
	path, method string
	op           map[string]any
	item         map[string]any
}

var methods = []string{"get", "put", "post", "delete", "options", "head", "patch", "trace"}

// operationsOf indexes operations by method and path template, ignoring path
// parameter names so /books/{id} and /books/{bookId} are the same endpoint.
func operationsOf(doc map[string]any) map[string]opRef {
	out := make(map[string]opRef)
	paths, _ := doc["paths"].(map[string]any)
	for p, raw := range paths {
		item, _ := resolve(doc, raw).(map[string]any)
		for _, m := range methods {
			if op, ok := item[m].(map[string]any); ok {
				out[strings.ToUpper(m)+" "+pathParam.ReplaceAllString(p, "{}")] = opRef{path: p, method: strings.ToUpper(m), op: op, item: item}
			}
		}
	}
	return out
}

func (c *comparer) operations() {
	oldOps, newOps := operationsOf(c.old), operationsOf(c.new)
	for _, key := range sortedKeys(oldOps) {
		o := oldOps[key]
		n, ok := newOps[key]
		if !ok {
			c.add(Breaking, o.method+" "+o.path, "", "endpoint removed")
			continue
		}
		c.operation(o, n)
	}
	for _, key := range sortedKeys(newOps) {
		if _, ok := oldOps[key]; !ok {
			n := newOps[key]
			c.add(Info, n.method+" "+n.path, "", "endpoint added")
		}
	}
}

func (c *comparer) operation(o, n opRef) {
	name := n.method + " " + n.path
	if o.path != n.path {
		c.add(Info, name, "path", "path parameters renamed (was %s)", o.path)
	}
	oldID, _ := o.op["operationId"].(string)
	newID, _ := n.op["operationId"].(string)
	if oldID != "" && oldID != newID {
		c.add(Warning, name, "operationId", "operationId changed from %s to %s, which renames the method in generated clients", oldID, orNone(newID))
	}
	if dep, _ := n.op["deprecated"].(bool); dep {
		if was, _ := o.op["deprecated"].(bool); !was {
			c.add(Warning, name, "", "endpoint deprecated")
		}
	}
	c.security(name, o, n)
	c.parameters(name, o, n)
	c.requestBody(name, o.op["requestBody"], n.op["requestBody"])
	c.responses(name, o.op, n.op)
}

func (c *comparer) security(name string, o, n opRef) {
	oldReq := requirementSet(c.old, o.op)
	newReq := requirementSet(c.new, n.op)
	switch {
	case len(oldReq) == 0 && len(newReq) > 0:
		c.add(Breaking, name, "security", "now requires authentication (%s)", strings.Join(sortedKeys(newReq), " or "))
	case len(oldReq) > 0 && len(newReq) == 0:
		c.add(Info, name, "security", "no longer requires authentication")
	default:
		for _, req := range sortedKeys(oldReq) {
			if !newReq[req] {
				c.add(Breaking, name, "security", "no longer accepts %s; accepted now: %s", req, strings.Join(sortedKeys(newReq), " or "))
			}
		}
		for _, req := range sortedKeys(newReq) {
			if !oldReq[req] {
				c.add(Info, name, "security", "also accepts %s", req)
			}
		}
	}
	oldScopes, newScopes := requiredScopes(c.old, o.op), requiredScopes(c.new, n.op)
	for _, scheme := range sortedKeys(newScopes) {
		before, ok := oldScopes[scheme]
		if !ok {
			continue
		}
		for _, sc := range sortedKeys(newScopes[scheme]) {
			if !before[sc] {
				c.add(Breaking, name, "security", "now requires scope %q (%s)", sc, scheme)
			}
		}
		for _, sc := range sortedKeys(before) {
			if !newScopes[scheme][sc] {
				c.add(Info, name, "security", "no longer requires scope %q (%s)", sc, scheme)
			}
		}
	}
}

// requiredScopes maps each scheme an operation references to the scopes it
// requires.
func requiredScopes(doc, op map[string]any) map[string]map[string]bool {
	raw, ok := op["security"]
	if !ok {
		raw = doc["security"]
	}
	list, _ := raw.([]any)
	out := make(map[string]map[string]bool)
	for _, r := range list {
		req, _ := r.(map[string]any)
		for scheme, v := range req {
			if out[scheme] == nil {
				out[scheme] = make(map[string]bool)
			}
			scopes, _ := v.([]any)
			for _, sc := range scopes {
				out[scheme][fmt.Sprint(sc)] = true
			}
		}
	}
	return out
}

// requirementSet lists an operation's security alternatives, each written as
// its scheme names joined with " + ". An empty requirement means "optional".
func requirementSet(doc, op map[string]any) map[string]bool {
	raw, ok := op["security"]
	if !ok {
		raw = doc["security"]
	}
	list, _ := raw.([]any)
	out := make(map[string]bool)
	for _, r := range list {
		req, _ := r.(map[string]any)
		if len(req) == 0 {
			return map[string]bool{} // {} alternative: anonymous access allowed
		}
		out[strings.Join(sortedKeys(req), " + ")] = true
	}
	return out
}

type param struct {
	name, in string
	required bool
	schema   any
}

// paramsOf indexes an operation's parameters. Path parameters are keyed by
// their position in the template, so renaming {id} to {bookId} matches up;
// header names are case-insensitive.
func paramsOf(doc map[string]any, path string, item, op map[string]any) map[string]param {
	positions := make(map[string]int)
	for i, m := range pathParam.FindAllString(path, -1) {
		positions[strings.Trim(m, "{}")] = i
	}
	out := make(map[string]param)
	for _, src := range []map[string]any{item, op} { // operation-level parameters override path-level ones
		list, _ := src["parameters"].([]any)
		for _, raw := range list {
			p, _ := resolve(doc, raw).(map[string]any)
			name, _ := p["name"].(string)
			in, _ := p["in"].(string)
			req, _ := p["required"].(bool)
			key := in + ":" + name
			switch in {
			case "path":
				key = fmt.Sprintf("path:%d", positions[name])
				req = true
			case "header":
				key = in + ":" + strings.ToLower(name)
			}
			out[key] = param{name: name, in: in, required: req, schema: p["schema"]}
		}
	}
	return out
}

func (c *comparer) parameters(name string, o, n opRef) {
	oldPs := paramsOf(c.old, o.path, o.item, o.op)
	newPs := paramsOf(c.new, n.path, n.item, n.op)
	for _, k := range sortedKeys(newPs) {
		np := newPs[k]
		loc := fmt.Sprintf("%s parameter %s", np.in, np.name)
		op, ok := oldPs[k]
		if !ok {
			if np.required {
				c.add(Breaking, name, loc, "new required parameter")
			} else {
				c.add(Info, name, loc, "new optional parameter")
			}
			continue
		}
		if np.required && !op.required {
			c.add(Breaking, name, loc, "parameter is now required")
		} else if !np.required && op.required {
			c.add(Info, name, loc, "parameter is now optional")
		}
		c.schema(name, loc, op.schema, np.schema, request, 0)
	}
	for _, k := range sortedKeys(oldPs) {
		if _, ok := newPs[k]; !ok {
			op := oldPs[k]
			c.add(Info, name, fmt.Sprintf("%s parameter %s", op.in, op.name), "parameter removed; clients that send it are unaffected unless the server rejects unknown parameters")
		}
	}
}

func (c *comparer) requestBody(name string, oldRaw, newRaw any) {
	oldRB, _ := resolve(c.old, oldRaw).(map[string]any)
	newRB, _ := resolve(c.new, newRaw).(map[string]any)
	oldReq, _ := oldRB["required"].(bool)
	newReq, _ := newRB["required"].(bool)
	switch {
	case oldRB == nil && newRB == nil:
		return
	case oldRB == nil:
		if newReq {
			c.add(Breaking, name, "request body", "now requires a request body")
		} else {
			c.add(Info, name, "request body", "now accepts an optional request body")
		}
		return
	case newRB == nil:
		c.add(Warning, name, "request body", "request body removed; clients that still send one may be rejected")
		return
	}
	if newReq && !oldReq {
		c.add(Breaking, name, "request body", "request body is now required")
	}
	oldContent, _ := oldRB["content"].(map[string]any)
	newContent, _ := newRB["content"].(map[string]any)
	for _, media := range sortedKeys(oldContent) {
		nc, ok := newContent[media]
		if !ok {
			c.add(Breaking, name, "request body", "no longer accepts %s", media)
			continue
		}
		c.schema(name, "request body ("+media+")", schemaOf(oldContent[media]), schemaOf(nc), request, 0)
	}
	for _, media := range sortedKeys(newContent) {
		if _, ok := oldContent[media]; !ok {
			c.add(Info, name, "request body", "also accepts %s", media)
		}
	}
}

func (c *comparer) responses(name string, oldOp, newOp map[string]any) {
	oldRs, _ := oldOp["responses"].(map[string]any)
	newRs, _ := newOp["responses"].(map[string]any)
	for _, code := range sortedKeys(oldRs) {
		nr, ok := newRs[code]
		if !ok {
			if strings.HasPrefix(code, "2") {
				c.add(Breaking, name, "responses", "no longer returns %s", code)
			} else {
				c.add(Info, name, "responses", "no longer documents %s", code)
			}
			continue
		}
		c.response(name, code, resolve(c.old, oldRs[code]), resolve(c.new, nr))
	}
	for _, code := range sortedKeys(newRs) {
		if _, ok := oldRs[code]; ok {
			continue
		}
		sev := Info
		if strings.HasPrefix(code, "2") || strings.HasPrefix(code, "3") {
			sev = Warning // a new success status clients may not handle
		}
		c.add(sev, name, "responses", "now returns %s", code)
	}
}

func (c *comparer) response(name, code string, oldRaw, newRaw any) {
	or, _ := oldRaw.(map[string]any)
	nr, _ := newRaw.(map[string]any)
	loc := "response " + code
	oldContent, _ := or["content"].(map[string]any)
	newContent, _ := nr["content"].(map[string]any)
	for _, media := range sortedKeys(oldContent) {
		nc, ok := newContent[media]
		if !ok {
			sev := Info
			if strings.HasPrefix(code, "2") {
				sev = Breaking
			}
			c.add(sev, name, loc, "no longer returns %s", media)
			continue
		}
		c.schema(name, loc+" ("+media+")", schemaOf(oldContent[media]), schemaOf(nc), response, 0)
	}
	for _, media := range sortedKeys(newContent) {
		if _, ok := oldContent[media]; !ok {
			c.add(Info, name, loc, "can also return %s", media)
		}
	}
	oldHeaders, _ := or["headers"].(map[string]any)
	newHeaders, _ := nr["headers"].(map[string]any)
	for _, h := range sortedKeys(oldHeaders) {
		if _, ok := newHeaders[h]; !ok {
			c.add(Warning, name, loc, "no longer sets the %s header", h)
		}
	}
}

// components reports removed or renamed schemas and changed security schemes.
func (c *comparer) components() {
	oldSchemas := componentMap(c.old, "schemas")
	newSchemas := componentMap(c.new, "schemas")
	for _, n := range sortedKeys(oldSchemas) {
		if _, ok := newSchemas[n]; ok {
			continue
		}
		if renamed := c.findRename(oldSchemas[n], newSchemas, oldSchemas); renamed != "" {
			c.add(Warning, "", "components.schemas", "schema %s was renamed to %s, which renames the type in generated clients (schema_names in .specyl.yaml can pin the old name)", n, renamed)
		} else {
			c.add(Warning, "", "components.schemas", "schema %s was removed, which removes the type from generated clients", n)
		}
	}
	oldSchemes := componentMap(c.old, "securitySchemes")
	newSchemes := componentMap(c.new, "securitySchemes")
	for _, n := range sortedKeys(oldSchemes) {
		ns, ok := newSchemes[n]
		if !ok {
			continue // reported per operation
		}
		if describeScheme(oldSchemes[n]) != describeScheme(ns) {
			c.add(Breaking, "", "components.securitySchemes", "security scheme %s changed from %s to %s", n, describeScheme(oldSchemes[n]), describeScheme(ns))
			continue
		}
		c.flows(n, oldSchemes[n], ns)
	}
}

// flows compares the OAuth2 flows and OpenID Connect URL of a scheme.
func (c *comparer) flows(name string, oldRaw, newRaw any) {
	o, _ := oldRaw.(map[string]any)
	n, _ := newRaw.(map[string]any)
	loc := "components.securitySchemes." + name
	if o["openIdConnectUrl"] != n["openIdConnectUrl"] {
		c.add(Warning, "", loc, "OpenID Connect URL changed from %v to %v", o["openIdConnectUrl"], n["openIdConnectUrl"])
	}
	of, _ := o["flows"].(map[string]any)
	nf, _ := n["flows"].(map[string]any)
	for _, flow := range sortedKeys(of) {
		newFlow, ok := nf[flow].(map[string]any)
		if !ok {
			c.add(Breaking, "", loc, "OAuth2 flow %s was removed", flow)
			continue
		}
		oldFlow, _ := of[flow].(map[string]any)
		for _, k := range []string{"authorizationUrl", "tokenUrl", "refreshUrl"} {
			if oldFlow[k] != newFlow[k] {
				c.add(Warning, "", loc, "OAuth2 flow %s: %s changed from %v to %v", flow, k, valueOrNone(oldFlow[k]), valueOrNone(newFlow[k]))
			}
		}
		oldScopes, _ := oldFlow["scopes"].(map[string]any)
		newScopes, _ := newFlow["scopes"].(map[string]any)
		for _, sc := range sortedKeys(oldScopes) {
			if _, ok := newScopes[sc]; !ok {
				c.add(Breaking, "", loc, "OAuth2 flow %s no longer offers scope %q", flow, sc)
			}
		}
	}
	for _, flow := range sortedKeys(nf) {
		if _, ok := of[flow]; !ok {
			c.add(Info, "", loc, "OAuth2 flow %s was added", flow)
		}
	}
}

func valueOrNone(v any) any {
	if v == nil {
		return "(none)"
	}
	return v
}

// findRename returns a new schema name with the same structure as old, that
// didn't exist before.
func (c *comparer) findRename(old any, newSchemas, oldSchemas map[string]any) string {
	want := fingerprint(c.old, old, 0)
	for _, n := range sortedKeys(newSchemas) {
		if _, existed := oldSchemas[n]; existed {
			continue
		}
		if fingerprint(c.new, newSchemas[n], 0) == want {
			return n
		}
	}
	return ""
}

func describeScheme(raw any) string {
	s, _ := raw.(map[string]any)
	parts := []string{fmt.Sprint(s["type"])}
	for _, k := range []string{"scheme", "in", "name"} {
		if v, ok := s[k]; ok {
			parts = append(parts, fmt.Sprint(v))
		}
	}
	return strings.Join(parts, " ")
}

func componentMap(doc map[string]any, kind string) map[string]any {
	comps, _ := doc["components"].(map[string]any)
	m, _ := comps[kind].(map[string]any)
	return m
}

func schemaOf(media any) any {
	m, _ := media.(map[string]any)
	return m["schema"]
}

// resolve follows a local $ref (#/a/b/c) to the node it points at.
func resolve(doc map[string]any, v any) any {
	for range 16 { // refs to refs, bounded
		m, ok := v.(map[string]any)
		if !ok {
			return v
		}
		ref, ok := m["$ref"].(string)
		if !ok || !strings.HasPrefix(ref, "#/") {
			return v
		}
		var cur any = doc
		for _, part := range strings.Split(ref[2:], "/") {
			part = strings.ReplaceAll(strings.ReplaceAll(part, "~1", "/"), "~0", "~")
			cm, ok := cur.(map[string]any)
			if !ok {
				return nil
			}
			cur = cm[part]
		}
		v = cur
	}
	return v
}

func orNone(s string) string {
	if s == "" {
		return "(none)"
	}
	return s
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
