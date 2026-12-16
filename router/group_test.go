package router_test

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/yaudahsi/rx"
	"github.com/yaudahsi/rx/router"
)

func recordMW(name string, log *[]string) router.Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			*log = append(*log, name)
			next.ServeHTTP(w, req)
		})
	}
}

func TestGroupPrefixAndNested(t *testing.T) {
	r := router.New()

	api := r.Group("/api/")
	api.GET("/", writeString("api-root"))
	// Both "/" and "" inside "/api/" resolve to "/api", so a second GET panics.
	expectPanic(t, func() {
		api.GET("", writeString("api-empty"))
	})

	v1 := api.Group("/v1")
	v1.POST("/users", writeString("v1-create"))
	v1.PUT("/users/:id", func(w http.ResponseWriter, req *http.Request) {
		fmt.Fprintf(w, "put:%s", req.PathValue("id"))
	})
	v1.PATCH("/users/:id", writeString("v1-patch"))
	v1.DELETE("/users/:id", writeString("v1-delete"))
	v1.HEAD("/ping", writeString("v1-head"))
	v1.OPTIONS("/ping", writeString("v1-options"))
	v1.Handle("PURGE", "/cache", writeString("v1-purge"))

	admin := v1.Group("/admin")
	admin.GET("/stats", writeString("admin-stats"))

	rootGroup := r.Group("/")
	rootGroup.GET("/health", writeString("health"))

	emptyGroup := r.Group("")
	emptyGroup.GET("", writeString("root"))

	cases := []struct {
		method string
		path   string
		code   int
		body   string
	}{
		{"GET", "/api", 200, "api-root"},
		{"POST", "/api/v1/users", 200, "v1-create"},
		{"PUT", "/api/v1/users/42", 200, "put:42"},
		{"PATCH", "/api/v1/users/42", 200, "v1-patch"},
		{"DELETE", "/api/v1/users/42", 200, "v1-delete"},
		{"HEAD", "/api/v1/ping", 200, "v1-head"},
		{"OPTIONS", "/api/v1/ping", 200, "v1-options"},
		{"PURGE", "/api/v1/cache", 200, "v1-purge"},
		{"GET", "/api/v1/admin/stats", 200, "admin-stats"},
		{"GET", "/health", 200, "health"},
		{"GET", "/", 200, "root"},
	}
	for _, tc := range cases {
		rec := do(r, tc.method, tc.path)
		if rec.Code != tc.code || rec.Body.String() != tc.body {
			t.Fatalf("%s %s = %d %q, want %d %q", tc.method, tc.path, rec.Code, rec.Body.String(), tc.code, tc.body)
		}
	}
}

func TestGroupPrefixValidation(t *testing.T) {
	valid := []struct {
		prefix  string
		pattern string
		path    string
	}{
		{"", "/health", "/health"},
		{"/", "/health", "/health"},
		{"/api", "users", "/api/users"},
		{"/api/", "/users", "/api/users"},
		{"/v1/:version", "/health", "/v1/1/health"},
	}
	for _, tc := range valid {
		t.Run(fmt.Sprintf("%q", tc.prefix), func(t *testing.T) {
			r := router.New()
			g := r.Group(tc.prefix)
			g.GET(tc.pattern, writeString("ok"))
			if rec := do(r, http.MethodGet, tc.path); rec.Code != http.StatusOK || rec.Body.String() != "ok" {
				t.Fatalf("GET %s = %d %q", tc.path, rec.Code, rec.Body.String())
			}
		})
	}

	invalid := []string{
		"api",
		"///",
		"//api",
		"/api//",
		"/api//v1",
		"/api/.",
		"/api/..",
		"/api/../admin",
		"/api\\admin",
		"/api\x00admin",
		"/api\x1fadmin",
		"/api\x7fadmin",
		"/api?query",
		"/api#fragment",
	}
	for _, prefix := range invalid {
		t.Run(fmt.Sprintf("%q", prefix), func(t *testing.T) {
			r := router.New()
			expectPanic(t, func() { r.Group(prefix) })
		})
	}

	t.Run("nested prefix is validated when subgroup is created", func(t *testing.T) {
		g := router.New().Group("/api")
		expectPanic(t, func() { g.Group("relative") })
	})
}

func TestGroupEmptyPrefixEdgeCases(t *testing.T) {
	r := router.New()
	api := r.Group("/api")
	api.GET("", writeString("api"))

	rec := do(r, "GET", "/api")
	if rec.Code != 200 || rec.Body.String() != "api" {
		t.Fatalf("GET /api = %d %q, want 200 %q", rec.Code, rec.Body.String(), "api")
	}
}

