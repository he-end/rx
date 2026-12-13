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
- `Tree` is safe for concurrent use. `Lookup` can run in parallel with
  `Add` and `Set`.
- `router` setup works differently. Register every route and middleware in one
  goroutine, then serve. The first `ServeHTTP` call closes registration.
- Optional ASCII case-insensitive matching. Trailing slashes are significant;
  the `router` package redirects between the two forms like Gin.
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
  not contain empty segments (`//`), ASCII control characters, or backslashes.
  Exact `.` and `..` segments are rejected; names such as `.well-known` and
  `file.txt` remain valid.
- Trailing slashes are significant in `Tree`: `/users` and `/users/` are
  separate patterns, and `/users/*rest` does not match `/users`. The `router`
  package adds Gin-style redirects between the two forms.
- Lookup never panics. Invalid patterns, wildcard name conflicts
  (`/u/:id` vs `/u/:name`), overlapping `:param` / `*catchAll`, and patterns that
  capture the same wildcard name twice (`/orgs/:id/users/:id`, including
  case-only differences such as `/:id/:ID`) panic at registration time.
  Duplicate patterns panic in `Add`; `Set` replaces the value.

## API

```go
tree := rx.New[any](rx.WithCaseInsensitive())

tree.TryAdd("/users/:id", v) // returns error
tree.Add("/users/:id", v)    // panics on invalid/conflicting/duplicate patterns
tree.TrySet("/users/:id", v) // insert or replace, returns error
tree.Set("/users/:id", v)    // insert or replace, panics on invalid/conflicting patterns

tree.Walk(func(pattern string, v any) bool {
	return true // return false to stop early
})

m, ok := tree.Lookup("/users/42")
// m.Value, m.Params, m.Pattern

var buf rx.Params
m, ok = tree.LookupInto("/users/42", &buf)
// LookupInto reuses buf's backing slice. After a miss or a static match, buf
// is empty. A nil dst behaves like Lookup.

_ = tree.CanAdd("/users/:id/posts")
// CanAdd reports whether a pattern can be added, without changing the tree.
```

`Params` is a small ordered slice, not a map:

```go
m.Params.Get("id")          // "" when absent
m.Params.Lookup("id")       // (value, ok)
m.Params.Has("id")
m.Params.List()             // []Param{{Key, Value}}; borrowed, do not modify
m.Params.Range(func(key, value string) bool { return true })
for key, value := range m.Params.All() {
	_, _ = key, value // iterate without exposing the backing slice
}
m.Params.Map()              // map[string]string, nil when empty
m.Params.Clone()            // copy that stays valid after ServeHTTP returns
m.Params.Len()              // number of captured wildcards
```

Prefer `Range` or `All` when iterating: unlike `List`, they never hand out the
backing slice, so callers cannot corrupt the `Params` seen by later middleware,
and the yielded strings stay valid after `ServeHTTP` returns.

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
- Returns `405` with an `Allow` header when the path exists under another
  method (unless `WithoutAllowHeader()` is set).
- Redirects between `/users` and `/users/` when only the other form is
  registered, using `301` for GET and `307` for other methods (Gin-style
  `RedirectTrailingSlash`). The redirect happens only when the requested
  method matches the other form; paths ending in an empty segment such as
  `//` or `/a//` are never treated as trailing-slash variants. Disable it with
  `WithoutTrailingSlashRedirect()`.
- Falls back to the GET handler for HEAD requests unless disabled. The fallback
  runs the GET handler through a body-discarding writer, so middleware and
  custom writers upstream never see the body; headers and status still come
  from the GET handler. The writer delegates `http.Flusher`, `io.ReaderFrom`,
  `http.Hijacker`, and `http.Pusher` to the underlying writer, so handlers
  that type-assert those interfaces directly behave as they do for an explicit
  `HEAD` handler. Register an explicit `HEAD` route to control the body
  written to a raw `httptest.ResponseRecorder`.
- Automatic OPTIONS (`204` plus `Allow`) is opt-in via `WithAutoOptions()`.
  By default an OPTIONS request to a path that exists under another method
  falls through to the 405 handler.
