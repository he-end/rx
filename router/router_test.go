package router_test

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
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

func TestPanics(t *testing.T) {
	t.Run("duplicate", func(t *testing.T) {
		r := router.New()
		r.GET("/a", writeString("a"))
		expectPanic(t, func() { r.GET("/a", writeString("b")) })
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
			{"/users/../users/42", "user:42"},
			{"//users//42", "user:42"},
			{"/users/./7", "user:7"},
			{"/files/a/../b.css", "file:/b.css"},
			{"/files/", "file:/"},
			{"//files//", "file:/"},
		}
		for _, tc := range cases {
			rec := do(r, "GET", tc.path)
			if rec.Code != 200 || rec.Body.String() != tc.want {
				t.Fatalf("GET %s = %d %q, want 200 %q", tc.path, rec.Code, rec.Body.String(), tc.want)
			}
		}
	})

	t.Run("zero value enabled", func(t *testing.T) {
		var r router.Router
		register(&r)

		rec := do(&r, "GET", "//users/../users/9")
		if rec.Code != 200 || rec.Body.String() != "user:9" {
			t.Fatalf("zero Router = %d %q", rec.Code, rec.Body.String())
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
