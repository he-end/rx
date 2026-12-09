package rx_test

import (
	"context"
	"strconv"
	"sync"
	"testing"

	"github.com/hend/rx"
)

func mustAdd[T any](t *testing.T, tr *rx.Tree[T], pattern string, v T) {
	t.Helper()
	if err := tr.TryAdd(pattern, v); err != nil {
		t.Fatalf("TryAdd(%q): %v", pattern, err)
	}
}

func recovered(t *testing.T, fn func()) (got any) {
	t.Helper()
	func() {
		defer func() { got = recover() }()
		fn()
	}()
	if got == nil {
		t.Fatal("expected panic, got none")
	}
	return got
}

func TestStaticLookup(t *testing.T) {
	routes := []string{"/", "/a", "/ab", "/abc", "/search", "/support", "/users", "/users/"}
	tr := rx.New[string]()
	for _, route := range routes {
		mustAdd(t, tr, route, route)
	}

	for _, route := range routes {
		m, ok := tr.Lookup(route)
		if !ok {
			t.Fatalf("Lookup(%q): expected match", route)
		}
		if m.Value != route {
			t.Fatalf("Lookup(%q) = %q, want %q", route, m.Value, route)
		}
		if m.Pattern != route {
			t.Fatalf("Lookup(%q).Pattern = %q, want %q", route, m.Pattern, route)
		}
		if m.Params.Len() != 0 {
			t.Fatalf("Lookup(%q).Params.Len() = %d, want 0", route, m.Params.Len())
		}
	}

	for _, path := range []string{"", "users", "/abcd", "/b", "/user", "/users//", "/searching"} {
		if m, ok := tr.Lookup(path); ok {
			t.Fatalf("Lookup(%q) unexpectedly matched %q", path, m.Value)
		}
	}
}

func TestPrefixSplit(t *testing.T) {
	tr := rx.New[int]()
	order := []string{"/search", "/support", "/sus", "/s", "/abc"}
	for i, route := range order {
		mustAdd(t, tr, route, i)
	}
	for i, route := range order {
		m, ok := tr.Lookup(route)
		if !ok || m.Value != i {
			t.Fatalf("Lookup(%q) = %v, %v; want %d, true", route, m.Value, ok, i)
		}
	}
	for _, path := range []string{"/se", "/sup", "/su", "/ab"} {
		if _, ok := tr.Lookup(path); ok {
			t.Fatalf("Lookup(%q) unexpectedly matched", path)
		}
	}
}

func TestParamLookup(t *testing.T) {
	tr := rx.New[string]()
	mustAdd(t, tr, "/users/:id", "detail")

	cases := []struct {
		path   string
		ok     bool
		params map[string]string
	}{
		{"/users/42", true, map[string]string{"id": "42"}},
		{"/users/abc", true, map[string]string{"id": "abc"}},
		{"/users/", false, nil},
		{"/users", false, nil},
		{"/users/42/x", false, nil},
		{"/users/42/", false, nil},
	}
	for _, tc := range cases {
		m, ok := tr.Lookup(tc.path)
		if ok != tc.ok {
			t.Fatalf("Lookup(%q) ok = %v, want %v", tc.path, ok, tc.ok)
		}
		if !ok {
			continue
		}
		if got := m.Params.Map(); !equalMap(got, tc.params) {
			t.Fatalf("Lookup(%q) params = %v, want %v", tc.path, got, tc.params)
		}
		if m.Pattern != "/users/:id" {
			t.Fatalf("Lookup(%q).Pattern = %q", tc.path, m.Pattern)
		}
	}
}

func TestMultiParam(t *testing.T) {
	tr := rx.New[string]()
	mustAdd(t, tr, "/users/:id/posts/:post", "post")

	m, ok := tr.Lookup("/users/7/posts/99")
	if !ok {
		t.Fatal("expected match")
	}
	if got := m.Params.Get("id"); got != "7" {
		t.Fatalf("id = %q, want 7", got)
	}
	if got := m.Params.Get("post"); got != "99" {
		t.Fatalf("post = %q, want 99", got)
	}
	if m.Params.Len() != 2 {
		t.Fatalf("Len() = %d, want 2", m.Params.Len())
	}

	for _, path := range []string{"/users/7/posts", "/users/7/posts/", "/users//posts/9", "/users/7/posts/9/x"} {
		if _, ok := tr.Lookup(path); ok {
			t.Fatalf("Lookup(%q) unexpectedly matched", path)
		}
	}
}

