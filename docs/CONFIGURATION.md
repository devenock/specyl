# Configuration

Specyl reads settings from three places, later ones winning:

1. `.specyl.yaml` in the current directory, or the file given with `--config`
2. Environment variables named `SPECYL_<KEY>`, e.g. `SPECYL_TYPE=postman`
3. Command-line flags

`specyl generate --show-config` prints the merged result and exits.

## The config file

`specyl init` writes a commented starter file to the current directory, or to the directory you pass (`specyl init ./api`). It fills in the framework from `go.mod` and won't overwrite an existing file. Every key is shown below. `servers` and `auth_middleware` are commented out in the starter file, and the keys after them aren't in it at all.

```yaml
type: swagger            # swagger | postman
output: ./docs
framework: ""            # gin | echo | fiber | gorilla | chi; empty = detect from go.mod
title: ""                # empty = go.mod module name
version: "1.0.0"
description: ""
base_path: ""            # prefix added to every path, e.g. /api/v1

servers:                 # empty = localhost on the port your code listens on
  - url: https://api.example.com
    description: Production

exclude:                 # names match anywhere, paths match from the project root; replaces the defaults
  - vendor
  - node_modules
  - .git
  - test
  - tests

auth_middleware:         # optional, see below
  - requireSession

openapi_version: "3.0"   # 3.0 | 3.1
source_locations: false  # add x-specyl-source (file:line) to every operation
overlays:                # OpenAPI Overlay files, applied in order; see Overlays
  - specyl.overlay.yaml
schema_names:            # pin component names; see Stable schema names
  - type: example.com/billing/internal/invoices.Response
    name: Invoice
error_response:          # one error body for every 4xx/5xx; see Error responses
  type: example.com/billing/internal/httperr.Error
  media_type: application/json
security_schemes:        # declared auth schemes (OAuth2, OpenID Connect, ...); see Declared security schemes
  - name: OAuth2
    type: oauth2
    middleware: [RequireScope]
    flows:
      client_credentials:
        token_url: https://auth.example.com/oauth/token
        scopes:
          - {name: "invoices:read", description: Read invoices}
```

Commit the file so your team and CI share the same settings. It never holds secrets.

Specyl reads `.specyl.yaml` from the project it scans: `specyl generate ./api` uses `./api/.specyl.yaml`, and a relative `output` there is taken from `./api`. If the project has no file, Specyl reads the one in the current directory. `--config` picks one explicitly.

An unknown `framework` value is an error rather than being ignored. An `output` that comes from the config file or environment has to stay inside the current directory; pass `-o` to write anywhere else.

## Keys

| Config key | Flag | Env var | Default |
|---|---|---|---|
| `type` | `-t, --type` | `SPECYL_TYPE` | asked interactively; `swagger` with `-y` |
| `output` | `-o, --output` | `SPECYL_OUTPUT` | `./docs` |
| `framework` | `-f, --framework` | `SPECYL_FRAMEWORK` | detected from `go.mod` |
| `title` | `--title` | `SPECYL_TITLE` | module name from `go.mod`, else `API Documentation` |
| `version` | `--version` | `SPECYL_VERSION` | `1.0.0` |
| `description` | `--description` | `SPECYL_DESCRIPTION` | empty |
| `base_path` | `--base-path` | `SPECYL_BASE_PATH` | empty |
| `exclude` | `--exclude` | `SPECYL_EXCLUDE` | `vendor`, `node_modules`, `.git`, `test`, `tests` |
| `tags` | `--tags` | `SPECYL_TAGS` | all tags |
| `required_by_default` | `--required-by-default` | `SPECYL_REQUIRED_BY_DEFAULT` | `false` |
| `strict` | `--strict` | `SPECYL_STRICT` | `false` |
| `verbose` | `-v, --verbose` | `SPECYL_VERBOSE` | `false` |
| `quiet` | `-q, --quiet` | `SPECYL_QUIET` | `false` |
| `openapi_version` | `--openapi-version` | `SPECYL_OPENAPI_VERSION` | `3.0` (written as `3.0.3`) |
| `source_locations` | `--source-locations` | `SPECYL_SOURCE_LOCATIONS` | `false` |
| `overlays` | `--overlay` (repeatable) | none | none |
| `servers` | none | none | none |
| `auth_middleware` | none | none | name heuristic |
| `schema_names` | none | none | none |
| `error_response` | none | none | none |
| `security_schemes` | none | none | none |

