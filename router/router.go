// Package router provides a small net/http router backed by rx.
//
// Router dispatches requests by method and resolves httprouter-style
// patterns:
//
//	r := router.New()
//	r.GET("/users/:id", func(w http.ResponseWriter, req *http.Request) {
//		fmt.Fprint(w, req.PathValue("id"))
//	})
//	http.ListenAndServe(":8080", r)
//
// Captured wildcards are available through Request.PathValue and through
// rx.ParamsFromContext. Params in the request context are backed by pooled
// storage and are valid only until ServeHTTP returns. A handler that starts a
// goroutine must copy needed values before returning, or use DetachContext to
// carry cloned params into that goroutine.
//
// Route, middleware, group, and mount setup is not thread-safe. Complete it
// sequentially in one goroutine before serving concurrent HTTP requests. The
// router creates its internal rx.Tree values with rx.WithoutLocking(), so
// serving is read-only and avoids tree locks after setup. For example:
//
//	r := router.New()
//	r.GET("/health", healthHandler) // finish registration first
//	http.ListenAndServe(":8080", r) // requests may then be served concurrently
//
// Do not call Handle, Use, Group registration methods, or Mount while requests
// are being served. The first ServeHTTP call closes registration. Any later
// registration call, on the router itself or on a sub-router mounted onto it,
// panics with *ServingStateError before mutating anything, instead of racing
// the reads ServeHTTP performs on the route tables.
//
// A Group shares a path prefix and can add middleware to its routes:
//
//	r := router.New()
//	api := r.Group("/api", authMiddleware)
//	api.GET("/users/:id", getUser)
//	http.ListenAndServe(":8080", r)
//
// This registers GET /api/users/:id. Group.Use adds middleware for routes
// registered afterward; Group.Group creates a nested prefix.
//
// Global middleware registered with Use runs after route lookup and also wraps
// 404, 405, and automatic OPTIONS responses. Automatic OPTIONS is disabled by
// default; enable it with WithAutoOptions.
//
// By default, request URL paths are cleaned before route matching. A
// non-canonical path ("//admin", "/public/../admin") is answered with a 308
// redirect to the cleaned path instead of being routed directly, regardless of
// whether the cleaned path is registered; paths containing ASCII control
// characters or backslashes are rejected with 400. After an exact lookup
// fails, if the requested method has a route whose path differs only by a
// single trailing slash, the request is redirected to that form: 301 for GET
// and 307 for other methods, like Gin's RedirectTrailingSlash. Redirects do not
// run middleware. See WithoutPathCleaning and WithoutTrailingSlashRedirect.
//
// Matching uses the decoded request path (req.URL.Path), like Gin and
// httprouter: an escaped slash (%2F) inside a segment therefore acts as a
// path separator, so "/a/b%2fc" matches the same routes as "/a/b/c" and a
// :param never captures a literal "/". This differs from net/http's
// ServeMux, which matches per escaped segment. Reverse proxies in front of
// this router should decode %2F consistently or reject it, so their access
// rules see the same path the router routes on.
package router

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"path"
	"reflect"
	"sort"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/yaudahsi/rx"
)

// Middleware wraps an http.Handler.
type Middleware = func(next http.Handler) http.Handler

type routeKey struct{}

// Router is an http.Handler that dispatches requests to handlers registered
// per method and pattern. Route and middleware registration and mounting are
// not thread-safe; complete them sequentially in one goroutine before serving
// concurrent requests. Serving after setup is safe for concurrent requests.
// The first ServeHTTP call closes registration (see ServingStateError).
// The zero value is ready to use with default behavior; prefer New when
// configuring options.
type Router struct {
	trees        map[string]*rx.Tree[http.Handler]
	treeOpts     []rx.Option
	treeOptsSet  bool
	mountTargets []*Group

	// serving is set once ServeHTTP has been entered. Registration entry
	// points check it (and the flags of every router this one is mounted
	// onto) and panic with *ServingStateError instead of racing the reads
	// ServeHTTP performs on the route tables and middleware chain.
	serving atomic.Bool

	chain http.Handler
	mw    []Middleware

	notFound         http.Handler
	methodNotAllowed http.Handler

	autoOptions         bool
	disableAllowHeader  bool
	disableHeadFallback bool
	disablePathCleaning bool
	// disableTrailingSlashRedirect turns off the Gin-style 301/307 redirect
	// that sends "/users/" to "/users" (or vice versa) when only the other form
	// is registered.
	disableTrailingSlashRedirect bool

	// Explicit-option bookkeeping. Mount re-registers the sub-router's routes
	// into this router's trees and serves them with this router's settings, so
	// a sub-router option that cannot be carried over is a mount conflict
	// rather than a silent override. Defaults set by New leave these false.
	autoOptionsSet      bool
	allowHeaderSet      bool
	headFallbackSet     bool
	pathCleaningSet     bool
	trailingSlashSet    bool
	notFoundSet         bool
	methodNotAllowedSet bool
}

