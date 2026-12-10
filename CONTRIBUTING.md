# Contributing

Bug reports, missed patterns, doc fixes and code are all welcome. By taking part you agree to the [Code of Conduct](CODE_OF_CONDUCT.md).

## Reporting a missed pattern

When Specyl documents something wrong or misses a route, the most useful report is a small handler or router setup that reproduces it. Include the output you expected, and say which framework and version you use. The bug is almost always in the analyzer, so a minimal example is enough for us to work from.

## Setup

You need Go 1.26.11 or later.

```bash
git clone https://github.com/devenock/specyl.git
cd specyl
make build          # ./bin/specyl
make test
./bin/specyl generate examples/ecommerce-gin -y --type swagger -o /tmp/docs
```

## Layout

| Path | What's there |
|---|---|
| `main.go`, `cmd/` | Cobra commands: `generate` (including `./...` across modules), `diff`, `init`; config loading, overlay path resolution, the coverage report, exit codes, the `git archive` snapshot used by `diff --base`, the Swagger preview server and the Postman import hint |
| `pkg/analyzer/` | Everything that reads the target project: framework detection, the project-wide index, route flow, handler, request, response and auth inference, declared security schemes and `error_response`, generics, types from other modules (`go list`, offline), and the `go vet` pre-flight check |
| `pkg/generator/` | Turns an `APISpec` into OpenAPI (YAML, JSON, Swagger UI) or a Postman collection, applies overlays and the 3.1 upgrade (`document.go`), plus `--check` diffing |
| `pkg/overlay/` | OpenAPI Overlay 1.0 parsing and its JSONPath subset |
| `pkg/oas/` | OpenAPI 3.0 ⇄ 3.1 schema conversion |
| `pkg/diff/` | `specyl diff`: compares two OpenAPI documents and classifies each change |
| `pkg/models/` | The `APISpec` types shared by the analyzer and generators |
| `pkg/config/` | Config validation, including the output-path guard |
| `internal/projectfs/` | Reads and writes confined to a directory through `os.Root` |
| `internal/annotations/` | `--write-annotations` |
| `internal/prompt/` | Interactive prompts |
| `examples/` | Five sample APIs, one per framework, that double as golden-test fixtures |
| `docs/`, `web/` | User docs and the GitHub Pages site |

## Tests

- `go test ./...` runs everything. CI also runs with `-race`.
- `pkg/generator/golden_test.go` generates docs for every project in `examples/` and compares the result with `pkg/generator/testdata/golden/`. If you change the output on purpose, regenerate the goldens and review the diff as part of your change:

  ```bash
  go test ./pkg/generator -run Golden -update
  ```

- To teach the analyzer a new pattern, add a test with a small inline project next to the existing ones in `pkg/analyzer`. If the pattern is common, also add it to one of the examples.

## Before opening a pull request

CI runs these, so running them locally saves a round trip:

```bash
gofmt -l cmd pkg internal main.go
go vet ./...
go test -race ./...
golangci-lint run                                   # v2.13.2
gosec -exclude=G204,G301,G304,G306 ./...
govulncheck ./...
```

Keep pull requests focused, and explain what changed and why. For larger changes, open an issue first so we can agree on the approach.

## Style

- Standard `gofmt` Go.
- Exported identifiers get a doc comment.
- Write other comments only to explain why, not to restate what the code does.
- Specyl doesn't guess. If something can't be inferred, leave it unknown and report it in the coverage report rather than inventing a plausible value.

## Releases

Every merge to `main` that passes CI gets a new patch tag (`auto-release.yml`). The tag triggers GoReleaser (`release.yml`), which publishes binaries, and `docker.yml`, which publishes the image. For a minor or major bump, push the tag yourself before merging. `goreleaser release --snapshot --clean` tests a release locally.
