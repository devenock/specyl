# Configuration

Specyl reads settings from three places, later ones winning:

1. `.specyl.yaml` in the current directory, or the file given with `--config`
2. Environment variables named `SPECYL_<KEY>`, e.g. `SPECYL_TYPE=postman`
3. Command-line flags

`specyl generate --show-config` prints the merged result and exits.

## The config file

`specyl init` writes a commented starter file to the current directory. It fills in the framework from `go.mod` and won't overwrite an existing file.

```yaml
type: swagger            # swagger | postman
output: ./docs
framework: ""            # gin | echo | fiber | gorilla | chi; empty = detect from go.mod
title: ""                # empty = go.mod module name
version: "1.0.0"
description: ""
base_path: ""            # prefix added to every path, e.g. /api/v1

servers:
  - url: http://localhost:8080
    description: Development server

exclude:                 # directory names, matched exactly; replaces the defaults
  - vendor
  - node_modules
  - .git
  - test
  - tests

auth_middleware:         # optional, see below
  - requireSession
```

Commit the file so your team and CI share the same settings. It never holds secrets.

## Keys

| Config key | Flag | Env var | Default |
|---|---|---|---|
| `type` | `-t, --type` | `SPECYL_TYPE` | none (asked interactively) |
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
| `servers` | none | none | none |
| `auth_middleware` | none | none | name heuristic |

**`exclude`** matches whole directory names, not substrings. Setting it replaces the default list. To keep the defaults, list them alongside your own:

```bash
--exclude vendor,node_modules,.git,test,tests,fixtures
```

**`tags`**: a plain name keeps only endpoints with that tag, and `!name` drops them. You can mix both, e.g. `--tags users,!internal`.

**`required_by_default`**: normally a field is required only when it has a `binding:"required"` or `validate:"required"` tag. With this set, every field without `omitempty` is required.

## Per-run flags

These flags change what a single run does. They aren't meant to be set in the config file.

| Flag | Effect |
|---|---|
| `-y, --no-interactive` | Never prompt. Without `--type` (or `type:` in the config file), the run fails instead of asking |
| `--check` | Write nothing. Render the docs in memory and exit `3` if `--output` is missing them or they differ |
| `--dry-run` | Print the endpoints and coverage report without writing anything |
| `--serve` | After a `swagger` run, serve `--output` on `127.0.0.1` and open it. Specyl uses your app's own port if it finds one in the source, otherwise `8765`. It stops shortly after the page loads. It only runs when stdout is a terminal; use `--serve=false` to turn it off |
| `--write-annotations` | Write swag-style `// @...` comment blocks above handlers declared in the same file as their route, then print the `@securityDefinitions` lines to add to your main package |
| `--skip-build-check` | Skip the `go vet ./...` that runs first. That check only warns and never stops generation. It is skipped anyway when `go` isn't on `PATH` |
| `--show-config` | Print the merged settings and exit |

## Interactive mode

`specyl generate` with no flags asks for the format, framework, title, description, version, base path and output directory. For Swagger, it also asks whether to write swag annotations. Anything already in `.specyl.yaml` becomes the default answer. If `type` and `framework` are set there, Specyl doesn't ask for them.

When stdin isn't a terminal (CI, pipes), Specyl never prompts. It fails with a clear message if `type` is missing.

## Auth middleware

Specyl marks a route as authenticated when middleware on its group or route matches one of these:

- the name contains `auth`, `jwt` or `apikey` (case-insensitive)
- the name is one of `Auth`, `JWT`, `JWTAuth`, `AuthRequired`, `AuthMiddleware`, `MiddlewareAuth` or `RequireAuth`

If that guesses wrong for your code, list the exact names yourself. Matching is case-insensitive, and the list replaces the heuristic completely:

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

OAuth2 is documented as Bearer, because a resource server only ever sees the access token. The authorization and token URLs that an OAuth2 scheme needs aren't in your code. Support for declaring them in `.specyl.yaml` is planned.