var paramsPool = sync.Pool{
	New: func() any { return &rx.Params{} },
}

func putParams(p *rx.Params) {
	p.Reset()
	paramsPool.Put(p)
}

// Option configures a Router created by New.
type Option func(*Router)

// WithNotFound sets the handler used when no route matches the request path.
func WithNotFound(h http.Handler) Option {
	return func(r *Router) {
		r.notFound = h
		r.notFoundSet = true
	}
}

// WithMethodNotAllowed sets the handler used when the path matches a route
// registered for a different method. The Allow header is set unless
// WithoutAllowHeader is used.
func WithMethodNotAllowed(h http.Handler) Option {
	return func(r *Router) {
		r.methodNotAllowed = h
		r.methodNotAllowedSet = true
	}
}

// WithTreeOptions applies opts to every rx.Tree created by the Router.
func WithTreeOptions(opts ...rx.Option) Option {
	return func(r *Router) {
		if len(opts) == 0 {
			return
		}
		r.treeOpts = append(r.treeOpts, opts...)
		r.treeOptsSet = true
	}
}

// WithAutoOptions enables the automatic OPTIONS response: a 204 plus an Allow
// header when the path matches a route registered for another method. It is
// disabled by default so the router does not implicitly advertise the method
// set of a path.
func WithAutoOptions() Option {
	return func(r *Router) {
		r.autoOptions = true
		r.autoOptionsSet = true
	}
}

// WithoutAutoOptions is retained for backward compatibility. Automatic OPTIONS
// responses are now disabled by default, so this option is a no-op.
//
// Deprecated: automatic OPTIONS is opt-in; use WithAutoOptions to enable it.
func WithoutAutoOptions() Option {
	return func(r *Router) {}
}

// WithoutAllowHeader suppresses the Allow header on 405 and automatic OPTIONS
// responses. This is non-standard (RFC 9110 requires Allow on 405) but avoids
// disclosing the set of methods supported by a path.
func WithoutAllowHeader() Option {
	return func(r *Router) {
		r.disableAllowHeader = true
		r.allowHeaderSet = true
	}
}

// WithoutHeadFallback disables serving a GET handler for HEAD requests when no
// HEAD handler exists.
func WithoutHeadFallback() Option {
	return func(r *Router) {
		r.disableHeadFallback = true
		r.headFallbackSet = true
	}
}

// WithoutPathCleaning disables automatic cleaning of request URL paths
// (such as resolving ".", "..", and "//") before route matching. Routing then
// matches the decoded path without cleaning. Empty segments are matched
// literally, or rejected by the tree and handled by a catch-all/404, and the
// trailing-slash redirect never collapses "//". Paths containing ASCII
// control characters or backslashes are still rejected with 400 Bad Request.
func WithoutPathCleaning() Option {
	return func(r *Router) {
		r.disablePathCleaning = true
		r.pathCleaningSet = true
	}
}

// WithoutTrailingSlashRedirect disables the default redirect that canonicalizes
// a request path whose only difference from a registered route is a single
// trailing slash. By default a GET receives 301 and other methods receive 307
// (like Gin's RedirectTrailingSlash); when disabled those requests fall through
// to the 404/405 handlers instead.
func WithoutTrailingSlashRedirect() Option {
	return func(r *Router) {
		r.disableTrailingSlashRedirect = true
		r.trailingSlashSet = true
	}
}

// New returns a Router configured with opts. For matched routes, ServeHTTP
// stores captured wildcards in the request context and Request.PathValue.
// Context params are backed by pooled storage and must not be retained after
// ServeHTTP returns; use DetachContext for asynchronous work.
func New(opts ...Option) *Router {
	r := &Router{}
	for _, opt := range opts {
		if opt != nil {
			opt(r)
		}
	}
	return r
}