- Wildcards are available with both `req.PathValue("id")` and
  `rx.ParamsFromContext(req.Context())`.
- Params read from a request context are valid only until that request's
  `ServeHTTP` call returns. The router reuses their backing storage, so do not
  retain `rx.Params`, its `List()` slice, or the request context for a goroutine
  that may outlive the handler. Copy the needed string values before starting
  the goroutine, or call `router.DetachContext(req.Context())` while handling
  the request and pass the returned context to the goroutine. `DetachContext`
  clones route params and pattern and removes the request's cancellation and
  deadline; see its GoDoc. Use `Params.Range` or `Params.All` instead of
  `Params.List` when iterating, since they never expose the backing slice.
- The matched route pattern (e.g. `"/users/:id"`) is set on `req.Pattern` and
  in context via `rx.PatternFromContext(req.Context())`, so metrics and
  logging middleware can read the route template directly.
- Request URL paths are cleaned before route matching (`..`, `.`, `//` are
  resolved while preserving a single trailing slash). A non-canonical path
  receives a `308` redirect to the cleaned path (query preserved) instead of
  being routed directly, so reverse proxies and pre-routing ACLs that inspect
  the raw path stay in sync with the route that would run. Cleaning does not
  consult the route tables: the `308` is sent even when the cleaned path is
  unregistered, and the follow-up request then receives the normal 404/405
  response. Paths containing ASCII control characters or backslashes are
  rejected with `400`. Disable cleaning (the safety check still applies) with
  `WithoutPathCleaning()`.
- Canonicalization is an HTTP-layer concern, so clients that do not follow
  redirects (`curl` without `-L`, `fetch` with `redirect: "manual"`) see the
  `3xx` response itself instead of the routed handler. With only
  `GET /users/:id` registered, `/users//1//` yields `308 /users/1/`, then
  `301 /users/1`, then `200`; without that route, it yields `308 /users/1/`
  followed by `404`.
- Middleware registered with `r.Use(...)` runs **post-routing**: it can read
  wildcards and `req.Pattern` for matched routes. It also runs for `404`, `405`,
  and automatic `OPTIONS` responses, with empty `PathValue`/`Params`. It does
  **not** run for path-cleaning redirects, trailing-slash redirects, or
  unsafe-path rejections; wrap the router itself when those responses also need
  CORS, recovery, rate limiting, or access logging.
- Complete router registration and mounting sequentially in one goroutine
  before serving requests concurrently. `Handle`, `Use`, group registration,
  and `Mount` are not thread-safe. After setup, `ServeHTTP` reads the route
  tables and eagerly built middleware chains without router-level locks, so
  concurrent requests are safe. This contract applies to routers and groups;
  it does not change the `Tree` concurrency contract described below. The
  first `ServeHTTP` call closes registration. Any later registration call, on
  the router itself or on a sub-router mounted onto it, panics with
  `*router.ServingStateError` before mutating anything, instead of racing the
  serving reads. Starting an external server alone does not close
  registration. Registration closes when the first request reaches
  `ServeHTTP`.
- Options: `WithNotFound`, `WithMethodNotAllowed`, `WithTreeOptions`,
  `WithAutoOptions`, `WithoutAutoOptions` (deprecated no-op), `WithoutAllowHeader`,
  `WithoutTrailingSlashRedirect`, `WithoutHeadFallback`, `WithoutPathCleaning`.

### URI Handling

`rx.Tree` matches patterns exactly; canonicalization belongs to
`Router.ServeHTTP`, which runs it before route lookup and before any `r.Use`
middleware. With `GET /users/:id` registered:

| Request URI | Response | Follow-up |
| --- | --- | --- |
| `/users/1` | `200` | none |
| `/users/1/` | `301` → `/users/1` | `200` |
| `POST /users/1/`* | `307` → `/users/1` | `200` |
| `/users//1` | `308` → `/users/1` | `200` |
| `/users//1/` | `308` → `/users/1/` | `301` → `/users/1` → `200` |
| `/users/1//` | `308` → `/users/1/` | `301` → `/users/1` → `200` |
| `/admins//2/` (no route) | `308` → `/admins/2/` | `404` |
| `/users/1?page=2` | `200` | none |
| `/users/1/?page=2` | `301` → `/users/1?page=2` | `200` |

