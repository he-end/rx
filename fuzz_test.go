package rx_test

import (
	"strings"
	"testing"

	"github.com/yaudahsi/rx"
)

// FuzzTryAddAndLookup checks that no input can panic TryAdd or Lookup.
func FuzzTryAddAndLookup(f *testing.F) {
	f.Add("/users/:id", "/users/42")
	f.Add("/files/*path", "/files/a/b")
	f.Add("/", "/")
	f.Add("/*all", "/x/y")
	f.Add("/:a/:b", "/1/2")
	f.Add("/a", "a")
	f.Add("/a/*b", "/a")
	f.Add("/a/../b", "/a/b")
	f.Add("/a/./b", "/a/b")
	f.Add("/a\\b", "/a/b")
	f.Add("/a\x00b", "/a/b")
	f.Add("", "")

	f.Fuzz(func(t *testing.T, pattern, path string) {
		tr := rx.New[string]()
		_ = tr.TryAdd(pattern, "value")
		tr.Lookup(path)
		tr.Lookup(pattern)
	})
}

// FuzzStaticEquivalence checks that a tree of static routes behaves exactly
// like the equivalent map for every lookup path.
func FuzzStaticEquivalence(f *testing.F) {
	f.Add("/a", "/a")
	f.Add("/a/b", "/a/b/c")
	f.Add("/users", "/users/")
	f.Add("/", "/")

	f.Fuzz(func(t *testing.T, pattern, lookup string) {
		if strings.ContainsAny(pattern, ":*") || strings.ContainsAny(lookup, ":*") {
			return
		}
		tr := rx.New[string]()
		want := make(map[string]string)
		if err := tr.TryAdd(pattern, "v"); err == nil {
			want[pattern] = "v"
		}
		if lookup != "" && lookup[0] == '/' {
			if err := tr.TryAdd(lookup, "w"); err == nil {
				want[lookup] = "w"
			}
		}

		got, ok := tr.Lookup(lookup)
		wantValue, wantOK := want[lookup]
		if ok != wantOK {
			t.Fatalf("pattern=%q lookup=%q ok=%v, want %v", pattern, lookup, ok, wantOK)
		}
		if ok && got.Value != wantValue {
			t.Fatalf("pattern=%q lookup=%q value=%q, want %q", pattern, lookup, got.Value, wantValue)
		}
	})
}

// FuzzOptionsAndSet fuzzes Tree with case-insensitive matching, TrySet
// replacements, wildcard routes, and Walk to ensure no panics or inconsistent
// matches occur.
func FuzzOptionsAndSet(f *testing.F) {
	f.Add("/Users/:id", "/users/42", true)
	f.Add("/files/*path", "/FILES/a/b/", false)
	f.Add("/a/:x/:y", "/a/1/2", true)
	f.Add("/", "/", true)
	f.Add("/*all", "//", false)

	f.Fuzz(func(t *testing.T, pattern, lookup string, ci bool) {
		var opts []rx.Option
		if ci {
			opts = append(opts, rx.WithCaseInsensitive())
		}
		tr := rx.New[int](opts...)
		if err := tr.TryAdd(pattern, 1); err == nil {
			if err := tr.TrySet(pattern, 2); err != nil {
				t.Fatalf("TrySet(%q) failed after TryAdd succeeded: %v", pattern, err)
			}
		}
		if m, ok := tr.Lookup(lookup); ok {
			if m.Value != 2 {
				t.Fatalf("Lookup(%q).Value = %d, want 2", lookup, m.Value)
			}
			_ = m.Params.Clone().Map()
		}
		tr.Walk(func(string, int) bool { return true })
	})
}
