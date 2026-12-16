package router

import (
	"fmt"
	"net/http"
	"sort"
	"strings"

	"github.com/yaudahsi/rx"
)

// Route describes a single route registration for AddRoutes.
type Route struct {
	Method     string
	Pattern    string
	Handler    http.Handler
	Middleware []Middleware
}

// Group registers routes sharing a path prefix and middleware chain. Group
// registration and mounting are not thread-safe; finish setup sequentially in
// one goroutine before serving concurrent requests.
//
// Group middleware is snapshotted when a route is registered, a sub-group is
// created, or a router is mounted. Once any of those happens, calling Use on
// the same group panics with *GroupStateError instead of silently leaving some
// routes with a different middleware chain. Registration on the group also
// panics with *ServingStateError after the owning router has started serving.
type Group struct {
	router     *Router
	standalone *Router
	prefix     string
	mw         []Middleware
	sealedBy   string
}

// NewGroup creates a standalone route group that can be populated with routes
// and attached to a Router or another Group via AddGroup. A non-empty prefix
// must be an absolute path pattern. Invalid prefixes panic at creation time.
// A prefix that ends in a catch-all segment, such as `/api/*rest`, is invalid.
func NewGroup(prefix string, mw ...Middleware) *Group {
	r := New()
	g := r.Group(prefix, mw...)
	g.standalone = r
	return g
}

// Group creates a sub-group by joining prefix onto g's prefix and copying g's
// middleware followed by mw. A non-empty prefix must be an absolute path
// pattern. Invalid prefixes panic at creation time. A prefix that ends in a
// catch-all segment is also invalid. Creating a sub-group seals
// g, because the child snapshots the current middleware and later Use calls on
// g would not reach it.
func (g *Group) Group(prefix string, mw ...Middleware) *Group {
	if g == nil || g.router == nil {
		panic("router: nil group router")
	}
	g.router.assertRegistrationOpen("Group")
	nextPrefix := g.prefix
	if prefix != "" {
		if err := validateGroupPrefix(prefix); err != nil {
			panic(err)
		}
		nextPrefix = joinPrefix(g.prefix, prefix)
	}
	if err := validateGroupPrefix(nextPrefix); err != nil {
		panic(err)
	}
	combined := cloneMiddleware(g.mw, mw...)
	g.seal("creating a sub-group")
	return &Group{
		router:     g.router,
		standalone: g.standalone,
		prefix:     nextPrefix,
		mw:         combined,
	}
}

// validateGroupPrefix requires a group prefix to be an absolute path pattern.
// An empty prefix is the documented middleware-only/root group form.
func validateGroupPrefix(prefix string) error {
	if prefix == "" {
		return nil
	}
	if prefix[0] != '/' {
		return fmt.Errorf("router: invalid group prefix %q: prefix must start with \"/\"", prefix)
	}
	if err := rx.New[http.Handler]().CanAdd(prefix); err != nil {
		return fmt.Errorf("router: invalid group prefix %q: %w", prefix, err)
	}
	// A catch-all is only meaningful as the final segment of a complete route
	// pattern. As a prefix it would swallow every joined suffix, so any route
	// registered under it (other than the empty pattern) would be invalid;
	// reject it here instead of panicking at the first registration.
	if last := prefix[strings.LastIndexByte(prefix, '/')+1:]; strings.HasPrefix(last, "*") {
		return fmt.Errorf("router: invalid group prefix %q: catch-all cannot be used as a group prefix", prefix)
	}
	return nil
}

// With creates a middleware-only sub-group with the same path prefix as g.
func (g *Group) With(mw ...Middleware) *Group {
	return g.Group("", mw...)
}

// Use appends middleware to g for routes and sub-groups registered afterward.
// It must be called before registering any route, creating a sub-group, or
// mounting a router on g; otherwise it panics with *GroupStateError. It also
// panics with *ServingStateError after the owning router has started serving.
// Use with no non-nil middleware is a no-op and does not panic.
//
// Call it sequentially during setup before serving concurrent requests;
// registration is not thread-safe.
func (g *Group) Use(mw ...Middleware) {
	if g == nil || g.router == nil {
		panic("router: nil group router")
	}
	effective := make([]Middleware, 0, len(mw))
	for _, f := range mw {
		if f != nil {
			effective = append(effective, f)
		}
	}
	if len(effective) == 0 {
		return
	}
	g.router.assertRegistrationOpen("Use")
	if g.sealedBy != "" {
		panic(&GroupStateError{Op: "Use", Prefix: g.prefix, Reason: g.sealedBy})
	}
	g.mw = append(g.mw, effective...)
}

// seal records why g's middleware snapshot is now fixed. The first reason is
// kept so the panic message points at the operation that caused the seal.
func (g *Group) seal(reason string) {
	if g.sealedBy == "" {
		g.sealedBy = reason
	}
}

