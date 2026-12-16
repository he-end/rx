package rx_test

import (
	"context"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/yaudahsi/rx"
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
		"/.",
		"/..",
		"/a/./b",
		"/a/../b",
		"/a/../",
		"/a\\b",
		"/a\x00b",
		"/a\x1fb",
		"/a\x7fb",
		"/a?b",
		"/a#b",
		"/a/:bad name",
		"/a/::id",
		"/orgs/:id/users/:id",
		"/orgs/:id/users/:ID",
		"/:id/*id",
		"/:id/*ID",
	}
	for _, pattern := range invalid {
		tr := rx.New[int]()
		got := recovered(t, func() { tr.Add(pattern, 1) })
		if _, ok := got.(*rx.InvalidPatternError); !ok {
			t.Fatalf("Add(%q) panic = %T, want *rx.InvalidPatternError", pattern, got)
		}
	}
}

func TestDuplicateWildcardNamesRejected(t *testing.T) {
	patterns := []string{
		"/orgs/:id/users/:id",
		"/orgs/:id/users/:ID",
		"/:id/*id",
		"/:id/*ID",
	}
	for _, pattern := range patterns {
		tr := rx.New[int]()
		err := tr.TryAdd(pattern, 1)
		if err == nil {
			t.Fatalf("TryAdd(%q): expected error", pattern)
		}
		ipe, ok := err.(*rx.InvalidPatternError)
		if !ok {
			t.Fatalf("TryAdd(%q) error = %T, want *rx.InvalidPatternError", pattern, err)
		}
		if !strings.Contains(ipe.Reason, "duplicate wildcard name") {
			t.Fatalf("TryAdd(%q) reason = %q", pattern, ipe.Reason)
		}
	}
}

