package router_test

import (
	"fmt"
	"net/http"
	"sync"
	"testing"

	"github.com/yaudahsi/rx/router"
)

// TestConcurrentServeAfterRegistration is the -race regression test for the
// documented model: registration completes first, then requests run in
// parallel reading the route tables.
func TestConcurrentServeAfterRegistration(t *testing.T) {
	const goroutines, requests = 16, 250

	root := router.New()
	root.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			next.ServeHTTP(w, req)
		})
	})
	sub := router.New()
	sub.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			next.ServeHTTP(w, req)
		})
	})
	sub.GET("/items/:id", func(w http.ResponseWriter, req *http.Request) {
		fmt.Fprint(w, req.PathValue("id"))
	})
	root.Mount("/api", sub)
	root.GET("/health", writeString("ok"))

	var wg sync.WaitGroup
	for g := 0; g < goroutines; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < requests; i++ {
				if rec := do(root, http.MethodGet, "/health"); rec.Code != 200 || rec.Body.String() != "ok" {
					t.Errorf("GET /health = %d %q", rec.Code, rec.Body.String())
					return
				}
				id := fmt.Sprintf("%d", i)
				if rec := do(root, http.MethodGet, "/api/items/"+id); rec.Code != 200 || rec.Body.String() != id {
					t.Errorf("GET /api/items/%s = %d %q", id, rec.Code, rec.Body.String())
					return
				}
			}
		}()
	}
	wg.Wait()
}
