package router_test

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/yaudahsi/rx"
	"github.com/yaudahsi/rx/router"
)

func do(r http.Handler, method, path string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(method, path, nil))
	return rec
}

func writeString(s string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		io.WriteString(w, s)
	}
}

func TestDispatch(t *testing.T) {
	r := router.New()
	r.GET("/users/:id", writeString("get"))
	r.POST("/users/:id", writeString("post"))
	r.GET("/files/*path", writeString("file"))
	r.GET("/users/me", writeString("me"))

	cases := []struct {
		method string
		path   string
		code   int
		body   string
	}{
		{"GET", "/users/42", 200, "get"},
		{"POST", "/users/42", 200, "post"},
		{"GET", "/users/me", 200, "me"},
		{"GET", "/files/a/b.css", 200, "file"},
	}
	for _, tc := range cases {
		rec := do(r, tc.method, tc.path)
		if rec.Code != tc.code || rec.Body.String() != tc.body {
			t.Fatalf("%s %s = %d %q, want %d %q", tc.method, tc.path, rec.Code, rec.Body.String(), tc.code, tc.body)
		}
	}
}

func TestParams(t *testing.T) {
	r := router.New()
	r.GET("/users/:id/posts/:post", func(w http.ResponseWriter, req *http.Request) {
		p := rx.ParamsFromContext(req.Context())
		fmt.Fprintf(w, "%s/%s/%s/%s", req.PathValue("id"), req.PathValue("post"), p.Get("id"), p.Get("post"))
	})

	rec := do(r, "GET", "/users/7/posts/9")
	if rec.Code != 200 || rec.Body.String() != "7/9/7/9" {
		t.Fatalf("got %d %q", rec.Code, rec.Body.String())
	}
}

func TestNotFound(t *testing.T) {
	r := router.New()
	r.GET("/a", writeString("a"))

	rec := do(r, "GET", "/missing")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("code = %d", rec.Code)
	}

	custom := router.New(router.WithNotFound(writeString("custom 404")))
	rec = do(custom, "GET", "/missing")
	if rec.Code != 200 || rec.Body.String() != "custom 404" {
		t.Fatalf("custom 404 = %d %q", rec.Code, rec.Body.String())
	}
}

func TestMethodNotAllowed(t *testing.T) {
	r := router.New()
	r.GET("/a", writeString("a"))

	rec := do(r, "POST", "/a")
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("code = %d", rec.Code)
	}
	if allow := rec.Header().Get("Allow"); allow != "GET, HEAD" {
		t.Fatalf("Allow = %q", allow)
	}

	custom := router.New(router.WithMethodNotAllowed(writeString("nope")))
	custom.GET("/a", writeString("a"))
	rec = do(custom, "DELETE", "/a")
	if rec.Code != 200 || rec.Body.String() != "nope" {
		t.Fatalf("custom 405 = %d %q", rec.Code, rec.Body.String())
	}
	if allow := rec.Header().Get("Allow"); allow == "" {
		t.Fatal("Allow header missing on custom 405")
	}
}

func TestHeadFallback(t *testing.T) {
	r := router.New()
	r.GET("/a", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("X-From-Get", "kept")
		io.WriteString(w, "body")
	})

	// The fallback must behave like an explicit HEAD handler: status and
	// headers come from the GET handler, the body is discarded.
	rec := do(r, "HEAD", "/a")
	if rec.Code != 200 || rec.Body.Len() != 0 {
		t.Fatalf("HEAD fallback = %d %q, want 200 and empty body", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("X-From-Get"); got != "kept" {
		t.Fatalf("HEAD fallback header = %q, want %q", got, "kept")
	}

	// Explicit HEAD on a fresh router (registration on r is closed now that
	// it has served above).
	explicit := router.New()
	explicit.HEAD("/a", writeString("head"))
	rec = do(explicit, "HEAD", "/a")
	if rec.Body.String() != "head" {
		t.Fatalf("explicit HEAD = %q", rec.Body.String())
	}

	noFallback := router.New(router.WithoutHeadFallback())
	noFallback.GET("/a", writeString("body"))
	rec = do(noFallback, "HEAD", "/a")
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("without fallback code = %d", rec.Code)
	}
	if allow := rec.Header().Get("Allow"); allow != "GET" {
		t.Fatalf("Allow = %q", allow)
	}
}

func TestHeadFallbackSuppressesBodyForMiddleware(t *testing.T) {
	r := router.New()
	var middlewareBodies, handlerBodies int
	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			n, err := w.Write([]byte("middleware-body"))
			if err != nil {
				t.Errorf("middleware write error = %v", err)
			}
			middlewareBodies += n
			next.ServeHTTP(w, req)
		})
	})
	r.GET("/a", func(w http.ResponseWriter, _ *http.Request) {
		n, err := io.WriteString(w, "handler-body")
		if err != nil {
			t.Errorf("handler write error = %v", err)
		}
		handlerBodies += n
	})

	rec := do(r, http.MethodHead, "/a")
	if got := rec.Body.Len(); got != 0 {
		t.Fatalf("HEAD fallback body = %q, want empty", rec.Body.String())
	}
	if middlewareBodies != len("middleware-body") || handlerBodies != len("handler-body") {
		t.Fatalf("writes seen by middleware/handler = %d/%d, want %d/%d",
			middlewareBodies, handlerBodies, len("middleware-body"), len("handler-body"))
	}

	// A normal GET still writes the body.
	rec = do(r, http.MethodGet, "/a")
	if rec.Body.String() != "middleware-bodyhandler-body" {
		t.Fatalf("GET body = %q", rec.Body.String())
	}
}

