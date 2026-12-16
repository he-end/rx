package router_test

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"

	"github.com/yaudahsi/rx/router"
)

func ExampleRouter() {
	r := router.New()
	r.GET("/users/:id", func(w http.ResponseWriter, req *http.Request) {
		fmt.Fprintf(w, "user %s", req.PathValue("id"))
	})

	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/users/42", nil))
	fmt.Println(rec.Code, rec.Body.String())

	// Output:
	// 200 user 42
}

func ExampleRouter_Use() {
	r := router.New()
	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			w.Header().Set("X-User", req.PathValue("id"))
			next.ServeHTTP(w, req)
		})
	})
	r.GET("/users/:id", func(w http.ResponseWriter, _ *http.Request) {
		io.WriteString(w, "ok")
	})

	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/users/7", nil))
	fmt.Println(rec.Code, rec.Header().Get("X-User"), rec.Body.String())

	// Output:
	// 200 7 ok
}

func ExampleRouter_Group() {
	r := router.New()
	api := r.Group("/api", func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			w.Header().Set("X-Group", "api")
			next.ServeHTTP(w, req)
		})
	})
	api.GET("/users/:id", func(w http.ResponseWriter, req *http.Request) {
		fmt.Fprintf(w, "api user %s", req.PathValue("id"))
	})

	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/users/42", nil))
	fmt.Println(rec.Code, rec.Header().Get("X-Group"), rec.Body.String())

	// Output:
	// 200 api api user 42
}

func ExampleRouter_Mount() {
	mainAPI := router.New()
	sub := router.New()
	mainAPI.Mount("/api", sub)

	mainAPI.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			w.Header().Set("X-ID", req.PathValue("id"))
			next.ServeHTTP(w, req)
		})
	})
	sub.GET("/users/:id", func(w http.ResponseWriter, req *http.Request) {
		fmt.Fprintf(w, "user %s", req.PathValue("id"))
	})

	rec := httptest.NewRecorder()
	mainAPI.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/users/10", nil))
	fmt.Println(rec.Code, rec.Header().Get("X-ID"), rec.Body.String())

	// Output:
	// 200 10 user 10
}

func ExampleNewGroup() {
	users := router.NewGroup("/users")
	users.GET("/:id", func(w http.ResponseWriter, req *http.Request) {
		fmt.Fprintf(w, "user %s", req.PathValue("id"))
	})

	r := router.New()
	r.Group("/api").AddGroup(users)

	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/users/9", nil))
	fmt.Println(rec.Code, rec.Body.String())

	// Output:
	// 200 user 9
}

func ExampleRouter_AddRoutes() {
	r := router.New()
	r.AddRoutes(
		router.Route{
			Method:  http.MethodGet,
			Pattern: "/health",
			Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				io.WriteString(w, "ok")
			}),
		},
	)

	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/health", nil))
	fmt.Println(rec.Code, rec.Body.String())

	// Output:
	// 200 ok
}