func TestCatchAll(t *testing.T) {
	tr := rx.New[string]()
	mustAdd(t, tr, "/files/*path", "file")

	cases := []struct {
		path string
		ok   bool
		val  string
	}{
		{"/files/a", true, "/a"},
		{"/files/a/b", true, "/a/b"},
		{"/files/", true, "/"},
		{"/files", false, ""},
		{"/filesx/a", false, ""},
		{"/", false, ""},
	}
	for _, tc := range cases {
		m, ok := tr.Lookup(tc.path)
		if ok != tc.ok {
			t.Fatalf("Lookup(%q) ok = %v, want %v", tc.path, ok, tc.ok)
		}
		if !ok {
			continue
		}
		if got := m.Params.Get("path"); got != tc.val {
			t.Fatalf("Lookup(%q) path = %q, want %q", tc.path, got, tc.val)
		}
	}
}

func TestRootCatchAll(t *testing.T) {
	tr := rx.New[string]()
	mustAdd(t, tr, "/*all", "all")

	for _, path := range []string{"/", "/x", "/a/b/c"} {
		m, ok := tr.Lookup(path)
		if !ok {
			t.Fatalf("Lookup(%q): expected match", path)
		}
		if got := m.Params.Get("all"); got != path {
			t.Fatalf("Lookup(%q) all = %q, want %q", path, got, path)
		}
	}
}

func TestCatchAllWithStaticValue(t *testing.T) {
	tr := rx.New[string]()
	mustAdd(t, tr, "/files", "index")
	mustAdd(t, tr, "/files/*path", "file")

	cases := map[string]string{
		"/files":     "index",
		"/files/":    "file",
		"/files/a/b": "file",
	}
	for path, want := range cases {
		m, ok := tr.Lookup(path)
		if !ok {
			t.Fatalf("Lookup(%q): expected match", path)
		}
		if m.Value != want {
			t.Fatalf("Lookup(%q) = %q, want %q", path, m.Value, want)
		}
	}
}

func TestStaticBeatsParam(t *testing.T) {
	tr := rx.New[string]()
	mustAdd(t, tr, "/users/:id", "param")
	mustAdd(t, tr, "/users/me", "static")

	if m, _ := tr.Lookup("/users/me"); m.Value != "static" {
		t.Fatalf("Lookup(/users/me) = %q, want static", m.Value)
	}
	if m, _ := tr.Lookup("/users/42"); m.Value != "param" {
		t.Fatalf("Lookup(/users/42) = %q, want param", m.Value)
	}
}

func TestBacktracking(t *testing.T) {
	tr := rx.New[string]()
	mustAdd(t, tr, "/a/:x/c", "param")
	mustAdd(t, tr, "/a/b/d", "static")

	if m, ok := tr.Lookup("/a/b/c"); !ok || m.Value != "param" {
		t.Fatalf("Lookup(/a/b/c) = %q, %v; want param, true", m.Value, ok)
	}
	if m, ok := tr.Lookup("/a/b/d"); !ok || m.Value != "static" {
		t.Fatalf("Lookup(/a/b/d) = %q, %v; want static, true", m.Value, ok)
	}
}

func TestParamThenStatic(t *testing.T) {
	tr := rx.New[string]()
	mustAdd(t, tr, "/user/:name/*action", "action")

	m, ok := tr.Lookup("/user/jane/send/mail")
	if !ok {
		t.Fatal("expected match")
	}
	if got := m.Params.Get("name"); got != "jane" {
		t.Fatalf("name = %q", got)
	}
	if got := m.Params.Get("action"); got != "/send/mail" {
		t.Fatalf("action = %q", got)
	}
}

func TestDuplicatePanics(t *testing.T) {
	tr := rx.New[int]()
	mustAdd(t, tr, "/users/:id", 1)

	got := recovered(t, func() { tr.Add("/users/:id", 2) })
	if _, ok := got.(*rx.DuplicateError); !ok {
		t.Fatalf("panic = %T, want *rx.DuplicateError", got)
	}

	if err := tr.TryAdd("/users/:id/", 3); err != nil {
		t.Fatalf("/users/:id/ should be a distinct pattern without trailing-slash option: %v", err)
	}
	if m, ok := tr.Lookup("/users/1/"); !ok || m.Value != 3 {
		t.Fatalf("Lookup(/users/1/) = %v, %v", m.Value, ok)
	}
}

