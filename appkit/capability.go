package appkit

// CapabilitySnapshot is a point-in-time view of the registered capabilities.
// Useful for the /api/system/capabilities endpoint response payload; do not
// rely on it for authorization. Cloud may change capability flags at runtime,
// so handlers that need them should call
// CapabilityQuery.IsCapabilityEnabled at request time instead.
type CapabilitySnapshot struct {
	Edition      string          `json:"edition"`
	Capabilities map[string]bool `json:"capabilities"`
}

// CapabilityQuery is the read side of the capability store, exposed to
// modules (and through them, to HTTP handlers / task handlers) so they
// can inspect the current capability state. *Builder satisfies
// this interface; pass a Builder where a CapabilityQuery is expected and
// the handler will see live updates.
type CapabilityQuery interface {
	IsCapabilityEnabled(name string) bool
}

func copyCapabilities(values map[string]bool) map[string]bool {
	out := make(map[string]bool, len(values))
	for key, value := range values {
		out[key] = value
	}
	return out
}
