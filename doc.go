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
// Tree is safe for concurrent use. Registration (Add, TryAdd, Set, TrySet) is
// serialized, while Lookup can run in parallel. The zero value is ready to use
// and behaves like New with no options.
package rx