\* Requires `POST /users/:id` to be registered too. If only `GET /users/:id`
exists, `POST /users/1/` receives a `404` without a trailing-slash redirect,
because the redirect check uses only the requested method's tree and no method
matches that exact path.

The two steps are independent:

- **Path cleaning (`308`)** resolves `.`, `..`, and `//` while preserving one
  trailing slash. It does not consult the route tables, so the redirect is sent
  even when the cleaned path is unregistered.
- **Trailing-slash canonicalization (`301`/`307`)** adds or removes a single
  trailing slash only when the requested method matches the other form. Empty
  trailing segments (`//`, `/a//`) are never treated as variants.

Set `WithoutPathCleaning()` to match the decoded path without cleaning, or
`WithoutTrailingSlashRedirect()` to let the trailing-slash form fall through to
404/405. Clients that do not follow redirects (`curl` without `-L`, `fetch` with
`redirect: "manual"`) receive the `3xx` response itself.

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
   and redirect before routing. This check does not consult the route tables,
   so an unclean path is redirected even when the cleaned path is
   unregistered. These responses do not run `r.Use` middleware.
2. Look up the request method's tree. For `HEAD`, try an explicit `HEAD` route
   first, then fall back to the `GET` tree unless `WithoutHeadFallback()` was
   set. A fallback match wraps the writer so body writes are counted but
   discarded, matching how `net/http` treats an explicit `HEAD` handler.
3. Within a method tree, path matching prefers a matching static branch over
   `:param`, and `:param` over `*catchAll`. If a preferred branch cannot match
   the rest of the path, matching backtracks to the next branch. Thus a static
   route can win regardless of whether it was registered before or after a
   matching wildcard route.
4. If the requested method has no match, try the same path with a single
   trailing slash added or removed. When that form matches, redirect to it with
   `301` for GET or `307` for other methods (unless
   `WithoutTrailingSlashRedirect()`). The check uses only the requested
   method's tree, so a path that exists solely under another method still
   reaches the 405 handler. Paths ending in an empty segment (`//`, `/a//`) are
   not considered variants, and a redirect is sent only when the alternative
   form matches.
5. On a match, the router sets `req.Pattern`, `Request.PathValue`, and the
   parameter context, then runs global middleware in registration order and
   calls the matched handler.
6. If no route matches the request method, the same global middleware chain
   wraps the 404/405/automatic-OPTIONS terminal. `PathValue` and `Params` are
   empty there, and middleware may short-circuit before the method trees are
   scanned. If the path exists under other methods, the router returns 405 with
   a sorted `Allow` header (unless `WithoutAllowHeader()`) or calls the
   configured 405 handler. An OPTIONS request gets automatic 204 plus `Allow`
   only when `WithAutoOptions()` is set, unless an explicit OPTIONS route
   matched in step 2. Otherwise the router calls the configured not-found
   handler or returns 404. Path-cleaning redirects, unsafe-path rejections, and
   trailing-slash redirects from steps 1 and 4 still run before the chain.

#### Groups: registration and middleware order

A `Group` is a registration helper, not a separate request dispatcher. Its
routes are joined with the group's prefix and inserted into the owning router's
method trees. For example, `r.Group("/api").GET("/users/:id", h)` registers
`GET /api/users/:id` in the same tree that `r.GET` uses.

Group prefixes must be empty or absolute paths beginning with `/`. A single
trailing slash is allowed; empty interior segments, query/fragment text,
backslashes, control characters, and exact `.`/`..` segments are rejected when
the group is created. A prefix that ends in a catch-all segment, such as
`/api/*rest`, is also rejected at creation. A catch-all consumes the rest of
the route, so no joined route could follow it. Register a catch-all route on
the parent router or group instead. A non-empty route pattern inside a
prefixed group may be relative (for example `r.Group("/api").GET("users", h)`);
the joined route is
validated before registration. HTTP methods must be non-empty HTTP token
characters (RFC 9110); custom methods such as `PURGE` are supported.

