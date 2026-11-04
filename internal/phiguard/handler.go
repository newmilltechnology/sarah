package phiguard

import (
	"context"
	"log/slog"
)

// AllowHandler wraps another slog.Handler and forwards only the attributes
// whose full dotted key path is on an allow-list given at construction, for
// example "request_id", "action", "outcome", "code", "tenant_id", "user_id",
// "object_type" and "object_id".
//
// Every other attribute is dropped, not masked, including attributes inside
// groups and attributes added with WithAttrs. A group is dropped entirely
// once nothing inside it survives.
//
// The message text passes through unchanged. Callers must never put data in
// the message: the allow-list cannot see it. Put data in attributes, where
// the allow-list decides.
//
// Key paths are dotted: an attribute nested in groups "a" and "b" has path
// "a.b.key", and it passes only if that exact path is on the allow-list. An
// allow-list entry never grants passage to the other keys inside that group.
type AllowHandler struct {
	next   slog.Handler
	allow  map[string]struct{}
	prefix string
}

// NewAllowHandler returns a handler that wraps next and passes only the
// attributes whose full dotted key path is in allow.
func NewAllowHandler(next slog.Handler, allow ...string) slog.Handler {
	set := make(map[string]struct{}, len(allow))
	for _, key := range allow {
		set[key] = struct{}{}
	}
	return &AllowHandler{next: next, allow: set}
}

// Enabled reports whether the wrapped handler would emit at level.
func (h *AllowHandler) Enabled(ctx context.Context, level slog.Level) bool {
	return h.next.Enabled(ctx, level)
}

// Handle forwards the record with its message unchanged and its attributes
// reduced to the allow-listed ones.
func (h *AllowHandler) Handle(ctx context.Context, r slog.Record) error {
	var as []slog.Attr
	r.Attrs(func(a slog.Attr) bool {
		as = append(as, a)
		return true
	})
	forwarded := slog.NewRecord(r.Time, r.Level, r.Message, r.PC)
	forwarded.AddAttrs(h.filter(h.prefix, as)...)
	return h.next.Handle(ctx, forwarded)
}

// WithAttrs returns a handler that carries only the allow-listed attributes.
func (h *AllowHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	kept := h.filter(h.prefix, attrs)
	return &AllowHandler{next: h.next.WithAttrs(kept), allow: h.allow, prefix: h.prefix}
}

// WithGroup returns a handler whose attribute paths are prefixed by name.
func (h *AllowHandler) WithGroup(name string) slog.Handler {
	if name == "" {
		return h
	}
	prefix := name
	if h.prefix != "" {
		prefix = h.prefix + "." + name
	}
	return &AllowHandler{next: h.next.WithGroup(name), allow: h.allow, prefix: prefix}
}

// filter returns the attributes of as whose full dotted path is on the
// allow-list. Groups survive only when something inside them survives. A
// value that implements slog.LogValuer is resolved first, so a LogValuer that
// resolves to a group is filtered key by key like any other group, and one
// that resolves to a plain value is judged by its own key.
func (h *AllowHandler) filter(prefix string, as []slog.Attr) []slog.Attr {
	out := make([]slog.Attr, 0, len(as))
	for _, a := range as {
		v := a.Value.Resolve()
		path := a.Key
		if prefix != "" {
			path = prefix + "." + a.Key
		}
		if v.Kind() == slog.KindGroup {
			if kept := h.filter(path, v.Group()); len(kept) > 0 {
				out = append(out, slog.Attr{Key: a.Key, Value: slog.GroupValue(kept...)})
			}
			continue
		}
		if _, ok := h.allow[path]; ok {
			out = append(out, slog.Attr{Key: a.Key, Value: v})
		}
	}
	return out
}
