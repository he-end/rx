# rx

A compressed radix tree for URL path patterns, built as a drop-in replacement for
`map[string]any` route tables in native `net/http`. Wildcard syntax and match
priority follow httprouter.

No third-party dependencies.

## Features

- `:param` (single segment) and `*catchAll` (rest of path) wildcards.
- Static > `:param` > `*catchAll` priority with full backtracking.
- Zero allocations for static lookups.
- Generic `Tree[T]` plus `rx.Map` (`Tree[any]`) for map-style route tables.
- Safe for concurrent reads; registration is serialized internally.
- Optional ASCII case-insensitive matching and trailing-slash normalization.
- Ready-to-use `net/http` router with params in context and `Request.PathValue`.

## Install

```sh
go get github.com/hend/rx
```

## Quick start

```go
package main

import (
	"fmt"

	"github.com/hend/rx"
)

func main() {
	routes := rx.New[string]()
	routes.Add("/users/:id", "user detail")
	routes.Add("/files/*path", "static file")

	m, ok := routes.Lookup("/users/42")
	if ok {
		fmt.Println(m.Value, m.Params.Get("id")) // user detail 42
	}

	f, _ := routes.Lookup("/files/css/app.css")
	fmt.Println(f.Params.Get("path")) // /css/app.css
}
```

Replacing a `map[string]any` route table:

```go
routes := rx.New[any]() // or var routes rx.Map
routes.Add("/health", func() string { return "ok" })
routes.Add("/users/:id", func(id string) string { return "user " + id })

m, ok := routes.Lookup("/users/7")
if ok {
	fn := m.Value.(func(string) string)
	fmt.Println(fn(m.Params.Get("id")))
}
```

## Pattern syntax

| Pattern | Matches | Does not match |
| --- | --- | --- |
| `/users` | `/users` | `/users/`, `/users/1` |
| `/users/:id` | `/users/42` | `/users`, `/users/`, `/users/42/x` |
| `/files/*path` | `/files/a/b` (`path="/a/b"`), `/files/` (`path="/"`) | `/files` |
| `/:a/:b` | `/x/y` | `/x`, `/x/y/z` |
| `/` | `/` | `""`, `users` |

Rules:

- Static segments win over `:param`, which wins over `*catchAll`.
- Matching backtracks: if a static branch fails deeper in the tree, a sibling
  wildcard branch is still tried.
- `:param` must match at least one character and stops at the next `/`.
- `*catchAll` must be the last segment. Its value includes the leading `/`.
- Wildcard names may contain letters, digits, `_`, `-`, and `.`.
- Patterns must start with `/`, must not contain a query or fragment, and must
  not contain empty segments (`//`).
- Lookup never panics. Invalid patterns, wildcard name conflicts
  (`/u/:id` vs `/u/:name`), overlapping `:param` / `*catchAll`, and patterns that
  capture the same wildcard name twice (`/orgs/:id/users/:id`, including
  case-only differences such as `/:id/:ID`) panic at registration time.
  Duplicate patterns panic in `Add`; `Set` replaces the value.

## API

```go
tree := rx.New[any](rx.WithCaseInsensitive(), rx.WithIgnoreTrailingSlash())

tree.TryAdd("/users/:id", v) // returns error
tree.Add("/users/:id", v)    // panics on invalid/conflicting/duplicate patterns
tree.TrySet("/users/:id", v) // insert or replace, returns error
tree.Set("/users/:id", v)    // insert or replace, panics on invalid/conflicting patterns

tree.Walk(func(pattern string, v any) bool {
	return true // return false to stop early
})

m, ok := tree.Lookup("/users/42")
// m.Value, m.Params, m.Pattern
```

`Params` is a small ordered slice, not a map:

```go
m.Params.Get("id")          // "" when absent
m.Params.Lookup("id")       // (value, ok)
m.Params.Has("id")
m.Params.List()             // []Param{{Key, Value}}
m.Params.Map()              // map[string]string, nil when empty
```

`Params` and the matched route pattern can travel through a context:

```go
ctx := rx.WithParams(context.Background(), m.Params)
p := rx.ParamsFromContext(ctx)

ctx = rx.WithPattern(ctx, m.Pattern)
pat := rx.PatternFromContext(ctx)
```

## net/http router

```go
package main

import (
	"fmt"
	"net/http"

	"github.com/hend/rx/router"
)

func main() {
	r := router.New()

	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			w.Header().Set("X-Request-Id", "example")
			next.ServeHTTP(w, req)
		})
	})

	r.GET("/users/:id", func(w http.ResponseWriter, req *http.Request) {
		fmt.Fprintf(w, "user %s", req.PathValue("id"))
	})

	http.ListenAndServe(":8080", r)
}
```

Router behavior:

- Supports arbitrary methods via `Handle`/`HandleFunc` plus shortcuts
  `GET`, `POST`, `PUT`, `PATCH`, `DELETE`, `HEAD`, `OPTIONS`.
- Returns `405` with an `Allow` header when the path exists under another method.
- Falls back to the GET handler for HEAD requests unless disabled.
- Answers OPTIONS automatically with `204` and an `Allow` header unless an
  explicit OPTIONS route exists or the feature is disabled.
- Wildcards are available with both `req.PathValue("id")` and
  `rx.ParamsFromContext(req.Context())`.
- The matched route pattern (e.g. `"/users/:id"`) is set on `req.Pattern` and
  in context via `rx.PatternFromContext(req.Context())`, so metrics and
  logging middleware can read the route template directly.