1. `r.Group(prefix, mw...)` creates a group with the joined prefix and a copy of
   the middleware passed to it. `g.Group(prefix, mw...)` joins another prefix
   and copies the parent group's current middleware followed by the new
   middleware.
2. `g.Use(mw...)` appends middleware for routes and sub-groups registered
   afterward. It must be called before any route registration, sub-group
   creation, or mount on `g`: those operations seal the group's middleware
   snapshot, and a later `Use` panics with `*router.GroupStateError` instead of
   silently applying to only some routes. `Use` with no non-nil middleware is a
   no-op and does not panic.
3. `g.Handle` joins the prefix to the route pattern, then wraps the handler with
   the group's middleware. Middleware executes in registration order, followed
   by the route handler. For nested groups, inherited middleware runs before
   middleware added by the inner group.
4. When the owning router receives a matching request, its `r.Use` chain runs
   first, followed by the route's group middleware from outer group to inner
   group, then the handler. Route priority is still determined by the radix
   tree rules above, not by group creation or registration order. Group
   middleware is attached to concrete routes, so it runs only when a route
   matches; unmatched 404/405/OPTIONS responses run `r.Use` only.

For a mounted sub-router, the receiving router's global middleware runs first,
then middleware on the destination group used for the mount, then the mounted
router's global middleware, then middleware attached to the source route's
groups, and finally the handler. Mounting propagates routes into the receiving
router during setup; it does not add a separate runtime priority tier.
Mounting the same sub-router at the same prefix twice panics with
`*router.DuplicateMountError`; a silent no-op would drop the second group's
middleware. Self-mount (`g.Mount` where `g` belongs to the same router) is a
one-time snapshot: routes registered after it are not propagated.

Mounted routes live in the receiving router's trees and are served with its
options. A sub-router that explicitly sets an option the receiving router does
not match panics with `*router.MountOptionError` instead of silently losing that
configuration. The checked options are `WithAutoOptions`, `WithoutAllowHeader`,
`WithoutHeadFallback`, `WithoutPathCleaning`,
`WithoutTrailingSlashRedirect`, `WithTreeOptions`, `WithNotFound`, and
`WithMethodNotAllowed`. Options left at their defaults on the sub-router adopt
the receiving router's behavior.

### Grouping, Mounting, and Bulk Routes

- **Prefix & middleware groups:** `r.Group("/api", mw...)`, `g.Group("/v1", mw...)`,
  `r.With(mw...)` / `g.With(mw...)` (middleware-only group with no path prefix),
  and `g.Use(mw...)` (must precede routes, sub-groups, and mounts on `g`; a late
  call panics). Group middleware runs post-routing after `Router.Use`.
- **Live sub-router mount:** `r.Mount("/api", sub)` and `g.Mount(sub)` propagate
  existing and subsequently registered routes on `sub` (along with `sub.Use`
  middleware) into the parent router, keeping `req.PathValue` and `req.Pattern`
  available in parent middleware. The parent's options decide request behavior;
  a sub-router that explicitly configures a conflicting option panics with
  `*router.MountOptionError`. Mount and any later setup registration must
  finish before the first request reaches `ServeHTTP`. After that, registration
  calls panic with `*router.ServingStateError` (see above). Mount paths may converge on a
  shared ancestor (a diamond) as long as the resulting patterns there do not
  conflict; a conflicting live registration panics before any router in the
  graph is mutated.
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
- Trailing slashes are significant in `rx.Tree`: `/users/` and `/users` are
  different patterns, `/files/*path` does not match `/files`, and a catch-all
  captures trailing slashes verbatim (`/files/a/` gives `path="/a/"`). The
  `router` package canonicalizes requests Gin-style by redirecting to the
  registered form (301 for GET, 307 otherwise) when the requested method
  matches only the other form; paths with empty trailing segments such as `//`
  are never collapsed into `/`.
