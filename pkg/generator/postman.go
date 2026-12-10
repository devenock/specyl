package generator

import (
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"sort"
	"strings"

	"github.com/devenock/specyl/pkg/config"
	"github.com/devenock/specyl/pkg/models"
)

// PostmanGenerator writes a Postman Collection v2.1.
type PostmanGenerator struct {
	config *config.Config
}

// NewPostmanGenerator returns a PostmanGenerator for cfg.
func NewPostmanGenerator(cfg *config.Config) *PostmanGenerator {
	return &PostmanGenerator{config: cfg}
}

// PostmanCollection is the root of collection.json.
type PostmanCollection struct {
	Info struct {
		Name        string `json:"name"`
		Description string `json:"description"`
		Schema      string `json:"schema"`
	} `json:"info"`
	Auth     *PostmanAuth      `json:"auth,omitempty"`
	Item     []PostmanItem     `json:"item"`
	Variable []PostmanVariable `json:"variable,omitempty"`
}

// PostmanItem is a request, or a folder when Item is set.
type PostmanItem struct {
	Name        string            `json:"name"`
	Description string            `json:"description,omitempty"`
	Item        []PostmanItem     `json:"item,omitempty"`
	Request     *PostmanRequest   `json:"request,omitempty"`
	Response    []PostmanResponse `json:"response,omitempty"`
}

// PostmanResponse is a saved example response shown under a request.
type PostmanResponse struct {
	Name            string          `json:"name"`
	OriginalRequest *PostmanRequest `json:"originalRequest,omitempty"`
	Status          string          `json:"status"`
	Code            int             `json:"code"`
	PreviewLanguage string          `json:"_postman_previewlanguage,omitempty"`
	Header          []PostmanHeader `json:"header"`
	Body            string          `json:"body"`
}

// PostmanAuth is an auth block on the collection or a request. Type "noauth" opts a request out.
type PostmanAuth struct {
	Type   string              `json:"type"`
	Bearer []PostmanAuthBearer `json:"bearer,omitempty"`
	Basic  []PostmanAuthBearer `json:"basic,omitempty"`
	APIKey []PostmanAuthBearer `json:"apikey,omitempty"`
	OAuth2 []PostmanAuthBearer `json:"oauth2,omitempty"`
}

// PostmanAuthBearer is one key/value pair inside an auth block, whatever the auth type.
type PostmanAuthBearer struct {
	Key   string `json:"key"`
	Value string `json:"value"`
	Type  string `json:"type"`
}

// PostmanRequest is the request part of an item.
type PostmanRequest struct {
	Method      string          `json:"method"`
	Header      []PostmanHeader `json:"header"`
	Auth        *PostmanAuth    `json:"auth,omitempty"`
	Body        *PostmanBody    `json:"body,omitempty"`
	URL         PostmanURL      `json:"url"`
	Description string          `json:"description,omitempty"`
}

// PostmanHeader is a request or example-response header.
type PostmanHeader struct {
	Key         string `json:"key"`
	Value       string `json:"value"`
	Description string `json:"description,omitempty"`
	Type        string `json:"type"`
	Disabled    bool   `json:"disabled,omitempty"`
}

// PostmanBody is a raw, urlencoded or formdata request body.
type PostmanBody struct {
	Mode       string                 `json:"mode"`
	Raw        string                 `json:"raw,omitempty"`
	URLEncoded []PostmanFormParam     `json:"urlencoded,omitempty"`
	FormData   []PostmanFormParam     `json:"formdata,omitempty"`
	Options    map[string]interface{} `json:"options,omitempty"`
}

// PostmanFormParam is one field of a urlencoded or multipart form body.
type PostmanFormParam struct {
	Key   string `json:"key"`
	Value string `json:"value,omitempty"`
	Type  string `json:"type"` // "text" or "file"
	Src   string `json:"src,omitempty"`
}

// PostmanURL is a request URL split into the parts Postman expects.
type PostmanURL struct {
	Raw      string            `json:"raw"`
	Protocol string            `json:"protocol,omitempty"`
	Host     []string          `json:"host"`
	Path     []string          `json:"path"`
	Query    []PostmanQuery    `json:"query,omitempty"`
	Variable []PostmanVariable `json:"variable,omitempty"`
}

// PostmanQuery is a query parameter.
type PostmanQuery struct {
	Key         string `json:"key"`
	Value       string `json:"value"`
	Description string `json:"description,omitempty"`
	Disabled    bool   `json:"disabled,omitempty"`
}

