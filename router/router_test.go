package router_test

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/hend/rx"
	"github.com/hend/rx/router"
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
	r.GET("/a", writeString("body"))

	rec := do(r, "HEAD", "/a")
	if rec.Code != 200 || rec.Body.String() != "body" {
		t.Fatalf("HEAD fallback = %d %q", rec.Code, rec.Body.String())
	}

	r.HEAD("/a", writeString("head"))
	rec = do(r, "HEAD", "/a")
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

func TestAutoOptions(t *testing.T) {
	r := router.New()
	r.GET("/a", writeString("a"))
	r.POST("/a", writeString("a"))

	rec := do(r, "OPTIONS", "/a")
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

	disabled := router.New(router.WithoutAutoOptions())
	disabled.GET("/a", writeString("a"))
	rec = do(disabled, "OPTIONS", "/a")
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("disabled OPTIONS code = %d", rec.Code)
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
	if len(order) != 0 {
		t.Fatalf("middleware ran on 404: %v", order)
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
	r := router.New(router.WithTreeOptions(
		rx.WithCaseInsensitive(),
		rx.WithIgnoreTrailingSlash(),
	))
	r.GET("/Users/:id", writeString("ok"))

	for _, path := range []string{"/users/1", "/USERS/1/", "/Users/1"} {
		if rec := do(r, "GET", path); rec.Code != 200 {
			t.Fatalf("GET %s = %d", path, rec.Code)
		}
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
		r := router.New()
		expectPanic(t, func() { r.HandleFunc("", "/a", writeString("a")) })
		expectPanic(t, func() { r.HandleFunc("GE T", "/a", writeString("a")) })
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
	r := router.New()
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

	// 405 on wildcard path: sorted Allow header includes HEAD fallback, middleware not called.
	rec := do(r, "TRACE", "/items/123")
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("code = %d, want 405", rec.Code)
	}
	wantAllow := "DELETE, GET, HEAD, PATCH, POST, PURGE, PUT"
	if got := rec.Header().Get("Allow"); got != wantAllow {
		t.Fatalf("Allow = %q, want %q", got, wantAllow)
	}
	if mwCalled != 0 {
		t.Fatalf("middleware called %d times on 405", mwCalled)
	}

	// Auto OPTIONS on wildcard path returns 204 without running middleware.
	rec = do(r, http.MethodOptions, "/items/123")
	if rec.Code != http.StatusNoContent || rec.Header().Get("Allow") != wantAllow {
		t.Fatalf("OPTIONS = %d Allow=%q", rec.Code, rec.Header().Get("Allow"))
	}
	if mwCalled != 0 {
		t.Fatalf("middleware called %d times on auto-OPTIONS", mwCalled)
	}

	// OPTIONS on unknown path returns 404, not 204.
	rec = do(r, http.MethodOptions, "/unknown")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("OPTIONS /unknown = %d, want 404", rec.Code)
	}

	// HEAD fallback invokes middleware and preserves params/pattern.
	rec = do(r, http.MethodHead, "/items/123")
	if rec.Code != 200 || mwCalled != 1 {
		t.Fatalf("HEAD fallback code=%d mwCalled=%d", rec.Code, mwCalled)
	}
}

func TestCloneContextAndAsyncSafety(t *testing.T) {
	r := router.New()
	done := make(chan string, 1)

	r.GET("/jobs/:id/:kind", func(w http.ResponseWriter, req *http.Request) {
		cloned := router.CloneContext(req.Context())
		go func(ctx context.Context) {
			p := rx.ParamsFromContext(ctx)
			pat := rx.PatternFromContext(ctx)
			done <- fmt.Sprintf("%s|%s|%s", pat, p.Get("id"), p.Get("kind"))
		}(cloned)
		w.WriteHeader(http.StatusAccepted)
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
	bg := context.Background()
	if router.CloneContext(bg) != bg {
		t.Fatal("CloneContext without params should return ctx unchanged")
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

func TestConcurrentServeAndLiveMutation(t *testing.T) {
	root := router.New()
	sub := router.New()
	root.Mount("/live", sub)

	for i := 0; i < 10; i++ {
		sub.GET("/static/"+strconv.Itoa(i), writeString("ok"))
	}

	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 150; i++ {
				switch i % 4 {
				case 0:
					rec := do(root, http.MethodGet, "/live/static/"+strconv.Itoa(i%10))
					if rec.Code != 200 {
						t.Errorf("GET static code = %d", rec.Code)
						return
					}
				case 1:
					rec := do(root, http.MethodPost, "/live/static/0")
					if rec.Code != http.StatusMethodNotAllowed {
						t.Errorf("POST static code = %d", rec.Code)
						return
					}
				case 2:
					rec := do(root, http.MethodOptions, "/live/static/0")
					if rec.Code != http.StatusNoContent {
						t.Errorf("OPTIONS static code = %d", rec.Code)
						return
					}
				case 3:
					rec := do(root, http.MethodGet, "/missing/"+strconv.Itoa(i))
					if rec.Code != http.StatusNotFound {
						t.Errorf("GET missing code = %d", rec.Code)
						return
					}
				}
			}
		}(g)
	}

	// Mutate mounted sub-router and middleware concurrently while ServeHTTP runs.
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 10; i < 40; i++ {
			sub.GET("/dyn/"+strconv.Itoa(i)+"/:id", func(w http.ResponseWriter, req *http.Request) {
				io.WriteString(w, req.PathValue("id"))
			})
			if i%10 == 0 {
				sub.Use(func(next http.Handler) http.Handler {
					return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
						next.ServeHTTP(w, req)
					})
				})
			}
		}
	}()
	wg.Wait()
}
