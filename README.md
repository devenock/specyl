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
- [Fixing what it can't infer](#fixing-what-it-cant-infer)
- [Reviewing API changes](#reviewing-api-changes)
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
specyl generate ./... -y                          # every module in a monorepo or go.work
specyl diff --base origin/main                    # what changed in the API, and is it breaking?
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
| `-y, --no-interactive` | Never prompt; use flags, env and config only. Writes Swagger if no type is set |
| `-f, --framework` | `gin`, `echo`, `fiber`, `gorilla` or `chi`, when auto-detection can't decide |
| `--check` | Write nothing; exit `3` if the files in `--output` are missing or out of date |
| `--strict` | Exit `3` if no endpoints were found, if any endpoint's handler or success response couldn't be inferred, or if an overlay action, `schema_names` or `security_schemes` entry matches nothing |
| `--dry-run` | Print what would be generated, including coverage, without writing |
| `--tags` | Keep only these tags (`users`) or drop them (`!internal`), comma-separated |
| `--exclude` | Directories to skip: a name (`fixtures`) matches anywhere, a path (`internal/legacy`) matches from the project root. Replaces the default list: `vendor`, `node_modules`, `.git`, `test`, `tests` |
| `--required-by-default` | Treat every field without `omitempty` as required, not just those tagged `required` |
| `--overlay` | Apply an [OpenAPI Overlay](docs/CONFIGURATION.md#overlays) file to the output (repeatable) |
| `--openapi-version` | `3.0` (default) or `3.1` |
| `--source-locations` | Add `x-specyl-source` (route and handler `file:line`) to every operation |
| `--title`, `--version`, `--description`, `--base-path` | Spec metadata. The title defaults to the `go.mod` module name |
| `--force` | Overwrite files in `--output` that Specyl didn't create. Without it, Specyl refuses to replace an `index.html`, `openapi.*` or `collection.json` it didn't write |
| `--serve` | Preview the Swagger UI after generating (default `true`) |
| `--write-annotations` | Only for moving from Specyl to swag: writes swag-style `// @...` comments above each named handler. Specyl never reads them. Routes with inline handlers are listed, since swag can't annotate them |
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
- Path, query, header and cookie parameters, typed by how the code parses them. For example, `strconv.Atoi(c.Query("limit"))` gives an `integer`. The same applies when the value is passed to another function in the project, or read inside a helper such as `util.GetPage(c)`
- fiber `QueryInt`/`ParamsInt`, gin `DefaultQuery` defaults, and `form`/`query` tags on structs
- `Authorization`, `Content-Type` and `Accept` are left out, because OpenAPI describes them through security schemes and media types

**Request bodies**
- Whatever the handler binds: `ShouldBindJSON`, `Bind`, `BodyParser`, `json.NewDecoder(r.Body).Decode`
- Project helpers such as `req.bind(c, &v)`, and handlers that delegate to another function
- File uploads as `multipart/form-data`, forms as `application/x-www-form-urlencoded`, and XML and YAML bodies

**Responses**
- Every status code a handler can return, from `c.JSON`, `c.Status(...).JSON`, `echo.NewHTTPError`, `fiber.NewError`, `w.WriteHeader` with an encoder, `http.Error`, go-chi/render, and project helpers like `respondJSON(w, 201, x)` or wrapper structs like `appG := app.Gin{C: c}; appG.Response(...)`
- `401`/`403` responses written by a route's auth middleware
- Content type: JSON, XML, YAML, plain text, HTML, files, or whatever `Content-Type` the handler sets before writing
- Response headers (`Location`, `X-Total-Count`, …), attached only to the responses written after them

**Schemas**
- Shared schemas under `components/schemas` with `$ref`s. Names are package-qualified only when two packages use the same type name
- `json`, `binding`/`validate` (`required`, `oneof`, `min`/`max`, `email`, `uuid`, …), `example`, `enums` and `format` tags
- Enums from typed constants, embedded structs (including `gorm.Model`), and map literals typed from their values
- `time.Time`, `uuid.UUID`, `decimal.Decimal`, `json.RawMessage`, mongo `ObjectID`, `gorm.DeletedAt` and `sql.Null*` serialised the way `encoding/json` actually writes them
- Generics, one component per instantiation: `Envelope[User]` becomes `Envelope_User`
- Types from other modules: a shared DTO module, a `replace`d directory, a `go.work` member or `vendor/`. They're read from source, offline
- Types with their own `MarshalJSON` are marked as custom-encoded instead of being described field by field; `MarshalText` types are strings

**Auth**
- Auth middleware is found by name (`auth`, `jwt`, `apikey`, or your own [`auth_middleware`](docs/CONFIGURATION.md#auth-middleware) list)
- The scheme comes from what that middleware's code checks:
  - Bearer, marked `JWT` when it uses a JWT library
  - Basic
  - an API key in a header, query parameter or cookie
  - a custom `Authorization` prefix such as `Token <jwt>`
- If the middleware accepts more than one credential, each is listed as an alternative
- OAuth2, OpenID Connect or anything else can be [declared in `.specyl.yaml`](docs/CONFIGURATION.md#declared-security-schemes) and mapped to the middleware that enforces it. Required scopes are taken from the middleware's arguments, e.g. `RequireScope("orders:write")`

**Postman**
- Folders per tag and `:param` path variables
- Collection-level auth from the most common scheme
- Form and file bodies, and example requests and responses

**Not yet supported**
- Routers wrapped in a project's own framework (for example, Gitea's) aren't recognised, so their routes aren't found
- Types from a module that isn't downloaded yet show up as `{}`; the coverage report says which, and `go mod download` fixes it

If Specyl misses a pattern your code uses, please [open an issue](https://github.com/devenock/specyl/issues) with a small example.

Speed: about 1 second for a 2,000-endpoint project and 2 seconds for 10,000. See [docs/PERFORMANCE.md](docs/PERFORMANCE.md).

## Fixing what it can't infer

Don't edit the generated files; the next run overwrites them. Instead, put the fix in `.specyl.yaml`:

- **[Overlays](docs/CONFIGURATION.md#overlays)**: OpenAPI Overlay files applied after every run, for anything at all: a response written by a helper Specyl can't follow, hand-written descriptions, extensions. They apply to Postman output too.
- **[`error_response`](docs/CONFIGURATION.md#error-responses)**: one error type for every 4xx/5xx body that came out as `{}`.
- **[`schema_names`](docs/CONFIGURATION.md#stable-schema-names)**: pin component names so a Go rename doesn't rename the type in generated clients.
- **[`security_schemes`](docs/CONFIGURATION.md#declared-security-schemes)**: OAuth2 flows, scopes and anything else that isn't in the code.

`--strict` fails when an overlay action, `schema_names` or `security_schemes` entry no longer matches anything, so fixes don't go stale silently.

## Reviewing API changes

`specyl diff` compares the API in your working tree with another version and sorts every change by who it affects:

```bash
specyl diff --base origin/main               # against a git ref (read with git archive; your checkout isn't touched)
specyl diff --old docs/openapi.json          # against a spec file
specyl diff --base v1.4.0 --format markdown  # for a PR comment; also text (default) and json
```

```
9 breaking, 0 warning, 1 info
❌ breaking GET /api/v1/me › response 200 (application/json): phone: field removed
❌ breaking POST /api/v1/auth/register › request body (application/json): phone: field is now required
…
   info     GET /api/v1/me/sessions: endpoint added
```

- **breaking**: existing clients stop working. Removed endpoints, newly required inputs, removed response fields, narrowed types, new auth or OAuth2 scopes, and so on.
- **warning**: works on the wire, but generated SDKs or strict clients may break. Renamed `operationId`s or schemas, new enum values in responses, removed response headers.
- **info**: everything else.

The exit code is `3` when anything is at least as severe as `--fail-on` (default `breaking`; also `warning`, `info` or `none`). Request and response changes are judged separately: a new optional request field is fine, while the same field disappearing from a response is breaking. A schema Specyl couldn't infer (`{}`) is never compared field by field, so it can't produce false breaking changes; one that becomes known is reported as info.

## Using it in CI

Commit the generated docs, then fail the build when they're out of date or incomplete:

```yaml
- run: go install github.com/devenock/specyl@vX.Y.Z   # a version from the releases page
- run: specyl generate -y --type swagger --check --strict --skip-build-check
```

`--check` renders the docs in memory and compares them byte for byte with `./docs`.

### GitHub Action

The action installs a release binary (verified against the release's checksums) and runs one of three commands:

```yaml
on: pull_request
permissions:
  contents: read
  pull-requests: write          # only for the diff comment
jobs:
  api:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
        with:
          fetch-depth: 0        # diff needs the base branch's history
      - uses: actions/setup-go@v5
        with: {go-version: stable}
      - uses: devenock/specyl@vX.Y.Z
        with:
          command: check        # committed docs are current and complete
      - uses: devenock/specyl@vX.Y.Z
        with:
          command: diff         # comment breaking changes on the PR
          args: --fail-on breaking
```

| Input | Default | |
|---|---|---|
| `command` | `check` | `check` runs `specyl generate -y --check --strict`; `diff` runs `specyl diff --base <base>`; `generate` writes the docs |
| `args` | | Extra arguments, e.g. `--type postman` or `--fail-on warning` |
| `working-directory` | `.` | The directory with `go.mod` |
| `base` | the PR's base branch | Git ref for `diff` |
| `comment` | `true` | Post the `diff` report as one PR comment that later runs update. On PRs from forks the token is read-only, so this only prints a warning; the report is still in the job summary |
| `version` | the action's tag, else latest | Specyl release to install |

Outputs: `breaking` (count) and `report` (path to the Markdown report). The report is also added to the job summary. The `diff` command needs a release that includes `specyl diff`.

`actions/setup-go` is optional, but without Go, types from other modules can't be read and show up as `{}`.

### pre-commit

```yaml
# .pre-commit-config.yaml
repos:
  - repo: https://github.com/devenock/specyl
    rev: vX.Y.Z
    hooks:
      - id: specyl-check      # fail the commit if the docs are stale
      # - id: specyl-generate # or regenerate them; the commit stops so you can stage the result
```

pre-commit builds Specyl with your Go toolchain. The hooks run when `.go` files, `go.mod` or `.specyl.yaml` change.

### go generate

To keep the version pinned in the repository instead of on each machine:

```go
// main.go, next to go.mod
//go:generate go run github.com/devenock/specyl@vX.Y.Z generate -y -q
```

`go generate ./...` then regenerates the docs. Or, with Go 1.24+, add Specyl as a [tool dependency](https://go.dev/doc/modules/managing-dependencies#tools): `go get -tool github.com/devenock/specyl@vX.Y.Z`, then `go tool specyl generate -y`. That puts Specyl's own dependencies in your `go.mod`'s `tool` section; `go run pkg@version` doesn't.

There's no Homebrew formula yet. Use `go install`, a release binary or the Docker image.

Exit codes:

| Code | Meaning |
|---|---|
| `0` | Success |
| `1` | Usage or configuration error |
| `2` | Runtime error |
| `3` | `--check` or `--strict` failed |
| `130` | Interrupted with Ctrl+C |

## Configuration

`specyl init` writes a commented `.specyl.yaml` to the current directory (or `specyl init ./api` to another one) and fills in the framework from `go.mod`. A filled-in file looks like this:

```yaml
type: swagger
output: ./docs
title: Billing API
version: 1.4.0
servers:
  - url: https://api.example.com
auth_middleware:   # optional: exact names, replaces the name heuristic
  - requireSession
overlays:          # optional: fixes applied after every run
  - specyl.overlay.yaml
error_response:    # optional: the body of every 4xx/5xx that couldn't be inferred
  type: example.com/billing/internal/httperr.Error
```

`specyl generate ./api` reads `./api/.specyl.yaml`, and a relative `output` in it is taken from `./api`.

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

On Linux, add `--user "$(id -u):$(id -g)"`. The image runs as a non-root user that doesn't own your folder, so without it Specyl can't write `docs/` (it says so if that happens). Docker Desktop on macOS and Windows maps ownership for you.

The image has no Go toolchain, so the `go vet` pre-flight check is skipped. The browser preview is skipped too; open `docs/index.html` directly, which works offline.

## Troubleshooting

- **`specyl: command not found`**: add `$(go env GOPATH)/bin` to your `PATH`.
- **No endpoints found**: Specyl prints the likely cause, such as a subfolder of the module, a `--tags` filter, or a router it doesn't support yet. `-v` shows which framework was picked and which files were read.
- **Config ignored**: Specyl reads `.specyl.yaml` from the project you pass (or the current directory), or the file given with `--config`. `--show-config` prints what was loaded.

There's more in [docs/TROUBLESHOOTING.md](docs/TROUBLESHOOTING.md).

## Contributing

See [CONTRIBUTING.md](CONTRIBUTING.md). Security issues: [SECURITY.md](SECURITY.md). MIT licensed.