func TestConflictPanics(t *testing.T) {
	cases := []struct {
		name    string
		first   string
		second  string
		wantAny bool
	}{
		{"param name", "/u/:id", "/u/:name", true},
		{"catchall name", "/f/*a", "/f/*b", true},
		{"param vs catchall", "/u/:id", "/u/*rest", true},
		{"catchall vs param", "/u/*rest", "/u/:id", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tr := rx.New[int]()
			mustAdd(t, tr, tc.first, 1)
			got := recovered(t, func() { tr.Add(tc.second, 2) })
			if _, ok := got.(*rx.ConflictError); !ok {
				t.Fatalf("panic = %T, want *rx.ConflictError", got)
			}
		})
	}
}

func TestInvalidPatternPanics(t *testing.T) {
	invalid := []string{
		"",
		"users",
		"/a//b",
		"/a/:",
		"/a/*",
		"/a/*rest/b",
		"/a/b:c",
		"/a/b*c",
		"/a/:id/*rest/x",
		"/a?b",
		"/a#b",
		"/a/:bad name",
		"/a/::id",
	}
	for _, pattern := range invalid {
		tr := rx.New[int]()
		got := recovered(t, func() { tr.Add(pattern, 1) })
		if _, ok := got.(*rx.InvalidPatternError); !ok {
			t.Fatalf("Add(%q) panic = %T, want *rx.InvalidPatternError", pattern, got)
		}
	}
}

func TestValidPatterns(t *testing.T) {
	valid := []string{
		"/", "/a", "/a/", "/a/b", "/a/:id", "/a/:id/", "/a/:id/b",
		"/a/*rest", "/:id", "/:id/", "/:user-id", "/:user.id", "/:user_id",
		"/a/:id/*rest", "/*all", "/a/b-c/d_e",
	}
	for _, pattern := range valid {
		tr := rx.New[int]()
		if err := tr.TryAdd(pattern, 1); err != nil {
			t.Fatalf("TryAdd(%q): %v", pattern, err)
		}
	}
}

func TestSetReplaces(t *testing.T) {
	tr := rx.New[string]()
	mustAdd(t, tr, "/users/:id", "old")

	if err := tr.TrySet("/users/:id", "new"); err != nil {
		t.Fatalf("TrySet: %v", err)
	}
	m, ok := tr.Lookup("/users/1")
	if !ok || m.Value != "new" {
		t.Fatalf("Lookup = %q, %v; want new, true", m.Value, ok)
	}

	if err := tr.TrySet("/new", "value"); err != nil {
		t.Fatalf("TrySet new: %v", err)
	}
	if m, ok := tr.Lookup("/new"); !ok || m.Value != "value" {
		t.Fatalf("Lookup(/new) = %q, %v", m.Value, ok)
	}
}

func TestTryAddErrors(t *testing.T) {
	tr := rx.New[int]()
	if err := tr.TryAdd("/a", 1); err != nil {
		t.Fatalf("TryAdd: %v", err)
	}
	if err := tr.TryAdd("/a", 2); err == nil {
		t.Fatal("expected duplicate error")
	} else if _, ok := err.(*rx.DuplicateError); !ok {
		t.Fatalf("error = %T", err)
	}
	if err := tr.TryAdd("bad", 3); err == nil {
		t.Fatal("expected invalid pattern error")
	} else if _, ok := err.(*rx.InvalidPatternError); !ok {
		t.Fatalf("error = %T", err)
	}
}

func TestCaseInsensitive(t *testing.T) {
	tr := rx.New[string](rx.WithCaseInsensitive())
	mustAdd(t, tr, "/Users/:ID", "value")

	for _, path := range []string{"/users/42", "/USERS/42", "/Users/AbC"} {
		m, ok := tr.Lookup(path)
		if !ok {
			t.Fatalf("Lookup(%q): expected match", path)
		}
		if got := m.Params.Get("id"); got != path[len("/users/"):] {
			t.Fatalf("Lookup(%q) id = %q", path, got)
		}
		if got := m.Params.Get("ID"); got != path[len("/users/"):] {
			t.Fatalf("Lookup(%q) ID = %q", path, got)
		}
	}
	if m, ok := tr.Lookup("/users/42"); !ok || m.Pattern != "/Users/:ID" {
		t.Fatalf("Pattern = %q, %v; want /Users/:ID, true", m.Pattern, ok)
	}
}

