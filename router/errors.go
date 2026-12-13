package router

import (
	"fmt"
	"strings"
)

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

// MountOptionError reports a Mount that would silently replace router-level
// options the sub-router explicitly configured. Mounted routes are registered in
// the receiving router and served with its settings, so the sub-router's
// conflicting options could not take effect; panicking keeps that from becoming
// an unnoticed behavior change. Options left at their defaults on the
// sub-router are fine and adopt the receiving router's behavior.
type MountOptionError struct {
	Prefix  string
	Options []string
}

func (e *MountOptionError) Error() string {
	return fmt.Sprintf(
		"router: cannot mount sub-router at prefix %q with option(s) %s; configure the receiving router identically or leave the sub-router at defaults",
		e.Prefix, strings.Join(e.Options, ", "),
	)
}

// ServingStateError reports a registration call (Handle, Use, Group, or Mount)
// made after the router — or a router it is mounted onto — has entered
// ServeHTTP. Registration is a setup-phase operation that mutates route
// tables and middleware chains which ServeHTTP reads without locking, so
// registering after serving started would race those reads; instead of
// crashing with a fatal concurrent map access mid-request, the offending
// registration call panics with this error before mutating anything. Finish
// all registration before serving the first request. The panic is an ordinary
// recoverable panic at the registration call site.
type ServingStateError struct {
	Op string
}

func (e *ServingStateError) Error() string {
	return fmt.Sprintf(
		"router: cannot %s after ServeHTTP has started; finish all registration before serving",
		e.Op,
	)
}
