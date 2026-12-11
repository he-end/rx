package router

import "fmt"

// GroupStateError reports a Group.Use call made after the group's middleware
// snapshot was already sealed by an earlier route registration, sub-group
// creation, or mount. Group middleware is bound at registration time, so late
// Use calls would silently change only some routes; this error is used as the
// panic value instead.
type GroupStateError struct {
	Op     string
	Prefix string
	Reason string
}

func (e *GroupStateError) Error() string {
	return fmt.Sprintf(
		"router: Group.%s on prefix %q is not allowed after %s; call Use before registering routes, creating sub-groups, or mounting",
		e.Op, e.Prefix, e.Reason,
	)
}

// DuplicateMountError reports an attempt to mount the same sub-router at the
// same prefix more than once. Mount is intentionally not idempotent: a second
// mount with a different group would silently drop that group's middleware,
// and repeating it would risk duplicate route registration.
type DuplicateMountError struct {
	Prefix string
}

func (e *DuplicateMountError) Error() string {
	return fmt.Sprintf(
		"router: sub-router is already mounted at prefix %q; mount each sub-router at a given prefix only once",
		e.Prefix,
	)
}
