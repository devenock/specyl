package generator

import (
	"bytes"
	"embed"
	"encoding/json"
	"fmt"
	"html"
	"io/fs"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/devenock/specyl/pkg/config"
	"github.com/devenock/specyl/pkg/models"
	"gopkg.in/yaml.v3"
)

//go:embed swaggerui_assets/swagger-ui.css swaggerui_assets/swagger-ui-bundle.js swaggerui_assets/oauth2-redirect.html swaggerui_assets/oauth2-redirect.js
var swaggerUIAssets embed.FS

const swaggerUIAssetsDir = "swaggerui_assets"

var swaggerUIAssetFiles = []string{
	"swagger-ui.css",
	"swagger-ui-bundle.js",
}

// oauthRedirectFiles complete an authorization code or implicit login in
// Swagger UI's "Authorize" dialog; written only when such a flow is declared.
var oauthRedirectFiles = []string{
	"oauth2-redirect.html",
	"oauth2-redirect.js",
}

// SwaggerGenerator writes OpenAPI 3.0 YAML and JSON plus a bundled Swagger UI.
type SwaggerGenerator struct {
	config *config.Config
}

// NewSwaggerGenerator returns a SwaggerGenerator for cfg.
func NewSwaggerGenerator(cfg *config.Config) *SwaggerGenerator {
	return &SwaggerGenerator{config: cfg}
}

// Render produces openapi.yaml, openapi.json and the self-contained Swagger UI.
func (g *SwaggerGenerator) Render(spec *models.APISpec) (map[string][]byte, error) {
	openAPI, _, err := Document(spec, g.config)
	if err != nil {
		return nil, err
	}
	yamlData, err := marshalYAML(openAPI)
	if err != nil {
		return nil, fmt.Errorf("failed to encode YAML: %w", err)
	}
	jsonData, err := marshalJSON(openAPI)
	if err != nil {
		return nil, fmt.Errorf("failed to encode JSON: %w", err)
	}
	page, err := g.swaggerUIPage(openAPI)
	if err != nil {
		return nil, err
	}
	files := map[string][]byte{
		"openapi.yaml": yamlData,
		"openapi.json": jsonData,
		"index.html":   page,
	}
	assets := swaggerUIAssetFiles
	if needsOAuthRedirect(jsonData) {
		assets = append(append([]string(nil), assets...), oauthRedirectFiles...)
	}
	for _, name := range assets {
		data, err := fs.ReadFile(swaggerUIAssets, swaggerUIAssetsDir+"/"+name)
		if err != nil {
			return nil, fmt.Errorf("read embedded %s: %w", name, err)
		}
		files[name] = data
	}
	return files, nil
}

// needsOAuthRedirect reports whether the final document has an OAuth2 flow
// that sends the browser back to a redirect page.
func needsOAuthRedirect(doc []byte) bool {
	var d struct {
		Components struct {
			SecuritySchemes map[string]struct {
				Flows map[string]json.RawMessage `json:"flows"`
			} `json:"securitySchemes"`
		} `json:"components"`
	}
	if json.Unmarshal(doc, &d) != nil {
		return false
	}
	for _, s := range d.Components.SecuritySchemes {
		if _, ok := s.Flows["authorizationCode"]; ok {
			return true
		}
		if _, ok := s.Flows["implicit"]; ok {
			return true
		}
	}
	return false
}

// Generate renders the spec and writes it to the output directory.
func (g *SwaggerGenerator) Generate(spec *models.APISpec) error {
	files, err := g.Render(spec)
	if err != nil {
		return err
	}
	if err := writeFiles(g.config.Output, files, g.config.Force); err != nil {
		return err
	}
	if !g.config.Quiet {
		fmt.Printf("   📄 OpenAPI YAML: %s\n", filepath.Join(g.config.Output, "openapi.yaml"))
		fmt.Printf("   📄 OpenAPI JSON: %s\n", filepath.Join(g.config.Output, "openapi.json"))
		fmt.Printf("   🌐 Swagger UI: %s\n", filepath.Join(g.config.Output, "index.html"))
	}
	return nil
}

