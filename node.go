package rx

import (
	"fmt"
	"strings"
)

type kind uint8

const (
	kindStatic kind = iota
	kindParam
	kindCatchAll
)

type node[T any] struct {
	prefix   string
	indices  string
	children []*node[T]
	param    *node[T]
	catchAll *node[T]
	kind     kind
	name     string
	value    T
	hasValue bool
	pattern  string
	// names holds the wildcard names exactly as written in pattern. Node names
	// are normalized for matching, but Params keys must keep the registration
	// casing because Request.PathValue is case-sensitive.
	names []string
}

// insertPattern walks path, creating static, param, and catch-all nodes as
// needed, and stores value at the final node. path is the normalized form used
// for matching, while orig is the pattern as written and is used to recover the
// original wildcard names.
func insertPattern[T any](root *node[T], path, orig, pattern string, value T, replace bool) error {
	n := root
	var names []string
	for len(path) > 0 {
		switch path[0] {
		case ':':
			name, tail := splitWildcard(path)
			origName, origTail := splitWildcard(orig)
			names = append(names, origName)
			if n.catchAll != nil {
				return &ConflictError{Pattern: pattern, Existing: n.catchAll.name, Kind: "catch-all"}
			}
			if n.param == nil {
				n.param = &node[T]{kind: kindParam, name: name}
			} else if n.param.name != name {
				return &ConflictError{Pattern: pattern, Existing: n.param.name, Kind: "param"}
			}
			n = n.param
			path = tail
			orig = origTail

		case '*':
			name := path[1:]
			names = append(names, orig[1:])
			if n.param != nil {
				return &ConflictError{Pattern: pattern, Existing: n.param.name, Kind: "param"}
			}
			if n.catchAll == nil {
				n.catchAll = &node[T]{
					kind:     kindCatchAll,
					name:     name,
					value:    value,
					hasValue: true,
					pattern:  pattern,
					names:    names,
				}
				return nil
			}
			if n.catchAll.name != name {
				return &ConflictError{Pattern: pattern, Existing: n.catchAll.name, Kind: "catch-all"}
			}
			if n.catchAll.hasValue && !replace {
				return &DuplicateError{Pattern: pattern}
			}
			n.catchAll.value = value
			n.catchAll.hasValue = true
			n.catchAll.pattern = pattern
			n.catchAll.names = names
			return nil

		default:
			end := nextWildcard(path)
			n = insertStatic(n, path[:end])
			path = path[end:]
			orig = orig[end:]
		}
	}

	if n.hasValue && !replace {
		return &DuplicateError{Pattern: pattern}
	}
	n.value = value
	n.hasValue = true
	n.pattern = pattern
	n.names = names
	return nil
}

// canInsertPattern checks whether pattern can be inserted into root without
// mutating the tree or allocating new nodes.
func canInsertPattern[T any](root *node[T], path, pattern string) error {
	n := root
	for len(path) > 0 {
		switch path[0] {
		case ':':
			name, tail := splitWildcard(path)
			if n.catchAll != nil {
				return &ConflictError{Pattern: pattern, Existing: n.catchAll.name, Kind: "catch-all"}
			}
			if n.param == nil {
				return nil
			}
			if n.param.name != name {
				return &ConflictError{Pattern: pattern, Existing: n.param.name, Kind: "param"}
			}
			n = n.param
			path = tail

		case '*':
			name := path[1:]
			if n.param != nil {
				return &ConflictError{Pattern: pattern, Existing: n.param.name, Kind: "param"}
			}
			if n.catchAll == nil {
				return nil
			}
			if n.catchAll.name != name {
				return &ConflictError{Pattern: pattern, Existing: n.catchAll.name, Kind: "catch-all"}
			}
			if n.catchAll.hasValue {
				return &DuplicateError{Pattern: pattern}
			}
			return nil

		default:
			end := nextWildcard(path)
			next, diverges := findStatic(n, path[:end])
			if diverges {
				return nil
			}
			n = next
			path = path[end:]
		}
	}

	if n.hasValue {
		return &DuplicateError{Pattern: pattern}
	}
	return nil
}

// findStatic walks existing static nodes matching text. It reports diverges=true
// when inserting text would split a prefix or create a new static child, in which
// case no existing subtree can conflict with the rest of the pattern.
func findStatic[T any](n *node[T], text string) (*node[T], bool) {
	for {
		common := lcp(n.prefix, text)
		if common < len(n.prefix) {
			return nil, true
		}
		rest := text[len(n.prefix):]
		if rest == "" {
			return n, false
		}
		i := strings.IndexByte(n.indices, rest[0])
		if i < 0 {
			return nil, true
		}
		n = n.children[i]
		text = rest
	}
}