// Use appends middleware to the global chain. Middleware runs after routing, so
// it can read wildcards with Request.PathValue or rx.ParamsFromContext. It also
// runs for 404, 405, and automatic OPTIONS responses; PathValue and Params are
// empty for those unmatched responses. Path-cleaning redirects,
// trailing-slash redirects, and unsafe-path rejections happen before the chain
// and do not run middleware. Call Use sequentially during setup, before
// serving starts. Registration is not thread-safe, and Use panics with
// *ServingStateError after the first ServeHTTP call.
func (r *Router) Use(mw ...Middleware) {
	r.assertRegistrationOpen("Use")
	for _, f := range mw {
		if f != nil {
			r.mw = append(r.mw, f)
		}
	}
	if len(r.mw) == 0 {
		r.chain = nil
		return
	}

	var h http.Handler = http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		next, _ := req.Context().Value(routeKey{}).(http.Handler)
		if next == nil {
			http.NotFound(w, req)
			return
		}
		next.ServeHTTP(w, req)
	})
	for i := len(r.mw) - 1; i >= 0; i-- {
		h = r.mw[i](h)
	}
	r.chain = h
}

func (r *Router) newTree(noLock bool) *rx.Tree[http.Handler] {
	if len(r.treeOpts) == 0 {
		if noLock {
			return rx.New[http.Handler](rx.WithoutLocking())
		}
		return rx.New[http.Handler]()
	}
	opts := make([]rx.Option, 0, len(r.treeOpts)+1)
	opts = append(opts, r.treeOpts...)
	if noLock {
		opts = append(opts, rx.WithoutLocking())
	}
	return rx.New[http.Handler](opts...)
}

// mountOptionConflicts lists the options sub explicitly configured differently
// from r. Mount copies sub's routes into r's trees and serves them with r's
// settings, so those options could not take effect; reporting them is better
// than silently replacing them. Options left at their defaults on sub are not
// conflicts: the receiving router's behavior applies, which is the documented
// mount semantics.
func (r *Router) mountOptionConflicts(sub *Router) []string {
	var conflicts []string
	check := func(name string, configured, differs bool) {
		if configured && differs {
			conflicts = append(conflicts, name)
		}
	}

	check("WithAutoOptions", sub.autoOptionsSet, sub.autoOptions != r.autoOptions)
	check("WithoutAllowHeader", sub.allowHeaderSet, sub.disableAllowHeader != r.disableAllowHeader)
	check("WithoutHeadFallback", sub.headFallbackSet, sub.disableHeadFallback != r.disableHeadFallback)
	check("WithoutPathCleaning", sub.pathCleaningSet, sub.disablePathCleaning != r.disablePathCleaning)
	check("WithoutTrailingSlashRedirect", sub.trailingSlashSet, sub.disableTrailingSlashRedirect != r.disableTrailingSlashRedirect)
	if sub.treeOptsSet && !sameTreeOptions(sub.treeOpts, r.treeOpts) {
		conflicts = append(conflicts, "WithTreeOptions")
	}
	if sub.notFoundSet && !sameHandler(sub.notFound, r.notFound) {
		conflicts = append(conflicts, "WithNotFound")
	}
	if sub.methodNotAllowedSet && !sameHandler(sub.methodNotAllowed, r.methodNotAllowed) {
		conflicts = append(conflicts, "WithMethodNotAllowed")
	}
	return conflicts
}

// sameHandler reports whether a and b configure the same handler. Comparable
// handler values (pointer receivers, comparable struct values) are compared
// by equality. Func, map, and slice handlers, which reflect cannot compare
// with ==, are compared by their reflect pointer (the function entry point
// for closures), so two distinct closures over the same function may be
// reported equal and a conflict missed; that direction is harmless. Any other
// uncomparable handler value is reported as different rather than panicking
// in reflect, keeping Mount failures a clear *MountOptionError.
func sameHandler(a, b http.Handler) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	va, vb := reflect.ValueOf(a), reflect.ValueOf(b)
	if va.Type() != vb.Type() {
		return false
	}
	if va.Type().Comparable() {
		return a == b
	}
	switch va.Kind() {
	case reflect.Func, reflect.Map, reflect.Slice:
		return va.Pointer() == vb.Pointer()
	default:
		return false
	}
}

// sameTreeOptions compares rx options by function entry point, the best
// identity available for plain function values.
func sameTreeOptions(a, b []rx.Option) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] == nil || b[i] == nil {
			if a[i] != nil || b[i] != nil {
				return false
			}
			continue
		}
		if reflect.ValueOf(a[i]).Pointer() != reflect.ValueOf(b[i]).Pointer() {
			return false
		}
	}
	return true
}