type hijackFakeWriter struct {
	header   http.Header
	hijacked bool
}

func (f *hijackFakeWriter) Header() http.Header {
	if f.header == nil {
		f.header = make(http.Header)
	}
	return f.header
}

func (f *hijackFakeWriter) Write(p []byte) (int, error) { return len(p), nil }
func (f *hijackFakeWriter) WriteHeader(int)             {}
func (f *hijackFakeWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	f.hijacked = true
	return nil, nil, errors.New("hijacked by test")
}

func TestHeadFallbackOptionalInterfaces(t *testing.T) {
	var flusherOK, readerFromOK bool
	r := router.New()
	r.GET("/a", func(w http.ResponseWriter, _ *http.Request) {
		_, flusherOK = w.(http.Flusher)
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		_, readerFromOK = w.(io.ReaderFrom)
		// Hide WriterTo so io.Copy takes the ReadFrom fast path.
		n, err := io.Copy(w, struct{ io.Reader }{strings.NewReader("copied-body")})
		if err != nil {
			t.Errorf("io.Copy error = %v", err)
		}
		w.Header().Set("X-Copied", fmt.Sprint(n))
	})

	rec := do(r, http.MethodHead, "/a")
	if rec.Code != 200 || rec.Body.Len() != 0 {
		t.Fatalf("HEAD fallback = %d %q, want 200 and empty body", rec.Code, rec.Body.String())
	}
	if !flusherOK || !readerFromOK {
		t.Fatalf("optional interfaces on HEAD fallback writer: Flusher=%v ReaderFrom=%v, want both true", flusherOK, readerFromOK)
	}
	if !rec.Flushed {
		t.Fatal("Flush on HEAD fallback writer did not reach the underlying writer")
	}
	if got := rec.Header().Get("X-Copied"); got != fmt.Sprint(len("copied-body")) {
		t.Fatalf("ReadFrom copied count = %q, want %d", got, len("copied-body"))
	}

	// Hijack delegates to an underlying http.Hijacker.
	fake := &hijackFakeWriter{}
	hijackHandler := router.New()
	hijackHandler.GET("/a", func(w http.ResponseWriter, _ *http.Request) {
		h, ok := w.(http.Hijacker)
		w.Header().Set("X-Hijacker", fmt.Sprint(ok))
		if ok {
			_, _, err := h.Hijack()
			w.Header().Set("X-Hijack-Err", fmt.Sprint(err))
		}
	})
	hijackHandler.ServeHTTP(fake, httptest.NewRequest(http.MethodHead, "/a", nil))
	if !fake.hijacked {
		t.Fatal("Hijack on HEAD fallback writer did not delegate to the underlying hijacker")
	}
	if got := fake.header.Get("X-Hijack-Err"); got != "hijacked by test" {
		t.Fatalf("hijack error = %q, want delegation to underlying hijacker", got)
	}

	// Without underlying support, Hijack and Push report ErrNotSupported
	// instead of failing type assertions.
	unsupported := router.New()
	unsupported.GET("/a", func(w http.ResponseWriter, _ *http.Request) {
		if h, ok := w.(http.Hijacker); ok {
			_, _, err := h.Hijack()
			w.Header().Set("X-Hijack-Unsupported", fmt.Sprint(errors.Is(err, http.ErrNotSupported)))
		}
		if p, ok := w.(http.Pusher); ok {
			err := p.Push("/style.css", nil)
			w.Header().Set("X-Push-Unsupported", fmt.Sprint(errors.Is(err, http.ErrNotSupported)))
		}
	})
	rec = do(unsupported, http.MethodHead, "/a")
	if rec.Header().Get("X-Hijack-Unsupported") != "true" || rec.Header().Get("X-Push-Unsupported") != "true" {
		t.Fatalf("unsupported optional interfaces = hijack %q push %q, want both true",
			rec.Header().Get("X-Hijack-Unsupported"), rec.Header().Get("X-Push-Unsupported"))
	}
}

func TestAutoOptions(t *testing.T) {
	// Automatic OPTIONS is opt-in.
	disabled := router.New()
	disabled.GET("/a", writeString("a"))
	rec := do(disabled, "OPTIONS", "/a")
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("default OPTIONS code = %d, want 405", rec.Code)
	}

	r := router.New(router.WithAutoOptions())
	r.GET("/a", writeString("a"))
	r.POST("/a", writeString("a"))

	rec = do(r, "OPTIONS", "/a")
	if rec.Code != http.StatusNoContent {
		t.Fatalf("code = %d", rec.Code)
	}
	if allow := rec.Header().Get("Allow"); allow != "GET, HEAD, POST" {
		t.Fatalf("Allow = %q", allow)
	}

	explicit := router.New()
	explicit.GET("/a", writeString("a"))
	explicit.OPTIONS("/a", writeString("options"))
	rec = do(explicit, "OPTIONS", "/a")
	if rec.Code != 200 || rec.Body.String() != "options" {
		t.Fatalf("explicit OPTIONS = %d %q", rec.Code, rec.Body.String())
	}

	hidden := router.New(router.WithAutoOptions(), router.WithoutAllowHeader())
	hidden.GET("/a", writeString("a"))
	rec = do(hidden, "OPTIONS", "/a")
	if rec.Code != http.StatusNoContent || rec.Header().Get("Allow") != "" {
		t.Fatalf("hidden OPTIONS = %d Allow=%q", rec.Code, rec.Header().Get("Allow"))
	}
	rec = do(hidden, "POST", "/a")
	if rec.Code != http.StatusMethodNotAllowed || rec.Header().Get("Allow") != "" {
		t.Fatalf("hidden 405 = %d Allow=%q", rec.Code, rec.Header().Get("Allow"))
	}
}

