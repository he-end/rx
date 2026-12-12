package rx

import (
	"context"
	"iter"
)

// Param is a single wildcard key/value pair captured during Lookup.
type Param struct {
	Key   string
	Value string
}

// Params holds the wildcards captured for one match. The zero value is valid
// and empty. Lookup only allocates a Params slice when the matched pattern
// contains wildcards.
//
// Params returned by a router request context are valid only until that
// request's ServeHTTP call returns. The router reuses their backing storage;
// do not retain them or a slice returned by List for later or concurrent use.
// Call Clone before starting a goroutine or otherwise using Params after the
// handler returns. Range and All iterate without exposing the backing slice, so
// the values they yield stay valid after ServeHTTP returns.
type Params struct {
	list []Param
}

// Reset empties the slice while preserving its allocated capacity and clearing
// string references so pooled backing arrays do not retain request strings.
func (p *Params) Reset() {
	clear(p.list[:cap(p.list)])
	p.list = p.list[:0]
}

// Clone returns an independent copy of Params safe for asynchronous use.
func (p Params) Clone() Params {
	if len(p.list) == 0 {
		return Params{}
	}
	cp := make([]Param, len(p.list))
	copy(cp, p.list)
	return Params{list: cp}
}

// Len returns the number of captured wildcards.
func (p Params) Len() int {
	return len(p.list)
}

// Get returns the value for key, or "" if it is not present.
func (p Params) Get(key string) string {
	v, _ := p.Lookup(key)
	return v
}

// Lookup returns the value for key and whether it was present. Matching is
// exact first; if that fails, an ASCII case-insensitive match is attempted so
// that Get("ID") still finds a pattern registered as "/users/:id".
func (p Params) Lookup(key string) (string, bool) {
	for _, kv := range p.list {
		if kv.Key == key {
			return kv.Value, true
		}
	}
	for _, kv := range p.list {
		if asciiEqualFold(kv.Key, key) {
			return kv.Value, true
		}
	}
	return "", false
}

// Has reports whether key was captured.
func (p Params) Has(key string) bool {
	_, ok := p.Lookup(key)
	return ok
}

// List returns the captured wildcards in path order. The returned slice is
// owned by the Params and must not be modified. For Params obtained from a
// router request context, the slice is valid only until ServeHTTP returns;
// clone the Params before retaining the slice or using it asynchronously.
//
// Prefer Range or All for read-only iteration: they yield strings instead of
// exposing the backing slice, so callers cannot corrupt the Params seen by
// other middleware and handlers, and the yielded strings stay valid after
// ServeHTTP returns.
func (p Params) List() []Param {
	return p.list
}

// Range calls f for each captured wildcard in path order, stopping early when f
// returns false. A nil f is a no-op.
//
// Unlike List, Range never exposes the backing slice: f cannot mutate the
// Params observed by later middleware or handlers, and the yielded strings
// remain valid after ServeHTTP returns.
func (p Params) Range(f func(key, value string) bool) {
	if f == nil {
		return
	}
	for _, kv := range p.list {
		if !f(kv.Key, kv.Value) {
			return
		}
	}
}

// All returns an iterator over the captured wildcards in path order, for use in
// a range loop:
//
//	for key, value := range params.All() {
//		// use key and value
//	}
//
// Like Range, All does not expose the backing slice, and the yielded strings
// remain valid after ServeHTTP returns.
func (p Params) All() iter.Seq2[string, string] {
	return func(yield func(string, string) bool) {
		for _, kv := range p.list {
			if !yield(kv.Key, kv.Value) {
				return
			}
		}
	}
}

// Map returns the captured wildcards as a map keyed by the wildcard names as
// written in the registered pattern. It returns nil when no wildcards were
// captured.
func (p Params) Map() map[string]string {
	if len(p.list) == 0 {
		return nil
	}
	out := make(map[string]string, len(p.list))
	for _, kv := range p.list {
		out[kv.Key] = kv.Value
	}
	return out
}

type paramsKey struct{}

// WithParams returns a copy of ctx carrying p. A nil ctx is treated as
// context.Background().
func WithParams(ctx context.Context, p Params) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, paramsKey{}, p)
}

// ParamsFromContext returns the Params stored by WithParams, or the zero value
// if ctx is nil or carries none. Params obtained from a router request context
// must not be retained beyond that request's ServeHTTP call: the router reuses
// their backing storage. Call Clone before using them asynchronously.
func ParamsFromContext(ctx context.Context) Params {
	if ctx == nil {
		return Params{}
	}
	p, _ := ctx.Value(paramsKey{}).(Params)
	return p
}

type patternKey struct{}

// WithPattern returns a copy of ctx carrying the matched route pattern.
// A nil ctx is treated as context.Background().
func WithPattern(ctx context.Context, pattern string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, patternKey{}, pattern)
}

// PatternFromContext returns the matched route pattern stored by WithPattern,
// or "" if ctx is nil or carries none.
func PatternFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	p, _ := ctx.Value(patternKey{}).(string)
	return p
}

// asciiEqualFold reports whether a and b are equal ignoring ASCII case.
func asciiEqualFold(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := 0; i < len(a); i++ {
		x, y := a[i], b[i]
		if x >= 'A' && x <= 'Z' {
			x += 'a' - 'A'
		}
		if y >= 'A' && y <= 'Z' {
			y += 'a' - 'A'
		}
		if x != y {
			return false
		}
	}
	return true
}
