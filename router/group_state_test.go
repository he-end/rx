package router_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/yaudahsi/rx/router"
)

func expectGroupStateError(t *testing.T, wantReason string, fn func()) {
	t.Helper()
	defer func() {
		recovered := recover()
		if recovered == nil {
			t.Fatal("expected panic")
		}
		err, ok := recovered.(*router.GroupStateError)
		if !ok {
			t.Fatalf("panic = %T(%v), want *router.GroupStateError", recovered, recovered)
		}
		if err.Reason != wantReason {
			t.Fatalf("seal reason = %q, want %q (error: %v)", err.Reason, wantReason, err)
		}
	}()
	fn()
}

func expectMountOptionError(t *testing.T, wantOptions []string, fn func()) {
	t.Helper()
	defer func() {
		recovered := recover()
		if recovered == nil {
			t.Fatal("expected panic")
		}
		err, ok := recovered.(*router.MountOptionError)
		if !ok {
			t.Fatalf("panic = %T(%v), want *router.MountOptionError", recovered, recovered)
		}
		if got := strings.Join(err.Options, ","); got != strings.Join(wantOptions, ",") {
			t.Fatalf("conflicting options = %v, want %v (error: %v)", err.Options, wantOptions, err)
		}
	}()
	fn()
}

func expectMountConflict(t *testing.T, wantPrefix string, fn func()) {
	t.Helper()
	defer func() {
		recovered := recover()
		if recovered == nil {
			t.Fatal("expected panic")
		}
		err, ok := recovered.(*router.DuplicateMountError)
		if !ok {
			t.Fatalf("panic = %T(%v), want *router.DuplicateMountError", recovered, recovered)
		}
		if err.Prefix != wantPrefix {
			t.Fatalf("prefix = %q, want %q", err.Prefix, wantPrefix)
		}
	}()
	fn()
}

func TestGroupUseKeepsRouterUseLive(t *testing.T) {
	r := router.New()
	api := r.Group("/api")
	api.GET("/x", writeString("x"))

	// The group snapshot was sealed by route registration, but Router.Use is
	// dispatch-time and must stay live for every registered route.
	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			w.Header().Set("X-Global", "1")
			next.ServeHTTP(w, req)
		})
	})

	rec := do(r, http.MethodGet, "/api/x")
	if rec.Code != http.StatusOK || rec.Header().Get("X-Global") != "1" {
		t.Fatalf("GET /api/x = %d X-Global=%q", rec.Code, rec.Header().Get("X-Global"))
	}
}

func TestMountDuplicatePanics(t *testing.T) {
	t.Run("same group", func(t *testing.T) {
		root := router.New()
		sub := router.New()
		g := root.Group("/api")
		g.Mount(sub)
		expectMountConflict(t, "/api", func() { g.Mount(sub) })
	})

	t.Run("router mount twice", func(t *testing.T) {
		root := router.New()
		sub := router.New()
		root.Mount("/api", sub)
		expectMountConflict(t, "/api", func() { root.Mount("/api", sub) })
	})

	t.Run("same prefix different group", func(t *testing.T) {
		root := router.New()
		sub := router.New()
		root.Group("/api").Mount(sub)
		expectMountConflict(t, "/api", func() {
			root.Group("/api", func(next http.Handler) http.Handler { return next }).Mount(sub)
		})
	})

	t.Run("trailing slash is the same prefix", func(t *testing.T) {
		root := router.New()
		sub := router.New()
		root.Mount("/api", sub)
		expectMountConflict(t, "/api/", func() { root.Mount("/api/", sub) })
	})
}

func TestSelfMountIsSnapshot(t *testing.T) {
	r := router.New()
	r.GET("/ping", writeString("pong"))
	r.Group("/v1").Mount(r)

	// Self-mount copies the routes that existed at mount time only; it does not
	// attach a live mount target, so later routes are not propagated.
	r.GET("/late", writeString("late"))

	if rec := do(r, http.MethodGet, "/v1/ping"); rec.Code != http.StatusOK || rec.Body.String() != "pong" {
		t.Fatalf("GET /v1/ping = %d %q", rec.Code, rec.Body.String())
	}
	if rec := do(r, http.MethodGet, "/v1/late"); rec.Code != http.StatusNotFound {
		t.Fatalf("GET /v1/late = %d, want 404 (self-mount is a snapshot)", rec.Code)
	}
}

func TestStandaloneSubGroupCanBeAdded(t *testing.T) {
	users := router.NewGroup("/users")
	posts := users.Group("/posts")
	posts.GET("/:id", func(w http.ResponseWriter, req *http.Request) {
		fmt.Fprint(w, req.PathValue("id"))
	})

	r := router.New()
	r.Group("/api").AddGroup(posts)

	rec := do(r, http.MethodGet, "/api/users/posts/7")
	if rec.Code != http.StatusOK || rec.Body.String() != "7" {
		t.Fatalf("GET /api/users/posts/7 = %d %q", rec.Code, rec.Body.String())
	}
}

func TestGroupStateErrorMessages(t *testing.T) {
	r := router.New()
	g := r.Group("/api")
	g.GET("/x", writeString("x"))

	defer func() {
		recovered := recover()
		err, ok := recovered.(*router.GroupStateError)
		if !ok {
			t.Fatalf("panic = %T(%v), want *router.GroupStateError", recovered, recovered)
		}
		msg := err.Error()
		if !strings.Contains(msg, `prefix "/api"`) || !strings.Contains(msg, "registering a route") {
			t.Fatalf("unexpected message: %s", msg)
		}
	}()
	g.Use(func(next http.Handler) http.Handler { return next })
}
