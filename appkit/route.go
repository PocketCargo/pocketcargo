package appkit

import "net/http"

// RouteDef describes a single HTTP route registered with the builder.
// AuthCollection is consulted by the runtime (pbapp) to bind PocketBase's
// RequireAuth middleware for the named collection (e.g. "users" or
// "_superusers"). Empty means the route is mounted without
// auth — useful for health endpoints and unauthenticated bootstrap
// flows. Editions that need auth on their routes should register via
// HandleRouteWithAuth.
type RouteDef struct {
	Method         string
	Pattern        string
	Handler        http.Handler
	AuthCollection string
}