// assertRegistrationOpen panics with *ServingStateError if r or any router r
// is mounted onto has already entered ServeHTTP. Registration mutates route
// tables and middleware chains that ServeHTTP reads without locking, so
// registering after serving started would race those reads; checking at the
// start of every registration entry point turns that misuse into a clear,
// recoverable panic at the offending call, before anything is mutated. The
// walk follows mount ancestors because a mounted sub-router's own flag is
// never set when its parent serves flattened routes.
func (r *Router) assertRegistrationOpen(op string) {
	if !r.serving.Load() && len(r.mountTargets) == 0 {
		return
	}
	visited := make(map[*Router]bool)
	queue := []*Router{r}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		if visited[cur] {
			continue
		}
		visited[cur] = true
		if cur.serving.Load() {
			panic(&ServingStateError{Op: op})
		}
		for _, t := range cur.mountTargets {
			queue = append(queue, t.router)
		}
	}
}

// Handle registers h for method and pattern. It panics when the method is
// invalid, h is nil, the pattern cannot be registered, or serving has already
// started (*ServingStateError). Register routes sequentially in one goroutine
// before serving concurrent requests; registration is not thread-safe.
func (r *Router) Handle(method, pattern string, h http.Handler) {
	if h == nil {
		panic(fmt.Sprintf("router: nil handler for %s %s", method, pattern))
	}
	r.register(method, pattern, h)
}

func (r *Router) register(method, pattern string, h http.Handler) {
	r.assertRegistrationOpen("Handle")
	if !validHTTPMethod(method) {
		panic(fmt.Sprintf("router: invalid HTTP method %q", method))
	}
	if len(r.mountTargets) > 0 {
		// Validate against this router and every router it is (transitively)
		// mounted onto before mutating anything. That way a conflict panics without
		// leaving the route registered on only part of the mount graph.
		if err := r.canRegisterSingle(method, pattern); err != nil {
			panic(err)
		}
	}

	if r.trees == nil {
		r.trees = make(map[string]*rx.Tree[http.Handler])
	}
	t := r.trees[method]
	created := false
	if t == nil {
		t = r.newTree(true)
		created = true
	}
	if err := t.TryAdd(pattern, h); err != nil {
		panic(err)
	}
	// Only publish a freshly created tree after TryAdd succeeds, otherwise an
	// invalid first pattern for a method would leave an empty tree behind that
	// 404/405/OPTIONS scanning has to walk on every request.
	if created {
		r.trees[method] = t
	}
	if len(r.mountTargets) == 0 {
		return
	}
	wrapped := r.liveHandler(h)
	for _, g := range r.mountTargets {
		g.register(method, pattern, wrapped)
	}
}

// validHTTPMethod reports whether method is a non-empty HTTP token as defined
// by RFC 9110. Methods are case-sensitive, so valid custom methods retain the
// exact spelling supplied during registration.
func validHTTPMethod(method string) bool {
	if method == "" {
		return false
	}
	for i := 0; i < len(method); i++ {
		c := method[i]
		if c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' {
			continue
		}
		switch c {
		case '!', '#', '$', '%', '&', '\'', '*', '+', '-', '.', '^', '_', '`', '|', '~':
		default:
			return false
		}
	}
	return true
}

// canRegisterSingle checks whether a single (method, pattern) route can be
// registered on r and all transitive mount targets without allocating scratch
// trees in the common non-converging case. When mount paths converge on a
// shared ancestor, each path checked in isolation can pass while their
// combined patterns conflict at that ancestor, so validation falls back to
// the flattened batch check in canRegisterRoutes.
func (r *Router) canRegisterSingle(method, pattern string) error {
	if err := r.canAcceptSingle(method, pattern); err != nil {
		return err
	}
	if len(r.mountTargets) == 0 {
		return nil
	}
	if r.mountGraphConverges() {
		return r.canRegisterRoutes([]mountedRoute{{method: method, pattern: pattern}})
	}
	if len(r.mountTargets) == 1 {
		g := r.mountTargets[0]
		return g.router.canRegisterSingle(method, joinPrefix(g.prefix, pattern))
	}
	for _, g := range r.mountTargets {
		if err := g.router.canRegisterSingle(method, joinPrefix(g.prefix, pattern)); err != nil {
			return err
		}
	}
	return nil
}

// mountGraphConverges reports whether any router reachable from r through
// mount targets can be reached by more than one mount path. Such a router
// receives one copy of a live registration per path, so all of those patterns
// must be validated together. The mount graph is a DAG (Mount rejects
// cycles), but the expanded set also keeps this walk finite if that invariant
// is ever broken.
func (r *Router) mountGraphConverges() bool {
	arrivals := make(map[*Router]int)
	expanded := make(map[*Router]bool)
	queue := []*Router{r}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		if expanded[cur] {
			continue
		}
		expanded[cur] = true
		for _, t := range cur.mountTargets {
			arrivals[t.router]++
			if arrivals[t.router] > 1 {
				return true
			}
			queue = append(queue, t.router)
		}
	}
	return false
}

