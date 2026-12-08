# Specyl

[![CI](https://github.com/devenock/specyl/actions/workflows/ci.yml/badge.svg)](https://github.com/devenock/specyl/actions/workflows/ci.yml)
[![Go Reference](https://pkg.go.dev/badge/github.com/devenock/specyl.svg)](https://pkg.go.dev/github.com/devenock/specyl)
[![Go Report Card](https://goreportcard.com/badge/github.com/devenock/specyl)](https://goreportcard.com/report/github.com/devenock/specyl)
[![Latest release](https://img.shields.io/github/v/release/devenock/specyl)](https://github.com/devenock/specyl/releases)
[![License](https://img.shields.io/github/license/devenock/specyl)](LICENSE)

Specyl reads the source of a Go HTTP API and writes an OpenAPI 3 spec (with Swagger UI) or a Postman collection. You don't add annotations or change your code.

It works with Gin, Echo, Fiber, Gorilla Mux, Chi and plain `net/http`.

```bash
go install github.com/devenock/specyl@latest
cd your-api
specyl generate --no-interactive --type swagger
```

- [Why](#why)
- [Install](#install)
- [Usage](#usage)
- [What it detects](#what-it-detects)
- [Using it in CI](#using-it-in-ci)
- [Configuration](#configuration)
- [Docker](#docker)
- [Troubleshooting](#troubleshooting)

## Why

[swaggo/swag](https://github.com/swaggo/swag) builds a spec from comments you write above each handler:

```go
// @Summary  Show an account
// @Router   /accounts/{id} [get]
// @Param    id  path  int  true  "Account ID"
// @Success  200 {object} model.Account
func (c *Controller) ShowAccount(ctx *gin.Context) {
```

Those comments are a second copy of the API that nothing checks. Add an endpoint, forget the comment, and the docs are wrong without anyone noticing.

Specyl parses the code itself: where routes are registered, which middleware guards them, what each handler binds and writes. When it can't work something out, it says so in the spec and in a coverage report instead of guessing. `--strict` turns those gaps into a failing build.

## Install

Go 1.26.11 or later:

```bash
go install github.com/devenock/specyl@latest
```

The binary goes to `$(go env GOPATH)/bin`, usually `~/go/bin`, which needs to be on your `PATH`.

Prebuilt binaries for Linux, macOS and Windows are on the [releases page](https://github.com/devenock/specyl/releases). There's also a [Docker image](#docker).

## Usage

Run it from the directory that contains `go.mod`:

```bash
specyl generate                                   # asks what to generate
specyl generate -y --type swagger                 # no prompts
specyl generate -y --type postman -o ./api-docs   # Postman, custom output dir
specyl generate ../billing-api -y --type swagger  # another project
```

| `--type` | Files written to `--output` (default `./docs`) |
|---|---|
| `swagger` | `openapi.yaml`, `openapi.json`, and `index.html` with a bundled Swagger UI that works offline |
| `postman` | `collection.json` (Collection v2.1). In Postman, use **Import** and pick the file |

With `swagger`, Specyl then serves the docs on `127.0.0.1` and opens them in your browser. It does this only when run from a terminal. Use `--serve=false` to skip it.

Every run is a full scan, so the output always matches the code as it is now. Each run also prints a coverage line:

```
📋 Coverage: 24/26 endpoints fully inferred
   ⚠️  GET /api/v1/export (ExportCSV): success response shape could not be inferred
```

### Flags

| Flag | |
|---|---|
| `-t, --type` | `swagger` or `postman` |
| `-o, --output` | Output directory (default `./docs`) |
| `-y, --no-interactive` | Never prompt; use flags, env and config only |
| `-f, --framework` | `gin`, `echo`, `fiber`, `gorilla` or `chi`, when auto-detection can't decide |
| `--check` | Write nothing; exit `3` if the files in `--output` are missing or out of date |
| `--strict` | Exit `3` if any endpoint's handler or success response couldn't be inferred |
| `--dry-run` | Print what would be generated, including coverage, without writing |
| `--tags` | Keep only these tags (`users`) or drop them (`!internal`), comma-separated |
| `--exclude` | Directory names to skip. Replaces the default list: `vendor`, `node_modules`, `.git`, `test`, `tests` |
| `--required-by-default` | Treat every field without `omitempty` as required, not just those tagged `required` |
| `--title`, `--version`, `--description`, `--base-path` | Spec metadata. The title defaults to the `go.mod` module name |
| `--serve` | Preview the Swagger UI after generating (default `true`) |
| `--write-annotations` | Also write swag-style `// @...` comments above each handler, if you want to move to swag |
| `--skip-build-check` | Don't run `go vet ./...` first. The check only warns and never blocks generation |
| `--show-config` | Print the merged configuration and exit |
| `-v`, `-q` | More detail, or only errors |

Run `specyl generate --help` for the full list.

## What it detects

**Routes**
- Groups and sub-routers, including ones passed into functions in other packages or stored in struct fields
- chi `Route`/`Mount`/`With`, gorilla `PathPrefix().Subrouter()` and `.Methods()`, and Go 1.22 `net/http` patterns such as `"GET /items/{id}"`
- Handlers written as functions, methods, closures, handler factories or wrapped in middleware

**Parameters**
- Path, query, header and cookie parameters, typed by how the code parses them. For example, `strconv.Atoi(c.Query("limit"))` gives an `integer`. The same applies when the value is passed to another function in the project
- fiber `QueryInt`/`ParamsInt`, gin `DefaultQuery` defaults, and `form`/`query` tags on structs
- `Authorization`, `Content-Type` and `Accept` are left out, because OpenAPI describes them through security schemes and media types

**Request bodies**
- Whatever the handler binds: `ShouldBindJSON`, `Bind`, `BodyParser`, `json.NewDecoder(r.Body).Decode`
- Project helpers such as `req.bind(c, &v)`, and handlers that delegate to another function
- File uploads as `multipart/form-data`, forms as `application/x-www-form-urlencoded`, and XML and YAML bodies

**Responses**
- Every status code a handler can return, from `c.JSON`, `c.Status(...).JSON`, `echo.NewHTTPError`, `fiber.NewError`, `w.WriteHeader` with an encoder, `http.Error`, go-chi/render, and project helpers like `respondJSON(w, 201, x)`
- Content type: JSON, XML, YAML, plain text, HTML, files, or whatever `Content-Type` the handler sets before writing
- Response headers (`Location`, `X-Total-Count`, …), attached only to the responses written after them

**Schemas**
- Shared schemas under `components/schemas` with `$ref`s. Names are package-qualified only when two packages use the same type name
- `json`, `binding`/`validate` (`required`, `oneof`, `min`/`max`, `email`, `uuid`, …), `example`, `enums` and `format` tags
- Enums from typed constants, embedded structs (including `gorm.Model`), and map literals typed from their values
- `time.Time`, `uuid.UUID`, `decimal.Decimal`, `json.RawMessage`, mongo `ObjectID`, `gorm.DeletedAt` and `sql.Null*` serialised the way `encoding/json` actually writes them

**Auth**
- Auth middleware is found by name (`auth`, `jwt`, `apikey`, or your own [`auth_middleware`](docs/CONFIGURATION.md#auth-middleware) list)
- The scheme comes from what that middleware's code checks:
  - Bearer, marked `JWT` when it uses a JWT library
  - Basic
  - an API key in a header, query parameter or cookie
  - a custom `Authorization` prefix such as `Token <jwt>`
- If the middleware accepts more than one credential, each is listed as an alternative

**Postman**
- Folders per tag and `:param` path variables
- Collection-level auth from the most common scheme
- Form and file bodies, and example requests and responses

**Not yet supported**
- OAuth2 as its own scheme. Routes protected by OAuth2 are documented as Bearer, which is what the server receives. The token URLs and scopes OAuth2 needs aren't in the server's code, so they will come from `.specyl.yaml`
- Types from modules outside the scanned project, other than those listed above, show up as `{}`

If Specyl misses a pattern your code uses, please [open an issue](https://github.com/devenock/specyl/issues) with a small example.

## Using it in CI

Commit the generated docs, then fail the build when they're out of date or incomplete:

```yaml
- run: go install github.com/devenock/specyl@latest
- run: specyl generate -y --type swagger --check --strict --skip-build-check
```

`--check` renders the docs in memory and compares them byte for byte with `./docs`.

Exit codes:

| Code | Meaning |
|---|---|
| `0` | Success |
| `1` | Usage or configuration error |
| `2` | Runtime error |
| `3` | `--check` or `--strict` failed |

## Configuration

`specyl init` writes a commented `.specyl.yaml` to the current directory and fills in the framework from `go.mod`:

```yaml
type: swagger
output: ./docs
title: Billing API
version: 1.4.0
servers:
  - url: https://api.example.com
auth_middleware:   # optional: exact names, replaces the name heuristic
  - requireSession
```

Settings are merged in this order, later ones winning:

1. `.specyl.yaml`
2. `SPECYL_*` environment variables
3. Flags

See [docs/CONFIGURATION.md](docs/CONFIGURATION.md) for every key.

## Docker

```bash
docker run --rm -v "$PWD":/workspace -w /workspace \
  ghcr.io/devenock/specyl:latest generate -y --type swagger
```

The image runs as a non-root user. If the files it writes end up with the wrong owner, add `--user "$(id -u):$(id -g)"`. The image has no Go toolchain, so the `go vet` pre-flight check is skipped.

## Troubleshooting

- **`specyl: command not found`**: add `$(go env GOPATH)/bin` to your `PATH`.
- **No endpoints found**: run with `-v` to see which framework was picked and which files were read. Pass `--framework` if detection is wrong.
- **Config ignored**: `.specyl.yaml` has to be in the directory you run from, or passed with `--config`. `--show-config` prints what was loaded.

There's more in [docs/TROUBLESHOOTING.md](docs/TROUBLESHOOTING.md).

## Contributing

See [CONTRIBUTING.md](CONTRIBUTING.md). Security issues: [SECURITY.md](SECURITY.md). MIT licensed.