func TestGroupMiddlewareAndOrder(t *testing.T) {
	r := router.New()
	var order []string

	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			order = append(order, "global:"+req.PathValue("id"))
			next.ServeHTTP(w, req)
		})
	})

	api := r.Group("/api", func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			p := rx.ParamsFromContext(req.Context())
			order = append(order, "parent:"+p.Get("id")+":"+req.Pattern)
			next.ServeHTTP(w, req)
		})
	})

	v1 := api.Group("/v1", recordMW("child", &order))
	v1.GET("/users/:id", func(w http.ResponseWriter, req *http.Request) {
		order = append(order, "handler:"+req.PathValue("id"))
		w.WriteHeader(http.StatusOK)
	})

	rec := do(r, "GET", "/api/v1/users/99")
	if rec.Code != 200 {
		t.Fatalf("code = %d", rec.Code)
	}
	want := []string{
		"global:99",
		"parent:99:/api/v1/users/:id",
		"child",
		"handler:99",
	}
	if strings.Join(order, ",") != strings.Join(want, ",") {
		t.Fatalf("order = %v, want %v", order, want)
	}

	// 404 runs global middleware but not route-level group middleware.
	order = nil
	rec = do(r, "GET", "/api/v1/missing")
	if rec.Code != http.StatusNotFound || strings.Join(order, ",") != "global:" {
		t.Fatalf("404 code=%d order=%v, want 404 [global:]", rec.Code, order)
	}
}

func TestGroupMiddlewareOnly(t *testing.T) {
	r := router.New()
	var order []string

	r.GET("/public", func(w http.ResponseWriter, _ *http.Request) {
		order = append(order, "public")
	})

	auth := r.With(recordMW("auth", &order))
	auth.GET("/private", func(w http.ResponseWriter, _ *http.Request) {
		order = append(order, "private")
	})

	admin := r.Group("", recordMW("group-empty", &order))
	admin.With(recordMW("audit", &order)).GET("/admin", func(w http.ResponseWriter, _ *http.Request) {
		order = append(order, "admin")
	})

	do(r, "GET", "/public")
	if strings.Join(order, ",") != "public" {
		t.Fatalf("/public order = %v, want [public]", order)
	}

	order = nil
	do(r, "GET", "/private")
	if strings.Join(order, ",") != "auth,private" {
		t.Fatalf("/private order = %v, want [auth private]", order)
	}

	order = nil
	do(r, "GET", "/admin")
	if strings.Join(order, ",") != "group-empty,audit,admin" {
		t.Fatalf("/admin order = %v, want [group-empty audit admin]", order)
	}
}

func TestGroupUseOrder(t *testing.T) {
	t.Run("Use before registration applies to later routes and sub-groups", func(t *testing.T) {
		r := router.New()
		var order []string

		api := r.Group("/api", recordMW("base", &order))
		api.Use(recordMW("late", &order))
		api.GET("/after", func(w http.ResponseWriter, _ *http.Request) {
			order = append(order, "after")
		})
		child := api.Group("/child", recordMW("child", &order))
		child.GET("/item", func(w http.ResponseWriter, _ *http.Request) {
			order = append(order, "item")
		})

		do(r, "GET", "/api/after")
		if got := strings.Join(order, ","); got != "base,late,after" {
			t.Fatalf("/api/after order = %v, want [base late after]", got)
		}

		order = nil
		do(r, "GET", "/api/child/item")
		if got := strings.Join(order, ","); got != "base,late,child,item" {
			t.Fatalf("/api/child/item order = %v, want [base late child item]", got)
		}
	})

	t.Run("Use after route registration panics", func(t *testing.T) {
		r := router.New()
		api := r.Group("/api")
		api.GET("/x", writeString("x"))
		expectGroupStateError(t, "registering a route", func() {
			api.Use(nil, recordMW("late", new([]string)))
		})
	})

	t.Run("Use after AddRoutes panics", func(t *testing.T) {
		r := router.New()
		api := r.Group("/api")
		api.AddRoutes(router.Route{
			Method:  http.MethodGet,
			Pattern: "/x",
			Handler: writeString("x"),
		})
		expectGroupStateError(t, "registering a route", func() {
			api.Use(recordMW("late", new([]string)))
		})
	})

	t.Run("Use after sub-group creation panics", func(t *testing.T) {
		r := router.New()
		api := r.Group("/api")
		api.Group("/child")
		expectGroupStateError(t, "creating a sub-group", func() {
			api.Use(recordMW("late", new([]string)))
		})
	})

	t.Run("Use after Mount panics", func(t *testing.T) {
		r := router.New()
		sub := router.New()
		sub.GET("/x", writeString("x"))
		api := r.Group("/api")
		api.Mount(sub)
		expectGroupStateError(t, "mounting a sub-router", func() {
			api.Use(recordMW("late", new([]string)))
		})
	})

	t.Run("Use after AddGroup panics", func(t *testing.T) {
		r := router.New()
		sub := router.NewGroup("/sub")
		sub.GET("/x", writeString("x"))
		api := r.Group("/api")
		api.AddGroup(sub)
		expectGroupStateError(t, "mounting a sub-router", func() {
			api.Use(recordMW("late", new([]string)))
		})
	})

	t.Run("empty Use after seal is a no-op", func(t *testing.T) {
		r := router.New()
		api := r.Group("/api")
		api.GET("/x", writeString("x"))
		api.Use(nil)
		api.Use()
	})
}

