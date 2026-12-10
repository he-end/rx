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
- `Tree` supports concurrent reads and serialized registration. The `router`
  package requires sequential setup before concurrent serving.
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
- Params read from a request context are valid only until that request's
  `ServeHTTP` call returns. The router reuses their backing storage, so do not
  retain `rx.Params`, its `List()` slice, or the request context for a goroutine
  that may outlive the handler. Copy the needed string values before starting
  the goroutine, or call `router.DetachContext(req.Context())` while handling
  the request and pass the returned context to the goroutine. `DetachContext`
  clones route params and pattern and removes the request's cancellation and
  deadline; see its GoDoc.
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
- Complete router registration and mounting sequentially in one goroutine
  before serving requests concurrently. `Handle`, `Use`, group registration,
  and `Mount` are not thread-safe. After setup, `ServeHTTP` reads the route
  tables and eagerly built middleware chains without router-level locks, so
  concurrent requests are safe. This contract applies to routers and groups;
  it does not change the `Tree` concurrency contract described below.
- Options: `WithNotFound`, `WithMethodNotAllowed`, `WithTreeOptions`,
  `WithoutAutoOptions`, `WithoutHeadFallback`, `WithoutPathCleaning`.

### Router Registration and Request Order

Registration order controls middleware order, but it does not determine which
matching route wins. Routes are stored in one radix tree per HTTP method, not
in a list that is searched from first registration to last.

#### Base router: registration

1. `Handle` (and shortcuts such as `GET`) validates the method and handler, then
   inserts the pattern into that method's tree. The router creates each tree
   with `rx.WithoutLocking()`, so finish all registration before serving.
2. The tree stores path segments as static, `:param`, and `*catchAll` branches.
   The tree structure is updated as patterns are added; there is no separate
   first-registered or last-registered route priority.
3. Registering a duplicate pattern or a conflicting wildcard shape panics.
   Use `Set` on a standalone `rx.Tree` when replacing an existing value is
   intended; router registration uses add semantics.
4. Each `r.Use(mw...)` appends non-nil middleware to the global middleware
   sequence. The router rebuilds the handler chain during setup. Middleware
   executes in the order it was passed to `Use`, then the matched route handler.
   For example, `Use(A, B)` runs `A` before `B`.

#### Base router: request dispatch and priority

For each request, the router processes the request in this order:

1. Reject unsafe path characters; then, by default, clean a non-canonical path
   and redirect before routing. These responses do not run `r.Use` middleware.
2. Look up the request method's tree. For `HEAD`, try an explicit `HEAD` route
   first, then fall back to the `GET` tree unless `WithoutHeadFallback()` was
   set.
3. Within a method tree, path matching prefers a matching static branch over
   `:param`, and `:param` over `*catchAll`. If a preferred branch cannot match
   the rest of the path, matching backtracks to the next branch. Thus a static
   route can win regardless of whether it was registered before or after a
   matching wildcard route.
4. On a match, the router sets `req.Pattern`, `Request.PathValue`, and the
   parameter context, then runs global middleware in registration order and
   calls the matched handler. Global middleware is post-routing: it does not
   run for 404, 405, automatic OPTIONS, or path-cleaning redirects.
5. If the path exists only under other methods, the router returns 405 with a
   sorted `Allow` header (or calls the configured 405 handler). An OPTIONS
   request gets automatic 204 plus `Allow` when enabled, unless an explicit
   OPTIONS route matched in step 2. Otherwise the router calls the configured
   not-found handler or returns 404.

#### Groups: registration and middleware order

A `Group` is a registration helper, not a separate request dispatcher. Its
routes are joined with the group's prefix and inserted into the owning router's
method trees. For example, `r.Group("/api").GET("/users/:id", h)` registers
`GET /api/users/:id` in the same tree that `r.GET` uses.

1. `r.Group(prefix, mw...)` creates a group with the joined prefix and a copy of
   the middleware passed to it. `g.Group(prefix, mw...)` joins another prefix
   and copies the parent group's current middleware followed by the new
   middleware.
2. `g.Use(mw...)` appends middleware for routes and sub-groups registered
   afterward. It does not change handlers already registered through `g`.
3. `g.Handle` joins the prefix to the route pattern, then wraps the handler with
   the group's middleware. Middleware executes in registration order, followed
   by the route handler. For nested groups, inherited middleware runs before
   middleware added by the inner group.
4. When the owning router receives a matching request, its `r.Use` chain runs
   first, followed by the route's group middleware from outer group to inner
   group, then the handler. Route priority is still determined by the radix
   tree rules above, not by group creation or registration order.

For a mounted sub-router, the receiving router's global middleware runs first,
then middleware on the destination group used for the mount, then the mounted
router's global middleware, then middleware attached to the source route's
groups, and finally the handler. Mounting propagates routes into the receiving
router during setup; it does not add a separate runtime priority tier.

### Grouping, Mounting, and Bulk Routes

- **Prefix & middleware groups:** `r.Group("/api", mw...)`, `g.Group("/v1", mw...)`,
  `r.With(mw...)` / `g.With(mw...)` (middleware-only group with no path prefix),
  and `g.Use(mw...)` (applies to routes registered afterward on `g`). Group
  middleware runs post-routing after `Router.Use`.
- **Live sub-router mount:** `r.Mount("/api", sub)` and `g.Mount(sub)` propagate
  existing and subsequently registered routes on `sub` (along with `sub.Use`
  middleware) into the parent router, keeping `req.PathValue` and `req.Pattern`
  available in parent middleware. Mount and any later setup registration must
  finish before concurrent serving begins.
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

- `WithCaseInsensitive` is ASCII-only. Wildcard names keep the casing used at
  registration, so `req.PathValue("userID")` matches a pattern registered as
  `/users/:userID`; `Params.Get` first tries an exact match, then an ASCII
  case-insensitive one.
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
- `Tree` registration is normally done at startup. The internal `RWMutex`
  nevertheless makes concurrent `Lookup` and `Add`/`Set` calls safe.
- `Router` and `Group` do not synchronize registration. Build the complete
  route and middleware configuration in a single goroutine before serving
  concurrently. Once setup is complete, router serving is read-only; multiple
  requests can share the same router safely.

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