func TestValidPatterns(t *testing.T) {
	valid := []string{
		"/", "/a", "/a/", "/a/b", "/a/:id", "/a/:id/", "/a/:id/b",
		"/a/*rest", "/:id", "/:id/", "/:user-id", "/:user.id", "/:user_id",
		"/a/:id/*rest", "/*all", "/a/b-c/d_e", "/.well-known", "/file.txt", "/v1.2",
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

func TestCaseInsensitivePreservesWildcardNames(t *testing.T) {
	tr := rx.New[string](rx.WithCaseInsensitive())
	mustAdd(t, tr, "/Users/:userID/Posts/:PostID", "value")

	m, ok := tr.Lookup("/users/42/posts/99")
	if !ok {
		t.Fatal("expected match")
	}
	if got := m.Params.Get("userID"); got != "42" {
		t.Fatalf("Get(userID) = %q, want 42", got)
	}
	if got := m.Params.Get("USERID"); got != "42" {
		t.Fatalf("Get(USERID) = %q, want 42", got)
	}
	want := map[string]string{"userID": "42", "PostID": "99"}
	if got := m.Params.Map(); !equalMap(got, want) {
		t.Fatalf("Map() = %v, want %v", got, want)
	}
	list := m.Params.List()
	if len(list) != 2 || list[0].Key != "userID" || list[1].Key != "PostID" {
		t.Fatalf("List() = %v", list)
	}

	mustAdd(t, tr, "/Files/*FilePath", "files")
	m, ok = tr.Lookup("/FILES/a/b")
	if !ok {
		t.Fatal("expected catch-all match")
	}
	if got := m.Params.Map(); !equalMap(got, map[string]string{"FilePath": "/a/b"}) {
		t.Fatalf("catch-all Map() = %v, want map[FilePath:/a/b]", got)
	}
}

func TestCaseInsensitivePerRouteWildcardNames(t *testing.T) {
	tr := rx.New[string](rx.WithCaseInsensitive())
	mustAdd(t, tr, "/users/:userID", "profile")
	mustAdd(t, tr, "/users/:USERID/settings", "settings")

	m, ok := tr.Lookup("/USERS/7/settings")
	if !ok {
		t.Fatal("expected match")
	}
	if got := m.Params.Map(); !equalMap(got, map[string]string{"USERID": "7"}) {
		t.Fatalf("Map() = %v, want map[USERID:7]", got)
	}
	if got := m.Params.Get("userID"); got != "7" {
		t.Fatalf("Get(userID) = %q, want 7", got)
	}

	m, ok = tr.Lookup("/USERS/7")
	if !ok {
		t.Fatal("expected profile match")
	}
	if got := m.Params.Map(); !equalMap(got, map[string]string{"userID": "7"}) {
		t.Fatalf("profile Map() = %v, want map[userID:7]", got)
	}
}

func TestTrailingSlashIsSignificant(t *testing.T) {
	tr := rx.New[string]()
	mustAdd(t, tr, "/users", "no-slash")
	mustAdd(t, tr, "/users/", "slash")

	if m, ok := tr.Lookup("/users"); !ok || m.Value != "no-slash" {
		t.Fatalf("Lookup(/users) = %q, %v", m.Value, ok)
	}
	if m, ok := tr.Lookup("/users/"); !ok || m.Value != "slash" {
		t.Fatalf("Lookup(/users/) = %q, %v", m.Value, ok)
	}

	// A tree with only "/users" must not match "/users/" and vice versa.
	strict := rx.New[string]()
	mustAdd(t, strict, "/users", "only")
	if _, ok := strict.Lookup("/users/"); ok {
		t.Fatal("Lookup(/users/) must not match /users")
	}

	root := rx.New[string]()
	mustAdd(t, root, "/", "root")
	for _, path := range []string{"//", "///"} {
		if m, ok := root.Lookup(path); ok {
			t.Fatalf("Lookup(%q) = %q, true; want no match", path, m.Value)
		}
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

func TestParamsRangeAndAll(t *testing.T) {
	tr := rx.New[string]()
	mustAdd(t, tr, "/a/:x/b/:y", "v")
	m, ok := tr.Lookup("/a/1/b/2")
	if !ok {
		t.Fatal("expected match")
	}
	p := m.Params

	var keys, values []string
	p.Range(func(key, value string) bool {
		keys = append(keys, key)
		values = append(values, value)
		return true
	})
	if len(keys) != 2 || keys[0] != "x" || keys[1] != "y" {
		t.Fatalf("Range keys = %v", keys)
	}
	if len(values) != 2 || values[0] != "1" || values[1] != "2" {
		t.Fatalf("Range values = %v", values)
	}

	var visited int
	p.Range(func(_, _ string) bool {
		visited++
		return false
	})
	if visited != 1 {
		t.Fatalf("Range early stop visited %d params", visited)
	}

	p.Range(nil) // must not panic

	got := map[string]string{}
	for key, value := range p.All() {
		got[key] = value
	}
	if !equalMap(got, map[string]string{"x": "1", "y": "2"}) {
		t.Fatalf("All() = %v", got)
	}

	var empty rx.Params
	called := false
	empty.Range(func(_, _ string) bool {
		called = true
		return true
	})
	for range empty.All() {
		called = true
	}
	if called {
		t.Fatal("empty Params yielded values")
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

func TestCascadingBacktracking(t *testing.T) {
	tr := rx.New[string]()
	routes := []string{
		"/a/b/c/d/e",
		"/a/b/c/:x/f",
		"/a/b/:y/z/w",
		"/a/:p/:q/:r/end",
		"/*root",
	}
	for _, r := range routes {
		mustAdd(t, tr, r, r)
	}

	cases := []struct {
		path       string
		wantPat    string
		wantParams map[string]string
	}{
		{
			path:       "/a/b/c/d/e",
			wantPat:    "/a/b/c/d/e",
			wantParams: nil,
		},
		{
			path:       "/a/b/c/d/f",
			wantPat:    "/a/b/c/:x/f",
			wantParams: map[string]string{"x": "d"},
		},
		{
			path:       "/a/b/c/z/w",
			wantPat:    "/a/b/:y/z/w",
			wantParams: map[string]string{"y": "c"},
		},
		{
			path:       "/a/b/c/d/end",
			wantPat:    "/a/:p/:q/:r/end",
			wantParams: map[string]string{"p": "b", "q": "c", "r": "d"},
		},
		{
			// Backtracks from /a/b/c/d/, /a/b/c/:x/, /a/b/:y/, and /a/:p/:q/:r/
			// into /*root without leaking any partial params from failed branches.
			path:       "/a/b/c/d/miss",
			wantPat:    "/*root",
			wantParams: map[string]string{"root": "/a/b/c/d/miss"},
		},
		{
			path:       "/other/b/c/d/miss",
			wantPat:    "/*root",
			wantParams: map[string]string{"root": "/other/b/c/d/miss"},
		},
	}

	for _, tc := range cases {
		m, ok := tr.Lookup(tc.path)
		if !ok {
			t.Fatalf("Lookup(%q): expected match", tc.path)
		}
		if m.Pattern != tc.wantPat {
			t.Fatalf("Lookup(%q).Pattern = %q, want %q", tc.path, m.Pattern, tc.wantPat)
		}
		if !equalMap(m.Params.Map(), tc.wantParams) {
			t.Fatalf("Lookup(%q).Params = %v, want %v", tc.path, m.Params.Map(), tc.wantParams)
		}
	}
}

func TestDeepBacktrackingNoLeak(t *testing.T) {
	tr := rx.New[string]()
	mustAdd(t, tr, "/v1/s1/s2/s3/s4/s5/exact", "exact")
	mustAdd(t, tr, "/v1/s1/:p2/s3/:p4/s5/other", "partial")
	mustAdd(t, tr, "/v1/:a/:b/:c/:d/:e/:f/:g/:h/target", "deep-param")
	mustAdd(t, tr, "/*rest", "catch")

	// Fails inside 8-param branch on the final segment; must backtrack cleanly to /*rest
	// with only "rest" in Params.
	m, ok := tr.Lookup("/v1/s1/s2/s3/s4/s5/s6/s7/s8/miss")
	if !ok || m.Value != "catch" {
		t.Fatalf("Lookup miss = %q, %v; want catch, true", m.Value, ok)
	}
	if m.Params.Len() != 1 || m.Params.Get("rest") != "/v1/s1/s2/s3/s4/s5/s6/s7/s8/miss" {
		t.Fatalf("leaked or wrong params after deep backtrack: %+v", m.Params.List())
	}

	m, ok = tr.Lookup("/v1/s1/s2/s3/s4/s5/s6/s7/s8/target")
	if !ok || m.Value != "deep-param" || m.Params.Len() != 8 {
		t.Fatalf("Lookup deep-param = %+v, %v", m, ok)
	}
}

func TestPrefixSplitPreservesWildcards(t *testing.T) {
	tr := rx.New[string]()
	mustAdd(t, tr, "/users/:id", "user-param")
	mustAdd(t, tr, "/use", "use")
	mustAdd(t, tr, "/user", "user")
	mustAdd(t, tr, "/u", "u")

	mustAdd(t, tr, "/files/*path", "files-catch")
	mustAdd(t, tr, "/file", "file")
	mustAdd(t, tr, "/fi/:id", "fi-param")
	mustAdd(t, tr, "/f/*other", "f-catch")

	checks := []struct {
		path string
		want string
		key  string
		val  string
	}{
		{"/users/42", "user-param", "id", "42"},
		{"/use", "use", "", ""},
		{"/user", "user", "", ""},
		{"/u", "u", "", ""},
		{"/files/a/b", "files-catch", "path", "/a/b"},
		{"/file", "file", "", ""},
		{"/fi/99", "fi-param", "id", "99"},
		{"/f/x", "f-catch", "other", "/x"},
	}
	for _, tc := range checks {
		m, ok := tr.Lookup(tc.path)
		if !ok || m.Value != tc.want {
			t.Fatalf("Lookup(%q) = %q, %v; want %q, true", tc.path, m.Value, ok, tc.want)
		}
		if tc.key != "" && m.Params.Get(tc.key) != tc.val {
			t.Fatalf("Lookup(%q) param %q = %q, want %q", tc.path, tc.key, m.Params.Get(tc.key), tc.val)
		}
	}
}

func TestInsertionOrderIndependence(t *testing.T) {
	forward := []string{
		"/", "/a", "/ab", "/abc", "/a/:id", "/a/:id/detail",
		"/a/fixed", "/a/fixed/*rest", "/b/*all",
	}
	reverse := make([]string, len(forward))
	for i := range forward {
		reverse[i] = forward[len(forward)-1-i]
	}

	build := func(patterns []string) *rx.Tree[string] {
		tr := rx.New[string]()
		for _, p := range patterns {
			mustAdd(t, tr, p, p)
		}
		return tr
	}

	t1, t2 := build(forward), build(reverse)
	probes := []string{
		"/", "/a", "/ab", "/abc", "/a/123", "/a/123/detail",
		"/a/fixed", "/a/fixed/x/y", "/a/fixed/detail", "/b/", "/b/x", "/missing",
	}
	for _, probe := range probes {
		m1, ok1 := t1.Lookup(probe)
		m2, ok2 := t2.Lookup(probe)
		if ok1 != ok2 || m1.Value != m2.Value || !equalMap(m1.Params.Map(), m2.Params.Map()) {
			t.Fatalf("order mismatch for %q: (%+v, %v) vs (%+v, %v)", probe, m1, ok1, m2, ok2)
		}
	}
}

func TestWorstCaseScaleAndLongPaths(t *testing.T) {
	tr := rx.New[int]()
	const count = 3000
	for i := 0; i < count; i++ {
		mustAdd(t, tr, "/svc/v1/item-"+strconv.Itoa(i)+"/:id", i)
	}
	mustAdd(t, tr, "/svc/*fallback", -1)

	for _, idx := range []int{0, 1, 1499, 2999} {
		path := "/svc/v1/item-" + strconv.Itoa(idx) + "/abc"
		m, ok := tr.Lookup(path)
		if !ok || m.Value != idx || m.Params.Get("id") != "abc" {
			t.Fatalf("Lookup(%q) = %+v, %v", path, m, ok)
		}
	}

	// Huge 10KB single-segment path into param and miss.
	buf := make([]byte, 10<<10)
	for i := range buf {
		buf[i] = 'a'
	}
	hugeVal := string(buf)
	m, ok := tr.Lookup("/svc/v1/item-42/" + hugeVal)
	if !ok || m.Value != 42 || len(m.Params.Get("id")) != len(hugeVal) {
		t.Fatalf("huge param lookup failed: ok=%v len=%d", ok, len(m.Params.Get("id")))
	}

	// Huge non-matching static path falls back cleanly without panic.
	m, ok = tr.Lookup("/svc/" + hugeVal)
	if !ok || m.Value != -1 {
		t.Fatalf("huge fallback = %+v, %v; want -1, true", m, ok)
	}
}

func TestWildcardEdgeCasesAndLiterals(t *testing.T) {
	tr := rx.New[string]()
	mustAdd(t, tr, "/users/:user_id-1.0", "param")
	mustAdd(t, tr, "/files/*sub.path_v2", "catch")

	// Literal ':' and '*' inside lookup path values are captured verbatim.
	m, ok := tr.Lookup("/users/:123*456")
	if !ok || m.Params.Get("user_id-1.0") != ":123*456" {
		t.Fatalf("literal wildcard chars lookup = %+v, %v", m, ok)
	}

	// Query-like and fragment-like strings in Lookup never panic.
	for _, p := range []string{"/users/42?a=1", "/users/42#top", "//", "/\x00"} {
		_ = func() bool {
			_, ok := tr.Lookup(p)
			return ok
		}()
	}

	// Invalid wildcard names containing disallowed symbols or non-ASCII must error.
	for _, bad := range []string{"/u/:bad$name", "/u/:bad@name", "/u/:é", "/u/*bad$"} {
		if err := tr.TryAdd(bad, "x"); err == nil {
			t.Fatalf("TryAdd(%q) unexpectedly succeeded", bad)
		}
	}
}

func TestCaseInsensitiveAndCatchAll(t *testing.T) {
	tr := rx.New[string](rx.WithCaseInsensitive(), nil)
	mustAdd(t, tr, "/Users/:ID", "detail")
	mustAdd(t, tr, "/Kafé/:Nama", "cafe")
	mustAdd(t, tr, "/Files/*Path", "files")

	for _, p := range []string{"/users/AbC", "/USERS/AbC"} {
		m, ok := tr.Lookup(p)
		if !ok || m.Value != "detail" {
			t.Fatalf("Lookup(%q) = %+v, %v", p, m, ok)
		}
		if m.Params.Get("ID") != "AbC" || m.Params.Get("id") != "AbC" {
			t.Fatalf("Lookup(%q) param casing lost: %q", p, m.Params.Get("ID"))
		}
		if m.Pattern != "/Users/:ID" {
			t.Fatalf("Lookup(%q) pattern = %q", p, m.Pattern)
		}
	}
	// Trailing slashes are significant and never normalized by the tree.
	if _, ok := tr.Lookup("/users/AbC/"); ok {
		t.Fatal("Lookup(/users/AbC/) must not match /Users/:ID")
	}

	// Non-ASCII UTF-8 segments must not be corrupted by ASCII case-folding.
	if m, ok := tr.Lookup("/kafé/Éric"); !ok || m.Params.Get("nama") != "Éric" {
		t.Fatalf("unicode case-insensitive lookup = %+v, %v", m, ok)
	}
	if _, ok := tr.Lookup("/KAFÉ/Éric"); ok {
		t.Fatal("case-insensitivity must be ASCII-only, not fold É->é")
	}

	// Catch-all values keep trailing slashes verbatim.
	if m, ok := tr.Lookup("/files/"); !ok || m.Value != "files" || m.Params.Get("path") != "/" {
		t.Fatalf("Lookup(/files/) = %+v, %v; want catch-all with param %q", m, ok, "/")
	}
	if m, ok := tr.Lookup("/FILES/a/b/"); !ok || m.Params.Get("path") != "/a/b/" {
		t.Fatalf("Lookup(/FILES/a/b/) = %+v, %v", m, ok)
	}
	if _, ok := tr.Lookup("/files"); ok {
		t.Fatal("Lookup(/files) must not match /Files/*Path")
	}
	if _, ok := tr.Lookup("//"); ok {
		t.Fatal("Lookup(//) must not match")
	}
}

func TestParamsCloneAndReset(t *testing.T) {
	tr := rx.New[string]()
	mustAdd(t, tr, "/a/:x/:y", "v")
	m, ok := tr.Lookup("/a/one/two")
	if !ok {
		t.Fatal("expected match")
	}

	cloned := m.Params.Clone()
	m.Params.Reset()

	if m.Params.Len() != 0 || m.Params.Get("x") != "" || m.Params.Has("x") || m.Params.Map() != nil {
		t.Fatalf("Reset did not clear Params: %+v", m.Params.List())
	}
	if cloned.Len() != 2 || cloned.Get("x") != "one" || cloned.Get("y") != "two" {
		t.Fatalf("Clone affected by Reset: %+v", cloned.List())
	}

	var empty rx.Params
	if empty.Clone().Len() != 0 {
		t.Fatal("empty Clone should be empty")
	}
}

func TestErrorFormattingAndTrySetConflict(t *testing.T) {
	tr := rx.New[int]()
	mustAdd(t, tr, "/u/:id", 1)

	if err := tr.TrySet("/u/:other", 2); err == nil {
		t.Fatal("expected conflict error from TrySet")
	} else {
		ce, ok := err.(*rx.ConflictError)
		if !ok || ce.Error() == "" {
			t.Fatalf("unexpected conflict error: %T %v", err, err)
		}
	}

	if err := tr.TryAdd("/u/:id", 2); err == nil {
		t.Fatal("expected duplicate error")
	} else if de, ok := err.(*rx.DuplicateError); !ok || de.Error() == "" {
		t.Fatalf("unexpected duplicate error: %T %v", err, err)
	}

	if err := tr.TrySet("bad", 2); err == nil {
		t.Fatal("expected invalid pattern error")
	} else if ipe, ok := err.(*rx.InvalidPatternError); !ok || ipe.Error() == "" {
		t.Fatalf("unexpected invalid pattern error: %T %v", err, err)
	}

	recovered(t, func() { tr.Set("/u/:other", 2) })
}

func TestConcurrentReadWriteWalk(t *testing.T) {
	tr := rx.New[int]()
	for i := 0; i < 40; i++ {
		mustAdd(t, tr, "/base/"+strconv.Itoa(i)+"/:id", i)
	}

	var wg sync.WaitGroup
	for g := 0; g < 6; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 300; i++ {
				if m, ok := tr.Lookup("/base/" + strconv.Itoa(i%40) + "/val"); !ok || m.Value != i%40 {
					t.Errorf("Lookup failed: ok=%v val=%v", ok, m.Value)
					return
				}
				if i%50 == 0 {
					tr.Walk(func(string, int) bool { return i%100 != 0 })
				}
			}
		}(g)
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 40; i < 120; i++ {
			_ = tr.TryAdd("/dynamic/"+strconv.Itoa(i)+"/:id", i)
			tr.Set("/base/"+strconv.Itoa(i%40)+"/:id", i%40)
		}
	}()
	wg.Wait()
}

func TestCanAddAndLookupInto(t *testing.T) {
	tr := rx.New[string](rx.WithoutLocking())
	mustAdd(t, tr, "/users/:id", "user")
	mustAdd(t, tr, "/users/me", "me")
	mustAdd(t, tr, "/files/*path", "files")

	if err := tr.CanAdd("/users/:id/posts"); err != nil {
		t.Fatalf("CanAdd valid pattern failed: %v", err)
	}
	// CanAdd must not mutate the tree.
	if _, ok := tr.Lookup("/users/42/posts"); ok {
		t.Fatal("CanAdd mutated tree")
	}

	for _, pat := range []string{"/users/:id", "/users/:other", "/users/*rest", "/files/:name", "invalid"} {
		if err := tr.CanAdd(pat); err == nil {
			t.Fatalf("CanAdd(%q) unexpectedly succeeded", pat)
		}
	}

	var buf rx.Params
	m, ok := tr.LookupInto("/users/42", &buf)
	if !ok || m.Value != "user" || m.Params.Get("id") != "42" {
		t.Fatalf("LookupInto param = %+v, %v", m, ok)
	}
	if buf.Len() != 1 {
		t.Fatalf("buf.Len() = %d, want 1", buf.Len())
	}

	// Second call reuses buf capacity with zero allocations.
	allocs := testing.AllocsPerRun(50, func() {
		m, ok = tr.LookupInto("/users/99", &buf)
		if !ok || m.Params.Get("id") != "99" {
			t.Fatalf("unexpected match: %+v, %v", m, ok)
		}
	})
	if allocs != 0 {
		t.Fatalf("LookupInto allocs = %v, want 0", allocs)
	}

	// Static match returns nil List() while keeping buf capacity.
	m, ok = tr.LookupInto("/users/me", &buf)
	if !ok || m.Value != "me" || m.Params.List() != nil {
		t.Fatalf("LookupInto static = %+v, %v", m, ok)
	}
	// dst must not retain the params captured by the previous lookup.
	if buf.Len() != 0 {
		t.Fatalf("LookupInto static left stale dst params: %v", buf.List())
	}

	// A miss must also empty dst, and a nil dst must behave like Lookup
	// (no panic) on hit, static, and miss paths alike.
	if _, ok := tr.LookupInto("/users/42", &buf); !ok || buf.Len() != 1 {
		t.Fatalf("LookupInto refill = %v, %v", ok, buf.List())
	}
	if _, ok := tr.LookupInto("/nope", &buf); ok || buf.Len() != 0 {
		t.Fatalf("LookupInto miss = %v, %v, want false and empty dst", ok, buf.List())
	}
	for _, tc := range []struct {
		path string
		ok   bool
	}{{"/users/42", true}, {"/users/me", true}, {"/nope", false}} {
		if _, got := tr.LookupInto(tc.path, nil); got != tc.ok {
			t.Fatalf("LookupInto(%q, nil) ok = %v, want %v", tc.path, got, tc.ok)
		}
	}

	buf.Reset()
	if buf.Len() != 0 || len(buf.List()) != 0 {
		t.Fatalf("Reset did not clear buf: %+v", buf.List())
	}
}

func TestCaseInsensitiveStaticLookupNoAlloc(t *testing.T) {
	tr := rx.New[string](rx.WithCaseInsensitive(), rx.WithoutLocking())
	mustAdd(t, tr, "/health", "ok")
	mustAdd(t, tr, "/users/me", "me")
	mustAdd(t, tr, "/users/:id", "user")

	// Wildcard values keep the lookup's original casing under CI.
	m, ok := tr.Lookup("/USERS/AbC")
	if !ok || m.Value != "user" || m.Params.Get("id") != "AbC" {
		t.Fatalf("CI param lookup = %+v, %v", m, ok)
	}

	// Static CI lookups over an uppercase path must not allocate a lowered
	// copy of the path (previously one alloc per method tree scanned).
	allocs := testing.AllocsPerRun(50, func() {
		got, found := tr.Lookup("/HEALTH")
		if !found || got.Value != "ok" {
			t.Fatalf("Lookup(/HEALTH) = %+v, %v", got, found)
		}
		got, found = tr.Lookup("/Users/Me")
		if !found || got.Value != "me" {
			t.Fatalf("Lookup(/Users/Me) = %+v, %v", got, found)
		}
	})
	if allocs != 0 {
		t.Fatalf("case-insensitive static lookup allocs = %v, want 0", allocs)
	}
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
