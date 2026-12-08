# Specyl

[![CI](https://github.com/devenock/specyl/actions/workflows/ci.yml/badge.svg)](https://github.com/devenock/specyl/actions/workflows/ci.yml)
[![Go Reference](https://pkg.go.dev/badge/github.com/devenock/specyl.svg)](https://pkg.go.dev/github.com/devenock/specyl)
[![Go Report Card](https://goreportcard.com/badge/github.com/devenock/specyl)](https://goreportcard.com/report/github.com/devenock/specyl)
[![Latest release](https://img.shields.io/github/v/release/devenock/specyl)](https://github.com/devenock/specyl/releases)
[![License](https://img.shields.io/github/license/devenock/specyl)](LICENSE)

CLI that scans your Go API and generates **Swagger/OpenAPI** or a **Postman Collection** — no annotations required.

Supports **Gin, Echo, Fiber, Gorilla Mux, Chi** (auto-detected).

---

## Why

The standard way to generate OpenAPI docs for a Go API — [`swaggo/swag`](https://github.com/swaggo/swag) — works by parsing comment annotations you write above every handler:

```go
// @Summary      Show an account
// @Router       /accounts/{id} [get]
// @Param        id   path  int  true  "Account ID"
// @Success      200  {object}  model.Account
func (c *Controller) ShowAccount(ctx *gin.Context) {
```

That's a real, well-established tool, but the annotations are a second source of truth you maintain by hand: add an endpoint and forget the comment block, and the docs silently fall behind the code with no error to catch it.

**Specyl removes that step entirely.** It reads your code as-is — route registrations, handler signatures, request/response structs, binding calls — via Go's own AST parser, the same way `go vet` or `gofmt` do, and builds the OpenAPI/Postman spec from what's actually there. No comments to write, no existing code to touch.

One consequence of that: because there's nothing to keep in sync, docs stay accurate as you build incrementally. Register one handler, generate, ship; add the next one whenever it's ready, generate again — each run reflects exactly what's in the code at that moment, with zero extra steps. (To be precise: every run is a full, fresh scan of the project, not a cached diff of what changed — "incremental" describes the workflow this enables, not an incremental-build engine under the hood.)

"No annotations" only helps if the scanner is actually reliable, so the analyzer is built to degrade honestly rather than guess silently: it resolves route groups, auth middleware, embedded struct fields, query/path parameters, and response bodies across real-world patterns in Gin, Echo, Fiber, Gorilla Mux, and Chi; falls back to generic `net/http`-style detection for anything else; and surfaces ambiguity instead of hiding it — a `.go` file that fails to parse, a framework it can't confidently pick between, or zero endpoints found are all reported explicitly (`-v` for detail) rather than producing a spec that looks complete but silently isn't.

---

## Install

Requires Go 1.26.11 or later.

```bash
go install github.com/devenock/specyl@latest
```

The binary lands in `$(go env GOPATH)/bin` (usually `~/go/bin`). Make sure that directory is on your `PATH`.

Prebuilt binaries for Linux, macOS, and Windows (amd64/arm64) are also published on the
[Releases page](https://github.com/devenock/specyl/releases) for each tagged version.

---

## Generate docs for your project

Run from your Go project root (the directory that has `go.mod`):

```bash
specyl generate
```

This starts an interactive wizard — choose your doc type, output folder, title, and so on.

**Skip the wizard** (CI, scripts, or if you already know what you want):

```bash
specyl generate --no-interactive --type swagger -o ./docs
specyl generate --no-interactive --type postman -o ./docs
```

**Point at a project in another directory:**

```bash
specyl generate /path/to/your-api \
  --no-interactive --type swagger \
  -o /path/to/your-api/docs
```

---

## Output

| Type | Files created |
|------|--------------|
| `swagger` | `openapi.json`, `openapi.yaml`, `index.html` (Swagger UI) |
| `postman` | `collection.json` (Postman Collection v2.1) |

**Swagger** — the Swagger UI opens in your browser automatically after generation (pass `-q` or `--serve=false` to skip this). To reopen it later, open `./docs/index.html` directly in your browser.

**Postman** — open Postman, click **Import** in the sidebar, then drag `collection.json` onto the dialog.

---

## Coverage

What the analyzer actually detects and emits, checked against the code rather than aspirational:

- [x] Routes registered anywhere in the project — groups and sub-routers passed into functions or methods in other packages, struct fields holding routers, chi `Route`/`Mount`/`With`, gorilla `PathPrefix().Subrouter()` and `.Methods()`, Go 1.22 `net/http` patterns (`"GET /items/{id}"`)
- [x] Handlers given as functions, methods (`h.Create`), closures, handler factories (`MakeHandler(svc)`) and wrapper middleware
- [x] Path, query, header and cookie parameters, typed from how they're parsed, in the handler or in a function it passes them to (`strconv.Atoi(c.Query("limit"))` → `integer`, fiber `QueryInt`/`ParamsInt`, gin `DefaultQuery` defaults, `form`/`query` tags on query structs). `Authorization`, `Content-Type` and `Accept` are left to the security scheme and media types, as OpenAPI requires
- [x] Request bodies — the type a handler binds (`ShouldBindJSON`, `Bind`, `BodyParser`, `json.NewDecoder(r.Body).Decode`), including custom `req.bind(c, &model)` helpers, decode helpers that return the value, and handlers that delegate to another function
- [x] Non-JSON request bodies — file uploads as `multipart/form-data` (`FormFile`, `MultipartForm`, `*multipart.FileHeader` struct fields, named by their `form` tags), form posts as `application/x-www-form-urlencoded` (`PostForm`, `FormValue`, `ShouldBindWith(&x, binding.Form)`), and XML/YAML binds (`ShouldBindXML`, `xml.NewDecoder(r.Body)`)
- [x] Responses per status code — `c.JSON(code, …)`, `c.Status(code).JSON(…)`, `c.NoContent`, `echo.NewHTTPError`/`fiber.NewError`, `w.WriteHeader` + `json.NewEncoder(w).Encode`, `http.Error`, go-chi/render, including responses written by helper functions (`respondJSON(w, 201, x)`, `newArticleResponse(a)`)
- [x] Response content types — JSON, XML, YAML, `text/plain` (`c.String`, `SendString`, `http.Error`, `fmt.Fprintf(w, …)`), `text/html`, files and downloads (`c.File`, `SendFile`, `http.ServeFile` → `application/octet-stream`), and raw writes typed by the `Content-Type` the handler set (`w.Header().Set("Content-Type", "text/csv")`)
- [x] Response headers — `w.Header().Set`, gin `c.Header`, echo `c.Response().Header().Set`, fiber `c.Set`, attached only to the responses written after them in the same block (a `Location` set before the `201` isn't claimed for the earlier `400`)
- [x] Reusable schemas under `components/schemas` with `$ref`s (package-qualified names when two packages declare the same type name), map literals typed from their values, unknown shapes left as `{}` rather than guessed
- [x] Struct tags — `json` (name, `omitempty`, `-`, `,string`), `binding`/`validate` (`required`, `oneof`, `min`/`max`/`len`, `gt`/`gte`/`lt`/`lte`, `email`, `url`, `uuid`, …), swag-style `example`, `enums`, `format`
- [x] Enums from typed constants (`type Status string` + `const (…)`)
- [x] Embedded struct fields promoted into the parent schema (including `gorm.Model`)
- [x] Auth schemes, classified from what the auth middleware's code actually checks — HTTP Bearer (with `bearerFormat: JWT` when it uses a JWT library), HTTP Basic, API keys in a header, query parameter or cookie, and custom `Authorization` schemes such as `Token <jwt>`. When the middleware accepts more than one credential (a header *or* an `access_token` query parameter), each is documented as an alternative. Middleware is found by name (`auth`/`jwt`/`apikey`, or your `auth_middleware` list); see [CONFIGURATION.md](docs/CONFIGURATION.md#auth-middleware-detection)
- [x] `operationId`, summary (from the handler name) and description (from the handler's doc comment) on every operation
- [x] Postman: folders per tag, collection-level auth from the most-used scheme (bearer, basic or API key; other schemes set per request, public requests opt out), `:param` path variables, header parameters, form-data/urlencoded bodies with file fields, example request bodies and saved example responses with their headers
- [x] Common external types — `time.Time`, `time.Duration`, `uuid.UUID`, `json.RawMessage`, `json.Number`, `decimal.Decimal`, mongo `ObjectID`, `gorm.DeletedAt` and `database/sql`'s `Null*` types resolve to their real JSON shape (checked against `encoding/json`'s actual output — `sql.NullString` has no custom `MarshalJSON`, so it's really `{"String":...,"Valid":...}`)
- [ ] OAuth2 as its own scheme — protected routes are documented as Bearer, which is what an OAuth2 resource server receives. The authorization/token URLs and scopes an OAuth2 scheme needs aren't in a server's routing code, so this will come as schemes you declare in `.specyl.yaml`
- [ ] Other types from outside the scanned project (a third-party library type not listed above, a separate internal module) are documented as `{}` (any JSON value)

**Nothing is invented.** When something can't be inferred, the spec says so instead of guessing: an operation whose success response couldn't be traced gets a `200` described as "Response shape could not be inferred", and every such endpoint is listed in the coverage report printed after generation:

```
📋 Coverage: 24/26 endpoints fully inferred
   ⚠️  GET /api/v1/export (ExportCSV): success response shape could not be inferred
```

Use `--strict` to turn that report into a failing exit code.

Found a pattern that isn't covered? [Open an issue](https://github.com/devenock/specyl/issues) — new patterns belong in the analyzer, not worked around.

---

## Applying it to your Go project

Your project does not need any changes — the tool reads your existing route definitions.

**Recommended layout:**

```
my-go-api/
├── go.mod
├── main.go
├── handlers/
├── .specyl.yaml   ← optional config (see below)
└── docs/              ← generated output
```

**Optional `Makefile` target** so the whole team runs the same command:

```makefile
docs:
	specyl generate --no-interactive --type swagger -o ./docs
```

**Optional config file** — run `specyl init` inside your project to create `.specyl.yaml`. Commit it so everyone shares the same defaults (output dir, title, framework, etc.). In interactive mode, doc type and framework are skipped entirely once set in the file; title, version, base path, and output directory are still prompted but pre-filled with the file's value — press Enter to accept it. Use `--no-interactive` to skip all prompts and use the file (plus flags/env) as-is.

---

## Key flags

| Flag | What it does |
|------|-------------|
| `-t, --type` | `swagger` or `postman` |
| `-o, --output` | Output directory (default `./docs`) |
| `-f, --framework` | Force framework: `gin` `echo` `fiber` `gorilla` `chi` |
| `-y, --no-interactive` | No prompts — required for CI |
| `--dry-run` | Show what would be generated (and the coverage report) without writing files |
| `--check` | Write nothing; exit `3` if the files in `--output` are missing or out of date — for CI |
| `--strict` | Exit `3` if any endpoint's handler or success response couldn't be inferred |
| `--serve` | Serve the Swagger UI (on the app's own detected port when found, else `8765`) and open it in your browser after generating (default `true`; pass `--serve=false` to skip) |
| `--skip-build-check` | Skip the `go vet ./...` pre-flight check (see below) |
| `--required-by-default` | Mark every struct field required unless it has `json:",omitempty"` (default: only `binding`/`validate:"required"` tags count) |
| `--tags` | Filter endpoints by tag: `users` includes only that tag, `!internal` excludes it (comma-separated, mixable) |

Full reference: `specyl generate --help`

**Keep committed docs in sync (CI):**

```yaml
- run: specyl generate -y --type swagger -o ./docs --check --skip-build-check
```

`--check` renders the docs in memory and compares them byte-for-byte with what's in `./docs`, so a pull request that adds an endpoint without regenerating the docs fails. Exit codes: `0` success · `1` usage/config error · `2` runtime error · `3` `--check` found stale docs or `--strict` found gaps.

---

## Build check

Before analyzing, `generate` runs `go vet ./...` against the target project as a pre-flight check. It's purely advisory — a project that fails it still gets docs generated from whatever the AST parser can recover, but you get a warning up front that the result may be incomplete, rather than silently missing routes with no explanation:

```
⚠️  This project does not currently pass `go vet ./...` —
   generated docs may be incomplete or incorrect.
   Run with -v for details, or pass --skip-build-check to suppress this check.
```

Pass `--skip-build-check` to disable it (e.g. running against a branch mid-refactor in CI). It also skips itself automatically wherever the `go` toolchain isn't on `PATH` — including this project's own Docker runtime image, which ships as a slim `alpine` base with just the compiled binary and no Go toolchain.

---

## Docker

No Go installation needed. Pull the published image:

```bash
docker run --rm \
  -v "$(pwd)":/workspace \
  -w /workspace \
  ghcr.io/devenock/specyl:latest generate --no-interactive --type swagger -o ./docs
```

Or build it yourself from source:

```bash
docker build -t specyl .
docker run --rm \
  -v "$(pwd)":/workspace \
  -w /workspace \
  specyl generate --no-interactive --type swagger -o ./docs
```

The container runs as a non-root user. If the generated files come out owned by
a UID your host user can't write to, add `--user "$(id -u):$(id -g)"` to the
`docker run` command above.

---

## Troubleshooting

**No endpoints found** — pass `--framework` explicitly or run with `-v` (verbose) to see what the analyzer is reading.

**Config not picked up** — ensure `.specyl.yaml` is in the directory you are running the command from, or run `--show-config` to inspect the effective config.

**Prompts appearing in CI** — always pass `-y` (`--no-interactive`) and `--type` in CI pipelines.

Full troubleshooting guide: [docs/TROUBLESHOOTING.md](docs/TROUBLESHOOTING.md)

---

## Contributing

See [CONTRIBUTING.md](CONTRIBUTING.md). MIT licensed.
