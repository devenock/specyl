# Examples

There is one small API for each supported router. Each is a separate Go module that you can run. They are also Specyl's regression suite: `go test ./pkg/generator -run Golden` generates docs for all five and compares them with `pkg/generator/testdata/golden/`.

| Example | Router | Endpoints | Port |
|---|---|---|---|
| [`ecommerce-gin`](ecommerce-gin/) | Gin | 26 | 8080 |
| [`blog-chi`](blog-chi/) | Chi | 28 | 8081 |
| [`crm-gorilla`](crm-gorilla/) | Gorilla Mux | 25 | 8082 |
| [`bookstore-echo`](bookstore-echo/) | Echo | 8 | 8083 |
| [`inventory-fiber`](inventory-fiber/) | Fiber | 8 | 8084 |

## Generate docs for one

From the repository root:

```bash
go run . generate examples/bookstore-echo -y --type swagger -o /tmp/bookstore-docs
go run . generate examples/blog-chi -y --type postman -o /tmp/blog-postman
```

To run the API itself:

```bash
cd examples/bookstore-echo
go run .
```

## What each one covers

### ecommerce-gin

- Nested `r.Group` calls, with `JWTAuth()` and `AdminOnly()` stacked on different groups
- A public product catalogue next to admin-only writes
- `ShouldBindJSON` request bodies, plus pagination, filter and sort query parameters
- `:id` path parameters, written as `{id}` in the spec

### blog-chi

- `r.Route` nested inside `r.Route`
- Slug paths: `/posts/{slug}` and `/posts/{slug}/comments`
- An authenticated `r.Group` inside a public route block

### crm-gorilla

- Two levels of `PathPrefix().Subrouter()`
- `Methods(http.MethodPost)` constants rather than string literals
- Middleware attached with `Use` on a single subrouter
- `PATCH` on a sub-resource (`/deals/{id}/stage`)
- Regex path parameters (`{id:[0-9]+}`), with the pattern removed in the spec

### bookstore-echo

- Routes registered in another package: `main` passes an `*echo.Group` to `handler.Register`
- Middleware on a single route: `books.POST("", h.CreateBook, jwt)`
- A `req.bind(c, &dto)` helper that binds a DTO different from the stored model
- `newBookResponse(&b)` documented as `bookResponse`, not `Book`
- A `Genre` enum from typed constants, and `validate:"required,max=200"` turned into `required` plus `maxLength`
- A cover upload with `c.FormFile`, documented as `multipart/form-data`
- `Location` and `X-Total-Count` response headers

### inventory-fiber

- Route setup in its own package: `routes.PublicRoutes(app)` and `routes.PrivateRoutes(app)`
- Inline middleware: `route.Post("/items", middleware.JWTProtected(), ...)`
- `fiber.Map` responses typed from their values, so `"item": item` becomes `$ref: Item`
- `c.Status(...).JSON`, `c.SendStatus(204)` and `fiber.NewError(404, ...)`
- `ParamsInt` and `QueryInt`, documented as `integer` parameters
- A CSV export behind an `X-API-Key` middleware, documented as `text/csv` with its own API-key scheme
