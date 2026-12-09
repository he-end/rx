package rx

import "fmt"

// InvalidPatternError reports a pattern that cannot be parsed. It is returned
// by TryAdd/TrySet and used as the panic value by Add/Set.
type InvalidPatternError struct {
	Pattern string
	Reason  string
}

func (e *InvalidPatternError) Error() string {
	return fmt.Sprintf("rx: invalid pattern %q: %s", e.Pattern, e.Reason)
}

// ConflictError reports two patterns that claim the same wildcard position
// with different names, or a ":param" and "*catchAll" that would overlap.
type ConflictError struct {
	Pattern  string
	Existing string
	Kind     string
}

func (e *ConflictError) Error() string {
	return fmt.Sprintf("rx: pattern %q conflicts with existing %s %q", e.Pattern, e.Kind, e.Existing)
}

// DuplicateError reports a pattern that is already registered. It is used by
// Add; Set replaces the existing value instead.
type DuplicateError struct {
	Pattern string
}

func (e *DuplicateError) Error() string {
	return fmt.Sprintf("rx: pattern %q is already registered", e.Pattern)
}
