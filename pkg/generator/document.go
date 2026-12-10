package generator

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/devenock/specyl/pkg/config"
	"github.com/devenock/specyl/pkg/models"
	"github.com/devenock/specyl/pkg/oas"
	"github.com/devenock/specyl/pkg/overlay"
)

// Document returns the OpenAPI document for spec with cfg.Overlays applied,
// along with any overlay actions that matched nothing. Both output formats
// are rendered from it, so an overlay fix shows up in Swagger and Postman alike.
func Document(spec *models.APISpec, cfg *config.Config) (map[string]interface{}, []overlay.Unmatched, error) {
	doc := NewSwaggerGenerator(cfg).convertToOpenAPI(spec)
	is31 := cfg.OpenAPIVersion == "3.1"
	if len(cfg.Overlays) == 0 && !is31 {
		return doc, nil, nil
	}
	overlays := make([]*overlay.Document, 0, len(cfg.Overlays))
	for _, p := range cfg.Overlays {
		ov, err := overlay.Load(p)
		if err != nil {
			return nil, nil, err
		}
		overlays = append(overlays, ov)
	}
	tree, err := ToTree(doc)
	if err != nil {
		return nil, nil, err
	}
	if is31 {
		oas.UpgradeTo31(tree.(map[string]any)) // before overlays, so they target the document as published
	}
	out, unmatched, err := overlay.Apply(tree, overlays)
	if err != nil {
		return nil, nil, err
	}
	result, ok := out.(map[string]interface{})
	if !ok {
		return nil, nil, fmt.Errorf("overlays turned the document into %T; it must stay an object", out)
	}
	if err := checkOperationIDs(result); err != nil {
		return nil, nil, err
	}
	return result, unmatched, nil
}

// checkOperationIDs rejects documents where an overlay gave two operations
// the same operationId, which OpenAPI forbids and client generators choke on.
func checkOperationIDs(doc map[string]interface{}) error {
	paths, _ := doc["paths"].(map[string]interface{})
	owner := make(map[string]string)
	names := make([]string, 0, len(paths))
	for p := range paths {
		names = append(names, p)
	}
	sort.Strings(names)
	for _, p := range names {
		item, _ := paths[p].(map[string]interface{})
		for _, m := range []string{"get", "put", "post", "delete", "options", "head", "patch", "trace"} {
			op, _ := item[m].(map[string]interface{})
			id, _ := op["operationId"].(string)
			if id == "" {
				continue
			}
			where := strings.ToUpper(m) + " " + p
			if prev, dup := owner[id]; dup {
				return fmt.Errorf("operationId %q is used by both %s and %s; operationIds must be unique", id, prev, where)
			}
			owner[id] = where
		}
	}
	return nil
}

// ToTree converts a document into the generic tree overlays and diffs work
// on (see overlay.Normalize).
func ToTree(doc map[string]interface{}) (any, error) {
	data, err := json.Marshal(doc)
	if err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	return overlay.Normalize(v), nil
}