// insertStatic inserts a literal path chunk below n and returns the node that
// represents the end of the chunk, splitting an existing prefix when needed.
func insertStatic[T any](n *node[T], text string) *node[T] {
	for {
		common := lcp(n.prefix, text)
		if common < len(n.prefix) {
			child := &node[T]{
				prefix:   n.prefix[common:],
				indices:  n.indices,
				children: n.children,
				param:    n.param,
				catchAll: n.catchAll,
				value:    n.value,
				hasValue: n.hasValue,
				pattern:  n.pattern,
				names:    n.names,
			}
			n.prefix = n.prefix[:common]
			n.indices = child.prefix[:1]
			n.children = []*node[T]{child}
			n.param = nil
			n.catchAll = nil
			var zero T
			n.value = zero
			n.hasValue = false
			n.pattern = ""
			n.names = nil
		}

		rest := text[len(n.prefix):]
		if rest == "" {
			return n
		}
		if i := strings.IndexByte(n.indices, rest[0]); i >= 0 {
			n = n.children[i]
			text = rest
			continue
		}

		child := &node[T]{prefix: rest}
		n.indices += rest[:1]
		n.children = append(n.children, child)
		return child
	}
}

// matchNode matches p against n. subj is the original-case slice of the lookup
// path with the same length as p, used to recover wildcard values. When ci is
// true, static prefixes are compared ASCII case-insensitively instead of
// matching against a lowered copy of the whole path, so case-insensitive
// lookups never allocate merely to normalize the lookup path.
func matchNode[T any](n *node[T], subj, p string, params []Param, ci bool) (Match[T], bool) {
	if n.kind == kindParam {
		end := len(p)
		if i := strings.IndexByte(p, '/'); i >= 0 {
			end = i
		}
		if end == 0 {
			return Match[T]{}, false
		}
		params = append(params, Param{Key: n.name, Value: subj[:end]})
		subj, p = subj[end:], p[end:]
	} else {
		if len(p) < len(n.prefix) {
			return Match[T]{}, false
		}
		if ci {
			if !asciiEqualFold(p[:len(n.prefix)], n.prefix) {
				return Match[T]{}, false
			}
		} else if p[:len(n.prefix)] != n.prefix {
			return Match[T]{}, false
		}
		subj, p = subj[len(n.prefix):], p[len(n.prefix):]
	}

	if p == "" {
		if n.hasValue {
			return Match[T]{Value: n.value, Params: Params{list: applyNames(n.names, params)}, Pattern: n.pattern}, true
		}
		if n.catchAll != nil {
			return catchAllMatch(n, params, "")
		}
		return Match[T]{}, false
	}

	first := p[0]
	if ci {
		first = asciiLowerByte(first)
	}
	if i := strings.IndexByte(n.indices, first); i >= 0 {
		if m, ok := matchNode(n.children[i], subj, p, params, ci); ok {
			return m, true
		}
	}
	if n.param != nil {
		if m, ok := matchNode(n.param, subj, p, params, ci); ok {
			return m, true
		}
	}
	if n.catchAll != nil {
		return catchAllMatch(n, params, subj)
	}
	return Match[T]{}, false
}

func catchAllMatch[T any](n *node[T], params []Param, rest string) (Match[T], bool) {
	params = append(params, Param{Key: n.catchAll.name, Value: "/" + rest})
	return Match[T]{
		Value:   n.catchAll.value,
		Params:  Params{list: applyNames(n.catchAll.names, params)},
		Pattern: n.catchAll.pattern,
	}, true
}

// applyNames replaces the normalized wildcard keys gathered during matching
// with the names written in the registered pattern. The order of params always
// follows the order of names in the pattern. If the lengths disagree (which
// should not happen), the normalized keys are kept as a safe fallback.
func applyNames(names []string, params []Param) []Param {
	if len(names) != len(params) {
		return params
	}
	for i := range params {
		params[i].Key = names[i]
	}
	return params
}

// nextWildcard returns the index of the next ':' or '*' that starts a segment,
// or len(path) when the path has no more wildcards.
func nextWildcard(path string) int {
	for i := 1; i < len(path); i++ {
		if (path[i] == ':' || path[i] == '*') && path[i-1] == '/' {
			return i
		}
	}
	return len(path)
}

