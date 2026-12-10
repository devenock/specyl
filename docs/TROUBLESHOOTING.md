# Troubleshooting

Most problems are easier to see with `-v`. It prints the detected framework, the files read, every endpoint found, which middleware counted as auth, and the full `go vet` output.

- [`specyl: command not found`](#specyl-command-not-found)
- [No endpoints found](#no-endpoints-found)
- [Multiple frameworks detected in go.mod](#multiple-frameworks-detected-in-gomod)
- [Response shape could not be inferred](#response-shape-could-not-be-inferred)
- [A route is missing its auth, or has auth it shouldn't](#a-route-is-missing-its-auth-or-has-auth-it-shouldnt)
- [This project does not currently pass go vet](#this-project-does-not-currently-pass-go-vet)
- [N file(s) could not be parsed](#n-files-could-not-be-parsed)
- [The config file is ignored](#the-config-file-is-ignored)
- [CI hangs or asks for input](#ci-hangs-or-asks-for-input)
- [--check fails right after generating](#--check-fails-right-after-generating)
- [Output directory errors](#output-directory-errors)
- [Output directory already contains files Specyl didn't generate](#output-directory-already-contains-files-specyl-didnt-generate)
- [Permission denied when writing docs in Docker](#permission-denied-when-writing-docs-in-docker)
- [Swagger UI shows "Failed to load API definition"](#swagger-ui-shows-failed-to-load-api-definition)
- [Types from another module show up as `{}`](#types-from-another-module-show-up-as-)
- [overlay … matched nothing](#overlay--matched-nothing)
- [schema_names: … matched no documented type](#schema_names--matched-no-documented-type)
- [security_schemes: … matched no middleware on any route](#security_schemes--matched-no-middleware-on-any-route)
- [error_response: type … not found](#error_response-type--not-found)
- [specyl diff: git ref not found](#specyl-diff-git-ref-not-found)
- [OAuth2 login in Swagger UI doesn't finish](#oauth2-login-in-swagger-ui-doesnt-finish)

## `specyl: command not found`

`go install` puts the binary in `$(go env GOPATH)/bin`, which isn't on your `PATH`:

```bash
echo 'export PATH="$PATH:$(go env GOPATH)/bin"' >> ~/.zshrc   # or ~/.bashrc
source ~/.zshrc
specyl --version
```

## No endpoints found

When nothing is found, Specyl prints the cause it can see: a folder with only nested modules, a subfolder of a module (with the command to run instead), a `--tags` filter that removed everything (with the tags that exist), or a router it doesn't support yet. The usual causes are:

- **Wrong directory.** Run from the folder that has `go.mod`, or pass the path: `specyl generate ./services/api`.
- **Framework not detected.** The framework has to be a direct dependency in `go.mod`. Set it with `--framework gin` (or `echo`, `fiber`, `gorilla`, `chi`).
- **Routes live in an excluded directory.** `vendor`, `node_modules`, `.git`, `test` and `tests` are skipped by default. Note that a custom `--exclude` list replaces the defaults.
- **Unsupported router.** httprouter, ozzo-routing, iris, beego, go-restful, hertz, GoFrame, bunrouter and fasthttp/router aren't supported yet. Specyl names the router it found, and any routes it picks up come from generic matching, so check them.
- **Unusual registration.** If routes are built in a way Specyl can't follow, please [open an issue](https://github.com/devenock/specyl/issues) with a small example.

Use `--dry-run -v` to look at the result without writing anything. With `--strict`, finding no endpoints at all fails the run with exit `3`.

## Multiple frameworks detected in go.mod

More than one supported router is a direct dependency, for example during a migration. Specyl won't pick one for you. Pass `--framework`, or set `framework:` in `.specyl.yaml`. Dependencies marked `// indirect` don't count.

## Response shape could not be inferred

When Specyl can't trace what a handler writes on success, that operation gets a `200` response with this description and an untyped body. The endpoint also appears in the coverage report. Common causes:

- the response is written through an interface or a function value that's only known at run time
- the response type comes from a module that isn't downloaded, so it shows up as `{}` (see [below](#types-from-another-module-show-up-as-))
- the handler streams data (`c.Stream`, SSE, websockets)

Describe the response in an [overlay](CONFIGURATION.md#overlays) and the endpoint counts as documented. If the gap is in error responses that all share one shape, use [`error_response`](CONFIGURATION.md#error-responses). Add `--strict` to fail CI whenever an endpoint is left undocumented.

## A route is missing its auth, or has auth it shouldn't

Auth is detected from middleware names. `-v` lists which names matched. If the heuristic is wrong for your project, for example `AuthorMiddleware` matches or `requireSession` doesn't, list the exact names in `auth_middleware`. See [Auth middleware](CONFIGURATION.md#auth-middleware).

If the scheme itself is wrong (say, Bearer instead of an API key), check that the middleware's code is in the scanned project. Middleware from a third-party package can't be read, so Specyl falls back to Bearer. In that case, or for OAuth2 and OpenID Connect, [declare the scheme](CONFIGURATION.md#declared-security-schemes) and the middleware that enforces it.

## This project does not currently pass go vet

Specyl runs `go vet ./...` before scanning. This only warns: docs are still generated, but a project that doesn't build may come out incomplete. `-v` shows the vet output. Use `--skip-build-check` to skip the check, for example on a branch that's mid-refactor.

## N file(s) could not be parsed

Those files have syntax errors, so anything declared in them is missing from the output. `-v` lists them. Either fix them, or add their directory to `exclude` if they're templates or fixtures on purpose.

## The config file is ignored

- Specyl reads `.specyl.yaml` from the project you pass (`specyl generate ./api` reads `./api/.specyl.yaml`), falling back to the current directory. Otherwise pass `--config path/to/file`.
- An unknown `framework:` value stops the run with an error listing the supported ones.
- Multi-word keys use underscores: `base_path`, `auth_middleware`, `required_by_default`.
- Environment variables need the `SPECYL_` prefix, e.g. `SPECYL_OUTPUT=./api-docs`.
- `specyl generate --show-config` prints exactly what was loaded.

## CI hangs or asks for input

Pass `-y`. Without a `--type` (or `type:` in the config file) that writes Swagger:

```bash
specyl generate -y --type postman
```

Specyl doesn't prompt when stdin isn't a terminal, and doesn't start the Swagger preview when stdout isn't one.

## --check fails right after generating

`--check` compares files byte for byte, so it has to run with the same settings that generated them: the same `--output`, `--type`, `--title`, `--base-path`, `--tags`, overlays and config file. Run `specyl generate` locally with those settings and commit the result.

With `source_locations` on, the docs record line numbers, so any edit that moves a route or handler makes them stale. Regenerate after such changes, or turn the option off.

Exit code `3` means `--check` or `--strict` failed. `1` is a usage or config error, `2` is a runtime error, and `130` means the run was interrupted with Ctrl+C.

## Output directory errors

If `output` comes from the config file or an environment variable and points outside the current directory, Specyl refuses to write there. This stops a config file from a repo you cloned writing files elsewhere on your machine. To write outside the project, pass the path explicitly with `-o`.

## Output directory already contains files Specyl didn't generate

Specyl won't overwrite an `index.html`, `openapi.yaml`/`openapi.json` or `collection.json` that it didn't write, so pointing `-o` at a folder like `./public` can't replace your site's own files. Pick another directory, or pass `--force` if replacing them is what you want. Re-running over Specyl's own output never needs `--force`.

## Permission denied when writing docs in Docker

On Linux the image's non-root user doesn't own the folder you mount. Run it as yourself:

```bash
docker run --rm --user "$(id -u):$(id -g)" -v "$PWD":/workspace -w /workspace \
  ghcr.io/devenock/specyl:latest generate -y --type swagger
```

## Swagger UI shows "Failed to load API definition"

Older versions loaded `openapi.json` with a request, which browsers block for pages opened from disk. Since this version the spec is built into `index.html`, so opening the file directly works in every browser. Regenerate the docs if you still see this error.

## Types from another module show up as `{}`

Specyl reads types from other modules (a shared DTO module, a `replace`d directory, a `go.work` member, `vendor/`) from source, using `go list` offline. If a module isn't in the module cache yet, its types can't be read, and the coverage report says so:

```
   Types from example.com/shared/dto couldn't be read, so they show up as {}. Run `go mod download` and try again.
```

Run `go mod download` (in CI, after `actions/setup-go` and before Specyl). Go has to be on `PATH`; the Docker image has no Go toolchain, so it can only read types inside the project.

## overlay … matched nothing

An overlay action's `target` selected nothing, usually because a route, `operationId` or schema was renamed. The warning names the file and the action's number, counting from 1. Update the target, or remove the action if the fix is no longer needed. `--strict` fails on this, so a fix can't stop applying without anyone noticing.

## schema_names: … matched no documented type

The type in that `schema_names` entry wasn't used by any documented endpoint, often because it was renamed or moved to another package. `specyl generate -v` lists every component with the `<import path>.<TypeName>` it came from; copy the new one into the entry.

## security_schemes: … matched no middleware on any route

None of the entry's `middleware` names appear in a route's middleware, usually because the middleware was renamed. `specyl generate -v` prints every middleware that counted as auth. Matching is by identifier, so for `auth.Required(...)` use `Required` or `auth.Required`.

## error_response: type … not found

The type has to be written as `<import path>.<TypeName>`, e.g. `example.com/billing/internal/httperr.Error`, not a file path or `httperr.Error`. If it lives in another module, that module must be downloaded (`go mod download`). This stops the run with exit code `1`.

## specyl diff: git ref not found

`--base` reads the ref from your local clone. Fetch it first, e.g. `git fetch origin main`, then use `--base origin/main`. In GitHub Actions, check out with `fetch-depth: 0` so the base branch is there. Comparing against a file with `--old docs/openapi.json` needs no git at all.

## OAuth2 login in Swagger UI doesn't finish

For the authorization code and implicit flows, the identity provider sends the browser back to `oauth2-redirect.html` next to `index.html`:

- Serve the docs over HTTP (the `--serve` preview, or wherever you host them). A provider can't redirect to a `file://` page.
- Add that page's full URL, e.g. `http://localhost:8765/oauth2-redirect.html`, to the allowed callback URLs of your OAuth client.
- The flow has to be declared under [`security_schemes`](CONFIGURATION.md#declared-security-schemes); Specyl only writes the redirect page when it is.