// SpecFromDocument rebuilds the analyzer's model from an (overlaid) OpenAPI
// document, so the Postman collection reflects the same corrections. Handler
// locations are carried over from orig by method and path. Constructs the
// model has no field for (oneOf, links, ...) are dropped here; the OpenAPI
// output keeps them.
func SpecFromDocument(doc map[string]interface{}, orig *models.APISpec, basePath string) (*models.APISpec, error) {
	data, err := json.Marshal(doc)
	if err != nil {
		return nil, err
	}
	if v, _ := doc["openapi"].(string); strings.HasPrefix(v, "3.1") {
		tree, err := ToTree(doc)
		if err != nil {
			return nil, err
		}
		oas.DowngradeTo30(tree.(map[string]any))
		if data, err = json.Marshal(tree); err != nil {
			return nil, err
		}
	}
	var d struct {
		Info struct {
			Title       string `json:"title"`
			Version     string `json:"version"`
			Description string `json:"description"`
		} `json:"info"`
		Servers    []models.Server                       `json:"servers"`
		Paths      map[string]map[string]json.RawMessage `json:"paths"`
		Components struct {
			Schemas         map[string]json.RawMessage       `json:"schemas"`
			SecuritySchemes map[string]models.SecurityScheme `json:"securitySchemes"`
		} `json:"components"`
	}
	if err := json.Unmarshal(data, &d); err != nil {
		return nil, fmt.Errorf("read overlaid document: %w", err)
	}

	out := &models.APISpec{
		Title:           d.Info.Title,
		Version:         d.Info.Version,
		Description:     d.Info.Description,
		BasePath:        orig.BasePath,
		Servers:         d.Servers,
		Models:          make(map[string]models.Schema, len(d.Components.Schemas)),
		SecuritySchemes: d.Components.SecuritySchemes,
		TypePackageName: orig.TypePackageName,
	}
	// ValuePrefix ("Token" in "Authorization: Token <key>") isn't an OpenAPI
	// field, so it comes from the original scheme if the overlay left it as is.
	for name, sch := range out.SecuritySchemes {
		if o, ok := orig.SecuritySchemes[name]; ok && o.ValuePrefix != "" && o.Type == sch.Type && o.In == sch.In && strings.EqualFold(o.Name, sch.Name) {
			sch.ValuePrefix = o.ValuePrefix
			out.SecuritySchemes[name] = sch
		}
	}
	for name, raw := range d.Components.Schemas {
		s, err := schemaFromJSON(raw)
		if err != nil {
			return nil, fmt.Errorf("components.schemas.%s: %w", name, err)
		}
		out.Models[name] = s
	}

	origByKey := make(map[string]models.Endpoint, len(orig.Endpoints))
	origIndex := make(map[string]int, len(orig.Endpoints))
	for i, ep := range orig.Endpoints {
		origByKey[ep.Method+" "+ep.Path] = ep
		origIndex[ep.Method+" "+ep.Path] = i
	}
	paths := make([]string, 0, len(d.Paths))
	for p := range d.Paths {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	for _, p := range paths {
		methods := make([]string, 0, len(d.Paths[p]))
		for m := range d.Paths[p] {
			if isHTTPMethod(m) {
				methods = append(methods, m)
			}
		}
		sort.Strings(methods)
		for _, m := range methods {
			ep, err := endpointFromJSON(d.Paths[p][m])
			if err != nil {
				return nil, fmt.Errorf("paths.%s.%s: %w", p, m, err)
			}
			ep.Method = strings.ToUpper(m)
			ep.Path = p
			if basePath != "" && strings.HasPrefix(p, basePath) {
				ep.Path = strings.TrimPrefix(p, basePath)
				if ep.Path == "" {
					ep.Path = "/"
				}
			}
			if o, ok := origByKey[ep.Method+" "+ep.Path]; ok {
				ep.SourceFile, ep.HandlerName, ep.HandlerPackage, ep.RequestTypeName = o.SourceFile, o.HandlerName, o.HandlerPackage, o.RequestTypeName
			}
			out.Endpoints = append(out.Endpoints, ep)
		}
	}
	// Keep the analyzer's (registration) order; operations an overlay added
	// follow in path order.
	rank := func(ep models.Endpoint) int {
		if i, ok := origIndex[ep.Method+" "+ep.Path]; ok {
			return i
		}
		return len(origIndex)
	}
	sort.SliceStable(out.Endpoints, func(i, j int) bool { return rank(out.Endpoints[i]) < rank(out.Endpoints[j]) })
	return out, nil
}

func isHTTPMethod(m string) bool {
	switch m {
	case "get", "put", "post", "delete", "options", "head", "patch", "trace":
		return true
	}
	return false
}

func endpointFromJSON(raw json.RawMessage) (models.Endpoint, error) {
	var op struct {
		OperationID string            `json:"operationId"`
		Summary     string            `json:"summary"`
		Description string            `json:"description"`
		Tags        []string          `json:"tags"`
		Parameters  []json.RawMessage `json:"parameters"`
		RequestBody *struct {
			Description string                     `json:"description"`
			Required    bool                       `json:"required"`
			Content     map[string]json.RawMessage `json:"content"`
		} `json:"requestBody"`
		Responses map[string]struct {
			Description string                     `json:"description"`
			Content     map[string]json.RawMessage `json:"content"`
			Headers     map[string]struct {
				Description string          `json:"description"`
				Schema      json.RawMessage `json:"schema"`
			} `json:"headers"`
		} `json:"responses"`
		Security []map[string][]string `json:"security"`
	}
	if err := json.Unmarshal(raw, &op); err != nil {
		return models.Endpoint{}, err
	}
	ep := models.Endpoint{
		OperationID: op.OperationID,
		Summary:     op.Summary,
		Description: op.Description,
		Tags:        op.Tags,
		Security:    op.Security,
		Responses:   make(map[int]models.Response, len(op.Responses)),
	}
	for _, rawParam := range op.Parameters {
		var p struct {
			Name        string          `json:"name"`
			In          string          `json:"in"`
			Description string          `json:"description"`
			Required    bool            `json:"required"`
			Schema      json.RawMessage `json:"schema"`
			Example     interface{}     `json:"example"`
		}
		if err := json.Unmarshal(rawParam, &p); err != nil {
			return ep, err
		}
		s, err := schemaFromJSON(p.Schema)
		if err != nil {
			return ep, err
		}
		ep.Parameters = append(ep.Parameters, models.Parameter{Name: p.Name, In: p.In, Description: p.Description, Required: p.Required, Schema: s, Example: p.Example})
	}
	if rb := op.RequestBody; rb != nil {
		content, err := contentFromJSON(rb.Content)
		if err != nil {
			return ep, err
		}
		ep.RequestBody = &models.RequestBody{Description: rb.Description, Required: rb.Required, Content: content}
	}
	for code, r := range op.Responses {
		status, err := strconv.Atoi(code)
		if err != nil {
			continue // "default" and ranges like "4XX" have no single status to show in Postman
		}
		content, err := contentFromJSON(r.Content)
		if err != nil {
			return ep, err
		}
		resp := models.Response{Description: r.Description, Content: content}
		for name, h := range r.Headers {
			s, err := schemaFromJSON(h.Schema)
			if err != nil {
				return ep, err
			}
			if resp.Headers == nil {
				resp.Headers = make(map[string]models.Header)
			}
			resp.Headers[name] = models.Header{Description: h.Description, Schema: s}
		}
		ep.Responses[status] = resp
	}
	return ep, nil
}

func contentFromJSON(raw map[string]json.RawMessage) (map[string]models.Content, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	out := make(map[string]models.Content, len(raw))
	for media, r := range raw {
		var c struct {
			Schema  json.RawMessage `json:"schema"`
			Example interface{}     `json:"example"`
		}
		if err := json.Unmarshal(r, &c); err != nil {
			return nil, err
		}
		s, err := schemaFromJSON(c.Schema)
		if err != nil {
			return nil, err
		}
		out[media] = models.Content{Schema: s, Example: c.Example}
	}
	return out, nil
}

// schemaFromJSON decodes a schema, turning an object additionalProperties
// back into a models.Schema the way the analyzer produces it.
func schemaFromJSON(raw json.RawMessage) (models.Schema, error) {
	var s models.Schema
	if len(raw) == 0 {
		return s, nil
	}
	if err := json.Unmarshal(raw, &s); err != nil {
		return s, err
	}
	var extra struct {
		Properties           map[string]json.RawMessage `json:"properties"`
		Items                json.RawMessage            `json:"items"`
		AdditionalProperties json.RawMessage            `json:"additionalProperties"`
	}
	if err := json.Unmarshal(raw, &extra); err != nil {
		return s, err
	}
	for name, p := range extra.Properties {
		ps, err := schemaFromJSON(p)
		if err != nil {
			return s, err
		}
		s.Properties[name] = ps
	}
	if len(extra.Items) > 0 {
		is, err := schemaFromJSON(extra.Items)
		if err != nil {
			return s, err
		}
		s.Items = &is
	}
	if ap := bytes.TrimSpace(extra.AdditionalProperties); len(ap) > 0 && ap[0] == '{' {
		as, err := schemaFromJSON(ap)
		if err != nil {
			return s, err
		}
		s.AdditionalProperties = as
	}
	return s, nil
}