// mountDestinations returns every pattern routes will occupy on r and on
// every router reachable from r through mount targets, keyed by destination
// router, with each mount prefix on the path joined in. A router reachable
// by several paths appears once, carrying the patterns from all of them, so
// validating that list against the router's existing tree catches conflicts
// between sibling mount paths at their shared ancestor instead of letting
// each path pass in isolation and collide during propagation.
func (r *Router) mountDestinations(routes []mountedRoute) (map[*Router][]mountedRoute, []*Router) {
	out := make(map[*Router][]mountedRoute)
	var order []*Router
	visiting := make(map[*Router]bool)
	var visit func(cur *Router, rt mountedRoute)
	visit = func(cur *Router, rt mountedRoute) {
		if _, ok := out[cur]; !ok {
			order = append(order, cur)
		}
		out[cur] = append(out[cur], rt)
		if visiting[cur] {
			return
		}
		visiting[cur] = true
		for _, t := range cur.mountTargets {
			visit(t.router, mountedRoute{
				method:  rt.method,
				pattern: joinPrefix(t.prefix, rt.pattern),
			})
		}
		visiting[cur] = false
	}
	for _, rt := range routes {
		visit(r, rt)
	}
	return out, order
}

func (r *Router) canAcceptSingle(method, pattern string) error {
	if t := r.trees[method]; t != nil {
		return t.CanAdd(pattern)
	}
	return r.newTree(true).CanAdd(pattern)
}

// canRegisterRoutes reports whether routes can be registered on r (and on every
// router r is transitively mounted onto) without conflicts. Patterns are
// flattened through the whole mount graph first (see mountDestinations), so a
// router reached by several mount paths validates every pattern it would
// receive in a single scratch tree. Only the methods present in routes get
// scratch trees, and the real route tables are never mutated by validation.
func (r *Router) canRegisterRoutes(routes []mountedRoute) error {
	if len(routes) == 0 {
		return nil
	}

	neededMethods := make(map[string]struct{}, 4)
	for _, rt := range routes {
		neededMethods[rt.method] = struct{}{}
	}

	var probe http.Handler = http.NotFoundHandler()
	destinations, order := r.mountDestinations(routes)
	for _, dest := range order {
		destRoutes := destinations[dest]
		scratch := make(map[string]*rx.Tree[http.Handler], len(neededMethods))
		get := func(method string) *rx.Tree[http.Handler] {
			t := scratch[method]
			if t == nil {
				t = dest.newTree(true)
				scratch[method] = t
			}
			return t
		}
		for method := range neededMethods {
			if t := dest.trees[method]; t != nil {
				var addErr error
				t.Walk(func(pattern string, _ http.Handler) bool {
					if err := get(method).TryAdd(pattern, probe); err != nil {
						addErr = err
						return false
					}
					return true
				})
				if addErr != nil {
					return addErr
				}
			}
		}
		for _, rt := range destRoutes {
			if err := get(rt.method).TryAdd(rt.pattern, probe); err != nil {
				return err
			}
		}
	}
	return nil
}

// HandleFunc registers h for method and pattern. See Handle for the panic
// conditions.
func (r *Router) HandleFunc(method, pattern string, h http.HandlerFunc) {
	if h == nil {
		panic(fmt.Sprintf("router: nil handler for %s %s", method, pattern))
	}
	r.Handle(method, pattern, h)
}

// GET registers a handler for GET requests.
func (r *Router) GET(pattern string, h http.HandlerFunc) {
	r.HandleFunc(http.MethodGet, pattern, h)
}

// POST registers a handler for POST requests.
func (r *Router) POST(pattern string, h http.HandlerFunc) {
	r.HandleFunc(http.MethodPost, pattern, h)
}

// PUT registers a handler for PUT requests.
func (r *Router) PUT(pattern string, h http.HandlerFunc) {
	r.HandleFunc(http.MethodPut, pattern, h)
}

// PATCH registers a handler for PATCH requests.
func (r *Router) PATCH(pattern string, h http.HandlerFunc) {
	r.HandleFunc(http.MethodPatch, pattern, h)
}

// DELETE registers a handler for DELETE requests.
func (r *Router) DELETE(pattern string, h http.HandlerFunc) {
	r.HandleFunc(http.MethodDelete, pattern, h)
}

// HEAD registers a handler for HEAD requests.
func (r *Router) HEAD(pattern string, h http.HandlerFunc) {
	r.HandleFunc(http.MethodHead, pattern, h)
}

// OPTIONS registers a handler for OPTIONS requests.
func (r *Router) OPTIONS(pattern string, h http.HandlerFunc) {
	r.HandleFunc(http.MethodOptions, pattern, h)
}