// convertToOpenAPI builds the OpenAPI 3.0 document as plain maps.
func (g *SwaggerGenerator) convertToOpenAPI(spec *models.APISpec) map[string]interface{} {
	openAPI := map[string]interface{}{
		"openapi": "3.0.3",
		"info":    infoMap(spec),
		"servers": []map[string]interface{}{},
		"paths":   map[string]interface{}{},
	}

	for _, server := range spec.Servers {
		srv := map[string]interface{}{"url": server.URL}
		if server.Description != "" {
			srv["description"] = server.Description
		}
		openAPI["servers"] = append(openAPI["servers"].([]map[string]interface{}), srv)
	}

	paths := openAPI["paths"].(map[string]interface{})
	for _, endpoint := range spec.Endpoints {
		path := endpoint.Path
		if g.config.BasePath != "" {
			path = g.config.BasePath + path
		}

		if paths[path] == nil {
			paths[path] = make(map[string]interface{})
		}

		pathItem := paths[path].(map[string]interface{})
		pathItem[strings.ToLower(endpoint.Method)] = g.convertEndpoint(endpoint)
	}

	components := make(map[string]interface{})
	if len(spec.Models) > 0 {
		schemas := make(map[string]interface{}, len(spec.Models))
		for name, s := range spec.Models {
			schemas[name] = schemaToMap(s)
		}
		components["schemas"] = schemas
	}
	if schemes := securitySchemesOf(spec); len(schemes) > 0 {
		out := make(map[string]interface{}, len(schemes))
		for name, sc := range schemes {
			out[name] = securitySchemeToMap(sc)
		}
		components["securitySchemes"] = out
	}
	if len(components) > 0 {
		openAPI["components"] = components
	}

	return openAPI
}

// securitySchemesOf returns the spec's schemes, defaulting to bearer for endpoints that reference
// BearerAuth without declaring it (specs assembled by hand rather than by the analyzer).
func securitySchemesOf(spec *models.APISpec) map[string]models.SecurityScheme {
	schemes := make(map[string]models.SecurityScheme, len(spec.SecuritySchemes))
	for k, v := range spec.SecuritySchemes {
		schemes[k] = v
	}
	for _, ep := range spec.Endpoints {
		for _, req := range ep.Security {
			for name := range req {
				if _, ok := schemes[name]; !ok && name == "BearerAuth" {
					schemes[name] = models.SecurityScheme{Type: "http", Scheme: "bearer", Description: "Bearer token in the Authorization header"}
				}
			}
		}
	}
	return schemes
}

func securitySchemeToMap(s models.SecurityScheme) map[string]interface{} {
	out := map[string]interface{}{"type": s.Type}
	switch s.Type {
	case "http":
		out["scheme"] = s.Scheme
		if s.BearerFormat != "" {
			out["bearerFormat"] = s.BearerFormat
		}
	case "oauth2":
		flows := map[string]interface{}{}
		if s.Flows != nil {
			for name, f := range map[string]*models.OAuthFlow{
				"implicit": s.Flows.Implicit, "password": s.Flows.Password,
				"clientCredentials": s.Flows.ClientCredentials, "authorizationCode": s.Flows.AuthorizationCode,
			} {
				if f != nil {
					flows[name] = oauthFlowToMap(f)
				}
			}
		}
		out["flows"] = flows
	case "openIdConnect":
		out["openIdConnectUrl"] = s.OpenIDConnectURL
	default:
		out["in"] = s.In
		out["name"] = s.Name
	}
	if s.Description != "" {
		out["description"] = s.Description
	}
	return out
}

func oauthFlowToMap(f *models.OAuthFlow) map[string]interface{} {
	scopes := make(map[string]interface{}, len(f.Scopes))
	for k, v := range f.Scopes {
		scopes[k] = v
	}
	out := map[string]interface{}{"scopes": scopes}
	for k, v := range map[string]string{"authorizationUrl": f.AuthorizationURL, "tokenUrl": f.TokenURL, "refreshUrl": f.RefreshURL} {
		if v != "" {
			out[k] = v
		}
	}
	return out
}

func infoMap(spec *models.APISpec) map[string]interface{} {
	info := map[string]interface{}{"title": spec.Title, "version": spec.Version}
	if spec.Description != "" {
		info["description"] = spec.Description
	}
	return info
}