func TestMount(t *testing.T) {
	t.Run("mount sub-router with middleware and params", func(t *testing.T) {
		var order []string

		sub := router.New()
		sub.Use(recordMW("sub-mw", &order))
		sub.GET("/items/:id", func(w http.ResponseWriter, req *http.Request) {
			order = append(order, "item:"+req.PathValue("id"))
			fmt.Fprint(w, req.PathValue("id"))
		})
		sub.POST("/items", func(w http.ResponseWriter, _ *http.Request) {
			order = append(order, "create-item")
		})
		sub.GET("/files/*path", func(w http.ResponseWriter, req *http.Request) {
			order = append(order, "file:"+req.PathValue("path"))
		})

		root := router.New()
		root.Use(recordMW("root-mw", &order))
		api := root.Group("/api", recordMW("group-mw", &order))
		api.Mount(sub)

		// Mount directly via Router.Mount under another prefix.
		root.Mount("/v2", sub)

		rec := do(root, "GET", "/api/items/42")
		if rec.Code != 200 || rec.Body.String() != "42" {
			t.Fatalf("GET /api/items/42 = %d %q", rec.Code, rec.Body.String())
		}
		want := []string{"root-mw", "group-mw", "sub-mw", "item:42"}
		if strings.Join(order, ",") != strings.Join(want, ",") {
			t.Fatalf("order = %v, want %v", order, want)
		}

		order = nil
		do(root, "POST", "/api/items")
		want = []string{"root-mw", "group-mw", "sub-mw", "create-item"}
		if strings.Join(order, ",") != strings.Join(want, ",") {
			t.Fatalf("POST order = %v, want %v", order, want)
		}

		order = nil
		do(root, "GET", "/api/files/css/app.css")
		want = []string{"root-mw", "group-mw", "sub-mw", "file:/css/app.css"}
		if strings.Join(order, ",") != strings.Join(want, ",") {
			t.Fatalf("catchAll order = %v, want %v", order, want)
		}

		order = nil
		do(root, "GET", "/v2/items/7")
		want = []string{"root-mw", "sub-mw", "item:7"}
		if strings.Join(order, ",") != strings.Join(want, ",") {
			t.Fatalf("/v2 order = %v, want %v", order, want)
		}
	})

	t.Run("nil and empty mount", func(t *testing.T) {
		r := router.New()
		r.Mount("/nil", nil)
		r.Mount("/empty", router.New())
		if rec := do(r, "GET", "/empty"); rec.Code != http.StatusNotFound {
			t.Fatalf("code = %d, want 404", rec.Code)
		}
	})

	t.Run("self mount does not deadlock", func(t *testing.T) {
		r := router.New()
		r.GET("/ping", writeString("pong"))
		r.Group("/v1").Mount(r)

		rec := do(r, "GET", "/v1/ping")
		if rec.Code != 200 || rec.Body.String() != "pong" {
			t.Fatalf("GET /v1/ping = %d %q", rec.Code, rec.Body.String())
		}
	})

	t.Run("live mount routes and middleware registered after Mount", func(t *testing.T) {
		mainAPI := router.New()
		sub := router.New()
		mainAPI.Mount("/api", sub)

		mainAPI.Use(func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				idInt, err := strconv.Atoi(req.PathValue("id"))
				if err != nil || idInt > 100 {
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				next.ServeHTTP(w, req)
			})
		})

		sub.GET("/users/:id", func(w http.ResponseWriter, req *http.Request) {
			fmt.Fprintf(w, "user:%s", req.PathValue("id"))
		})
		sub.Use(func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				w.Header().Set("X-Sub", "1")
				next.ServeHTTP(w, req)
			})
		})

		if rec := do(mainAPI, "GET", "/api/users/42"); rec.Code != 200 || rec.Body.String() != "user:42" || rec.Header().Get("X-Sub") != "1" {
			t.Fatalf("GET /api/users/42 = %d %q X-Sub=%q", rec.Code, rec.Body.String(), rec.Header().Get("X-Sub"))
		}
		if rec := do(mainAPI, "GET", "/api/users/150"); rec.Code != http.StatusBadRequest {
			t.Fatalf("GET /api/users/150 = %d, want 400", rec.Code)
		}
		if rec := do(mainAPI, "GET", "/api/users/abc"); rec.Code != http.StatusBadRequest {
			t.Fatalf("GET /api/users/abc = %d, want 400", rec.Code)
		}
	})

	t.Run("multi level live mount", func(t *testing.T) {
		var order []string
		root := router.New()
		api := router.New()
		users := router.New()

		root.Use(recordMW("root", &order))
		api.Use(recordMW("api", &order))
		users.Use(recordMW("users", &order))

		root.Mount("/v1", api)
		api.Group("/api", recordMW("api-group", &order)).Mount(users)

		users.GET("/users/:id", func(w http.ResponseWriter, req *http.Request) {
			order = append(order, "handler:"+req.PathValue("id"))
			fmt.Fprint(w, req.PathValue("id"))
		})

		rec := do(root, "GET", "/v1/api/users/7")
		if rec.Code != 200 || rec.Body.String() != "7" {
			t.Fatalf("GET /v1/api/users/7 = %d %q", rec.Code, rec.Body.String())
		}
		want := []string{"root", "api", "api-group", "users", "handler:7"}
		if strings.Join(order, ",") != strings.Join(want, ",") {
			t.Fatalf("order = %v, want %v", order, want)
		}
	})

	t.Run("cyclic mount panics", func(t *testing.T) {
		a := router.New()
		b := router.New()
		a.Mount("/b", b)
		expectPanic(t, func() {
			b.Mount("/a", a)
		})
	})
}