func TestMiddlewareWrapsUnmatchedResponses(t *testing.T) {
	var seen []string
	r := router.New(router.WithAutoOptions())
	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			seen = append(seen, req.Method)
			next.ServeHTTP(w, req)
		})
	})
	r.GET("/a", writeString("a"))

	for _, tc := range []struct {
		method string
		path   string
		code   int
	}{
		{http.MethodOptions, "/a", http.StatusNoContent},
		{http.MethodPost, "/a", http.StatusMethodNotAllowed},
		{http.MethodGet, "/missing", http.StatusNotFound},
	} {
		if rec := do(r, tc.method, tc.path); rec.Code != tc.code {
			t.Fatalf("%s %s = %d, want %d", tc.method, tc.path, rec.Code, tc.code)
		}
	}

	if got := strings.Join(seen, ","); got != "OPTIONS,POST,GET" {
		t.Fatalf("middleware calls = %q, want OPTIONS,POST,GET", got)
	}
}

func TestMiddlewareCanShortCircuitAutoOptions(t *testing.T) {
	r := router.New(router.WithAutoOptions())
	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			if req.Method == http.MethodOptions {
				w.Header().Set("Access-Control-Allow-Origin", "*")
				w.WriteHeader(http.StatusOK)
				return
			}
			next.ServeHTTP(w, req)
		})
	})
	r.GET("/a", writeString("a"))

	rec := do(r, http.MethodOptions, "/a")
	if rec.Code != http.StatusOK || rec.Header().Get("Access-Control-Allow-Origin") != "*" {
		t.Fatalf("preflight = %d ACAO=%q", rec.Code, rec.Header().Get("Access-Control-Allow-Origin"))
	}
}

func TestMiddleware(t *testing.T) {
	r := router.New()
	var order []string

	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			order = append(order, "a:"+req.PathValue("id"))
			next.ServeHTTP(w, req)
		})
	})
	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			order = append(order, "b")
			next.ServeHTTP(w, req)
		})
	})
	r.GET("/u/:id", func(w http.ResponseWriter, _ *http.Request) {
		order = append(order, "handler")
	})

	rec := do(r, "GET", "/u/5")
	if rec.Code != 200 {
		t.Fatalf("code = %d", rec.Code)
	}
	want := []string{"a:5", "b", "handler"}
	if strings.Join(order, ",") != strings.Join(want, ",") {
		t.Fatalf("order = %v, want %v", order, want)
	}

	order = nil
	do(r, "GET", "/missing")
	if strings.Join(order, ",") != "a:,b" {
		t.Fatalf("middleware order on 404 = %v, want [a: b]", order)
	}
}

func TestUseAfterRoutes(t *testing.T) {
	r := router.New()
	r.GET("/a", writeString("a"))

	called := false
	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			called = true
			next.ServeHTTP(w, req)
		})
	})

	rec := do(r, "GET", "/a")
	if rec.Code != 200 || !called {
		t.Fatalf("middleware after routes: code=%d called=%v", rec.Code, called)
	}
}

func TestCustomMethod(t *testing.T) {
	r := router.New()
	r.HandleFunc("PURGE", "/cache/:key", writeString("purged"))

	rec := do(r, "PURGE", "/cache/home")
	if rec.Code != 200 || rec.Body.String() != "purged" {
		t.Fatalf("PURGE = %d %q", rec.Code, rec.Body.String())
	}
}

func TestRouterTreeOptions(t *testing.T) {
	r := router.New(router.WithTreeOptions(rx.WithCaseInsensitive()))
	r.GET("/Users/:id", writeString("ok"))

	for _, path := range []string{"/users/1", "/USERS/1", "/Users/1"} {
		if rec := do(r, "GET", path); rec.Code != 200 {
			t.Fatalf("GET %s = %d", path, rec.Code)
		}
	}
}

func TestTrailingSlashRedirect(t *testing.T) {
	r := router.New()
	r.GET("/users", writeString("list"))
	r.POST("/users", writeString("create"))
	r.GET("/users/:id", func(w http.ResponseWriter, req *http.Request) {
		fmt.Fprintf(w, "user:%s", req.PathValue("id"))
	})
	r.GET("/files/*path", func(w http.ResponseWriter, req *http.Request) {
		io.WriteString(w, "file:"+req.PathValue("path"))
	})

	cases := []struct {
		method   string
		path     string
		code     int
		location string
	}{
		{"GET", "/users/", 301, "/users"},
		{"GET", "/users/?page=2", 301, "/users?page=2"},
		{"POST", "/users/", 307, "/users"},
		{"HEAD", "/users/", 307, "/users"},
		{"GET", "/users/42/", 301, "/users/42"},
		{"GET", "/files", 301, "/files/"},
	}
	for _, tc := range cases {
		rec := do(r, tc.method, tc.path)
		if rec.Code != tc.code {
			t.Fatalf("%s %q = %d, want %d", tc.method, tc.path, rec.Code, tc.code)
		}
		if got := rec.Header().Get("Location"); got != tc.location {
			t.Fatalf("%s %q Location = %q, want %q", tc.method, tc.path, got, tc.location)
		}
	}

	// Only the requested method is considered, matching Gin: a path that exists
	// solely under another method still falls through to the 404/405 path.
	if rec := do(r, "GET", "/nope/"); rec.Code != 404 {
		t.Fatalf("GET /nope/ = %d, want 404", rec.Code)
	}

	// Empty trailing segments are distinct resources, not trailing-slash forms.
	noClean := router.New(router.WithoutPathCleaning())
	noClean.GET("/", writeString("root"))
	noClean.GET("/users", writeString("list"))
	for _, path := range []string{"//", "///", "/users//"} {
		if rec := do(noClean, "GET", path); rec.Code != 404 {
			t.Fatalf("GET %q = %d, want 404", path, rec.Code)
		}
	}

	// WithoutTrailingSlashRedirect disables the behavior entirely.
	disabled := router.New(router.WithoutTrailingSlashRedirect())
	disabled.GET("/users", writeString("list"))
	if rec := do(disabled, "GET", "/users/"); rec.Code != 404 {
		t.Fatalf("GET /users/ with redirect disabled = %d, want 404", rec.Code)
	}
}