// Group creates a route group sharing prefix and optional middleware. Prefixes
// must be empty or valid absolute path patterns. Invalid prefixes panic at
// creation time. A prefix that ends in a catch-all segment, such as
// `/api/*rest`, is invalid. Pass an empty prefix ("") for a middleware-only
// group.
func (r *Router) Group(prefix string, mw ...Middleware) *Group {
	return (&Group{router: r}).Group(prefix, mw...)
}

// With creates a middleware-only group with no path prefix.
func (r *Router) With(mw ...Middleware) *Group {
	return r.Group("", mw...)
}

// Mount mounts sub onto r under prefix. Existing and subsequently registered
// routes on sub are propagated to r, and both r's and sub's middleware chains run
// post-routing. Mounting a sub-router whose explicitly configured options
// conflict with r's panics with *MountOptionError; see Group.Mount. Mounting the
// same sub-router at the same prefix twice panics with *DuplicateMountError.
// Mount sequentially during setup in one goroutine, before serving starts.
// Mounting is not thread-safe, and Mount panics with *ServingStateError after
// the first ServeHTTP call.
func (r *Router) Mount(prefix string, sub *Router) {
	r.Group(prefix).Mount(sub)
}

// AddGroup mounts each standalone group (created with NewGroup) onto r. It
// panics with *ServingStateError after serving has started.
func (r *Router) AddGroup(groups ...*Group) {
	r.Group("").AddGroup(groups...)
}

// AddRoutes registers each route in routes onto r. It panics when a route
// cannot be registered and with *ServingStateError after serving has started.
func (r *Router) AddRoutes(routes ...Route) {
	registerRoutes(routes, r.Handle)
}

// ServeHTTP implements http.Handler. Route, middleware, and mount registration
// must be completed sequentially in one goroutine before concurrent requests
// are served. ServeHTTP only reads router state, so concurrent serving after
// setup is safe. The first ServeHTTP call closes registration: later Handle,
// Use, Group, and Mount calls panic with *ServingStateError instead of racing
// the reads performed here.
//
// For a HEAD request served by a GET handler, ServeHTTP discards body writes
// and delegates http.Flusher, io.ReaderFrom, http.Hijacker, and http.Pusher to
// the underlying writer.
//
// When path cleaning is enabled (the default), a request whose URL path is not
// canonical (for example "/public/../admin" or "//admin") is answered with a
// 308 redirect to the cleaned path instead of being routed directly. This keeps
// pre-routing ACL checks and reverse proxies that inspect the raw path in sync
// with the path the router actually matches. Paths containing ASCII control
// characters or backslashes are rejected with 400 Bad Request.
//
// Cleaning is independent of route existence: an unclean path is redirected
// even when the cleaned path is unregistered, and the follow-up request then
// receives the normal 404 or 405 response. Because non-browser clients (curl
// without -L, fetch with redirect "manual", and similar) do not follow
// redirects, they observe the 308 response itself.
//
// Matching uses the decoded req.URL.Path: an escaped slash (%2F) inside a
// segment acts as a path separator ("/a/b%2fc" routes like "/a/b/c"), unlike
// net/http's ServeMux, which matches per escaped segment. See the package
// documentation.
//
// When the request method has no route at the exact path but does have one with
// a single trailing slash added or removed, ServeHTTP redirects to that form:
// 301 for GET and 307 for other methods. This matches Gin's
// RedirectTrailingSlash behavior and can be disabled with
// WithoutTrailingSlashRedirect. The check uses only the requested method's
// tree, so a path registered solely under another method still reaches the 405
// handler. Paths ending in an empty segment ("//", "/a//") are not treated as
// trailing-slash variants. A redirect is sent only when the alternative form
// matches; otherwise the request continues to the 404 or 405 response.
func (r *Router) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	if !r.serving.Load() {
		r.serving.Store(true)
	}
	if req.URL == nil {
		http.NotFound(w, req)
		return
	}
	if hasUnsafePathChar(req.URL.Path) || hasUnsafePathChar(req.URL.RawPath) {
		http.Error(w, http.StatusText(http.StatusBadRequest), http.StatusBadRequest)
		return
	}
	lookupPath := req.URL.Path
	if !r.disablePathCleaning {
		if clean := cleanPath(lookupPath); clean != lookupPath {
			redirectCleanPath(w, req, clean)
			return
		}
	}
	p := paramsPool.Get().(*rx.Params)
	defer putParams(p)

	if m, ok, headFallback := r.lookup(req.Method, lookupPath, p); ok {
		r.serve(w, req, m, r.chain, headFallback)
		return
	}

	// Gin-style trailing-slash canonicalization: if the same method matches the
	// path with a single trailing slash added or removed, redirect instead of
	// serving both forms. Like Gin, GET uses 301 and other methods use 307, no
	// redirect is attempted for CONNECT or the root path, and only the requested
	// method is considered so a path that exists solely under another method
	// still reaches the 405 handler.
	if req.Method != http.MethodConnect && !r.disableTrailingSlashRedirect {
		if target, ok := trailingSlashRedirectPath(lookupPath); ok {
			if _, found, _ := r.lookup(req.Method, target, p); found {
				code := http.StatusMovedPermanently
				if req.Method != http.MethodGet {
					code = http.StatusTemporaryRedirect
				}
				redirectPath(w, req, target, code)
				return
			}
		}
	}

	// Unmatched responses go through the same global chain as matched routes so
	// security headers, CORS, rate limiting, and logging apply to 404, 405, and
	// automatic OPTIONS too. The 404/405/OPTIONS decision is deferred until the
	// terminal handler runs, letting middleware short-circuit (for example a CORS
	// preflight) before scanning every method tree.
	r.serveChain(w, req, r.unmatchedHandler(lookupPath, p))
}