func TestMountRejectsConflictingOptions(t *testing.T) {
	customNotFound := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusTeapot)
	})

	t.Run("explicit sub-router options conflict", func(t *testing.T) {
		cases := []struct {
			name string
			sub  *router.Router
			want string
		}{
			{"path cleaning", router.New(router.WithoutPathCleaning()), "WithoutPathCleaning"},
			{"head fallback", router.New(router.WithoutHeadFallback()), "WithoutHeadFallback"},
			{"auto options", router.New(router.WithAutoOptions()), "WithAutoOptions"},
			{"allow header", router.New(router.WithoutAllowHeader()), "WithoutAllowHeader"},
			{"trailing slash", router.New(router.WithoutTrailingSlashRedirect()), "WithoutTrailingSlashRedirect"},
			{"tree options", router.New(router.WithTreeOptions(rx.WithCaseInsensitive())), "WithTreeOptions"},
			{"not found", router.New(router.WithNotFound(customNotFound)), "WithNotFound"},
			{"method not allowed", router.New(router.WithMethodNotAllowed(customNotFound)), "WithMethodNotAllowed"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				expectMountOptionError(t, []string{tc.want}, func() {
					router.New().Mount("/api", tc.sub)
				})
			})
		}
	})

	t.Run("matching explicit options mount", func(t *testing.T) {
		sub := router.New(
			router.WithoutPathCleaning(),
			router.WithAutoOptions(),
			router.WithTreeOptions(rx.WithCaseInsensitive()),
			router.WithNotFound(customNotFound),
		)
		sub.GET("/ping", writeString("pong"))

		root := router.New(
			router.WithoutPathCleaning(),
			router.WithAutoOptions(),
			router.WithTreeOptions(rx.WithCaseInsensitive()),
			router.WithNotFound(customNotFound),
		)
		root.Mount("/api", sub)

		rec := do(root, http.MethodGet, "/api/PING")
		if rec.Code != 200 || rec.Body.String() != "pong" {
			t.Fatalf("GET /api/PING = %d %q", rec.Code, rec.Body.String())
		}
		rec = do(root, http.MethodPost, "/api/ping")
		if rec.Code != http.StatusMethodNotAllowed {
			t.Fatalf("POST /api/ping = %d, want 405", rec.Code)
		}
	})

	t.Run("default sub-router adopts parent options", func(t *testing.T) {
		sub := router.New()
		sub.GET("/ping", writeString("pong"))

		root := router.New(router.WithoutPathCleaning(), router.WithAutoOptions())
		root.Mount("/api", sub)

		if rec := do(root, http.MethodGet, "/api/ping"); rec.Code != 200 {
			t.Fatalf("GET /api/ping = %d", rec.Code)
		}
		// Parent behavior applies: automatic OPTIONS is enabled.
		if rec := do(root, http.MethodOptions, "/api/ping"); rec.Code != http.StatusNoContent {
			t.Fatalf("OPTIONS /api/ping = %d, want 204", rec.Code)
		}
	})

	t.Run("self mount ignores option check", func(t *testing.T) {
		r := router.New(router.WithoutPathCleaning())
		r.GET("/ping", writeString("pong"))
		r.Group("/v1").Mount(r)

		if rec := do(r, http.MethodGet, "/v1/ping"); rec.Code != 200 {
			t.Fatalf("GET /v1/ping = %d", rec.Code)
		}
	})
}

