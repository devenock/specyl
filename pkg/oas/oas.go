// Package oas converts OpenAPI documents (as generic trees) between 3.0 and 3.1.
package oas

// OpenAPI 3.1 uses JSON Schema 2020-12. The analyzer's model is 3.0-shaped,
// so a 3.1 document is produced by rewriting the 3.0 one; the differences
// that matter for what Specyl writes are:
//
//	nullable: true                       -> type: [T, "null"]
//	minimum: 5, exclusiveMinimum: true   -> exclusiveMinimum: 5
//	maximum: 9, exclusiveMaximum: true   -> exclusiveMaximum: 9

// UpgradeTo31 rewrites a 3.0 document tree into 3.1 in place.
func UpgradeTo31(doc map[string]any) {
	doc["openapi"] = "3.1.0"
	walkSchemas(doc, func(s map[string]any) {
		if n, _ := s["nullable"].(bool); n {
			delete(s, "nullable")
			if t, ok := s["type"].(string); ok {
				s["type"] = []any{t, "null"}
			}
		}
		for _, pair := range [][2]string{{"minimum", "exclusiveMinimum"}, {"maximum", "exclusiveMaximum"}} {
			if ex, _ := s[pair[1]].(bool); ex {
				s[pair[1]] = s[pair[0]]
				delete(s, pair[0])
			} else if _, isBool := s[pair[1]].(bool); isBool {
				delete(s, pair[1])
			}
		}
	})
}

// DowngradeTo30 rewrites the 3.1 forms above back into 3.0 in place, for
// readers that only understand 3.0 (the Postman conversion, the diff).
func DowngradeTo30(doc map[string]any) {
	walkSchemas(doc, func(s map[string]any) {
		if types, ok := s["type"].([]any); ok {
			var kept []any
			nullable := false
			for _, t := range types {
				if t == "null" {
					nullable = true
				} else {
					kept = append(kept, t)
				}
			}
			if len(kept) == 1 {
				s["type"] = kept[0]
			} else {
				delete(s, "type")
			}
			if nullable {
				s["nullable"] = true
			}
		}
		for _, pair := range [][2]string{{"minimum", "exclusiveMinimum"}, {"maximum", "exclusiveMaximum"}} {
			if v, ok := s[pair[1]]; ok {
				if _, isBool := v.(bool); !isBool {
					s[pair[0]] = v
					s[pair[1]] = true
				}
			}
		}
	})
}

// walkSchemas calls fn on every schema object in the document: component
// schemas, parameter, media-type and header schemas, and everything nested
// in them.
func walkSchemas(doc map[string]any, fn func(map[string]any)) {
	var schema func(v any)
	schema = func(v any) {
		s, ok := v.(map[string]any)
		if !ok {
			return
		}
		fn(s)
		if props, ok := s["properties"].(map[string]any); ok {
			for _, p := range props {
				schema(p)
			}
		}
		schema(s["items"])
		schema(s["additionalProperties"])
		for _, k := range []string{"allOf", "anyOf", "oneOf"} {
			if list, ok := s[k].([]any); ok {
				for _, e := range list {
					schema(e)
				}
			}
		}
	}
	var walk func(v any)
	walk = func(v any) {
		switch t := v.(type) {
		case map[string]any:
			for k, e := range t {
				if k == "schema" {
					schema(e)
					continue
				}
				walk(e)
			}
		case []any:
			for _, e := range t {
				walk(e)
			}
		}
	}
	walk(doc["paths"])
	if comps, ok := doc["components"].(map[string]any); ok {
		if schemas, ok := comps["schemas"].(map[string]any); ok {
			for _, s := range schemas {
				schema(s)
			}
		}
		for k, v := range comps {
			if k != "schemas" {
				walk(v)
			}
		}
	}
}