// schemaToMap converts Schema to a plain map so YAML/JSON encoding never sees struct tags.
// A schema with no type stays untyped ({}), which OpenAPI reads as "any value".
func schemaToMap(s models.Schema) map[string]interface{} {
	// $ref must be the only property — no siblings allowed in OpenAPI 3.0.
	if s.Ref != "" {
		return map[string]interface{}{"$ref": s.Ref}
	}
	out := map[string]interface{}{}
	set := func(key string, ok bool, v interface{}) {
		if ok {
			out[key] = v
		}
	}
	set("type", s.Type != "", s.Type)
	set("format", s.Format != "", s.Format)
	set("description", s.Description != "", s.Description)
	if len(s.Properties) > 0 {
		props := make(map[string]interface{}, len(s.Properties))
		for k, v := range s.Properties {
			props[k] = schemaToMap(v)
		}
		out["properties"] = props
	}
	if s.Items != nil {
		out["items"] = schemaToMap(*s.Items)
	} else if s.Type == "array" {
		out["items"] = map[string]interface{}{} // OpenAPI 3.0 requires items on arrays
	}
	set("required", len(s.Required) > 0, s.Required)
	set("enum", len(s.Enum) > 0, s.Enum)
	set("example", s.Example != nil, s.Example)
	set("default", s.Default != nil, s.Default)
	switch ap := s.AdditionalProperties.(type) {
	case nil:
	case models.Schema:
		out["additionalProperties"] = schemaToMap(ap)
	case *models.Schema:
		out["additionalProperties"] = schemaToMap(*ap)
	default:
		out["additionalProperties"] = ap
	}
	set("nullable", s.Nullable, true)
	set("minimum", s.Minimum != nil, deref(s.Minimum))
	set("maximum", s.Maximum != nil, deref(s.Maximum))
	set("exclusiveMinimum", s.ExclusiveMinimum && s.Minimum != nil, true)
	set("exclusiveMaximum", s.ExclusiveMaximum && s.Maximum != nil, true)
	set("minLength", s.MinLength != nil, deref(s.MinLength))
	set("maxLength", s.MaxLength != nil, deref(s.MaxLength))
	set("minItems", s.MinItems != nil, deref(s.MinItems))
	set("maxItems", s.MaxItems != nil, deref(s.MaxItems))
	return out
}

func deref[T any](p *T) T {
	var zero T
	if p == nil {
		return zero
	}
	return *p
}

// contentMapToMap converts map[string]Content to map[string]interface{}.
func contentMapToMap(m map[string]models.Content) map[string]interface{} {
	out := make(map[string]interface{}, len(m))
	for k, c := range m {
		media := map[string]interface{}{"schema": schemaToMap(c.Schema)}
		if c.Example != nil {
			media["example"] = c.Example
		}
		out[k] = media
	}
	return out
}

// convertEndpoint converts an Endpoint to an OpenAPI operation. Nothing is invented: an endpoint
// without a detected body gets no requestBody, and empty descriptions are omitted.
func (g *SwaggerGenerator) convertEndpoint(endpoint models.Endpoint) map[string]interface{} {
	operation := map[string]interface{}{}
	if g.config.SourceLocations && endpoint.Source != nil {
		src := map[string]interface{}{}
		if endpoint.Source.Route != "" {
			src["route"] = endpoint.Source.Route
		}
		if endpoint.Source.Handler != "" {
			src["handler"] = endpoint.Source.Handler
		}
		if len(src) > 0 {
			operation["x-specyl-source"] = src
		}
	}
	if endpoint.OperationID != "" {
		operation["operationId"] = endpoint.OperationID
	}
	if endpoint.Summary != "" {
		operation["summary"] = endpoint.Summary
	}
	if endpoint.Description != "" {
		operation["description"] = endpoint.Description
	}
	if len(endpoint.Tags) > 0 {
		operation["tags"] = endpoint.Tags
	}

	if len(endpoint.Parameters) > 0 {
		params := make([]map[string]interface{}, 0, len(endpoint.Parameters))
		for _, param := range endpoint.Parameters {
			p := map[string]interface{}{
				"name":   param.Name,
				"in":     param.In,
				"schema": schemaToMap(param.Schema),
			}
			if param.Required || param.In == "path" {
				p["required"] = true
			}
			if param.Description != "" {
				p["description"] = param.Description
			}
			if param.Example != nil {
				p["example"] = param.Example
			}
			params = append(params, p)
		}
		operation["parameters"] = params
	}

	if rb := endpoint.RequestBody; rb != nil && len(rb.Content) > 0 {
		body := map[string]interface{}{"content": contentMapToMap(rb.Content)}
		if rb.Required {
			body["required"] = true
		}
		if rb.Description != "" {
			body["description"] = rb.Description
		}
		operation["requestBody"] = body
	}

	responses := make(map[string]interface{}, len(endpoint.Responses))
	for code, response := range endpoint.Responses {
		desc := response.Description
		if desc == "" {
			desc = http.StatusText(code)
		}
		r := map[string]interface{}{"description": desc}
		if len(response.Content) > 0 {
			r["content"] = contentMapToMap(response.Content)
		}
		if len(response.Headers) > 0 {
			headers := make(map[string]interface{}, len(response.Headers))
			for name, h := range response.Headers {
				hm := map[string]interface{}{"schema": schemaToMap(h.Schema)}
				if h.Description != "" {
					hm["description"] = h.Description
				}
				headers[name] = hm
			}
			r["headers"] = headers
		}
		responses[strconv.Itoa(code)] = r
	}
	if len(responses) == 0 {
		responses["default"] = map[string]interface{}{"description": "Response not documented"}
	}
	operation["responses"] = responses

	if len(endpoint.Security) > 0 {
		operation["security"] = endpoint.Security
	}
	return operation
}