func TestIgnoreTrailingSlash(t *testing.T) {
	tr := rx.New[string](rx.WithIgnoreTrailingSlash())

	if err := tr.TryAdd("/users/", "value"); err != nil {
		t.Fatalf("TryAdd: %v", err)
	}
	for _, path := range []string{"/users", "/users/"} {
		if m, ok := tr.Lookup(path); !ok || m.Value != "value" {
			t.Fatalf("Lookup(%q) = %q, %v", path, m.Value, ok)
		}
	}
	if err := tr.TryAdd("/users", "again"); err == nil {
		t.Fatal("expected duplicate after normalization")
	}

	root := rx.New[string](rx.WithIgnoreTrailingSlash())
	mustAdd(t, root, "/", "root")
	if m, ok := root.Lookup("/"); !ok || m.Value != "root" {
		t.Fatalf("Lookup(/) = %q, %v", m.Value, ok)
	}
}

func TestUnicode(t *testing.T) {
	tr := rx.New[string]()
	mustAdd(t, tr, "/kafé/:nama", "kopi")

	m, ok := tr.Lookup("/kafé/Andi")
	if !ok {
		t.Fatal("expected match")
	}
	if got := m.Params.Get("nama"); got != "Andi" {
		t.Fatalf("nama = %q", got)
	}
}

func TestMatchSeparatesRoutes(t *testing.T) {
	tr := rx.New[string]()
	mustAdd(t, tr, "/a", "no-slash")
	mustAdd(t, tr, "/a/", "slash")

	if m, _ := tr.Lookup("/a"); m.Value != "no-slash" {
		t.Fatalf("/a = %q", m.Value)
	}
	if m, _ := tr.Lookup("/a/"); m.Value != "slash" {
		t.Fatalf("/a/ = %q", m.Value)
	}
}

func TestParamsAPI(t *testing.T) {
	tr := rx.New[string]()
	mustAdd(t, tr, "/a/:x/b/:y", "v")
	m, ok := tr.Lookup("/a/1/b/2")
	if !ok {
		t.Fatal("expected match")
	}

	p := m.Params
	if p.Get("x") != "1" || p.Get("y") != "2" {
		t.Fatalf("Get: %q %q", p.Get("x"), p.Get("y"))
	}
	if v, ok := p.Lookup("x"); !ok || v != "1" {
		t.Fatalf("Lookup(x) = %q, %v", v, ok)
	}
	if _, ok := p.Lookup("z"); ok {
		t.Fatal("Lookup(z) unexpectedly found")
	}
	if !p.Has("X") {
		t.Fatal("Has(X) should be case-insensitive")
	}
	if p.Len() != 2 {
		t.Fatalf("Len() = %d", p.Len())
	}
	if list := p.List(); len(list) != 2 || list[0].Key != "x" || list[1].Value != "2" {
		t.Fatalf("List() = %v", list)
	}
	if got := p.Map(); !equalMap(got, map[string]string{"x": "1", "y": "2"}) {
		t.Fatalf("Map() = %v", got)
	}

	var empty rx.Params
	if empty.Len() != 0 || empty.Get("x") != "" || empty.Has("x") || empty.Map() != nil || empty.List() != nil {
		t.Fatal("zero Params should behave as empty")
	}
}

func TestParamsContext(t *testing.T) {
	tr := rx.New[string]()
	mustAdd(t, tr, "/u/:id", "v")
	m, _ := tr.Lookup("/u/9")

	ctx := rx.WithParams(context.Background(), m.Params)
	if got := rx.ParamsFromContext(ctx).Get("id"); got != "9" {
		t.Fatalf("FromContext id = %q", got)
	}
	if rx.ParamsFromContext(nil).Len() != 0 {
		t.Fatal("nil context should yield empty params")
	}
	if rx.ParamsFromContext(context.Background()).Len() != 0 {
		t.Fatal("missing params should be empty")
	}
	if rx.WithParams(nil, m.Params) == nil {
		t.Fatal("WithParams(nil) returned nil")
	}
}

func TestPatternContext(t *testing.T) {
	ctx := rx.WithPattern(context.Background(), "/users/:id")
	if got := rx.PatternFromContext(ctx); got != "/users/:id" {
		t.Fatalf("PatternFromContext = %q, want %q", got, "/users/:id")
	}
	if got := rx.PatternFromContext(nil); got != "" {
		t.Fatalf("nil context PatternFromContext = %q, want empty", got)
	}
	if got := rx.PatternFromContext(context.Background()); got != "" {
		t.Fatalf("missing pattern PatternFromContext = %q, want empty", got)
	}
	if rx.WithPattern(nil, "/a") == nil {
		t.Fatal("WithPattern(nil) returned nil")
	}
}