- Request URL paths are cleaned before route matching (`..`, `.`, `//` are
  resolved while preserving trailing slashes). A non-canonical path receives a
  `308` redirect to the cleaned path (query preserved) instead of being routed
  directly, so reverse proxies and pre-routing ACLs that inspect the raw path
  stay in sync with the route that would run. Paths containing ASCII control
  characters or backslashes are rejected with `400`. Disable cleaning (the
  safety check still applies) with `WithoutPathCleaning()`.
- Middleware registered with `r.Use(...)` runs **post-routing**, so it can read
  wildcards and `req.Pattern`, and it does **not** run for `404`, `405`,
  automatic `OPTIONS`, or path-cleaning redirects. To run middleware for every
  request (such as CORS, panic recovery, rate limiting, or full access logging),
  wrap the router itself: `handler := globalMiddleware(r)`.
- Options: `WithNotFound`, `WithMethodNotAllowed`, `WithTreeOptions`,
  `WithoutAutoOptions`, `WithoutHeadFallback`, `WithoutPathCleaning`.

### Grouping, Mounting, and Bulk Routes

- **Prefix & middleware groups:** `r.Group("/api", mw...)`, `g.Group("/v1", mw...)`,
  `r.With(mw...)` / `g.With(mw...)` (middleware-only group with no path prefix),
  and `g.Use(mw...)` (applies to routes registered afterward on `g`). Group
  middleware runs post-routing after `Router.Use`.
- **Live sub-router mount:** `r.Mount("/api", sub)` and `g.Mount(sub)` propagate
  existing and subsequently registered routes on `sub` (along with `sub.Use`
  middleware) into the parent router, keeping `req.PathValue` and `req.Pattern`
  available in parent middleware.
- **Standalone groups:** `router.NewGroup("/users", mw...)` creates a
  standalone `*Group` that can be attached live to a `*Router` or another
  `*Group` via `AddGroup(groups...)`.
- **Struct-based bulk registration:** `r.AddRoutes(routes...)` and
  `g.AddRoutes(routes...)` accept `router.Route{Method, Pattern, Handler, Middleware}`.

```go
mainAPI := router.New()
users := router.New()
mainAPI.Mount("/api", users) // live: works before or after routes and Use()

mainAPI.Use(authMiddleware) // req.PathValue("id") is available here
users.GET("/users/:id", getUser)

// Standalone group attached to a router or another group:
admin := router.NewGroup("/admin", adminOnly)
admin.GET("/stats", getStats)
mainAPI.Group("/v1").AddGroup(admin)
```

## Behavior notes

- `WithCaseInsensitive` is ASCII-only. Wildcard keys are stored lowercased;
  `Params.Get` first tries an exact match, then an ASCII case-insensitive one.
- `WithIgnoreTrailingSlash` normalizes before matching, so `/users/` and
  `/users` are the same route. It also changes catch-all edges such as
  `/files/`, which becomes `/files`.
- In `router.Router`, path cleaning is active by default. If the request path
  is not canonical (`.`, `..`, or `//`), the router answers with
  `308 Permanent Redirect` to the cleaned URL, preserving the query string;
  `req.URL.Path` itself is not mutated. Paths containing ASCII control
  characters (`0x00`-`0x1F`, `0x7F`) or backslashes are always rejected with
  `400 Bad Request`. Pass `router.WithoutPathCleaning()` if you need raw
  uncleaned path matching; routing then uses the raw path and never redirects.
- A `Tree` must not be copied after first use (it contains a mutex).
- Registration is normally done at startup. The internal `RWMutex` nevertheless
  makes concurrent `Lookup` and `Add`/`Set` calls safe.

## Performance

Go 1.27.4, AMD Ryzen 7 5825U (`go test -run=^$ -bench=. -benchmem . ./router`):

| Benchmark | Time | Allocs |
| --- | --- | --- |
| Static lookup, 100 routes (`Tree`) | ~72 ns/op | 0 |
| `map[string]string` lookup, 100 keys | ~10 ns/op | 0 |
| Param route (`Tree`) | ~76 ns/op | 1 |
| Catch-all route (`Tree`) | ~96 ns/op | 2 |
| Backtracking (static vs param, `Tree`) | ~58 ns/op | 0 |
| Parallel static lookup (`Tree`) | ~39 ns/op | 0 |
| Deep static path (40 segments, `Tree`) | ~39 ns/op | 0 |
| Walk, 100 routes (`Tree`) | ~3173 ns/op | 8 |
| `Router.ServeHTTP` static route | ~101 ns/op | 0 |
| `Router.ServeHTTP` param route | ~297 ns/op | 3 |
| `Router.ServeHTTP` unclean path (`..`, `//`) | ~380 ns/op | 5 |
| `Router.ServeHTTP` group + middleware (param) | ~307 ns/op | 3 |
| `Router.ServeHTTP` mounted sub-router + middleware (param) | ~539 ns/op | 5 |

The tree pays a small constant cost for wildcard support and internal locking;
a plain map remains faster when every route is static and exact. `Router` uses
a zero-allocation fast path for static routes without middleware, while
parameterized, middleware-wrapped, and uncleaned requests allocate for captured
params, `req.WithContext`, and path normalization.

## Roadmap

- `Remove`, `Clone`, `Len`.
- Regex-constrained params.
- Redirect helpers for trailing slashes and fixed paths.

## Development

```sh
go test ./...
go test -race ./...
go test -run=xxx -fuzz=FuzzTryAddAndLookup -fuzztime=10s .
go vet ./...
gofmt -l .
```