// Handle registers h for method and pattern under g's prefix and middleware.
// It panics when the method is invalid, h is nil, the pattern cannot be
// registered, or serving has started on the owning router
// (*ServingStateError).
func (g *Group) Handle(method, pattern string, h http.Handler) {
	if g == nil || g.router == nil {
		panic("router: nil group router")
	}
	if h == nil {
		panic(fmt.Sprintf("router: nil handler for %s %s", method, pattern))
	}
	if !validHTTPMethod(method) {
		panic(fmt.Sprintf("router: invalid HTTP method %q", method))
	}
	g.register(method, pattern, h)
}

func (g *Group) register(method, pattern string, h http.Handler) {
	if h == nil {
		panic(fmt.Sprintf("router: nil handler for %s %s", method, pattern))
	}
	g.router.register(method, joinPrefix(g.prefix, pattern), wrapHandler(h, g.mw))
	g.seal("registering a route")
}

// HandleFunc registers h for method and pattern under g's prefix and
// middleware. See Handle for the panic conditions.
func (g *Group) HandleFunc(method, pattern string, h http.HandlerFunc) {
	if h == nil {
		panic(fmt.Sprintf("router: nil handler for %s %s", method, pattern))
	}
	g.Handle(method, pattern, h)
}

// GET registers a handler for GET requests under g.
func (g *Group) GET(pattern string, h http.HandlerFunc) {
	g.HandleFunc(http.MethodGet, pattern, h)
}

// POST registers a handler for POST requests under g.
func (g *Group) POST(pattern string, h http.HandlerFunc) {
	g.HandleFunc(http.MethodPost, pattern, h)
}

// PUT registers a handler for PUT requests under g.
func (g *Group) PUT(pattern string, h http.HandlerFunc) {
	g.HandleFunc(http.MethodPut, pattern, h)
}

// PATCH registers a handler for PATCH requests under g.
func (g *Group) PATCH(pattern string, h http.HandlerFunc) {
	g.HandleFunc(http.MethodPatch, pattern, h)
}

// DELETE registers a handler for DELETE requests under g.
func (g *Group) DELETE(pattern string, h http.HandlerFunc) {
	g.HandleFunc(http.MethodDelete, pattern, h)
}

// HEAD registers a handler for HEAD requests under g.
func (g *Group) HEAD(pattern string, h http.HandlerFunc) {
	g.HandleFunc(http.MethodHead, pattern, h)
}

// OPTIONS registers a handler for OPTIONS requests under g.
func (g *Group) OPTIONS(pattern string, h http.HandlerFunc) {
	g.HandleFunc(http.MethodOptions, pattern, h)
}

// AddRoutes registers each route in routes under g's prefix and middleware.
// It panics when a route cannot be registered and with *ServingStateError
// after serving has started.
func (g *Group) AddRoutes(routes ...Route) {
	if g == nil || g.router == nil {
		panic("router: nil group router")
	}
	registerRoutes(routes, g.Handle)
}

// AddGroup mounts each standalone group (created with NewGroup) onto g. It
// panics with *ServingStateError after serving has started.
func (g *Group) AddGroup(groups ...*Group) {
	if g == nil || g.router == nil {
		panic("router: nil group router")
	}
	for _, sub := range groups {
		if sub == nil {
			continue
		}
		if sub.standalone == nil {
			panic("router: AddGroup requires a group created with NewGroup")
		}
		g.Mount(sub.standalone)
	}
}

type mountedRoute struct {
	method  string
	pattern string
	handler http.Handler
}

// Mount mounts sub onto g. Existing and subsequently registered routes on sub
// are propagated to g, and sub's global middleware chain runs inside g's
// middleware. Mounting seals g: call Use before Mount so existing and future
// propagated routes share the same middleware snapshot.
//
// Mounted routes are registered in g's router, so that router's options decide
// request behavior. A sub-router that explicitly configured a conflicting
// option (WithAutoOptions, WithoutAllowHeader, WithoutHeadFallback,
// WithoutPathCleaning, WithoutTrailingSlashRedirect, WithTreeOptions,
// WithNotFound, or WithMethodNotAllowed) panics with *MountOptionError instead
// of silently losing that configuration. Options left at their defaults on sub
// adopt the receiving router's behavior.
//
// Mounting the same sub-router at the same prefix twice panics with
// *DuplicateMountError. Mounting a router onto its own group (self-mount) is
// treated as a one-time snapshot: routes registered on the router after the
// self-mount are not propagated. Mounting after the owning router, or after
// sub, has started serving panics with *ServingStateError before anything is
// attached.
//
// Mount is not thread-safe; call it sequentially during setup in one goroutine
// before serving concurrent requests.
func (g *Group) Mount(sub *Router) {
	if g == nil || g.router == nil {
		panic("router: nil group router")
	}
	if sub == nil {
		return
	}
	// Fail before attachMountTarget wires sub to g: mounting onto (or an
	// already-serving) router after ServeHTTP has started would mutate
	// mount graphs that live propagation reads during registration.
	g.router.assertRegistrationOpen("Mount")
	sub.assertRegistrationOpen("Mount")

	selfMount := g.router == sub
	if !selfMount && wouldCycle(g.router, sub) {
		panic("router: cyclic mount")
	}
	if !selfMount {
		if conflicts := g.router.mountOptionConflicts(sub); len(conflicts) > 0 {
			panic(&MountOptionError{Prefix: g.prefix, Options: conflicts})
		}
	}

	collected := sub.attachMountTarget(g, selfMount)

	if !selfMount {
		// If registration fails, remove the target again so a failed Mount does
		// not leave sub permanently wired to a partially-populated parent.
		committed := false
		defer func() {
			if !committed {
				sub.detachMountTarget(g)
			}
		}()

		// Validate the whole batch against the destination graph before
		// registering anything, so conflicts panic without partial state.
		g.validateCollected(collected)

		// Existing routes and every later live propagation read g.mw, so freeze
		// the snapshot now: a later Use would apply only to new routes.
		g.seal("mounting a sub-router")
		for _, rt := range collected {
			g.register(rt.method, rt.pattern, sub.liveHandler(rt.handler))
		}
		committed = true
		return
	}

	g.validateCollected(collected)
	g.seal("mounting a sub-router")
	for _, rt := range collected {
		g.register(rt.method, rt.pattern, rt.handler)
	}
}

