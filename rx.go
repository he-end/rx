package rx

import "sync"

// Tree is a compressed radix tree mapping URL path patterns to values of type
// T. By default, its operations are safe for concurrent use. A Tree created
// with WithoutLocking requires callers to finish all mutations before
// concurrent reads begin. The zero value is ready to use and behaves like New
// with no options; a Tree must not be copied after first use.
type Tree[T any] struct {
	mu     sync.RWMutex
	root   *node[T]
	config config
}

// Map is a Tree storing arbitrary values. It is a drop-in replacement for a
// map[string]any route table.
type Map = Tree[any]

type config struct {
	caseInsensitive bool
	noLock          bool
}

// Option configures a Tree created by New.
type Option func(*config)

// WithoutLocking disables internal RWMutex synchronization on Tree operations.
// Use it when all routes are registered before concurrent lookups begin. With
// this option, no operation may mutate the Tree concurrently with any other
// operation; the caller is responsible for synchronization during setup.
func WithoutLocking() Option {
	return func(c *config) { c.noLock = true }
}

// WithCaseInsensitive makes static path segments match ASCII case-insensitively.
// Wildcard names keep the casing used at registration, so Request.PathValue
// must be called with that name; Params.Get still accepts any casing.
func WithCaseInsensitive() Option {
	return func(c *config) { c.caseInsensitive = true }
}

// New returns an empty Tree configured with opts.
func New[T any](opts ...Option) *Tree[T] {
	t := &Tree[T]{}
	for _, opt := range opts {
		if opt != nil {
			opt(&t.config)
		}
	}
	return t
}

// TryAdd registers pattern with value and reports invalid patterns, conflicts,
// and duplicates instead of panicking.
func (t *Tree[T]) TryAdd(pattern string, value T) error {
	if !t.config.noLock {
		t.mu.Lock()
		defer t.mu.Unlock()
	}
	return t.add(pattern, value, false)
}

// CanAdd reports whether pattern can be registered without modifying the tree.
func (t *Tree[T]) CanAdd(pattern string) error {
	if !t.config.noLock {
		t.mu.RLock()
		defer t.mu.RUnlock()
	}
	return t.canAdd(pattern)
}

// Add registers pattern with value. It panics with *InvalidPatternError,
// *ConflictError, or *DuplicateError when the pattern cannot be registered.
func (t *Tree[T]) Add(pattern string, value T) {
	if err := t.TryAdd(pattern, value); err != nil {
		panic(err)
	}
}

// TrySet registers pattern with value, replacing the value when the pattern is
// already registered. Invalid patterns and conflicts are reported instead of
// panicking.
func (t *Tree[T]) TrySet(pattern string, value T) error {
	if !t.config.noLock {
		t.mu.Lock()
		defer t.mu.Unlock()
	}
	return t.add(pattern, value, true)
}

// Set registers pattern with value, replacing the value when the pattern is
// already registered. It panics with *InvalidPatternError or *ConflictError
// when the pattern cannot be registered.
func (t *Tree[T]) Set(pattern string, value T) {
	if err := t.TrySet(pattern, value); err != nil {
		panic(err)
	}
}

// Lookup resolves path and returns the matched value together with the captured
// wildcards. It never panics and reports no match for empty paths or paths that
// do not start with "/".
//
// Matching is exact: a trailing slash is part of the path, so "/users" and
// "/users/" resolve different patterns, and empty segments ("//") are not
// collapsed. Canonicalize a request URI before calling Lookup; package router
// does this in its ServeHTTP implementation.
func (t *Tree[T]) Lookup(path string) (Match[T], bool) {
	if t.config.noLock {
		return t.lookup(path, nil)
	}
	t.mu.RLock()
	m, ok := t.lookup(path, nil)
	t.mu.RUnlock()
	return m, ok
}

// LookupInto resolves path like Lookup, reusing dst's backing slice when dst is
// non-nil to avoid wildcard slice allocations. On return, dst holds the updated
// buffer (still empty when no match or no wildcards). A nil dst behaves like
// Lookup and is left untouched.
func (t *Tree[T]) LookupInto(path string, dst *Params) (Match[T], bool) {
	var buf []Param
	if dst != nil {
		buf = dst.list[:0]
	}
	var m Match[T]
	var ok bool
	if t.config.noLock {
		m, ok = t.lookup(path, buf)
	} else {
		t.mu.RLock()
		m, ok = t.lookup(path, buf)
		t.mu.RUnlock()
	}
	if dst != nil {
		if ok && m.Params.Len() > 0 {
			dst.list = m.Params.list
		} else {
			dst.list = dst.list[:0]
			if ok {
				m.Params.list = nil
			}
		}
	}
	return m, ok
}

// Walk calls fn for every registered pattern and value in the tree.
// Iteration stops early if fn returns false. Walk collects the entries first
// and calls fn after releasing the tree lock, so fn may call Lookup, Add, or
// Set on a locking tree. Patterns added during the walk are not visited.
func (t *Tree[T]) Walk(fn func(pattern string, value T) bool) {
	if fn == nil {
		return
	}
	var entries []entry[T]
	if t.config.noLock {
		entries = collectEntries(t.root, nil)
	} else {
		t.mu.RLock()
		entries = collectEntries(t.root, nil)
		t.mu.RUnlock()
	}

	for _, e := range entries {
		if !fn(e.pattern, e.value) {
			return
		}
	}
}

// Match is the result of a successful Lookup.
type Match[T any] struct {
	// Value is the value registered for Pattern.
	Value T
	// Params holds wildcards captured from the lookup path.
	Params Params
	// Pattern is the pattern string exactly as it was registered.
	Pattern string
}

func (t *Tree[T]) normalizePattern(pattern string) (string, error) {
	if err := validatePattern(pattern); err != nil {
		return "", err
	}
	path := pattern
	if t.config.caseInsensitive {
		path = asciiLower(path)
	}
	return path, nil
}

func (t *Tree[T]) canAdd(pattern string) error {
	path, err := t.normalizePattern(pattern)
	if err != nil {
		return err
	}
	if t.root == nil {
		return nil
	}
	return canInsertPattern(t.root, path, pattern)
}

func (t *Tree[T]) add(pattern string, value T, replace bool) error {
	path, err := t.normalizePattern(pattern)
	if err != nil {
		return err
	}
	if t.root == nil {
		t.root = &node[T]{}
	}
	return insertPattern(t.root, path, pattern, pattern, value, replace)
}

func (t *Tree[T]) lookup(path string, buf []Param) (Match[T], bool) {
	if t.root == nil || path == "" || path[0] != '/' {
		return Match[T]{}, false
	}
	return matchNode(t.root, path, path, buf, t.config.caseInsensitive)
}
