package oas

import (
	"reflect"
	"testing"
)

func doc30() map[string]any {
	return map[string]any{
		"openapi": "3.0.3",
		"paths": map[string]any{"/x": map[string]any{"get": map[string]any{
			"parameters": []any{map[string]any{"name": "n", "in": "query", "schema": map[string]any{"type": "integer", "minimum": int64(1), "exclusiveMinimum": true}}},
			"responses": map[string]any{"200": map[string]any{"content": map[string]any{"application/json": map[string]any{
				"schema": map[string]any{"type": "object", "properties": map[string]any{
					"name":  map[string]any{"type": "string", "nullable": true},
					"items": map[string]any{"type": "array", "items": map[string]any{"type": "number", "maximum": 9.5, "exclusiveMaximum": false}},
				}},
			}}}},
		}}},
		"components": map[string]any{"schemas": map[string]any{"S": map[string]any{"type": "string", "nullable": true}}},
	}
}

func TestUpgradeAndDowngrade(t *testing.T) {
	d := doc30()
	UpgradeTo31(d)
	if d["openapi"] != "3.1.0" {
		t.Errorf("version = %v", d["openapi"])
	}
	s := d["components"].(map[string]any)["schemas"].(map[string]any)["S"].(map[string]any)
	if !reflect.DeepEqual(s["type"], []any{"string", "null"}) || s["nullable"] != nil {
		t.Errorf("component nullable = %v", s)
	}
	op := d["paths"].(map[string]any)["/x"].(map[string]any)["get"].(map[string]any)
	p := op["parameters"].([]any)[0].(map[string]any)["schema"].(map[string]any)
	if p["exclusiveMinimum"] != int64(1) || p["minimum"] != nil {
		t.Errorf("exclusive minimum = %v", p)
	}
	item := op["responses"].(map[string]any)["200"].(map[string]any)["content"].(map[string]any)["application/json"].(map[string]any)["schema"].(map[string]any)["properties"].(map[string]any)["items"].(map[string]any)["items"].(map[string]any)
	if _, ok := item["exclusiveMaximum"]; ok || item["maximum"] != 9.5 {
		t.Errorf("non-exclusive maximum = %v", item)
	}

	DowngradeTo30(d)
	d["openapi"] = "3.0.3"
	want := doc30()
	// a false exclusiveMaximum is dropped on the way up; that's the same schema
	delete(want["paths"].(map[string]any)["/x"].(map[string]any)["get"].(map[string]any)["responses"].(map[string]any)["200"].(map[string]any)["content"].(map[string]any)["application/json"].(map[string]any)["schema"].(map[string]any)["properties"].(map[string]any)["items"].(map[string]any)["items"].(map[string]any), "exclusiveMaximum")
	if !reflect.DeepEqual(d, want) {
		t.Errorf("round trip changed the document:\n got %v\nwant %v", d, want)
	}
}