// attachMountTarget collects sub's routes and records g as a mount target.
// Mounting the same router at the same (normalized) prefix twice is a setup
// error: silently ignoring the second call would drop that group's middleware,
// while attaching it twice would duplicate every route. Panic instead.
func (r *Router) attachMountTarget(g *Group, selfMount bool) []mountedRoute {
	if !selfMount {
		prefix := strings.TrimRight(g.prefix, "/")
		for _, t := range r.mountTargets {
			// Prefixes that differ only by trailing slashes resolve to the same
			// routes, so treat them as the same mount target.
			if t.router == g.router && strings.TrimRight(t.prefix, "/") == prefix {
				panic(&DuplicateMountError{Prefix: g.prefix})
			}
		}
	}
	collected := collectRouterRoutes(r)
	if !selfMount {
		r.mountTargets = append(r.mountTargets, g)
	}
	return collected
}

// detachMountTarget removes g from r's mount targets after a failed Mount.
func (r *Router) detachMountTarget(g *Group) {
	for i, t := range r.mountTargets {
		if t == g {
			r.mountTargets = append(r.mountTargets[:i], r.mountTargets[i+1:]...)
			return
		}
	}
}

// validateCollected checks that all routes collected from a sub-router can be
// registered on g without conflicts, including on routers g is itself mounted
// onto, before any of them are registered.
func (g *Group) validateCollected(collected []mountedRoute) {
	if len(collected) == 0 {
		return
	}
	routes := make([]mountedRoute, 0, len(collected))
	for _, rt := range collected {
		routes = append(routes, mountedRoute{
			method:  rt.method,
			pattern: joinPrefix(g.prefix, rt.pattern),
		})
	}
	if err := g.router.canRegisterRoutes(routes); err != nil {
		panic(err)
	}
}

func collectRouterRoutes(r *Router) []mountedRoute {
	if len(r.trees) == 0 {
		return nil
	}
	methods := make([]string, 0, len(r.trees))
	for method := range r.trees {
		methods = append(methods, method)
	}
	sort.Strings(methods)

	var collected []mountedRoute
	for _, method := range methods {
		t := r.trees[method]
		if t == nil {
			continue
		}
		t.Walk(func(pattern string, h http.Handler) bool {
			collected = append(collected, mountedRoute{
				method:  method,
				pattern: pattern,
				handler: h,
			})
			return true
		})
	}
	return collected
}

func wouldCycle(parent, child *Router) bool {
	if parent == child {
		return true
	}
	seen := map[*Router]bool{parent: true}
	queue := []*Router{parent}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]

		for _, t := range cur.mountTargets {
			if t.router == child {
				return true
			}
			if !seen[t.router] {
				seen[t.router] = true
				queue = append(queue, t.router)
			}
		}
	}
	return false
}

func registerRoutes(routes []Route, register func(method, pattern string, h http.Handler)) {
	for _, rt := range routes {
		if rt.Handler == nil {
			panic(fmt.Sprintf("router: nil handler for %s %s", rt.Method, rt.Pattern))
		}
		register(rt.Method, rt.Pattern, wrapHandler(rt.Handler, rt.Middleware))
	}
}

func cloneMiddleware(base []Middleware, extra ...Middleware) []Middleware {
	n := len(base) + len(extra)
	if n == 0 {
		return nil
	}
	out := make([]Middleware, 0, n)
	for _, f := range base {
		if f != nil {
			out = append(out, f)
		}
	}
	for _, f := range extra {
		if f != nil {
			out = append(out, f)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func wrapHandler(h http.Handler, mw []Middleware) http.Handler {
	for i := len(mw) - 1; i >= 0; i-- {
		if mw[i] != nil {
			h = mw[i](h)
		}
	}
	return h
}

func joinPrefix(prefix, pattern string) string {
	base := strings.TrimRight(prefix, "/")
	if base == "" {
		if pattern == "" {
			return "/"
		}
		return pattern
	}
	if pattern == "" || pattern == "/" {
		return base
	}
	if pattern[0] == '/' {
		return base + pattern
	}
	return base + "/" + pattern
}
