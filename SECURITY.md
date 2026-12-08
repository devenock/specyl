# Security Policy

## Supported versions

Fixes go into `main` and ship in the next release. Only the latest release is supported, so please upgrade before reporting:

```bash
go install github.com/devenock/specyl@latest
```

## Reporting a vulnerability

Please report privately through [GitHub's vulnerability reporting](https://github.com/devenock/specyl/security/advisories/new), not in a public issue.

It helps to include:

- what the issue is and what an attacker could do with it
- how to reproduce it. A small Go project that triggers it is ideal, since Specyl's main input is code it didn't write
- the version (`specyl --version`) or commit you tested

We'll acknowledge the report as soon as we can and keep you updated while we work on a fix.

## Scope

Specyl parses Go source. It never builds or runs the project it scans, except for the optional `go vet ./...` pre-flight check. In scope:

- reading or writing files outside the target project, for example through symlinks or `..` paths. All file access goes through `os.Root`
- a config file in a cloned repo making Specyl write somewhere unexpected
- content from the scanned code that ends up executing in the generated Swagger UI or Postman collection
- the local preview server, which binds to `127.0.0.1` and rejects requests with a non-loopback `Host` header
- the `go vet` pre-flight check, which runs the Go toolchain against the target project

Bugs in the project being scanned are out of scope, unless the way Specyl handles them causes one of the problems above.