func TestTrailingSlashRedirectCaseInsensitive(t *testing.T) {
	r := router.New(router.WithTreeOptions(rx.WithCaseInsensitive()))
	r.GET("/Users/:id", writeString("ok"))

	rec := do(r, "GET", "/USERS/42/")
	if rec.Code != 301 {
		t.Fatalf("GET /USERS/42/ = %d, want 301", rec.Code)
	}
	if got := rec.Header().Get("Location"); got != "/USERS/42" {
		t.Fatalf("Location = %q, want /USERS/42", got)
	}
}

func TestRouterCaseInsensitivePathValue(t *testing.T) {
	r := router.New(router.WithTreeOptions(rx.WithCaseInsensitive()))
	r.GET("/Users/:userID/Posts/:PostID", func(w http.ResponseWriter, req *http.Request) {
		fmt.Fprintf(w, "%s/%s", req.PathValue("userID"), req.PathValue("PostID"))
	})
	r.GET("/Files/*FilePath", func(w http.ResponseWriter, req *http.Request) {
		io.WriteString(w, req.PathValue("FilePath"))
	})

	rec := do(r, "GET", "/users/42/posts/99")
	if rec.Code != 200 || rec.Body.String() != "42/99" {
		t.Fatalf("case-insensitive PathValue = %d %q", rec.Code, rec.Body.String())
	}

	rec = do(r, "GET", "/FILES/a/b.txt")
	if rec.Code != 200 || rec.Body.String() != "/a/b.txt" {
		t.Fatalf("case-insensitive catch-all PathValue = %d %q", rec.Code, rec.Body.String())
	}
}

func TestPanics(t *testing.T) {
	t.Run("duplicate", func(t *testing.T) {
		r := router.New()
		r.GET("/a", writeString("a"))
		expectPanic(t, func() { r.GET("/a", writeString("b")) })
	})
	t.Run("duplicate wildcard name", func(t *testing.T) {
		r := router.New()
		expectPanic(t, func() { r.GET("/orgs/:id/users/:id", writeString("x")) })
	})
	t.Run("shadowed wildcard name", func(t *testing.T) {
		r := router.New()
		expectPanic(t, func() { r.GET("/:id/:ID", writeString("x")) })
	})
	t.Run("nil handler", func(t *testing.T) {
		r := router.New()
		expectPanic(t, func() { r.Handle("GET", "/a", nil) })
		expectPanic(t, func() { r.HandleFunc("GET", "/b", nil) })
	})
	t.Run("invalid method", func(t *testing.T) {
		invalid := []string{"", "GE T", "GET,POST", "G:ET", "GET/POST", "GET\x00", "GET\x7f"}
		for _, method := range invalid {
			t.Run(fmt.Sprintf("%q", method), func(t *testing.T) {
				r := router.New()
				expectPanic(t, func() { r.HandleFunc(method, "/a", writeString("a")) })
			})
		}
	})
	t.Run("valid custom method tokens", func(t *testing.T) {
		for i, method := range []string{"PURGE", "M-SEARCH", "F!OO", "m_get"} {
			path := fmt.Sprintf("/custom/%d", i)
			r := router.New()
			r.Handle(method, path, writeString("ok"))
			rec := do(r, method, path)
			if rec.Code != http.StatusOK || rec.Body.String() != "ok" {
				t.Fatalf("%s %s = %d %q", method, path, rec.Code, rec.Body.String())
			}
		}
	})
	t.Run("invalid method through group", func(t *testing.T) {
		g := router.New().Group("/api")
		expectPanic(t, func() { g.Handle("GET,POST", "/users", writeString("x")) })
	})
}

func expectPanic(t *testing.T, fn func()) {
	t.Helper()
	defer func() {
		if recover() == nil {
			t.Fatal("expected panic")
		}
	}()
	fn()
}

func expectServingStateError(t *testing.T, wantOp string, fn func()) {
	t.Helper()
	defer func() {
		rec := recover()
		if rec == nil {
			t.Fatal("expected panic with *router.ServingStateError")
		}
		err, ok := rec.(*router.ServingStateError)
		if !ok {
			t.Fatalf("panic = %T(%v), want *router.ServingStateError", rec, rec)
		}
		if err.Op != wantOp {
			t.Fatalf("ServingStateError.Op = %q, want %q", err.Op, wantOp)
		}
	}()
	fn()
}

