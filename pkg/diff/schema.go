package diff

import (
	"fmt"
	"sort"
	"strings"
)

// direction says which side of the wire a schema describes. The same change
// can be harmless in one direction and breaking in the other: a new required
// field breaks requests but not responses; a removed field breaks responses
// but not requests.
type direction int

const (
	request direction = iota
	response
)

const maxSchemaDepth = 24

// schema compares two schemas at loc. Unknown ({}) schemas on either side are
// skipped: Specyl writes {} when it couldn't infer a shape, and a change
// to or from "unknown" says nothing about compatibility.
func (c *comparer) schema(op, loc string, oldRaw, newRaw any, dir direction, depth int) {
	if depth > maxSchemaDepth {
		return
	}
	if depth == 0 {
		c.seen = make(map[string]bool)
	}
	// A recursive type (Category.children []Category) is compared once per
	// top-level schema, not again at every level of nesting.
	if or, ok := refOf(oldRaw); ok {
		if nr, ok := refOf(newRaw); ok {
			key := or + "|" + nr
			if c.seen[key] {
				return
			}
			c.seen[key] = true
		}
	}
	o, _ := resolve(c.old, oldRaw).(map[string]any)
	n, _ := resolve(c.new, newRaw).(map[string]any)
	if isUnknown(o) || isUnknown(n) {
		if isUnknown(o) && !isUnknown(n) && depth == 0 {
			c.add(Info, op, loc, "now documents its shape")
		}
		return
	}
	if fingerprint(c.old, oldRaw, 0) == fingerprint(c.new, newRaw, 0) {
		return
	}

	ot, nt := typeOf(o), typeOf(n)
	if ot != "" && nt != "" && ot != nt {
		if dir == request && ot == "integer" && nt == "number" {
			c.add(Info, op, loc, "now accepts any number, not only integers")
		} else {
			c.add(Breaking, op, loc, "type changed from %s to %s", ot, nt)
		}
		return
	}
	if of, nf := str(o["format"]), str(n["format"]); of != nf && of != "" {
		c.add(Warning, op, loc, "format changed from %s to %s", of, orNone(nf))
	}
	c.nullable(op, loc, o, n, dir)
	c.enum(op, loc, o, n, dir)
	if dir == request {
		c.constraints(op, loc, o, n)
	}
	c.properties(op, loc, o, n, dir, depth)
	if _, ok := o["items"]; ok {
		c.schema(op, loc+"[]", o["items"], n["items"], dir, depth+1)
	}
	if oa, ok := o["additionalProperties"].(map[string]any); ok {
		if na, ok := n["additionalProperties"].(map[string]any); ok {
			c.schema(op, loc+"{*}", oa, na, dir, depth+1)
		}
	}
}

func (c *comparer) nullable(op, loc string, o, n map[string]any, dir direction) {
	on, _ := o["nullable"].(bool)
	nn, _ := n["nullable"].(bool)
	switch {
	case dir == response && nn && !on:
		c.add(Warning, op, loc, "can now be null")
	case dir == request && on && !nn:
		c.add(Breaking, op, loc, "no longer accepts null")
	}
}

func (c *comparer) enum(op, loc string, o, n map[string]any, dir direction) {
	oe, oHas := o["enum"].([]any)
	ne, nHas := n["enum"].([]any)
	if !oHas && !nHas {
		return
	}
	if !nHas { // restriction lifted
		if dir == response {
			c.add(Warning, op, loc, "is no longer limited to %s", joinValues(oe))
		}
		return
	}
	if !oHas { // restriction added
		if dir == request {
			c.add(Breaking, op, loc, "now only accepts %s", joinValues(ne))
		}
		return
	}
	removed, added := setDiff(oe, ne), setDiff(ne, oe)
	if len(removed) > 0 {
		if dir == request {
			c.add(Breaking, op, loc, "no longer accepts %s", joinValues(removed))
		} else {
			c.add(Info, op, loc, "no longer returns %s", joinValues(removed))
		}
	}
	if len(added) > 0 {
		if dir == response {
			c.add(Warning, op, loc, "can now return %s, which clients with an exhaustive switch won't expect", joinValues(added))
		} else {
			c.add(Info, op, loc, "now also accepts %s", joinValues(added))
		}
	}
}

// constraints flags request validation that got stricter.
func (c *comparer) constraints(op, loc string, o, n map[string]any) {
	tighter := func(key string, lowerIsTighter bool) {
		ov, oOK := num(o[key])
		nv, nOK := num(n[key])
		switch {
		case nOK && !oOK:
			c.add(Breaking, op, loc, "new %s of %v", key, n[key])
		case nOK && oOK && ((lowerIsTighter && nv < ov) || (!lowerIsTighter && nv > ov)):
			c.add(Breaking, op, loc, "%s tightened from %v to %v", key, o[key], n[key])
		}
	}
	tighter("maxLength", true)
	tighter("maximum", true)
	tighter("maxItems", true)
	tighter("minLength", false)
	tighter("minimum", false)
	tighter("minItems", false)
}

