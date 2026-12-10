// Package models holds the API description the analyzer produces and the generators render.
package models

// APISpec is everything the analyzer learned about one project.
type APISpec struct {
	Title       string            `json:"title" yaml:"title"`
	Version     string            `json:"version" yaml:"version"`
	Description string            `json:"description" yaml:"description"`
	BasePath    string            `json:"basePath" yaml:"basePath"`
	Servers     []Server          `json:"servers" yaml:"servers"`
	Endpoints   []Endpoint        `json:"endpoints" yaml:"endpoints"`
	Models      map[string]Schema `json:"models" yaml:"models"`

	// SecuritySchemes are keyed by the names that Endpoint.Security refers to.
	SecuritySchemes map[string]SecurityScheme `json:"securitySchemes,omitempty" yaml:"securitySchemes,omitempty"`

	// TypePackageName maps a schema name to the package that declares it, for
	// --write-annotations, which has to write package-qualified type names.
	TypePackageName map[string]string `json:"-" yaml:"-"`
}

// Server is an entry in the OpenAPI servers list.
type Server struct {
	URL         string `json:"url" yaml:"url"`
	Description string `json:"description" yaml:"description"`
}

// Endpoint is one method on one path.
type Endpoint struct {
	Path        string                `json:"path" yaml:"path"`
	Method      string                `json:"method" yaml:"method"`
	OperationID string                `json:"operationId,omitempty" yaml:"operationId,omitempty"`
	Summary     string                `json:"summary" yaml:"summary"`
	Description string                `json:"description" yaml:"description"`
	Tags        []string              `json:"tags" yaml:"tags"`
	Parameters  []Parameter           `json:"parameters" yaml:"parameters"`
	RequestBody *RequestBody          `json:"requestBody,omitempty" yaml:"requestBody,omitempty"`
	Responses   map[int]Response      `json:"responses" yaml:"responses"`
	Security    []map[string][]string `json:"security,omitempty" yaml:"security,omitempty"`

	// Where the handler lives, for --write-annotations and the coverage report.
	SourceFile      string `json:"-" yaml:"-"`
	HandlerName     string `json:"-" yaml:"-"`
	HandlerPackage  string `json:"-" yaml:"-"`
	RequestTypeName string `json:"-" yaml:"-"`

	// Source is where the route is registered and its handler declared,
	// written as x-specyl-source when source_locations is on.
	Source *SourceLocation `json:"-" yaml:"-"`
}

// SourceLocation points at code as project-relative file:line.
type SourceLocation struct {
	Route   string
	Handler string
}

// Parameter is a path, query, header or cookie parameter.
type Parameter struct {
	Name        string      `json:"name" yaml:"name"`
	In          string      `json:"in" yaml:"in"`
	Description string      `json:"description" yaml:"description"`
	Required    bool        `json:"required" yaml:"required"`
	Schema      Schema      `json:"schema" yaml:"schema"`
	Example     interface{} `json:"example,omitempty" yaml:"example,omitempty"`
}

// RequestBody lists the accepted media types and their schemas.
type RequestBody struct {
	Description string             `json:"description" yaml:"description"`
	Required    bool               `json:"required" yaml:"required"`
	Content     map[string]Content `json:"content" yaml:"content"`
}

// Content is the schema for one media type.
type Content struct {
	Schema  Schema      `json:"schema" yaml:"schema"`
	Example interface{} `json:"example,omitempty" yaml:"example,omitempty"`
}

// Response is what one status code returns.
type Response struct {
	Description string             `json:"description" yaml:"description"`
	Content     map[string]Content `json:"content,omitempty" yaml:"content,omitempty"`
	Headers     map[string]Header  `json:"headers,omitempty" yaml:"headers,omitempty"`
}

// Header is a response header.
type Header struct {
	Description string `json:"description" yaml:"description"`
	Schema      Schema `json:"schema" yaml:"schema"`
}