func TestRegistrationAfterServingPanics(t *testing.T) {
	noopMW := func(next http.Handler) http.Handler { return next }

	t.Run("direct router", func(t *testing.T) {
		r := router.New()
		r.GET("/health", writeString("ok"))
		api := r.Group("/api")

		if rec := do(r, http.MethodGet, "/health"); rec.Code != 200 {
			t.Fatalf("setup-serving GET /health = %d, want 200", rec.Code)
		}

		expectServingStateError(t, "Handle", func() { r.GET("/late", writeString("late")) })
		expectServingStateError(t, "Use", func() { r.Use(noopMW) })
		expectServingStateError(t, "Group", func() { r.Group("/late") })
		expectServingStateError(t, "Handle", func() { api.GET("/late", writeString("late")) })
		expectServingStateError(t, "Use", func() { api.Use(noopMW) })

		// The panics are ordinary recoverable panics at the call site, and
		// nothing was mutated: existing routes still serve, late ones 404.
		if rec := do(r, http.MethodGet, "/health"); rec.Code != 200 {
			t.Fatalf("GET /health after rejected registrations = %d, want 200", rec.Code)
		}
		if rec := do(r, http.MethodGet, "/late"); rec.Code != http.StatusNotFound {
			t.Fatalf("GET /late = %d, want 404 (registration after serving mutated state)", rec.Code)
		}
		if rec := do(r, http.MethodGet, "/api/late"); rec.Code != http.StatusNotFound {
			t.Fatalf("GET /api/late = %d, want 404 (group registration after serving mutated state)", rec.Code)
		}
	})

	t.Run("mounted sub-router", func(t *testing.T) {
		root := router.New()
		sub := router.New()
		root.Mount("/api", sub)
		sub.GET("/before", writeString("before"))

		if rec := do(root, http.MethodGet, "/api/before"); rec.Code != 200 {
			t.Fatalf("setup-serving GET /api/before = %d, want 200", rec.Code)
		}

		// sub itself never entered ServeHTTP, but registration through it
		// would mutate the serving root's tables, so it must panic before
		// mutating sub either.
		expectServingStateError(t, "Handle", func() { sub.GET("/late", writeString("late")) })
		expectServingStateError(t, "Use", func() { sub.Use(noopMW) })

		if rec := do(root, http.MethodGet, "/api/late"); rec.Code != http.StatusNotFound {
			t.Fatalf("root GET /api/late = %d, want 404", rec.Code)
		}
		if rec := do(sub, http.MethodGet, "/late"); rec.Code != http.StatusNotFound {
			t.Fatalf("sub GET /late = %d, want 404 (partial registration on sub)", rec.Code)
		}
		if rec := do(root, http.MethodGet, "/api/before"); rec.Code != 200 {
			t.Fatalf("root GET /api/before = %d, want 200 after rejected registrations", rec.Code)
		}
	})

	t.Run("mount after serving", func(t *testing.T) {
		root := router.New()
		root.GET("/health", writeString("ok"))
		api := root.Group("/v1")
		if rec := do(root, http.MethodGet, "/health"); rec.Code != 200 {
			t.Fatalf("setup-serving GET /health = %d, want 200", rec.Code)
		}

		sub := router.New()
		sub.GET("/ping", writeString("pong"))
		expectServingStateError(t, "Mount", func() { api.Mount(sub) })

		if rec := do(root, http.MethodGet, "/v1/ping"); rec.Code != http.StatusNotFound {
			t.Fatalf("root GET /v1/ping = %d, want 404 (mount wired after serving)", rec.Code)
		}
	})
}

func TestZeroValueRouter(t *testing.T) {
	var r router.Router
	r.GET("/a/:id", func(w http.ResponseWriter, req *http.Request) {
		io.WriteString(w, req.PathValue("id"))
	})

	rec := do(&r, "GET", "/a/9")
	if rec.Code != 200 || rec.Body.String() != "9" {
		t.Fatalf("zero Router = %d %q", rec.Code, rec.Body.String())
	}
}

func TestConcurrentServe(t *testing.T) {
	r := router.New()
	for i := 0; i < 20; i++ {
		path := fmt.Sprintf("/r/%d/:id", i)
		r.GET(path, func(w http.ResponseWriter, req *http.Request) {
			io.WriteString(w, req.PathValue("id"))
		})
	}

	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 200; i++ {
				rec := do(r, "GET", fmt.Sprintf("/r/%d/x", i%20))
				if rec.Code != 200 {
					t.Errorf("code = %d", rec.Code)
					return
				}
			}
		}()
	}
	wg.Wait()
}

