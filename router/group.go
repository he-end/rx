package router

import (
	"fmt"
	"net/http"
	"sort"
	"strings"
)

// Route describes a single route registration for AddRoutes.
type Route struct {
	Method     string
	Pattern    string
	Handler    http.Handler
	Middleware []Middleware
}

// Group registers routes sharing a path prefix and middleware chain.
type Group struct {
	router     *Router
	standalone *Router
	prefix     string
	mw         []Middleware
}

// NewGroup creates a standalone route group that can be populated with routes
// and attached to a Router or another Group via AddGroup.
func NewGroup(prefix string, mw ...Middleware) *Group {
	r := New()
	g := r.Group(prefix, mw...)
	g.standalone = r
	return g
}

// Group creates a sub-group by joining prefix onto g's prefix and copying g's
// middleware followed by mw.
func (g *Group) Group(prefix string, mw ...Middleware) *Group {
	if g == nil || g.router == nil {
		panic("router: nil group router")
	}
	nextPrefix := g.prefix
	if prefix != "" {
		nextPrefix = joinPrefix(g.prefix, prefix)
	}
	return &Group{
		router: g.router,
		prefix: nextPrefix,
		mw:     cloneMiddleware(g.mw, mw...),
	}
}

// With creates a middleware-only sub-group with the same path prefix as g.
func (g *Group) With(mw ...Middleware) *Group {
	return g.Group("", mw...)
}

// Use appends middleware to g for routes and sub-groups registered afterward.
func (g *Group) Use(mw ...Middleware) {
	if g == nil || g.router == nil {
		panic("router: nil group router")
	}
	for _, f := range mw {
		if f != nil {
			g.mw = append(g.mw, f)
		}
	}
}

// Handle registers h for method and pattern under g's prefix and middleware.
func (g *Group) Handle(method, pattern string, h http.Handler) {
	if g == nil || g.router == nil {
		panic("router: nil group router")
	}
	if h == nil {
		panic(fmt.Sprintf("router: nil handler for %s %s", method, pattern))
	}
	g.router.Handle(method, joinPrefix(g.prefix, pattern), wrapHandler(h, g.mw))
}

// HandleFunc registers h for method and pattern under g's prefix and middleware.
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
func (g *Group) AddRoutes(routes ...Route) {
	if g == nil || g.router == nil {
		panic("router: nil group router")
	}
	registerRoutes(routes, g.Handle)
}

// AddGroup mounts each standalone group (created with NewGroup) onto g.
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
// middleware.
func (g *Group) Mount(sub *Router) {
	if g == nil || g.router == nil {
		panic("router: nil group router")
	}
	if sub == nil {
		return
	}

	selfMount := g.router == sub
	if !selfMount && wouldCycle(g.router, sub) {
		panic("router: cyclic mount")
	}

	collected := sub.attachMountTarget(g, selfMount)

	for _, rt := range collected {
		h := rt.handler
		if !selfMount {
			h = sub.liveHandler(h)
		}
		g.Handle(rt.method, rt.pattern, h)
	}
}

func (r *Router) attachMountTarget(g *Group, selfMount bool) []mountedRoute {
	r.mu.Lock()
	defer r.mu.Unlock()

	collected := collectRouterRoutes(r)
	if !selfMount {
		r.mountTargets = append(r.mountTargets, g)
	}
	return collected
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

		cur.mu.RLock()
		targets := append([]*Group(nil), cur.mountTargets...)
		cur.mu.RUnlock()

		for _, t := range targets {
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