type valueHandler struct{ status int }

func (h valueHandler) ServeHTTP(w http.ResponseWriter, _ *http.Request) {
	w.WriteHeader(h.status)
}

type pointerHandler struct{ status int }

func (h *pointerHandler) ServeHTTP(w http.ResponseWriter, _ *http.Request) {
	w.WriteHeader(h.status)
}

type funcFieldHandler struct{ fn func(http.ResponseWriter) }

func (h funcFieldHandler) ServeHTTP(w http.ResponseWriter, _ *http.Request) {
	if h.fn != nil {
		h.fn(w)
		return
	}
	w.WriteHeader(http.StatusNotFound)
}

func TestMountOptionStructValueHandlers(t *testing.T) {
	t.Run("identical struct values mount", func(t *testing.T) {
		// Regression: reflect.Value.Pointer panics on struct values, so this
		// mount used to crash with a reflect error instead of succeeding.
		root := router.New(router.WithNotFound(valueHandler{http.StatusTeapot}))
		sub := router.New(router.WithNotFound(valueHandler{http.StatusTeapot}))
		sub.GET("/ping", writeString("pong"))

		root.Mount("/api", sub)

		if rec := do(root, http.MethodGet, "/api/ping"); rec.Code != 200 || rec.Body.String() != "pong" {
			t.Fatalf("GET /api/ping = %d %q", rec.Code, rec.Body.String())
		}
		if rec := do(root, http.MethodGet, "/missing"); rec.Code != http.StatusTeapot {
			t.Fatalf("GET /missing = %d, want parent's not-found handler (%d)", rec.Code, http.StatusTeapot)
		}
	})

	t.Run("different struct values conflict", func(t *testing.T) {
		root := router.New(router.WithNotFound(valueHandler{http.StatusTeapot}))
		sub := router.New(router.WithNotFound(valueHandler{http.StatusInternalServerError}))
		expectMountOptionError(t, []string{"WithNotFound"}, func() {
			root.Mount("/api", sub)
		})
	})

	t.Run("mixed handler types conflict", func(t *testing.T) {
		root := router.New(router.WithNotFound(valueHandler{http.StatusTeapot}))
		sub := router.New(router.WithNotFound(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusTeapot)
		})))
		expectMountOptionError(t, []string{"WithNotFound"}, func() {
			root.Mount("/api", sub)
		})
	})

	t.Run("same pointer instance mounts", func(t *testing.T) {
		h := &pointerHandler{status: http.StatusTeapot}
		root := router.New(router.WithNotFound(h))
		sub := router.New(router.WithNotFound(h))
		sub.GET("/ping", writeString("pong"))
		root.Mount("/api", sub)
		if rec := do(root, http.MethodGet, "/api/ping"); rec.Code != 200 {
			t.Fatalf("GET /api/ping = %d, want 200", rec.Code)
		}
	})

	t.Run("distinct pointer instances conflict", func(t *testing.T) {
		root := router.New(router.WithNotFound(&pointerHandler{status: http.StatusTeapot}))
		sub := router.New(router.WithNotFound(&pointerHandler{status: http.StatusTeapot}))
		expectMountOptionError(t, []string{"WithNotFound"}, func() {
			root.Mount("/api", sub)
		})
	})

	t.Run("uncomparable struct handler conflicts without reflect panic", func(t *testing.T) {
		h := funcFieldHandler{fn: func(w http.ResponseWriter) { w.WriteHeader(http.StatusTeapot) }}
		root := router.New(router.WithNotFound(h))
		sub := router.New(router.WithNotFound(h))
		expectMountOptionError(t, []string{"WithNotFound"}, func() {
			root.Mount("/api", sub)
		})
	})
}

