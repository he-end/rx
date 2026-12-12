package router_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/hend/rx/router"
)

func BenchmarkRouterStatic(b *testing.B) {
	r := router.New()
	r.GET("/api/v1/health", func(w http.ResponseWriter, _ *http.Request) {})

	req := httptest.NewRequest(http.MethodGet, "/api/v1/health", nil)
	rec := httptest.NewRecorder()

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		r.ServeHTTP(rec, req)
	}
}

func BenchmarkRouterParam(b *testing.B) {
	r := router.New()
	r.GET("/api/v1/users/:id", func(w http.ResponseWriter, _ *http.Request) {})

	req := httptest.NewRequest(http.MethodGet, "/api/v1/users/42", nil)
	rec := httptest.NewRecorder()

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		r.ServeHTTP(rec, req)
	}
}

func BenchmarkRouterUncleanPath(b *testing.B) {
	r := router.New()
	r.GET("/api/v1/users/:id", func(w http.ResponseWriter, _ *http.Request) {})

	req := httptest.NewRequest(http.MethodGet, "//api/v1/users/../users/42", nil)
	rec := httptest.NewRecorder()

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		r.ServeHTTP(rec, req)
	}
}

func BenchmarkRouterGroup(b *testing.B) {
	r := router.New()
	api := r.Group("/api/v1", func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			next.ServeHTTP(w, req)
		})
	})
	api.GET("/users/:id", func(w http.ResponseWriter, _ *http.Request) {})

	req := httptest.NewRequest(http.MethodGet, "/api/v1/users/42", nil)
	rec := httptest.NewRecorder()

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		r.ServeHTTP(rec, req)
	}
}

func BenchmarkRouterMount(b *testing.B) {
	mainAPI := router.New()
	sub := router.New()
	sub.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			next.ServeHTTP(w, req)
		})
	})
	mainAPI.Mount("/api/v1", sub)
	sub.GET("/users/:id", func(w http.ResponseWriter, _ *http.Request) {})

	req := httptest.NewRequest(http.MethodGet, "/api/v1/users/42", nil)
	rec := httptest.NewRecorder()

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		mainAPI.ServeHTTP(rec, req)
	}
}

func BenchmarkRouterNotFound(b *testing.B) {
	r := router.New(router.WithNotFound(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})))
	r.GET("/api/v1/users/:id", func(w http.ResponseWriter, _ *http.Request) {})

	req := httptest.NewRequest(http.MethodGet, "/api/v1/missing", nil)
	rec := httptest.NewRecorder()

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		r.ServeHTTP(rec, req)
	}
}

func BenchmarkRouterNotFoundWithMiddleware(b *testing.B) {
	r := router.New(router.WithNotFound(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})))
	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			next.ServeHTTP(w, req)
		})
	})
	r.GET("/api/v1/users/:id", func(w http.ResponseWriter, _ *http.Request) {})

	req := httptest.NewRequest(http.MethodGet, "/api/v1/missing", nil)
	rec := httptest.NewRecorder()

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		r.ServeHTTP(rec, req)
	}
}

func BenchmarkRouterMethodNotAllowed(b *testing.B) {
	r := router.New(router.WithMethodNotAllowed(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})))
	r.GET("/api/v1/users/:id", func(w http.ResponseWriter, _ *http.Request) {})

	req := httptest.NewRequest(http.MethodPost, "/api/v1/users/42", nil)
	rec := httptest.NewRecorder()

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		r.ServeHTTP(rec, req)
	}
}

func BenchmarkRouterAutoOptions(b *testing.B) {
	r := router.New(router.WithAutoOptions())
	r.GET("/api/v1/users/:id", func(w http.ResponseWriter, _ *http.Request) {})
	r.POST("/api/v1/users/:id", func(w http.ResponseWriter, _ *http.Request) {})

	req := httptest.NewRequest(http.MethodOptions, "/api/v1/users/42", nil)
	rec := httptest.NewRecorder()

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		r.ServeHTTP(rec, req)
	}
}