// PostmanVariable is a collection or path variable.
type PostmanVariable struct {
	Key   string `json:"key"`
	Value string `json:"value"`
	Type  string `json:"type"`
}

// Render produces collection.json.
func (g *PostmanGenerator) Render(spec *models.APISpec) (map[string][]byte, error) {
	if len(g.config.Overlays) > 0 {
		doc, _, err := Document(spec, g.config) // 3.1 output is converted back to 3.0 forms by SpecFromDocument
		if err != nil {
			return nil, err
		}
		if spec, err = SpecFromDocument(doc, spec, g.config.BasePath); err != nil {
			return nil, err
		}
	}
	data, err := marshalJSON(g.convertToPostman(spec))
	if err != nil {
		return nil, fmt.Errorf("failed to encode collection: %w", err)
	}
	return map[string][]byte{"collection.json": data}, nil
}

// Generate renders the collection and writes it to the output directory.
func (g *PostmanGenerator) Generate(spec *models.APISpec) error {
	files, err := g.Render(spec)
	if err != nil {
		return err
	}
	if err := writeFiles(g.config.Output, files, g.config.Force); err != nil {
		return err
	}
	if !g.config.Quiet {
		fmt.Printf("   📄 Postman Collection: %s\n", filepath.Join(g.config.Output, "collection.json"))
	}
	return nil
}

// convertToPostman builds the collection, with auth inherited from the most-used scheme.
func (g *PostmanGenerator) convertToPostman(spec *models.APISpec) *PostmanCollection {
	collection := &PostmanCollection{}

	collection.Info.Name = spec.Title
	collection.Info.Description = spec.Description
	collection.Info.Schema = "https://schema.getpostman.com/json/collection/v2.1.0/collection.json"

	baseURL := ""
	if len(spec.Servers) > 0 {
		baseURL = spec.Servers[0].URL
	}
	collection.Variable = []PostmanVariable{
		{Key: "baseUrl", Value: baseURL, Type: "string"},
	}
	schemes := securitySchemesOf(spec)
	for _, name := range usedSchemeNames(spec.Endpoints) {
		for _, v := range authVariables(name, schemes[name]) {
			collection.Variable = append(collection.Variable, PostmanVariable{Key: v, Value: "", Type: "string"})
		}
	}
	if name := defaultScheme(spec.Endpoints); name != "" {
		collection.Auth = postmanAuth(name, schemes[name])
	}

	// One folder per tag; a single tag (or none) stays flat.
	endpointsByTag := g.groupEndpointsByTag(spec.Endpoints)

	if len(endpointsByTag) > 1 {
		tags := make([]string, 0, len(endpointsByTag))
		for tag := range endpointsByTag {
			tags = append(tags, tag)
		}
		sort.Strings(tags)
		for _, tag := range tags {
			folder := PostmanItem{
				Name: tag,
				Item: []PostmanItem{},
			}
			for _, endpoint := range endpointsByTag[tag] {
				folder.Item = append(folder.Item, g.convertEndpointToItem(endpoint, spec))
			}
			collection.Item = append(collection.Item, folder)
		}
	} else {
		for _, endpoint := range spec.Endpoints {
			collection.Item = append(collection.Item, g.convertEndpointToItem(endpoint, spec))
		}
	}

	return collection
}

// groupEndpointsByTag files each endpoint under its first tag, or "Endpoints" when it has none.
func (g *PostmanGenerator) groupEndpointsByTag(endpoints []models.Endpoint) map[string][]models.Endpoint {
	grouped := make(map[string][]models.Endpoint)

	for _, endpoint := range endpoints {
		tag := "Endpoints"
		if len(endpoint.Tags) > 0 {
			tag = endpoint.Tags[0]
		}
		grouped[tag] = append(grouped[tag], endpoint)
	}

	return grouped
}

func requestName(method, path string) string {
	segments := strings.Split(strings.Trim(path, "/"), "/")

	lastResource := ""
	endsWithParam := false

	for i := len(segments) - 1; i >= 0; i-- {
		seg := segments[i]
		if seg == "" {
			continue
		}
		if strings.HasPrefix(seg, ":") || (strings.HasPrefix(seg, "{") && strings.HasSuffix(seg, "}")) {
			endsWithParam = true
			continue
		}
		lastResource = strings.ToLower(strings.ReplaceAll(seg, "-", "_"))
		break
	}

	if lastResource == "" {
		lastResource = "resource"
	}

	m := strings.ToUpper(method)
	if endsWithParam || m == "POST" || m == "DELETE" {
		lastResource = singularizeWord(lastResource)
	}

	var verb string
	switch m {
	case "GET":
		verb = "get"
	case "POST":
		verb = "add"
	case "PUT", "PATCH":
		verb = "update"
	case "DELETE":
		verb = "delete"
	default:
		verb = strings.ToLower(method)
	}

	return verb + "_" + lastResource
}