func TestNewGroupAndAddGroup(t *testing.T) {
	var order []string

	users := router.NewGroup("/users", recordMW("users-mw", &order))
	users.GET("/:id", func(w http.ResponseWriter, req *http.Request) {
		order = append(order, "get:"+req.PathValue("id"))
		fmt.Fprint(w, req.PathValue("id"))
	})

	posts := users.Group("/posts", recordMW("posts-mw", &order))
	posts.GET("/:postID", func(w http.ResponseWriter, req *http.Request) {
		order = append(order, "post:"+req.PathValue("postID"))
		fmt.Fprint(w, req.PathValue("postID"))
	})

	// Attach standalone group to a Router and to another Group.
	mainRouter := router.New()
	mainRouter.Use(recordMW("main", &order))
	mainRouter.AddGroup(users)

	v1 := mainRouter.Group("/v1", recordMW("v1", &order))
	v1.AddGroup(users)

	// Routes registered on the standalone group after AddGroup must also propagate.
	users.POST("", func(w http.ResponseWriter, _ *http.Request) {
		order = append(order, "create-user")
		w.WriteHeader(http.StatusCreated)
	})

	rec := do(mainRouter, "GET", "/users/5")
	if rec.Code != 200 || rec.Body.String() != "5" {
		t.Fatalf("GET /users/5 = %d %q", rec.Code, rec.Body.String())
	}
	if want := "main,users-mw,get:5"; strings.Join(order, ",") != want {
		t.Fatalf("/users/5 order = %v, want %s", order, want)
	}

	order = nil
	rec = do(mainRouter, "GET", "/v1/users/posts/9")
	if rec.Code != 200 || rec.Body.String() != "9" {
		t.Fatalf("GET /v1/users/posts/9 = %d %q", rec.Code, rec.Body.String())
	}
	if want := "main,v1,users-mw,posts-mw,post:9"; strings.Join(order, ",") != want {
		t.Fatalf("/v1/users/posts/9 order = %v, want %s", order, want)
	}

	order = nil
	rec = do(mainRouter, "POST", "/v1/users")
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST /v1/users = %d, want 201", rec.Code)
	}
	if want := "main,v1,users-mw,create-user"; strings.Join(order, ",") != want {
		t.Fatalf("POST /v1/users order = %v, want %s", order, want)
	}

	// Non-standalone group passed to AddGroup must panic. (Created from a
	// fresh router: mainRouter has already served above, so its registration
	// is closed.)
	bound := router.New().Group("/bound")
	expectPanic(t, func() {
		router.New().AddGroup(bound)
	})
}

func TestAddRoutes(t *testing.T) {
	var order []string
	r := router.New()
	r.Use(recordMW("global", &order))

	r.AddRoutes(
		router.Route{
			Method:  http.MethodGet,
			Pattern: "/health",
			Handler: writeString("ok"),
		},
		router.Route{
			Method:     http.MethodPost,
			Pattern:    "/submit",
			Handler:    writeString("submitted"),
			Middleware: []router.Middleware{recordMW("route-mw", &order)},
		},
	)

	api := r.Group("/api", recordMW("group-mw", &order))
	api.AddRoutes(
		router.Route{
			Method:     http.MethodGet,
			Pattern:    "/users/:id",
			Middleware: []router.Middleware{recordMW("user-mw", &order)},
			Handler: http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				order = append(order, "handler:"+req.PathValue("id"))
				fmt.Fprint(w, req.PathValue("id"))
			}),
		},
	)

	rec := do(r, "GET", "/health")
	if rec.Code != 200 || rec.Body.String() != "ok" {
		t.Fatalf("GET /health = %d %q", rec.Code, rec.Body.String())
	}

	order = nil
	rec = do(r, "POST", "/submit")
	if rec.Code != 200 || rec.Body.String() != "submitted" {
		t.Fatalf("POST /submit = %d %q", rec.Code, rec.Body.String())
	}
	if strings.Join(order, ",") != "global,route-mw" {
		t.Fatalf("/submit order = %v, want [global route-mw]", order)
	}

	order = nil
	rec = do(r, "GET", "/api/users/12")
	if rec.Code != 200 || rec.Body.String() != "12" {
		t.Fatalf("GET /api/users/12 = %d %q", rec.Code, rec.Body.String())
	}
	want := []string{"global", "group-mw", "user-mw", "handler:12"}
	if strings.Join(order, ",") != strings.Join(want, ",") {
		t.Fatalf("/api/users/12 order = %v, want %v", order, want)
	}
}