// unmatchedHandler resolves the response for a path that did not match the
// request method. It runs inside the global middleware chain.
func (r *Router) unmatchedHandler(path string, p *rx.Params) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		allow := r.allowedMethods(path, p)
		if len(allow) == 0 {
			r.serveNotFound(w, req, r.notFound)
			return
		}
		if req.Method == http.MethodOptions && r.autoOptions {
			if !r.disableAllowHeader {
				w.Header().Set("Allow", strings.Join(allow, ", "))
			}
			w.WriteHeader(http.StatusNoContent)
			return
		}
		r.serveMethodNotAllowed(w, req, allow, r.methodNotAllowed)
	})
}

func (r *Router) serve(w http.ResponseWriter, req *http.Request, m rx.Match[http.Handler], chain http.Handler, headFallback bool) {
	if headFallback {
		// Serve the GET handler through a body-discarding writer so middleware
		// downstream sees the same behavior as an explicit HEAD handler served
		// by net/http, instead of receiving a fully written body.
		w = headResponseWriter{ResponseWriter: w}
	}
	ctx := rx.WithPattern(req.Context(), m.Pattern)
	if m.Params.Len() > 0 {
		ctx = rx.WithParams(ctx, m.Params)
	}
	if chain != nil {
		ctx = context.WithValue(ctx, routeKey{}, m.Value)
	}
	req = req.WithContext(ctx)
	req.Pattern = m.Pattern
	for _, p := range m.Params.List() {
		req.SetPathValue(p.Key, p.Value)
	}

	if chain == nil {
		m.Value.ServeHTTP(w, req)
		return
	}
	chain.ServeHTTP(w, req)
}

// headResponseWriter discards body writes while preserving headers and status
// for the HEAD fallback. Write reports the full length like net/http does for
// HEAD, so handlers and middleware that check n or err behave normally.
//
// It also implements http.Flusher, io.ReaderFrom, http.Hijacker, and
// http.Pusher by delegating to the underlying writer (or discarding, for
// ReadFrom), so handlers and middleware that type-assert those optional
// interfaces directly, not only via http.ResponseController, observe the
// same behavior as with an explicit HEAD handler under net/http.
type headResponseWriter struct {
	http.ResponseWriter
}

func (w headResponseWriter) Write(p []byte) (int, error) {
	return len(p), nil
}

// ReadFrom discards the copied bytes while reporting their full length, the
// io.ReaderFrom fast path counterpart of Write.
func (w headResponseWriter) ReadFrom(r io.Reader) (int64, error) {
	return io.Copy(io.Discard, r)
}

// Flush delegates to the underlying writer when it can be flushed.
func (w headResponseWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// Hijack delegates to the underlying writer when it can be hijacked.
func (w headResponseWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	if h, ok := w.ResponseWriter.(http.Hijacker); ok {
		return h.Hijack()
	}
	return nil, nil, http.ErrNotSupported
}

// Push delegates to the underlying writer when it can push resources.
func (w headResponseWriter) Push(target string, opts *http.PushOptions) error {
	if p, ok := w.ResponseWriter.(http.Pusher); ok {
		return p.Push(target, opts)
	}
	return http.ErrNotSupported
}

// Unwrap exposes the original writer to http.ResponseController.
func (w headResponseWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

func (r *Router) serveChain(w http.ResponseWriter, req *http.Request, h http.Handler) {
	chain := r.chain
	if chain == nil {
		h.ServeHTTP(w, req)
		return
	}
	req = req.WithContext(context.WithValue(req.Context(), routeKey{}, h))
	chain.ServeHTTP(w, req)
}

func (r *Router) liveHandler(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		r.serveChain(w, req, h)
	})
}