// marshalYAML encodes the document. yaml.v3 keeps every emitter event of a
// document in memory, so one Encode call over a large spec costs hundreds of
// MB. The top two levels (the root, then paths, components and so on) are
// written key by key instead, and each path item or schema is encoded on its
// own. yaml.v3 doesn't wrap lines, so indenting the pieces gives the same
// bytes as encoding the whole document at once.
func marshalYAML(data interface{}) ([]byte, error) {
	m, ok := data.(map[string]interface{})
	if !ok {
		return encodeYAML(data)
	}
	var buf bytes.Buffer
	if err := writeYAMLMap(&buf, m, "", 0); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

const yamlChunkDepth = 2

func writeYAMLMap(buf *bytes.Buffer, m map[string]interface{}, indent string, depth int) error {
	keys, err := yamlKeyOrder(m)
	if err != nil {
		return err
	}
	for _, k := range keys {
		v := m[k]
		if child, ok := v.(map[string]interface{}); ok && len(child) > 0 && depth < yamlChunkDepth {
			line, err := encodeYAML(map[string]interface{}{k: nil})
			if err != nil {
				return err
			}
			buf.WriteString(indent)
			buf.Write(bytes.TrimSuffix(line, []byte(" null\n")))
			buf.WriteString("\n")
			if err := writeYAMLMap(buf, child, indent+"  ", depth+1); err != nil {
				return err
			}
			continue
		}
		out, err := encodeYAML(map[string]interface{}{k: v})
		if err != nil {
			return err
		}
		for _, line := range bytes.SplitAfter(out, []byte("\n")) {
			if len(line) == 0 {
				continue
			}
			if len(line) > 1 {
				buf.WriteString(indent)
			}
			buf.Write(line)
		}
	}
	return nil
}

// yamlKeyOrder returns m's keys in the order yaml.v3 writes them, which is a
// natural sort (/items2 before /items10), not sort.Strings.
func yamlKeyOrder(m map[string]interface{}) ([]string, error) {
	stub := make(map[string]interface{}, len(m))
	for k := range m {
		stub[k] = nil
	}
	data, err := encodeYAML(stub)
	if err != nil {
		return nil, err
	}
	var node yaml.Node
	if err := yaml.Unmarshal(data, &node); err != nil {
		return nil, err
	}
	if len(node.Content) == 0 {
		return nil, nil
	}
	mapping := node.Content[0]
	keys := make([]string, 0, len(mapping.Content)/2)
	for i := 0; i < len(mapping.Content); i += 2 {
		keys = append(keys, mapping.Content[i].Value)
	}
	return keys, nil
}

func encodeYAML(data interface{}) ([]byte, error) {
	var buf bytes.Buffer
	encoder := yaml.NewEncoder(&buf)
	encoder.SetIndent(2)
	if err := encoder.Encode(data); err != nil {
		return nil, err
	}
	if err := encoder.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// swaggerUIPage embeds the spec in the page instead of fetching openapi.json,
// because browsers refuse fetch() from file:// and the page must work when
// opened straight from disk. validatorUrl is off so Swagger UI never sends the
// spec's URL to validator.swagger.io.
func (g *SwaggerGenerator) swaggerUIPage(openAPI map[string]interface{}) ([]byte, error) {
	// json.Marshal escapes <, > and &, so the spec can't close the script element.
	spec, err := json.Marshal(openAPI)
	if err != nil {
		return nil, fmt.Errorf("failed to encode spec for Swagger UI: %w", err)
	}
	page := `<!DOCTYPE html>
<html lang="en">
<head>
    <meta charset="UTF-8">
    <meta name="viewport" content="width=device-width, initial-scale=1.0">
    <title>` + html.EscapeString(g.config.Title) + `</title>
    <link rel="stylesheet" type="text/css" href="./swagger-ui.css">
    <style>
        body { margin: 0; padding: 0; }
    </style>
</head>
<body>
    <div id="swagger-ui"></div>
    <script src="./swagger-ui-bundle.js"></script>
    <script>
        window.onload = function() {
            window.ui = SwaggerUIBundle({
                spec: ` + string(spec) + `,
                dom_id: '#swagger-ui',
                deepLinking: true,
                persistAuthorization: true,
                withCredentials: false,
                validatorUrl: null,
                presets: [SwaggerUIBundle.presets.apis],
                layout: "BaseLayout",
                requestInterceptor: function(req) {
                    if (req.body && !req.headers['Content-Type']) {
                        req.headers['Content-Type'] = 'application/json';
                    }
                    return req;
                }
            });
        };
    </script>
</body>
</html>
`
	return []byte(page), nil
}
