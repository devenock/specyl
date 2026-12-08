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

## `specyl: command not found`

`go install` puts the binary in `$(go env GOPATH)/bin`, which isn't on your `PATH`:

```bash
echo 'export PATH="$PATH:$(go env GOPATH)/bin"' >> ~/.zshrc   # or ~/.bashrc
source ~/.zshrc
specyl --version
```

## No endpoints found

When nothing is found, Specyl prints a warning naming the framework it used. The usual causes are:

- **Wrong directory.** Run from the folder that has `go.mod`, or pass the path: `specyl generate ./services/api`.
- **Framework not detected.** The framework has to be a direct dependency in `go.mod`. Set it with `--framework gin` (or `echo`, `fiber`, `gorilla`, `chi`).
- **Routes live in an excluded directory.** `vendor`, `node_modules`, `.git`, `test` and `tests` are skipped by default. Note that a custom `--exclude` list replaces the defaults.
- **Unusual registration.** If routes are built in a way Specyl can't follow, please [open an issue](https://github.com/devenock/specyl/issues) with a small example.

Use `--dry-run -v` to look at the result without writing anything.

## Multiple frameworks detected in go.mod

More than one supported router is a direct dependency, for example during a migration. Specyl won't pick one for you. Pass `--framework`, or set `framework:` in `.specyl.yaml`. Dependencies marked `// indirect` don't count.

## Response shape could not be inferred

When Specyl can't trace what a handler writes on success, that operation gets a `200` response with this description and an untyped body. The endpoint also appears in the coverage report. Common causes:

- the response is written through an interface or a function value that's only known at run time
- the response type comes from another module, so it shows up as `{}`
- the handler streams data (`c.Stream`, SSE, websockets)

Add `--strict` to fail CI whenever this happens.

## A route is missing its auth, or has auth it shouldn't

Auth is detected from middleware names. `-v` lists which names matched. If the heuristic is wrong for your project, for example `AuthorMiddleware` matches or `requireSession` doesn't, list the exact names in `auth_middleware`. See [Auth middleware](CONFIGURATION.md#auth-middleware).

If the scheme itself is wrong (say, Bearer instead of an API key), check that the middleware's code is in the scanned project. Middleware from a third-party package can't be read, so Specyl falls back to Bearer.

## This project does not currently pass go vet

Specyl runs `go vet ./...` before scanning. This only warns: docs are still generated, but a project that doesn't build may come out incomplete. `-v` shows the vet output. Use `--skip-build-check` to skip the check, for example on a branch that's mid-refactor.

## N file(s) could not be parsed

Those files have syntax errors, so anything declared in them is missing from the output. `-v` lists them. Either fix them, or add their directory to `exclude` if they're templates or fixtures on purpose.

## The config file is ignored

- `.specyl.yaml` must be in the directory you run from. Otherwise pass `--config path/to/file`.
- Multi-word keys use underscores: `base_path`, `auth_middleware`, `required_by_default`.
- Environment variables need the `SPECYL_` prefix, e.g. `SPECYL_OUTPUT=./api-docs`.
- `specyl generate --show-config` prints exactly what was loaded.

## CI hangs or asks for input

Pass `-y` and a `--type` (or set `type:` in the config file):

```bash
specyl generate -y --type swagger
```

Specyl doesn't prompt when stdin isn't a terminal, and doesn't start the Swagger preview when stdout isn't one.

## --check fails right after generating

`--check` compares files byte for byte, so it has to run with the same settings that generated them: the same `--output`, `--type`, `--title`, `--base-path`, `--tags` and config file. Run `specyl generate` locally with those settings and commit the result.

Exit code `3` means `--check` or `--strict` failed. `1` is a usage or config error, and `2` is a runtime error.

## Output directory errors

If `output` comes from the config file or an environment variable and points outside the current directory, Specyl refuses to write there. This stops a config file from a repo you cloned writing files elsewhere on your machine. To write outside the project, pass the path explicitly with `-o`.