// redirectCleanPath answers req with a permanent redirect to the cleaned path,
// preserving the query string.
func redirectCleanPath(w http.ResponseWriter, req *http.Request, clean string) {
	redirectPath(w, req, clean, http.StatusPermanentRedirect)
}

// trailingSlashRedirectPath returns path with a single trailing slash added or
// removed. The root path and paths ending in an empty segment ("//", "/a//")
// report false: they are distinct resources, not trailing-slash variants.
func trailingSlashRedirectPath(path string) (string, bool) {
	if len(path) <= 1 {
		return "", false
	}
	if path[len(path)-1] == '/' {
		if path[len(path)-2] == '/' {
			return "", false
		}
		return path[:len(path)-1], true
	}
	return path + "/", true
}

// redirectPath answers req with a redirect to target, preserving the query
// string. The redirect target is always relative so a programmatically supplied
// URL.Host or URL.User cannot turn it into an open redirect.
func redirectPath(w http.ResponseWriter, req *http.Request, target string, code int) {
	u := *req.URL
	u.Scheme = ""
	u.Host = ""
	u.User = nil
	u.Opaque = ""
	u.Fragment = ""
	u.Path = target
	u.RawPath = ""
	http.Redirect(w, req, u.String(), code)
}

// hasUnsafePathChar reports whether p contains an ASCII control character or a
// backslash. Control characters can smuggle NUL or line breaks into handlers,
// and some backends treat "\" as a path separator, so both are rejected before
// routing.
func hasUnsafePathChar(p string) bool {
	for i := 0; i < len(p); i++ {
		if c := p[i]; c < 0x20 || c == 0x7f || c == '\\' {
			return true
		}
	}
	return false
}

func cleanPath(p string) string {
	if p == "" || p[0] != '/' {
		return p
	}
	np := path.Clean(p)
	if p[len(p)-1] == '/' && np != "/" {
		if len(p) == len(np)+1 && strings.HasPrefix(p, np) {
			return p
		}
		return np + "/"
	}
	return np
}

func (r *Router) lookup(method, path string, p *rx.Params) (rx.Match[http.Handler], bool, bool) {
	if t := r.trees[method]; t != nil {
		if m, ok := t.LookupInto(path, p); ok {
			return m, true, false
		}
	}

	if method == http.MethodHead && !r.disableHeadFallback {
		if t := r.trees[http.MethodGet]; t != nil {
			if m, ok := t.LookupInto(path, p); ok {
				return m, true, true
			}
		}
	}
	return rx.Match[http.Handler]{}, false, false
}

func (r *Router) allowedMethods(path string, p *rx.Params) []string {
	out := make([]string, 0, len(r.trees)+1)
	var hasGet, hasHead bool
	for method, t := range r.trees {
		if _, ok := t.LookupInto(path, p); ok {
			out = append(out, method)
			switch method {
			case http.MethodGet:
				hasGet = true
			case http.MethodHead:
				hasHead = true
			}
		}
	}
	if hasGet && !hasHead && !r.disableHeadFallback {
		out = append(out, http.MethodHead)
	}
	sort.Strings(out)
	return out
}

func (r *Router) serveMethodNotAllowed(w http.ResponseWriter, req *http.Request, allow []string, h http.Handler) {
	if !r.disableAllowHeader {
		w.Header().Set("Allow", strings.Join(allow, ", "))
	}
	if h != nil {
		h.ServeHTTP(w, req)
		return
	}
	http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
}

func (r *Router) serveNotFound(w http.ResponseWriter, req *http.Request, h http.Handler) {
	if h != nil {
		h.ServeHTTP(w, req)
		return
	}
	http.NotFound(w, req)
}

// DetachContext returns a copy of ctx detached from parent cancellation and
// deadlines, carrying cloned route params and pattern that are safe to retain
// across goroutines after ServeHTTP returns. Call it while handling the
// request, before ServeHTTP returns. It preserves other context values.
func DetachContext(ctx context.Context) context.Context {
	if ctx == nil {
		return context.Background()
	}

	ctx = context.WithoutCancel(ctx)

	p := rx.ParamsFromContext(ctx)
	if p.Len() == 0 {
		return ctx
	}
	return rx.WithParams(ctx, p.Clone())
}

// CloneContext is an alias for DetachContext.
func CloneContext(ctx context.Context) context.Context {
	return DetachContext(ctx)
}