- In `router.Router`, path cleaning is active by default. If the request path
  is not canonical (`.`, `..`, or `//`), the router answers with
  `308 Permanent Redirect` to the cleaned URL, preserving the query string;
  `req.URL.Path` itself is not mutated. Cleaning happens before lookup and does
  not depend on whether the cleaned path is registered, so an unregistered
  path is still redirected once and then answered with 404/405. Paths
  containing ASCII control characters (`0x00`-`0x1F`, `0x7F`) or backslashes
  are always rejected with `400 Bad Request`. Pass
  `router.WithoutPathCleaning()` if you need raw uncleaned path matching;
  routing then uses the raw path, `//`/`.`/`..` are matched literally, and only
  trailing-slash canonicalization (which never collapses `//`) can redirect.
- Routing matches on the decoded `req.URL.Path` (like Gin/httprouter), so an
  escaped slash (`%2F`) inside a segment acts as a path separator:
  `/a/b%2fc` routes exactly like `/a/b/c`, and a `:param` never captures a
  literal `/`. This differs from `http.ServeMux`, which matches per escaped
  segment. Proxies in front of the router should decode `%2F` consistently
  or reject it, so their ACLs see the path the router routes on.
- A `Tree` must not be copied after first use (it contains a mutex).
- `Tree` registration is normally done at startup. The internal `RWMutex`
  nevertheless makes concurrent `Lookup` and `Add`/`Set` calls safe.
- `Router` and `Group` do not synchronize registration. Build the complete
  route and middleware configuration in a single goroutine before serving
  concurrently. Once setup is complete, router serving is read-only; multiple
  requests can share the same router safely. The first `ServeHTTP` call closes
  registration, so later registration calls panic with
  `*router.ServingStateError` instead of racing the serving reads.

## Performance

Go 1.27.4, AMD Ryzen 7 5825U, Linux/amd64 (median of five runs,
`go test -run=^$ -bench=. -benchmem -count=5 . ./router`, 2026-12-13):

| Benchmark | Time | Allocs |
| --- | --- | --- |
| Static lookup, 100 routes (`Tree`) | ~74 ns/op | 0 |
| `map[string]string` lookup, 100 keys | ~10 ns/op | 0 |
| Param route (`Tree`) | ~80 ns/op | 1 |
| Catch-all route (`Tree`) | ~106 ns/op | 2 |
| Backtracking (static vs param, `Tree`) | ~59 ns/op | 0 |
| Parallel static lookup (`Tree`) | ~42 ns/op | 0 |
| Deep static path (40 segments, `Tree`) | ~43 ns/op | 0 |
| Walk, 100 routes (`Tree`) | ~3285 ns/op | 8 |
| `Router.ServeHTTP` static route | ~293 ns/op | 3 |
| `Router.ServeHTTP` param route | ~517 ns/op | 7 |
| `Router.ServeHTTP` unclean path (`..`, `//`) | ~457 ns/op | 5 |
| `Router.ServeHTTP` group + middleware (param) | ~528 ns/op | 7 |
| `Router.ServeHTTP` mounted sub-router + middleware (param) | ~693 ns/op | 9 |
| `Router.ServeHTTP` not found | ~343 ns/op | 3 |
| `Router.ServeHTTP` not found + middleware | ~506 ns/op | 5 |
| `Router.ServeHTTP` method not allowed | ~441 ns/op | 5 |
| `Router.ServeHTTP` automatic OPTIONS | ~524 ns/op | 5 |

The tree pays a small constant cost for wildcard support and internal locking;
a plain map remains faster when every route is static and exact. The router
benchmarks include request/context setup costs: even a static request allocates
in this toolchain, and parameter capture, middleware, and path normalization add
further allocations. Re-run these benchmarks on the Go version and hardware
used by your application before comparing absolute timings.

## Roadmap

- `Remove`, `Clone`, `Len`.
- Regex-constrained params.
- Redirect helpers for fixed paths (case and extra-slash canonicalization).

## Development

```sh
go test ./...
go test -race ./...
go test -run=^$ -fuzz=FuzzTryAddAndLookup -fuzztime=10s .
go test -run=^$ -fuzz=FuzzStaticEquivalence -fuzztime=10s .
go test -run=^$ -fuzz=FuzzOptionsAndSet -fuzztime=10s .
go vet ./...
gofmt -l .
```