func TestZeroValueTree(t *testing.T) {
	var tr rx.Tree[int]
	tr.Add("/x/:id", 7)

	m, ok := tr.Lookup("/x/1")
	if !ok || m.Value != 7 || m.Params.Get("id") != "1" {
		t.Fatalf("Lookup = %+v, %v", m, ok)
	}

	var m2 rx.Map
	m2.Add("/any", "value")
	if got, ok := m2.Lookup("/any"); !ok || got.Value != "value" {
		t.Fatalf("Map lookup = %+v, %v", got, ok)
	}
}

func TestLongPath(t *testing.T) {
	tr := rx.New[int]()
	pattern := ""
	for i := 0; i < 200; i++ {
		pattern += "/seg"
	}
	tr.Add(pattern, 1)

	if m, ok := tr.Lookup(pattern); !ok || m.Value != 1 {
		t.Fatalf("long static lookup = %v, %v", m.Value, ok)
	}
	if _, ok := tr.Lookup(pattern + "/extra"); ok {
		t.Fatal("long path unexpectedly matched")
	}
}

func TestDeepNestedParams(t *testing.T) {
	tr := rx.New[string]()
	mustAdd(t, tr, "/:a/:b/:c/:d", "deep")

	m, ok := tr.Lookup("/1/2/3/4")
	if !ok {
		t.Fatal("expected match")
	}
	for _, key := range []string{"a", "b", "c", "d"} {
		if m.Params.Get(key) == "" {
			t.Fatalf("missing param %q", key)
		}
	}
	if _, ok := tr.Lookup("/1/2/3"); ok {
		t.Fatal("short path unexpectedly matched")
	}
}

func TestConcurrentAccess(t *testing.T) {
	tr := rx.New[int]()
	for i := 0; i < 50; i++ {
		mustAdd(t, tr, "/route/"+strconv.Itoa(i)+"/:id", i)
	}

	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 500; i++ {
				path := "/route/" + strconv.Itoa(i%50) + "/x"
				if m, ok := tr.Lookup(path); !ok || m.Value != i%50 {
					t.Errorf("Lookup(%q) = %v, %v", path, m.Value, ok)
					return
				}
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 50; i++ {
			tr.Set("/route/"+strconv.Itoa(i)+"/:id", i)
		}
	}()
	wg.Wait()
}

func TestTreeWalk(t *testing.T) {
	t.Run("empty tree", func(t *testing.T) {
		var tr rx.Tree[int]
		tr.Walk(nil)

		count := 0
		tr.Walk(func(string, int) bool {
			count++
			return true
		})
		if count != 0 {
			t.Fatalf("walked %d entries on empty tree, want 0", count)
		}
	})

	t.Run("static param catchAll and early stop", func(t *testing.T) {
		tr := rx.New[string]()
		want := map[string]string{
			"/":            "root",
			"/health":      "health",
			"/users":       "users",
			"/users/:id":   "user",
			"/files/*path": "files",
		}
		for p, v := range want {
			mustAdd(t, tr, p, v)
		}

		got := make(map[string]string)
		tr.Walk(func(pattern, value string) bool {
			got[pattern] = value
			return true
		})
		if !equalMap(got, want) {
			t.Fatalf("Walk = %v, want %v", got, want)
		}

		visited := 0
		tr.Walk(func(string, string) bool {
			visited++
			return visited < 2
		})
		if visited != 2 {
			t.Fatalf("early stop visited = %d, want 2", visited)
		}
	})

	t.Run("write during walk does not deadlock", func(t *testing.T) {
		tr := rx.New[int]()
		mustAdd(t, tr, "/a", 1)
		mustAdd(t, tr, "/b", 2)

		tr.Walk(func(pattern string, v int) bool {
			tr.Set(pattern, v*10)
			return true
		})

		if m, ok := tr.Lookup("/a"); !ok || m.Value != 10 {
			t.Fatalf("Lookup(/a) = %v, %v; want 10, true", m.Value, ok)
		}
		if m, ok := tr.Lookup("/b"); !ok || m.Value != 20 {
			t.Fatalf("Lookup(/b) = %v, %v; want 20, true", m.Value, ok)
		}
	})
}

func equalMap(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}