func TestRoutePattern(t *testing.T) {
	r := router.New()

	var mwPattern, mwCtxPattern string
	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			mwPattern = req.Pattern
			mwCtxPattern = rx.PatternFromContext(req.Context())
			next.ServeHTTP(w, req)
		})
	})

	r.GET("/health", func(w http.ResponseWriter, req *http.Request) {
		fmt.Fprintf(w, "%s|%s", req.Pattern, rx.PatternFromContext(req.Context()))
	})
	r.GET("/users/:id", func(w http.ResponseWriter, req *http.Request) {
		fmt.Fprintf(w, "%s|%s", req.Pattern, rx.PatternFromContext(req.Context()))
	})
	r.GET("/files/*path", func(w http.ResponseWriter, req *http.Request) {
		fmt.Fprintf(w, "%s|%s", req.Pattern, rx.PatternFromContext(req.Context()))
	})

	cases := []struct {
		path string
		want string
	}{
		{"/health", "/health"},
		{"/users/42", "/users/:id"},
		{"/files/a/b.css", "/files/*path"},
	}
	for _, tc := range cases {
		mwPattern, mwCtxPattern = "", ""
		rec := do(r, "GET", tc.path)
		if rec.Code != 200 {
			t.Fatalf("GET %s = %d", tc.path, rec.Code)
		}
		wantBody := tc.want + "|" + tc.want
		if rec.Body.String() != wantBody {
			t.Fatalf("GET %s handler got %q, want %q", tc.path, rec.Body.String(), wantBody)
		}
		if mwPattern != tc.want || mwCtxPattern != tc.want {
			t.Fatalf("GET %s middleware got (%q, %q), want %q", tc.path, mwPattern, mwCtxPattern, tc.want)
		}
	}
}

func TestEscapedSlashRoutesOnDecodedPath(t *testing.T) {
	// Documented deviation from net/http ServeMux: routing uses the decoded
	// req.URL.Path, so %2F acts as a separator and never reaches a :param as
	// a literal slash. This test locks that behavior in place.
	r := router.New()
	r.GET("/a/:x/:id", func(w http.ResponseWriter, req *http.Request) {
		fmt.Fprintf(w, "param:%s", req.PathValue("id"))
	})
	r.GET("/a/b/c", writeString("static"))

	rec := do(r, http.MethodGet, "/a/b%2fc")
	if rec.Code != 200 || rec.Body.String() != "static" {
		t.Fatalf("GET /a/b%%2fc = %d %q, want static /a/b/c handler (decoded-path routing)", rec.Code, rec.Body.String())
	}

	rec = do(r, http.MethodGet, "/a/b%2fd")
	if rec.Code != 200 || rec.Body.String() != "param:d" {
		t.Fatalf("GET /a/b%%2fd = %d %q, want param handler with id=d", rec.Code, rec.Body.String())
	}
}

func TestPathCleaning(t *testing.T) {
	register := func(r *router.Router) {
		r.GET("/users/:id", func(w http.ResponseWriter, req *http.Request) {
			fmt.Fprintf(w, "user:%s", req.PathValue("id"))
		})
		r.GET("/files/*path", func(w http.ResponseWriter, req *http.Request) {
			fmt.Fprintf(w, "file:%s", req.PathValue("path"))
		})
	}

	t.Run("default enabled", func(t *testing.T) {
		r := router.New()
		register(r)

		cases := []struct {
			path string
			want string
		}{
			{"/users/../users/42", "/users/42"},
			{"//users//42", "/users/42"},
			{"/users/./7", "/users/7"},
			{"/files/a/../b.css", "/files/b.css"},
			{"//files//", "/files/"},
			{"/users/../users/42?x=1", "/users/42?x=1"},
		}
		for _, tc := range cases {
			rec := do(r, "GET", tc.path)
			if rec.Code != http.StatusPermanentRedirect {
				t.Fatalf("GET %s = %d, want 308", tc.path, rec.Code)
			}
			if got := rec.Header().Get("Location"); got != tc.want {
				t.Fatalf("GET %s Location = %q, want %q", tc.path, got, tc.want)
			}
		}

		// Canonical paths are served directly, including a trailing slash.
		for _, tc := range []struct {
			path string
			want string
		}{
			{"/users/42", "user:42"},
			{"/files/", "file:/"},
		} {
			rec := do(r, "GET", tc.path)
			if rec.Code != 200 || rec.Body.String() != tc.want {
				t.Fatalf("GET %s = %d %q, want 200 %q", tc.path, rec.Code, rec.Body.String(), tc.want)
			}
		}
	})

	t.Run("non-GET methods redirect consistently", func(t *testing.T) {
		r := router.New()
		register(r)

		for _, method := range []string{"POST", "PUT", "PATCH", "DELETE", "HEAD"} {
			rec := do(r, method, "//users//42")
			if rec.Code != http.StatusPermanentRedirect || rec.Header().Get("Location") != "/users/42" {
				t.Fatalf("%s //users//42 = %d Location=%q", method, rec.Code, rec.Header().Get("Location"))
			}
		}
	})

	t.Run("redirects bypass middleware and handlers", func(t *testing.T) {
		r := router.New()
		register(r)
		called := false
		r.Use(func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				called = true
				next.ServeHTTP(w, req)
			})
		})

		rec := do(r, "GET", "/users/../users/42")
		if rec.Code != http.StatusPermanentRedirect || called {
			t.Fatalf("unclean path = %d middlewareCalled=%v, want 308 and false", rec.Code, called)
		}
	})

	t.Run("zero value enabled", func(t *testing.T) {
		var r router.Router
		register(&r)

		rec := do(&r, "GET", "//users/../users/9")
		if rec.Code != http.StatusPermanentRedirect || rec.Header().Get("Location") != "/users/9" {
			t.Fatalf("zero Router = %d Location=%q", rec.Code, rec.Header().Get("Location"))
		}
	})

	t.Run("disabled", func(t *testing.T) {
		r := router.New(router.WithoutPathCleaning())
		register(r)

		for _, path := range []string{"/users/../users/42", "//users//42"} {
			rec := do(r, "GET", path)
			if rec.Code != http.StatusNotFound {
				t.Fatalf("GET %s with WithoutPathCleaning = %d, want 404", path, rec.Code)
			}
		}
		// Raw catch-all keeps uncleaned path when disabled.
		rec := do(r, "GET", "/files/a/../b.css")
		if rec.Code != 200 || rec.Body.String() != "file:/a/../b.css" {
			t.Fatalf("GET /files/a/../b.css = %d %q", rec.Code, rec.Body.String())
		}
	})
}

