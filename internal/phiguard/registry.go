package phiguard

import "sync"

var (
	registryMu sync.RWMutex
	registry   = make(map[string]Class)
)

// Register records the class of a named field. A later registration for the
// same field replaces the earlier one. Safe for concurrent use.
func Register(field string, c Class) {
	registryMu.Lock()
	defer registryMu.Unlock()
	registry[field] = c
}

// ClassOf reports the class registered for field and whether one was
// registered at all. An unregistered field is reported as P3, the most
// restricted class, with ok false: an unknown field is denied by default.
func ClassOf(field string) (Class, bool) {
	registryMu.RLock()
	defer registryMu.RUnlock()
	c, ok := registry[field]
	if !ok {
		return P3, false
	}
	return c, true
}

// MustClass returns the class registered for field. An unregistered field is
// treated as P3, never as P0: deny by default.
func MustClass(field string) Class {
	if c, ok := ClassOf(field); ok {
		return c
	}
	return P3
}
