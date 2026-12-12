// Package rx stores URL path patterns in a compressed radix tree
// (radix/trie) and resolves them with httprouter-style wildcards.
//
// A Tree maps pattern strings to values of an arbitrary type T, so it can
// replace a plain 'map [ string ] any' route table while still supporting dynamic
// segments:
//
//	tree := rx.New[any]()
//	tree.Add("/users/:id", "user detail")
//	tree.Add("/files/*path", "static file")
//
//	m, ok := tree.Lookup("/users/42")
//	// ok == true, m.Value == "user detail", m.Params.Get("id") == "42"
//
// Patterns use two wildcard forms:
//
//   - ":name" matches exactly one non-empty path segment.
//   - "*name" matches the rest of the path, including its leading slash. It
//     must be the last segment of the pattern.
//
// A pattern may not capture the same wildcard name twice, even when the names
// differ only by ASCII case: "/:id/:id" and "/:id/:ID" are invalid. Without this
// rule Params.Get and Request.PathValue could resolve the shadowed name to
// different segments.
//
// Static segments take priority over ":name", and ":name" takes priority over
// "*name". Matching backtracks, so a static branch that fails deeper in the
// tree still allows a sibling wildcard branch to match.
//
// Matching is exact: trailing slashes are significant. A lookup for "/users"
// does not match a tree that only contains "/users/", and vice versa. The
// catch-all pattern "/files/*name" requires the "/files/" prefix, so it matches
// "/files/" (name == "/") but not "/files", and it captures trailing slashes
// verbatim ("/files/a/" yields name == "/a/"). Empty path segments ("//",
// "/a//") are matched literally rather than collapsed. Canonicalizing a
// request URI (dot segments, duplicate slashes, trailing-slash redirects) is
// the HTTP layer's job; package router implements it.
//
// By default, Tree is safe for concurrent use: registration methods (Add,
// TryAdd, Set, TrySet) synchronize with each other and with lookups. Multiple
// Lookup calls can run in parallel. This is useful when a tree may be updated
// while other goroutines read it:
//
//	tree := New[string]() // locking is enabled by default
//	tree.Add("/ready", "ok")
//	// Concurrent Lookup and Add/Set calls are safe on this tree.
//
// For a tree that is configured once and only read afterward, pass
// [WithoutLocking] to avoid the internal RWMutex on every operation:
//
//	tree := New[string](WithoutLocking())
//	tree.Add("/ready", "ok") // finish all registration before serving
//	value, ok := tree.Lookup("/ready")
//
// WithoutLocking disables synchronization; it does not make concurrent
// mutation safe. Do not call Add, TryAdd, Set, or TrySet concurrently with any
// other operation on that tree. Read-only operations such as Lookup and
// CanAdd may run concurrently after setup is complete, while no goroutine
// mutates the tree.
// The zero value is ready to use and behaves like New with no options.
//
// # ParamsFromContext returns the route parameters associated with ctx.
//
// ## WARNING:
//
// The returned Params is backed by a pooled buffer that is recycled
// as soon as ServeHTTP returns. Do NOT retain the returned Params or ctx
// across goroutines after the HTTP handler finishes; call params.Clone()
// or CloneContext(ctx) before spawning background work.
package rx