func TestWorstCasePathsAndCleaning(t *testing.T) {
	r := router.New()
	r.GET("/", writeString("root"))
	r.GET("/users", writeString("users-index"))
	r.GET("/users/", writeString("users-slash"))
	r.GET("/users/:id", func(w http.ResponseWriter, req *http.Request) {
		fmt.Fprintf(w, "user:%s", req.PathValue("id"))
	})

	t.Run("nil URL and non-slash paths", func(t *testing.T) {
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, &http.Request{Method: http.MethodGet})
		if rec.Code != http.StatusNotFound {
			t.Fatalf("nil URL code = %d, want 404", rec.Code)
		}

		for _, raw := range []string{"", "users", "relative/path"} {
			rec = httptest.NewRecorder()
			r.ServeHTTP(rec, &http.Request{Method: http.MethodGet, URL: &url.URL{Path: raw}})
			if rec.Code != http.StatusNotFound {
				t.Fatalf("raw path %q code = %d, want 404", raw, rec.Code)
			}
		}
	})

	t.Run("traversal and trailing slash preservation", func(t *testing.T) {
		cases := []struct {
			raw   string
			clean string
		}{
			{"/../../../../", "/"},
			{"/users/42/../../", "/"},
			{"/users/42/../", "/users/"},
			{"/users/42/..", "/users"},
			{"///users///99", "/users/99"},
			{"/././.", "/"},
			{"/users/42/../../missing", "/missing"},
		}
		for _, tc := range cases {
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			req.URL.Path = tc.raw
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, req)
			if rec.Code != http.StatusPermanentRedirect || rec.Header().Get("Location") != tc.clean {
				t.Fatalf("GET %q = %d Location=%q, want 308 Location=%q", tc.raw, rec.Code, rec.Header().Get("Location"), tc.clean)
			}
			// Redirecting must never rewrite the request the caller still owns.
			if req.URL.Path != tc.raw {
				t.Fatalf("req.URL.Path mutated from %q to %q", tc.raw, req.URL.Path)
			}
		}
	})

	t.Run("canonical paths still serve", func(t *testing.T) {
		for _, tc := range []struct {
			path string
			body string
		}{
			{"/", "root"},
			{"/users", "users-index"},
			{"/users/", "users-slash"},
			{"/users/42", "user:42"},
		} {
			rec := do(r, http.MethodGet, tc.path)
			if rec.Code != http.StatusOK || rec.Body.String() != tc.body {
				t.Fatalf("GET %s = %d %q, want 200 %q", tc.path, rec.Code, rec.Body.String(), tc.body)
			}
		}
	})

	t.Run("control characters and backslashes rejected", func(t *testing.T) {
		cases := []string{
			"/users/\x00",
			"/users/\x01",
			"/users/\x1f",
			"/users/\x7f",
			`/users/a\b`,
		}
		for _, raw := range cases {
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			req.URL.Path = raw
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, req)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("GET %q = %d, want 400", raw, rec.Code)
			}
		}

		// Percent-encoded NUL decodes into URL.Path and is rejected too.
		rec := do(r, http.MethodGet, "/users/%00")
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("GET /users/%%00 = %d, want 400", rec.Code)
		}
	})

	t.Run("control characters rejected without path cleaning", func(t *testing.T) {
		raw := router.New(router.WithoutPathCleaning())
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.URL.Path = "/files/\x00"
		rec := httptest.NewRecorder()
		raw.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("GET /files/\\x00 = %d, want 400", rec.Code)
		}
	})

	t.Run("very long unclean path", func(t *testing.T) {
		longSeg := strings.Repeat("x", 8192)
		rec := do(r, http.MethodGet, "/users/../users/"+longSeg)
		want := "/users/" + longSeg
		if rec.Code != http.StatusPermanentRedirect || rec.Header().Get("Location") != want {
			t.Fatalf("long unclean path failed: code=%d Location=%q", rec.Code, rec.Header().Get("Location"))
		}
	})
}

func TestWorstCase405AndOptions(t *testing.T) {
	var mwCalled int
	r := router.New(router.WithAutoOptions())
	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			mwCalled++
			next.ServeHTTP(w, req)
		})
	})

	r.DELETE("/items/:id", writeString("del"))
	r.PATCH("/items/:id", writeString("patch"))
	r.POST("/items/:id", writeString("post"))
	r.PUT("/items/:id", writeString("put"))
	r.GET("/items/:id", writeString("get"))
	r.HandleFunc("PURGE", "/items/:id", writeString("purge"))

	// 405 on a wildcard path: sorted Allow header includes the HEAD fallback and
	// global middleware still runs.
	rec := do(r, "TRACE", "/items/123")
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("code = %d, want 405", rec.Code)
	}
	wantAllow := "DELETE, GET, HEAD, PATCH, POST, PURGE, PUT"
	if got := rec.Header().Get("Allow"); got != wantAllow {
		t.Fatalf("Allow = %q, want %q", got, wantAllow)
	}
	if mwCalled != 1 {
		t.Fatalf("middleware called %d times on 405, want 1", mwCalled)
	}

	// Auto OPTIONS on a wildcard path returns 204 and also runs middleware.
	rec = do(r, http.MethodOptions, "/items/123")
	if rec.Code != http.StatusNoContent || rec.Header().Get("Allow") != wantAllow {
		t.Fatalf("OPTIONS = %d Allow=%q", rec.Code, rec.Header().Get("Allow"))
	}
	if mwCalled != 2 {
		t.Fatalf("middleware called %d times on auto-OPTIONS, want 2", mwCalled)
	}

	// OPTIONS on an unknown path returns 404 and runs middleware.
	rec = do(r, http.MethodOptions, "/unknown")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("OPTIONS /unknown = %d, want 404", rec.Code)
	}
	if mwCalled != 3 {
		t.Fatalf("middleware called %d times on 404, want 3", mwCalled)
	}

	// HEAD fallback invokes middleware and preserves params/pattern.
	rec = do(r, http.MethodHead, "/items/123")
	if rec.Code != 200 || mwCalled != 4 {
		t.Fatalf("HEAD fallback code=%d mwCalled=%d", rec.Code, mwCalled)
	}
}

