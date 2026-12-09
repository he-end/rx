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
// rx.ParamsFromContext.
package router

import (
	"context"
	"fmt"
	"net/http"
	"path"
	"sort"
	"strings"
	"sync"

	"github.com/hend/rx"
)

// Middleware wraps an http.Handler.
type Middleware = func(next http.Handler) http.Handler

type routeKey struct{}

// Router is an http.Handler that dispatches requests to handlers registered
// per method and pattern. It is safe for concurrent use. The zero value is
// ready to use with default behavior; prefer New when configuring options.
type Router struct {
	mu       sync.RWMutex
	trees    map[string]*rx.Tree[http.Handler]
	treeOpts []rx.Option

	chainMu sync.RWMutex
	chain   http.Handler
	mw      []Middleware

	notFound         http.Handler
	methodNotAllowed http.Handler

	disableAutoOptions  bool
	disableHeadFallback bool
	disablePathCleaning bool
}

// Option configures a Router created by New.
type Option func(*Router)

// WithNotFound sets the handler used when no route matches the request path.
func WithNotFound(h http.Handler) Option {
	return func(r *Router) { r.notFound = h }
}

// WithMethodNotAllowed sets the handler used when the path matches a route
// registered for a different method. The Allow header is always set.
func WithMethodNotAllowed(h http.Handler) Option {
	return func(r *Router) { r.methodNotAllowed = h }
}

// WithTreeOptions applies opts to every rx.Tree created by the Router.
func WithTreeOptions(opts ...rx.Option) Option {
	return func(r *Router) { r.treeOpts = append(r.treeOpts, opts...) }
}

// WithoutAutoOptions disables the automatic OPTIONS response (204 plus an
// Allow header). OPTIONS requests then fall through to the 405 handler.
func WithoutAutoOptions() Option {
	return func(r *Router) { r.disableAutoOptions = true }
}

// WithoutHeadFallback disables serving a GET handler for HEAD requests when no
// HEAD handler exists.
func WithoutHeadFallback() Option {
	return func(r *Router) { r.disableHeadFallback = true }
}

// WithoutPathCleaning disables automatic cleaning of request URL paths
// (such as resolving ".", "..", and "//") before route matching.
func WithoutPathCleaning() Option {
	return func(r *Router) { r.disablePathCleaning = true }
}

// New returns a Router configured with opts.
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
// it can read wildcards with Request.PathValue or rx.ParamsFromContext.
// It does not run for 404 and 405 responses.
func (r *Router) Use(mw ...Middleware) {
	r.chainMu.Lock()
	defer r.chainMu.Unlock()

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

// Handle registers h for method and pattern. It panics when the method is
// invalid, h is nil, or the pattern cannot be registered.
func (r *Router) Handle(method, pattern string, h http.Handler) {
	if h == nil {
		panic(fmt.Sprintf("router: nil handler for %s %s", method, pattern))
	}
	if method == "" || strings.ContainsAny(method, " \t\r\n") {
		panic(fmt.Sprintf("router: invalid HTTP method %q", method))
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	if r.trees == nil {
		r.trees = make(map[string]*rx.Tree[http.Handler])
	}
	t := r.trees[method]
	if t == nil {
		t = rx.New[http.Handler](r.treeOpts...)
		r.trees[method] = t
	}
	t.Add(pattern, h)
}

// HandleFunc registers h for method and pattern.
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

// ServeHTTP implements http.Handler.
func (r *Router) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	if req.URL == nil {
		http.NotFound(w, req)
		return
	}
	lookupPath := req.URL.Path
	if !r.disablePathCleaning {
		lookupPath = cleanPath(lookupPath)
	}
	if m, ok := r.lookup(req.Method, lookupPath); ok {
		r.serve(w, req, m)
		return
	}

	allow := r.allowedMethods(lookupPath)
	if len(allow) > 0 {
		if req.Method == http.MethodOptions && !r.disableAutoOptions {
			w.Header().Set("Allow", strings.Join(allow, ", "))
			w.WriteHeader(http.StatusNoContent)
			return
		}
		r.serveMethodNotAllowed(w, req, allow)
		return
	}
	r.serveNotFound(w, req)
}

func (r *Router) serve(w http.ResponseWriter, req *http.Request, m rx.Match[http.Handler]) {
	ctx := rx.WithPattern(req.Context(), m.Pattern)
	if m.Params.Len() > 0 {
		ctx = rx.WithParams(ctx, m.Params)
	}
	req = req.WithContext(ctx)
	req.Pattern = m.Pattern
	for _, p := range m.Params.List() {
		req.SetPathValue(p.Key, p.Value)
	}

	chain := r.handlerChain()
	if chain == nil {
		m.Value.ServeHTTP(w, req)
		return
	}
	req = req.WithContext(context.WithValue(req.Context(), routeKey{}, m.Value))
	chain.ServeHTTP(w, req)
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

func (r *Router) handlerChain() http.Handler {
	r.chainMu.RLock()
	c := r.chain
	r.chainMu.RUnlock()
	return c
}

func (r *Router) lookup(method, path string) (rx.Match[http.Handler], bool) {
	r.mu.RLock()
	t := r.trees[method]
	r.mu.RUnlock()
	if t != nil {
		if m, ok := t.Lookup(path); ok {
			return m, true
		}
	}

	if method == http.MethodHead && !r.disableHeadFallback {
		r.mu.RLock()
		t = r.trees[http.MethodGet]
		r.mu.RUnlock()
		if t != nil {
			if m, ok := t.Lookup(path); ok {
				return m, true
			}
		}
	}
	return rx.Match[http.Handler]{}, false
}

func (r *Router) allowedMethods(path string) []string {
	r.mu.RLock()
	defer r.mu.RUnlock()

	out := make([]string, 0, len(r.trees)+1)
	var hasGet, hasHead bool
	for method, t := range r.trees {
		if _, ok := t.Lookup(path); ok {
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

func (r *Router) serveMethodNotAllowed(w http.ResponseWriter, req *http.Request, allow []string) {
	w.Header().Set("Allow", strings.Join(allow, ", "))
	if r.methodNotAllowed != nil {
		r.methodNotAllowed.ServeHTTP(w, req)
		return
	}
	http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
}

func (r *Router) serveNotFound(w http.ResponseWriter, req *http.Request) {
	if r.notFound != nil {
		r.notFound.ServeHTTP(w, req)
		return
	}
	http.NotFound(w, req)
}