func (c *comparer) properties(op, loc string, o, n map[string]any, dir direction, depth int) {
	oProps, _ := o["properties"].(map[string]any)
	nProps, _ := n["properties"].(map[string]any)
	oReq, nReq := stringSet(o["required"]), stringSet(n["required"])
	field := func(name string) string {
		if strings.HasSuffix(loc, ")") || !strings.Contains(loc, ":") {
			return loc + ": " + name
		}
		return loc + "." + name
	}
	for _, name := range sortedKeys(oProps) {
		if _, ok := nProps[name]; !ok {
			if dir == response {
				c.add(Breaking, op, field(name), "field removed")
			} else {
				c.add(Warning, op, field(name), "field removed; clients that send it may be rejected")
			}
		}
	}
	for _, name := range sortedKeys(nProps) {
		_, existed := oProps[name]
		switch {
		case !existed && dir == request && nReq[name]:
			c.add(Breaking, op, field(name), "new required field")
		case !existed:
			c.add(Info, op, field(name), "new field")
		case dir == request && nReq[name] && !oReq[name]:
			c.add(Breaking, op, field(name), "field is now required")
		case dir == response && oReq[name] && !nReq[name]:
			c.add(Warning, op, field(name), "field may now be missing")
		}
		if existed {
			c.schema(op, field(name), oProps[name], nProps[name], dir, depth+1)
		}
	}
}

// fingerprint is a canonical string of a schema with refs expanded (a ref
// already being expanded is written by name, so cycles stay finite). It is
// used to skip identical subtrees and to recognise renamed components.
func fingerprint(doc map[string]any, v any, _ int) string {
	return fingerprintSeen(doc, v, map[string]bool{}, 0)
}

func fingerprintSeen(doc map[string]any, v any, expanding map[string]bool, depth int) string {
	if depth > 4*maxSchemaDepth {
		return "…"
	}
	if m, ok := v.(map[string]any); ok {
		if ref, ok := m["$ref"].(string); ok {
			if expanding[ref] {
				return "ref:" + ref[strings.LastIndex(ref, "/")+1:]
			}
			expanding[ref] = true
			defer delete(expanding, ref)
			v = resolve(doc, v)
		}
	}
	switch t := v.(type) {
	case map[string]any:
		keys := sortedKeys(t)
		parts := make([]string, 0, len(keys))
		for _, k := range keys {
			if k == "description" || k == "example" || k == "summary" {
				continue
			}
			parts = append(parts, k+"="+fingerprintSeen(doc, t[k], expanding, depth+1))
		}
		return "{" + strings.Join(parts, ",") + "}"
	case []any:
		parts := make([]string, len(t))
		for i, e := range t {
			parts[i] = fingerprintSeen(doc, e, expanding, depth+1)
		}
		return "[" + strings.Join(parts, ",") + "]"
	}
	return fmt.Sprint(v)
}

func isUnknown(s map[string]any) bool {
	if s == nil {
		return true
	}
	for k := range s {
		if k != "description" && k != "example" && k != "nullable" {
			return false
		}
	}
	return true
}

func typeOf(s map[string]any) string {
	if t := str(s["type"]); t != "" {
		return t
	}
	if _, ok := s["properties"]; ok {
		return "object"
	}
	if _, ok := s["items"]; ok {
		return "array"
	}
	return ""
}

func str(v any) string {
	s, _ := v.(string)
	return s
}

func num(v any) (float64, bool) {
	switch n := v.(type) {
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case float64:
		return n, true
	}
	return 0, false
}

func stringSet(v any) map[string]bool {
	out := make(map[string]bool)
	list, _ := v.([]any)
	for _, e := range list {
		if s, ok := e.(string); ok {
			out[s] = true
		}
	}
	return out
}

func setDiff(a, b []any) []any {
	in := make(map[string]bool, len(b))
	for _, e := range b {
		in[fmt.Sprint(e)] = true
	}
	var out []any
	for _, e := range a {
		if !in[fmt.Sprint(e)] {
			out = append(out, e)
		}
	}
	return out
}

func joinValues(vs []any) string {
	parts := make([]string, len(vs))
	for i, v := range vs {
		parts[i] = fmt.Sprint(v)
	}
	sort.Strings(parts)
	return strings.Join(parts, ", ")
}

func refOf(v any) (string, bool) {
	m, ok := v.(map[string]any)
	if !ok {
		return "", false
	}
	ref, ok := m["$ref"].(string)
	return ref, ok
}
