package router_test

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"

	"github.com/hend/rx/router"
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