// singularizeWord strips a trailing 's' for common English plural patterns.
func singularizeWord(word string) string {
	if strings.HasSuffix(word, "ies") && len(word) > 3 {
		return word[:len(word)-3] + "y"
	}
	for _, suffix := range []string{"ics", "us", "ss", "is"} {
		if strings.HasSuffix(word, suffix) {
			return word
		}
	}
	if strings.HasSuffix(word, "s") && len(word) > 2 {
		return word[:len(word)-1]
	}
	return word
}

// usedSchemeNames lists the security schemes endpoints reference, sorted.
func usedSchemeNames(endpoints []models.Endpoint) []string {
	seen := make(map[string]bool)
	for _, ep := range endpoints {
		if name := endpointScheme(ep); name != "" {
			seen[name] = true
		}
	}
	names := make([]string, 0, len(seen))
	for n := range seen {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// endpointScheme is the (first) scheme protecting an endpoint, "" when public.
func endpointScheme(ep models.Endpoint) string {
	for _, req := range ep.Security {
		names := make([]string, 0, len(req))
		for n := range req {
			names = append(names, n)
		}
		sort.Strings(names)
		if len(names) > 0 {
			return names[0]
		}
	}
	return ""
}

// defaultScheme is the scheme most endpoints use; it becomes the collection's auth so requests inherit it.
func defaultScheme(endpoints []models.Endpoint) string {
	counts := make(map[string]int)
	for _, ep := range endpoints {
		if n := endpointScheme(ep); n != "" {
			counts[n]++
		}
	}
	best := ""
	for _, n := range usedSchemeNames(endpoints) {
		if counts[n] > counts[best] {
			best = n
		}
	}
	return best
}

// authVariables are the collection variables a scheme's credentials are read from.
func authVariables(name string, s models.SecurityScheme) []string {
	switch {
	case s.Type == "http" && s.Scheme == "basic":
		return []string{"basicUsername", "basicPassword"}
	case s.Type == "apiKey":
		return []string{lowerFirst(name)}
	case s.Type == "oauth2" && s.Flows != nil:
		var vars []string
		for _, p := range postmanAuth(name, s).OAuth2 {
			if v, ok := strings.CutPrefix(p.Value, "{{"); ok && strings.HasSuffix(v, "}}") {
				vars = append(vars, strings.TrimSuffix(v, "}}"))
			}
		}
		return vars
	}
	return []string{"bearerToken"}
}

func lowerFirst(s string) string {
	if s == "" {
		return s
	}
	return strings.ToLower(s[:1]) + s[1:]
}

// postmanAuth maps a security scheme to Postman's auth block. Postman has no cookie auth type,
// so cookie keys are sent as a Cookie header instead (see convertEndpointToItem).
func postmanAuth(name string, s models.SecurityScheme) *PostmanAuth {
	kv := func(k, v string) PostmanAuthBearer { return PostmanAuthBearer{Key: k, Value: v, Type: "string"} }
	switch {
	case s.Type == "http" && s.Scheme == "basic":
		return &PostmanAuth{Type: "basic", Basic: []PostmanAuthBearer{kv("username", "{{basicUsername}}"), kv("password", "{{basicPassword}}")}}
	case s.Type == "apiKey" && s.In == "cookie":
		return &PostmanAuth{Type: "noauth"}
	case s.Type == "apiKey":
		value := "{{" + lowerFirst(name) + "}}"
		if s.ValuePrefix != "" {
			value = s.ValuePrefix + " " + value // Authorization: Token {{tokenAuth}}
		}
		return &PostmanAuth{Type: "apikey", APIKey: []PostmanAuthBearer{
			kv("key", s.Name), kv("value", value), kv("in", s.In),
		}}
	case s.Type == "oauth2" && s.Flows != nil:
		return postmanOAuth2(s.Flows, kv)
	}
	return &PostmanAuth{Type: "bearer", Bearer: []PostmanAuthBearer{kv("token", "{{bearerToken}}")}}
}

// postmanOAuth2 configures Postman's "Get New Access Token" for the first flow
// it supports, requesting every scope the flow declares. Client credentials
// stay variables.
func postmanOAuth2(flows *models.OAuthFlows, kv func(k, v string) PostmanAuthBearer) *PostmanAuth {
	type option struct {
		flow  *models.OAuthFlow
		grant string
	}
	for _, o := range []option{
		{flows.AuthorizationCode, "authorization_code_with_pkce"},
		{flows.ClientCredentials, "client_credentials"},
		{flows.Password, "password_credentials"},
		{flows.Implicit, "implicit"},
	} {
		if o.flow == nil {
			continue
		}
		scopes := make([]string, 0, len(o.flow.Scopes))
		for sc := range o.flow.Scopes {
			scopes = append(scopes, sc)
		}
		sort.Strings(scopes)
		params := []PostmanAuthBearer{
			kv("grant_type", o.grant),
			kv("clientId", "{{oauthClientId}}"),
			kv("addTokenTo", "header"),
		}
		if o.flow.AuthorizationURL != "" {
			params = append(params, kv("authUrl", o.flow.AuthorizationURL))
		}
		if o.flow.TokenURL != "" {
			params = append(params, kv("accessTokenUrl", o.flow.TokenURL))
		}
		if o.grant != "implicit" {
			params = append(params, kv("clientSecret", "{{oauthClientSecret}}"))
		}
		if o.grant == "authorization_code_with_pkce" {
			params = append(params, kv("redirect_uri", "{{oauthRedirectUri}}"))
		}
		if len(scopes) > 0 {
			params = append(params, kv("scope", strings.Join(scopes, " ")))
		}
		return &PostmanAuth{Type: "oauth2", OAuth2: params}
	}
	return &PostmanAuth{Type: "bearer", Bearer: []PostmanAuthBearer{kv("token", "{{bearerToken}}")}}
}

// convertEndpointToItem converts an endpoint to a Postman item. Requests protected by the
// collection's scheme inherit it; others set their own auth, and public ones opt out explicitly.
func (g *PostmanGenerator) convertEndpointToItem(endpoint models.Endpoint, spec *models.APISpec) PostmanItem {
	name := endpoint.Summary
	if name == "" {
		name = requestName(endpoint.Method, endpoint.Path)
	}
	item := PostmanItem{Name: name}

	request := &PostmanRequest{
		Method:      endpoint.Method,
		Header:      []PostmanHeader{},
		URL:         g.createPostmanURL(endpoint),
		Description: endpoint.Description,
	}
	schemes := securitySchemesOf(spec)
	collectionScheme := defaultScheme(spec.Endpoints)
	switch scheme := endpointScheme(endpoint); {
	case scheme == "" && collectionScheme != "":
		request.Auth = &PostmanAuth{Type: "noauth"}
	case scheme != "" && scheme != collectionScheme:
		request.Auth = postmanAuth(scheme, schemes[scheme])
	}
	if scheme := endpointScheme(endpoint); scheme != "" {
		if s := schemes[scheme]; s.Type == "apiKey" && s.In == "cookie" {
			if collectionScheme == scheme {
				request.Auth = &PostmanAuth{Type: "noauth"}
			}
			request.Header = append(request.Header, PostmanHeader{
				Key: "Cookie", Value: s.Name + "={{" + lowerFirst(scheme) + "}}", Type: "text", Description: s.Description,
			})
		}
	}

	var cookies []string
	for _, param := range endpoint.Parameters {
		switch param.In {
		case "header":
			request.Header = append(request.Header, PostmanHeader{
				Key:         param.Name,
				Value:       fmt.Sprintf("{{%s}}", param.Name),
				Description: param.Description,
				Type:        "text",
				Disabled:    !param.Required,
			})
		case "cookie":
			cookies = append(cookies, param.Name+"={{"+param.Name+"}}")
		}
	}
	if len(cookies) > 0 {
		request.Header = append(request.Header, PostmanHeader{Key: "Cookie", Value: strings.Join(cookies, "; "), Type: "text", Disabled: true})
	}

	if endpoint.RequestBody != nil {
		request.Body, request.Header = g.requestBody(endpoint.RequestBody, request.Header, spec.Models)
	}
	item.Request = request
	item.Response = g.exampleResponses(endpoint, request, spec)
	return item
}

// bodyMediaPreference orders the media types a request or response is shown with.
var bodyMediaPreference = []string{
	"application/json", "multipart/form-data", "application/x-www-form-urlencoded", "application/xml", "application/yaml", "text/plain",
}

// pickMedia returns the preferred media type present in content.
func pickMedia(content map[string]models.Content) (string, bool) {
	for _, m := range bodyMediaPreference {
		if _, ok := content[m]; ok {
			return m, true
		}
	}
	keys := make([]string, 0, len(content))
	for k := range content {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	if len(keys) == 0 {
		return "", false
	}
	return keys[0], true
}

func (g *PostmanGenerator) requestBody(rb *models.RequestBody, headers []PostmanHeader, components map[string]models.Schema) (*PostmanBody, []PostmanHeader) {
	media, ok := pickMedia(rb.Content)
	if !ok {
		return nil, headers
	}
	schema := rb.Content[media].Schema
	switch media {
	case "multipart/form-data", "application/x-www-form-urlencoded":
		var fields []PostmanFormParam
		resolved := resolveSchema(schema, components)
		for _, name := range sortedKeys(resolved.Properties) {
			prop := resolved.Properties[name]
			f := PostmanFormParam{Key: name, Type: "text"}
			if prop.Format == "binary" || prop.Items != nil && prop.Items.Format == "binary" {
				f.Type = "file"
			} else if ex := g.generateExampleFromSchema(prop, components); ex != nil {
				f.Value = fmt.Sprint(ex)
			}
			fields = append(fields, f)
		}
		if media == "multipart/form-data" {
			return &PostmanBody{Mode: "formdata", FormData: fields}, headers
		}
		return &PostmanBody{Mode: "urlencoded", URLEncoded: fields}, headers
	}
	headers = append(headers, PostmanHeader{Key: "Content-Type", Value: media, Type: "text"})
	body := &PostmanBody{Mode: "raw"}
	switch media {
	case "application/json":
		body.Raw = g.exampleJSON(schema, components)
		body.Options = map[string]interface{}{"raw": map[string]interface{}{"language": "json"}}
	case "application/xml":
		body.Options = map[string]interface{}{"raw": map[string]interface{}{"language": "xml"}}
	default:
		body.Options = map[string]interface{}{"raw": map[string]interface{}{"language": "text"}}
	}
	return body, headers
}

func resolveSchema(s models.Schema, components map[string]models.Schema) models.Schema {
	if s.Ref != "" {
		if c, ok := components[strings.TrimPrefix(s.Ref, "#/components/schemas/")]; ok {
			return c
		}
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

// exampleResponses turns each documented response into a saved Postman example, in status order.
func (g *PostmanGenerator) exampleResponses(endpoint models.Endpoint, request *PostmanRequest, spec *models.APISpec) []PostmanResponse {
	codes := make([]int, 0, len(endpoint.Responses))
	for code := range endpoint.Responses {
		codes = append(codes, code)
	}
	sort.Ints(codes)
	var out []PostmanResponse
	for _, code := range codes {
		resp := endpoint.Responses[code]
		status := http.StatusText(code)
		ex := PostmanResponse{
			Name:            fmt.Sprintf("%d %s", code, status),
			OriginalRequest: request,
			Status:          status,
			Code:            code,
			Header:          []PostmanHeader{},
		}
		if media, ok := pickMedia(resp.Content); ok {
			c := resp.Content[media]
			switch {
			case media == "application/json" || strings.HasSuffix(media, "+json"):
				body := c.Example
				if body == nil {
					body = g.generateExampleFromSchema(c.Schema, spec.Models)
				}
				if body == nil {
					continue // shape unknown: a "null" example would mislead more than help
				}
				ex.PreviewLanguage = "json"
				ex.Body = indentJSON(body)
			case strings.HasPrefix(media, "text/"):
				ex.PreviewLanguage = "text"
				if media == "text/html" {
					ex.PreviewLanguage = "html"
				}
				if c.Example != nil {
					ex.Body = fmt.Sprint(c.Example)
				} else if s, ok := c.Schema.Example.(string); ok {
					ex.Body = s
				}
			case strings.Contains(media, "xml"):
				ex.PreviewLanguage = "xml"
			}
			ex.Header = append(ex.Header, PostmanHeader{Key: "Content-Type", Value: media, Type: "text"})
		}
		for _, name := range sortedKeys(resp.Headers) {
			value := ""
			if v := g.generateExampleFromSchema(resp.Headers[name].Schema, spec.Models); v != nil {
				value = fmt.Sprint(v)
			}
			ex.Header = append(ex.Header, PostmanHeader{Key: name, Value: value, Type: "text"})
		}
		out = append(out, ex)
	}
	return out
}

func (g *PostmanGenerator) exampleJSON(schema models.Schema, components map[string]models.Schema) string {
	return indentJSON(g.generateExampleFromSchema(schema, components))
}

func indentJSON(v interface{}) string {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return ""
	}
	return string(b)
}

// createPostmanURL creates a Postman URL. Postman marks path variables with ":name", so OpenAPI
// "{name}" segments are rewritten and listed under url.variable.
func (g *PostmanGenerator) createPostmanURL(endpoint models.Endpoint) PostmanURL {
	path := endpoint.Path
	if g.config.BasePath != "" {
		path = g.config.BasePath + path
	}

	var pathSegments []string
	for _, segment := range strings.Split(strings.Trim(path, "/"), "/") {
		if segment == "" {
			continue
		}
		if strings.HasPrefix(segment, "{") && strings.HasSuffix(segment, "}") {
			segment = ":" + segment[1:len(segment)-1]
		}
		pathSegments = append(pathSegments, segment)
	}

	url := PostmanURL{
		Raw:  "{{baseUrl}}/" + strings.Join(pathSegments, "/"),
		Host: []string{"{{baseUrl}}"},
		Path: pathSegments,
	}

	for _, param := range endpoint.Parameters {
		switch param.In {
		case "query":
			url.Query = append(url.Query, PostmanQuery{
				Key:         param.Name,
				Value:       exampleString(param),
				Description: param.Description,
				Disabled:    !param.Required,
			})
		case "path":
			url.Variable = append(url.Variable, PostmanVariable{
				Key:   param.Name,
				Value: exampleString(param),
				Type:  "string",
			})
		}
	}
	if len(url.Query) > 0 {
		q := make([]string, 0, len(url.Query))
		for _, p := range url.Query {
			if !p.Disabled {
				q = append(q, p.Key+"="+p.Value)
			}
		}
		if len(q) > 0 {
			url.Raw += "?" + strings.Join(q, "&")
		}
	}
	return url
}

// exampleString is a parameter's example (or default) as a string; empty when none is known.
func exampleString(p models.Parameter) string {
	for _, v := range []interface{}{p.Example, p.Schema.Example, p.Schema.Default} {
		if v != nil {
			return fmt.Sprint(v)
		}
	}
	return ""
}

func (g *PostmanGenerator) generateExampleFromSchema(schema models.Schema, componentSchemas map[string]models.Schema) interface{} {
	return g.generateExample(schema, componentSchemas, map[string]bool{})
}

func (g *PostmanGenerator) generateExample(schema models.Schema, componentSchemas map[string]models.Schema, seenRefs map[string]bool) interface{} {
	if schema.Ref != "" {
		refName := strings.TrimPrefix(schema.Ref, "#/components/schemas/")
		if seenRefs[refName] {
			return map[string]interface{}{}
		}
		if resolved, ok := componentSchemas[refName]; ok {
			seenRefs = withRef(seenRefs, refName)
			return g.generateExample(resolved, componentSchemas, seenRefs)
		}
		return map[string]interface{}{}
	}

	if schema.Example != nil {
		return schema.Example
	}
	if schema.Default != nil {
		return schema.Default
	}
	if len(schema.Enum) > 0 {
		return schema.Enum[0]
	}

	switch schema.Type {
	case "object":
		obj := make(map[string]interface{}, len(schema.Properties))
		for name, prop := range schema.Properties {
			obj[name] = g.generateExample(prop, componentSchemas, seenRefs)
		}
		return obj
	case "array":
		if schema.Items != nil {
			return []interface{}{g.generateExample(*schema.Items, componentSchemas, seenRefs)}
		}
		return []interface{}{}
	case "string":
		switch schema.Format {
		case "date-time":
			return "2024-01-01T00:00:00Z"
		case "date":
			return "2024-01-01"
		case "email":
			return "user@example.com"
		case "uuid":
			return "00000000-0000-0000-0000-000000000000"
		}
		return "string"
	case "integer":
		return 0
	case "number":
		return 0.0
	case "boolean":
		return false
	default:
		return nil // untyped: any JSON value
	}
}

func withRef(seenRefs map[string]bool, name string) map[string]bool {
	out := make(map[string]bool, len(seenRefs)+1)
	for k := range seenRefs {
		out[k] = true
	}
	out[name] = true
	return out
}
