# Performance

Specyl parses source; it doesn't compile or run your code. A run is usually well under a second, and memory grows with the size of the code it reads.

Measured on an Apple M3 Pro (11 cores, 36 GB), Go 1.26, `specyl generate --type swagger --skip-build-check`. Wall-clock time and peak resident memory are from `/usr/bin/time -l`.

| Project | Go files | Lines | Endpoints | Time | Peak memory |
|---|---:|---:|---:|---:|---:|
| Synthetic, 50 packages | 51 | 63k | 2,000 | 0.96 s | 181 MB |
| Synthetic, 200 packages | 201 | 314k | 10,000 | 1.8 s | 794 MB |
| [Gitea](https://github.com/go-gitea/gitea) | 3,247 | 516k | 574 | 1.1 s | 201 MB |
| [golang-gin-realworld-example-app](https://github.com/gothinkster/golang-gin-realworld-example-app) | 22 | 2k | 20 | 0.09 s | n/a |

The synthetic projects come from `largeProject` in `pkg/analyzer/bench_test.go`: gin route groups registered from a router package, handlers that parse path and query parameters, bind a JSON body with validation tags, and return typed structs with enums. Every endpoint in them is fully inferred, so the numbers are for complete output, not a partial scan.

Gitea registers routes through its own wrapper around chi and writes responses through a custom context. Specyl finds its routes but can't trace most of their responses (coverage 3/574), so the Gitea row measures scanning a large codebase, not documenting it.

## What costs what

- **Parsing** every non-test `.go` file is most of the time on real codebases. Excluding directories that hold no HTTP code (`--exclude`) shortens it.
- **`go vet ./...`** runs before scanning unless you pass `--skip-build-check`. On a large project it takes longer than Specyl itself; CI that already vets can skip it.
- **Types from other modules** are read from the module cache the first time a schema needs them, one `go list` call per package (tens of milliseconds each). Nothing is downloaded.
- **Writing YAML** is done per path item and per schema, so memory doesn't grow with the size of the whole document.

## Reproduce

```bash
# analysis only, 2,000 endpoints
go test ./pkg/analyzer -run '^$' -bench Large -benchtime 3x -benchmem

# a real repository
git clone --depth 1 https://github.com/go-gitea/gitea.git /tmp/gitea
cd /tmp/gitea && /usr/bin/time -l specyl generate -y --type swagger --serve=false --skip-build-check -o /tmp/gitea-docs
```

On Linux use `/usr/bin/time -v` and read "Maximum resident set size" (in KB).