func TestGroupPanics(t *testing.T) {
	t.Run("nil handler even with group middleware", func(t *testing.T) {
		r := router.New()
		var dummy []string
		g := r.Group("/api", recordMW("mw", &dummy))

		expectPanic(t, func() { g.Handle("GET", "/a", nil) })
		expectPanic(t, func() { g.HandleFunc("GET", "/b", nil) })
		expectPanic(t, func() {
			g.AddRoutes(router.Route{Method: "GET", Pattern: "/c", Handler: nil})
		})
		expectPanic(t, func() {
			r.AddRoutes(router.Route{Method: "GET", Pattern: "/d", Handler: nil})
		})
	})

	t.Run("zero value group", func(t *testing.T) {
		var g router.Group
		expectPanic(t, func() { g.GET("/a", writeString("a")) })
		expectPanic(t, func() { g.Group("/sub") })
		expectPanic(t, func() { g.Use(nil) })
		expectPanic(t, func() { g.Mount(router.New()) })
		expectPanic(t, func() { g.AddRoutes() })
	})

	t.Run("invalid patterns propagate", func(t *testing.T) {
		r := router.New()
		g := r.Group("/api")
		expectPanic(t, func() { g.GET("//bad", writeString("bad")) })
		expectPanic(t, func() { r.Group("no-leading-slash").GET("/x", writeString("x")) })
	})
}

func TestMountCyclesAndDAG(t *testing.T) {
	t.Run("3-hop cyclic mount panics", func(t *testing.T) {
		a := router.New()
		b := router.New()
		c := router.New()
		a.Mount("/b", b)
		b.Mount("/c", c)
		expectPanic(t, func() {
			c.Mount("/a", a)
		})
	})

	t.Run("diamond DAG mount succeeds without false cycle", func(t *testing.T) {
		root := router.New()
		a := router.New()
		b := router.New()
		shared := router.New()

		shared.GET("/ping", writeString("pong"))
		a.Mount("/s", shared)
		b.Mount("/s", shared)
		root.Mount("/a", a)
		root.Mount("/b", b)

		// Live route added to leaf after diamond mount propagates to both branches.
		shared.GET("/items/:id", func(w http.ResponseWriter, req *http.Request) {
			fmt.Fprint(w, req.PathValue("id"))
		})

		for _, p := range []string{"/a/s/ping", "/b/s/ping"} {
			if rec := do(root, http.MethodGet, p); rec.Code != 200 || rec.Body.String() != "pong" {
				t.Fatalf("GET %s = %d %q", p, rec.Code, rec.Body.String())
			}
		}
		for _, p := range []string{"/a/s/items/7", "/b/s/items/7"} {
			if rec := do(root, http.MethodGet, p); rec.Code != 200 || rec.Body.String() != "7" {
				t.Fatalf("GET %s = %d %q", p, rec.Code, rec.Body.String())
			}
		}
	})
}

func TestDeepNestingNilFiltersAndShortCircuit(t *testing.T) {
	r := router.New()
	var log []string

	g := r.Group("/l1", nil, recordMW("l1", &log)).
		Group("/l2", recordMW("l2", &log)).
		Group("/l3").
		With(func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				if req.PathValue("id") == "deny" {
					w.WriteHeader(http.StatusUnauthorized)
					return
				}
				log = append(log, "allow")
				next.ServeHTTP(w, req)
			})
		}).
		Group("/l4", recordMW("l4", &log))

	g.Use(nil)
	g.AddRoutes(router.Route{
		Method:     http.MethodGet,
		Pattern:    "/items/:id",
		Middleware: []router.Middleware{nil, recordMW("route", &log)},
		Handler: http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			log = append(log, "handler:"+req.PathValue("id"))
			fmt.Fprint(w, req.PathValue("id"))
		}),
	})

	// AddGroup with nil entries must ignore nil cleanly.
	standalone := router.NewGroup("/extra")
	standalone.GET("/ok", writeString("extra-ok"))
	r.AddGroup(nil, standalone, nil)

	rec := do(r, http.MethodGet, "/l1/l2/l3/l4/items/deny")
	if rec.Code != http.StatusUnauthorized || strings.Join(log, ",") != "l1,l2" {
		t.Fatalf("short-circuit = %d log=%v", rec.Code, log)
	}

	log = nil
	rec = do(r, http.MethodGet, "/l1/l2/l3/l4/items/42")
	if rec.Code != 200 || rec.Body.String() != "42" {
		t.Fatalf("deep nested = %d %q", rec.Code, rec.Body.String())
	}
	if want := "l1,l2,allow,l4,route,handler:42"; strings.Join(log, ",") != want {
		t.Fatalf("log = %v, want %s", log, want)
	}

	if rec := do(r, http.MethodGet, "/extra/ok"); rec.Code != 200 || rec.Body.String() != "extra-ok" {
		t.Fatalf("AddGroup with nils = %d %q", rec.Code, rec.Body.String())
	}
}