func TestCloneContextAndAsyncSafety(t *testing.T) {
	r := router.New()
	done := make(chan string, 1)
	var capturedCtx context.Context

	r.GET("/jobs/:id/:kind", func(w http.ResponseWriter, req *http.Request) {
		cloned := router.CloneContext(req.Context())
		go func(ctx context.Context) {
			p := rx.ParamsFromContext(ctx)
			pat := rx.PatternFromContext(ctx)
			done <- fmt.Sprintf("%s|%s|%s", pat, p.Get("id"), p.Get("kind"))
		}(cloned)
		w.WriteHeader(http.StatusAccepted)
	})
	r.GET("/async/:id", func(w http.ResponseWriter, req *http.Request) {
		if capturedCtx == nil {
			capturedCtx = router.DetachContext(req.Context())
		}
		w.WriteHeader(http.StatusOK)
	})

	rec := do(r, http.MethodGet, "/jobs/42/export")
	if rec.Code != http.StatusAccepted {
		t.Fatalf("code = %d", rec.Code)
	}
	if got := <-done; got != "/jobs/:id/:kind|42|export" {
		t.Fatalf("async cloned context = %q", got)
	}

	// Nil and empty contexts must not panic.
	if router.CloneContext(nil) == nil {
		t.Fatal("CloneContext(nil) returned nil")
	}
	if router.DetachContext(nil) == nil {
		t.Fatal("DetachContext(nil) returned nil")
	}
	// DetachContext always returns a detached context, even when it carries no
	// params: values are preserved and parent cancellation must not propagate.
	type detachKey struct{}
	bg := context.WithValue(context.Background(), detachKey{}, "kept")
	detachedBg := router.CloneContext(bg)
	if detachedBg == nil {
		t.Fatal("CloneContext without params returned nil")
	}
	if got, _ := detachedBg.Value(detachKey{}).(string); got != "kept" {
		t.Fatalf("CloneContext without params dropped value = %q", got)
	}
	if _, ok := detachedBg.Deadline(); ok {
		t.Fatal("CloneContext without params kept a deadline")
	}
	{
		cancelCtx, cancelNoParams := context.WithCancel(context.Background())
		detachedNoParams := router.DetachContext(cancelCtx)
		cancelNoParams()
		if err := detachedNoParams.Err(); err != nil {
			t.Fatalf("DetachContext without params not detached: %v", err)
		}
	}

	// DetachContext must survive parent cancellation and subsequent pooled ServeHTTP calls.
	parentCtx, cancel := context.WithCancel(context.Background())
	req := httptest.NewRequest(http.MethodGet, "/async/first", nil).WithContext(parentCtx)
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	cancel()

	// Reuse the params pool with a different request before reading capturedCtx.
	if rec2 := do(r, http.MethodGet, "/async/second"); rec2.Code != http.StatusOK {
		t.Fatalf("second code = %d", rec2.Code)
	}

	if err := capturedCtx.Err(); err != nil {
		t.Fatalf("detached context canceled: %v", err)
	}
	if got := rx.ParamsFromContext(capturedCtx).Get("id"); got != "first" {
		t.Fatalf("detached params id = %q, want %q", got, "first")
	}
	if got := rx.PatternFromContext(capturedCtx); got != "/async/:id" {
		t.Fatalf("detached pattern = %q, want %q", got, "/async/:id")
	}
}

func TestNilOptionsAndMiddlewareShortCircuit(t *testing.T) {
	r := router.New(nil)
	r.Use(nil)
	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			if req.PathValue("id") == "blocked" {
				http.Error(w, "forbidden", http.StatusForbidden)
				return
			}
			next.ServeHTTP(w, req)
		})
	})

	handlerCalled := false
	r.GET("/users/:id", func(w http.ResponseWriter, req *http.Request) {
		handlerCalled = true
		fmt.Fprint(w, req.PathValue("id"))
	})

	rec := do(r, http.MethodGet, "/users/blocked")
	if rec.Code != http.StatusForbidden || handlerCalled {
		t.Fatalf("short-circuit failed: code=%d handlerCalled=%v", rec.Code, handlerCalled)
	}

	rec = do(r, http.MethodGet, "/users/ok")
	if rec.Code != 200 || rec.Body.String() != "ok" || !handlerCalled {
		t.Fatalf("allowed request failed: code=%d body=%q", rec.Code, rec.Body.String())
	}
}