// Schema is a subset of the OpenAPI 3.0 schema object.
type Schema struct {
	Type                 string            `json:"type" yaml:"type"`
	Format               string            `json:"format,omitempty" yaml:"format,omitempty"`
	Description          string            `json:"description,omitempty" yaml:"description,omitempty"`
	Properties           map[string]Schema `json:"properties,omitempty" yaml:"properties,omitempty"`
	Items                *Schema           `json:"items,omitempty" yaml:"items,omitempty"`
	Required             []string          `json:"required,omitempty" yaml:"required,omitempty"`
	Enum                 []interface{}     `json:"enum,omitempty" yaml:"enum,omitempty"`
	Example              interface{}       `json:"example,omitempty" yaml:"example,omitempty"`
	AdditionalProperties interface{}       `json:"additionalProperties,omitempty" yaml:"additionalProperties,omitempty"`
	Nullable             bool              `json:"nullable,omitempty" yaml:"nullable,omitempty"`
	Ref                  string            `json:"$ref,omitempty" yaml:"$ref,omitempty"`
	Default              interface{}       `json:"default,omitempty" yaml:"default,omitempty"`
	Minimum              *float64          `json:"minimum,omitempty" yaml:"minimum,omitempty"`
	Maximum              *float64          `json:"maximum,omitempty" yaml:"maximum,omitempty"`
	ExclusiveMinimum     bool              `json:"exclusiveMinimum,omitempty" yaml:"exclusiveMinimum,omitempty"`
	ExclusiveMaximum     bool              `json:"exclusiveMaximum,omitempty" yaml:"exclusiveMaximum,omitempty"`
	MinLength            *int              `json:"minLength,omitempty" yaml:"minLength,omitempty"`
	MaxLength            *int              `json:"maxLength,omitempty" yaml:"maxLength,omitempty"`
	MinItems             *int              `json:"minItems,omitempty" yaml:"minItems,omitempty"`
	MaxItems             *int              `json:"maxItems,omitempty" yaml:"maxItems,omitempty"`
}

// SecurityScheme is an OpenAPI 3.0 security scheme.
type SecurityScheme struct {
	Type         string `json:"type" yaml:"type"`                                     // "http", "apiKey", "oauth2" or "openIdConnect"
	Scheme       string `json:"scheme,omitempty" yaml:"scheme,omitempty"`             // http: "bearer" or "basic"
	BearerFormat string `json:"bearerFormat,omitempty" yaml:"bearerFormat,omitempty"` // http bearer: e.g. "JWT"
	In           string `json:"in,omitempty" yaml:"in,omitempty"`                     // apiKey: "header", "query" or "cookie"
	Name         string `json:"name,omitempty" yaml:"name,omitempty"`                 // apiKey: header/query/cookie name
	Description  string `json:"description,omitempty" yaml:"description,omitempty"`

	// Flows and OpenIDConnectURL are only set for schemes declared in the config
	// (security_schemes:); they are never inferred from code.
	Flows            *OAuthFlows `json:"flows,omitempty" yaml:"flows,omitempty"`
	OpenIDConnectURL string      `json:"openIdConnectUrl,omitempty" yaml:"openIdConnectUrl,omitempty"`

	// ValuePrefix is a non-standard Authorization scheme the value must start with ("Token" in
	// "Authorization: Token <jwt>"); such schemes are documented as an apiKey on Authorization.
	ValuePrefix string `json:"-" yaml:"-"`
}

// OAuthFlows are the OAuth2 flows a declared oauth2 scheme supports.
type OAuthFlows struct {
	Implicit          *OAuthFlow `json:"implicit,omitempty" yaml:"implicit,omitempty"`
	Password          *OAuthFlow `json:"password,omitempty" yaml:"password,omitempty"`
	ClientCredentials *OAuthFlow `json:"clientCredentials,omitempty" yaml:"clientCredentials,omitempty"`
	AuthorizationCode *OAuthFlow `json:"authorizationCode,omitempty" yaml:"authorizationCode,omitempty"`
}

// OAuthFlow is one OAuth2 flow. Scopes maps each scope to its description.
type OAuthFlow struct {
	AuthorizationURL string            `json:"authorizationUrl,omitempty" yaml:"authorizationUrl,omitempty"`
	TokenURL         string            `json:"tokenUrl,omitempty" yaml:"tokenUrl,omitempty"`
	RefreshURL       string            `json:"refreshUrl,omitempty" yaml:"refreshUrl,omitempty"`
	Scopes           map[string]string `json:"scopes" yaml:"scopes"`
}

// UninferredResponseDescription marks the placeholder success response of an
// operation whose response shape couldn't be traced.
const UninferredResponseDescription = "Response shape could not be inferred"

// FrameWorkType names a supported router.
type FrameWorkType string

const (
	FrameWorkGin     FrameWorkType = "gin"
	FrameWorkFiber   FrameWorkType = "fiber"
	FrameWorkEcho    FrameWorkType = "echo"
	FrameWorkGorilla FrameWorkType = "gorilla"
	FrameWorkChi     FrameWorkType = "chi"
	FrameWorkUnknown FrameWorkType = "unknown"
)

// DocType is an output format.
type DocType string

const (
	DocTypePostman DocType = "postman"
	DocTypeSwagger DocType = "swagger"
)