**`exclude`** matches whole directory names, not substrings: `fixtures` skips every directory with that name. An entry with a slash, such as `internal/legacy`, skips only that path from the project root. Setting it replaces the default list. To keep the defaults, list them alongside your own:

```bash
--exclude vendor,node_modules,.git,test,tests,fixtures
```

**`tags`**: a plain name keeps only endpoints with that tag, and `!name` drops them. You can mix both, e.g. `--tags users,!internal`.

**`required_by_default`**: normally a field is required only when it has a `binding:"required"` or `validate:"required"` tag. With this set, every field without `omitempty` is required.

**`openapi_version`**: `3.1` writes `openapi: 3.1.0`, with `nullable` turned into a `null` type and `exclusiveMinimum`/`exclusiveMaximum` written as numbers. Overlays then target the 3.1 document. The bundled Swagger UI reads both versions, and `specyl diff` can compare a 3.0 file against a 3.1 one.

**`source_locations`**: adds `x-specyl-source: {route: main.go:42, handler: handlers/users.go:18}` to every operation, so a reviewer can open the code each operation was inferred from. Paths are relative to the project. It's off by default because line numbers change whenever code above a route moves, and `--check` would report the docs as stale. `specyl diff` ignores it.

## Per-run flags

These flags change what a single run does. They aren't meant to be set in the config file.

| Flag | Effect |
|---|---|
| `-y, --no-interactive` | Never prompt. Without `--type` (or `type:` in the config file), Swagger is written |
| `--check` | Write nothing. Render the docs in memory and exit `3` if `--output` is missing them or they differ |
| `--force` | Overwrite files in `--output` that Specyl didn't create. Without it, an `index.html`, `openapi.yaml`/`.json` or `collection.json` from somewhere else stops the run with exit `1`. Specyl's own earlier output is always replaced |
| `--dry-run` | Print the endpoints and coverage report without writing anything |
| `--serve` | After a `swagger` run, serve `--output` on `127.0.0.1` and open it. Specyl uses your app's own port if it finds one in the source, otherwise `8765`. It stops shortly after the page loads. It only runs when stdout is a terminal, and never inside a Docker container; use `--serve=false` to turn it off. You don't need it to read the docs: `index.html` has the spec built in and works straight from disk |
| `--write-annotations` | For moving **from Specyl to swag** only. Writes swag-style `// @...` comment blocks above named handler functions, then prints the `@securityDefinitions` lines to add to your main package. Specyl never reads these comments, and they don't change its output; once written, they're yours to maintain. Routes with inline handlers are listed instead, because swag only reads comments above a declaration |
| `--skip-build-check` | Skip the `go vet ./...` that runs first. That check only warns and never stops generation. It is skipped anyway when `go` isn't on `PATH` |
| `--show-config` | Print the merged settings and exit |

## Interactive mode

`specyl generate` with no flags asks for the format, framework, title, description, version, base path and output directory. For Swagger, it also asks whether to write swag annotations into your source files; the default answer is No. Anything already in `.specyl.yaml` becomes the default answer. If `type` and `framework` are set there, Specyl doesn't ask for them.

When stdin isn't a terminal (CI, pipes), Specyl never prompts. Without `-y` it fails with a clear message if `type` is missing; with `-y` it writes Swagger. Ctrl+C at any prompt exits with code `130` without writing anything.

## Auth middleware

Specyl marks a route as authenticated when middleware on its group or route matches one of these:

- the name contains `auth`, `jwt` or `apikey` (case-insensitive)
- the name is one of `Auth`, `JWT`, `JWTAuth`, `AuthRequired`, `AuthMiddleware`, `MiddlewareAuth` or `RequireAuth`