func TestLiveRegistrationTransitiveDiamondConflict(t *testing.T) {
	root, mid1, mid2, sub := router.New(), router.New(), router.New(), router.New()
	root.Mount("/x", mid1)
	root.Mount("/x", mid2)
	mid1.Mount("/a", sub)
	mid2.Mount("/a", sub)

	// Both mount paths deliver /x/a/users to root, so the live registration
	// must panic during validation, before any router is mutated.
	func() {
		defer func() {
			if recover() == nil {
				t.Fatal("expected panic registering a live route into a converging diamond mount")
			}
		}()
		sub.GET("/users", writeString("ok"))
	}()

	for name, tc := range map[string]struct {
		r    *router.Router
		path string
	}{
		"sub":  {sub, "/users"},
		"mid1": {mid1, "/a/users"},
		"mid2": {mid2, "/a/users"},
		"root": {root, "/x/a/users"},
	} {
		if rec := do(tc.r, http.MethodGet, tc.path); rec.Code != http.StatusNotFound {
			t.Fatalf("%s GET %s = %d, want 404 (route was registered partially before the panic)", name, tc.path, rec.Code)
		}
	}
}

func TestLiveRegistrationTransitiveDiamondDistinctPrefixes(t *testing.T) {
	root, mid1, mid2, sub := router.New(), router.New(), router.New(), router.New()
	root.Mount("/x", mid1)
	root.Mount("/y", mid2)
	mid1.Mount("/a", sub)
	mid2.Mount("/a", sub)

	// The paths converge on root but land on different patterns, so the
	// live registration is legitimate and must succeed on every router.
	sub.GET("/users", writeString("ok"))

	for _, tc := range []struct {
		r    *router.Router
		path string
	}{
		{sub, "/users"},
		{mid1, "/a/users"},
		{mid2, "/a/users"},
		{root, "/x/a/users"},
		{root, "/y/a/users"},
	} {
		if rec := do(tc.r, http.MethodGet, tc.path); rec.Code != 200 || rec.Body.String() != "ok" {
			t.Fatalf("GET %s = %d %q, want 200 ok", tc.path, rec.Code, rec.Body.String())
		}
	}
}

func TestLiveRegistrationTransitiveDiamondWildcardConflict(t *testing.T) {
	root, mid1, mid2, sub := router.New(), router.New(), router.New(), router.New()
	root.Mount("/x", mid1)
	root.Mount("/x", mid2)
	mid1.Group("/:id").Mount(sub)
	mid2.Group("/:name").Mount(sub)

	// The paths deliver /x/:id/users and /x/:name/users to root: different
	// strings, but conflicting param names at the same position.
	func() {
		defer func() {
			if recover() == nil {
				t.Fatal("expected panic on wildcard conflict at the shared mount ancestor")
			}
		}()
		sub.GET("/users", writeString("ok"))
	}()

	if rec := do(sub, http.MethodGet, "/users"); rec.Code != http.StatusNotFound {
		t.Fatalf("sub GET /users = %d, want 404 (route was registered partially before the panic)", rec.Code)
	}
	if rec := do(root, http.MethodGet, "/x/1/users"); rec.Code != http.StatusNotFound {
		t.Fatalf("root GET /x/1/users = %d, want 404 (route was registered partially before the panic)", rec.Code)
	}
}

func TestGroupCatchAllPrefixRejected(t *testing.T) {
	// A catch-all as a group prefix used to be accepted at creation and then
	// panic at the first route registration, because every joined pattern
	// would place segments after the catch-all. It must fail at creation.
	cases := map[string]func(){
		"router group":     func() { router.New().Group("/api/*rest") },
		"standalone group": func() { router.NewGroup("/api/*rest") },
		"catch-all only":   func() { router.New().Group("/*rest") },
		"nested group":     func() { router.New().Group("/api").Group("/*rest") },
		"mount prefix":     func() { router.New().Mount("/api/*rest", router.New()) },
		"param then catch": func() { router.New().Group("/:id/*rest") },
		"with after catch": func() { router.New().Group("/api/*rest").With() },
	}
	for name, fn := range cases {
		t.Run(name, func(t *testing.T) {
			panicked := func() (p bool) {
				defer func() { p = recover() != nil }()
				fn()
				return false
			}()
			if !panicked {
				t.Fatal("expected panic creating a group with a catch-all prefix")
			}
		})
	}

	// Param prefixes remain valid and usable.
	r := router.New()
	orgs := r.Group("/orgs/:id")
	orgs.GET("/users", writeString("ok"))
	if rec := do(r, http.MethodGet, "/orgs/7/users"); rec.Code != 200 || rec.Body.String() != "ok" {
		t.Fatalf("GET /orgs/7/users = %d %q, want 200 ok", rec.Code, rec.Body.String())
	}
}