// splitWildcard splits ":name/rest" into "name" and "/rest".
func splitWildcard(path string) (name, tail string) {
	if i := strings.IndexByte(path, '/'); i >= 0 {
		return path[1:i], path[i:]
	}
	return path[1:], ""
}

func lcp(a, b string) int {
	n := len(a)
	if len(b) < n {
		n = len(b)
	}
	i := 0
	for i < n && a[i] == b[i] {
		i++
	}
	return i
}

func asciiLowerByte(c byte) byte {
	if c >= 'A' && c <= 'Z' {
		return c + ('a' - 'A')
	}
	return c
}

func asciiLower(s string) string {
	for i := 0; i < len(s); i++ {
		if c := s[i]; c >= 'A' && c <= 'Z' {
			b := []byte(s)
			for j := i; j < len(b); j++ {
				if c := b[j]; c >= 'A' && c <= 'Z' {
					b[j] = c + ('a' - 'A')
				}
			}
			return string(b)
		}
	}
	return s
}

func validatePattern(pattern string) error {
	if pattern == "" {
		return &InvalidPatternError{Pattern: pattern, Reason: "pattern is empty"}
	}
	if pattern[0] != '/' {
		return &InvalidPatternError{Pattern: pattern, Reason: `pattern must start with "/"`}
	}
	for i := range pattern {
		if c := pattern[i]; c < 0x20 || c == 0x7f || c == '\\' {
			return &InvalidPatternError{Pattern: pattern, Reason: "pattern contains a control character or backslash"}
		}
	}
	if strings.ContainsAny(pattern, "?#") {
		return &InvalidPatternError{Pattern: pattern, Reason: "pattern must not contain a query or fragment"}
	}
	if pattern == "/" {
		return nil
	}

	segments := strings.Split(pattern[1:], "/")
	seen := make(map[string]struct{}, 2)
	for i, seg := range segments {
		if seg == "" {
			if i == len(segments)-1 {
				continue
			}
			return &InvalidPatternError{Pattern: pattern, Reason: "empty path segment"}
		}
		if seg == "." || seg == ".." {
			return &InvalidPatternError{Pattern: pattern, Reason: "dot path segments are not allowed"}
		}
		switch seg[0] {
		case ':':
			name := seg[1:]
			if !validName(name) {
				return &InvalidPatternError{Pattern: pattern, Reason: fmt.Sprintf("invalid wildcard name %q", name)}
			}
			if err := claimWildcardName(pattern, seen, name); err != nil {
				return err
			}
		case '*':
			if i != len(segments)-1 {
				return &InvalidPatternError{Pattern: pattern, Reason: "catch-all must be the last segment"}
			}
			name := seg[1:]
			if !validName(name) {
				return &InvalidPatternError{Pattern: pattern, Reason: fmt.Sprintf("invalid wildcard name %q", name)}
			}
			if err := claimWildcardName(pattern, seen, name); err != nil {
				return err
			}
		default:
			if strings.ContainsAny(seg, ":*") {
				return &InvalidPatternError{Pattern: pattern, Reason: "wildcards must start a segment"}
			}
		}
	}
	return nil
}

// claimWildcardName records name as claimed by pattern, rejecting duplicates
// that differ only by ASCII case. Params.Lookup matches keys case-insensitively,
// so "/:id/:ID" would otherwise capture two values under one key and let
// Params.Get and Request.PathValue disagree about which one is authoritative.
func claimWildcardName(pattern string, seen map[string]struct{}, name string) error {
	key := asciiLower(name)
	if _, dup := seen[key]; dup {
		return &InvalidPatternError{Pattern: pattern, Reason: fmt.Sprintf("duplicate wildcard name %q", name)}
	}
	seen[key] = struct{}{}
	return nil
}

func validName(name string) bool {
	if name == "" {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		switch {
		case c >= 'a' && c <= 'z',
			c >= 'A' && c <= 'Z',
			c >= '0' && c <= '9',
			c == '_', c == '-', c == '.':
		default:
			return false
		}
	}
	return true
}

type entry[T any] struct {
	pattern string
	value   T
}

func collectEntries[T any](n *node[T], out []entry[T]) []entry[T] {
	if n == nil {
		return out
	}
	if n.hasValue {
		out = append(out, entry[T]{pattern: n.pattern, value: n.value})
	}
	for _, c := range n.children {
		out = collectEntries(c, out)
	}
	if n.param != nil {
		out = collectEntries(n.param, out)
	}
	if n.catchAll != nil {
		out = collectEntries(n.catchAll, out)
	}
	return out
}