If that guesses wrong for your code, list the exact names yourself. Matching is case-insensitive, and the list replaces the heuristic completely. Middleware named in [`security_schemes`](#declared-security-schemes) always counts as auth, whether or not it's in this list:

```yaml
auth_middleware:
  - requireSession
  - JWTAuth
```

`-v` prints which middleware matched.

### Which scheme is documented

The scheme comes from what the matched middleware's code does, not from its name. Specyl reads the middleware and the project functions it calls, two levels deep:

| The middleware… | Documented as |
|---|---|
| calls `r.BasicAuth()`, or is `gin.BasicAuth` or echo/chi `BasicAuth` | HTTP Basic |
| looks for `Bearer ` in `Authorization` | HTTP Bearer, with `bearerFormat: JWT` if it uses a JWT library |
| looks for another prefix in `Authorization`, e.g. `Token ` | API key in the `Authorization` header, with the prefix noted |
| reads another header, e.g. `X-API-Key` | API key in that header |
| reads a query parameter or cookie | API key in that query parameter or cookie |
| accepts several of the above | one scheme for each, listed as alternatives |
| lives outside the project, so its code can't be read | HTTP Bearer |

OAuth2 and OpenID Connect are never inferred. A resource server only ever sees the access token, and the authorization and token URLs those schemes need aren't in your code. Routes guarded by them are documented as Bearer unless you [declare the scheme](#declared-security-schemes).

## Declared security schemes

`security_schemes` names the scheme a middleware enforces, when Specyl can't read it from the code. Each entry maps one or more middleware names to a scheme, and that scheme replaces whatever Specyl would have inferred for those routes:

```yaml
security_schemes:
  - name: OAuth2                      # the name under components/securitySchemes
    type: oauth2                      # oauth2 | openIdConnect | http | apiKey
    middleware: [RequireScope, auth.Required]
    description: Auth0 tenant
    scopes: []                        # scopes every route behind this middleware needs
    flows:                            # oauth2 only; at least one
      authorization_code:
        authorization_url: https://auth.example.com/authorize
        token_url: https://auth.example.com/oauth/token
        refresh_url: ""               # optional
        scopes:
          - {name: "orders:read", description: Read orders}
          - {name: "orders:write", description: Create and change orders}
      client_credentials:
        token_url: https://auth.example.com/oauth/token
        scopes:
          - {name: "orders:read", description: Read orders}
      # password: {token_url: ...}
      # implicit: {authorization_url: ...}

  - name: OIDC
    type: openIdConnect
    middleware: [RequireLogin]
    open_id_connect_url: https://auth.example.com/.well-known/openid-configuration

  - name: PartnerKey
    type: apiKey
    middleware: [partnerOnly]
    in: header                        # header | query | cookie
    param_name: X-Partner-Key

  - name: SessionToken
    type: http
    middleware: [requireSession]
    scheme: bearer
    bearer_format: opaque
```

- **`middleware`** matches any identifier in the middleware expression, case-insensitively: `RequireScope` matches `RequireScope("orders:write")` and `h.auth.RequireScope(...)`. A dotted entry such as `auth.Required` has to match the end of the expression. Each middleware name can belong to only one scheme.
- **Scopes a route needs** are the entry's `scopes`, plus any string argument of the middleware call that is one of the declared scope names. `RequireScope("orders:write")` and `RequireScope(scopeWrite)` with `const scopeWrite = "orders:write"` both add `orders:write`. A string that isn't a declared scope is ignored, never added. When a group and a route both use the same scheme, the route needs both sets of scopes.
- Scope names, URLs and descriptions are written as given. Lists are used instead of maps because config keys are case-insensitive and scope names aren't.
- URLs have to be absolute `http`/`https` URLs. A required scope has to be declared in one of the flows.
- An entry whose middleware isn't found on any route prints a warning, and `--strict` fails on it.

In the Swagger UI, **Authorize** offers every declared flow. For the authorization code and implicit flows, Specyl also writes `oauth2-redirect.html` and `oauth2-redirect.js` next to `index.html`. Add the page's URL (e.g. `http://localhost:8765/oauth2-redirect.html`, or wherever you host the docs) as an allowed callback URL in your identity provider. The login doesn't work when `index.html` is opened from disk, because the provider can't redirect to a `file://` URL.

In Postman, the collection's auth is set to OAuth 2.0 with the first declared flow (authorization code with PKCE, then client credentials, password, implicit) and every scope that flow offers. The client ID, secret and redirect URI are collection variables (`oauthClientId`, `oauthClientSecret`, `oauthRedirectUri`), so they're never written to the file.

## Overlays

Some things can't be read from code, such as a handler that streams a CSV through a helper Specyl can't follow, or a description you want to write by hand. Put those fixes in an [OpenAPI Overlay](https://spec.openapis.org/overlay/v1.0.0.html) file instead of editing the generated spec, so they survive the next run:

```yaml
# specyl.overlay.yaml
overlay: 1.0.0
info: {title: Billing API fixes, version: "1"}
actions:
  - target: $.paths['/exports'].get.responses['200']
    description: CSV export of every invoice
    update:
      description: CSV export
      content:
        text/csv:
          schema: {type: string}
  - target: $.paths['/exports'].get.responses['200'].content['application/json']
    remove: true
  - target: $.paths.*[?(@.operationId == 'deleteInvoice')]
    update: {x-internal: true}
```

```yaml
# .specyl.yaml
overlays:
  - specyl.overlay.yaml
```

- Overlays apply to the OpenAPI document after it's generated, in the order listed, and the Postman collection is rebuilt from the result, so a fix shows up in both formats.
- Paths in the config are relative to the config file and have to stay inside its directory. `--overlay` (repeatable) replaces the configured list for one run and can point anywhere.
- `update` merges into objects, appends to arrays and replaces values. `remove: true` deletes what the target matches.
- Targets use JSONPath: `$`, `.name`, `['name']`, `*`, `[0]`, `..` and filters such as `[?(@.operationId == 'x')]` with `==`, `!=`, `<`, `<=`, `>`, `>=`, `!`, `&&`, `||` and existence checks (`[?(@.deprecated)]`).
- An action that matches nothing prints a warning (the route or schema was probably renamed). `--strict` fails on it.
- An endpoint whose success response couldn't be inferred counts as documented once an overlay gives that response a description or a schema. The coverage line then says `fully documented (N completed by overlays)`.
- Two operations ending up with the same `operationId` is an error.

## Stable schema names

A component is named after its Go type: `User`, or `users.User` when two packages both have a `User`. Renaming a type, or adding a second type with the same name, renames the component, and that renames the class in every generated client. `schema_names` pins the name:

```yaml
schema_names:
  - type: example.com/billing/internal/invoices.Response   # <import path>.<TypeName>
    name: Invoice
```

`specyl generate -v` lists every component with the Go type it came from, in the form this key takes. An entry that no longer matches a documented type prints a warning, and `--strict` fails on it. `specyl diff` reports a renamed or removed component as a warning.

`operationId`s come from handler names. When two handlers would get the same one, the tie is broken in path order rather than registration order, so moving route registrations around doesn't rename operations.

## Error responses

Errors written through a shared helper or middleware often come out as `{}`, because the body is built somewhere Specyl can't follow. If every error in your API has the same shape, declare it once:

```yaml
error_response:
  type: example.com/billing/internal/httperr.Error   # <import path>.<TypeName>
  media_type: application/json                       # default
```

Every 4xx and 5xx response whose body is `{}` then refers to that type. Bodies Specyl did infer are left alone, and responses with no body (`c.AbortWithStatus(404)`) stay bodiless. The type can live in the project or in a dependency. A type that can't be found is an error.

## Monorepos

`specyl generate ./...` documents every module under the current directory: the `use` entries of `go.work` if there is one, otherwise every directory with a `go.mod` (skipping `vendor`, `testdata`, `node_modules` and hidden directories). Each module reads its own `.specyl.yaml`.

- Output goes to the module's configured `output`, or `<module>/docs`. With `-o dir`, each module writes to `dir/<module path>`.
- The browser preview is off.
- A summary lists each module. The exit code is the worst one any module returned, so `specyl generate ./... -y --check --strict` checks a whole monorepo in CI.

## Types from other modules

When a handler uses a type from another module (a shared `dto` module, a `replace`d directory, a `go.work` member, or a vendored package), Specyl finds the package with `go list` and reads its source. It works offline (`GOPROXY=off`), so the module has to be in the module cache or `vendor/` already. If a package can't be read, its types show up as `{}`, and the coverage report names the packages and suggests `go mod download`.

Generic types are expanded for each type argument: `Envelope[User]` becomes the component `Envelope_User`. A type with its own `MarshalJSON` is documented as `{}` with a description saying so, because its JSON shape is whatever that method writes. A type with `MarshalText` is a string.
